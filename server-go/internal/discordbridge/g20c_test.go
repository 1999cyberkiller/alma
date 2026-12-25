package discordbridge

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/discord"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

func parseObj(t *testing.T, s string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		t.Fatalf("not an object: %s", s)
	}
	return o
}

// fakeRT is Node's side of the brain's calls: it logs each call.
type fakeRT struct {
	mu    sync.Mutex
	calls []string
	args  []*jsonx.Object
}

func (f *fakeRT) rt(_ context.Context, body *jsonx.Object) (*jsonx.Object, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	call := str(body.Val("call"))
	args, _ := jsonx.AsObject(body.Val("args"))
	if call == "bot" {
		call += " " + str(args.Val("method"))
	}
	f.calls = append(f.calls, call)
	f.args = append(f.args, args)
	var result any
	if call == "send" {
		result = []any{"n1"}
	}
	return obj("ok", true, "result", result), nil
}

func (f *fakeRT) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls
	f.calls = nil
	return c
}

func newTestBot(t *testing.T, f *fakeRT, cfg Config) *Bot {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	cfg.RT = f.rt
	cfg.Logf = t.Logf
	if cfg.Settings == nil {
		cfg.Settings = func(context.Context) (*jsonx.Object, error) { return jsonx.NewObject(), nil }
	}
	b := newBot(New(cfg), "brain-1")
	b.ledger = newLedger("", t.Logf)
	t.Cleanup(b.cancel)
	return b
}

// The ledger's ops are DiscordBot's Maps keyed by channelId: add's line
// keys in Node's order, reply's bookkeeping, forget dropping one line.
func TestDiscordLedgerOps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "groups", "discord-state.json")
	l := newLedger(path, t.Logf)
	l.op(parseObj(t, `{"call":"add","channelId":"c1","from":"zed","text":"hi","isBot":false,"messageId":"m1","username":"zed","userId":"u1"}`))
	l.op(parseObj(t, `{"call":"add","channelId":"c1","from":"amy","text":"yo","isBot":false,"messageId":"m2"}`))
	l.op(parseObj(t, `{"call":"reply","channelId":"c1","text":"answer","messageId":"m3","userId":"bot"}`))
	h := l.recent("c1", 10)
	if len(h) != 3 {
		t.Fatalf("history %s", jsonx.MarshalString(h))
	}
	if k := strings.Join(h[0].Keys(), ","); k != "from,text,isBot,timestamp,messageId,username,userId" {
		t.Errorf("line keys %s", k)
	}
	if k := strings.Join(h[2].Keys(), ","); k != "from,text,isBot,timestamp,messageId,userId" || str(h[2].Val("from")) != "Alma" {
		t.Errorf("reply %s", jsonx.MarshalString(h[2]))
	}
	l.op(parseObj(t, `{"call":"forget","channelId":"c1","messageId":"m2"}`))
	if h := l.recent("c1", 10); len(h) != 2 || str(h[1].Val("messageId")) != "m3" {
		t.Fatalf("after forget %s", jsonx.MarshalString(h))
	}
	v, _ := jsonx.AsObject(l.op(parseObj(t, `{"call":"view","channelId":"c1"}`)))
	if v == nil || len(v.Val("history").([]any)) != 1 || len(v.Val("lastBotReply").([]any)) != 1 {
		t.Fatalf("view %s", jsonx.MarshalString(v))
	}
	l.flush()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if st := parseObj(t, string(b)); strings.Join(st.Keys(), ",") != "lastBotReplyTime,groupHistory,savedAt" {
		t.Fatalf("state %s", b)
	}
	if l2 := newLedger(path, t.Logf); len(l2.recent("c1", 10)) != 2 {
		t.Fatal("the state file did not load back")
	}
}

type apiHit struct{ method, path, body string }

// fakeDiscord is discord.com's REST API for the brain's own sends.
func fakeDiscord(t *testing.T) (*discord.Runtime, func() []apiHit) {
	var mu sync.Mutex
	var hits []apiHit
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		hits = append(hits, apiHit{r.Method, strings.TrimPrefix(r.URL.Path, "/api/v10"), string(b)})
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/typing") {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"901","channel_id":"700"}`)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	rt := discord.New(discord.Config{HTTP: &http.Client{Transport: rewrite{u}}, Logf: t.Logf})
	t.Cleanup(rt.Close)
	return rt, func() []apiHit {
		mu.Lock()
		defer mu.Unlock()
		return append([]apiHit(nil), hits...)
	}
}

type rewrite struct{ u *url.URL }

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = r.u.Scheme, r.u.Host
	return http.DefaultTransport.RoundTrip(req)
}

func sendState(ch string) any {
	v, _ := jsonx.Parse([]byte(`{"restId":"r1","api":"https://discord.com/api","version":"10","timeout":15000,"headers":[["Authorization","Bot t"]],"channel":` + ch + `,"botId":"b9"}`))
	return v
}

// With the dedup and the sends in Go, a reply makes the REST request here,
// writes the ledger's reply line, and calls nothing in Node; a repeat in
// 10 s is suppressed; an uncached channel's send goes to Node, claimed.
func TestBrainSendsInGo(t *testing.T) {
	f := &fakeRT{}
	rt, hits := fakeDiscord(t)
	b := newTestBot(t, f, Config{Discord: rt})
	b.sendGo = true
	b.noteSend("700", sendState(`{"type":0,"partial":false}`))
	ids, err := b.sendParts("700", "hello", "42")
	if err != nil || len(ids) != 1 || ids[0] != "901" {
		t.Fatal(ids, err)
	}
	if c := f.take(); len(c) != 0 {
		t.Fatalf("bridge calls %v", c)
	}
	h := hits()
	if len(h) != 1 || h[0].path != "/channels/700/messages" || !strings.Contains(h[0].body, `"message_id":"42"`) {
		t.Fatalf("requests %v", h)
	}
	line := b.ledger.recent("700", 5)
	if len(line) != 1 || str(line[0].Val("messageId")) != "901" || str(line[0].Val("userId")) != "b9" || str(line[0].Val("text")) != "hello" {
		t.Fatalf("ledger %s", jsonx.MarshalString(line))
	}
	if ids, _ := b.sendParts("700", " hello ", "42"); ids != nil {
		t.Fatal("a repeat within 10 s went out")
	}
	// Node's own sends claim from the same table.
	if _, ok := rt.ClaimSend("700", "hello", "42"); ok {
		t.Fatal("the brain's send left no claim")
	}

	b.noteSend("701", sendState(`null`))
	if ids, _ := b.sendParts("701", "x", ""); len(ids) != 1 || ids[0] != "n1" {
		t.Fatal(ids)
	}
	if c := f.take(); len(c) != 1 || c[0] != "send" || f.args[len(f.args)-1].Val("claimed") != true {
		t.Fatalf("calls %v", c)
	}

	b.sendTyping("700")
	b.sendTyping("701")
	if h := hits(); h[len(h)-1].path != "/channels/700/typing" {
		t.Fatalf("typing %v", h)
	}
	if c := f.take(); len(c) != 1 || c[0] != "bot sendTyping" {
		t.Fatalf("calls %v", c)
	}
}

// Without sendGo the sends are Node's 'send' call, its dedup Node's.
func TestBrainSendsInNode(t *testing.T) {
	f := &fakeRT{}
	b := newTestBot(t, f, Config{})
	b.noteSend("700", sendState(`{"type":0,"partial":false}`))
	if ids, _ := b.sendParts("700", "x", ""); len(ids) != 1 {
		t.Fatal(ids)
	}
	b.sendTyping("700")
	if c := f.take(); strings.Join(c, ",") != "send,bot sendTyping" {
		t.Fatalf("calls %v", c)
	}
	if len(b.sendState) != 0 {
		t.Fatal("kept send state with the sends in Node")
	}
}

// The turn input is Go's: the platform hint, the history, the new
// sender's profile, a DM link's page, an attachment inlined.
func TestTurnInputInGo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, "<html><head><title> Hi there </title></head><body><script>x()</script><p>Some &amp; text</p></body></html>")
		case "/a.txt":
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, "file body")
		case "/avatar":
			io.WriteString(w, "JPEG")
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	f := &fakeRT{}
	b := newTestBot(t, f, Config{})
	home, _ := os.UserHomeDir()
	b.ledger.op(parseObj(t, `{"call":"add","channelId":"c1","from":"zed","text":"earlier","isBot":false,"messageId":"m0"}`))
	files, _ := jsonx.Parse([]byte(`[{"url":"` + srv.URL + `/a.txt","name":"a.txt","contentType":"text/plain"}]`))
	m := inboundMessage{channelID: "c1", userID: "u1", username: "zed", avatarURL: srv.URL + "/avatar", filePaths: files}
	v, err := b.turnInput(m, "look "+srv.URL+"/page", false)
	if err != nil {
		t.Fatal(err)
	}
	if c := f.take(); len(c) != 0 {
		t.Fatalf("bridge calls %v", c)
	}
	in, _ := jsonx.AsObject(v)
	eph := str(in.Val("ephemeralContext"))
	for _, want := range []string{
		"RECENT CHAT HISTORY:", "[msg:m0] [zed]: earlier", "---END HISTORY---",
		"[Auto-fetched content from " + srv.URL + "/page]\nTitle: Hi there\nContent: Some text\n[/Auto-fetched content]",
		"PEOPLE PROFILES — You know 1 people.", "CURRENT SPEAKER PROFILE (zed):",
	} {
		if !strings.Contains(eph, want) {
			t.Errorf("ephemeral lacks %q:\n%s", want, eph)
		}
	}
	if strings.Contains(eph, "PROFILING MINDSET") {
		t.Error("a DM got the group's profiling prompt")
	}
	prof, err := os.ReadFile(filepath.Join(home, ".config", "astra-app", "people", "zed.md"))
	if err != nil || string(prof) != "---\ndiscord_id: \"u1\"\ndiscord_username: \"zed\"\n---\nDiscord user. First seen in Discord chat." {
		t.Fatalf("profile %q %v", prof, err)
	}
	parts, _ := in.Val("parts").([]any)
	if len(parts) != 2 {
		t.Fatalf("parts %s", jsonx.MarshalString(parts))
	}
	fp, _ := jsonx.AsObject(parts[1])
	if str(fp.Val("url")) != "data:text/plain;base64,ZmlsZSBib2R5" || str(fp.Val("filename")) != "a.txt" {
		t.Fatalf("file part %s", jsonx.MarshalString(fp))
	}
	avatar := filepath.Join(home, ".config", "astra-app", "people", "zed.avatar.discord.jpg")
	for i := 0; i < 100; i++ {
		if b, err := os.ReadFile(avatar); err == nil && string(b) == "JPEG" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if b, err := os.ReadFile(avatar); err != nil || string(b) != "JPEG" {
		t.Fatalf("avatar %q %v", b, err)
	}

	// A group gets the profiling prompt and no link fetch; the kill switch
	// hands the input to Node.
	v, _ = b.turnInput(m, srv.URL+"/page", true)
	in, _ = jsonx.AsObject(v)
	if eph := str(in.Val("ephemeralContext")); !strings.Contains(eph, "PROFILING MINDSET") || strings.Contains(eph, "Auto-fetched") {
		t.Errorf("group ephemeral:\n%s", eph)
	}
	t.Setenv(EnvNodeInput, "1")
	b.turnInput(m, "x", false)
	if c := f.take(); len(c) != 1 || c[0] != "turn-input" {
		t.Fatalf("calls %v", c)
	}
}

// A new DiscordBridge starts as Node's does: the ledger read again from the
// state file (a test's cleanup deleting it leaves the next bot empty), and
// an empty send dedup (the old bridge's 10 s claims are gone).
func TestBrainStartIsAFreshBridge(t *testing.T) {
	rt, _ := fakeDiscord(t)
	path := filepath.Join(t.TempDir(), "discord-state.json")
	s := New(Config{Discord: rt, Logf: t.Logf, StatePath: func() string { return path }})
	b1 := s.prepare(newBot(s, "brain-1"))
	t.Cleanup(b1.cancel)
	if !b1.sendGo {
		t.Fatal("sends not in Go")
	}
	b1.ledger.op(parseObj(t, `{"call":"add","channelId":"c1","from":"zed","text":"hi","isBot":false,"messageId":"m1"}`))
	b1.ledger.flush()
	if _, ok := rt.ClaimSend("700", "help", ""); !ok {
		t.Fatal("first claim refused")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	b2 := s.prepare(newBot(s, "brain-2"))
	t.Cleanup(b2.cancel)
	if h := b2.ledger.recent("c1", 5); len(h) != 0 {
		t.Fatalf("the old ledger came back: %s", jsonx.MarshalString(h))
	}
	if _, ok := rt.ClaimSend("700", "help", ""); !ok {
		t.Fatal("the old bridge's claim suppressed the new bridge's send")
	}
}
