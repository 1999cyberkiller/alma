package herdr

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestPaneExtrasSessionTitleOmpAndAgy(t *testing.T) {
	home := t.TempDir()

	// Seed an agy conversation title in conversation_summaries.db.
	agyRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	agyID := "427f323a-977b-4b49-8d2f-587c294bbb71"
	db, err := sql.Open("sqlite3", filepath.Join(agyRoot, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE conversation_summaries (conversation_id TEXT PRIMARY KEY, title TEXT, workspace_uris TEXT, step_count INTEGER, last_modified_time TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO conversation_summaries VALUES (?, 'Monitor Magpie Twitter Feedback', '[]', 4, '2026-12-14 09:00:00+00:00')`, agyID); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	// Seed an omp session transcript with a title_change.
	ompDir := filepath.Join(home, ".omp", "agent", "sessions", "--tmp-proj--")
	if err := os.MkdirAll(ompDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ompID := "01a274e6-9218-713d-94f3-8a5bdb55bb30"
	ompFile := filepath.Join(ompDir, "2026-12-14T14-13-17-464Z_"+ompID+".jsonl")
	if err := os.WriteFile(ompFile, []byte("{\"type\":\"title\",\"title\":\"📡 MONIT: Watch GitHub\"}\n{\"type\":\"session\",\"id\":\""+ompID+"\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	readers := &PaneReaders{
		Home:   home,
		Getenv: func(string) string { return "" },
		Now:    func() float64 { return 1_700_000_000_000 },
	}
	extras := &PaneExtras{
		Asleep:       NewHerdrSleep(t.TempDir(), nil),
		SessionTitle: readers.SessionTitle,
		Agy: func(id string) (string, bool, bool) {
			if id == "p-agy" {
				return agyID, true, true
			}
			return "", false, false
		},
	}

	// agy pane whose terminal title is generic "agy" gets agy's real conversation title.
	agyPane := jsonx.NewObject()
	agyPane.Set("pane_id", "p-agy")
	agyPane.Set("agent", "agy")
	agyPane.Set("terminal_title_stripped", "agy")
	gotAgy := extras.Extras("p-agy", agyPane)
	if gotAgy == nil || gotAgy.Val("terminal_title_stripped") != "Monitor Magpie Twitter Feedback" {
		t.Fatalf("agy extras = %v", gotAgy)
	}

	// omp pane whose terminal title is just folder ("π > proj") gets omp's .jsonl session title.
	ompPane := jsonx.NewObject()
	ompPane.Set("pane_id", "p-omp")
	ompPane.Set("agent", "omp")
	ompPane.Set("cwd", "/tmp/proj")
	ompPane.Set("terminal_title_stripped", "π > proj")
	ompSess := jsonx.NewObject()
	ompSess.Set("agent", "omp")
	ompSess.Set("kind", "id")
	ompSess.Set("value", ompID)
	ompPane.Set("agent_session", ompSess)
	gotOmp := extras.Extras("p-omp", ompPane)
	if gotOmp == nil || gotOmp.Val("terminal_title_stripped") != "📡 MONIT: Watch GitHub" {
		t.Fatalf("omp extras = %v", gotOmp)
	}

	// Untitled omp pane falls back to OmpTitle(terminal_title_stripped, cwd).
	ompUntitled := jsonx.NewObject()
	ompUntitled.Set("pane_id", "p-omp-2")
	ompUntitled.Set("agent", "omp")
	ompUntitled.Set("cwd", "/tmp/proj")
	ompUntitled.Set("terminal_title_stripped", "π: Fallback Title")
	gotFallback := extras.Extras("p-omp-2", ompUntitled)
	if gotFallback == nil || gotFallback.Val("terminal_title_stripped") != "Fallback Title" {
		t.Fatalf("omp fallback extras = %v", gotFallback)
	}
}

func TestPaneReadersSessionTitleMissRetry(t *testing.T) {
	home := t.TempDir()
	now := 1_700_000_000_000.0
	readers := &PaneReaders{
		Home:   home,
		Getenv: func(string) string { return "" },
		Now:    func() float64 { return now },
	}
	ompID := "01a27e98-c193-7620-8fc2-98d93b970aea"
	pane := jsonx.NewObject()
	pane.Set("pane_id", "p-omp-new")
	pane.Set("agent", "omp")
	sess := jsonx.NewObject()
	sess.Set("agent", "pi")
	sess.Set("kind", "id")
	sess.Set("value", ompID)
	pane.Set("agent_session", sess)

	// Session known from astra-app-live.ts before .jsonl exists on disk.
	if got := readers.SessionTitle("p-omp-new", pane, ompID); got != "" {
		t.Fatalf("before jsonl: %q", got)
	}
	ompDir := filepath.Join(home, ".omp", "agent", "sessions", "--tmp-proj--")
	if err := os.MkdirAll(ompDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ompFile := filepath.Join(ompDir, "2026-12-16T11-24-29-971Z_"+ompID+".jsonl")
	if err := os.WriteFile(ompFile, []byte("{\"type\":\"title\",\"title\":\"⚡ FLASH: Add border flash\"}\n{\"type\":\"session\",\"id\":\""+ompID+"\"}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Picks up the newly written .jsonl after >2s (not waiting 30s).
	now += 2_500
	if got := readers.SessionTitle("p-omp-new", pane, ompID); got != "⚡ FLASH: Add border flash" {
		t.Fatalf("after 2.5s: got %q", got)
	}
}

// A sleeping chat's title stands for half a minute without a look at its
// file, and its file is read again at once when the chat wakes.
func TestPaneReadersSleepingTitleStands(t *testing.T) {
	home := t.TempDir()
	now := 1_700_000_000_000.0
	readers := &PaneReaders{
		Home:   home,
		Getenv: func(string) string { return "" },
		Now:    func() float64 { return now },
	}
	id := "01a27e98-c193-7620-8fc2-98d93b970aeb"
	pane := jsonx.NewObject()
	pane.Set("pane_id", "p-sleeps")
	pane.Set("agent", "omp")
	sess := jsonx.NewObject()
	sess.Set("agent", "pi")
	sess.Set("kind", "id")
	sess.Set("value", id)
	pane.Set("agent_session", sess)
	dir := filepath.Join(home, ".omp", "agent", "sessions", "--tmp-proj--")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "2026-12-16T11-24-29-971Z_"+id+".jsonl")
	stamp := time.Now().Add(-time.Hour)
	write := func(title string) {
		t.Helper()
		if err := os.WriteFile(file, []byte("{\"type\":\"title\",\"title\":\""+title+"\"}\n{\"type\":\"session\",\"id\":\""+id+"\"}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		stamp = stamp.Add(time.Minute)
		if err := os.Chtimes(file, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	want := func(when, title string) {
		t.Helper()
		if got := readers.SessionTitle("p-sleeps", pane, id); got != title {
			t.Fatalf("%s: %q, want %q", when, got, title)
		}
	}
	write("one")
	want("awake", "one")
	write("two")
	want("awake, the next read", "two")

	pane.Set("sleeping", true)
	write("three")
	want("as it goes to sleep", "three")
	write("four")
	now += 2_000
	want("asleep, two seconds later", "three")
	now += sleepingTitleMS - 4_000
	want("asleep, not yet due", "three")
	now += sleepingTitleMS
	want("asleep, due", "four")

	write("five")
	now += 2_000
	want("asleep again", "four")
	pane.Set("sleeping", false)
	want("woken", "five")
	pane.Set("sleeping", true)
	write("six")
	want("asleep once more: read as it goes", "six")
}
