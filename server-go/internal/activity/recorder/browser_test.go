package recorder

import (
	"encoding/json"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestParseFrontWindow(t *testing.T) {
	for _, c := range []struct {
		out  string
		want *frontWindow
	}{
		{`{"bundleId":"org.mozilla.firefox","windowTitle":" A \n\t B ","browser":true,"url":"HTTPS://x.test/p","title":" Page  one "}`,
			&frontWindow{windowTitle: "A B", browser: true, url: "HTTPS://x.test/p", title: "Page one"}},
		{`{"bundleId":"org.mozilla.firefox","browser":"yes","url":"file:///etc/hosts","windowTitle":7}`, &frontWindow{}},
		{`{"bundleId":"com.other.app","windowTitle":"Elsewhere"}`, nil}, // focus moved
		{`{"trusted":false}`, nil}, // no focused app / no permission
		{`[1]`, nil},
		{`null`, nil},
		{`not json`, nil},
		{``, nil},
	} {
		got := parseFrontWindow(c.out, "org.mozilla.firefox")
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("parseFrontWindow(%s) = %+v, want %+v", c.out, got, c.want)
		}
	}
	// browserAppleScript.test.ts's cases.
	for _, c := range []struct {
		out, bundle string
		want        *frontWindow
	}{
		{`{"bundleId":"dev.kite.browser","browser":true,"windowTitle":"Kaze","url":"https://example.com/a","title":"Example  A\n"}`, "dev.kite.browser",
			&frontWindow{windowTitle: "Kaze", browser: true, url: "https://example.com/a", title: "Example A"}},
		{`{"bundleId":"com.microsoft.VSCode","windowTitle":"main.go — alma"}`, "com.microsoft.VSCode", &frontWindow{windowTitle: "main.go — alma"}},
		{`{"bundleId":"org.mozilla.firefox","browser":true,"url":"about:blank"}`, "org.mozilla.firefox", &frontWindow{browser: true}},
		{`{"bundleId":"com.apple.finder","windowTitle":"Downloads"}`, "dev.kite.browser", nil},
		{`{"trusted":false}`, "dev.kite.browser", nil},
		{`not json`, "dev.kite.browser", nil},
	} {
		got := parseFrontWindow(c.out, c.bundle)
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("parseFrontWindow(%s) = %+v, want %+v", c.out, got, c.want)
		}
	}
	if hasHTTPPrefixFold("httpſ://x") || !hasHTTPPrefixFold("Http://x") || hasHTTPPrefixFold("http:/") {
		t.Error("hasHTTPPrefixFold")
	}
}

// axHelper is a stand-in for the alma-browser-tab helper: every request is
// logged, an "ax:" request is answered with the reply in ax.json, a script
// with an empty tab.
type axHelper struct {
	t   *testing.T
	dir string
}

func newAXHelper(t *testing.T) *axHelper {
	a := &axHelper{t: t, dir: t.TempDir()}
	a.reply(map[string]any{})
	return a
}

func (a *axHelper) binary() string {
	return writeScript(a.t, a.dir, "tab", `while IFS= read -r line; do
  printf '%s\n' "$line" >> "`+a.dir+`/requests"
  case "$line" in
    ax:*) cat "`+a.dir+`/ax.json" ;;
    *) printf '{"ok":true,"out":""}\n' ;;
  esac
done`)
}

// reply sets the next "ax:" answer: the helper's frontWindow dictionary.
func (a *axHelper) reply(info map[string]any) {
	inner, _ := json.Marshal(info)
	line, _ := json.Marshal(map[string]any{"ok": true, "out": string(inner)})
	if err := os.WriteFile(filepath.Join(a.dir, "ax.json"), append(line, '\n'), 0o644); err != nil {
		a.t.Fatal(err)
	}
}

func (a *axHelper) requests() []string {
	b, _ := os.ReadFile(filepath.Join(a.dir, "requests"))
	return strings.Fields(string(b))
}

func (h *harness) poll() {
	h.r.mu.Lock()
	h.r.pollBrowserVisit()
	h.r.mu.Unlock()
	h.settle()
}

func TestFrontWindowOverAccessibility(t *testing.T) {
	ax := newAXHelper(t)
	h := newHarness(t, func(c *jsonx.Object) { c.Set("browserPollIntervalMs", 3600000.0) }, func(o *Options) {
		o.BrowserTabBinary = ax.binary()
	})
	h.r.Start()
	h.settle()
	events := func() []string {
		return h.rows(`SELECT kind, app_name, data FROM activity_events WHERE kind IN ('browser_visit','window_title') ORDER BY rowid`)
	}

	// A browser AppleScript can't read (Firefox): URL + page title over AX.
	h.input("app_focus", "bundleId", "org.mozilla.firefox", "appName", "Firefox")
	ax.reply(map[string]any{"bundleId": "org.mozilla.firefox", "windowTitle": "Docs — Firefox", "browser": true, "url": "https://docs.test/a", "title": " Docs \n page "})
	h.poll()
	h.poll() // the same page: no new rows
	// No page title: the window's title stands in.
	ax.reply(map[string]any{"bundleId": "org.mozilla.firefox", "windowTitle": "Untitled — Firefox", "browser": true, "url": "https://docs.test/b"})
	h.poll()
	// A browser whose page could not be read: its window title, source window.
	ax.reply(map[string]any{"bundleId": "org.mozilla.firefox", "windowTitle": "New Tab", "browser": true})
	h.poll()

	// Any other app: its window title, once per change.
	h.input("app_focus", "bundleId", "com.apple.Notes", "appName", "Notes")
	ax.reply(map[string]any{"bundleId": "com.apple.Notes", "windowTitle": "Shopping list"})
	h.poll()
	h.poll()
	// Focus moved on before the read: nothing.
	ax.reply(map[string]any{"bundleId": "com.apple.TextEdit", "windowTitle": "Elsewhere"})
	h.poll()
	// No title (or no Accessibility permission): nothing.
	ax.reply(map[string]any{"trusted": false})
	h.poll()

	want := []string{
		`browser_visit|Firefox|{"url":"https://docs.test/a","title":"Docs page","bundleId":"org.mozilla.firefox"}`,
		`window_title|Firefox|{"title":"Docs page","bundleId":"org.mozilla.firefox","source":"browser"}`,
		`browser_visit|Firefox|{"url":"https://docs.test/b","title":"Untitled — Firefox","bundleId":"org.mozilla.firefox"}`,
		`window_title|Firefox|{"title":"Untitled — Firefox","bundleId":"org.mozilla.firefox","source":"browser"}`,
		`window_title|Firefox|{"title":"New Tab","bundleId":"org.mozilla.firefox","source":"window"}`,
		`window_title|Notes|{"title":"Shopping list","bundleId":"com.apple.Notes","source":"window"}`,
	}
	if got := events(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("events:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The next snapshot of Notes carries its window title.
	h.scr.set(color.RGBA{200, 10, 10, 255}, image.Rect(0, 0, 100, 100))
	h.clock.advance(4 * time.Second)
	h.input("click")
	if got := h.rows(`SELECT window_title FROM activity_snapshots ORDER BY timestamp DESC, rowid DESC LIMIT 1`); len(got) != 1 || got[0] != "Shopping list" {
		t.Fatalf("snapshot window title %v", got)
	}

	// Chrome scripts over AppleScript; once its Automation was refused, AX.
	h.input("app_focus", "bundleId", "com.google.Chrome", "appName", "Google Chrome")
	h.poll()
	h.r.mu.Lock()
	h.r.browserPollDisabled["com.google.Chrome"] = true
	h.r.mu.Unlock()
	ax.reply(map[string]any{"bundleId": "com.google.Chrome", "windowTitle": "x", "browser": true, "url": "https://chrome.test/"})
	h.poll()
	reqs := ax.requests()
	wantReq := []string{"ax:org.mozilla.firefox", "ax:org.mozilla.firefox", "ax:org.mozilla.firefox", "ax:org.mozilla.firefox",
		"ax:com.apple.Notes", "ax:com.apple.Notes", "ax:com.apple.Notes", "ax:com.apple.Notes", "", "ax:com.google.Chrome"}
	if len(reqs) != len(wantReq) {
		t.Fatalf("requests %q", reqs)
	}
	for i, w := range wantReq {
		if w == "" {
			if strings.HasPrefix(reqs[i], "ax:") {
				t.Fatalf("request %d = %q, want a script", i, reqs[i])
			}
		} else if reqs[i] != w {
			t.Fatalf("request %d = %q, want %q", i, reqs[i], w)
		}
	}
	if n := h.count(`SELECT COUNT(*) FROM activity_events WHERE kind='browser_visit' AND data LIKE '%chrome.test%'`); n != 1 {
		t.Fatalf("chrome over AX: %d", n)
	}

	// Stopping forgets the window title.
	h.r.Stop()
	h.settle()
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	if h.r.lastWindowTitle != nil || h.r.lastBrowserVisit != nil {
		t.Fatal("last titles survive stop")
	}
}

// osascript (no helper) reads only scriptable browsers: another app is not
// polled at all.
func TestFrontWindowNeedsHelper(t *testing.T) {
	h := newHarness(t, nil, nil)
	h.r.Start()
	h.settle()
	h.input("app_focus", "bundleId", "com.apple.Notes", "appName", "Notes")
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	h.r.browserRunner = osascriptRunner{}
	h.r.pollBrowserVisit()
	if h.r.browserPollInFlight {
		t.Fatal("osascript was asked for a window title")
	}
}

// A front-window read that times out is an error (pollFrontWindow backs
// off); the stuck helper is restarted.
func TestFrontWindowTimeout(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, func(c *jsonx.Object) { c.Set("browserPollIntervalMs", 3600000.0) }, func(o *Options) {
		o.BrowserTabBinary = writeScript(t, dir, "tab", `while IFS= read -r line; do :; done`)
	})
	h.r.Start()
	h.settle()
	h.input("app_focus", "bundleId", "com.apple.Notes", "appName", "Notes")
	h.r.mu.Lock()
	helper := h.r.browserRunner.(*helperRunner)
	h.r.mu.Unlock()
	win, err := helper.frontWindow("com.apple.Notes", 50*time.Millisecond)
	if win != nil || err == nil || err.Error() != "AppleScript timed out after 50ms" {
		t.Fatalf("frontWindow = %v, %v", win, err)
	}
	helper.mu.Lock()
	gone := helper.proc == nil
	helper.mu.Unlock()
	if !gone {
		t.Fatal("a stuck helper was kept")
	}
}

// A failing front-window read is not asked again at the next poll: the
// wait doubles from 30s with each failure in a row (capped at 10 minutes),
// and a read that works ends it.
func TestFrontWindowBackoff(t *testing.T) {
	ax := newAXHelper(t)
	h := newHarness(t, func(c *jsonx.Object) { c.Set("browserPollIntervalMs", 3600000.0) }, func(o *Options) {
		o.BrowserTabBinary = ax.binary()
	})
	h.r.Start()
	h.settle()
	fail := func() {
		if err := os.WriteFile(filepath.Join(ax.dir, "ax.json"), []byte(`{"ok":false,"code":0,"error":"busy"}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	asked := func() int { return len(ax.requests()) }
	h.input("app_focus", "bundleId", "com.apple.Notes", "appName", "Notes")
	fail()
	h.poll()
	if asked() != 1 || !h.logged("(failure 1, next try in 30s)") {
		t.Fatalf("first failure: %d requests, logs %v", asked(), h.logs)
	}
	keepSession := func(d time.Duration) {
		h.clock.advance(d)
		h.settle()
		h.input("click") // the session stays open
	}
	keepSession(29 * time.Second)
	h.poll()
	if asked() != 1 {
		t.Fatalf("asked again inside the backoff: %d", asked())
	}
	keepSession(2 * time.Second)
	h.poll()
	if asked() != 2 || !h.logged("(failure 2, next try in 1m0s)") {
		t.Fatalf("second try: %d requests, logs %v", asked(), h.logs)
	}
	keepSession(45 * time.Second)
	h.poll()
	if asked() != 2 {
		t.Fatalf("asked again inside the doubled backoff: %d", asked())
	}
	keepSession(20 * time.Second)
	ax.reply(map[string]any{"bundleId": "com.apple.Notes", "windowTitle": "Shopping list"})
	h.poll()
	if asked() != 3 || !h.logged("front window reads back after 2 failures") {
		t.Fatalf("recovery: %d requests, logs %v", asked(), h.logs)
	}
	h.poll()
	if asked() != 4 {
		t.Fatalf("a working read still backs off: %d", asked())
	}
	for n, want := range map[int]time.Duration{1: 30 * time.Second, 2: time.Minute, 5: 8 * time.Minute, 6: 10 * time.Minute, 40: 10 * time.Minute} {
		if got := frontWindowBackoff(n); got != want {
			t.Fatalf("frontWindowBackoff(%d) = %v, want %v", n, got, want)
		}
	}
}

func TestHelperEnvStripsBundleID(t *testing.T) {
	got := helperEnv([]string{"PATH=/bin", "__CFBundleIdentifier=me.cyberkiller1999.astra.desk", "HOME=/tmp"})
	for _, kv := range got {
		if strings.HasPrefix(kv, "__CFBundleIdentifier=") {
			t.Fatalf("bundle id survived: %v", got)
		}
	}
	t.Setenv("__CFBundleIdentifier", "me.cyberkiller1999.astra.desk")
	t.Setenv("ALMA_HELPER_ENV_CHECK", "ok")
	fromOS := helperEnv(nil)
	var sawCheck bool
	for _, kv := range fromOS {
		if strings.HasPrefix(kv, "__CFBundleIdentifier=") {
			t.Fatalf("nil helperEnv kept bundle id: %v", kv)
		}
		if kv == "ALMA_HELPER_ENV_CHECK=ok" {
			sawCheck = true
		}
	}
	if !sawCheck {
		t.Fatal("nil helperEnv lost ambient env")
	}
}
