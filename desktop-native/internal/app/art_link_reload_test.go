package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Discord (南京最清纯): the AI changed MEMORY.md (~/.config/astra-app, outside
// the workspace: no watcher), was stopped and took the change back, and
// its link opened the version the panel had read first. A link reads the
// file again.
func TestArtLinkReloadsOpenFile(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "MEMORY.md")
	if err := os.WriteFile(abs, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/files-abs" {
			json.NewEncoder(w).Encode(map[string]any{})
			return
		}
		b, err := os.ReadFile(r.URL.Query().Get("path"))
		if err != nil {
			w.WriteHeader(404)
			json.NewEncoder(w).Encode(map[string]string{"error": "File not found"})
			return
		}
		json.NewEncoder(w).Encode(api.ArtFileContent{Content: string(b), Language: "markdown", Path: abs, Size: int64(len(b))})
	}))
	defer srv.Close()

	a, _ := liveApp()
	a.client = api.NewClient(srv.URL)
	tt := ui.NewTester(a.View, 1300, 800)
	frame := func() { tt.Advance(16 * time.Millisecond); tt.Frame() }
	frame()
	s := a.artS()
	s.wsID, s.threadID = "w1", a.current
	s.files.loaded = true
	v := &s.files.view
	content := func() string {
		if v.content == nil {
			return ""
		}
		return v.content.Content
	}
	open := func(want string) {
		t.Helper()
		s.files.pending = abs
		a.artOpenPending(s)
		deadline := time.Now().Add(10 * time.Second)
		for content() != want {
			if time.Now().After(deadline) {
				t.Fatalf("the link shows %q, want %q", content(), want)
			}
			time.Sleep(5 * time.Millisecond)
			frame()
		}
	}
	open("old\n")
	if err := os.WriteFile(abs, []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	open("new\n")
}
