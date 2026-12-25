package chromerelay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const chromeAgent = "Mozilla/5.0 (Macintosh) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36"

// hello says the extension's version, as 2.0 does the moment it connects.
func (e *ext) hello(version, agent string) {
	e.send(`{"type":"hello","version":"` + version + `","agent":"` + agent + `"}`)
}

// The waits for an extension are short in every test (a hub's goroutines
// read them after its test is over).
func init() {
	helloWait, awayWait, awayPoll = 60*time.Millisecond, 400*time.Millisecond, 5*time.Millisecond
	holdFor = 300 * time.Millisecond
}

func (f *fixture) post(t *testing.T, path, body string, header ...string) (int, *jsonx.Object) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/chrome-relay/"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	fn := map[string]func(http.ResponseWriter, *http.Request, []byte, bool) error{
		"call": f.hub.call, "tabs/create": f.hub.createTab,
	}[path]
	if err := fn(rec, req, []byte(body), false); err != nil {
		t.Fatal(err)
	}
	v, err := jsonx.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("%s: %q", path, rec.Body)
	}
	o, _ := jsonx.AsObject(v)
	return rec.Code, o
}

func (f *fixture) about() string {
	o := jsonx.NewObject()
	f.hub.about(o)
	return jsonx.MarshalString(o)
}

// Until the extension is there a call says which of the three it is, so the
// chat can show the right thing: not installed, its browser closed, or one
// from before 2.0.
func TestCallSaysWhatIsMissing(t *testing.T) {
	data, home := t.TempDir(), t.TempDir()
	cfg := Config{DataDir: data, Home: func() (string, error) { return home, nil }}
	f := newFixture(t, cfg)
	if code, o := f.post(t, "call", `{"args":{}}`); code != 400 || o.Val("error") != "tool is required" {
		t.Fatalf("no tool: %d %s", code, jsonx.MarshalString(o))
	}
	start := time.Now()
	if code, o := f.post(t, "call", `{"tool":"tabs"}`); code != 409 || o.Val("code") != CodeNotInstalled {
		t.Fatalf("never installed: %d %s", code, jsonx.MarshalString(o))
	}
	if d := time.Since(start); d > awayWait/2 {
		t.Errorf("waited %v for an extension nobody has", d)
	}
	if got := f.about(); got != `{}` {
		t.Errorf("about, never installed: %s", got)
	}

	// Before 2.0: it says nothing.
	e := connected(t, f)
	if code, o := f.post(t, "call", `{"tool":"tabs"}`); code != 409 || o.Val("code") != CodeOutdated {
		t.Fatalf("old: %d %s", code, jsonx.MarshalString(o))
	}
	if got := f.about(); got != `{"outdated":true}` {
		t.Errorf("about, old: %s", got)
	}
	waitFor(t, "the note of who was there", func() bool { return exists(filepath.Join(data, "browser-extension.json")) })
	e.conn.Close(websocket.StatusNormalClosure, "")
	waitFor(t, "disconnect", func() bool { return !f.hub.Connected() })
	if code, o := f.post(t, "call", `{"tool":"tabs"}`); code != 409 || o.Val("code") != CodeAway {
		t.Fatalf("closed: %d %s", code, jsonx.MarshalString(o))
	}

	// 2.0, in Edge; and the next run of Alma still knows it.
	e = connected(t, f)
	e.hello("2.0.0", chromeAgent+" Edg/140.0.0.0")
	waitFor(t, "hello", func() bool { return strings.Contains(f.about(), "Edge") })
	if got := f.about(); got != `{"version":"2.0.0","browser":"Microsoft Edge"}` {
		t.Errorf("about: %s", got)
	}
	waitFor(t, "the note of the version", func() bool {
		b, _ := os.ReadFile(filepath.Join(data, "browser-extension.json"))
		return strings.Contains(string(b), "2.0.0")
	})
	g := newFixture(t, cfg)
	if got := g.about(); got != `{"seen":true,"browser":"Microsoft Edge"}` {
		t.Errorf("about, next run: %s", got)
	}
	// It is on its way back: the call waits for it.
	g.hub.Token(context.Background())
	go func() {
		time.Sleep(80 * time.Millisecond)
		e := connected(t, g)
		e.hello("2.0.0", chromeAgent)
		(&toolExt{}).serve(e, func(string, *jsonx.Object) string { return `{"content":[{"type":"text","text":"ok"}]}` })
	}()
	if code, o := g.post(t, "call", `{"tool":"tabs"}`); code != 200 || jsonx.MarshalString(o) != `{"content":[{"type":"text","text":"ok"}]}` {
		t.Fatalf("back in a moment: %d %s", code, jsonx.MarshalString(o))
	}
}

// Every call an agent makes carries its chat, so the extension keeps it in
// that chat's tab group; one with none (a person's own) carries nothing.
func TestCallsCarryTheirSession(t *testing.T) {
	f := newFixture(t, Config{})
	e := connected(t, f)
	e.hello("2.0.0", chromeAgent)
	waitFor(t, "hello", func() bool { return strings.Contains(f.about(), "2.0.0") })
	x := &toolExt{}
	go x.serve(e, func(method string, params *jsonx.Object) string {
		switch method {
		case "agent.call":
			if params.Val("tool") == "boom" {
				return "!no such action"
			}
			return `{"content":[{"type":"text","text":"done"}]}`
		case "agent.tab":
			if params.Val("tabId") == 5.0 {
				return `{"tabId":50,"note":"Tab 5 is the user's own; this is a copy of it."}`
			}
			return `{"tabId":50}`
		case "tabs.create":
			return `{"id":50,"url":"https://a.example/","title":"A"}`
		case "tabs.list":
			return `[{"id":50,"url":"https://a.example/","title":"A"}]`
		case "tabs.navigate":
			// The user's tab stays; the page is in one of the agent's.
			return `{"id":50,"url":"https://b.example/","title":"B"}`
		case "Runtime.evaluate":
			return value(`1`)
		}
		return `{}`
	})

	if code, _ := f.post(t, "call", `{"tool":"click","args":{"ref":"e1"},"session":"mine"}`, "X-Alma-Thread-Id", "chat"); code != 200 {
		t.Fatal(code)
	}
	f.post(t, "call", `{"tool":"tabs"}`, "X-Alma-Thread-Id", "chat")
	f.post(t, "call", `{"tool":"tabs"}`)
	if code, o := f.post(t, "call", `{"tool":"boom"}`); code != 500 || o.Val("error") != "no such action" {
		t.Errorf("a failed call: %d %s", code, jsonx.MarshalString(o))
	}
	want := []string{
		`req_ agent.call {"tool":"click","args":{"ref":"e1"},"session":"mine"}`,
		`req_ agent.call {"tool":"tabs","args":{},"session":"chat"}`,
		`req_ agent.call {"tool":"tabs","args":{},"session":"default"}`,
		`req_ agent.call {"tool":"boom","args":{},"session":"default"}`,
	}
	if got := x.take(); !reflect.DeepEqual(got, want) {
		t.Errorf("calls:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The older ways in: every request of a turn's tools has its chat.
	ctx := WithSession(context.Background(), "chat")
	if _, err := f.hub.RunTool(ctx, "ChromeRelayNavigate", []byte(`{"url":"https://a.example/"}`)); err != nil {
		t.Fatal(err)
	}
	f.post(t, "tabs/create", `{"url":"https://a.example/"}`, "X-Alma-Thread-Id", "chat")
	got := x.take()
	if len(got) == 0 {
		t.Fatal("nothing asked")
	}
	for _, r := range got {
		if !strings.Contains(r, `"session":"chat"`) {
			t.Errorf("without its chat: %s", r)
		}
	}
	// A tab of the user's named to an agent: the work goes to one of its own,
	// and the answer says so.
	for _, c := range []struct{ tool, args string }{
		{"ChromeRelayNavigate", `{"url":"https://b.example/","tabId":5}`},
		{"ChromeRelayScroll", `{"direction":"down","tabId":5}`},
	} {
		out, err := f.hub.RunTool(ctx, c.tool, []byte(c.args))
		if err != nil || !strings.Contains(string(out), `"tabId":50`) || !strings.Contains(string(out), `"tabNote"`) {
			t.Errorf("%s in the user's tab: %s %v", c.tool, out, err)
		}
		for _, r := range x.take() {
			if strings.Contains(r, "cdp.send") && strings.Contains(r, `"tabId":5,`) {
				t.Errorf("%s acted in the user's tab: %s", c.tool, r)
			}
		}
	}
	// The hub itself is a person's hand.
	f.hub.Request("tabs.list", nil)
	if got := x.take(); !reflect.DeepEqual(got, []string{`req_ tabs.list {}`}) {
		t.Errorf("a person's: %s", got)
	}
}

// extensionFolders is a home with an extension of version old in it, and the
// one this Alma carries.
func extensionFolders(t *testing.T, old, now string) (cfg Config, src string) {
	t.Helper()
	home, data := t.TempDir(), t.TempDir()
	src = t.TempDir()
	cfg = Config{
		DataDir:         data,
		PublicPort:      1, // nobody answers there
		Home:            func() (string, error) { return home, nil },
		ExtensionSource: func(context.Context) (string, error) { return src, nil },
	}
	write := func(dir, name, text string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(src, "manifest.json", `{"version":"`+now+`"}`)
	write(src, "agent.js", "new")
	write(src, "reload.html", "<p>")
	stable := filepath.Join(home, "astra-app", "chrome-extension")
	write(stable, "manifest.json", `{"version":"`+old+`"}`)
	write(stable, "options.html", "old")
	write(stable, "options.js", "old")
	write(stable, "mine.txt", "the user's")
	return cfg, src
}

// An extension behind this Alma's gets the new files and is told once to
// read itself again.
func TestExtensionBroughtUpToDate(t *testing.T) {
	cfg, _ := extensionFolders(t, "2.0.0", "2.1.0")
	f := newFixture(t, cfg)
	stable, _ := f.hub.stablePath()
	for i, want := range []string{`req_ ext.reload {}`, ""} {
		e := connected(t, f)
		x := &toolExt{}
		go x.serve(e, func(string, *jsonx.Object) string { return `{}` })
		e.hello("2.0.0", chromeAgent)
		var got []string
		if want != "" {
			waitFor(t, "the reload", func() bool { got = append(got, x.take()...); return len(got) > 0 })
		} else {
			time.Sleep(150 * time.Millisecond)
			got = x.take()
		}
		if strings.Join(got, "\n") != want {
			t.Errorf("connection %d: asked %q, want %q", i+1, got, want)
		}
		e.conn.Close(websocket.StatusNormalClosure, "")
		waitFor(t, "disconnect", func() bool { return !f.hub.Connected() })
	}
	if v := folderVersion(stable); v != "2.1.0" {
		t.Errorf("folder is %s", v)
	}
	for name, there := range map[string]bool{"agent.js": true, "mine.txt": true, "options.html": false, "options.js": false} {
		if exists(filepath.Join(stable, name)) != there {
			t.Errorf("%s: there %v", name, !there)
		}
	}
}

// One from before 2.0 can't be told; a page of its own reloads it, but only
// when the browser really loaded it from Alma's folder.
func TestOldExtensionReloadsThroughItsOwnPage(t *testing.T) {
	cfg, _ := extensionFolders(t, "1.0.2", "2.0.0")
	f := newFixture(t, cfg)
	stable, _ := f.hub.stablePath()
	tok, _ := f.hub.Token(context.Background()).(string)
	dial := func(origin string) *toolExt {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(f.srv.URL, "http")+WSPath+"?token="+tok,
			&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
		if err != nil {
			t.Fatal(err)
		}
		x := &toolExt{}
		go x.serve(&ext{t: t, conn: c}, func(string, *jsonx.Object) string { return `{"id":1}` })
		return x
	}
	if p := f.hub.loadable(); p != "" {
		t.Skipf("%s is installed here", p)
	}
	mine := "chrome-extension://" + unpackedID(stable)
	x := dial(mine)
	var got []string
	waitFor(t, "its page", func() bool { got = append(got, x.take()...); return len(got) > 0 })
	if want := `req_ tabs.create {"url":"` + mine + `/reload.html","active":false}`; got[0] != want {
		t.Errorf("asked %q, want %q", got[0], want)
	}
	// Until it is back, it is not called out of date.
	if s := f.about(); strings.Contains(s, "outdated") {
		t.Errorf("while it reloads: %s", s)
	}

	g := newFixture(t, cfg)
	tok, _ = g.hub.Token(context.Background()).(string)
	f = g
	x = dial("chrome-extension://abcdefghijklmnopabcdefghijklmnop")
	waitFor(t, "outdated", func() bool { return strings.Contains(g.about(), "outdated") })
	time.Sleep(150 * time.Millisecond)
	if got := x.take(); len(got) != 0 {
		t.Errorf("one from another folder was asked %q", got)
	}

	// With a Chromium installed that Alma may have started it in, neither.
	if runtime.GOOS != "darwin" {
		return
	}
	home, _ := cfg.Home()
	chromium := filepath.Join(home, "Applications", "Chromium.app", "Contents", "MacOS")
	os.MkdirAll(chromium, 0o755)
	os.WriteFile(filepath.Join(chromium, "Chromium"), nil, 0o755)
	g = newFixture(t, cfg)
	tok, _ = g.hub.Token(context.Background()).(string)
	f = g
	x = dial(mine)
	waitFor(t, "outdated", func() bool { return strings.Contains(g.about(), "outdated") })
	time.Sleep(150 * time.Millisecond)
	if got := x.take(); len(got) != 0 {
		t.Errorf("one that may be in Alma's own Chromium was asked %q", got)
	}
}

func TestRefreshExtension(t *testing.T) {
	ctx := context.Background()
	config := func(p string) (port int) {
		var c struct{ Port int }
		b, _ := os.ReadFile(p)
		json.Unmarshal(b, &c)
		return c.Port
	}

	// A folder that isn't there isn't made.
	cfg, _ := extensionFolders(t, "2.0.0", "2.0.0")
	empty := t.TempDir()
	none := cfg
	none.Home = func() (string, error) { return empty, nil }
	none.DataDir = filepath.Join(empty, "data")
	newFixture(t, none).hub.RefreshExtension(ctx)
	if es, _ := os.ReadDir(empty); len(es) != 0 {
		t.Errorf("made %v", es)
	}

	// A newer one, put there by a newer Alma, stays.
	cfg, _ = extensionFolders(t, "3.0.0", "2.0.0")
	f := newFixture(t, cfg)
	f.hub.RefreshExtension(ctx)
	stable, _ := f.hub.stablePath()
	if v := folderVersion(stable); v != "3.0.0" || exists(filepath.Join(stable, "agent.js")) {
		t.Errorf("a newer extension was replaced (%s)", v)
	}

	// The config follows this server, but not away from another that answers.
	cfg, _ = extensionFolders(t, "2.0.0", "2.0.0")
	f = newFixture(t, cfg)
	stable, _ = f.hub.stablePath()
	p := filepath.Join(stable, "config.json")
	f.hub.RefreshExtension(ctx)
	if got := config(p); got != 1 {
		t.Errorf("config's port %d, want 1", got)
	}
	other := httptest.NewServer(http.NotFoundHandler())
	port := other.URL[strings.LastIndexByte(other.URL, ':')+1:]
	os.WriteFile(p, []byte(`{"port":`+port+`,"token":"x"}`), 0o600)
	f.hub.RefreshExtension(ctx)
	if got := config(p); got == 1 {
		t.Error("took the extension from another Alma that is running")
	}
	other.Close()
	f.hub.RefreshExtension(ctx)
	if got := config(p); got != 1 {
		t.Errorf("config's port %d after the other quit, want 1", got)
	}
}

func TestOlder(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"", "2.0.0", true}, {"", "", false}, {"2.0.0", "", false}, {"1.0.2", "2.0.0", true}, {"2.0.0", "2.0.0", false},
		{"2.0", "2.0.0", false}, {"2.9.0", "2.10.0", true}, {"3.0.0", "2.9.9", false},
	} {
		if got := older(c.a, c.b); got != c.want {
			t.Errorf("older(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
