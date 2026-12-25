package dingtalk

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/schema"
	"github.com/yetone/alma/server-go/internal/store"
)

// yetone/alma-releases#960 tests: an in-test fake DingTalk (gateway, Stream
// socket, token, webhook, robot sends, media upload and download; never
// api.dingtalk.com or oapi.dingtalk.com), made-up credentials, a temp
// database and a fake /ws/threads.

const (
	i960ID     = "dingtest"
	i960Secret = "made-up-secret"
)

type i960Ding struct {
	t   *testing.T
	srv *httptest.Server

	mu      sync.Mutex
	conn    *websocket.Conn
	acks    []ack
	hooks   []*jsonx.Object
	robot   []*jsonx.Object // robot sends: path + body
	uploads []string
	opens   int
}

func i960Parse(t *testing.T, raw []byte) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	o, _ := jsonx.AsObject(v)
	return o
}

func newI960Ding(t *testing.T) *i960Ding {
	f := &i960Ding{t: t}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1.0/gateway/connections/open":
			raw, _ := io.ReadAll(r.Body)
			o := i960Parse(t, raw)
			if str(o.Val("clientId")) != i960ID || str(o.Val("clientSecret")) != i960Secret {
				w.WriteHeader(400)
				io.WriteString(w, `{"code":"InvalidAuthentication","message":"bad client"}`)
				return
			}
			f.mu.Lock()
			f.opens++
			f.mu.Unlock()
			io.WriteString(w, `{"endpoint":"ws`+strings.TrimPrefix(f.srv.URL, "http")+`/gateway","ticket":"tk 1"}`)
		case "/gateway":
			if r.URL.Query().Get("ticket") != "tk 1" {
				w.WriteHeader(403)
				return
			}
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer c.CloseNow()
			f.mu.Lock()
			f.conn = c
			f.mu.Unlock()
			for {
				_, raw, err := c.Read(r.Context())
				if err != nil {
					return
				}
				var a ack
				if json.Unmarshal(raw, &a) == nil {
					f.mu.Lock()
					f.acks = append(f.acks, a)
					f.mu.Unlock()
				}
			}
		case "/v1.0/oauth2/accessToken":
			raw, _ := io.ReadAll(r.Body)
			o := i960Parse(t, raw)
			if str(o.Val("appKey")) != i960ID || str(o.Val("appSecret")) != i960Secret {
				w.WriteHeader(400)
				io.WriteString(w, `{"code":"invalidClient","message":"bad"}`)
				return
			}
			io.WriteString(w, `{"accessToken":"at-1","expireIn":7200}`)
		case "/hook":
			raw, _ := io.ReadAll(r.Body)
			f.mu.Lock()
			f.hooks = append(f.hooks, i960Parse(t, raw))
			f.mu.Unlock()
			io.WriteString(w, `{"errcode":0,"errmsg":"ok"}`)
		case "/v1.0/robot/oToMessages/batchSend", "/v1.0/robot/groupMessages/send":
			if r.Header.Get("x-acs-dingtalk-access-token") != "at-1" {
				w.WriteHeader(401)
				return
			}
			raw, _ := io.ReadAll(r.Body)
			o := i960Parse(t, raw)
			o.Set("path", r.URL.Path)
			f.mu.Lock()
			f.robot = append(f.robot, o)
			f.mu.Unlock()
			io.WriteString(w, `{"processQueryKey":"q1"}`)
		case "/media/upload":
			if r.URL.Query().Get("access_token") != "at-1" {
				w.WriteHeader(401)
				return
			}
			file, hdr, err := r.FormFile("media")
			if err != nil {
				w.WriteHeader(400)
				return
			}
			file.Close()
			f.mu.Lock()
			f.uploads = append(f.uploads, r.URL.Query().Get("type")+":"+hdr.Filename)
			f.mu.Unlock()
			io.WriteString(w, `{"errcode":0,"errmsg":"ok","media_id":"@media1"}`)
		case "/v1.0/robot/messageFiles/download":
			io.WriteString(w, `{"downloadUrl":"`+f.srv.URL+`/files/pic"}`)
		case "/files/pic":
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("\x89PNG\r\n\x1a\nfake"))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// push sends a robot message as the gateway does.
func (f *i960Ding) push(t *testing.T, id string, data map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(data)
	fr := Frame{SpecVersion: "1.0", Type: "CALLBACK", Headers: map[string]string{"topic": TopicBotMessage, "messageId": id, "contentType": "application/json"}, Data: string(raw)}
	b, _ := json.Marshal(fr)
	f.mu.Lock()
	c := f.conn
	f.mu.Unlock()
	if c == nil {
		t.Fatal("no stream socket")
	}
	if err := c.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

func (f *i960Ding) connected() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conn != nil
}

func (f *i960Ding) hookTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, h := range f.hooks {
		md := sub(h, "markdown")
		tx := sub(h, "text")
		out = append(out, str(md.Val("text"))+str(tx.Val("content")))
	}
	return out
}

func (f *i960Ding) robotSends() []*jsonx.Object {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*jsonx.Object(nil), f.robot...)
}

// i960WS is /ws/threads.
type i960WS struct {
	srv  *httptest.Server
	mu   sync.Mutex
	conn *websocket.Conn
	got  []*jsonx.Object
	on   func(typ string, data *jsonx.Object)
}

func newI960WS(t *testing.T) *i960WS {
	f := &i960WS{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		f.mu.Lock()
		f.conn = c
		f.mu.Unlock()
		for {
			_, raw, err := c.Read(r.Context())
			if err != nil {
				return
			}
			m := i960Parse(t, raw)
			f.mu.Lock()
			f.got = append(f.got, m)
			on := f.on
			f.mu.Unlock()
			if on != nil {
				go on(str(m.Val("type")), sub(m, "data"))
			}
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *i960WS) url() string { return "ws" + strings.TrimPrefix(f.srv.URL, "http") + "/ws/threads" }

func (f *i960WS) emit(t *testing.T, typ string, data *jsonx.Object) {
	f.mu.Lock()
	c := f.conn
	f.mu.Unlock()
	if c == nil {
		t.Errorf("no socket for %s", typ)
		return
	}
	if err := c.Write(context.Background(), websocket.MessageText, jsonx.Marshal(obj("type", typ, "data", data))); err != nil {
		t.Errorf("emit %s: %v", typ, err)
	}
}

func (f *i960WS) sent(typ string) []*jsonx.Object {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*jsonx.Object
	for _, m := range f.got {
		if str(m.Val("type")) == typ {
			out = append(out, sub(m, "data"))
		}
	}
	return out
}

type i960Rig struct {
	s    *Service
	db   *sql.DB
	ding *i960Ding
	ws   *i960WS
	data string
	mu   sync.Mutex
	st   string
}

func i960DB(t *testing.T) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), store.DBFile)
	if _, err := schema.Migrate(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func newI960Rig(t *testing.T, settings string) *i960Rig {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	r := &i960Rig{db: i960DB(t), ding: newI960Ding(t), ws: newI960WS(t), data: t.TempDir(), st: settings}
	r.s = New(Config{
		DB: func() *sql.DB { return r.db },
		Settings: func(context.Context) (*jsonx.Object, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return i960Parse(t, []byte(r.st)), nil
		},
		DataDir:  r.data,
		WSURL:    r.ws.url,
		HTTP:     func() *http.Client { return r.ding.srv.Client() },
		Logf:     t.Logf,
		APIBase:  r.ding.srv.URL,
		OAPIBase: r.ding.srv.URL,
		Backoff:  50 * time.Millisecond,
	})
	t.Cleanup(r.s.Close)
	return r
}

func i960Settings(extra string) string {
	return `{"chat":{"defaultModel":"p:chat-model"},"dingtalk":{"enabled":true,"clientId":"` + i960ID + `","clientSecret":"` + i960Secret + `"` + extra + `}}`
}

func i960Wait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (r *i960Rig) addAnswer(t *testing.T, threadID, id, text string) {
	t.Helper()
	msg := string(jsonx.Marshal(obj("id", id, "role", "assistant", "parts", []any{obj("type", "text", "text", text)})))
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := r.db.Exec(`INSERT INTO chat_messages (id, thread_id, message, timestamp, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`, id, threadID, msg, now, now, now); err != nil {
		t.Fatal(err)
	}
}

func (r *i960Rig) msg(id, conv, convType, text string) map[string]any {
	return map[string]any{
		"msgId": id, "msgtype": "text", "conversationId": conv, "conversationType": convType,
		"conversationTitle": "Ops", "senderId": "$:sender", "senderStaffId": "staff1", "senderNick": "Ann",
		"sessionWebhook":            r.ding.srv.URL + "/hook",
		"sessionWebhookExpiredTime": time.Now().Add(time.Hour).UnixMilli(),
		"text":                      map[string]any{"content": " " + text + " "},
	}
}

// A one-to-one message becomes a turn on the chat's own thread; the
// gateway gets its ack; the answer goes back through the session webhook
// as markdown, once.
func TestI960TurnRoundTrip(t *testing.T) {
	r := newI960Rig(t, i960Settings(""))
	r.ws.on = func(typ string, d *jsonx.Object) {
		if typ != "generate_response" {
			return
		}
		tid := str(d.Val("threadId"))
		r.addAnswer(t, tid, "a1", "hi **Ann**")
		r.ws.emit(t, "generation_completed", obj("threadId", tid, "assistantMessageId", "a1"))
		r.ws.emit(t, "generation_completed", obj("threadId", tid, "assistantMessageId", "a1"))
	}
	r.s.Boot()
	i960Wait(t, "stream", r.ding.connected)
	i960Wait(t, "status connected", func() bool { return r.s.Status().Val("connected") == true })
	r.ding.push(t, "f1", r.msg("m1", "conv1", "1", "hello"))
	i960Wait(t, "answer", func() bool { return len(r.ding.hookTexts()) == 1 })
	gens := r.ws.sent("generate_response")
	if len(gens) != 1 {
		t.Fatalf("generate_response %d", len(gens))
	}
	g := gens[0]
	if g.Val("model") != "p:chat-model" || g.Val("source") != "dingtalk" {
		t.Errorf("gen %s", jsonx.Marshal(g))
	}
	um := sub(g, "userMessage")
	parts, _ := um.Val("parts").([]any)
	if len(parts) != 1 {
		t.Errorf("parts %s", jsonx.Marshal(um))
	}
	if p, _ := jsonx.AsObject(parts[0]); str(p.Val("text")) != "hello" {
		t.Errorf("text %s", jsonx.Marshal(p))
	}
	if got := r.ding.hookTexts(); got[0] != "hi **Ann**" {
		t.Errorf("reply %q", got)
	}
	var plat, chat, user string
	if err := r.db.QueryRow(`SELECT platform, external_chat_id, external_user_id FROM channel_mappings WHERE is_active = 1`).Scan(&plat, &chat, &user); err != nil {
		t.Fatal(err)
	}
	if plat != "dingtalk" || chat != "staff1" {
		t.Errorf("mapping %s %s %s", plat, chat, user)
	}
	r.ding.mu.Lock()
	acks := append([]ack(nil), r.ding.acks...)
	r.ding.mu.Unlock()
	if len(acks) == 0 || acks[0].Code != 200 || acks[0].Headers["messageId"] != "f1" {
		t.Errorf("acks %+v", acks)
	}
	// The same message again (the gateway's retry) is no second turn.
	r.ding.push(t, "f2", r.msg("m1", "conv1", "1", "hello"))
	time.Sleep(100 * time.Millisecond)
	if n := len(r.ws.sent("generate_response")); n != 1 {
		t.Errorf("a redelivered message made %d turns", n)
	}
}

// /new ends the mapping; /help answers without a turn.
func TestI960Commands(t *testing.T) {
	r := newI960Rig(t, i960Settings(""))
	r.ws.on = func(typ string, d *jsonx.Object) {
		if typ == "generate_response" {
			tid := str(d.Val("threadId"))
			r.addAnswer(t, tid, "a-"+tid, "ok")
			r.ws.emit(t, "generation_completed", obj("threadId", tid, "assistantMessageId", "a-"+tid))
		}
	}
	r.s.Boot()
	i960Wait(t, "stream", r.ding.connected)
	r.ding.push(t, "f1", r.msg("m1", "conv1", "1", "hello"))
	i960Wait(t, "answer", func() bool { return len(r.ding.hookTexts()) == 1 })
	r.ding.push(t, "f2", r.msg("m2", "conv1", "1", "/new"))
	i960Wait(t, "new", func() bool { return len(r.ding.hookTexts()) == 2 })
	var n int
	r.db.QueryRow(`SELECT COUNT(*) FROM channel_mappings WHERE is_active = 1`).Scan(&n)
	if n != 0 {
		t.Errorf("active mappings after /new: %d", n)
	}
	r.ding.push(t, "f3", r.msg("m3", "conv1", "1", "/help"))
	i960Wait(t, "help", func() bool { return len(r.ding.hookTexts()) == 3 })
	if h := r.ding.hookTexts()[2]; !strings.Contains(h, "/new") {
		t.Errorf("help %q", h)
	}
	if n := len(r.ws.sent("generate_response")); n != 1 {
		t.Errorf("turns %d", n)
	}
}

// allowlistOnly answers allowlisted users one-to-one and allowlisted groups
// only; Settings is shown who was turned away.
func TestI960Allowlist(t *testing.T) {
	r := newI960Rig(t, i960Settings(`,"allowlistOnly":true,"allowedUserIds":["staff9"],"allowedChatIds":["cidOK"]`))
	r.ws.on = func(typ string, d *jsonx.Object) {
		if typ == "generate_response" {
			tid := str(d.Val("threadId"))
			r.addAnswer(t, tid, "a-"+tid, "ok")
			r.ws.emit(t, "generation_completed", obj("threadId", tid, "assistantMessageId", "a-"+tid))
		}
	}
	r.s.Boot()
	i960Wait(t, "stream", r.ding.connected)
	r.ding.push(t, "f1", r.msg("m1", "conv1", "1", "let me in"))
	r.ding.push(t, "f2", r.msg("m2", "cidNO", "2", "group hello"))
	i960Wait(t, "blocked", func() bool {
		bl, _ := r.s.Status().Val("blocked").([]any)
		return len(bl) == 2
	})
	bl, _ := r.s.Status().Val("blocked").([]any)
	g, _ := jsonx.AsObject(bl[0])
	u, _ := jsonx.AsObject(bl[1])
	if g.Val("kind") != "group" || g.Val("id") != "cidNO" || u.Val("kind") != "user" || u.Val("id") != "staff1" || !strings.Contains(str(u.Val("preview")), "let me in") {
		t.Errorf("blocked %s", jsonx.Marshal(bl))
	}
	r.ding.push(t, "f3", r.msg("m3", "cidOK", "2", "allowed group"))
	i960Wait(t, "group answer", func() bool { return len(r.ding.hookTexts()) == 1 })
	gens := r.ws.sent("generate_response")
	if len(gens) != 1 {
		t.Fatalf("turns %d", len(gens))
	}
	um := sub(gens[0], "userMessage")
	parts, _ := um.Val("parts").([]any)
	p, _ := jsonx.AsObject(parts[0])
	if str(p.Val("text")) != "Ann: allowed group" {
		t.Errorf("group text %q", p.Val("text"))
	}
	if !strings.Contains(str(gens[0].Val("ephemeralContext")), "cidOK") {
		t.Errorf("ephemeral %q", gens[0].Val("ephemeralContext"))
	}
}

// A picture is downloaded under the data dir and sent as an image part.
func TestI960Picture(t *testing.T) {
	r := newI960Rig(t, i960Settings(""))
	r.s.Boot()
	i960Wait(t, "stream", r.ding.connected)
	m := r.msg("m1", "conv1", "1", "")
	m["msgtype"] = "picture"
	m["content"] = map[string]any{"downloadCode": "dc1"}
	r.ding.push(t, "f1", m)
	i960Wait(t, "turn", func() bool { return len(r.ws.sent("generate_response")) == 1 })
	um := sub(r.ws.sent("generate_response")[0], "userMessage")
	parts, _ := um.Val("parts").([]any)
	var file *jsonx.Object
	for _, p := range parts {
		if o, _ := jsonx.AsObject(p); o.Val("type") == "file" {
			file = o
		}
	}
	if file == nil || file.Val("mediaType") != "image/png" || !strings.HasPrefix(str(file.Val("url")), "data:image/png;base64,") {
		t.Fatalf("parts %s", jsonx.Marshal(um))
	}
	if _, err := os.Stat(filepath.Join(r.data, "dingtalk-media")); err != nil {
		t.Errorf("media dir: %v", err)
	}
}

// The answer's files go back as uploads; a send of its own (astra-app send,
// cron) goes by the robot API, never an old session webhook.
func TestI960FilesAndSends(t *testing.T) {
	r := newI960Rig(t, i960Settings(""))
	dir := t.TempDir()
	img := filepath.Join(dir, "chart.png")
	os.WriteFile(img, []byte("\x89PNG\r\n\x1a\nx"), 0o644)
	r.ws.on = func(typ string, d *jsonx.Object) {
		if typ == "generate_response" {
			tid := str(d.Val("threadId"))
			r.addAnswer(t, tid, "a1", "Here it is: "+img)
			r.ws.emit(t, "generation_completed", obj("threadId", tid, "assistantMessageId", "a1"))
		}
	}
	r.s.Boot()
	i960Wait(t, "stream", r.ding.connected)
	r.ding.push(t, "f1", r.msg("m1", "conv1", "1", "chart please"))
	i960Wait(t, "image", func() bool { return len(r.ding.robotSends()) == 1 })
	if h := r.ding.hookTexts(); len(h) != 1 || strings.Contains(h[0], img) || !strings.Contains(h[0], "Here it is") {
		t.Errorf("hooks %q", h)
	}
	if im := r.ding.robotSends()[0]; im.Val("msgKey") != "sampleImageMsg" || !strings.Contains(str(im.Val("msgParam")), "@media1") {
		t.Errorf("image %s", jsonx.Marshal(im))
	}
	r.ding.mu.Lock()
	up := append([]string(nil), r.ding.uploads...)
	r.ding.mu.Unlock()
	if len(up) != 1 || up[0] != "image:chart.png" {
		t.Errorf("uploads %q", up)
	}

	out, ok := r.s.ChatSend(context.Background(), obj("chatId", "staff1", "kind", "text", "text", "ping"))
	if !ok || out.Val("sent") != true {
		t.Fatalf("send %s", jsonx.Marshal(out))
	}
	if err := r.s.CronSend(context.Background(), "cidGroup", "**daily**"); err != nil {
		t.Fatal(err)
	}
	rs := r.ding.robotSends()[1:]
	if len(rs) != 2 {
		t.Fatalf("robot sends %s", jsonx.Marshal(rs))
	}
	if rs[0].Val("path") != "/v1.0/robot/oToMessages/batchSend" || rs[0].Val("msgKey") != "sampleText" || rs[0].Val("robotCode") != i960ID {
		t.Errorf("one-to-one %s", jsonx.Marshal(rs[0]))
	}
	if rs[1].Val("path") != "/v1.0/robot/groupMessages/send" || rs[1].Val("openConversationId") != "cidGroup" || rs[1].Val("msgKey") != "sampleMarkdown" {
		t.Errorf("group %s", jsonx.Marshal(rs[1]))
	}
}

// Not running: a send is inactive; the routes answer.
func TestI960RoutesIdle(t *testing.T) {
	r := newI960Rig(t, `{"dingtalk":{"enabled":false}}`)
	r.s.Boot()
	out, _ := r.s.ChatSend(context.Background(), obj("chatId", "staff1", "kind", "text", "text", "x"))
	if out.Val("inactive") != true {
		t.Errorf("send %s", jsonx.Marshal(out))
	}
	if err := r.s.CronSend(context.Background(), "staff1", "x"); err == nil {
		t.Error("cron send of an idle robot")
	}
	reg := router.New("")
	r.s.Register(reg)
	do := func(method, path, body string) (int, *jsonx.Object) {
		t.Helper()
		w, err := routetest.Do(t, reg, method, path, body)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return w.Code, i960Parse(t, w.Body.Bytes())
	}
	if c, o := do("GET", "/api/dingtalk/status", ""); c != 200 || o.Val("running") != false {
		t.Errorf("status %d %s", c, jsonx.Marshal(o))
	}
	if c, o := do("POST", "/api/settings/test-dingtalk", `{"clientId":"`+i960ID+`","clientSecret":"`+i960Secret+`"}`); c != 200 || o.Val("ok") != true {
		t.Errorf("test %d %s", c, jsonx.Marshal(o))
	}
	if c, o := do("POST", "/api/settings/test-dingtalk", `{"clientId":"nope","clientSecret":"nope"}`); c != 200 || o.Val("ok") != false || !strings.Contains(str(o.Val("error")), "bad client") {
		t.Errorf("bad test %d %s", c, jsonx.Marshal(o))
	}
	if c, _ := do("POST", "/api/dingtalk/chats/staff1/send", `{"text":"x"}`); c != 400 {
		t.Errorf("idle send %d", c)
	}
}

// Settings written: the robot starts when it is set up, stops when off.
func TestI960SettingsWritten(t *testing.T) {
	r := newI960Rig(t, `{"dingtalk":{"enabled":false}}`)
	r.s.Boot()
	if r.s.Running() != nil {
		t.Fatal("running while off")
	}
	prev := i960Parse(t, []byte(r.st))
	r.mu.Lock()
	r.st = i960Settings("")
	r.mu.Unlock()
	r.s.SettingsWritten(prev, i960Parse(t, []byte(r.st)))
	i960Wait(t, "stream", r.ding.connected)
	if r.s.Running() == nil {
		t.Fatal("not running")
	}
	on := i960Parse(t, []byte(r.st))
	r.mu.Lock()
	r.st = `{"dingtalk":{"enabled":false}}`
	r.mu.Unlock()
	r.s.SettingsWritten(on, i960Parse(t, []byte(r.st)))
	i960Wait(t, "stopped", func() bool { return r.s.Running() == nil })
}

// Stream frames: a ping is echoed, a disconnect closes, an event is acked.
func TestI960Frames(t *testing.T) {
	s := &Stream{}
	reply, closing := s.handle(&Frame{Type: "SYSTEM", Headers: map[string]string{"topic": "ping", "messageId": "p1"}, Data: `{"opaque":"x"}`})
	var a ack
	if json.Unmarshal(reply, &a) != nil || a.Code != 200 || a.Data != `{"opaque":"x"}` || a.Headers["messageId"] != "p1" || closing {
		t.Errorf("ping %s", reply)
	}
	if _, closing := s.handle(&Frame{Type: "SYSTEM", Headers: map[string]string{"topic": "disconnect"}}); !closing {
		t.Error("disconnect")
	}
	if reply, _ := s.handle(&Frame{Type: "EVENT", Headers: map[string]string{"messageId": "e1"}}); !strings.Contains(string(reply), `"e1"`) {
		t.Errorf("event %s", reply)
	}
}

// Chunks split at a line, never inside a rune, and reopen a cut fence.
func TestI960Chunks(t *testing.T) {
	text := strings.Repeat("中文段落。\n", 300) + "```go\n" + strings.Repeat("x := 1\n", 400) + "```\nend"
	cs := Chunks(text, 1000)
	if len(cs) < 3 {
		t.Fatalf("chunks %d", len(cs))
	}
	for i, c := range cs {
		if !utf8.ValidString(c) {
			t.Errorf("chunk %d not utf-8", i)
		}
		if n := len(utf16Units(c)); n > 1000+8 {
			t.Errorf("chunk %d is %d units", i, n)
		}
		if strings.Count(c, "```")%2 != 0 {
			t.Errorf("chunk %d leaves a fence open: %q", i, c[max(0, len(c)-40):])
		}
	}
	if got := Chunks("short", 1000); len(got) != 1 || got[0] != "short" {
		t.Errorf("short %q", got)
	}
}

func utf16Units(s string) []uint16 {
	var out []uint16
	for _, r := range s {
		if r >= 0x10000 {
			out = append(out, 0, 0)
		} else {
			out = append(out, 0)
		}
	}
	return out
}

// A group's file answer and the files a text names.
func TestI960SplitFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "report.pdf")
	os.WriteFile(p, []byte("%PDF"), 0o644)
	text, files := SplitFiles("Done. See " + p + " and /nope/missing.pdf")
	if len(files) != 1 || files[0] != p || strings.Contains(text, p) || !strings.Contains(text, "/nope/missing.pdf") {
		t.Errorf("text %q files %q", text, files)
	}
}
