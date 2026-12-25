package mood

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/routetest"
)

const schema = `
CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT, parent_thread_id TEXT);
CREATE TABLE channel_mappings (thread_id TEXT, external_chat_id TEXT, is_active INTEGER);
INSERT INTO chat_threads VALUES ('p', 'Parent', NULL), ('c', 'Child', 'p'), ('o', NULL, 'gone'), ('t', 'tg', NULL);
INSERT INTO channel_mappings VALUES ('t', 'old', 0), ('t', '42', 1);
`

func put(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) (*Bridge, string, time.Time) {
	t.Helper()
	home := t.TempDir()
	db := routetest.DB(t, schema)
	now := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC) // awake hours, no time fatigue
	return &Bridge{DB: func() *sql.DB { return db }, Home: func() string { return home }, Now: func() time.Time { return now }},
		filepath.Join(home, ".config", "astra-app"), now
}

func TestParent(t *testing.T) {
	b, _, _ := setup(t)
	c, err := b.Load("c")
	if err != nil {
		t.Fatal(err)
	}
	if c.ParentThreadPrompt != "\n\nPARENT THREAD — This conversation was forked from thread \"Parent\" (p). If you need context from the previous conversation, use: `alma thread messages p --limit 20` to read recent messages from the parent thread." {
		t.Fatalf("%q", c.ParentThreadPrompt)
	}
	if c, _ = b.Load("o"); !strings.Contains(c.ParentThreadPrompt, `thread "Unknown" (gone)`) {
		t.Fatalf("%q", c.ParentThreadPrompt)
	}
	if c, _ = b.Load("p"); c.ParentThreadPrompt != "" {
		t.Fatalf("%q", c.ParentThreadPrompt)
	}
	if c, _ = b.Load("missing"); c.ParentThreadPrompt != "" || !strings.Contains(c.EmotionPrompt, "(none yet for this chat)") {
		t.Fatalf("%+v", c)
	}
}

func TestEmotion(t *testing.T) {
	b, cfg, _ := setup(t)
	c, _ := b.Load("p")
	want := "\n\nEMOTION SYSTEM — You have a layered emotion system that influences your tone, word choice, and reactions.\nCurrent state:\n" +
		"- Base mood: cheerful (energy: 7/10, valence: 7/10) — default personality — curious, slightly sassy, warm\n" +
		"- Context mood: (none yet for this chat)\n- BLENDED: cheerful (valence: 7/10, energy: 7/10)" + emotionHowTo
	if c.EmotionPrompt != want {
		t.Fatalf("%q", c.EmotionPrompt[:300])
	}
	// Two hours of six into a decay toward 6 from 3: 4.
	put(t, filepath.Join(cfg, "emotions", "base.md"), "---\nmood: sad\nenergy: 2\nvalence: 3\nupdated: 2026-11-18T09:00:00Z\n__proto__: 1\n---\nrainy day\n")
	// Context: a number mood, no energy, 30 minutes old: 9 + (6-9)/4 = 8.25 → 8.
	put(t, filepath.Join(cfg, "emotions", "context", "42.md"), "---\nmood: 1e3\nvalence: 9\nupdated: 2026-11-18T09:30:00.000Z\n---\n praised ")
	c, err := b.Load("t")
	if err != nil {
		t.Fatal(err)
	}
	head := "- Base mood: sad (energy: 2/10, valence: 4/10) — rainy day\n- Context mood: 1000 (valence: 8/10) — praised\n- BLENDED: 1000 (valence: 7/10, energy: 2/10)\n\nHOW TO USE"
	if !strings.Contains(c.EmotionPrompt, head) {
		t.Fatalf("%q", c.EmotionPrompt[:400])
	}
	// Expired, a string energy, no front matter.
	put(t, filepath.Join(cfg, "emotions", "base.md"), "---\nmood:\nenergy: high\nupdated: 2026-11-17\n---")
	put(t, filepath.Join(cfg, "emotions", "context", "42.md"), " just text ")
	c, _ = b.Load("t")
	if !strings.Contains(c.EmotionPrompt, "- Base mood: cheerful (energy: NaN/10, valence: 6/10)\n- Context mood: neutral (valence: 5/10) — just text\n- BLENDED: neutral (valence: 5/10, energy: NaN/10)") {
		t.Fatalf("%q", c.EmotionPrompt[:400])
	}
	// A date V8 reads by its own rules is Node's.
	put(t, filepath.Join(cfg, "emotions", "base.md"), "---\nupdated: Nov 18 2026\n---")
	if _, err := b.Load("t"); err != errNode {
		t.Fatalf("legacy date: %v", err)
	}
	// An unreadable base.md: the catch.
	os.Remove(filepath.Join(cfg, "emotions", "base.md"))
	os.MkdirAll(filepath.Join(cfg, "emotions", "base.md"), 0o755)
	if c, err = b.Load("t"); err != nil || c.EmotionPrompt != "" {
		t.Fatalf("dir: %v %q", err, c.EmotionPrompt)
	}
}

func TestFatigue(t *testing.T) {
	b, cfg, now := setup(t)
	c, _ := b.Load("p")
	if c.FatiguePrompt != strings.Replace(fatigueAwakeText, "${fatigue}", "0", 1) {
		t.Fatalf("%q", c.FatiguePrompt[:100])
	}
	put(t, filepath.Join(cfg, "fatigue.json"), `{"fatigue":80,"lastMessageTime":`+jsNum(float64(now.UnixMilli()-10*60000))+`,"messageCount":3}`)
	if c, _ = b.Load("p"); c.FatiguePrompt != strings.Replace(fatigueSleepyText, "${fatigue}", "72", 1) {
		t.Fatalf("%q", c.FatiguePrompt[:100])
	}
	// The auto-wake write stays in Node.
	put(t, filepath.Join(cfg, "fatigue.json"), `{"fatigue":80,"lastMessageTime":0,"manualSleep":true,"lastRestTime":0}`)
	if _, err := b.Load("p"); err != errNode {
		t.Fatalf("auto-wake: %v", err)
	}
}

func TestBridge(t *testing.T) {
	b, _, _ := setup(t)
	w := httptest.NewRecorder()
	b.ServeHTTP(w, httptest.NewRequest(http.MethodPost, BridgePath, strings.NewReader(`{"threadId":"c"}`)))
	if !strings.HasPrefix(w.Body.String(), `{"result":{"parentThreadPrompt":"\n\nPARENT THREAD — This conversation was forked from thread \"Parent\"`) {
		t.Fatal(w.Body.String()[:200])
	}
	b.DB = func() *sql.DB { return nil }
	w = httptest.NewRecorder()
	b.ServeHTTP(w, httptest.NewRequest(http.MethodPost, BridgePath, strings.NewReader(`{"threadId":"c"}`)))
	if strings.TrimSpace(w.Body.String()) != `{"fallback":"mood: node"}` {
		t.Fatal(w.Body.String())
	}
	t.Setenv("ALMA_NODE_MOOD", "")
	if got := ChildEnv([]string{"A=1", Env + "=old"}, "u"); strings.Join(got, " ") != "A=1 "+Env+"=u" {
		t.Fatalf("%v", got)
	}
	t.Setenv("ALMA_NODE_MOOD", "1")
	if got := ChildEnv([]string{Env + "=old"}, "u"); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}
