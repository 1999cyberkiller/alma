package telegrambridge

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/mockllm"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/schema"
	"github.com/yetone/alma/server-go/internal/store"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

// G39d: a detection batch with photos is decided in Go for Go's own bot:
// the photos' largest sizes are downloaded and the first two go to the tool
// model with the prompt; Node's goDecideWithImages is not asked.
func TestG39dDetectWithImages(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".config", "astra-app")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "group-settings.json"), []byte(`{"defaults":{"randomBoostRate":0}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var tgPaths []string
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		tgPaths = append(tgPaths, r.URL.Path)
		mu.Unlock()
		switch {
		case r.URL.Path == "/api.telegram.org/bottok1/getFile":
			body, _ := io.ReadAll(r.Body)
			switch {
			case strings.Contains(string(body), `"bad"`):
				_, _ = io.WriteString(w, `{"ok":false}`)
			default:
				id := strings.TrimSuffix(strings.TrimPrefix(string(body), `{"file_id":"`), `"}`)
				_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"file_path":"photos/%s.jpg"}}`, id)
			}
		case strings.HasPrefix(r.URL.Path, "/api.telegram.org/file/bottok1/photos/"):
			_, _ = io.WriteString(w, "JPEG-"+strings.TrimSuffix(filepath.Base(r.URL.Path), ".jpg"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer tg.Close()
	t.Setenv(authbase.Env, tg.URL)

	llm := mockllm.New()
	defer llm.Close()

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
	if _, err := db.Exec(`INSERT INTO providers (id, name, type, models, api_key, base_url, enabled, created_at, updated_at) VALUES ('p1', 'P', 'custom', '[]', 'k', ?, 1, 'c', 'u')`, llm.URL+"/v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO app_settings (id, settings_data, created_at, updated_at) VALUES ('default', '{"toolModel":{"model":"p1:vision"}}', 'c', 'u')`); err != nil {
		t.Fatal(err)
	}
	dbf := func() *sql.DB { return db }

	rig := &ownedRig{settings: `{"telegram":{"enabled":true,"botToken":"tok1"}}`}
	rt := &rtLog{}
	cfg := rig.cfg(t, rt, &sendRec{})
	cfg.DB = dbf
	cfg.DataDir = dataDir
	cfg.Gen = &toolgen.Service{DB: dbf, Net: &providers.Streamer{DB: dbf}}
	var logMu sync.Mutex
	var logs []string
	cfg.Logf = func(f string, a ...any) {
		logMu.Lock()
		defer logMu.Unlock()
		logs = append(logs, fmt.Sprintf(f, a...))
	}
	s := New(cfg)
	defer s.Close()
	s.Boot()
	b := s.owned()
	if b == nil {
		t.Fatal("no owned bot")
	}
	logged := func(want string) bool {
		logMu.Lock()
		defer logMu.Unlock()
		for _, l := range logs {
			if strings.Contains(l, want) {
				return true
			}
		}
		return false
	}
	photo := func(id int, fileID string) detectItem {
		return detectItem{senderName: "Amy", text: fmt.Sprintf("look %d", id), msg: parsed(t, fmt.Sprintf(
			`{"message_id":%d,"chat":{"id":-100,"type":"group"},"from":{"id":5,"first_name":"Amy"},"photo":[{"file_id":"small-%s"},{"file_id":"%s"}]}`, id, fileID, fileID))}
	}
	run := func(items ...detectItem) {
		b.mu.Lock()
		if b.det.pending == nil {
			b.det.pending = map[int64][]detectItem{}
		}
		b.det.pending[-100] = items
		b.det.botID = float64(99)
		b.det.botUsername = "AlmaBot"
		b.mu.Unlock()
		b.processDetection(-100)
	}
	skipped := func() int {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.det.skipped[-100])
	}

	// Four photos, one whose getFile gives no file: three images, two sent.
	llm.Enqueue(mockllm.Reply{Text: "NO"})
	run(photo(1, "f1"), photo(2, "bad"), photo(3, "f3"), photo(4, "f4"))
	reqs := llm.RequestsOf(mockllm.KindChat)
	if len(reqs) != 1 {
		t.Fatalf("tool model requests %d", len(reqs))
	}
	body := string(reqs[0].Body)
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	if !strings.Contains(body, "data:image/jpeg;base64,"+b64("JPEG-f1")) || !strings.Contains(body, "data:image/jpeg;base64,"+b64("JPEG-f3")) ||
		strings.Contains(body, b64("JPEG-f4")) {
		t.Fatalf("images in the request: %s", body)
	}
	if !strings.Contains(body, "look 4") || !strings.Contains(body, `"max_tokens":16`) {
		t.Fatalf("prompt or max tokens: %s", body)
	}
	if strings.Index(body, b64("JPEG-f1")) > strings.Index(body, "look 4") {
		t.Fatalf("the text should follow the images: %s", body)
	}
	if !logged("images: 3") || !logged("isDirectedAtBot: sending 3 image(s) with multimodal prompt") || !logged("final:NO") {
		t.Fatalf("logs %q", logs)
	}
	if n := skipped(); n != 4 {
		t.Fatalf("skipped %d", n)
	}
	for _, c := range rt.all() {
		if strings.HasPrefix(c, "bot:goDecideWithImages") || strings.HasPrefix(c, "bot:goIsDirected") {
			t.Fatalf("Node was asked: %v", rt.all())
		}
	}
	mu.Lock()
	for _, p := range tgPaths {
		if strings.Contains(p, "small-") {
			t.Fatalf("a smaller size was fetched: %v", tgPaths)
		}
	}
	mu.Unlock()

	// No tool model service: Node decides (goDecideWithImages).
	s.cfg.Gen = nil
	run(photo(5, "f5"))
	if len(llm.RequestsOf(mockllm.KindChat)) != 1 {
		t.Fatal("asked the tool model without a service")
	}
	found := false
	for _, c := range rt.all() {
		found = found || c == "bot:goDecideWithImages"
	}
	if !found {
		t.Fatalf("Node not asked: %v", rt.all())
	}
}
