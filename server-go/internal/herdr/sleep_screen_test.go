package herdr

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// wrapRows folds s into rows of n columns, as a terminal shows it.
func wrapRows(s string, n int) string {
	var rows []string
	for len(s) > n {
		rows = append(rows, s[:n])
		s = s[n:]
	}
	return strings.Join(append(rows, s), "\n")
}

const lzyleoSession = "019d80e0-5c11-7d53-9bb5-c3c74d5a1234"

// lzyleoScreen is a Codex chat Alma put to sleep: Codex's own resume hint,
// then the notice typed into the shell, then the prompt (Discord: lzyleo.).
func lzyleoScreen(cols int) string {
	return strings.Join([]string{
		"Token usage: total=181,204 input=170,112 output=11,092",
		"To continue this session, run: codex resume " + lzyleoSession,
		wrapRows("lzyleo@mac proj %"+sleepNoticeText, cols),
		"lzyleo@mac proj % ",
	}, "\n")
}

func TestScreenShowsAsleep(t *testing.T) {
	for cols := 60; cols <= 400; cols++ {
		if !ScreenShowsAsleep(lzyleoScreen(cols)) {
			t.Fatalf("%d columns: the sleep notice above the prompt is not seen", cols)
		}
	}
	// Typed into since: no longer the notice at the end.
	typed := lzyleoScreen(80) + "ls\nREADME.md  src\nlzyleo@mac proj % "
	if ScreenShowsAsleep(typed) {
		t.Fatal("a command run after the notice still reads as asleep")
	}
	// A disconnect with no notice.
	disc := "To continue this session, run: codex resume " + lzyleoSession + "\nlzyleo@mac proj % "
	if ScreenShowsAsleep(disc) {
		t.Fatal("a plain disconnect reads as asleep")
	}
	// The agent started again over it.
	if ScreenShowsAsleep(lzyleoScreen(80) + "codex resume " + lzyleoSession + "\n\n› Ask Codex to do anything\n  gpt-5.5 high · 100% left") {
		t.Fatal("a resumed agent reads as asleep")
	}
}

// lzyleoRig is PaneExtras over real PaneReaders reading a fixed screen.
func lzyleoRig(t *testing.T, screen *string) (*PaneExtras, *HerdrSleep, *float64) {
	t.Helper()
	now := 1_000_000.0
	sl := NewHerdrSleep(filepath.Join(t.TempDir(), "sleeping.json"), nil)
	sl.Now = func() float64 { return now }
	readers := &PaneReaders{
		EnableHealth: true,
		Now:          func() float64 { return now },
		Spawn:        func(f func()) { f() },
		Redecorate:   func() {},
		Call: func(method string, params any, _ time.Duration) (any, error) {
			return obj("read", obj("text", *screen)), nil
		},
	}
	x := &PaneExtras{Asleep: sl, PaneHealth: readers.PaneHealth, StaleBlocked: readers.StaleBlocked, AsleepScreen: readers.AsleepScreen}
	return x, sl, &now
}

func asleepEntry(id string) any {
	return obj("pane_id", id, "agent", "codex",
		"agent_session", obj("agent", "codex", "kind", "id", "value", lzyleoSession),
		"args", []any{"--yolo"}, "cwd", "/w/proj", "terminal_title", "Fix the build",
		"slept_at", 1.0, "asleep", true)
}

// A sleeping Codex chat whose pane herdr names "codex" again (a restart,
// a stale report) stays asleep while the screen still ends at the notice,
// and is never taken for a disconnect.
func TestSleepingCodexStaleAgentStaysAsleep(t *testing.T) {
	screen := lzyleoScreen(80)
	x, sl, now := lzyleoRig(t, &screen)
	sl.Add(objOf(asleepEntry("hc:w1-1")))
	raw := obj("pane_id", "hc:w1-1", "agent", "codex", "agent_status", "idle", "cwd", "/w/proj")
	for i := 0; i < 6; i++ {
		*now += 5_000
		out := x.Extras("hc:w1-1", raw)
		if out == nil || out.Val("sleeping") != true || out.Val("blocked_kind") != nil || out.Val("agent_status") != "idle" {
			t.Fatalf("pass %d: want idle and sleeping, got %s", i, js(out))
		}
		if !sl.Has("hc:w1-1") {
			t.Fatalf("pass %d: the sleep entry was dropped", i)
		}
	}
	// The agent really runs again: the screen moved on, so it wakes.
	screen = lzyleoScreen(80) + "codex resume " + lzyleoSession + "\n\n› Ask Codex to do anything\n  gpt-5.5 high · 100% left"
	for i := 0; i < 4 && sl.Has("hc:w1-1"); i++ {
		*now += 5_000
		x.Extras("hc:w1-1", raw)
	}
	if sl.Has("hc:w1-1") {
		t.Fatal("a chat whose agent runs again is still filed asleep")
	}
}

// A chat whose entry is already gone (lzyleo's four panes) but whose
// screen ends at the notice is filed asleep again, not shown disconnected.
func TestAsleepScreenWithoutEntryIsAdopted(t *testing.T) {
	screen := lzyleoScreen(100)
	x, sl, now := lzyleoRig(t, &screen)
	raw := obj("pane_id", "hc:w1-2", "agent_status", "idle", "cwd", "/w/proj")
	var out = x.Extras("hc:w1-2", raw)
	for i := 0; i < 3; i++ {
		*now += 5_000
		out = x.Extras("hc:w1-2", raw)
		if out != nil && out.Val("blocked_kind") == "disconnected" {
			t.Fatalf("pass %d: an asleep chat shows disconnected: %s", i, js(out))
		}
	}
	if out == nil || out.Val("sleeping") != true || out.Val("agent") != "codex" {
		t.Fatalf("want it shown asleep as codex, got %s", js(out))
	}
	e := sl.Get("hc:w1-2")
	if e == nil || e.Val("asleep") != true || routeField(e, "agent_session", "value") != lzyleoSession {
		t.Fatalf("want it filed asleep with its session, got %s", js(e))
	}

	// A real disconnect still shows as one.
	screen = "To continue this session, run: codex resume " + lzyleoSession + "\nlzyleo@mac proj % "
	raw3 := obj("pane_id", "hc:w1-3", "agent", "codex", "agent_status", "idle")
	x.Extras("hc:w1-3", raw3)
	*now += 5_000
	if out := x.Extras("hc:w1-3", raw3); out == nil || out.Val("blocked_kind") != "disconnected" || sl.Has("hc:w1-3") {
		t.Fatalf("a real disconnect: got %s", js(out))
	}
}

// A chat woken a moment ago may still show the notice: it is not put back.
func TestJustWokenChatIsNotAdopted(t *testing.T) {
	screen := lzyleoScreen(80)
	x, sl, now := lzyleoRig(t, &screen)
	sl.Add(objOf(asleepEntry("hc:w1-4")))
	sl.Wake("hc:w1-4", *now)
	raw := obj("pane_id", "hc:w1-4", "agent_status", "idle")
	for i := 0; i < 3; i++ {
		*now += 2_000
		x.Extras("hc:w1-4", raw)
	}
	if sl.Has("hc:w1-4") {
		t.Fatal("a just-woken chat was filed asleep again")
	}
}
