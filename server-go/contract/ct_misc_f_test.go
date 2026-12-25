//go:build contract

package contract

import (
	"bytes"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAlmaVitals(t *testing.T) {
	c := newClient(t)
	vitalsShape := obj{"fatigue": "number", "level": "string", "isNight": "bool", "mood": "string|null", "energy": "number", "valence": "number", "updated": "string|null"}
	// route: GET /api/alma/vitals
	v := c.get("/api/alma/vitals").Want(200).Obj()
	assertShape(t, "vitals", v, vitalsShape)
	if l := str(v["level"]); l != "awake" && l != "tired" && l != "sleepy" && l != "sleeping" {
		t.Fatalf("vitals level %q", l)
	}

	// A fresh base emotion in the server's home shows through.
	home := ctSandboxHome(t, c)
	file := filepath.Join(home, ".config", "astra-app", "emotions", "base.md")
	if _, err := os.Stat(file); err == nil {
		t.Skip("base.md already exists in the sandbox")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	if err := os.WriteFile(file, []byte("---\nmood: ct-calm\nenergy: 3\nvalence: 9\nupdated: "+now+"\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(file) })
	v = c.get("/api/alma/vitals").Want(200).Obj()
	assertShape(t, "vitals with base emotion", v, obj{"mood": "ct-calm", "energy": 3.0, "valence": 9.0, "updated": now})
}

func TestBrowserRelayConfig(t *testing.T) {
	c := newClient(t)
	// route: GET /api/browser-relay/config
	r := c.get("/api/browser-relay/config").Want(200).Obj()
	assertShape(t, "relay config", r, obj{"port": "number", "token": "string"})
	u, _ := url.Parse(ctBase)
	if p, _ := strconv.Atoi(u.Port()); p != 0 && r["port"] != float64(p) {
		t.Fatalf("relay port %v, want the server's %d", r["port"], p)
	}
	if str(r["token"]) == "" {
		t.Fatalf("empty relay token")
	}

	ext := newClient(t)
	ext.hdr.Set("Origin", "chrome-extension://abcdefghijklmnop")
	assertShape(t, "extension origin", ext.get("/api/browser-relay/config").Want(200).Obj(), obj{"token": str(r["token"])})

	web := newClient(t)
	web.hdr.Set("Origin", "http://evil.example")
	assertShape(t, "web origin", web.get("/api/browser-relay/config").Want(403).Obj(), obj{"error": originRefused})
}

func TestFilesAbs(t *testing.T) {
	c := newClient(t)
	dir := t.TempDir()
	text := filepath.Join(dir, "note.md")
	if err := os.WriteFile(text, []byte("# ct heading\nbody line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "blob.bin")
	payload := []byte{0, 1, 2, 3, 0xff, 0xfe, 'c', 't'}
	if err := os.WriteFile(bin, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	q := func(p string) string { return "?path=" + url.QueryEscape(p) }

	// route: GET /api/files-abs
	r := c.get("/api/files-abs" + q(text)).Want(200).Obj()
	assertShape(t, "files-abs", r, obj{"content": "# ct heading\nbody line\n", "language": "string", "size": 23.0, "path": text})
	for _, bad := range []string{"", q(""), q("relative/path.txt")} {
		errContains(t, c.get("/api/files-abs"+bad).Want(400), "Absolute file path is required")
	}
	errContains(t, c.get("/api/files-abs"+q(filepath.Join(dir, "missing.txt"))).Want(404), "File not found")
	errContains(t, c.get("/api/files-abs"+q(dir)).Want(400), "Path is a directory")

	// route: GET /api/files-abs-binary
	b := c.get("/api/files-abs-binary" + q(bin)).Want(200)
	if !bytes.Equal(b.Body, payload) {
		t.Fatalf("files-abs-binary bytes %v, want %v", b.Body, payload)
	}
	tb := c.get("/api/files-abs-binary" + q(text)).Want(200)
	if string(tb.Body) != "# ct heading\nbody line\n" {
		t.Fatalf("files-abs-binary text body %q", tb.Body)
	}
	errContains(t, c.get("/api/files-abs-binary"+q("relative.bin")).Want(400), "Absolute file path is required")
	errContains(t, c.get("/api/files-abs-binary"+q(filepath.Join(dir, "missing.bin"))).Want(404), "File not found")
	errContains(t, c.get("/api/files-abs-binary"+q(dir)).Want(400), "Path is a directory")
}

func TestFsBrowse(t *testing.T) {
	c := newClient(t)
	// route: GET /api/fs/browse
	home := c.get("/api/fs/browse").Want(200).Obj()
	assertShape(t, "browse home", home, obj{"path": "string", "parent": "string|null", "home": "string", "entries": arr{obj{"name": "string", "path": "string"}}, "truncated": "bool"})
	if home["path"] != home["home"] {
		t.Fatalf("browse without a path lists %v, want home %v", home["path"], home["home"])
	}

	dir := t.TempDir()
	for _, d := range []string{"b-dir", "a-dir", ".hidden-dir"} {
		os.Mkdir(filepath.Join(dir, d), 0o755)
	}
	os.WriteFile(filepath.Join(dir, "file.txt"), []byte("x"), 0o644)
	q := "?path=" + url.QueryEscape(dir)
	r := c.get("/api/fs/browse" + q).Want(200).Obj()
	assertShape(t, "browse dir", r, obj{"path": dir, "parent": filepath.Dir(dir), "truncated": false,
		"entries": arr{obj{"name": "string", "path": "string"}}})
	if got := names(r["entries"]); got != "a-dir,b-dir" {
		t.Fatalf("entries %s, want folders only, sorted, no hidden", got)
	}
	if got := names(c.get("/api/fs/browse" + q + "&showHidden=1").Want(200).Obj()["entries"]); got != ".hidden-dir,a-dir,b-dir" {
		t.Fatalf("showHidden entries %s", got)
	}

	missing := filepath.Join(dir, "missing")
	e := c.get("/api/fs/browse?path=" + url.QueryEscape(missing)).Want(404).Obj()
	assertShape(t, "missing", e, obj{"error": "Folder not found: " + missing, "code": "ENOENT"})
	f := filepath.Join(dir, "file.txt")
	e = c.get("/api/fs/browse?path=" + url.QueryEscape(f)).Want(400).Obj()
	assertShape(t, "not a folder", e, obj{"error": "Not a folder: " + f, "code": "ENOTDIR"})
}

func names(entries any) string {
	var out []string
	for _, e := range entries.([]any) {
		out = append(out, str(dig(e, "name")))
	}
	return strings.Join(out, ",")
}

func TestGenerativeUIDocument(t *testing.T) {
	c := newClient(t)
	// route: POST /api/generative-ui/document
	errContains(t, c.post("/api/generative-ui/document", map[string]any{}).Want(400), "html is required")
	errContains(t, c.post("/api/generative-ui/document", map[string]any{"html": 5}).Want(400), "html is required")
	marker := uniq("ct-widget")
	light := str(c.post("/api/generative-ui/document", map[string]any{"html": `<div id="` + marker + `">hi</div>`}).Want(200).Obj()["document"])
	dark := str(c.post("/api/generative-ui/document", map[string]any{"html": `<div id="` + marker + `">hi</div>`, "isDark": true}).Want(200).Obj()["document"])
	for _, d := range []string{light, dark} {
		if !strings.HasPrefix(strings.ToLower(d), "<!doctype html>") || !strings.Contains(d, marker) {
			t.Fatalf("document %.200q lacks doctype or the widget", d)
		}
	}
	if light == dark {
		t.Fatalf("isDark does not change the document")
	}
}

func TestGitHubStatus(t *testing.T) {
	c := newClient(t)
	// route: GET /api/github/status
	r := c.get("/api/github/status").Want(200).Obj()
	assertShape(t, "github status", r, obj{"isInstalled": "bool", "isAuthenticated": "bool", "username?": "string", "error?": "string"})
	// The sandbox HOME has no gh login.
	if r["isAuthenticated"] != false || str(r["error"]) == "" {
		t.Fatalf("github status in a fresh HOME: %v", r)
	}
}

func TestIabRtcBridgePage(t *testing.T) {
	c := newClient(t)
	// route: GET /iab-rtc-bridge
	for _, q := range []string{"", "?token=", "?token=" + uniq("ct-wrong")} {
		r := c.get("/iab-rtc-bridge" + q).Want(403)
		if len(r.Body) != 0 {
			t.Fatalf("bridge page %q answered a body: %q", q, r.Body)
		}
	}
}

func TestMCPOAuthCallback(t *testing.T) {
	c := newClient(t)
	// route: GET /mcp/oauth/callback
	for q, msg := range map[string]string{
		"":                                          "Missing state parameter",
		"?code=x":                                   "Missing state parameter",
		"?state=" + uniq("ct-state") + "&code=abc":  "Unknown authorization request",
		"?state=" + uniq("ct-state") + "&error=bad": "Unknown authorization request",
	} {
		r := c.get("/mcp/oauth/callback" + q).Want(400)
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "text/html") {
			t.Fatalf("callback %q Content-Type %q", q, r.Header.Get("Content-Type"))
		}
		if body := string(r.Body); !strings.Contains(body, "Alma - OAuth Error") || !strings.Contains(body, msg) {
			t.Fatalf("callback %q page lacks %q: %.300s", q, msg, body)
		}
	}
}

func TestMCPMarketplaceUnreachable(t *testing.T) {
	c := newClient(t)
	fp := ctStartFakeProxy(t)
	ctUseFakeProxy(t, c, fp)
	// route: GET /api/mcp-marketplace
	errContains(t, c.get("/api/mcp-marketplace").Want(500), "Failed to fetch MCP marketplace")
	if !fp.asked("ravitemer.github.io") {
		t.Fatalf("marketplace fetch did not go through the proxy: %q", fp.Targets())
	}
}

func TestNativePower(t *testing.T) {
	c := newClient(t)
	// route: POST /api/native-power
	// An empty update changes nothing. Real idle/focus/lock updates would
	// change the app's presence for later tests, so only their validation
	// is exercised.
	assertShape(t, "empty update", c.post("/api/native-power", map[string]any{}).Want(200).Obj(), obj{"success": true})
	errContains(t, c.post("/api/native-power", map[string]any{"idleSeconds": -1}).Want(400), "idleSeconds must be a number >= 0")
	errContains(t, c.post("/api/native-power", map[string]any{"idleSeconds": "5"}).Want(400), "idleSeconds must be a number >= 0")
	errContains(t, c.post("/api/native-power", map[string]any{"event": "ct-nope"}).Want(400), "unknown event")
	errContains(t, c.post("/api/native-power", map[string]any{"displays": []any{}}).Want(400), "displays must be a non-empty list of {id, bounds}")
}

func TestPluginsPath(t *testing.T) {
	c := newClient(t)
	// route: GET /api/plugins-path
	r := c.get("/api/plugins-path").Want(200).Obj()
	assertShape(t, "plugins path", r, obj{"globalPath": "string"})
	home := str(c.get("/api/fs/browse").Want(200).Obj()["home"])
	if want := filepath.Join(home, ".config", "astra-app", "plugins"); r["globalPath"] != want {
		t.Fatalf("plugins path %v, want %s", r["globalPath"], want)
	}
}

func TestTestWorkspaceRoute(t *testing.T) {
	c := newClient(t)
	// route: GET /api/test-workspace-route
	if got := string(c.get("/api/test-workspace-route").Want(200).Body); got != `{"message":"Workspace routes are working"}` {
		t.Fatalf("debug route %s", got)
	}
}
