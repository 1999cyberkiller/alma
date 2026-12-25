package herdr

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The cases of electron/herdr/open-url.test.ts, and the B100 routes over
// a bridge as go-b88-bridge.ts answers.

func TestOpenableURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://claude.ai/artifact/x":  "https://claude.ai/artifact/x",
		" http://localhost:3000 ":       "http://localhost:3000/",
		"https://Example.COM:443/a?b=1": "https://example.com/a?b=1",
	} {
		if got, ok, bad := openableURL(raw); !ok || bad || got != want {
			t.Errorf("%q: %q %v %v", raw, got, ok, bad)
		}
	}
	for _, raw := range []any{"file:///etc/passwd", "javascript:alert(1)", "-a Calculator", 42, nil, "", "mailto:x@y", "https://a.b/" + strings.Repeat("x", 8192)} {
		if _, ok, bad := openableURL(raw); ok || !bad {
			t.Errorf("%v: not refused", raw)
		}
	}
	// What only WHATWG can say is Node's.
	for _, raw := range []string{"http:example.com", "https://a b.c/", "https://ü.de/", "https://a.b/#x", "\x01https://a.b/", "HTTPS://a.b/"} {
		if _, ok, bad := openableURL(raw); ok || bad {
			t.Errorf("%q: judged in Go", raw)
		}
	}
}

func win(id float64, app, title string, focused bool, bundle string) windowRow {
	return windowRow{id: id, app: app, title: title, focused: focused, bundleID: bundle}
}

// urlDeps is a computer whose window list goes through frames (the last
// repeats; nil is null), one per look.
func urlDeps(frames [][]windowRow, platform string) (*openURLDeps, *[]string) {
	var t time.Time
	i := 0
	launched := &[]string{}
	return &openURLDeps{
		platform: platform,
		launch:   func(u string) error { *launched = append(*launched, u); return nil },
		windows: func() ([]windowRow, bool) {
			f := frames[min(i, len(frames)-1)]
			i++
			return f, f != nil
		},
		sleep: func(ms int) { t = t.Add(time.Duration(ms) * time.Millisecond) },
		now:   func() time.Time { return t },
	}, launched
}

func TestOpenURLHere(t *testing.T) {
	alma := func(focused bool) windowRow {
		return win(1, "Astra", "Astra", focused, "me.cyberkiller1999.astra.desk")
	}
	chrome := func(title string, focused bool) windowRow {
		return win(7, "Google Chrome", title, focused, "com.google.Chrome")
	}
	d, launched := urlDeps([][]windowRow{
		{alma(true), chrome("GitHub", false)},
		{alma(true), chrome("GitHub", false)},
		{chrome("GitHub", true), alma(false)},
		{chrome("Artifact", true), alma(false)},
	}, "darwin")
	w, err := openURLHere("https://claude.ai/artifact/x", *d)
	if err != nil || w == nil || jsonx.MarshalString(w.object()) != `{"id":7,"app":"Google Chrome","title":"Artifact","bundleId":"com.google.Chrome"}` || len(*launched) != 1 {
		t.Fatalf("retitled: %+v %v %v", w, err, *launched)
	}
	d, _ = urlDeps([][]windowRow{{alma(true)}, {win(9, "Safari", "Start Page", true, "com.apple.Safari")}}, "darwin")
	if w, _ := openURLHere("https://a.b", *d); w == nil || w.id != 9 {
		t.Fatalf("new window: %+v", w)
	}
	safari := win(9, "Safari", "Same", true, "com.apple.Safari")
	d, _ = urlDeps([][]windowRow{{safari}, {safari}}, "darwin")
	if w, _ := openURLHere("https://a.b", *d); w == nil || w.id != 9 {
		t.Fatalf("settled: %+v", w)
	}
	d, _ = urlDeps([][]windowRow{{alma(true)}}, "darwin")
	if w, _ := openURLHere("https://a.b", *d); w != nil || d.now().Sub(time.Time{}) < openURLWaitMs*time.Millisecond {
		t.Fatalf("gave up: %+v %v", w, d.now())
	}
	d, launched = urlDeps([][]windowRow{nil}, "darwin")
	if w, _ := openURLHere("https://a.b", *d); w != nil || len(*launched) != 1 {
		t.Fatalf("no helper: %+v", w)
	}
	d, launched = urlDeps([][]windowRow{{win(3, "firefox", "x", true, "")}}, "linux")
	if w, _ := openURLHere("https://a.b", *d); w != nil || len(*launched) != 1 {
		t.Fatalf("linux: %+v", w)
	}
	d, _ = urlDeps([][]windowRow{nil}, "darwin")
	d.launch = func(string) error { return errors.New("spawn open ENOENT") }
	if _, err := openURLHere("https://a.b", *d); err == nil || err.Error() != "spawn open ENOENT" {
		t.Fatalf("launch error: %v", err)
	}
}

// b100Hub answers the setup, windows and chrome-open ops.
type b100Hub struct {
	setup  *jsonx.Object // nil: no setup in this session
	ok     bool
	rows   []any // nil: null
	chrome *jsonx.Object
	log    []string
}

func (f *b100Hub) hub(_ context.Context, op string, args *jsonx.Object) (*jsonx.Object, bool, error) {
	key := op
	if args != nil {
		key += " " + jsonx.MarshalString(args)
	}
	f.log = append(f.log, key)
	o := jsonx.NewObject()
	o.Set("found", true)
	switch op {
	case "state":
		o.Set("online", true)
		o.Set("why", nil)
	case "setup":
		if f.setup == nil {
			o.Set("has", false)
			break
		}
		o.Set("has", true)
		if args.Val("action") != "state" {
			o.Set("ok", f.ok)
		}
		o.Set("online", false)
		o.Set("state", jsonx.MarshalString(f.setup))
	case "windows":
		if f.rows == nil {
			o.Set("rows", nil)
		} else {
			o.Set("rows", f.rows)
		}
	case "chrome-open":
		for _, k := range f.chrome.Keys() {
			o.Set(k, f.chrome.Val(k))
		}
	}
	return o, true, nil
}

func TestB100Routes(t *testing.T) {
	f := &b100Hub{}
	var opened []string
	s := &Service{Hub: f.hub, launch: func(u string) error { opened = append(opened, u); return nil }}
	s.sleep = func(int) {}
	call := func(h func(*httptest.ResponseRecorder) error) (int, string) {
		t.Helper()
		w := httptest.NewRecorder()
		if err := h(w); err != nil {
			t.Fatalf("deferred: %v", err)
		}
		return w.Code, w.Body.String()
	}
	get := func(w *httptest.ResponseRecorder) error {
		return s.getSetup(w, httptest.NewRequest("GET", "/api/herdr/setup", nil), nil, false)
	}
	post := func(action string) func(*httptest.ResponseRecorder) error {
		return func(w *httptest.ResponseRecorder) error {
			return s.setupAction(action)(w, httptest.NewRequest("POST", "/api/herdr/setup/"+action, nil), nil, false)
		}
	}
	if code, b := call(get); code != 200 || b != `{"online":true,"phase":"unsupported"}` {
		t.Fatalf("unsupported get: %d %s", code, b)
	}
	if code, b := call(post("install")); code != 400 || b != `{"error":{"code":"unsupported","message":"not available in this session"}}` {
		t.Fatalf("unsupported install: %d %s", code, b)
	}
	f.setup = jsonx.NewObject()
	f.setup.Set("phase", "ready")
	f.setup.Set("online", "from state")
	if code, b := call(get); code != 200 || b != `{"online":"from state","phase":"ready"}` {
		t.Fatalf("get: %d %s", code, b)
	}
	f.setup.Delete("online")
	if code, b := call(post("start")); code != 502 || b != `{"online":false,"phase":"ready"}` {
		t.Fatalf("start failed: %d %s", code, b)
	}
	f.ok = true
	if code, b := call(post("install")); code != 200 || b != `{"online":false,"phase":"ready"}` {
		t.Fatalf("install: %d %s", code, b)
	}

	open := func(body string) func(*httptest.ResponseRecorder) error {
		return func(w *httptest.ResponseRecorder) error {
			r := httptest.NewRequest("POST", "/api/herdr/open-url", bytes.NewReader([]byte(body)))
			r.Header.Set("Content-Type", "application/json")
			return s.openURL(w, r, []byte(body), false)
		}
	}
	for _, body := range []string{`{}`, `{"url":"file:///etc/passwd"}`, `{"url":5}`} {
		if code, b := call(open(body)); code != 400 || b != `{"error":{"code":"bad_request","message":"expected {url} with an http(s) link"}}` {
			t.Fatalf("%s: %d %s", body, code, b)
		}
	}
	if len(opened) != 0 {
		t.Fatalf("refusals opened %v", opened)
	}
	if code, b := call(open(`{"url":" https://a.test "}`)); code != 200 || b != `{"ok":true}` || len(opened) != 1 || opened[0] != "https://a.test/" {
		t.Fatalf("open: %d %s %v", code, b, opened)
	}
	f.chrome = jsonx.NewObject()
	f.chrome.Set("connected", true)
	f.chrome.Set("tabId", float64(12))
	if code, b := call(open(`{"url":"https://a.test/x","chrome":true}`)); code != 200 || b != `{"ok":true,"chrome":{"tabId":12}}` || len(opened) != 1 {
		t.Fatalf("chrome: %d %s %v", code, b, opened)
	}
	f.chrome = jsonx.NewObject()
	f.chrome.Set("error", "relay gone")
	if code, b := call(open(`{"url":"https://a.test/x","chrome":true}`)); code != 200 || b != `{"ok":true}` || len(opened) != 2 {
		t.Fatalf("chrome fallback: %d %s %v", code, b, opened)
	}
	s.launch = func(string) error { return errors.New("Command failed: open https://a.test/\nboom") }
	if code, b := call(open(`{"url":"https://a.test/"}`)); code != 500 || b != `{"error":{"code":"open_failed","message":"Command failed: open https://a.test/\nboom"}}` {
		t.Fatalf("failed: %d %s", code, b)
	}
	// Node's to judge: a URL Go cannot vouch for, a body express reads otherwise.
	for _, body := range []string{`{"url":"http:example.com"}`, `[1]`} {
		r := httptest.NewRequest("POST", "/api/herdr/open-url", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if err := s.openURL(httptest.NewRecorder(), r, []byte(body), false); err == nil {
			t.Errorf("%s served", body)
		}
	}
}
