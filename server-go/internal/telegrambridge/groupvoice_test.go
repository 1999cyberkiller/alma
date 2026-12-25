package telegrambridge

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/schema"
	"github.com/yetone/alma/server-go/internal/store"
)

// G39c: a group voice note is transcribed by Go (whisper-1) unless a local
// whisper model is downloaded.
func TestG39cGroupVoice(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "alma.db")
	if _, err := schema.Migrate(context.Background(), dbPath); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, p := range [][]any{
		{"old", "openai", "sk-old", nil, "2026-01-01"},
		{"proxy", "openai", "sk-proxy", "https://proxy.invalid/v1", "2026-02-01"},
		{"anth", "anthropic", "sk-anth", nil, "2026-03-01"},
		{"dummy", "openai", "dummy", nil, "2026-04-01"},
		{"real", "openai", "sk-real", nil, "2026-03-15"},
	} {
		if _, err := db.Exec(`INSERT INTO providers (id, name, type, models, api_key, base_url, enabled, created_at, updated_at) VALUES (?, ?, ?, '[]', ?, ?, 1, ?, ?)`,
			p[0], p[0], p[1], p[2], p[3], p[4], p[4]); err != nil {
			t.Fatal(err)
		}
	}

	var mu sync.Mutex
	var got struct{ auth, model, filename, ctype, body string }
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		hits++
		got.auth = r.Header.Get("Authorization")
		if err := r.ParseMultipartForm(1 << 20); err == nil {
			got.model = r.FormValue("model")
			if fh := r.MultipartForm.File["file"]; len(fh) == 1 {
				got.filename = fh[0].Filename
				got.ctype = fh[0].Header.Get("Content-Type")
				f, _ := fh[0].Open()
				data, _ := io.ReadAll(f)
				got.body = string(data)
			}
		}
		_, _ = io.WriteString(w, `{"text":"  hello there \n"}`)
	}))
	defer srv.Close()
	old := groupWhisperURL
	groupWhisperURL = srv.URL
	defer func() { groupWhisperURL = old }()

	rig := &ownedRig{settings: `{"telegram":{"enabled":true,"botToken":"tok1"},"whisper":{"model":"small"}}`}
	rt := &rtLog{}
	cfg := rig.cfg(t, rt, &sendRec{})
	cfg.DB = func() *sql.DB { return db }
	cfg.DataDir = dataDir
	s := New(cfg)
	defer s.Close()
	s.Boot()
	b := s.owned()
	if b == nil {
		t.Fatal("no owned bot")
	}
	audio := filepath.Join(home, "v.oga")
	if err := os.WriteFile(audio, []byte("OggS-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.addHistory(-100, "Amy", "[media] [audio: "+audio+"]", false, nil, nil, nil, float64(3))

	b.groupVoice(-100, audio, "Amy", 3)
	mu.Lock()
	if hits != 1 || got.auth != "Bearer sk-real" || got.model != "whisper-1" || got.filename != "voice.oga" || got.ctype != "audio/ogg" || got.body != "OggS-bytes" {
		t.Fatalf("request %d %+v", hits, got)
	}
	mu.Unlock()
	if h := jsonx.MarshalString(s.ledger().op(obj("call", "view", "chatId", float64(-100)))); !strings.Contains(h, `"text":"🎤 \"hello there\""`) {
		t.Fatalf("history %s", h)
	}
	logFile := filepath.Join(home, ".config", "astra-app", "chats", "-100_"+time.Now().UTC().Format("2006-01-02")+".log")
	if data, err := os.ReadFile(logFile); err != nil || !strings.Contains(string(data), `[msg:3] [Amy]: 🎤 "hello there"`) {
		t.Fatalf("chat log %q %v", data, err)
	}
	for _, c := range rt.all() {
		if c == "bot:goTranscribeGroupVoice" {
			t.Fatal("Node was asked")
		}
	}

	// A missing file: nothing.
	b.groupVoice(-100, filepath.Join(home, "gone.oga"), "Amy", 4)
	// Whisper switched off: nothing.
	rig.mu.Lock()
	rig.settings = `{"telegram":{"enabled":true,"botToken":"tok1"},"whisper":{"enabled":false,"model":"small"}}`
	rig.mu.Unlock()
	b.groupVoice(-100, audio, "Amy", 5)
	mu.Lock()
	if hits != 1 {
		t.Fatalf("whisper off or a missing file still posted: %d", hits)
	}
	mu.Unlock()

	// The local model downloaded: Node's whisper.
	rig.mu.Lock()
	rig.settings = `{"telegram":{"enabled":true,"botToken":"tok1"},"whisper":{"model":"small"}}`
	rig.mu.Unlock()
	if err := os.MkdirAll(filepath.Join(dataDir, "whisper_models"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "whisper_models", "ggml-small.bin"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.groupVoice(-100, audio, "Amy", 6)
	mu.Lock()
	if hits != 1 {
		t.Fatalf("posted with a local model: %d", hits)
	}
	mu.Unlock()
	found := false
	for _, c := range rt.all() {
		found = found || c == "bot:goTranscribeGroupVoice"
	}
	if !found {
		t.Fatalf("Node not asked with a local model: %v", rt.all())
	}
}
