package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestRcPathHelpers(t *testing.T) {
	for _, c := range []struct {
		p   string
		abs bool
	}{
		{"/Users/a/x.png", true}, {`C:\Users\a\x.png`, true}, {"C:/a", true},
		{`\\server\share\f`, true}, {"x.png", false}, {"img/x.png", false}, {"C:", false},
	} {
		if got := rcIsAbs(c.p); got != c.abs {
			t.Errorf("rcIsAbs(%q) = %v, want %v", c.p, got, c.abs)
		}
	}
	for _, c := range [][3]string{
		{"/Users/a/proj", "img/x.png", "/Users/a/proj/img/x.png"},
		{"/Users/a/proj/", "/img/x.png", "/Users/a/proj/img/x.png"},
		{`C:\proj`, "img/x.png", `C:\proj\img\x.png`},
		{`C:\proj\`, "x.png", `C:\proj\x.png`},
	} {
		if got := rcJoin(c[0], c[1]); got != c[2] {
			t.Errorf("rcJoin(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
	for _, c := range [][2]string{
		{"/a/b/c.txt", "c.txt"}, {`C:\a\b\`, "b"}, {"c.txt", "c.txt"}, {"/a/b/", "b"},
	} {
		if got := rcBase(c[0]); got != c[1] {
			t.Errorf("rcBase(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

// rcServer is a remote computer's server: it reads files by absolute path,
// takes uploads and lists folders.
func rcServer(t *testing.T, files map[string]string) (*api.Client, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var uploads []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/files-abs-binary":
			body, ok := files[r.URL.Query().Get("path")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, body)
		case "/api/attachments/file":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			uploads = append(uploads, r.Header.Get("X-Alma-Filename")+"="+string(b))
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(api.CmpUploadedFile{FilePath: "/remote/uploads/" + r.Header.Get("X-Alma-Filename"), Size: int64(len(b))})
		case "/api/attachments/image":
			_ = json.NewEncoder(w).Encode(api.CmpUploadedImage{URL: "http://localhost:24001/api/gallery/cache/upload-1.jpg"})
		case "/api/gallery/cache/upload-1.jpg":
			_, _ = io.WriteString(w, "jpeg")
		case "/api/fs/browse":
			p := r.URL.Query().Get("path")
			if p == "" {
				p = "/home/u"
			}
			parent := "/home"
			_ = json.NewEncoder(w).Encode(api.FsListing{Path: p, Parent: &parent, Home: "/home/u",
				Entries: []api.FsEntry{{Name: "proj", Path: p + "/proj"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := api.NewClient(srv.URL)
	c.Remote = true
	return c, &uploads
}

func TestRcFetchImageReadsTheRemoteComputer(t *testing.T) {
	c, _ := rcServer(t, map[string]string{
		"/remote/ws/img/a.png": "rel",
		"/remote/abs.png":      "abs",
	})
	ctx := context.Background()
	if b, err := msgFetchImage(ctx, c, "img/a.png", "/remote/ws"); err != nil || string(b) != "rel" {
		t.Fatalf("relative: %q %v", b, err)
	}
	if b, err := msgFetchImage(ctx, c, "file:///remote/abs.png", ""); err != nil || string(b) != "abs" {
		t.Fatalf("file URL: %q %v", b, err)
	}
	if _, err := msgFetchImage(ctx, c, "img/a.png", ""); err == nil {
		t.Fatal("a relative path with no workspace must fail, not read this computer")
	}
	// A path that exists only here is not read from this disk.
	local := filepath.Join(t.TempDir(), "here.png")
	_ = os.WriteFile(local, []byte("local"), 0o600)
	if b, err := msgFetchImage(ctx, c, local, ""); err == nil {
		t.Fatalf("remote chat read this computer's file: %q", b)
	}
}

func TestRcReadFileAndLocalCopy(t *testing.T) {
	c, _ := rcServer(t, map[string]string{"/remote/notes.txt": "hello"})
	a := New()
	a.rc.parent = New()
	a.client = c
	b, err := a.rcReadFile(context.Background(), "/remote/notes.txt")
	if err != nil || string(b) != "hello" {
		t.Fatalf("rcReadFile: %q %v", b, err)
	}
	p, err := a.rcLocalCopy("/remote/notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(p)
	if got, _ := os.ReadFile(p); string(got) != "hello" || filepath.Base(p) != "notes.txt" {
		t.Fatalf("local copy %s = %q", p, got)
	}
	again, _ := a.rcLocalCopy("/remote/notes.txt")
	if again != p {
		t.Fatalf("the same file went to two places: %s, %s", p, again)
	}
	if _, err := a.rcReadFile(context.Background(), "/remote/missing"); err == nil {
		t.Fatal("missing remote file read without error")
	}
}

func TestRcAttachFileUploads(t *testing.T) {
	c, uploads := rcServer(t, nil)
	a := New()
	a.rc.parent = New()
	a.client = c
	ui := make(chan func(), 8)
	a.post = func(fn func()) { ui <- fn }
	a.cmpInit()
	src := filepath.Join(t.TempDir(), "doc.txt")
	_ = os.WriteFile(src, []byte("body"), 0o600)

	a.rcAttachFile("k", src, "doc.txt", "text/plain", 4)
	deadline := time.After(10 * time.Second)
	for {
		select {
		case fn := <-ui:
			fn()
		case <-deadline:
			t.Fatal("upload never finished")
		}
		if l := a.cmp.atts["k"]; len(l) == 1 && !l[0].uploading {
			if l[0].filePath != "/remote/uploads/doc.txt" {
				t.Fatalf("filePath = %q", l[0].filePath)
			}
			break
		}
	}
	if len(*uploads) != 1 || (*uploads)[0] != "doc.txt=body" {
		t.Fatalf("uploads = %v", *uploads)
	}
}

func TestRcFsBrowse(t *testing.T) {
	c, _ := rcServer(t, nil)
	l, err := c.FsBrowse(context.Background(), "")
	if err != nil || l.Path != "/home/u" || len(l.Entries) != 1 || l.Entries[0].Path != "/home/u/proj" {
		t.Fatalf("home: %+v %v", l, err)
	}
	l, err = c.FsBrowse(context.Background(), "/srv/a b")
	if err != nil || l.Path != "/srv/a b" {
		t.Fatalf("path: %+v %v", l, err)
	}
}

func TestRcLocalChatIsUntouched(t *testing.T) {
	a := New()
	if a.rcRemote() || a.rcRoot() != a || a.rcFront() != a {
		t.Fatal("this computer's chat is its own front")
	}
	src := filepath.Join(t.TempDir(), "x.txt")
	_ = os.WriteFile(src, []byte("x"), 0o600)
	if b, err := a.rcReadFile(context.Background(), src); err != nil || string(b) != "x" {
		t.Fatalf("local read: %q %v", b, err)
	}
}

// A first pick keeps the chat shown until the picked computer's chat has
// its threads: no empty chat in between.
func TestRcPickWaitsForTheChat(t *testing.T) {
	// The prefs are saved in the background: their folder may still be
	// written when the test ends, so it is not t.TempDir's to check.
	dir, _ := os.MkdirTemp("", "rcpick")
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(dir, "prefs.json"))
	r := New()
	r.post = func(func()) {}
	k := New()
	k.rc.parent, k.rc.host = r, "pc"
	r.rc.kids = map[string]*App{"pc": k}

	r.rcSelect("pc")
	if r.rc.sel != "" || r.rc.pending != "pc" || r.rcFront() != r {
		t.Fatalf("switched before the chat loaded: sel=%q pending=%q", r.rc.sel, r.rc.pending)
	}
	r.rcSync()
	if r.rc.sel != "" {
		t.Fatal("switched while still loading")
	}
	k.connected, k.threadsReady = true, true
	r.rcSync()
	if r.rc.sel != "pc" || r.rc.pending != "" || r.rcFront() != k {
		t.Fatalf("loaded chat not shown: sel=%q pending=%q", r.rc.sel, r.rc.pending)
	}

	// Loaded already: the pick shows it at once; this computer always does.
	r.rcSelect("")
	if r.rc.sel != "" || r.rcFront() != r {
		t.Fatal("this computer's chat not shown")
	}
	r.rcSelect("pc")
	if r.rc.sel != "pc" {
		t.Fatal("a loaded chat waited")
	}

	// A chat that never loads is shown after rcPendingMax, not never.
	k2 := New()
	k2.rc.parent, k2.rc.host = r, "slow"
	r.rc.kids["slow"] = k2
	r.rcSelect("slow")
	r.rc.pendingAt = time.Now().Add(-rcPendingMax)
	r.rcSync()
	if r.rc.sel != "slow" {
		t.Fatal("a chat that does not load is never shown")
	}

	// Picking another computer while one loads drops the wait.
	k2.connected = false
	r.rcSelect("")
	k3 := New()
	k3.rc.parent, k3.rc.host = r, "x"
	r.rc.kids["x"] = k3
	r.rcSelect("x")
	r.rcSelect("")
	if r.rc.pending != "" || r.rc.sel != "" {
		t.Fatalf("pending=%q sel=%q", r.rc.pending, r.rc.sel)
	}
}

// A remote server names its own files as http://localhost:<port>/api/…:
// here they are read from that server, not from this computer's.
func TestRcLoopbackURLsReachTheRemoteServer(t *testing.T) {
	c, _ := rcServer(t, nil)
	up, err := c.CmpUploadImage(context.Background(), []byte("x"), "image/jpeg")
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{up.URL, "http://127.0.0.1:9/api/gallery/cache/upload-1.jpg", "/api/gallery/cache/upload-1.jpg"} {
		if b, err := msgFetchImage(context.Background(), c, u, ""); err != nil || string(b) != "jpeg" {
			t.Fatalf("%s: %q %v", u, b, err)
		}
	}
	if got := c.Own(c.Base + "/api/x"); got != c.Base+"/api/x" {
		t.Fatalf("the tunnel's own address rewritten: %s", got)
	}
	if b, _, err := c.GwFetch(context.Background(), up.URL); err != nil || string(b) != "jpeg" { // the Gallery
		t.Fatalf("gallery: %q %v", b, err)
	}
	local := api.NewClient("http://127.0.0.1:24001")
	if got := local.Own(up.URL); got != up.URL {
		t.Fatalf("this computer's own URL rewritten: %s", got)
	}
	if got := c.Own("https://example.com/api/x"); got != "https://example.com/api/x" {
		t.Fatalf("a web address rewritten: %s", got)
	}
}

// The sidebar mode is the window's: switched from a remote computer's
// chat, it sticks (rcSync copies it from the parent every frame) and lands
// in this computer's state. Home's incognito is each computer's own.
func TestRcWindowStateSwitchesFromARemoteChat(t *testing.T) {
	r := New()
	r.sidebarMode = "simple"
	k := New()
	k.rc.parent = r
	k.rcSync()
	k.setSidebarMode("gtd")
	k.cmpSetIncognito("", true)
	k.rcSync()
	if k.sidebarMode != "gtd" || r.sidebarMode != "gtd" {
		t.Fatalf("sidebar mode: remote %q, parent %q", k.sidebarMode, r.sidebarMode)
	}
	if !k.incognito || r.incognito {
		t.Fatalf("incognito: remote %v, parent %v", k.incognito, r.incognito)
	}
}

// A remote chat's home starts incognito by its host's
// chat.incognitoByDefault, not this computer's (Discord: Alex).
func TestRcIncognitoDefaultFollowsTheHost(t *testing.T) {
	r := New()
	r.settingsTree = map[string]any{"chat": map[string]any{"incognitoByDefault": true}}
	k := New()
	k.rc.parent = r
	k.rcSync()
	if r.cmpIncognito("") != true {
		t.Fatal("this computer's home: want incognito")
	}
	if k.cmpIncognito("") {
		t.Fatal("remote home incognito before its host's settings are read")
	}
	k.rcTakeHostIncognito(false)
	k.rcSync()
	if k.cmpIncognito("") {
		t.Fatal("remote home took this computer's incognito default")
	}
	k.rcAdoptSettings(map[string]any{"chat": map[string]any{"incognitoByDefault": true}})
	if !k.cmpIncognito("") {
		t.Fatal("host switched incognito by default on: remote home should follow")
	}
	if !r.cmpIncognito("") {
		t.Fatal("this computer's home changed")
	}
}

func TestRcSyncHostToggle(t *testing.T) {
	dir, _ := os.MkdirTemp("", "rcsync")
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(dir, "prefs.json"))

	if v, ok := settingsDefaults[rcSyncHostPath]; !ok || v != true {
		t.Fatalf("settingsDefaults[%q] = %v (ok=%v), want true", rcSyncHostPath, v, ok)
	}

	r := New()
	r.post = func(func()) {}
	r.rc.loaded = true
	if !r.rcSyncHostOn() {
		t.Fatal("rcSyncHostOn should default to true")
	}

	// Deferred startup align when settingsTree has not loaded yet.
	r.client = api.NewClient("http://127.0.0.1:1")
	r.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", rcFakeRemote{[]herdr.RemoteHost{{ID: "pc", Label: "mac-mini"}}}, hdsPrefs{})
	r.hds.reg.Refresh()
	t.Cleanup(func() { r.hds.reg.Close() })
	const remoteID = "pc"
	r.rcSync()
	if r.rc.aligned {
		t.Fatal("rcSync aligned hosts before settingsTree loaded")
	}

	// Disabled: Herdr -> Alma, Alma -> Herdr, and startup align all stay independent.
	r.settingsTree = map[string]any{"general": map[string]any{"syncSidebarHost": false}}
	if r.rcSyncHostOn() {
		t.Fatal("rcSyncHostOn should be false when disabled")
	}
	r.hds.reg.Select(remoteID)
	r.rcFollow(remoteID)
	if r.rc.sel != "" || r.rc.pending != "" {
		t.Fatalf("rcFollow moved Alma side while disabled: sel=%q pending=%q", r.rc.sel, r.rc.pending)
	}
	r.rcAlign(r.hds.reg.State())
	if r.rc.sel != "" || r.hds.reg.State().Selected != remoteID {
		t.Fatalf("rcAlign changed hosts while disabled: alma=%q herdr=%q", r.rc.sel, r.hds.reg.State().Selected)
	}
	r.rcCommit("")
	if r.hds.reg.State().Selected != remoteID {
		t.Fatalf("rcCommit moved Herdr side while disabled: herdr=%q", r.hds.reg.State().Selected)
	}

	// Enabled: Alma commit syncs Herdr back to local.
	r.settingsTree = map[string]any{"general": map[string]any{"syncSidebarHost": true}}
	r.rcCommit("")
	if r.hds.reg.State().Selected != herdr.LocalHostID {
		t.Fatalf("rcCommit did not sync Herdr when enabled: herdr=%q", r.hds.reg.State().Selected)
	}
}
