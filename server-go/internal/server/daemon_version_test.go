package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/nodechild"
)

func TestServerVersionResolution(t *testing.T) {
	t.Run("prefers ALMA_VERSION env", func(t *testing.T) {
		s := &Server{nodeEnv: []string{"ALMA_VERSION=0.4.9999"}}
		if got := s.serverVersion(); got != "0.4.9999" {
			t.Fatalf("serverVersion = %q, want 0.4.9999", got)
		}
	})

	t.Run("falls back to server.mjs header", func(t *testing.T) {
		dir := t.TempDir()
		script := filepath.Join(dir, "server.mjs")
		if err := os.WriteFile(script, []byte("// alma-version: 0.4.2752\nconsole.log('hi');\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		s := &Server{nodeScript: script}
		if got := s.serverVersion(); got != "0.4.2752" {
			t.Fatalf("serverVersion = %q, want 0.4.2752", got)
		}
	})

	t.Run("falls back to bundle VERSION file", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte("alma-server 0.4.2755\nnode v22.23.4\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		s := &Server{nodeEnv: []string{"ALMA_APP_PATH=" + dir}}
		if got := s.serverVersion(); got != "0.4.2755" {
			t.Fatalf("serverVersion = %q, want 0.4.2755", got)
		}
	})

	t.Run("falls back to stamped BuildVersion", func(t *testing.T) {
		s := &Server{cfg: Config{BuildVersion: "0.4.2758"}}
		if got := s.serverVersion(); got != "0.4.2758" {
			t.Fatalf("serverVersion = %q, want 0.4.2758", got)
		}
	})
}

func TestHealthEndpointExposesDaemonAndVersion(t *testing.T) {
	dataDir := t.TempDir()
	s := New(Config{
		DataDir:      dataDir,
		Daemon:       true,
		ExecPath:     "/Applications/Astra.app/Contents/Resources/alma-server/go/alma-server",
		BuildVersion: "0.4.2705",
		Child: nodechild.Config{
			Env: []string{"ALMA_VERSION=0.4.2752"},
		},
	})
	s.early.Store(true)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/health", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	var got struct {
		Status          string `json:"status"`
		Daemon          bool   `json:"daemon"`
		Version         string `json:"version"`
		GoVersion       string `json:"goVersion"`
		VersionMismatch bool   `json:"versionMismatch"`
		DataDir         string `json:"dataDir"`
		ExecPath        string `json:"execPath"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Status != "ok" || !got.Daemon || got.Version != "0.4.2752" || got.GoVersion != "0.4.2705" || !got.VersionMismatch || got.DataDir != dataDir || got.ExecPath == "" {
		t.Fatalf("got %+v", got)
	}
}
