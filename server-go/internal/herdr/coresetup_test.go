package herdr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// Ported from electron/herdr/core-setup.test.ts.

const setupHome = "/Users/u"

var setupBin = filepath.Join(setupHome, ".local", "bin", "herdr-core")

type runCall struct {
	File       string
	Args       []string
	Env        []string
	NoTerminal bool
	Timeout    time.Duration
}

type fakeSetup struct {
	mu      sync.Mutex
	files   map[string]bool
	calls   []runCall
	changes int
	now     time.Time
	timers  []func()
}

func (f *fakeSetup) exists(file string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[file]
}

func (f *fakeSetup) add(file string) {
	f.mu.Lock()
	f.files[file] = true
	f.mu.Unlock()
}

func (f *fakeSetup) runner(do func(file string, args []string) (string, error)) SetupRun {
	return func(_ context.Context, file string, args []string, timeout time.Duration, env []string, noTerminal bool) (string, error) {
		f.mu.Lock()
		f.calls = append(f.calls, runCall{file, append([]string(nil), args...), env, noTerminal, timeout})
		f.mu.Unlock()
		if do == nil {
			return "", nil
		}
		return do(file, args)
	}
}

func (f *fakeSetup) runCalls() []runCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]runCall(nil), f.calls...)
}

func (f *fakeSetup) changed() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.changes
}

// advance moves the clock and fires the timers due (all of them: only the grace timer is set).
func (f *fakeSetup) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	timers := f.timers
	f.timers = nil
	f.mu.Unlock()
	for _, t := range timers {
		t()
	}
}

type setupOpts struct {
	files     []string
	run       func(file string, args []string) (string, error)
	goos      string
	arch      string
	env       []string
	home      string
	installer Installer
	onChange  func(s *CoreSetup)
}

func newSetup(o setupOpts) (*CoreSetup, *fakeSetup) {
	f := &fakeSetup{files: map[string]bool{}, now: time.Unix(1_800_000_000, 0)}
	for _, x := range o.files {
		f.files[x] = true
	}
	if o.goos == "" {
		o.goos = "darwin"
	}
	if o.arch == "" {
		o.arch = "arm64"
	}
	if o.env == nil {
		o.env = []string{"SHELL=/bin/zsh", "PATH=/usr/bin:/bin"}
	}
	if o.home == "" {
		o.home = setupHome
	}
	if o.installer == nil {
		o.installer = func(context.Context, InstallerSpec, func(InstallerProgress)) (string, error) {
			return "", errors.New("no installer in this test")
		}
	}
	var s *CoreSetup
	s = NewCoreSetup(CoreSetupOptions{
		GOOS: o.goos, Arch: o.arch, Home: o.home, Env: o.env,
		Exists: f.exists, Run: f.runner(o.run), Installer: o.installer,
		OnChange: func() {
			f.mu.Lock()
			f.changes++
			f.mu.Unlock()
			if o.onChange != nil {
				o.onChange(s)
			}
		},
		Now: func() time.Time {
			f.mu.Lock()
			defer f.mu.Unlock()
			return f.now
		},
		AfterFunc: func(d time.Duration, fn func()) func() {
			if d != coreStartGrace {
				panic(fmt.Sprint("unexpected timer ", d))
			}
			f.mu.Lock()
			f.timers = append(f.timers, fn)
			f.mu.Unlock()
			return func() {}
		},
	})
	return s, f
}

func TestCoreSetupSupported(t *testing.T) {
	for _, c := range []struct {
		goos, arch string
		want       bool
	}{{"darwin", "arm64", true}, {"linux", "x64", true}, {"windows", "x64", true}, {"windows", "arm64", false}, {"freebsd", "x64", false}} {
		if got := CoreSupported(c.goos, c.arch); got != c.want {
			t.Errorf("CoreSupported(%s, %s) = %v", c.goos, c.arch, got)
		}
	}
	for _, c := range []struct{ goos, arch, want string }{
		{"darwin", "arm64", "macos-aarch64"}, {"linux", "x64", "linux-x86_64"}, {"windows", "x64", "windows-x86_64"}, {"windows", "arm64", ""},
	} {
		if got, _ := CoreTarget(c.goos, c.arch); got != c.want {
			t.Errorf("CoreTarget(%s, %s) = %q, want %q", c.goos, c.arch, got, c.want)
		}
	}
}

func TestCoreSetupBinaryCandidates(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	unix := coreBinaryCandidates(env(map[string]string{"PATH": "/usr/bin:relative"}), setupHome, "darwin")
	if unix[0] != setupBin {
		t.Errorf("first = %q", unix[0])
	}
	found := false
	for _, f := range unix {
		found = found || f == "/usr/bin/herdr-core"
		if strings.HasSuffix(f, "/hc") || strings.Contains(f, "relative") {
			t.Errorf("unexpected %q", f)
		}
	}
	if !found {
		t.Errorf("no /usr/bin/herdr-core in %q", unix)
	}
	win := coreBinaryCandidates(env(map[string]string{"LOCALAPPDATA": `C:\Users\u\AppData\Local`, "Path": `C:\bin`}), `C:\Users\u`, "windows")
	if win[0] != `C:\Users\u\AppData\Local\Programs\herdr-core\herdr-core.exe` {
		t.Errorf("win first = %q", win[0])
	}
	found = false
	for _, f := range win {
		found = found || f == `C:\bin\herdr-core.exe`
	}
	if !found {
		t.Errorf("no C:\\bin\\herdr-core.exe in %q", win)
	}
}

func TestCoreSetupStates(t *testing.T) {
	s, _ := newSetup(setupOpts{})
	if got := s.State(); !reflect.DeepEqual(got, SetupState{Phase: "missing"}) {
		t.Errorf("missing: %+v", got)
	}
	s, _ = newSetup(setupOpts{files: []string{setupBin}})
	if got := s.State(); !reflect.DeepEqual(got, SetupState{Phase: "stopped"}) {
		t.Errorf("stopped: %+v", got)
	}
	s, _ = newSetup(setupOpts{goos: "windows", arch: "arm64"})
	if got := s.State(); !reflect.DeepEqual(got, SetupState{Phase: "unsupported"}) {
		t.Errorf("unsupported: %+v", got)
	}
}

// The core starts from the login shell, so its terminals get the PATH to claude and codex.
func TestCoreSetupStartsFromLoginShell(t *testing.T) {
	s, f := newSetup(setupOpts{files: []string{setupBin}})
	if !s.Start() {
		t.Fatal("start failed")
	}
	calls := f.runCalls()
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].File != "/bin/zsh" || !reflect.DeepEqual(calls[0].Args, []string{"-ilc", "exec '" + setupBin + "' server start"}) || !calls[0].NoTerminal {
		t.Errorf("call = %+v", calls[0])
	}
}

func TestCoreSetupStartsDirectlyWhenShellFails(t *testing.T) {
	s, f := newSetup(setupOpts{files: []string{setupBin}, run: func(file string, _ []string) (string, error) {
		if file == "/bin/zsh" {
			return "", errors.New("zshrc: bad")
		}
		return "", nil
	}})
	if !s.Start() {
		t.Fatal("start failed")
	}
	calls := f.runCalls()
	if len(calls) != 2 || calls[1].File != setupBin || !reflect.DeepEqual(calls[1].Args, []string{"server", "start"}) {
		t.Errorf("calls = %+v", calls)
	}
}

func TestCoreSetupDoesNotStartWhatIsNotInstalled(t *testing.T) {
	s, f := newSetup(setupOpts{})
	if s.Start() {
		t.Fatal("started")
	}
	if len(f.runCalls()) != 0 {
		t.Errorf("ran %+v", f.runCalls())
	}
}

func TestCoreSetupKeepsFailedStart(t *testing.T) {
	var fail sync.Mutex
	failing := true
	s, _ := newSetup(setupOpts{files: []string{setupBin}, run: func(string, []string) (string, error) {
		fail.Lock()
		defer fail.Unlock()
		if failing {
			return "", errors.New("no core for you")
		}
		return "", nil
	}})
	if s.Start() {
		t.Fatal("started")
	}
	if got := s.State(); !reflect.DeepEqual(got, SetupState{Phase: "stopped", Error: "no core for you", Code: "failed"}) {
		t.Errorf("state = %+v", got)
	}
	fail.Lock()
	failing = false
	fail.Unlock()
	if !s.Start() {
		t.Fatal("second start failed")
	}
	if got := s.State(); !reflect.DeepEqual(got, SetupState{Phase: "starting"}) {
		t.Errorf("state = %+v", got)
	}
}

// A started core counts as starting while its socket comes up, then the state is sent again.
func TestCoreSetupStartGrace(t *testing.T) {
	s, f := newSetup(setupOpts{files: []string{setupBin}})
	if !s.Start() {
		t.Fatal("start failed")
	}
	if p := s.State().Phase; p != "starting" {
		t.Fatalf("phase = %s", p)
	}
	before := f.changed()
	f.advance(coreStartGrace)
	if f.changed() == before {
		t.Error("no onChange after the grace")
	}
	if p := s.State().Phase; p != "stopped" {
		t.Errorf("phase = %s", p)
	}
}

func stepString(st SetupState) string {
	out := st.Phase
	if st.Step != "" {
		out += ":" + st.Step
	}
	if st.Progress != nil {
		out += ":" + fmt.Sprint(*st.Progress)
	}
	return out
}

func TestCoreSetupInstalls(t *testing.T) {
	var steps []string
	var files *fakeSetup
	var spec InstallerSpec
	installer := func(_ context.Context, sp InstallerSpec, onProgress func(InstallerProgress)) (string, error) {
		spec = sp
		half, one := 0.5, 1.0
		onProgress(InstallerProgress{Step: "download", Progress: &half})
		onProgress(InstallerProgress{Step: "install", Progress: &one})
		files.add(setupBin)
		return "", nil
	}
	s, f := newSetup(setupOpts{goos: "linux", arch: "x64", env: []string{"SHELL=/bin/bash"}, installer: installer,
		onChange: func(s *CoreSetup) { steps = append(steps, stepString(s.State())) }})
	files = f
	if !s.Install() {
		t.Fatal("install failed")
	}
	if spec.Script != InstallSH || spec.Shell != "sh" || spec.Name != "Herdr Core" || spec.Timeout != 5*time.Minute {
		t.Errorf("spec = %+v", spec)
	}
	if calls := f.runCalls(); calls[0].File != "/bin/bash" {
		t.Errorf("calls = %+v", calls)
	}
	want := []string{"installing:download", "installing:download:0.5", "installing:install:1", "starting:start", "starting"}
	if !reflect.DeepEqual(steps, want) {
		t.Errorf("steps = %q, want %q", steps, want)
	}
}

func TestCoreSetupInstallsOnWindows(t *testing.T) {
	local := `C:\Users\u\AppData\Local`
	exe := local + `\Programs\herdr-core\herdr-core.exe`
	var files *fakeSetup
	var spec InstallerSpec
	s, f := newSetup(setupOpts{goos: "windows", arch: "x64", home: `C:\Users\u`, env: []string{"LOCALAPPDATA=" + local},
		installer: func(_ context.Context, sp InstallerSpec, _ func(InstallerProgress)) (string, error) {
			spec = sp
			files.add(exe)
			return "", nil
		}})
	files = f
	if !s.Install() {
		t.Fatal("install failed")
	}
	if spec.Script != InstallPS1 || spec.Shell != "ps1" {
		t.Errorf("spec = %+v", spec)
	}
	if calls := f.runCalls(); len(calls) != 1 || calls[0].File != exe || !reflect.DeepEqual(calls[0].Args, []string{"server", "start"}) {
		t.Errorf("calls = %+v", calls)
	}
}

func TestCoreSetupOneInstallAtATime(t *testing.T) {
	finish := make(chan struct{})
	var files *fakeSetup
	var mu sync.Mutex
	n := 0
	s, f := newSetup(setupOpts{installer: func(context.Context, InstallerSpec, func(InstallerProgress)) (string, error) {
		mu.Lock()
		n++
		mu.Unlock()
		<-finish
		files.add(setupBin)
		return "", nil
	}})
	files = f
	a := make(chan bool)
	go func() { a <- s.Install() }()
	waitFor(t, "installing", func() bool { return s.State().Phase == "installing" })
	b := make(chan bool)
	go func() { b <- s.Install() }()
	// Install's promise in TS is joined synchronously; give the second call time to join.
	time.Sleep(100 * time.Millisecond)
	if got := s.State(); !reflect.DeepEqual(got, SetupState{Phase: "installing", Step: "download"}) {
		t.Errorf("state = %+v", got)
	}
	close(finish)
	if !<-a || !<-b {
		t.Error("an install failed")
	}
	if n != 1 {
		t.Errorf("installer ran %d times", n)
	}
}

func TestCoreSetupFailedInstall(t *testing.T) {
	s, _ := newSetup(setupOpts{env: []string{}, installer: func(context.Context, InstallerSpec, func(InstallerProgress)) (string, error) {
		return "", &InstallError{Message: "cannot reach releases.herdr.dev: ENOTFOUND", Code: "network", Log: "$ curl -fsSL …\ncannot reach releases.herdr.dev: ENOTFOUND"}
	}})
	if s.Install() {
		t.Fatal("installed")
	}
	want := SetupState{Phase: "missing", Error: "cannot reach releases.herdr.dev: ENOTFOUND", Code: "network", Log: "$ curl -fsSL …\ncannot reach releases.herdr.dev: ENOTFOUND"}
	if got := s.State(); !reflect.DeepEqual(got, want) {
		t.Errorf("state = %+v", got)
	}
	u, _ := newSetup(setupOpts{goos: "windows", arch: "arm64"})
	if u.Install() {
		t.Fatal("installed on an unsupported computer")
	}
	if got := u.State(); !reflect.DeepEqual(got, SetupState{Phase: "unsupported", Error: "Herdr Core has no build for win32 arm64"}) {
		t.Errorf("state = %+v", got)
	}
}

// id -un and launchctl managername from Alma and inside the core (hc exec), then the restart.
func lookups(ownUser, coreUser, ownMgr, coreMgr string) func(string, []string) (string, error) {
	return func(file string, args []string) (string, error) {
		if file == "/usr/bin/id" {
			return ownUser, nil
		}
		if file == "/bin/launchctl" {
			return ownMgr, nil
		}
		if len(args) >= 2 && args[0] == "exec" {
			if strings.Contains(args[1], "launchctl") {
				return coreMgr, nil
			}
			return coreUser, nil
		}
		return "", nil
	}
}

func TestCoreSetupRepairLostSession(t *testing.T) {
	// ssh: No user exists for uid 501 (dead bootstrap port after logout/login).
	s, f := newSetup(setupOpts{files: []string{setupBin}, run: lookups("u\n", "501\n", "Aqua\n", "Aqua\n")})
	if !s.RepairLostSession() {
		t.Fatal("not repaired")
	}
	calls := f.runCalls()
	if calls[1].File != setupBin || !reflect.DeepEqual(calls[1].Args, []string{"exec", "/usr/bin/id -un"}) {
		t.Errorf("probe = %+v", calls[1])
	}
	if calls[2].File != "/bin/zsh" || !reflect.DeepEqual(calls[2].Args, []string{"-ilc", "exec '" + setupBin + "' server restart"}) {
		t.Errorf("restart = %+v", calls[2])
	}

	// Non-GUI session (Background, e.g. core started over SSH before Alma opened):
	// id -un still succeeds, but Keychain denies Claude Code credentials.
	s, f = newSetup(setupOpts{files: []string{setupBin}, run: lookups("u\n", "u\n", "Aqua\n", "Background\n")})
	if !s.RepairLostSession() {
		t.Fatal("Background core not repaired from Aqua Alma")
	}
	calls = f.runCalls()
	if len(calls) != 5 {
		t.Fatalf("Background repair calls = %+v", calls)
	}
	if calls[2].File != "/bin/launchctl" || !reflect.DeepEqual(calls[2].Args, []string{"managername"}) {
		t.Errorf("own launchctl = %+v", calls[2])
	}
	if calls[3].File != setupBin || !reflect.DeepEqual(calls[3].Args, []string{"exec", "/bin/launchctl managername"}) {
		t.Errorf("core launchctl = %+v", calls[3])
	}
	if calls[4].File != "/bin/zsh" || !reflect.DeepEqual(calls[4].Args, []string{"-ilc", "exec '" + setupBin + "' server restart"}) {
		t.Errorf("Background restart = %+v", calls[4])
	}

	// A healthy Aqua core is left alone.
	s, f = newSetup(setupOpts{files: []string{setupBin}, run: lookups("u\n", "u\n", "Aqua\n", "Aqua\n")})
	if s.RepairLostSession() || len(f.runCalls()) != 4 {
		t.Errorf("healthy Aqua: calls %+v", f.runCalls())
	}

	// Headless/SSH Alma (itself in Background) leaves a Background core alone without probing core's launchctl.
	s, f = newSetup(setupOpts{files: []string{setupBin}, run: lookups("u\n", "u\n", "Background\n", "Background\n")})
	if s.RepairLostSession() || len(f.runCalls()) != 3 {
		t.Errorf("headless Alma: calls %+v", f.runCalls())
	}

	// An Alma that lost its session too: the new core would land in the same one.
	s, f = newSetup(setupOpts{files: []string{setupBin}, run: lookups("501\n", "501\n", "Aqua\n", "Background\n")})
	if s.RepairLostSession() || len(f.runCalls()) != 1 {
		t.Errorf("lost Alma: calls %+v", f.runCalls())
	}

	// Only on macOS, and not when either core probe fails.
	s, _ = newSetup(setupOpts{files: []string{setupBin}, goos: "linux", run: lookups("u", "501", "Aqua", "Background")})
	if s.RepairLostSession() {
		t.Error("repaired on Linux")
	}
	s, f = newSetup(setupOpts{files: []string{setupBin}, run: func(file string, _ []string) (string, error) {
		if file == "/usr/bin/id" {
			return "u", nil
		}
		return "", errors.New("no core")
	}})
	if s.RepairLostSession() || len(f.runCalls()) != 2 {
		t.Errorf("failing id probe: calls %+v", f.runCalls())
	}
	s, f = newSetup(setupOpts{files: []string{setupBin}, run: func(file string, args []string) (string, error) {
		if file == "/usr/bin/id" {
			return "u", nil
		}
		if file == "/bin/launchctl" {
			return "Aqua", nil
		}
		if len(args) >= 2 && args[0] == "exec" && strings.Contains(args[1], "id -un") {
			return "u", nil
		}
		return "", errors.New("exec failed")
	}})
	if s.RepairLostSession() || len(f.runCalls()) != 4 {
		t.Errorf("failing launchctl probe: calls %+v", f.runCalls())
	}
}

func TestCoreSetupRepairSingleFlightAndWaitPending(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	restarts := 0
	s, _ := newSetup(setupOpts{
		files: []string{setupBin},
		run: func(file string, args []string) (string, error) {
			if file == "/usr/bin/id" {
				return "u\n", nil
			}
			if file == "/bin/launchctl" {
				return "Aqua\n", nil
			}
			if len(args) >= 2 && args[0] == "exec" {
				if strings.Contains(args[1], "launchctl") {
					return "Background\n", nil
				}
				return "u\n", nil
			}
			restarts++
			close(started)
			<-release
			return "", nil
		},
	})
	res1 := make(chan bool, 1)
	res2 := make(chan bool, 1)
	waited := make(chan struct{})
	go func() { res1 <- s.RepairLostSession() }()
	<-started
	go func() { res2 <- s.RepairLostSession() }()
	go func() {
		s.WaitPending()
		close(waited)
	}()
	select {
	case <-waited:
		t.Fatal("WaitPending returned while repair was in flight")
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	if !<-res1 || !<-res2 {
		t.Fatal("concurrent repairs should both observe true")
	}
	<-waited
	if restarts != 1 {
		t.Fatalf("restarts = %d, want 1", restarts)
	}
}

type fakeRepairCaller struct {
	mu      sync.Mutex
	gui     bool
	hasSess bool
	calls   []string
}

func (c *fakeRepairCaller) Call(method string, _ any, _ time.Duration) (any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, method)
	switch method {
	case "hello":
		if !c.hasSess {
			return obj("version", "0.1.22"), nil
		}
		return obj("version", "0.1.23", "login_session", obj("gui", c.gui, "id", 100048.0, "user", 501.0)), nil
	case "terminal.run":
		return obj("address", "t99"), nil
	case "doc.get":
		return obj("version", 1.0, "value", obj("spaces", []any{obj("id", "sp1", "folder", "/tmp", "name", "w", "tabs", []any{})})), nil
	case "doc.set":
		return obj("ok", true), nil
	case "terminal.list":
		return obj("terminals", []any{}), nil
	}
	return obj(), nil
}

type fakeSessionSetup struct {
	mu          sync.Mutex
	repairOK    bool
	repairCalls int
	onRepair    func()
	waitCalls   int
}

func (f *fakeSessionSetup) State() SetupState { return SetupState{Phase: "ready"} }
func (f *fakeSessionSetup) Binary() string    { return setupBin }
func (f *fakeSessionSetup) Install() bool     { return true }
func (f *fakeSessionSetup) Start() bool       { return true }
func (f *fakeSessionSetup) WaitPending() {
	f.mu.Lock()
	f.waitCalls++
	f.mu.Unlock()
}
func (f *fakeSessionSetup) RepairLostSession() bool {
	f.mu.Lock()
	f.repairCalls++
	ok, cb := f.repairOK, f.onRepair
	f.mu.Unlock()
	if cb != nil {
		cb()
	}
	return ok
}

func TestRuntimeEnsureLocalGUISessionBeforeOpenShell(t *testing.T) {
	now := 1000.0
	caller := &fakeRepairCaller{hasSess: true, gui: false}
	setup := &fakeSessionSetup{
		repairOK: true,
		onRepair: func() {
			caller.mu.Lock()
			caller.gui = true
			caller.mu.Unlock()
		},
	}
	src := NewCoreSource(caller, CoreSourceOptions{Home: t.TempDir(), AppRunning: func() bool { return true }})
	rt := &Runtime{
		o:          RuntimeOptions{Now: func() float64 { return now }},
		Hub:        NewHerdrHub(nil, nil, HerdrHubOptions{}),
		CoreSource: src,
		Setup:      setup,
	}
	src.SetBeforeLocalShell(rt.ensureLocalGUISession)

	// Opening a local shell while core reports login_session.gui=false repairs first.
	if _, err := src.openShell("sp1", "/tmp", ""); err != nil {
		t.Fatalf("openShell: %v", err)
	}
	if setup.repairCalls != 1 || setup.waitCalls != 1 {
		t.Fatalf("repairCalls=%d waitCalls=%d, want 1/1", setup.repairCalls, setup.waitCalls)
	}
	// Remote machine shells never trigger local GUI repair.
	if _, err := src.openShell("sp1", "/tmp", "macbook-pro"); err != nil {
		t.Fatalf("remote openShell: %v", err)
	}
	if setup.repairCalls != 1 || setup.waitCalls != 1 {
		t.Fatalf("remote shell touched local repair: repairCalls=%d waitCalls=%d", setup.repairCalls, setup.waitCalls)
	}
	// Core is now gui=true: subsequent local shell does not trigger repair again.
	if _, err := src.openShell("sp1", "/tmp", ""); err != nil {
		t.Fatalf("second openShell: %v", err)
	}
	if setup.repairCalls != 1 {
		t.Fatalf("healthy core triggered repair: %d", setup.repairCalls)
	}

	// Failed/skipped repair (e.g. headless Mac) respects cooldown so repeated tabs don't stall.
	caller.gui = false
	setup.repairOK = false
	setup.onRepair = nil
	rt.ensureLocalGUISession()
	rt.ensureLocalGUISession()
	if setup.repairCalls != 2 {
		t.Fatalf("expected cooldown to skip repeat failed repair, got %d", setup.repairCalls)
	}
	now += sessionRepairCooldownMS + 1
	rt.ensureLocalGUISession()
	if setup.repairCalls != 3 {
		t.Fatalf("expected retry after cooldown, got %d", setup.repairCalls)
	}
}

func TestHubListenerOnHerdrStateEdge(t *testing.T) {
	edges := 0
	seen, was := false, false
	p := HubListenerParts{
		OnHerdrState: func(online bool) {
			became := seen && !was && online
			seen, was = true, online
			if became {
				edges++
			}
		},
	}
	p.Handle(obj("type", "herdr", "online", false)) // initial offline
	p.Handle(obj("type", "herdr", "online", true))  // offline -> online (edge 1)
	p.Handle(obj("type", "herdr", "online", true))  // Announce while online (no edge)
	p.Handle(obj("type", "herdr", "online", false)) // dropped offline
	p.Handle(obj("type", "herdr", "online", true))  // offline -> online (edge 2)
	if edges != 2 {
		t.Fatalf("edges = %d, want 2", edges)
	}
}

func envGet(env []string, k string) string { return lookup(env, k) }

// Alma's own install stays off the PATH Herdr Core gives its terminals
// (Windows: an update would stop their agents).
func TestCoreEnvWindows(t *testing.T) {
	app := `C:\Users\u\AppData\Local\Programs\Alma`
	env := []string{
		"ALMA_APP_PATH=" + app,
		"ALMA_NATIVE_BUNDLE=1",
		`Path=` + app + `\runtime;C:\Program Files\nodejs\;c:\users\u\appdata\local\programs\alma\RESOURCES\bin;C:\Users\u\AppData\Roaming\npm;C:\Users\u\AppData\Local\Programs\Alma2`,
		"HOME=x",
	}
	out := CoreEnv(env, "windows", app+`\runtime\alma-server.exe`)
	if got := envGet(out, "Path"); got != `C:\Program Files\nodejs\;C:\Users\u\AppData\Roaming\npm;C:\Users\u\AppData\Local\Programs\Alma2` {
		t.Errorf("Path = %q", got)
	}
	if envGet(out, "HOME") != "x" {
		t.Error("HOME lost")
	}
	if !strings.HasPrefix(envGet(env, "Path"), app) {
		t.Error("the input changed")
	}
}

// The bundled runtime leaves the PATH on macOS too; a dev server is left alone.
func TestCoreEnvMac(t *testing.T) {
	env := []string{"ALMA_NATIVE_BUNDLE=1", "PATH=/Applications/Duruo.app/Contents/Resources/runtime:/opt/homebrew/bin:/usr/bin"}
	if got := envGet(CoreEnv(env, "darwin", "/Applications/Duruo.app/Contents/Resources/runtime/alma-server"), "PATH"); got != "/opt/homebrew/bin:/usr/bin" {
		t.Errorf("PATH = %q", got)
	}
	dev := []string{"PATH=/usr/local/bin:/usr/bin"}
	if out := CoreEnv(dev, "darwin", "/usr/local/bin/node"); &out[0] != &dev[0] {
		t.Error("a dev env was copied")
	}
}

// The core starts on Windows without the runtime on its PATH.
func TestCoreSetupWindowsStartEnv(t *testing.T) {
	exe := `C:\Users\u\AppData\Local\Programs\herdr-core\herdr-core.exe`
	app := `C:\Alma`
	env := CoreEnv([]string{"ALMA_APP_PATH=" + app, `PATH=` + app + `\runtime;C:\Windows`, `LOCALAPPDATA=C:\Users\u\AppData\Local`}, "windows", `C:\elsewhere\node.exe`)
	s, f := newSetup(setupOpts{goos: "windows", arch: "x64", home: `C:\Users\u`, env: env, files: []string{exe}})
	if !s.Start() {
		t.Fatal("start failed")
	}
	var started *runCall
	for _, c := range f.runCalls() {
		if c.File == exe && strings.Join(c.Args, " ") == "server start" {
			started = &c
		}
	}
	if started == nil {
		t.Fatalf("not started: %+v", f.runCalls())
	}
	if got := envGet(started.Env, "PATH"); got != `C:\Windows` {
		t.Errorf("PATH = %q", got)
	}
}

func TestWinNormalize(t *testing.T) {
	for in, want := range map[string]string{
		`C:\a\..\b\.\c\`:     `C:\b\c`,
		`c:/x//y`:            `c:\x\y`,
		`\\srv\share\a\..\b`: `\\srv\share\b`,
		`\x\y`:               `\x\y`,
		`C:\`:                `C:\`,
	} {
		if got := winNormalize(in); got != want {
			t.Errorf("winNormalize(%q) = %q, want %q", in, got, want)
		}
	}
	if winDir(`C:\Alma\runtime\alma-server.exe`) != `C:\Alma\runtime` || winDir(`C:\x`) != `C:\` {
		t.Error("winDir")
	}
}

// The download's size comes from the release's latest.json and the file's
// Content-Length (a local server; nothing reaches releases.herdr.dev).
func TestCoreDownloadSize(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/core/latest.json":
			fmt.Fprintf(w, `{"targets":{"macos-aarch64":{"url":%q},"linux-x86_64":{"url":"http://plain/x"}}}`, srv.URL+"/hc.tar.gz")
		case "/hc.tar.gz":
			w.Header().Set("Content-Length", "4242")
			if r.Method != http.MethodHead {
				w.Write(make([]byte, 4242))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	oldBase, oldHTTP := coreReleases, installHTTP
	coreReleases, installHTTP = srv.URL, srv.Client()
	defer func() { coreReleases, installHTTP = oldBase, oldHTTP }()
	if n, ok := coreDownloadSize(context.Background(), "darwin", "arm64"); !ok || n != 4242 {
		t.Errorf("macos = %d %v", n, ok)
	}
	if _, ok := coreDownloadSize(context.Background(), "linux", "x64"); ok {
		t.Error("an http:// url was used")
	}
	if _, ok := coreDownloadSize(context.Background(), "windows", "x64"); ok {
		t.Error("a missing target was sized")
	}
}

func readNodeSource(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "herdr", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestCoreSetupMirrorsNode: the parts of core-setup.ts this port follows.
func TestCoreSetupMirrorsNode(t *testing.T) {
	src := readNodeSource(t, "core-setup.ts")
	for _, want := range []string{
		"export const INSTALL_SH = 'https://releases.herdr.dev/core/install.sh';",
		"export const INSTALL_PS1 = 'https://releases.herdr.dev/core/install.ps1';",
		"const START_GRACE_MS = 15_000;",
		"if (this.binaryCache && now - this.binaryCache.at < 5_000) return this.binaryCache.file;",
		"if (this.progress !== undefined) out.progress = Math.round(this.progress * 1000) / 1000;",
		"const progress = p.progress === undefined ? undefined : Math.round(p.progress * 100) / 100;",
		"timeoutMs: 5 * 60_000,",
		"this.error = `Herdr Core has no build for ${this.platform} ${this.arch}`;",
		"if (!bin) throw new InstallError('the installer finished, but herdr-core is not where it said', 'failed', '');",
		"this.errorCode = err instanceof InstallError ? err.code : phase === 'starting' ? 'failed' : undefined;",
		"const own = await this.run('/usr/bin/id', ['-un'], { timeout: 5_000, env: this.env });",
		"const core = await this.run(bin, ['exec', '/usr/bin/id -un'], { timeout: 10_000, env: this.env });",
		"const ownMgr = await this.run('/bin/launchctl', ['managername'], { timeout: 5_000, env: this.env });",
		"const coreMgr = await this.run(bin, ['exec', '/bin/launchctl managername'], { timeout: 10_000, env: this.env });",
		"if (env.ALMA_NATIVE_BUNDLE === '1' && p.isAbsolute(execPath)) own.push(p.dirname(execPath));",
		"if (key.toUpperCase() !== 'PATH' || typeof out[key] !== 'string') continue;",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("core-setup.ts changed: %q gone", want)
		}
	}
}
