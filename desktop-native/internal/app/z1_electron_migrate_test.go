package app

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"unicode/utf16"

	"github.com/egoist/mygo"
)

// z1Sandbox points every store the migration writes into temp dirs.
func z1Sandbox(t *testing.T, sameDir bool) (old, native, data string) {
	t.Helper()
	root := t.TempDir()
	old = filepath.Join(root, "alma")
	native = old
	if !sameDir {
		native = filepath.Join(root, "Alma")
	}
	data = filepath.Join(root, "data")
	t.Setenv("ALMA_DATA_DIR", data)
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(root, "astra-app-native", "ui-prefs.json"))
	t.Setenv("ALMA_NO_ELECTRON_IMPORT", "")
	sOld, sNative, sMarker, sLocal := z1ElectronUserData, z1NativeUserData, z1MarkerPath, cvLocalPath
	t.Cleanup(func() {
		z1ElectronUserData, z1NativeUserData, z1MarkerPath, cvLocalPath = sOld, sNative, sMarker, sLocal
		artPrefsData, cvLocal.loaded, pmLocal.loaded = nil, false, false
	})
	z1ElectronUserData = func() string { return old }
	z1NativeUserData = func() string { return native }
	z1MarkerPath = func() string { return filepath.Join(root, "astra-app-native", "electron-imported") }
	cvLocalPath = func() string { return filepath.Join(data, "native-local-storage.json") }
	artPrefsData, cvLocal.loaded, pmLocal.loaded = nil, false, false
	return old, native, data
}

func z1UTF16(s string) []byte {
	b := []byte{0}
	for _, c := range utf16.Encode([]rune(s)) {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	return b
}

func TestZ1MigrateElectron(t *testing.T) {
	old, native, data := z1Sandbox(t, false)
	ldb := filepath.Join(old, "Local Storage", "leveldb")
	c3Must(t, os.MkdirAll(ldb, 0o755))
	c3Must(t, os.WriteFile(filepath.Join(old, "window-state.json"), []byte(`{
  "width": 1400,
  "height": 900,
  "x": 40,
  "y": 60,
  "isMaximized": true
}`), 0o644))
	c3Must(t, os.WriteFile(filepath.Join(old, "quick-chat-window-state.json"), []byte(`{"width":640,"height":420}`), 0o644))
	fk := func(k string) []byte { return []byte("_file://\x00\x01" + k) }
	c3Must(t, os.WriteFile(filepath.Join(ldb, "000005.ldb"), c3TestTable(
		c3TableKey("META:file://", 1, 1), []byte("meta"),
		c3TableKey("_file://\x00\x01alma.unreadThreadIds", 2, 1), append([]byte{1}, `["old"]`...),
		c3TableKey("_http://localhost:5173\x00\x01i18nextLng", 3, 1), append([]byte{1}, "ja"...),
	), 0o644))
	// A UTF-16 key and value, a newer unread list, the sidebar toggle,
	// the panels, and a key the native app has already.
	c3Must(t, os.WriteFile(filepath.Join(ldb, "000007.log"), c3TestLog(c3TestBatch(10,
		c3TestOp{key: append([]byte("_file://\x00\x00"), z1UTF16("草稿")[1:]...), val: z1UTF16("你好")},
		c3TestOp{key: fk("alma.unreadThreadIds"), val: append([]byte{1}, `["t1","t2"]`...)},
		c3TestOp{key: fk("alma-show-external-threads"), val: []byte("\x01true")},
		c3TestOp{key: fk("debug-panel-geometry"), val: append([]byte{1}, `{"x":10,"y":20,"width":600}`...)},
		c3TestOp{key: fk("agent-crew-panel-width"), val: []byte("\x01420")},
		c3TestOp{key: fk("alma-update-badge-skipped-version"), val: []byte("\x011.2.3")},
		c3TestOp{key: fk("gone"), val: []byte("\x01x")},
	), c3TestBatch(30, c3TestOp{key: fk("gone"), del: true}),
	), 0o644))
	artPrefSet("x1_locale", "en")

	Z1MigrateElectron()

	// The window state, in mygo's format at mygo's PathUserData.
	var states map[string]mygo.WindowState
	b, err := os.ReadFile(filepath.Join(native, "window-state.json"))
	c3Must(t, err)
	c3Must(t, json.Unmarshal(b, &states))
	if states["main"] != (mygo.WindowState{X: 40, Y: 60, Width: 1400, Height: 900, Maximized: true}) {
		t.Fatalf("window state %s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(native, "quick-chat-window-state.json")); string(b) != `{"width":640,"height":420}` {
		t.Fatalf("quick chat %q", b)
	}

	// localStorage.
	var unread []string
	if !artPrefGet("alma.unreadThreadIds", &unread) || len(unread) != 2 || unread[1] != "t2" {
		t.Fatalf("unread %v", unread)
	}
	var s string
	if !artPrefGet("草稿", &s) || s != "你好" {
		t.Fatalf("utf-16 %q", s)
	}
	if !artPrefGet("i18nextLng", &s) || s != "ja" {
		t.Fatalf("dev origin %q", s)
	}
	if artPrefGet("x1_locale", &s); s != "en" {
		t.Fatalf("native key overwritten: %q", s)
	}
	if artPrefGet("gone", &s) || artPrefGet("META:file://", &s) {
		t.Fatal("deleted or meta key imported")
	}
	if v, _ := cvLocalGet("alma-update-badge-skipped-version"); v != "1.2.3" {
		t.Fatalf("cvLocal %q", v)
	}
	if !pmLocalBool("alma-show-external-threads") {
		t.Fatal("show external threads")
	}
	if b, _ := os.ReadFile(filepath.Join(data, "native-debug-panel-geometry.json")); string(b) != `{"x":10,"y":20,"width":600}` {
		t.Fatalf("debug geometry %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(data, "native-crew-panel-width.json")); string(b) != "420" {
		t.Fatalf("crew width %q", b)
	}

	// Once: a second run changes nothing the app has changed since.
	artPrefSet("alma.unreadThreadIds", []string{})
	Z1MigrateElectron()
	if artPrefGet("alma.unreadThreadIds", &unread); len(unread) != 0 {
		t.Fatalf("imported twice: %v", unread)
	}
	// The window state the native app saved since is kept.
	c3Must(t, os.WriteFile(filepath.Join(native, "window-state.json"), []byte(`{"main":{"x":1,"y":2,"width":800,"height":600}}`), 0o644))
	Z1MigrateElectron()
	if b, _ := os.ReadFile(filepath.Join(native, "window-state.json")); string(b) != `{"main":{"x":1,"y":2,"width":800,"height":600}}` {
		t.Fatalf("native state replaced: %s", b)
	}
}

// z1SitesDB is a localStorage database with Alma's keys and those of sites
// opened in its browser.
func z1SitesDB(t *testing.T, old string) (dir string) {
	dir = filepath.Join(old, "Local Storage", "leveldb")
	c3Must(t, os.MkdirAll(dir, 0o755))
	key := func(origin, k string) []byte { return []byte("_" + origin + "\x00\x01" + k) }
	val := func(v string) []byte { return append([]byte{1}, v...) }
	c3Must(t, os.WriteFile(filepath.Join(dir, "000007.log"), c3TestLog(c3TestBatch(10,
		c3TestOp{key: key("file://", "alma.unreadThreadIds"), val: val(`["t1"]`)},
		c3TestOp{key: key("file://", "theme"), val: val("dark")},
		c3TestOp{key: key("http://localhost:5173", "i18nextLng"), val: val("ja")},
		c3TestOp{key: key("https://www.example.com", "theme"), val: val("site-theme")},
		c3TestOp{key: key("https://www.example.com", "nav-v1"), val: val(`{ "items": [1, 2], "html": "<b>&" }`)},
		c3TestOp{key: key("https://www.example.com", "visits"), val: val("not json")},
		c3TestOp{key: key("http://localhost:3000", "app"), val: val("7")},
		c3TestOp{key: key("https://www.example.com", "shared"), val: val("1")},
	)), 0o644))
	return dir
}

// The sites open in Electron Alma's browser kept their localStorage in the
// same database: none of it is the app's.
func TestZ1ImportLeavesSitesOut(t *testing.T) {
	old, _, _ := z1Sandbox(t, false)
	z1SitesDB(t, old)
	Z1MigrateElectron()
	artPrefsMu.Lock()
	got := len(artPrefsLoad())
	artPrefsMu.Unlock()
	var theme, lng string
	if artPrefGet("theme", &theme); theme != "dark" {
		t.Errorf("theme %q", theme)
	}
	if artPrefGet("i18nextLng", &lng); lng != "ja" {
		t.Errorf("i18nextLng %q", lng)
	}
	if got != 3 || len(cvLocal.m) != 3 {
		t.Errorf("imported %d prefs and %d keys, want Alma's 3", got, len(cvLocal.m))
	}
}

// What an earlier version imported from them goes, once, and nothing else:
// not a key Alma's page had as well, nor one the app has written since.
func TestZ1DropsSiteKeysImportedBefore(t *testing.T) {
	old, _, _ := z1Sandbox(t, false)
	dir := z1SitesDB(t, old)
	was := z1Background
	z1Background = func(fn func()) { fn() }
	t.Cleanup(func() { z1Background = was })
	before, err := os.ReadFile(filepath.Join(dir, "000007.log"))
	c3Must(t, err)
	// The stores as that import left them, and used since.
	for k, v := range z1LSImported(z1LSReadAll(dir, nil)) {
		artPrefSet(k, z1PrefValue(v))
		cvLocalSet(k, v)
	}
	artPrefSet("shared", 2)
	cvLocalSet("shared", "2")
	artPrefSet("alma.newChat.draft", "hi")
	c3Must(t, os.WriteFile(z1MarkerPath(), []byte("1\n"), 0o644))

	Z1MigrateElectron()

	want := []string{"alma.newChat.draft", "alma.unreadThreadIds", "i18nextLng", "shared", "theme"}
	// As after a restart: both read from their files.
	artPrefsMu.Lock()
	artPrefsData = nil
	got := slices.Sorted(maps.Keys(artPrefsLoad()))
	artPrefsMu.Unlock()
	if !slices.Equal(got, want) {
		t.Errorf("prefs hold %v, want %v", got, want)
	}
	cvLocal.loaded = false
	cvLocalGet("")
	if got := slices.Sorted(maps.Keys(cvLocal.m)); !slices.Equal(got, want[1:]) {
		t.Errorf("the local store holds %v, want %v", got, want[1:])
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "000007.log")); !bytes.Equal(before, after) {
		t.Error("the old database was changed")
	}
	if b, _ := os.ReadFile(z1MarkerPath()); string(b) != z1MarkerDone {
		t.Errorf("marker %q", b)
	}
	// Once: a key of that name set from now on stays.
	artPrefSet("nav-v1", json.RawMessage(`{"items":[1,2]}`))
	Z1MigrateElectron()
	if raw := (json.RawMessage)(nil); !artPrefGet("nav-v1", &raw) {
		t.Error("cleaned twice")
	}
}

// On macOS and Windows Electron's userData is mygo's PathUserData: the
// one window-state.json converts in place, once.
func TestZ1MigrateWindowStateInPlace(t *testing.T) {
	old, _, _ := z1Sandbox(t, true)
	c3Must(t, os.MkdirAll(old, 0o755))
	p := filepath.Join(old, "window-state.json")
	c3Must(t, os.WriteFile(p, []byte(`{"width":1200,"height":800,"x":-5,"y":30,"isMaximized":false}`), 0o644))
	Z1MigrateElectron()
	var states map[string]mygo.WindowState
	b, _ := os.ReadFile(p)
	c3Must(t, json.Unmarshal(b, &states))
	if states["main"] != (mygo.WindowState{X: -5, Y: 30, Width: 1200, Height: 800}) {
		t.Fatalf("in place %s", b)
	}
	Z1MigrateElectron()
	if b2, _ := os.ReadFile(p); string(b2) != string(b) {
		t.Fatalf("converted twice: %s", b2)
	}
}

func TestZ1AppImageExitAfterInstall(t *testing.T) {
	t.Setenv("APPIMAGE_EXIT_AFTER_INSTALL", "true")
	if got := Z1AppImageExitAfterInstall(); got != (runtime.GOOS == "linux") {
		t.Fatalf("got %v", got)
	}
	t.Setenv("APPIMAGE_EXIT_AFTER_INSTALL", "")
	if Z1AppImageExitAfterInstall() {
		t.Fatal("exits without the variable")
	}
}
