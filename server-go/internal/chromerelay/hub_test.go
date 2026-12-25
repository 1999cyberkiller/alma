package chromerelay

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// memSettings is an in-memory settings row.
type memSettings struct {
	mu  sync.Mutex
	row *jsonx.Object
}

func (m *memSettings) Stored(context.Context) (*jsonx.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.row == nil {
		return nil, nil
	}
	return m.row.Clone(), nil
}

func (m *memSettings) Mutate(_ context.Context, fn func(*jsonx.Object) error) (*jsonx.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.row == nil {
		m.row = jsonx.NewObject()
	}
	if err := fn(m.row); err != nil {
		return nil, err
	}
	return m.row.Clone(), nil
}

type fixture struct {
	hub  *Hub
	srv  *httptest.Server
	set  *memSettings
	logs chan string
}

func newFixture(t *testing.T, cfg Config) *fixture {
	t.Helper()
	f := &fixture{set: &memSettings{}, logs: make(chan string, 64)}
	if cfg.Settings == nil {
		cfg.Settings = f.set
	}
	if cfg.Home == nil { // not this computer's own extension folder
		home := t.TempDir()
		cfg.Home = func() (string, error) { return home, nil }
	}
	cfg.Logf = func(format string, args ...any) {
		select {
		case f.logs <- format:
		default:
		}
	}
	f.hub = New(cfg)
	f.srv = httptest.NewServer(f.hub)
	t.Cleanup(func() { f.srv.Close(); f.hub.Close() })
	return f
}

// ext is a fake Chrome extension on the relay socket.
type ext struct {
	t    *testing.T
	conn *websocket.Conn
}

func (f *fixture) dial(t *testing.T, token string) (*ext, error) {
	t.Helper()
	u := "ws" + strings.TrimPrefix(f.srv.URL, "http") + WSPath + "?token=" + token
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		return nil, err
	}
	c.SetReadLimit(1 << 20)
	return &ext{t: t, conn: c}, nil
}

func (e *ext) read() (*jsonx.Object, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, b, err := e.conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		return nil, err
	}
	o, _ := jsonx.AsObject(v)
	return o, nil
}

func (e *ext) send(s string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e.conn.Write(ctx, websocket.MessageText, []byte(s)); err != nil {
		e.t.Fatalf("write: %v", err)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func connected(t *testing.T, f *fixture) *ext {
	t.Helper()
	tok, _ := f.hub.Token(context.Background()).(string)
	e, err := f.dial(t, tok)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connect", f.hub.Connected)
	return e
}

func TestTokenLifecycle(t *testing.T) {
	f := newFixture(t, Config{})
	ctx := context.Background()
	if f.hub.Validate(ctx, "") {
		t.Fatal("validate with no token must fail")
	}
	if f.set.row != nil {
		t.Fatal("validate must not generate")
	}
	tok, _ := f.hub.Token(ctx).(string)
	if len(tok) != 64 {
		t.Fatalf("token %q", tok)
	}
	if v := f.set.row.Val(tokenKey); v != tok {
		t.Fatalf("stored %v", v)
	}
	if !f.hub.Validate(ctx, tok) || f.hub.Validate(ctx, tok+"x") {
		t.Fatal("validate")
	}
	n := f.hub.Regenerate(ctx)
	if n == tok || f.hub.Token(ctx) != n || f.set.row.Val(tokenKey) != n {
		t.Fatal("regenerate")
	}
	// A stored token is loaded; a non-string one is answered but never valid.
	g := newFixture(t, Config{})
	g.set.row = jsonx.NewObject()
	g.set.row.Set(tokenKey, 42.0)
	if g.hub.Token(ctx) != 42.0 || g.hub.Validate(ctx, "42") {
		t.Fatal("non-string token")
	}
}

func TestBadTokenClosed(t *testing.T) {
	f := newFixture(t, Config{})
	f.hub.Token(context.Background())
	e, err := f.dial(t, "nope")
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.read()
	if websocket.CloseStatus(err) != 4001 {
		t.Fatalf("close %v", err)
	}
	if f.hub.Connected() {
		t.Fatal("connected")
	}
}

func TestRevokedClosed(t *testing.T) {
	f := newFixture(t, Config{Revoked: func(*http.Request) bool { return true }})
	e, err := f.dial(t, "x")
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.read()
	if websocket.CloseStatus(err) != 4403 {
		t.Fatalf("close %v", err)
	}
}

func TestRequestRoundTrip(t *testing.T) {
	var mu sync.Mutex
	var states []*jsonx.Object
	f := newFixture(t, Config{PushState: func(_ context.Context, s *jsonx.Object) error {
		mu.Lock()
		states = append(states, s)
		mu.Unlock()
		return nil
	}})
	if _, err := f.hub.Request("tabs.list", nil); err == nil || err.Error() != "Chrome extension is not connected" {
		t.Fatalf("err %v", err)
	}
	e := connected(t, f)
	go func() {
		m, err := e.read()
		if err != nil {
			return
		}
		if m.Val("method") != "tabs.list" {
			t.Errorf("method %v", m.Val("method"))
		}
		if p, ok := jsonx.AsObject(m.Val("params")); !ok || p.Len() != 0 {
			t.Errorf("params %v", m.Val("params"))
		}
		e.send(`{"id":"` + m.Val("id").(string) + `","result":[{"id":1}]}`)
	}()
	res, err := f.hub.Request("tabs.list", nil)
	if err != nil {
		t.Fatal(err)
	}
	if string(jsonx.Marshal(res)) != `[{"id":1}]` {
		t.Fatalf("res %s", jsonx.Marshal(res))
	}
	// An answer with no result is undefined.
	go func() {
		m, _ := e.read()
		e.send(`{"id":"` + m.Val("id").(string) + `"}`)
	}()
	res, err = f.hub.Request("x", nil)
	if err != nil || !isUndef(res) {
		t.Fatalf("res %v err %v", res, err)
	}
	// An error answer: string, then {message}.
	go func() {
		m, _ := e.read()
		e.send(`{"id":"` + m.Val("id").(string) + `","error":{"message":"boom"}}`)
	}()
	if _, err = f.hub.Request("x", nil); err == nil || err.Error() != "boom" {
		t.Fatalf("err %v", err)
	}
	// status and ping.
	e.send(`{"type":"status","attachedTabs":[3,4]}`)
	waitFor(t, "status", func() bool { return string(jsonx.Marshal(f.hub.AttachedTabs())) == "[3,4]" })
	e.send(`{"type":"ping"}`)
	m, err := e.read()
	if err != nil || m.Val("type") != "pong" {
		t.Fatalf("pong %v %v", m, err)
	}
	waitFor(t, "pushed state", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(states) > 0 && string(jsonx.Marshal(states[len(states)-1].Val("attachedTabs"))) == "[3,4]"
	})
	if f.hub.pendingCount() != 0 {
		t.Fatal("pending left")
	}
}

func TestRequestTimeout(t *testing.T) {
	f := newFixture(t, Config{Timeout: 50 * time.Millisecond})
	connected(t, f)
	_, err := f.hub.Request("tabs.list", nil)
	if err == nil || err.Error() != "Request timed out after 50ms: tabs.list" {
		t.Fatalf("err %v", err)
	}
	if f.hub.pendingCount() != 0 {
		t.Fatal("pending left")
	}
}

func TestDisconnectAndReconnectReject(t *testing.T) {
	f := newFixture(t, Config{})
	e := connected(t, f)
	errc := make(chan error, 1)
	go func() { _, err := f.hub.Request("a", nil); errc <- err }()
	if _, err := e.read(); err != nil {
		t.Fatal(err)
	}
	// A second extension replaces the first.
	tok, _ := f.hub.Token(context.Background()).(string)
	e2, err := f.dial(t, tok)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-errc; err == nil || err.Error() != "Chrome extension reconnected" {
		t.Fatalf("err %v", err)
	}
	if _, err := e.read(); err == nil {
		t.Fatal("the replaced socket stays open")
	}
	waitFor(t, "connected", f.hub.Connected)
	go func() { _, err := f.hub.Request("b", nil); errc <- err }()
	if _, err := e2.read(); err != nil {
		t.Fatal(err)
	}
	e2.conn.Close(websocket.StatusNormalClosure, "")
	if err := <-errc; err == nil || err.Error() != "Chrome extension disconnected" {
		t.Fatalf("err %v", err)
	}
	waitFor(t, "disconnected", func() bool { return !f.hub.Connected() })
}

// Two browsers with the extension (or the store's copy beside one added by
// hand): Alma stays with the one it works with, instead of each new socket
// taking it from the other.
func TestOneCopyAtATime(t *testing.T) {
	const x, y = "chrome-extension://xxxx", "chrome-extension://yyyy"
	const edge = chromeAgent + " Edg/140.0.0.0"
	cfg := Config{DataDir: t.TempDir(), PublicPort: 24001}
	f := newFixture(t, cfg)
	tok, _ := f.hub.Token(context.Background()).(string)
	dial := func(f *fixture, query, origin string) (*ext, int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		u := "ws" + strings.TrimPrefix(f.srv.URL, "http") + WSPath + "?token=" + tok + query
		c, res, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
		if err != nil {
			if res == nil {
				t.Fatal(err)
			}
			return nil, res.StatusCode
		}
		return &ext{t: t, conn: c}, 0
	}
	config := func(f *fixture, instance, origin, agent string) string {
		req := httptest.NewRequest("GET", "/api/browser-relay/config"+instance, nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("User-Agent", agent)
		rec := httptest.NewRecorder()
		f.hub.Config(rec, req)
		return strings.Replace(rec.Body.String(), tok, "T", 1)
	}
	const free = `{"port":24001,"token":"T"}`
	is := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}
	answers := func(what string, f *fixture, e *ext) {
		t.Helper()
		got := make(chan error, 1)
		go func() { _, err := f.hub.Request("tabs.list", nil); got <- err }()
		m, err := e.read()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		e.send(`{"id":"` + m.Val("id").(string) + `","result":[]}`)
		if err := <-got; err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}

	is("nobody there", config(f, "?instance=a", x, chromeAgent), free)
	a, _ := dial(f, "&instance=a", x)
	waitFor(t, "a", f.hub.Connected)
	a.hello("2.1.0", edge)
	waitFor(t, "a's hello", func() bool { return strings.Contains(f.about(), "Edge") })
	is("the same", config(f, "?instance=a", x, edge), free)
	is("another browser", config(f, "?instance=b", x, chromeAgent), `{"port":24001,"token":"T","busy":true,"browser":"Microsoft Edge"}`)
	is("another copy in the same browser", config(f, "?instance=b", y, edge), `{"port":24001,"token":"T","busy":true}`)
	is("one that doesn't ask", config(f, "", y, chromeAgent), free)
	for what, q := range map[string][2]string{"another": {"&instance=b", x}, "one from before 2.1, elsewhere": {"", y}} {
		if _, code := dial(f, q[0], q[1]); code != http.StatusConflict {
			t.Errorf("%s got in: %d", what, code)
		}
	}
	answers("a, after others tried", f, a)

	// The same copy again (its worker was stopped): the new socket is it.
	a2, _ := dial(f, "&instance=a", x)
	if _, err := a.read(); err == nil {
		t.Fatal("a's old socket stays open")
	}
	answers("a, back", f, a2)

	// The user picks the other browser.
	b, code := dial(f, "&instance=b&take=1", x)
	if b == nil {
		t.Fatalf("not taken: %d", code)
	}
	if _, err := a2.read(); err == nil {
		t.Fatal("a stays open")
	}
	b.hello("2.1.0", chromeAgent)
	answers("b, chosen", f, b)
	is("a, now", config(f, "?instance=a", x, edge), `{"port":24001,"token":"T","busy":true,"browser":"Google Chrome"}`)
	waitFor(t, "the note of b", func() bool {
		s, _ := os.ReadFile(filepath.Join(cfg.DataDir, "browser-extension.json"))
		return strings.Contains(string(s), `"instance":"b"`)
	})

	// Gone for a moment, or Alma started anew: b's place is kept a while.
	b.conn.Close(websocket.StatusNormalClosure, "")
	waitFor(t, "b gone", func() bool { return !f.hub.Connected() })
	g := newFixture(t, Config{DataDir: cfg.DataDir, PublicPort: 24001, Settings: f.set})
	for _, f := range []*fixture{f, g} {
		is("a, while b may come back", config(f, "?instance=a", x, edge), `{"port":24001,"token":"T","busy":true,"browser":"Google Chrome"}`)
		is("b", config(f, "?instance=b", x, chromeAgent), free)
	}
	time.Sleep(holdFor)
	for _, f := range []*fixture{f, g} {
		is("a, once b didn't", config(f, "?instance=a", x, edge), free)
	}
	if e, code := dial(f, "&instance=a", x); e == nil {
		t.Fatalf("a refused with b gone: %d", code)
	}
}

func TestUnconvertibleErrorHangs(t *testing.T) {
	f := newFixture(t, Config{})
	e := connected(t, f)
	go func() {
		m, _ := e.read()
		e.send(`{"id":"` + m.Val("id").(string) + `","error":{"message":{"toString":1}}}`)
	}()
	if _, err := f.hub.Request("x", nil); err != errHung {
		t.Fatalf("err %v", err)
	}
}

func TestQueryParam(t *testing.T) {
	cases := []struct {
		uri, want string
		ok        bool
	}{
		{"/ws/browser-relay", "", false},
		{"/ws/browser-relay?token=a+b%20c", "a b c", true},
		{"/ws/browser-relay?x=1&token=&token=z", "", true},
		{"/ws/browser-relay?tok%65n=q#token=r", "q", true},
		{"/ws/browser-relay?token=%zz%4", "%zz%4", true},
	}
	for _, c := range cases {
		got, ok := queryParam(c.uri, "token")
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %q %v", c.uri, got, ok)
		}
	}
}

func TestDecodeBase64(t *testing.T) {
	cases := map[string]string{
		"aGVsbG8=":   "hello",
		"aGVsbG8":    "hello",
		"aGVs bG8\n": "hello",
		"_-8":        "\xff\xef",
		"YQ==YQ==":   "a",
		"YWJ":        "ab",
		"YWJjZ":      "abc",
		"":           "",
		"!!!":        "",
	}
	for in, want := range cases {
		if got := string(decodeBase64(in)); got != want {
			t.Errorf("%q: %q want %q", in, got, want)
		}
	}
	png := []byte{0x89, 'P', 'N', 'G', 0, 1, 2, 255}
	if !bytes.Equal(decodeBase64(base64.StdEncoding.EncodeToString(png)), png) {
		t.Error("round trip")
	}
}

func TestBufferFrom(t *testing.T) {
	if b, err := bufferFrom([]any{1.0, 256.0, -1.0, "2", 3.7}); err != nil || !bytes.Equal(b, []byte{1, 0, 255, 2, 3}) {
		t.Fatalf("%v %v", b, err)
	}
	if _, err := bufferFrom(5.0); err == nil || !strings.HasSuffix(err.Error(), "Received type number (5)") {
		t.Fatal(err)
	}
	if _, err := bufferFrom(true); err == nil || !strings.HasSuffix(err.Error(), "Received type boolean (true)") {
		t.Fatal(err)
	}
}

func TestJSHelpers(t *testing.T) {
	o := jsonx.NewObject()
	o.Set("toString", 1.0)
	if _, ok := jsString(o); ok {
		t.Fatal("toString object")
	}
	if s, _ := jsString([]any{1.0, nil, "a"}); s != "1,,a" {
		t.Fatal(s)
	}
	if s, _ := jsString(undefinedV); s != "undefined" {
		t.Fatal(s)
	}
	if !strictEq(1.0, 1.0) || strictEq(1.0, "1") || strictEq(jsonx.NewObject(), jsonx.NewObject()) {
		t.Fatal("strictEq")
	}
	e := jsonx.NewObject()
	e.Set("code", 1.0)
	if m, _ := errorMessage(e); m != `{"code":1}` {
		t.Fatal(m)
	}
	if _, err := readProp(nil, "success"); err == nil || err.Error() != "Cannot read properties of null (reading 'success')" {
		t.Fatal(err)
	}
}

func TestCopyExtension(t *testing.T) {
	home := t.TempDir()
	src := t.TempDir()
	os.WriteFile(filepath.Join(src, "manifest.json"), []byte("{}"), 0o644)
	os.MkdirAll(filepath.Join(src, "js"), 0o755)
	os.WriteFile(filepath.Join(src, "js", "a.js"), []byte("x"), 0o644)
	f := newFixture(t, Config{
		Home:            func() (string, error) { return home, nil },
		ExtensionSource: func(context.Context) (string, error) { return src, nil },
	})
	p, err := f.hub.ExtensionPath(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if p != extensionDir(runtime.GOOS, home, "") {
		t.Fatal(p)
	}
	if b, _ := os.ReadFile(filepath.Join(p, "js", "a.js")); string(b) != "x" {
		t.Fatal("copied")
	}
	cfg, _ := os.ReadFile(filepath.Join(p, "config.json"))
	tok, _ := f.hub.Token(context.Background()).(string)
	if string(cfg) != "{\n  \"port\": 24001,\n  \"token\": \""+tok+"\"\n}" {
		t.Fatalf("config %s", cfg)
	}
	// A missing bundle is the install error.
	g := newFixture(t, Config{
		Home:            func() (string, error) { return t.TempDir(), nil },
		ExtensionSource: func(context.Context) (string, error) { return "/nonexistent-b37", nil },
	})
	if _, err := g.hub.ExtensionPath(context.Background()); err == nil || err.Error() != "The Chrome extension is missing from this install (looked in /nonexistent-b37)" {
		t.Fatal(err)
	}
}

func TestServeNode(t *testing.T) {
	f := newFixture(t, Config{})
	call := func(body string) (int, string) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", NodeBridgePath, strings.NewReader(body))
		f.hub.ServeNode(w, r)
		return w.Code, strings.TrimSpace(w.Body.String())
	}
	if c, b := call(`{"op":"request","method":"tabs.list"}`); c != 200 || b != `{"error":"Chrome extension is not connected"}` {
		t.Fatal(c, b)
	}
	if c, b := call(`{"op":"state"}`); c != 200 || b != `{"seq":0,"connected":false,"attachedTabs":[]}` {
		t.Fatal(c, b)
	}
	if c, b := call(`{"op":"token"}`); c != 200 || !strings.HasPrefix(b, `{"token":"`) {
		t.Fatal(c, b)
	}
	if c, _ := call(`{"op":"nope"}`); c != 400 {
		t.Fatal(c)
	}
	e := connected(t, f)
	go func() {
		m, _ := e.read()
		e.send(`{"id":"` + m.Val("id").(string) + `","result":{"ok":true}}`)
	}()
	if c, b := call(`{"op":"request","method":"dom.click","params":{"tabId":1}}`); c != 200 || b != `{"result":{"ok":true}}` {
		t.Fatal(c, b)
	}
}

func TestExtensionDir(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	legacy := filepath.Join(home, "astra-app", "chrome-extension")
	for _, goos := range []string{"darwin", "windows"} {
		if got := extensionDir(goos, home, data); got != legacy {
			t.Fatal(goos, got)
		}
	}
	if got := extensionDir("linux", home, data); got != filepath.Join(data, "chrome-extension") {
		t.Fatal(got)
	}
	os.MkdirAll(legacy, 0o755)
	os.WriteFile(filepath.Join(legacy, "manifest.json"), []byte("{}"), 0o644)
	if got := extensionDir("linux", home, data); got != legacy {
		t.Fatal(got)
	}
}

func TestHeartbeatKeepsAliveAndEvictsUnresponsive(t *testing.T) {
	// 1. Live extension replies pong to server-initiated ping and stays connected.
	fAlive := newFixture(t, Config{
		HeartbeatInterval: 30 * time.Millisecond,
		PongTimeout:       80 * time.Millisecond,
		LivenessTimeout:   200 * time.Millisecond,
	})
	eAlive := connected(t, fAlive)
	pongs := make(chan struct{}, 4)
	go func() {
		for {
			m, err := eAlive.read()
			if err != nil {
				return
			}
			if m.Val("type") == "ping" {
				eAlive.send(`{"type":"pong"}`)
				select {
				case pongs <- struct{}{}:
				default:
				}
			}
		}
	}()
	select {
	case <-pongs:
	case <-time.After(2 * time.Second):
		t.Fatal("expected server heartbeat ping")
	}
	time.Sleep(100 * time.Millisecond)
	if !fAlive.hub.Connected() {
		t.Fatal("live extension replying to ping should stay connected")
	}

	// 2. Half-open / frozen extension ignores pings: hub evicts it, rejects pending,
	//    and subsequent requests fail immediately without waiting 30s.
	fDead := newFixture(t, Config{
		Timeout:           5 * time.Second,
		HeartbeatInterval: 25 * time.Millisecond,
		PongTimeout:       50 * time.Millisecond,
		LivenessTimeout:   150 * time.Millisecond,
	})
	_ = connected(t, fDead)
	errc := make(chan error, 1)
	go func() { _, err := fDead.hub.Request("tabs.list", nil); errc <- err }()
	select {
	case err := <-errc:
		if err == nil || !strings.Contains(err.Error(), "unresponsive") {
			t.Fatalf("expected unresponsive error on dead socket, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending request on dead socket was not rejected by liveness monitor")
	}
	if fDead.hub.Connected() {
		t.Fatal("stale socket must report connected=false")
	}
	start := time.Now()
	if _, err := fDead.hub.Request("tabs.list", nil); err == nil || err.Error() != "Chrome extension is not connected" {
		t.Fatalf("subsequent request after eviction: %v", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("subsequent request took too long: %v", time.Since(start))
	}
}

func TestStaleClockEvictedImmediatelyOnStatusAndRequest(t *testing.T) {
	var mu sync.Mutex
	cur := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	now := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return cur
	}
	advance := func(d time.Duration) {
		mu.Lock()
		cur = cur.Add(d)
		mu.Unlock()
	}

	f := newFixture(t, Config{
		Timeout:           5 * time.Second,
		HeartbeatInterval: -1,
		LivenessTimeout:   45 * time.Second,
		Now:               now,
	})
	_ = connected(t, f)
	if !f.hub.Connected() {
		t.Fatal("expected connected initially")
	}
	advance(46 * time.Second)
	if f.hub.Connected() {
		t.Fatal("stale connection past LivenessTimeout must report connected=false immediately")
	}
	if _, err := f.hub.Request("tabs.list", nil); err == nil || err.Error() != "Chrome extension is not connected" {
		t.Fatalf("request after stale eviction: %v", err)
	}
}

func TestTimeoutTriggersLivenessProbeAndEvictsDeadSocket(t *testing.T) {
	// Dead socket: first request times out, probe fails within ProbeTimeout,
	// socket is evicted so next request fails immediately instead of hanging again.
	f := newFixture(t, Config{
		Timeout:           40 * time.Millisecond,
		HeartbeatInterval: 10 * time.Second,
		PongTimeout:       10 * time.Second,
		LivenessTimeout:   30 * time.Second,
		ProbeTimeout:      40 * time.Millisecond,
	})
	_ = connected(t, f)
	_, err := f.hub.Request("tabs.list", nil)
	if err == nil || err.Error() != "Request timed out after 40ms: tabs.list" {
		t.Fatalf("first timeout err: %v", err)
	}
	waitFor(t, "eviction after failed probe", func() bool { return !f.hub.Connected() })
	if _, err := f.hub.Request("tabs.list", nil); err == nil || err.Error() != "Chrome extension is not connected" {
		t.Fatalf("second request after probe eviction: %v", err)
	}

	// Live slow socket: command times out, but extension answers the ping probe,
	// so the connection stays open.
	fSlow := newFixture(t, Config{
		Timeout:           40 * time.Millisecond,
		HeartbeatInterval: 10 * time.Second,
		PongTimeout:       10 * time.Second,
		LivenessTimeout:   30 * time.Second,
		ProbeTimeout:      200 * time.Millisecond,
	})
	eSlow := connected(t, fSlow)
	probed := make(chan struct{}, 2)
	go func() {
		for {
			m, err := eSlow.read()
			if err != nil {
				return
			}
			if m.Val("type") == "ping" {
				eSlow.send(`{"type":"pong"}`)
				select {
				case probed <- struct{}{}:
				default:
				}
			}
		}
	}()
	if _, err := fSlow.hub.Request("cdp.send", nil); err == nil || !strings.Contains(err.Error(), "Request timed out") {
		t.Fatalf("slow timeout err: %v", err)
	}
	select {
	case <-probed:
	case <-time.After(2 * time.Second):
		t.Fatal("expected liveness probe ping after request timeout")
	}
	time.Sleep(250 * time.Millisecond)
	if !fSlow.hub.Connected() {
		t.Fatal("live extension that answered probe pong must remain connected")
	}
}

func TestTabsClosePrunesAttachedTabsImmediately(t *testing.T) {
	var mu sync.Mutex
	var lastPushed string
	f := newFixture(t, Config{PushState: func(_ context.Context, s *jsonx.Object) error {
		mu.Lock()
		lastPushed = string(jsonx.Marshal(s.Val("attachedTabs")))
		mu.Unlock()
		return nil
	}})
	e := connected(t, f)
	e.send(`{"type":"status","attachedTabs":[757718892,999]}`)
	waitFor(t, "initial attachedTabs", func() bool {
		return string(jsonx.Marshal(f.hub.AttachedTabs())) == "[757718892,999]"
	})

	// Extension answers tabs.close WITHOUT sending an async status frame:
	// the hub must still prune 757718892 immediately before Request returns.
	go func() {
		m, err := e.read()
		if err != nil {
			return
		}
		e.send(`{"id":"` + m.Val("id").(string) + `","result":{"success":true,"tabId":757718892}}`)
	}()
	params := jsonx.NewObject()
	params.Set("tabId", 757718892.0)
	if _, err := f.hub.Request("tabs.close", params); err != nil {
		t.Fatalf("tabs.close: %v", err)
	}
	if got := string(jsonx.Marshal(f.hub.AttachedTabs())); got != "[999]" {
		t.Fatalf("attachedTabs after tabs.close = %s, want [999]", got)
	}
	waitFor(t, "pushed pruned attachedTabs", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return lastPushed == "[999]"
	})
}

func TestPreSendValidationRejectsClosingSocketImmediately(t *testing.T) {
	f := newFixture(t, Config{
		Timeout:           5 * time.Second,
		HeartbeatInterval: -1,
		LivenessTimeout:   -1,
	})
	_ = connected(t, f)
	f.hub.mu.Lock()
	c := f.hub.cur
	f.hub.mu.Unlock()
	if c == nil {
		t.Fatal("expected active client")
	}
	// Mark client closing (simulating writeLoop failure before disconnect callback finishes).
	c.mu.Lock()
	c.closing = true
	c.mu.Unlock()

	start := time.Now()
	if _, err := f.hub.Request("tabs.list", nil); err == nil || err.Error() != "Chrome extension is not connected" {
		t.Fatalf("expected immediate not-connected error, got %v", err)
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("pre-send check should fail immediately, took %v", time.Since(start))
	}
	if f.hub.Connected() {
		t.Fatal("closing socket must be evicted and report connected=false")
	}
}
