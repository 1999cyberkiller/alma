package herdr

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// tnRig is a TurnNamer over fake transcripts, a model answered by hand and
// timers run by hand.
type tnRig struct {
	n          *TurnNamer
	timers     []func()
	asked      []string
	answers    []func(string, error)
	panes      map[string]*ttReader
	sessions   map[string]string
	lookupErr  map[string]error
	warns      []string
	redecorate int
	turns      *PaneTurnTitles
}

func newTNRig(t *testing.T, withModel bool, activity *LiveActivity) *tnRig {
	r := &tnRig{panes: map[string]*ttReader{}, sessions: map[string]string{}, lookupErr: map[string]error{}, turns: &PaneTurnTitles{}}
	after := func(ms float64, f func()) func() {
		r.timers = append(r.timers, f)
		return func() {}
	}
	var titles *TurnTitles
	if withModel {
		titles = NewTurnTitles(TurnTitlesOptions{
			Summarize: func(text string, done func(string, error)) {
				r.asked = append(r.asked, text)
				r.answers = append(r.answers, done)
			},
			After: after,
			Warn:  func(string, ...any) {},
		})
	}
	r.n = NewTurnNamer(TurnNamerOptions{
		Titles: titles,
		Transcript: func(paneID string) (TurnTailReader, string, bool, error) {
			if err := r.lookupErr[paneID]; err != nil {
				return nil, "", false, err
			}
			p := r.panes[paneID]
			if p == nil {
				return nil, "", false, nil
			}
			return p, r.sessions[paneID], true, nil
		},
		PaneTurns:  r.turns,
		Redecorate: func() { r.redecorate++ },
		Activity:   activity,
		After:      after,
		Warn:       func(f string, a ...any) { r.warns = append(r.warns, fmt.Sprintf(f, a...)) },
	})
	return r
}

func (r *tnRig) pane(id, session string, items ...*herdrtranscript.Item) {
	r.panes[id] = &ttReader{items: items}
	r.sessions[id] = session
}

func (r *tnRig) runTimers() {
	for len(r.timers) > 0 {
		f := r.timers[0]
		r.timers = r.timers[1:]
		f()
	}
}

func tnUser(id, text string) *herdrtranscript.Item {
	return &herdrtranscript.Item{ID: id, Kind: "user", Text: text}
}

func tnAgent(id, text string) *herdrtranscript.Item {
	return &herdrtranscript.Item{ID: id, Kind: "assistant", Text: text}
}

func tnSnap(panes ...string) any {
	list := []any{}
	for _, p := range panes {
		parts := strings.Split(p, ":") // id:agent:session:status
		o := obj("pane_id", parts[0], "agent", nil)
		if parts[1] != "" {
			o.Set("agent", parts[1])
		}
		if parts[2] != "" {
			o.Set("agent_session", obj("kind", "id", "value", parts[2]))
		}
		if len(parts) > 3 {
			o.Set("agent_status", parts[3])
		}
		list = append(list, o)
	}
	return obj("panes", list)
}

func TestTurnNamerNamesNewPanes(t *testing.T) {
	r := newTNRig(t, true, nil)
	r.pane("p1", "s1", tnUser("u1", "fix the login page"), tnAgent("a1", "fixed"))
	r.pane("p2", "s2", tnUser("u2", "/clear"), tnUser("u3", "write the release notes"))
	r.n.NameNewPanes(tnSnap("p1:claude:s1", "p2:codex:s2", "p3::"))
	if len(r.timers) != 2 {
		t.Fatalf("timers %d, want 2 (agent panes only)", len(r.timers))
	}
	r.runTimers()
	if len(r.asked) != 2 || r.asked[0] != "User: fix the login page\n\nAgent: fixed" {
		t.Fatalf("asked %q", r.asked)
	}
	r.answers[0]("Title: Fix login.", nil)
	// Not grounded: the user's own ask instead, past the bare slash command.
	r.answers[1]("Weather report", nil)
	if got := r.turns.Get("p1", "s1"); got != "Fix login" {
		t.Errorf("p1 title %q", got)
	}
	if got := r.turns.Get("p2", "s2"); got != "write the release notes" {
		t.Errorf("p2 title %q", got)
	}
	if r.redecorate != 2 {
		t.Errorf("redecorate %d", r.redecorate)
	}
	// Seen again in the same session: nothing to name; in another: named again.
	r.n.NameNewPanes(tnSnap("p1:claude:s1", "p2:codex:s2"))
	if len(r.timers) != 0 {
		t.Fatalf("named again in the same session")
	}
	r.sessions["p1"] = "s9"
	r.n.NameNewPanes(tnSnap("p1:claude:s9", "p2:codex:s2"))
	r.runTimers()
	if len(r.asked) != 3 {
		t.Fatalf("asked %d after a session change", len(r.asked))
	}
	r.answers[2]("Login fix", nil)
	if got := r.turns.Get("p1", "s9"); got != "Login fix" {
		t.Errorf("p1 title in s9 %q", got)
	}
	// The same name again changes nothing.
	r.n.NamePaneTurn("p1", 0)
	r.runTimers()
	if len(r.asked) != 3 || r.redecorate != 3 {
		t.Errorf("cached name asked %d redecorate %d", len(r.asked), r.redecorate)
	}
}

func TestTurnNamerWithoutModel(t *testing.T) {
	r := newTNRig(t, false, nil)
	r.pane("p1", "s1", tnUser("u1", "fix the login page"))
	r.n.NameNewPanes(tnSnap("p1:claude:s1"))
	r.n.NamePaneTurn("p1", 0)
	if len(r.timers) != 0 {
		t.Fatalf("named without a tool model")
	}
	if got := r.n.TurnTitle("p1", 0); got != "" {
		t.Errorf("TurnTitle %q", got)
	}
	called := false
	r.n.NamedTurnAsync("p1", 0, true, func(title, session string) {
		called = true
		if title != "" || session != "" {
			t.Errorf("named %q %q", title, session)
		}
	})
	if !called {
		t.Error("done not called")
	}
}

func TestTurnNamerLookupsAndErrors(t *testing.T) {
	r := newTNRig(t, true, nil)
	got := func(pane string, orAsk bool) [2]string {
		var out [2]string
		called := false
		r.n.NamedTurnAsync(pane, 0, orAsk, func(title, session string) { out, called = [2]string{title, session}, true })
		if !called {
			t.Fatalf("%s: not answered at once", pane)
		}
		return out
	}
	// A lookup error code (no transcript yet): nothing, quietly.
	if g := got("none", true); g != [2]string{} {
		t.Errorf("none %q", g)
	}
	r.lookupErr["boom"] = errors.New("copy failed")
	if g := got("boom", true); g != [2]string{} {
		t.Errorf("boom %q", g)
	}
	r.n.o.Transcript = func(paneID string) (TurnTailReader, string, bool, error) {
		if paneID == "bad" {
			return errReader{}, "s", true, nil
		}
		return nil, "", false, nil
	}
	if g := got("bad", true); g != [2]string{} {
		t.Errorf("bad %q", g)
	}
	if len(r.warns) != 2 || !strings.Contains(r.warns[0], "naming boom's turn failed: copy failed") || !strings.Contains(r.warns[1], "naming bad's turn failed: read failed") {
		t.Errorf("warns %q", r.warns)
	}
	if len(r.asked) != 0 {
		t.Errorf("asked %q", r.asked)
	}
}

type errReader struct{}

func (errReader) ReadBefore(int64, int) (*herdrtranscript.Page, error) {
	return nil, errors.New("read failed")
}

func TestTurnNamerNoAskNoModel(t *testing.T) {
	r := newTNRig(t, true, nil)
	r.pane("p1", "s1", tnAgent("a1", "hello"), tnUser("n", "Lead mode is on for this conversation"))
	var title string
	called := false
	r.n.NamedTurnAsync("p1", 0, true, func(t, _ string) { title, called = t, true })
	if !called || title != "" || len(r.asked) != 0 {
		t.Errorf("no turn: title %q called %v asked %q", title, called, r.asked)
	}
	// A notification's turn: the model's name or nothing, never the ask.
	r.pane("p2", "s2", tnUser("u1", "fix the login page"))
	done := ""
	answered := false
	r.n.TurnTitleAsync("p2", 0, func(s string) { done, answered = s, true })
	r.answers[0]("Weather", nil)
	if !answered || done != "" {
		t.Errorf("ungrounded turn title %q answered %v", done, answered)
	}
	// A slow model: the notification goes on without it.
	r.pane("p3", "s3", tnUser("u3", "deploy the site"))
	answered = false
	r.n.TurnTitleAsync("p3", 0, func(s string) { done, answered = s, true })
	r.runTimers() // the 6s wait
	if !answered || done != "" {
		t.Errorf("timed out title %q answered %v", done, answered)
	}
}

func TestTurnNamerActivity(t *testing.T) {
	var sent []*jsonx.Object
	a := NewLiveActivity(LiveActivityOptions{File: filepath.Join(t.TempDir(), "la.json"), Send: func(o *jsonx.Object) { sent = append(sent, o) }, Now: func() float64 { return 1e12 }, After: func(float64, func()) func() { return func() {} }})
	r := newTNRig(t, true, a)
	r.pane("w", "sw", tnUser("u1", "fix the login page"))
	r.pane("b", "sb", tnUser("u2", "deploy the site"))
	r.pane("i", "si", tnUser("u3", "idle one"))
	snap := tnSnap("w:claude:sw:working", "b:claude:sb:blocked", "i:claude:si:idle")
	r.n.NameActivityTurns(snap)
	if len(r.timers) != 0 {
		t.Fatalf("named for an activity that isn't running")
	}
	a.Register(obj("token", "t", "environment", "development"), snap)
	r.n.NameActivityTurns(snap)
	if len(r.timers) != 2 {
		t.Fatalf("timers %d, want working and blocked only", len(r.timers))
	}
	r.runTimers()
	if len(r.asked) != 2 {
		t.Fatalf("asked %q", r.asked)
	}
	r.answers[0]("Login fix", nil)
	r.answers[1]("Weather", nil)
	a.mu.Lock()
	turns := map[string]string{}
	for k, v := range a.turns {
		turns[k] = v
	}
	a.mu.Unlock()
	if len(turns) != 1 || turns["w"] != "Login fix" {
		t.Errorf("activity turns %v", turns)
	}
	if r.redecorate != 0 {
		t.Errorf("the activity's naming redecorated tabs")
	}
}

func TestTurnNamerKeepsTopicAcrossFollowUpNudges(t *testing.T) {
	r := newTNRig(t, true, nil)
	r.pane("p1", "s1", tnUser("u1", "\"/Users/me/Library/Application Support/astra-app/herdr/uploads/a.png\" 修复自动命名规则"), tnAgent("a1", "排查中"))
	r.n.NameNewPanes(tnSnap("p1:pi:s1"))
	r.runTimers()
	if len(r.asked) != 1 || r.asked[0] != "User: 修复自动命名规则\n\nAgent: 排查中" {
		t.Fatalf("asked %q", r.asked)
	}
	r.answers[0]("修复自动命名规则", nil)
	if got := r.turns.Get("p1", "s1"); got != "修复自动命名规则" {
		t.Fatalf("initial title %q", got)
	}

	// User replies "请继续" / "继续": TurnNamer traces back to u1 and reuses its cached title without calling the model again.
	r.pane("p1", "s1",
		tnUser("u1", "\"/Users/me/Library/Application Support/astra-app/herdr/uploads/a.png\" 修复自动命名规则"),
		tnAgent("a1", "排查中"),
		tnUser("u2", "请继续"),
		tnUser("u3", "继续"),
	)
	r.n.NamePaneTurn("p1", 0)
	r.runTimers()
	if len(r.asked) != 1 {
		t.Fatalf("follow-up should reuse cached u1 title, got %d asks: %q", len(r.asked), r.asked)
	}
	if got := r.turns.Get("p1", "s1"); got != "修复自动命名规则" {
		t.Fatalf("title after follow-up %q", got)
	}
}

func TestTurnTitlesDropsGenericOnLoad(t *testing.T) {
	file := filepath.Join(t.TempDir(), "turn-titles.json")
	if err := os.WriteFile(file, []byte(`[["s\u0000u1","用户要求继续"],["s\u0000u2","PNG upload path"],["s\u0000u3","修复 Chat 自动命名"]]`), 0o644); err != nil {
		t.Fatal(err)
	}
	var calls int
	tt := NewTurnTitles(TurnTitlesOptions{
		File: file,
		Summarize: func(turn string, done func(string, error)) {
			calls++
			done("修复登录页光标", nil)
		},
		After: func(float64, func()) func() { return func() {} },
		Warn:  func(string, ...any) {},
	})
	if got := tt.TitleOf("s", "u3", "User: Chat 自动命名", 1000); got != "修复 Chat 自动命名" || calls != 0 {
		t.Fatalf("real title got=%q calls=%d", got, calls)
	}
	if got := tt.TitleOf("s", "u1", "User: 修复登录页光标", 1000); got != "修复登录页光标" || calls != 1 {
		t.Fatalf("evicted title got=%q calls=%d", got, calls)
	}
}

func TestReadLatestTurnFallsBackToTranscriptReadHead(t *testing.T) {
	file := filepath.Join(t.TempDir(), "session.jsonl")
	pad := strings.Repeat("x", 12*1024)
	lines := []string{
		`{"type":"session","version":3,"id":"s1"}`,
		`{"type":"message","id":"u1","message":{"role":"user","content":[{"type":"text","text":"/loop 盯一下推特上关于 alma 的反馈并修复上线"}]}}`,
	}
	for i := 0; i < 40; i++ {
		lines = append(lines,
			fmt.Sprintf(`{"type":"message","id":"a%d","message":{"role":"assistant","content":[{"type":"toolCall","id":"c%d","name":"bash","arguments":{"command":"echo poll"}}]}}`, i, i),
			fmt.Sprintf(`{"type":"message","id":"r%d","message":{"role":"toolResult","toolCallId":"c%d","toolName":"bash","content":[{"type":"text","text":"%s"}]}}`, i, i, pad),
		)
	}
	lines = append(lines,
		`{"type":"message","id":"u2","message":{"role":"user","content":[{"type":"text","text":"请继续"}]}}`,
		`{"type":"message","id":"af","message":{"role":"assistant","content":[{"type":"text","text":"本轮推特反馈已核查完毕"}]}}`,
	)
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tr := &herdrtranscript.Transcript{Path: file, Format: herdrtranscript.Pi}
	got, err := ReadLatestTurnPages(tr, 10, 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.ID != "u1" || got.Asked != "/loop 盯一下推特上关于 alma 的反馈并修复上线" || !strings.Contains(got.Text, "本轮推特反馈已核查完毕") {
		t.Fatalf("unexpected head fallback turn: %+v", got)
	}
}

func TestTurnNamerRetriesWhileWorking(t *testing.T) {
	r := newTNRig(t, true, nil)
	working := map[string]bool{"p1": true, "p2": false}
	r.n.o.IsWorking = func(id string) bool { return working[id] }
	r.n.NameNewPanes(tnSnap("p1:omp:s1:working", "p2:omp:s2:idle"))
	// Both start with no transcript yet: first pass finds nothing.
	if len(r.timers) != 2 {
		t.Fatalf("initial timers %d, want 2", len(r.timers))
	}
	first := r.timers
	r.timers = nil
	for _, fn := range first {
		fn()
	}
	// Only the working pane schedules a retry; the idle pane does not.
	if len(r.timers) != 1 {
		t.Fatalf("retry timers %d, want 1 (working pane only)", len(r.timers))
	}
	// Transcript lands before the retry fires.
	r.pane("p1", "s1", tnUser("u1", "fix empty omp chat and tab title"))
	r.runTimers()
	if len(r.asked) != 1 {
		t.Fatalf("asked %q", r.asked)
	}
	r.answers[0]("Fix empty OMP chat", nil)
	if got := r.turns.Get("p1", "s1"); got != "Fix empty OMP chat" {
		t.Fatalf("p1 title %q", got)
	}
	if r.redecorate != 1 {
		t.Fatalf("redecorate %d, want 1", r.redecorate)
	}
}

// TestTurnNamerMirrorsNode: the lines of index.ts this port follows are
// still there.
func TestTurnNamerMirrorsNode(t *testing.T) {
	src := readNodeSource(t, "index.ts")
	for _, want := range []string{
		"for (const id of this.paneTurns.seen(panes)) this.namePaneTurn(id, 0);",
		"void this.namedTurn(paneId, Infinity, true).then(named => {",
		"if (named && this.paneTurns.set(paneId, named.session, named.title)) this.hub.redecorate();",
		"for (const p of panes) if (p.agent_status === 'working' || p.agent_status === 'blocked') this.nameTurnForActivity(p.pane_id, 0);",
		"if (!this.turnTitles || !this.activity.active) return;",
		"void this.turnTitle(paneId, Infinity).then(title => {",
		"if (title) this.activity.setTurnTitle(paneId, title);",
		"await this.prepareTranscript(paneId);",
		"const turn = readLatestTurn(found.transcript);",
		"const named = turn ? await this.turnTitles.titleOf(found.sessionId, turn, timeoutMs) : null;",
		"const title = named ?? (orAsk && turn ? askTitle(turn.asked) : null);",
		"return title ? { title, session: found.sessionId } : null;",
		"console.warn(`[herdr] naming ${paneId}'s turn failed: ${err}`);",
		"if (change.to === 'working') this.nameTurnForActivity(change.pane_id, 1_500);",
		"this.namePaneTurn(change.pane_id, change.to === 'working' ? 1_500 : 0);",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("index.ts no longer has %q", want)
		}
	}
}

// slowReader is a transcript whose reads are counted and held.
type slowReader struct {
	ttReader
	enter func()
	wait  chan struct{}
}

func (r *slowReader) ReadBefore(end int64, want int) (*herdrtranscript.Page, error) {
	r.enter()
	<-r.wait
	return r.ttReader.ReadBefore(end, want)
}

// TestTurnNamerReadsFewAtOnce: the first snapshot after a start names every
// pane, but only a couple of transcripts are read at a time (all at once,
// 462 panes took 0.9 GB); a notification's title doesn't wait behind them.
func TestTurnNamerReadsFewAtOnce(t *testing.T) {
	const panes = 40
	r := newTNRig(t, true, nil)
	r.n.o.After = func(_ float64, f func()) func() { go f(); return func() {} }
	entered, wait := make(chan struct{}, panes), make(chan struct{})
	readers := map[string]*slowReader{}
	var list []string
	for i := range panes {
		id := fmt.Sprintf("p%d", i)
		// Nothing to name, so the model is left out of it.
		readers[id] = &slowReader{enter: func() { entered <- struct{}{} }, wait: wait}
		list = append(list, id+":claude:s"+id+":idle")
	}
	r.n.o.Transcript = func(id string) (TurnTailReader, string, bool, error) {
		if id == "note" {
			return &ttReader{}, "note", true, nil
		}
		return readers[id], "s" + id, true, nil
	}
	r.n.NameNewPanes(tnSnap(list...))
	for range turnReadsAtOnce {
		<-entered
	}
	select {
	case <-entered:
		t.Fatalf("more than %d transcripts read at once", turnReadsAtOnce)
	case <-time.After(50 * time.Millisecond):
	}
	r.n.TurnTitle("note", 0) // would hang here
	close(wait)
	for range panes - turnReadsAtOnce {
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatal("a pane was never read")
		}
	}
}
