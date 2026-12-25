package acpsession

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// acp-session-lifecycle.test.ts, against a fake agent and a fake clock.

type mgrAgent struct {
	pid     int
	mu      sync.Mutex
	cancels []string
	closed  bool
}

func (a *mgrAgent) Pid() int { return a.pid }
func (a *mgrAgent) SessionCancel(id string) {
	a.mu.Lock()
	a.cancels = append(a.cancels, id)
	a.mu.Unlock()
}
func (a *mgrAgent) Close() { a.mu.Lock(); a.closed = true; a.mu.Unlock() }

type mgrRig struct {
	t        *testing.T
	m        *Manager
	mu       sync.Mutex
	now      time.Time
	spawns   []SpawnRequest
	agents   []*mgrAgent
	disposed []string // key, "!" suffix when immediate
	writes   map[string][]TurnState
	removed  []string
	table    []ProcessInfo
	killed   []TurnCommandPlan
	pending  []string
	ctxTurn  [2]string
}

func newRig(t *testing.T) *mgrRig {
	r := &mgrRig{t: t, now: time.Unix(1_700_000_000, 0), writes: map[string][]TurnState{}}
	r.m = NewManager(ManagerDeps{
		Host: fakeHost(t, nil),
		Now:  func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now },
		Spawn: func(req SpawnRequest) (Agent, error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.spawns = append(r.spawns, req)
			a := &mgrAgent{pid: 200}
			r.agents = append(r.agents, a)
			return a, nil
		},
		Dispose: func(s *Session, imm bool) {
			r.mu.Lock()
			defer r.mu.Unlock()
			k := s.Key
			if imm {
				k += "!"
			}
			r.disposed = append(r.disposed, k)
		},
		ClaudeExecutableEnv: func(string, []string, map[string]*string) map[string]string { return nil },
		ListProcesses:       func() []ProcessInfo { r.mu.Lock(); defer r.mu.Unlock(); return r.table },
		KillTurnCommands: func(p TurnCommandPlan) int {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.killed = append(r.killed, p)
			return len(p.Pids)
		},
		WriteTurnState: func(f string, st TurnState) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.writes[f] = append(r.writes[f], st)
		},
		RemoveTurnFile: func(f string) { r.mu.Lock(); defer r.mu.Unlock(); r.removed = append(r.removed, f) },
		TurnDir:        filepath.Join(t.TempDir(), "astra-app-acp-turns"),
		APIPort:        "24001",
		OwnPid:         alma,
		TurnContext: func(context.Context) (string, string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return r.ctxTurn[0], r.ctxTurn[1]
		},
		CancelGrace:       50 * time.Millisecond,
		OnPendingCleanup:  func(tid string) { r.pending = append(r.pending, tid) },
		Log:               func(string, ...any) {},
		DisableAutoReaper: true,
	})
	return r
}

func (r *mgrRig) advance(d time.Duration) { r.mu.Lock(); r.now = r.now.Add(d); r.mu.Unlock() }
func (r *mgrRig) disposedKeys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.disposed...)
}

func (r *mgrRig) session(tid string, cfg ...SessionConfig) *Session {
	r.t.Helper()
	c := SessionConfig{Command: "codex-acp", Cwd: "/w"}
	if len(cfg) > 0 {
		c = cfg[0]
	}
	s, err := r.m.GetOrCreate(tid, "p", c)
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

func TestManagerTTLReap(t *testing.T) {
	r := newRig(t)
	r.session("t1")
	r.advance(AcpIdleTTL - time.Second)
	if got := r.m.ReapIdle(r.m.d.Now()); len(got) != 0 {
		t.Fatalf("early: %v", got)
	}
	r.advance(time.Second)
	if got := r.m.ReapIdle(r.m.d.Now()); !reflect.DeepEqual(got, []string{"t1:p"}) || r.m.Has("t1", "p") {
		t.Fatalf("reap: %v", got)
	}
	if len(r.removed) != 1 || !reflect.DeepEqual(r.disposedKeys(), []string{"t1:p"}) {
		t.Fatalf("%v %v", r.removed, r.disposed)
	}
}

func TestManagerNeverReapsInFlight(t *testing.T) {
	r := newRig(t)
	s := r.session("t1")
	release := make(chan struct{})
	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		r.m.Prompt(context.Background(), s, "sid", func() (any, error) { close(started); <-release; return nil, nil })
		close(done)
	}()
	<-started
	r.advance(AcpIdleTTL * 3)
	if got := r.m.ReapIdle(r.m.d.Now()); len(got) != 0 {
		t.Fatalf("reaped mid-prompt: %v", got)
	}
	close(release)
	<-done
	// The settle restarted the clock: still alive right after.
	if !r.m.Has("t1", "p") {
		t.Fatal("reaped on settle")
	}
	r.advance(AcpIdleTTL)
	if got := r.m.ReapIdle(r.m.d.Now()); len(got) != 1 {
		t.Fatalf("after: %v", got)
	}
}

func TestManagerReuseTouches(t *testing.T) {
	r := newRig(t)
	a := r.session("t1")
	r.advance(AcpIdleTTL - time.Minute)
	if b := r.session("t1"); b != a || len(r.spawns) != 1 {
		t.Fatal("not reused")
	}
	r.advance(2 * time.Minute)
	if got := r.m.ReapIdle(r.m.d.Now()); len(got) != 0 {
		t.Fatalf("reuse did not restart the clock: %v", got)
	}
}

func TestManagerIdleCap(t *testing.T) {
	r := newRig(t)
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
		r.session(id)
		r.advance(time.Minute)
	}
	r.advance(2 * time.Minute)
	got := r.m.ReapIdle(r.m.d.Now())
	if !reflect.DeepEqual(got, []string{"a:p", "b:p"}) {
		t.Fatalf("cap: %v", got)
	}
	var alive []bool
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
		alive = append(alive, r.m.Has(id, "p"))
	}
	if !reflect.DeepEqual(alive, []bool{false, false, true, true, true, true}) {
		t.Fatal(alive)
	}
}

func TestManagerCapSparesFresh(t *testing.T) {
	r := newRig(t)
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		r.session(id)
	}
	r.advance(time.Minute)
	if got := r.m.ReapIdle(r.m.d.Now()); len(got) != 0 {
		t.Fatalf("took a just-created agent: %v", got)
	}
}

func TestManagerCancel(t *testing.T) {
	r := newRig(t)
	s := r.session("t1")
	a := r.agents[0]
	// Honoured: the prompt ends on cancel; the session stays.
	ctx, cancel := context.WithCancel(context.Background())
	stop := make(chan struct{})
	started := make(chan struct{})
	go func() {
		<-started
		cancel()
		time.Sleep(5 * time.Millisecond)
		close(stop)
	}()
	r.m.Prompt(ctx, s, "sid", func() (any, error) { close(started); <-stop; return nil, errors.New("cancelled") })
	time.Sleep(100 * time.Millisecond)
	if !reflect.DeepEqual(a.cancels, []string{"sid"}) || !r.m.Has("t1", "p") || len(r.disposedKeys()) != 0 {
		t.Fatalf("honoured: %v %v", a.cancels, r.disposed)
	}
	// Ignored: the agent keeps the prompt open past the grace → disposed.
	ctx2, cancel2 := context.WithCancel(context.Background())
	hang := make(chan struct{})
	started2 := make(chan struct{})
	go func() { <-started2; cancel2() }()
	go r.m.Prompt(ctx2, s, "sid", func() (any, error) { close(started2); <-hang; return nil, nil })
	deadline := time.Now().Add(2 * time.Second)
	for r.m.Has("t1", "p") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(hang)
	if r.m.Has("t1", "p") || !reflect.DeepEqual(r.disposedKeys(), []string{"t1:p"}) {
		t.Fatalf("ignored: %v", r.disposed)
	}
}

func TestManagerQuitAndCleanups(t *testing.T) {
	r := newRig(t)
	r.session("t1")
	r.m.GetOrCreate("t1", "q", SessionConfig{Command: "x", Cwd: "/w"})
	r.m.GetOrCreate("t1", "z", SessionConfig{Command: "x", Cwd: "/w"})
	r.session("t2")
	if n := r.m.CleanupOtherProviders("t1", "p"); n != 2 || !r.m.Has("t1", "p") || r.m.Has("t1", "q") {
		t.Fatal(n)
	}
	r.m.CleanupThread("t1")
	if r.m.Has("t1", "p") || !reflect.DeepEqual(r.pending, []string{"t1"}) {
		t.Fatal("thread cleanup")
	}
	r.m.CleanupAll()
	if got := r.disposedKeys(); !reflect.DeepEqual(got, []string{"t1:q", "t1:z", "t1:p", "t2:p!"}) {
		t.Fatalf("%v", got)
	}
	if len(r.m.Info()) != 0 {
		t.Fatal("left")
	}
}

func TestManagerRecreateOnCwdOrEnv(t *testing.T) {
	r := newRig(t)
	a := r.session("t1")
	b := r.session("t1", SessionConfig{Command: "codex-acp", Cwd: "/other"})
	if a == b || !reflect.DeepEqual(r.disposedKeys(), []string{"t1:p"}) || len(r.spawns) != 2 {
		t.Fatal("cwd change")
	}
	k := "sk"
	c := r.session("t1", SessionConfig{Command: "codex-acp", Cwd: "/other", APIProviderEnv: map[string]*string{"ANTHROPIC_API_KEY": &k}})
	if c == b || len(r.spawns) != 3 {
		t.Fatal("env change")
	}
	k2 := "sk"
	if d := r.session("t1", SessionConfig{Command: "codex-acp", Cwd: "/other", APIProviderEnv: map[string]*string{"ANTHROPIC_API_KEY": &k2}}); d != c {
		t.Fatal("equal env recreated")
	}
}

func TestManagerSpawnEnvAndTurnFile(t *testing.T) {
	r := newRig(t)
	s := r.session("t1")
	env := r.spawns[0].Env
	if env["ALMA_THREAD_ID"] != "t1" || !strings.Contains(env[TurnFileEnv], "astra-app-acp-turns") || !strings.HasSuffix(env[TurnFileEnv], ".json") || env[TurnFileEnv] != s.TurnFile {
		t.Fatalf("env: %v", env)
	}
	if env["ALMA_API_URL"] != "http://localhost:24001" {
		t.Fatal(env["ALMA_API_URL"])
	}
	if w := r.writes[s.TurnFile]; len(w) != 1 || w[0] != (TurnState{ThreadID: "t1"}) {
		t.Fatalf("first write: %v", w)
	}
	// A subagent's session runs its commands under the parent thread.
	sub, _ := r.m.GetOrCreate("sub-1", "p", SessionConfig{Command: "codex-acp", Cwd: "/w", RequestThreadID: "parent"})
	if r.spawns[1].Env["ALMA_THREAD_ID"] != "parent" || sub.AlmaThreadID != "parent" {
		t.Fatal(r.spawns[1].Env)
	}
	if sub.TurnFile == s.TurnFile {
		t.Fatal("two threads share a turn file")
	}
	// Each prompt writes its message; the end clears it.
	r.ctxTurn = [2]string{"t1", "m-1"}
	r.m.Prompt(context.Background(), s, "sid", func() (any, error) { return nil, nil })
	want := []TurnState{{ThreadID: "t1"}, {ThreadID: "t1", MessageID: "m-1"}, {ThreadID: "t1"}}
	if got := r.writes[s.TurnFile]; !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	r.m.CleanupForProvider("t1", "p")
	if len(r.removed) != 1 || r.removed[0] != s.TurnFile {
		t.Fatalf("removed %v", r.removed)
	}
}

func TestManagerStopKillsTurnCommands(t *testing.T) {
	r := newRig(t)
	r.table = before
	s := r.session("t1")
	ctx, cancel := context.WithCancel(context.Background())
	stop := make(chan struct{})
	r.m.Prompt(ctx, s, "sid", func() (any, error) {
		// The baseline read runs in the background; let it land.
		time.Sleep(20 * time.Millisecond)
		r.mu.Lock()
		r.table = during
		r.mu.Unlock()
		go func() { cancel(); time.Sleep(20 * time.Millisecond); close(stop) }()
		<-stop
		return nil, nil
	})
	deadline := time.Now().Add(2 * time.Second)
	for {
		r.mu.Lock()
		n := len(r.killed)
		r.mu.Unlock()
		if n > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.killed) != 1 || !reflect.DeepEqual(sorted(r.killed[0].Pids), []int{300, 301, 302}) || !reflect.DeepEqual(r.killed[0].Groups, []int{300}) {
		t.Fatalf("%+v", r.killed)
	}
}

func TestManagerStopWithoutBaselineKillsNothing(t *testing.T) {
	r := newRig(t)
	s := r.session("t1") // empty ps table: no baseline
	if n := r.m.killTurnCommands(s); n != 0 || len(r.killed) != 0 {
		t.Fatal(n)
	}
}

func TestManagerCommandsAndModels(t *testing.T) {
	r := newRig(t)
	s, _ := r.m.GetOrCreate("t1", "p", SessionConfig{Command: "x", Cwd: "/w", LinkedProviderID: "lp", TargetModelID: "m", PassthroughModelIDs: []string{"a", "b"}})
	var got [][]AvailableCommand
	unsub := r.m.SubscribeCommands("t1", "p", func(c []AvailableCommand) { got = append(got, c) })
	r.m.SetAvailableCommands(s, []AvailableCommand{{Name: "init"}})
	unsub()
	r.m.SetAvailableCommands(s, []AvailableCommand{{Name: "x"}})
	if len(got) != 1 || r.m.AvailableCommands("t1", "p")[0].Name != "x" || len(r.m.AvailableCommands("no", "p")) != 0 {
		t.Fatal(got)
	}
	r.m.SetSessionModel("t1", "p", "opus")
	if s.CurrentModelID() != "opus" || r.m.TargetModelForLinkedProvider("lp") != "m" || !reflect.DeepEqual(r.m.PassthroughModelsForLinkedProvider("lp"), []string{"a", "b"}) {
		t.Fatal("models")
	}
	b, _ := json.Marshal(r.m.Info())
	if !strings.Contains(string(b), `"threadId":"t1"`) {
		t.Fatal(string(b))
	}
}

func TestManagerReapDefersWhileBackgroundProcessesAlive(t *testing.T) {
	r := newRig(t)
	r.table = before
	s := r.session("t1")

	// Prompt 1 starts and leaves a background process running after normal end_turn.
	r.m.Prompt(context.Background(), s, "sid", func() (any, error) {
		time.Sleep(15 * time.Millisecond) // let sessionBaseline settle
		r.mu.Lock()
		r.table = during // adds sandbox-exec(300) -> zsh(301) -> sleep(302)
		r.mu.Unlock()
		return nil, nil
	})

	// Past AcpIdleTTL: idle reap must defer while the turn-spawned job is alive.
	r.advance(AcpIdleTTL + time.Minute)
	if got := r.m.ReapIdle(r.m.d.Now()); len(got) != 0 || !r.m.Has("t1", "p") {
		t.Fatalf("reaped session with active background job: %v", got)
	}

	// Second turn runs and finishes; original background job from turn 1 is still alive.
	r.m.Prompt(context.Background(), s, "sid", func() (any, error) { return nil, nil })
	r.advance(AcpIdleTTL + time.Minute)
	if got := r.m.ReapIdle(r.m.d.Now()); len(got) != 0 || !r.m.Has("t1", "p") {
		t.Fatalf("reaped session across turns while turn-1 bg job still alive: %v", got)
	}

	// Once the background job exits, the next reap reclaims the idle agent.
	r.mu.Lock()
	r.table = before
	r.mu.Unlock()
	if got := r.m.ReapIdle(r.m.d.Now()); !reflect.DeepEqual(got, []string{"t1:p"}) || r.m.Has("t1", "p") {
		t.Fatalf("did not reap after bg job exited: %v", got)
	}
}

func TestManagerReapIdleCapSparesBackgroundSession(t *testing.T) {
	r := newRig(t)
	r.table = before
	// Give each spawned agent a distinct pid so their trees do not collide.
	nextPid := 200
	r.m.d.Spawn = func(req SpawnRequest) (Agent, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.spawns = append(r.spawns, req)
		a := &mgrAgent{pid: nextPid}
		nextPid += 100
		r.agents = append(r.agents, a)
		return a, nil
	}
	baseTable := []ProcessInfo{
		pi(alma, 1, "Alma"),
		pi(200, alma, "codex-acp"),
		pi(201, 200, "codex", 201),
		pi(300, alma, "codex-acp"),
		pi(400, alma, "codex-acp"),
		pi(500, alma, "codex-acp"),
		pi(600, alma, "codex-acp"),
		pi(700, alma, "codex-acp"),
	}
	r.table = baseTable
	sA := r.session("a")
	r.m.Prompt(context.Background(), sA, "sid", func() (any, error) {
		time.Sleep(15 * time.Millisecond)
		r.mu.Lock()
		r.table = append(slices.Clone(baseTable), pi(250, 201, "/bin/zsh", 250), pi(251, 250, "python3", 250))
		r.mu.Unlock()
		return nil, nil
	})
	r.advance(time.Minute)
	for _, id := range []string{"b", "c", "d", "e", "f"} {
		r.session(id)
		r.advance(time.Minute)
	}
	r.advance(2 * time.Minute)
	// a has a background job; b..f are 5 truly idle sessions (> cap 4), so only b is reaped.
	got := r.m.ReapIdle(r.m.d.Now())
	if !reflect.DeepEqual(got, []string{"b:p"}) {
		t.Fatalf("expected only b:p reaped over cap, got %v", got)
	}
	if !r.m.Has("a", "p") {
		t.Fatal("background session a was evicted by idle cap")
	}
	// Explicit thread cleanup still disposes immediately even with background jobs alive.
	r.m.CleanupThread("a")
	if r.m.Has("a", "p") {
		t.Fatal("CleanupThread must still dispose immediately")
	}
}

func TestManagerReapWindowsDefersAndFormatsLogs(t *testing.T) {
	r := newRig(t)
	r.m.d.Host.GOOS = "windows"
	var logs []string
	r.m.d.Log = func(format string, a ...any) {
		r.mu.Lock()
		logs = append(logs, fmt.Sprintf(format, a...))
		r.mu.Unlock()
	}
	winBase := []ProcessInfo{
		{Pid: 100, Ppid: 1, Comm: "Astra.exe"},
		{Pid: 200, Ppid: 100, Comm: "codex-acp.exe"},
		{Pid: 201, Ppid: 200, Comm: "codex.exe"},
	}
	r.table = winBase
	s := r.session("win-bg")
	r.m.Prompt(context.Background(), s, "sid", func() (any, error) {
		time.Sleep(15 * time.Millisecond)
		r.mu.Lock()
		r.table = append(slices.Clone(winBase),
			ProcessInfo{Pid: 210, Ppid: 201, Comm: "conhost.exe"},
			ProcessInfo{Pid: 211, Ppid: 201, Comm: `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`},
			ProcessInfo{Pid: 212, Ppid: 201, Comm: `C:\Python311\python.exe`},
			ProcessInfo{Pid: 213, Ppid: 201, Comm: `C:\cargo\cargo.exe`},
			ProcessInfo{Pid: 214, Ppid: 201, Comm: `C:\tools\watch.exe`},
		)
		r.mu.Unlock()
		return nil, nil
	})
	// Not yet eligible for reap -> no defer log.
	r.mu.Lock()
	logs = nil
	r.mu.Unlock()
	r.advance(AcpIdleTTL - time.Minute)
	if got := r.m.ReapIdle(r.m.d.Now()); len(got) != 0 {
		t.Fatalf("unexpected early reap: %v", got)
	}
	if len(logs) != 0 {
		t.Fatalf("unexpected defer log before eligible: %v", logs)
	}
	// Past TTL -> deferred with cross-platform base names and "+1 more" cap.
	r.advance(2 * time.Minute)
	if got := r.m.ReapIdle(r.m.d.Now()); len(got) != 0 || !r.m.Has("win-bg", "p") {
		t.Fatalf("windows session reaped with bg processes alive: %v", got)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "4 background process(es) still running (211 powershell.exe, 212 python.exe, 213 cargo.exe, +1 more)") {
		t.Fatalf("unexpected defer log: %v", logs)
	}
	// Stop on Windows must not try to signal POSIX process groups.
	if killed := r.m.killTurnCommands(s); killed != 0 {
		t.Fatalf("windows killTurnCommands expected 0, got %d", killed)
	}
	// Once only conhost.exe remains, session is reaped.
	r.mu.Lock()
	r.table = append(slices.Clone(winBase), ProcessInfo{Pid: 210, Ppid: 201, Comm: "conhost.exe"})
	r.mu.Unlock()
	if got := r.m.ReapIdle(r.m.d.Now()); !reflect.DeepEqual(got, []string{"win-bg:p"}) || r.m.Has("win-bg", "p") {
		t.Fatalf("did not reap once only conhost remained: %v", got)
	}
}

