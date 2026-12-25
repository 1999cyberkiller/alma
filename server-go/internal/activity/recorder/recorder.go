// Package recorder is the Go port of the activity recorder
// (electron/services/activityRecorderService.ts and its helpers): sessions
// from input events, deduplicated screen snapshots, OCR, browser tab
// polling, the storage rotator and the day-rollover summary. The lazy Go
// server runs it in place of Node's so a native launch never wakes Node
// for it (G24).
//
// It is a 1:1 port. The places it differs are spelled out where they are:
// the screen is grabbed only through the Computer-Use daemon (the headless
// server's desktopCapturer has no screen source, so Node's fallback always
// fails the same way), and an input-monitor process that already exited
// does not clear the reference to its successor.
package recorder

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	keyEventFlushMs              = 1_000
	maxKeyBatchSize              = 40
	sensitiveEventMinIntervalMs  = 5_000
	focusPollInterval            = 3 * time.Second
	focusPollFirst               = 500 * time.Millisecond
	dailySummaryInterval         = 15 * time.Minute
	dailySummaryKick             = 120 * time.Second
	ocrTimeout                   = 30 * time.Second
	focusPollTimeout             = 2500 * time.Millisecond
	swiftCompileTimeout          = 120 * time.Second
	errNoScreenSource            = "no screen source available"
	nativeCaptureLog             = "[ActivityRecorder] using native ScreenCaptureKit daemon for capture"
	hostCaptureLog               = "[ActivityRecorder] capturing through the Alma app"
	compareCaptureQuality        = 0.4
	inputMonitorAccessibilityMsg = "[ActivityRecorder] input monitor died — grant Accessibility permission in System Settings > Privacy & Security > Accessibility"
)

// winFrontmostScript is WIN_FRONTMOST_SCRIPT; winFrontmostScriptB64 its
// -EncodedCommand form (UTF-16LE, base64).
var winFrontmostScript = strings.Join([]string{
	`Add-Type 'using System; using System.Runtime.InteropServices; public class W { [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow(); [DllImport("user32.dll")] public static extern int GetWindowThreadProcessId(IntPtr h, out int pid); }';`,
	`$p = 0;`,
	`[W]::GetWindowThreadProcessId([W]::GetForegroundWindow(), [ref]$p) | Out-Null;`,
	`(Get-Process -Id $p).ProcessName`,
}, " ")

var winFrontmostScriptB64 = func() string {
	u := utf16.Encode([]rune(winFrontmostScript))
	b := make([]byte, 0, len(u)*2)
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return base64.StdEncoding.EncodeToString(b)
}()

// ErrSummaryDeferred is DailySummary's answer when neither Go nor an
// already running Node could generate the summary now: the next tick
// tries again, and nothing is logged.
var ErrSummaryDeferred = errors.New("daily summary deferred")

// Clock is the recorder's time: Date.now() and setTimeout.
type Clock interface {
	Now() time.Time
	// AfterFunc runs f after d; the returned func cancels it.
	AfterFunc(d time.Duration, f func()) (stop func())
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }
func (realClock) AfterFunc(d time.Duration, f func()) func() {
	t := time.AfterFunc(d, f)
	return func() { t.Stop() }
}

// Options are the recorder's dependencies.
type Options struct {
	// DB is the activity database (nil: not open).
	DB func() *sql.DB
	// Home is os.homedir() (the Swift helpers' cache lives under it).
	Home string
	// GOOS is process.platform's Go name (runtime.GOOS when empty).
	GOOS string
	// Env is the helpers' environment (os.Environ() when nil); Getenv
	// reads the session type for the Wayland refusal.
	Env    []string
	Getenv func(string) string
	Clock  Clock
	// Logf is console.log/warn/error (log.Printf when nil).
	Logf func(format string, args ...any)
	// Shot is computerUseManager.shotDisplay: the daemon writes a JPEG of
	// the primary display at out, its long edge at most maxWidth, and
	// answers the path it wrote. ShotAvailable is isAvailable().
	Shot          func(ctx context.Context, out string, maxWidth int, quality float64) (string, error)
	ShotAvailable func() bool
	// HostShot is the native desktop app's JPEG of the primary display
	// (capturehost's /screen/shot), off macOS: the headless server has no
	// screen to capture there.
	HostShot func(ctx context.Context, maxWidth int, quality float64) ([]byte, error)
	// OCRBinary, InputMonitorBinary and BrowserTabBinary stand in for the
	// compiled Swift helpers (tests); empty compiles them with swiftc.
	OCRBinary, InputMonitorBinary, BrowserTabBinary string
	// OCRFunc overrides platform OCR (tests). When set it runs in place of
	// the macOS Swift helper and the Windows WinRT OcrEngine.
	OCRFunc func(ctx context.Context, imagePath, langs string) (string, error)
	// PrebuiltDir is the packaged helpers (resources/activity-helpers,
	// cmd/activity-helpers): NAME beside the NAME.swift it was built from,
	// used while that source is this one, so a Mac without swiftc (no
	// Command Line Tools) still reads its screenshots.
	PrebuiltDir string
	// FocusPoll stands in for the PowerShell/xdotool probe off macOS.
	FocusPoll func(ctx context.Context) (string, error)
	// FocusWindowPoll stands in for the native app + window title probe
	// off macOS (tests).
	FocusWindowPoll func(ctx context.Context) (appName, windowTitle string, err error)
	// Wlroots is the compositor on Linux (linuxscreen.Tools): grim's
	// picture of the focused monitor and the focused window, where the X11
	// grab and xdotool see no Wayland window. Nil: none.
	Wlroots Wlroots
	// Power reads the power state (HostPower; nil: no limits), SystemIdle
	// the seconds since the computer was last touched (0: unknown), for
	// the timed captures' pace (G434).
	Power      func(ctx context.Context) PowerState
	SystemIdle func() float64
	// DailySummary generates the daily summary of key (with narrative).
	DailySummary func(ctx context.Context, key string) error
}

// timer is one of Node's timer handles: arming it again or clearing it
// makes a callback already queued from the old arming a no-op.
type timer struct {
	stop func()
	id   uint64
}

func (t *timer) armed() bool { return t.id != 0 }

type frontmost struct{ bundleID, appName any }

type pendingKeypress struct {
	first, last float64
	count       int
	keyCode     any
	modifiers   any
	appName     any
}

type browserVisit struct {
	app, url, title string
}

type windowTitleSeen struct {
	app, title string
	unrecorded bool
}

// Recorder is ActivityRecorderService.
type Recorder struct {
	opt     Options
	clock   Clock
	st      *store
	rot     *rotator
	bo      *backoff
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	swiftMu sync.Mutex

	mu      sync.Mutex
	closed  bool
	seq     uint64
	cfg     *config
	running bool
	// runGen counts start()s, so a helper that finished compiling for an
	// earlier run does not spawn into this one.
	runGen    uint64
	sessionID string

	idle, heartbeat, visual, typing, pending, keyFlush, daily, browserPoll, focusPoll, powerPoll timer
	pendingTrigger                                                                               string

	lastBrowserVisit    *browserVisit
	lastWindowTitle     *windowTitleSeen // the last window title read over Accessibility
	browserPollInFlight bool
	browserPollDisabled map[string]bool
	browserPollFailures map[string]int
	// Front-window reads that failed in a row, and when the next may run
	// (frontWindowBackoff).
	frontWindowFailures int
	frontWindowRetryAt  float64
	browserRunner       scriptRunner
	browserPreparing    bool
	inputMonitor        *exec.Cmd

	prevThumb           []byte
	prevHist            []float64
	prevHash            string
	lastCaptureAttempt  float64
	lastInputAt         float64
	captureInFlight     bool
	useNative           int8 // 0 unknown, 1 in use, -1 unavailable
	hostShotLogged      bool
	grimShotLogged      bool
	stops               int // stop() calls: one calls off a start waiting on the screencopy probe
	power               PowerState
	visualPowerTicks    int
	snapshotsSinceOcr   int
	screenLocked        bool
	front               frontmost
	pendingKey          *pendingKeypress
	lastSensitiveAt     float64
	focusPollWarned     bool
	ocrBinary           string
	winOcr              *winOcrRunner
	closingWinOcr       []*winOcrRunner
	inputMonitorBinary  string
	browserTabCompiling bool
}

// New is new ActivityRecorderService(store, config): cfg is the
// normalized config (activity.RecorderConfig).
func New(opt Options, cfg *jsonx.Object) *Recorder {
	if opt.Clock == nil {
		opt.Clock = realClock{}
	}
	if opt.Logf == nil {
		opt.Logf = log.Printf
	}
	if opt.Env == nil {
		opt.Env = os.Environ()
	}
	if opt.Getenv == nil {
		opt.Getenv = os.Getenv
	}
	if opt.GOOS == "" {
		opt.GOOS = goos()
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &Recorder{
		opt: opt, clock: opt.Clock, ctx: ctx, cancel: cancel,
		cfg:                 parseConfig(cfg),
		browserPollDisabled: map[string]bool{},
		browserPollFailures: map[string]int{},
	}
	r.st = &store{db: opt.DB, now: opt.Clock.Now}
	r.bo = &backoff{now: opt.Clock.Now}
	r.rot = &rotator{
		st:         r.st,
		cfg:        defaultRotatorConfig(r.cfg.maxStorageBytes),
		recompress: defaultRecompressor(),
		// Event pruning and vacuum wait until no input for 5 minutes.
		isIdle: func() bool { return !r.IsUserActive(5 * 60_000) },
	}
	return r
}

func goos() string { return runtime.GOOS }

func (r *Recorder) logf(format string, args ...any) { r.opt.Logf(format, args...) }

func (r *Recorder) nowMs() float64 { return float64(r.clock.Now().UnixMilli()) }

// arm is setTimeout(f, d) into t (clearing what t held); f runs under
// r.mu. Callers hold r.mu.
func (r *Recorder) arm(t *timer, d time.Duration, f func()) {
	r.disarm(t)
	r.seq++
	id := r.seq
	t.id = id
	t.stop = r.clock.AfterFunc(d, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if t.id != id || r.closed {
			return
		}
		t.id, t.stop = 0, nil
		f()
	})
}

// every is setInterval(f, d) into t.
func (r *Recorder) every(t *timer, d time.Duration, f func()) {
	var tick func()
	tick = func() {
		r.arm(t, d, tick)
		f()
	}
	r.arm(t, d, tick)
}

// disarm is clearTimeout/clearInterval.
func (r *Recorder) disarm(t *timer) {
	if t.stop != nil {
		t.stop()
	}
	t.stop, t.id = nil, 0
}

// once is a setTimeout nothing ever clears (only Close).
func (r *Recorder) once(d time.Duration, f func()) {
	r.clock.AfterFunc(d, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if !r.closed {
			f()
		}
	})
}

// async runs f off the lock (a promise Node does not await). Callers
// hold r.mu.
func (r *Recorder) async(f func()) {
	if r.closed {
		return
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		f()
	}()
}

// ── Public API ─────────────────────────────────────────────────────

// Config is getConfig().
func (r *Recorder) Config() *jsonx.Object {
	r.mu.Lock()
	defer r.mu.Unlock()
	return jsonx.DeepClone(r.cfg.raw).(*jsonx.Object)
}

// UpdateConfig installs next (normalized; activity.FollowConfig); a
// running recorder restarts only when the config actually changed.
func (r *Recorder) UpdateConfig(next *jsonx.Object) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if string(jsonx.Marshal(next)) == string(jsonx.Marshal(r.cfg.raw)) {
		return
	}
	was := r.running
	if was {
		r.stopLocked()
	}
	r.cfg = parseConfig(jsonx.DeepClone(next).(*jsonx.Object))
	if was && r.cfg.enabled {
		r.startLocked()
	}
}

// Running is isActive().
func (r *Recorder) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running
}

// IsUserActive is isUserActive(withinMs).
func (r *Recorder) IsUserActive(withinMs float64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lastInputAt == 0 {
		return false
	}
	return r.nowMs()-r.lastInputAt < withinMs
}

// Status is getStatus() without totalBytes and sessionCount.
func (r *Recorder) Status() *jsonx.Object {
	r.mu.Lock()
	defer r.mu.Unlock()
	front := jsonx.NewObject()
	front.Set("bundleId", r.front.bundleID)
	front.Set("appName", r.front.appName)
	o := jsonx.NewObject()
	o.Set("running", r.running)
	if r.sessionID != "" {
		o.Set("currentSessionId", r.sessionID)
	} else {
		o.Set("currentSessionId", nil)
	}
	o.Set("screenLocked", r.screenLocked)
	o.Set("frontmost", front)
	o.Set("config", jsonx.DeepClone(r.cfg.raw))
	o.Set("outputDir", r.cfg.raw.Val("outputDir"))
	return o
}

// Start is start().
func (r *Recorder) Start() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.startLocked()
}

// Stop is stop().
func (r *Recorder) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stopLocked()
}

// Close stops the recorder for good and waits for its work in flight.
func (r *Recorder) Close() {
	r.mu.Lock()
	r.stopLocked()
	for _, t := range []*timer{&r.idle, &r.heartbeat, &r.visual, &r.typing, &r.pending, &r.keyFlush, &r.daily, &r.browserPoll, &r.focusPoll, &r.powerPoll} {
		r.disarm(t)
	}
	r.closed = true
	closingOcr := r.closingWinOcr
	r.closingWinOcr = nil
	r.mu.Unlock()
	r.cancel()
	r.rot.close()
	r.wg.Wait()
	for _, w := range closingOcr {
		w.wait()
	}
}

// PowerEvent is the powerMonitor hooks: lock-screen and suspend lock,
// unlock-screen and resume unlock.
func (r *Recorder) PowerEvent(event string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch event {
	case "lock-screen", "suspend":
		r.onExternalLock()
	case "unlock-screen", "resume":
		r.onExternalUnlock()
	}
}

func (r *Recorder) snapshotsDir() string { return filepath.Join(r.cfg.outputDir, "snapshots") }
func (r *Recorder) captureTmpDir() string {
	return filepath.Join(r.cfg.outputDir, ".capture-tmp")
}
func (r *Recorder) cacheDir() string {
	return filepath.Join(r.opt.Home, ".astra-app", "cache", "activity-recorder")
}

// platform is process.platform.
func (r *Recorder) platform() string {
	if r.opt.GOOS == "windows" {
		return "win32"
	}
	return r.opt.GOOS
}

// waylandSession is isWaylandSession(process.env).
func (r *Recorder) waylandSession() bool {
	switch strings.ToLower(strings.TrimSpace(r.opt.Getenv("XDG_SESSION_TYPE"))) {
	case "wayland":
		return true
	case "x11":
		return false
	}
	return r.opt.Getenv("WAYLAND_DISPLAY") != ""
}

func (r *Recorder) startLocked() {
	if r.running || r.closed {
		return
	}
	p := r.platform()
	if p != "darwin" && p != "win32" && p != "linux" {
		r.logf("[ActivityRecorder] Unsupported platform: %s", p)
		return
	}
	// G433: ask the compositor whether grim can grab here before deciding.
	if p == "linux" && r.opt.Getenv("WAYLAND_DISPLAY") != "" && r.opt.Wlroots != nil && r.opt.Wlroots.Screencopy() == nil {
		stops := r.stops
		r.async(func() {
			r.opt.Wlroots.ProbeScreencopy()
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.stops == stops {
				r.startLocked()
			}
		})
		return
	}
	if p == "linux" && r.waylandSession() && !r.wlrootsSession() {
		r.logf("[ActivityRecorder] Not starting: Wayland session detected — screen capture requires an interactive portal dialog per grab.")
		return
	}
	r.logf("[ActivityRecorder] Starting on %s…", p)
	r.running = true
	r.runGen++
	gen := r.runGen

	_ = os.MkdirAll(r.snapshotsDir(), 0o755)
	r.useNative = 0
	_ = os.RemoveAll(r.captureTmpDir())
	_ = os.MkdirAll(r.captureTmpDir(), 0o755)

	if p == "darwin" {
		r.async(func() {
			if err := r.ensureSwiftBinaries(); err != nil {
				r.logf("[ActivityRecorder] Failed to compile Swift helpers: %v", err)
			}
		})
		if r.cfg.enableInputMonitor {
			r.startInputMonitor(gen)
		}
	} else {
		r.startFocusPoller()
		if p == "win32" && r.cfg.enableOcr && r.opt.OCRFunc == nil && winOcrSupported() {
			runner := newWinOcrRunner(r.logf)
			r.winOcr = runner
			langs := r.cfg.ocrLanguages
			r.async(func() {
				ctx, cancel := context.WithTimeout(r.ctx, ocrTimeout)
				defer cancel()
				_, _ = runner.Init(ctx, langs)
			})
		}
	}

	// Battery, Low Power Mode and thermal throttling slow or pause the
	// timed captures (G434); probed once a minute.
	r.probePower()
	r.every(&r.powerPoll, time.Minute, r.probePower)

	r.every(&r.heartbeat, jsDelay(r.cfg.heartbeatInterval), func() {
		if !r.pace(r.nowMs()).timed {
			return
		}
		r.maybeCapture("heartbeat", false, "[ActivityRecorder] heartbeat capture error:")
	})

	if r.cfg.visualCheckInterval > 0 {
		base := r.cfg.visualCheckInterval
		r.every(&r.visual, jsDelay(base), func() {
			now := r.nowMs()
			if now-r.lastCaptureAttempt < base {
				return
			}
			pace := r.pace(now)
			if !pace.timed {
				return
			}
			if pace.visualStride > 1 {
				r.visualPowerTicks++
				if r.visualPowerTicks%pace.visualStride != 0 {
					return
				}
			}
			r.maybeCapture("visual_change", true, "[ActivityRecorder] visual change error:")
		})
	}

	r.rot.start()

	if p == "darwin" && r.cfg.browserPollInterval > 0 {
		r.prepareBrowserScriptRunner()
		r.every(&r.browserPoll, jsDelay(r.cfg.browserPollInterval), r.pollBrowserVisit)
	}

	r.every(&r.daily, dailySummaryInterval, func() {
		r.maybeGenerateYesterdaysSummary("[ActivityRecorder] daily summary error:")
	})
	r.once(dailySummaryKick, func() { r.maybeGenerateYesterdaysSummary("") })

	ids, err := r.st.listOpenSessions()
	if err != nil {
		r.logf("[ActivityRecorder] start: %v", err)
	}
	for _, id := range ids {
		_ = r.st.closeSession(id, int64(r.nowMs()))
	}

	r.logf("[ActivityRecorder] Running — debounce %sms, heartbeat %sms, output %s",
		jsonx.ToString(r.cfg.raw.Val("snapshotDebounceMs")), jsonx.ToString(r.cfg.raw.Val("heartbeatIntervalMs")), jsonx.ToString(r.cfg.raw.Val("outputDir")))
}

func (r *Recorder) stopLocked() {
	r.stops++
	if !r.running {
		return
	}
	r.logf("[ActivityRecorder] Stopping…")
	r.running = false
	r.flushPendingKeypresses()
	r.clearAllTimers()
	r.stopInputMonitor()
	r.stopWinOcrLocked()
	r.disarm(&r.focusPoll)
	r.rot.stop()
	r.closeCurrentSession("shutdown")
	r.prevThumb, r.prevHist, r.prevHash = nil, nil, ""
	r.lastCaptureAttempt = 0
}

func (r *Recorder) clearAllTimers() {
	for _, t := range []*timer{&r.idle, &r.heartbeat, &r.visual, &r.typing, &r.pending, &r.keyFlush, &r.daily, &r.browserPoll, &r.powerPoll} {
		r.disarm(t)
	}
	r.pendingTrigger = ""
	r.pendingKey = nil
	if r.browserRunner != nil {
		r.browserRunner.stop()
	}
	r.browserRunner = nil
	r.lastBrowserVisit = nil
	r.lastWindowTitle = nil
}

// ── Session lifecycle ─────────────────────────────────────────────

func (r *Recorder) ensureSession() (string, error) {
	if r.sessionID != "" {
		return r.sessionID, nil
	}
	s, err := r.st.createSession("idle")
	if err != nil {
		return "", err
	}
	if s == nil {
		return "", errors.New("session not created")
	}
	r.sessionID = s.id
	r.resetIdleTimer()
	return r.sessionID, nil
}

func (r *Recorder) resetIdleTimer() {
	r.arm(&r.idle, jsDelay(r.cfg.idleThreshold), func() { r.closeCurrentSession("idle") })
}

func (r *Recorder) closeCurrentSession(reason string) {
	if r.sessionID == "" {
		return
	}
	r.flushPendingKeypresses()
	id := r.sessionID
	r.sessionID = ""
	r.disarm(&r.idle)
	if err := r.st.closeSession(id, 0); err != nil {
		r.logf("[ActivityRecorder] closeSession error: %v", err)
		return
	}
	final, err := r.st.getSession(id)
	if err != nil {
		r.logf("[ActivityRecorder] closeSession error: %v", err)
		return
	}
	if final == nil {
		final = &session{id: id} // `?? session`: the row as created
	}
	dur := "null"
	if f, ok := final.durationMs.(float64); ok {
		dur = jsonx.FormatNumber(f)
	}
	r.logf("[ActivityRecorder] session closed (%s): %s events=%d snapshots=%d duration=%sms", reason, final.id, final.eventCount, final.snapshotCount, dur)
}

// ── Input event handling ──────────────────────────────────────────

func (r *Recorder) startInputMonitor(gen uint64) {
	r.async(func() {
		if err := r.ensureSwiftBinaries(); err != nil {
			r.logf("[ActivityRecorder] failed to start input monitor: %v", err)
			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		// Node checks only isRunning, so a stop and start while the helpers
		// compiled spawned two monitors (every event twice); the run's
		// generation keeps it to one.
		if r.inputMonitorBinary == "" || !r.running || r.runGen != gen || r.closed {
			return
		}
		r.logf("[ActivityRecorder] Starting input monitor…")
		cmd := exec.Command(r.inputMonitorBinary)
		cmd.Env = helperEnv(r.opt.Env)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			r.logf("[ActivityRecorder] failed to start input monitor: %v", err)
			return
		}
		stderr, err := cmd.StderrPipe()
		if err != nil {
			r.logf("[ActivityRecorder] failed to start input monitor: %v", err)
			return
		}
		if err := cmd.Start(); err != nil {
			r.logf("[ActivityRecorder] failed to start input monitor: %v", err)
			return
		}
		r.inputMonitor = cmd
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			sc := bufio.NewScanner(stderr)
			for sc.Scan() {
				if msg := strings.TrimSpace(sc.Text()); msg != "" {
					r.logf("[ActivityRecorder] input monitor stderr: %s", msg)
				}
			}
		}()
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			r.readInput(stdout)
			err := cmd.Wait()
			code := "0"
			if err != nil {
				var ee *exec.ExitError
				if errors.As(err, &ee) {
					if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
						code = "null"
					} else {
						code = fmt.Sprint(ee.ExitCode())
					}
				} else {
					code = "null"
				}
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			r.logf("[ActivityRecorder] input monitor exited (%s)", code)
			if r.inputMonitor == cmd {
				r.inputMonitor = nil
			}
			if code != "0" && r.running {
				r.logf("%s", inputMonitorAccessibilityMsg)
			}
		}()
	})
}

// readInput is the monitor's stdout handler: one JSON payload per line.
func (r *Recorder) readInput(out io.Reader) {
	br := bufio.NewReaderSize(out, 64*1024)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return // an unterminated last line stays in Node's buffer
		}
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		v, perr := jsonx.Parse([]byte(t))
		if perr != nil {
			continue
		}
		r.mu.Lock()
		if !r.closed {
			_ = r.handleInputLine(v)
		}
		r.mu.Unlock()
	}
}

func (r *Recorder) stopInputMonitor() {
	if r.inputMonitor != nil {
		if r.inputMonitor.Process != nil {
			_ = r.inputMonitor.Process.Signal(syscall.SIGTERM)
		}
		r.inputMonitor = nil
	}
}

// HandleInput feeds one input-monitor payload (tests and the contract
// harness use the monitor binary; this is its line handler).
func (r *Recorder) HandleInput(payload any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.handleInputLine(payload)
}

// handleInputLine is handleInputLine; an error is the throw Node's
// stdout handler swallows (whatever ran before it stays done).
func (r *Recorder) handleInputLine(v any) error {
	payload, ok := jsonx.AsObject(v)
	if !ok {
		return nil
	}
	kind, ok := payload.Val("type").(string)
	if !ok {
		return nil
	}
	ts, ok := payload.Val("timestamp").(float64)
	if !ok {
		ts = r.nowMs()
	}

	if kind == "lock" {
		if err := r.flushPendingKeypresses(); err != nil {
			return err
		}
		r.screenLocked = true
		id, err := r.ensureSession()
		if err != nil {
			return err
		}
		if err := r.st.insertEvent(id, ts, "lock", r.front.appName, jsonx.NewObject()); err != nil {
			return err
		}
		r.closeCurrentSession("idle")
		return nil
	}
	if kind == "unlock" {
		r.screenLocked = false
		r.prevThumb, r.prevHist, r.prevHash = nil, nil, ""
		id, err := r.ensureSession()
		if err != nil {
			return err
		}
		return r.st.insertEvent(id, ts, "unlock", r.front.appName, jsonx.NewObject())
	}

	if b, a := payload.Val("bundleId"), payload.Val("appName"); jsonx.Truthy(b) || jsonx.Truthy(a) {
		next := r.front
		if jsonx.Truthy(b) {
			next.bundleID = b
		}
		if jsonx.Truthy(a) {
			next.appName = a
		}
		r.front = next
	}

	if r.screenLocked {
		return nil
	}
	if r.cfg.sensitive(r.front.bundleID) {
		if ts-r.lastSensitiveAt >= sensitiveEventMinIntervalMs {
			if err := r.flushPendingKeypresses(); err != nil {
				return err
			}
			id, err := r.ensureSession()
			if err != nil {
				return err
			}
			data := jsonx.NewObject()
			data.Set("suppressed", true)
			data.Set("reason", "sensitive_app")
			if err := r.st.insertEvent(id, ts, "system", r.front.appName, data); err != nil {
				return err
			}
			r.lastSensitiveAt = ts
		}
		return nil
	}

	id, err := r.ensureSession()
	if err != nil {
		return err
	}
	r.resetIdleTimer()
	r.lastInputAt = ts

	switch kind {
	case "click":
		if err := r.flushPendingKeypresses(); err != nil {
			return err
		}
		data := jsonx.NewObject()
		for _, k := range []string{"x", "y", "button"} {
			if v, has := payload.Get(k); has {
				data.Set(k, v)
			}
		}
		if err := r.st.insertEvent(id, ts, "click", r.front.appName, data); err != nil {
			return err
		}
		r.scheduleCapture("click")
	case "keypress":
		if err := r.bufferKeypress(ts, payload); err != nil {
			return err
		}
		r.scheduleTypingPauseCapture()
	case "app_focus":
		if err := r.flushPendingKeypresses(); err != nil {
			return err
		}
		r.prevThumb, r.prevHist, r.prevHash = nil, nil, ""
		data := jsonx.NewObject()
		data.Set("bundleId", r.front.bundleID)
		if err := r.st.insertEvent(id, ts, "app_focus", r.front.appName, data); err != nil {
			return err
		}
		r.scheduleCapture("app_focus")
	}
	return nil
}

// coalesceCaptureTrigger is coalesceCaptureTrigger.
func coalesceCaptureTrigger(cur, next string) string {
	if cur == "" {
		return next
	}
	for _, t := range []string{"app_focus", "click", "typing_pause"} {
		if cur == t || next == t {
			return t
		}
	}
	return next
}

func (r *Recorder) scheduleCapture(trigger string) {
	since := r.nowMs() - r.lastCaptureAttempt
	if since >= r.cfg.snapshotDebounce {
		r.maybeCapture(trigger, false, "[ActivityRecorder] capture error:")
		return
	}
	wait := r.cfg.snapshotDebounce - since
	r.pendingTrigger = coalesceCaptureTrigger(r.pendingTrigger, trigger)
	if r.pending.armed() {
		return
	}
	r.arm(&r.pending, jsDelay(wait), func() {
		p := r.pendingTrigger
		if p == "" {
			p = trigger
		}
		r.pendingTrigger = ""
		r.maybeCapture(p, false, "[ActivityRecorder] delayed capture error:")
	})
}

func (r *Recorder) scheduleTypingPauseCapture() {
	r.arm(&r.typing, jsDelay(r.cfg.typingPause), func() {
		r.maybeCapture("typing_pause", false, "[ActivityRecorder] typing pause capture error:")
	})
}

func numberOrNull(v any) any {
	if f, ok := v.(float64); ok {
		return f
	}
	return nil
}

func (r *Recorder) bufferKeypress(ts float64, payload *jsonx.Object) error {
	keyCode := numberOrNull(payload.Val("keyCode"))
	modifiers := numberOrNull(payload.Val("modifiers"))
	if r.pendingKey == nil {
		r.pendingKey = &pendingKeypress{first: ts, last: ts, count: 1, keyCode: keyCode, modifiers: modifiers, appName: r.front.appName}
	} else {
		p := r.pendingKey
		p.last = ts
		p.count++
		p.keyCode = keyCode
		p.modifiers = modifiers
		p.appName = r.front.appName
	}
	if r.pendingKey.count >= maxKeyBatchSize {
		return r.flushPendingKeypresses()
	}
	if !r.keyFlush.armed() {
		r.arm(&r.keyFlush, keyEventFlushMs*time.Millisecond, func() { _ = r.flushPendingKeypresses() })
	}
	return nil
}

func (r *Recorder) flushPendingKeypresses() error {
	r.disarm(&r.keyFlush)
	p := r.pendingKey
	id := r.sessionID
	r.pendingKey = nil
	if p == nil || id == "" {
		return nil
	}
	data := jsonx.NewObject()
	data.Set("count", float64(p.count))
	data.Set("firstTimestamp", p.first)
	data.Set("lastKeyCode", p.keyCode)
	data.Set("modifiers", p.modifiers)
	return r.st.insertEvent(id, p.last, "keypress", p.appName, data)
}

// ── Capture pipeline ─────────────────────────────────────────────

func (r *Recorder) shouldTryNative() bool {
	if r.useNative < 0 || r.opt.GOOS != "darwin" || !r.cfg.nativeCaptureMac || !r.cfg.captureFormatIsJPGStr {
		return false
	}
	return r.opt.ShotAvailable != nil && r.opt.ShotAvailable() && r.opt.Shot != nil
}

// maybeCapture is maybeCapture's synchronous guards; the capture runs
// off the lock, its throw logged with errPrefix. Callers hold r.mu.
func (r *Recorder) maybeCapture(trigger string, dedupOnly bool, errPrefix string) {
	if !r.running || r.screenLocked || r.cfg.sensitive(r.front.bundleID) || r.captureInFlight || r.bo.shouldSkip() {
		return
	}
	if r.nowMs()-r.lastCaptureAttempt < r.cfg.snapshotDebounce {
		return
	}
	r.captureInFlight = true
	ts := r.nowMs()
	r.lastCaptureAttempt = ts
	compareFirst := dedupOnly || (trigger != "heartbeat" && r.shouldTryNative())
	r.async(func() {
		if err := r.capture(trigger, compareFirst, ts); err != nil {
			r.logf("%s %v", errPrefix, err)
		}
	})
}

func (r *Recorder) capture(trigger string, compareFirst bool, ts float64) (err error) {
	pendingJpeg := ""
	defer func() {
		if pendingJpeg != "" {
			_ = os.Remove(pendingJpeg)
		}
		r.mu.Lock()
		r.captureInFlight = false
		r.mu.Unlock()
	}()

	img, jp, cerr := r.captureScreen(compareFirst)
	if cerr != nil {
		r.bo.failure()
		return cerr
	}
	pendingJpeg = jp
	if img.empty() {
		r.bo.failure()
		return nil
	}
	r.bo.success()

	thumb := resizeCmp(img).pix
	hash := fnv1aGrayscaleHash(thumb)
	hist := computeGrayHistogram(thumb)

	r.mu.Lock()
	dup := isDuplicate(r.prevThumb, r.prevHist, r.prevHash, hash, hist, thumb,
		r.cfg.histogramThreshold, r.cfg.pixelDiffThreshold, r.cfg.pixelTolerance)
	r.mu.Unlock()
	var diffPct *float64
	if dup != nil {
		d := dup.diffPct
		diffPct = &d
	}
	if dup != nil && dup.isDup && (compareFirst || trigger != "heartbeat") {
		return nil
	}

	if compareFirst {
		full, jp2, cerr := r.captureScreen(false)
		if cerr != nil {
			return cerr
		}
		img, pendingJpeg = full, jp2
		if img.empty() {
			r.bo.failure()
			return nil
		}
		r.bo.success()
	}

	r.mu.Lock()
	sid, err := r.ensureSession()
	cfg := r.cfg
	r.mu.Unlock()
	if err != nil {
		return err
	}

	filePath, size, err := r.persistSnapshot(cfg, img, pendingJpeg)
	pendingJpeg = ""
	if err != nil {
		return err
	}

	r.mu.Lock()
	// The one title we have without an extra AX call: the frontmost
	// app's, from the last browser / window poll.
	var title *string
	if v := r.lastBrowserVisit; v != nil && sameValue(v.app, r.front.bundleID) && v.title != "" {
		t := v.title
		title = &t
	} else if v := r.lastWindowTitle; v != nil && sameValue(v.app, r.front.bundleID) && v.title != "" {
		t := v.title
		title = &t
	}
	snapID, err := r.st.insertSnapshot(snapshotRow{
		sessionID: sid, timestamp: ts, filePath: filePath, width: img.w, height: img.h, sizeBytes: size,
		trigger: trigger, appName: r.front.appName, windowTitle: title, hashHex: hash, histogram: hist, diffPct: diffPct,
	})
	if err != nil {
		r.mu.Unlock()
		return err
	}
	r.prevThumb, r.prevHist, r.prevHash = thumb, hist, hash
	n := r.cfg.ocrN() * float64(r.pace(r.nowMs()).ocrStride)
	r.snapshotsSinceOcr++
	ocrBin := r.ocrBinary
	ocrFn := r.opt.OCRFunc
	winOcr := r.winOcr
	// A heartbeat of an unchanged screen reads the same text again: skip it.
	sameAsLast := dup != nil && dup.isDup
	hasOcr := ocrFn != nil || ocrBin != "" || winOcr != nil
	shouldOcr := r.cfg.enableOcr && hasOcr && !sameAsLast && (n == 1 || float64(r.snapshotsSinceOcr) >= n)
	langs := r.cfg.ocrLanguages
	if shouldOcr {
		r.snapshotsSinceOcr = 0
	}
	r.mu.Unlock()
	if !shouldOcr {
		return nil
	}
	var text string
	switch {
	case ocrFn != nil:
		ctx, cancel := context.WithTimeout(r.ctx, ocrTimeout)
		text, err = ocrFn(ctx, filePath, langs)
		cancel()
	case ocrBin != "":
		text, err = r.runOcr(ocrBin, filePath, langs)
	case winOcr != nil:
		ctx, cancel := context.WithTimeout(r.ctx, ocrTimeout)
		text, err = winOcr.Recognize(ctx, img, filePath, langs)
		cancel()
	}
	if err != nil {
		if !errors.Is(err, errWinOCRUnavailable) && !errors.Is(err, errWinOCRClosed) {
			r.logf("[ActivityRecorder] OCR error: %v", err)
		}
		return nil
	}
	if t := jsonx.TrimJS(text); t != "" {
		r.mu.Lock()
		rules := r.cfg.ocrRedactRules
		r.mu.Unlock()
		red, ok := redact(t, rules)
		if !ok {
			r.logf("[ActivityRecorder] OCR error: a redaction rule cannot be applied; frame text not stored")
			return nil
		}
		if err := r.st.insertOcrFrame(snapID, sid, red); err != nil {
			r.logf("[ActivityRecorder] OCR error: %v", err)
		}
	}
	return nil
}

// captureScreen is captureScreenImage: the daemon's frame, decoded, and
// for a full capture the JPEG it wrote.
func (r *Recorder) captureScreen(compareOnly bool) (*bitmap, string, error) {
	r.mu.Lock()
	native := r.shouldTryNative()
	hostShot := r.opt.GOOS != "darwin" && r.opt.HostShot != nil && r.cfg.captureFormatIsJPGStr
	jpg := r.cfg.captureFormatIsJPGStr
	wl := r.platform() == "linux" && r.opt.Wlroots != nil
	quality := math.Max(0.1, math.Min(1, r.cfg.jpegQuality/100))
	tmp := r.captureTmpDir()
	r.mu.Unlock()
	if native {
		img, p, err := r.captureViaNativeDaemon(compareOnly, quality, tmp)
		if err == nil {
			return img, p, nil
		}
		if !hostShot && r.nativeRetryOn() {
			// G403: Node gives the daemon up for desktopCapturer, which the
			// headless server does not have, so one timed-out shot left
			// the recorder blind until a restart (native.log: a
			// shot_display timeout, then a no-source error every minute
			// for 13 hours). The daemon is asked again at the next
			// capture (it reconnects or respawns; the capture backoff
			// spaces the tries).
			return nil, "", fmt.Errorf("%s (native capture: %v)", errNoScreenSource, err)
		}
		r.mu.Lock()
		r.useNative = -1
		r.mu.Unlock()
		r.logf("[ActivityRecorder] native capture unavailable, falling back to desktopCapturer: %v", err)
	}
	if wl && r.opt.Wlroots.Compositor() != "" {
		return r.captureViaGrim(compareOnly, jpg, quality, tmp)
	}
	if hostShot {
		return r.captureViaHost(compareOnly, quality, tmp)
	}
	// The headless server's desktopCapturer lists no screen.
	return nil, "", errors.New(errNoScreenSource)
}

// captureViaHost is the native app's frame, as the daemon's is taken.
func (r *Recorder) captureViaHost(compareOnly bool, quality float64, tmp string) (*bitmap, string, error) {
	maxWidth := fullCaptureMaxLongEdge
	if compareOnly {
		maxWidth = max(cmpWidth, cmpHeight)
		quality = compareCaptureQuality
	}
	ctx, cancel := context.WithTimeout(r.ctx, 15*time.Second)
	defer cancel()
	data, err := r.opt.HostShot(ctx, maxWidth, quality)
	if err != nil {
		return nil, "", fmt.Errorf("%s (%v)", errNoScreenSource, err)
	}
	img := decodeImage(data)
	if img == nil {
		return nil, "", fmt.Errorf("%s (the Alma app's picture did not decode)", errNoScreenSource)
	}
	r.mu.Lock()
	if !r.hostShotLogged {
		r.hostShotLogged = true
		r.logf("%s", hostCaptureLog)
	}
	r.mu.Unlock()
	if compareOnly {
		return img, "", nil
	}
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return nil, "", err
	}
	out := filepath.Join(tmp, "cap-"+randomUUID()[:8]+".jpg")
	if err := os.WriteFile(out, data, 0o644); err != nil {
		return nil, "", err
	}
	return img, out, nil
}

func (r *Recorder) captureViaNativeDaemon(compareOnly bool, quality float64, tmp string) (*bitmap, string, error) {
	maxWidth := fullCaptureMaxLongEdge
	if compareOnly {
		maxWidth = max(cmpWidth, cmpHeight)
		quality = compareCaptureQuality
	}
	out := filepath.Join(tmp, "cap-"+randomUUID()[:8]+".jpg")
	ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
	defer cancel()
	p, err := r.opt.Shot(ctx, out, maxWidth, quality)
	if err != nil {
		return nil, "", err
	}
	data, _ := os.ReadFile(p)
	img := decodeImage(data)
	r.mu.Lock()
	if r.useNative != 1 {
		r.useNative = 1
		r.logf("%s", nativeCaptureLog)
	}
	r.mu.Unlock()
	if compareOnly {
		_ = os.Remove(p)
		return img, "", nil
	}
	return img, p, nil
}

// persistSnapshot is persistSnapshot: the day's folder, a name from the
// time, the daemon's JPEG moved into place (else encoded here).
func (r *Recorder) persistSnapshot(cfg *config, img *bitmap, pre string) (string, int64, error) {
	now := r.clock.Now()
	dayDir := filepath.Join(cfg.outputDir, "snapshots", now.Format("2006-01-02"))
	if err := os.MkdirAll(dayDir, 0o755); err != nil {
		return "", 0, err
	}
	iso := r.clock.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	base := strings.NewReplacer(":", "-", ".", "-").Replace(iso) + "-" + randomUUID()[:8]
	if !cfg.captureFormatIsJPGStr {
		// Only desktopCapturer frames take this path, and the headless
		// server has none.
		return "", 0, errors.New(errNoScreenSource)
	}
	file := filepath.Join(dayDir, base+".jpg")
	if pre != "" {
		if err := os.Rename(pre, file); err != nil {
			data, rerr := os.ReadFile(pre)
			if rerr != nil {
				return "", 0, rerr
			}
			if werr := os.WriteFile(file, data, 0o644); werr != nil {
				return "", 0, werr
			}
			_ = os.Remove(pre)
		}
		fi, err := os.Stat(file)
		if err != nil {
			return "", 0, err
		}
		return file, fi.Size(), nil
	}
	var buf strings.Builder
	q := int(cfg.jpegQuality)
	if err := jpeg.Encode(&buf, bgraImage(img), &jpeg.Options{Quality: q}); err != nil {
		return "", 0, err
	}
	if err := os.WriteFile(file, []byte(buf.String()), 0o644); err != nil {
		return "", 0, err
	}
	return file, int64(buf.Len()), nil
}

func bgraImage(b *bitmap) image.Image {
	out := image.NewNRGBA(image.Rect(0, 0, b.w, b.h))
	for i := 0; i+3 < len(b.pix); i += 4 {
		out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = b.pix[i+2], b.pix[i+1], b.pix[i], b.pix[i+3]
	}
	return out
}

// runOcr is runOcr: the helper's stdout for (image, languages).
func (r *Recorder) runOcr(bin, imagePath, langs string) (string, error) {
	ctx, cancel := context.WithTimeout(r.ctx, ocrTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, imagePath, langs)
	if tp, err := exec.LookPath("/usr/sbin/taskpolicy"); err == nil {
		// Utility QoS (efficiency cores first): reading a snapshot never
		// competes with what the user is doing.
		cmd = exec.CommandContext(ctx, tp, "-c", "utility", bin, imagePath, langs)
	}
	cmd.Env = helperEnv(r.opt.Env)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if stderr.Len() > 0 {
			r.logf("[ActivityRecorder] OCR stderr: %s", stderr.String())
		}
		return "", err
	}
	return stdout.String(), nil
}

// ── Swift helpers ─────────────────────────────────────────────────

func (r *Recorder) ensureSwiftBinaries() error {
	r.swiftMu.Lock()
	defer r.swiftMu.Unlock()
	if err := os.MkdirAll(r.cacheDir(), 0o755); err != nil {
		return err
	}
	r.mu.Lock()
	ocr, input := r.ocrBinary, r.inputMonitorBinary
	r.mu.Unlock()
	if ocr == "" || !exists(ocr) {
		p := r.opt.OCRBinary
		if p == "" {
			var err error
			if p, err = r.compileSwift("alma-ocr", ocrSwiftSource); err != nil {
				return err
			}
		}
		r.mu.Lock()
		r.ocrBinary = p
		r.mu.Unlock()
	}
	if input == "" || !exists(input) {
		p := r.opt.InputMonitorBinary
		if p == "" {
			var err error
			if p, err = r.compileSwift("alma-input-monitor", inputMonitorSwiftSource); err != nil {
				return err
			}
		}
		r.mu.Lock()
		r.inputMonitorBinary = p
		r.mu.Unlock()
	}
	return nil
}

// prebuiltHelper is dir/name when dir/name.swift is source: a binary
// built from another source (an older or newer app) is never used.
func prebuiltHelper(dir, name, source string) string {
	if dir == "" {
		return ""
	}
	bin := filepath.Join(dir, name)
	b, err := os.ReadFile(filepath.Join(dir, name+".swift"))
	if err != nil || string(b) != source || !exists(bin) {
		return ""
	}
	return bin
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// compileSwift is compileSwift: the cached binary when its source is
// today's, else swiftc.
func (r *Recorder) compileSwift(name, source string) (string, error) {
	if bin := prebuiltHelper(r.opt.PrebuiltDir, name, source); bin != "" {
		return bin, nil
	}
	src := filepath.Join(r.cacheDir(), name+".swift")
	bin := filepath.Join(r.cacheDir(), name)
	if exists(bin) && exists(src) {
		if b, err := os.ReadFile(src); err == nil && string(b) == source {
			return bin, nil
		}
	}
	if err := os.WriteFile(src, []byte(source), 0o644); err != nil {
		return "", err
	}
	r.logf("[ActivityRecorder] Compiling %s…", name)
	ctx, cancel := context.WithTimeout(r.ctx, swiftCompileTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/swiftc", "-O", "-o", bin, src, "-framework", "Cocoa", "-framework", "Vision")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if stderr.Len() > 0 {
			r.logf("[ActivityRecorder] compile %s stderr: %s", name, stderr.String())
		}
		return "", err
	}
	r.logf("[ActivityRecorder] Compiled %s → %s", name, bin)
	return bin, nil
}

func (r *Recorder) prepareBrowserScriptRunner() {
	if r.browserRunner != nil || r.browserTabCompiling {
		return
	}
	_ = os.MkdirAll(r.cacheDir(), 0o755)
	r.browserTabCompiling = true
	r.async(func() {
		bin := r.opt.BrowserTabBinary
		var err error
		if bin == "" {
			bin, err = r.compileSwift("alma-browser-tab", browserTabSwiftSource)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.browserTabCompiling = false
		if err != nil {
			r.logf("[ActivityRecorder] browser tab helper unavailable, using osascript: %v", err)
			if r.running && r.browserRunner == nil {
				r.browserRunner = osascriptRunner{env: r.opt.Env}
			}
			return
		}
		if r.running && r.browserRunner == nil {
			r.browserRunner = &helperRunner{binary: bin, env: r.opt.Env}
		}
	})
}

// ── Power events ──────────────────────────────────────────────────

func (r *Recorder) onExternalLock() {
	if !r.running {
		return
	}
	r.screenLocked = true
	if r.sessionID != "" {
		data := jsonx.NewObject()
		data.Set("via", "powerMonitor")
		if err := r.st.insertEvent(r.sessionID, r.nowMs(), "lock", r.front.appName, data); err != nil {
			r.logf("[headless] powerMonitor lock-screen handler failed: %v", err)
			return
		}
		r.closeCurrentSession("idle")
	}
}

func (r *Recorder) onExternalUnlock() {
	if !r.running {
		return
	}
	r.screenLocked = false
	r.prevThumb, r.prevHist, r.prevHash = nil, nil, ""
}

// ── Focus poller (Windows, Linux) ─────────────────────────────────

func (r *Recorder) startFocusPoller() {
	if r.focusPoll.armed() {
		return
	}
	r.every(&r.focusPoll, focusPollInterval, r.pollFrontmostWindow)
	r.once(focusPollFirst, r.pollFrontmostWindow)
}

func (r *Recorder) pollFrontmostWindow() {
	p := r.platform()
	if p != "win32" && p != "linux" && r.opt.FocusPoll == nil && r.opt.FocusWindowPoll == nil {
		return
	}
	r.async(func() {
		if p == "linux" && r.opt.Wlroots != nil && r.opt.Wlroots.Compositor() != "" {
			// xdotool sees only XWayland windows here.
			r.pollWlrootsWindow()
			return
		}
		ctx, cancel := context.WithTimeout(r.ctx, focusPollTimeout)
		defer cancel()
		var out, titleOut string
		var err error
		native := false
		if r.opt.FocusWindowPoll == nil && r.opt.FocusPoll == nil && p == "win32" {
			out, titleOut, native, err = frontmostWindowNative() // focus_windows.go
		}
		switch {
		case native:
		case r.opt.FocusWindowPoll != nil:
			out, titleOut, err = r.opt.FocusWindowPoll(ctx)
		case r.opt.FocusPoll != nil:
			out, err = r.opt.FocusPoll(ctx)
		case p == "win32":
			cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-EncodedCommand", winFrontmostScriptB64)
			var so, se strings.Builder
			cmd.Stdout, cmd.Stderr = &so, &se
			err = cmd.Run()
			out = so.String()
			// Its stderr may be the CLIXML of a progress stream, not why it
			// failed: a killed probe says it did not answer in time.
			if se := strings.TrimSpace(se.String()); err != nil && ctx.Err() != nil {
				err = fmt.Errorf("no answer within %v", focusPollTimeout)
			} else if err != nil && se != "" && !strings.HasPrefix(se, "#< CLIXML") {
				err = errors.New(se)
			}
		default:
			out, err = runOut(ctx, "xdotool", "getactivewindow", "getwindowname")
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.closed || r.screenLocked {
			return
		}
		if err != nil {
			if p == "win32" && !r.focusPollWarned {
				r.focusPollWarned = true
				msg := strings.TrimSpace(err.Error())
				if u := []rune(msg); len(u) > 400 {
					msg = string(u[:400])
				}
				r.logf("[ActivityRecorder] Windows frontmost-window poll failed: %s", msg)
			}
			return
		}
		name := jsonx.TrimJS(out)
		if name == "" {
			return
		}
		if !sameValue(name, r.front.appName) {
			r.onFrontmostChanged(name, name)
		}
		r.recordPolledWindowTitle(name, jsonx.TrimJS(titleOut))
	})
}

func (r *Recorder) recordPolledWindowTitle(app, title string) {
	if title == "" || r.cfg.sensitive(app) {
		return
	}
	prev := r.lastWindowTitle
	if prev != nil && prev.app == app && prev.title == title && (!prev.unrecorded || r.sessionID == "") {
		return
	}
	if r.sessionID == "" {
		// Keep the latest title for the next snapshot even while idle; once a
		// session is open, emit the window_title event too.
		r.lastWindowTitle = &windowTitleSeen{app: app, title: title, unrecorded: true}
		return
	}
	d := jsonx.NewObject()
	d.Set("title", title)
	d.Set("bundleId", app)
	d.Set("source", "window")
	if err := r.st.insertEvent(r.sessionID, r.nowMs(), "window_title", app, d); err != nil {
		return
	}
	r.lastWindowTitle = &windowTitleSeen{app: app, title: title}
}

func (r *Recorder) stopWinOcrLocked() {
	if r.winOcr != nil {
		r.winOcr.closeAsync()
		r.closingWinOcr = append(r.closingWinOcr, r.winOcr)
		r.winOcr = nil
	}
	if len(r.closingWinOcr) > 0 {
		keep := r.closingWinOcr[:0]
		for _, w := range r.closingWinOcr {
			if !w.isDone() {
				keep = append(keep, w)
			}
		}
		r.closingWinOcr = keep
	}
}

func runOut(ctx context.Context, name string, args ...string) (string, error) {
	b, err := exec.CommandContext(ctx, name, args...).Output()
	return string(b), err
}

func (r *Recorder) onFrontmostChanged(appName, bundleID string) {
	r.front = frontmost{bundleID: bundleID, appName: appName}
	r.prevThumb, r.prevHist, r.prevHash = nil, nil, ""
	if r.sessionID == "" && r.running {
		if _, err := r.ensureSession(); err != nil {
			return
		}
	}
	if r.sessionID != "" {
		data := jsonx.NewObject()
		data.Set("bundleId", bundleID)
		data.Set("via", "poll")
		if err := r.st.insertEvent(r.sessionID, r.nowMs(), "app_focus", appName, data); err != nil {
			return
		}
		r.resetIdleTimer()
		r.scheduleCapture("app_focus")
	}
}

// ── Browser poll ──────────────────────────────────────────────────

// pollBrowserVisit asks the frontmost browser for its URL + tab title and
// emits browser_visit / window_title events when they change: over
// AppleScript for the browsers that script (Chromium family, Safari), over
// Accessibility for the rest (Kaze and other Electron browsers, Firefox,
// Zen, or a browser whose Automation was refused). Any other app's window
// title is read over Accessibility too.
func (r *Recorder) pollBrowserVisit() {
	if !r.running || r.screenLocked || r.cfg.sensitive(r.front.bundleID) || r.sessionID == "" {
		return
	}
	bundle := r.front.bundleID
	if !jsonx.Truthy(bundle) {
		return
	}
	if r.browserPollInFlight {
		return
	}
	// Still compiling the helper: wait rather than fall back to osascript.
	runner := r.browserRunner
	if runner == nil {
		return
	}
	script := ""
	bundleID, isString := bundle.(string) // getBrowserAppleScript finds no script for another type
	if isString && !r.browserPollDisabled[bundleID] {
		script = browserAppleScript(bundleID)
	}
	helper, isHelper := runner.(*helperRunner)
	if script == "" && !isHelper {
		return
	}
	if script == "" && r.nowMs() < r.frontWindowRetryAt {
		return
	}
	r.browserPollInFlight = true
	r.async(func() {
		var err error
		if script != "" {
			r.pollBrowserScript(runner, script, bundleID)
		} else {
			err = r.pollFrontWindow(helper, bundle)
		}
		r.mu.Lock()
		r.browserPollInFlight = false
		r.mu.Unlock()
		if err != nil {
			r.logf("[ActivityRecorder] browser poll error: %v", err)
		}
	})
}

// pollBrowserScript runs off the lock.
func (r *Recorder) pollBrowserScript(runner scriptRunner, script, bundleID string) {
	out, err := runner.run(script, browserPollTimeout)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err == nil {
		delete(r.browserPollFailures, bundleID)
		err = r.browserScriptOut(bundleID, out)
	}
	if err == nil {
		return
	}
	// A timeout (an unanswered consent prompt) or -1743 (Automation
	// refused) stops asking that browser (Accessibility reads it from then
	// on); other failures get 3 tries.
	r.browserPollFailures[bundleID]++
	var te *errScriptTimeout
	if errors.As(err, &te) || strings.Contains(err.Error(), "-1743") || r.browserPollFailures[bundleID] >= 3 {
		r.browserPollDisabled[bundleID] = true
		r.logf("[ActivityRecorder] browser URL polling stopped for %s: %s", bundleID, err.Error())
	}
}

// pollFrontWindow runs off the lock; its error is the poll's rejection.
func (r *Recorder) pollFrontWindow(helper *helperRunner, bundle any) error {
	win, err := helper.frontWindow(bundle, frontWindowTimeout)
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		// A busy Mac or app: back off rather than ask again next poll.
		r.frontWindowFailures++
		wait := frontWindowBackoff(r.frontWindowFailures)
		r.frontWindowRetryAt = r.nowMs() + float64(wait.Milliseconds())
		r.logf("[ActivityRecorder] front window read failed for %s: %s (failure %d, next try in %s)",
			jsonx.ToString(bundle), err.Error(), r.frontWindowFailures, wait)
		return nil
	}
	if r.frontWindowFailures > 0 {
		r.logf("[ActivityRecorder] front window reads back after %d failures", r.frontWindowFailures)
		r.frontWindowFailures, r.frontWindowRetryAt = 0, 0
	}
	// Focus moved on, or no Accessibility permission.
	if win == nil || r.sessionID == "" {
		return nil
	}
	bundleID := bundle.(string) // a match is a string (frontWindow)
	if win.browser && win.url != "" {
		title := win.title
		if title == "" {
			title = win.windowTitle
		}
		return r.recordBrowserVisit(bundleID, win.url, title)
	}
	title := win.windowTitle
	if title == "" {
		return nil
	}
	if p := r.lastWindowTitle; p != nil && p.app == bundleID && p.title == title {
		return nil
	}
	var appName any = bundleID
	if r.front.appName != nil {
		appName = r.front.appName
	}
	d := jsonx.NewObject()
	d.Set("title", title)
	d.Set("bundleId", bundleID)
	d.Set("source", "window")
	if err := r.st.insertEvent(r.sessionID, r.nowMs(), "window_title", appName, d); err != nil {
		return err
	}
	r.lastWindowTitle = &windowTitleSeen{app: bundleID, title: title}
	return nil
}

// browserScriptOut is the rest of pollBrowserScript's try: its throw
// counts as a failed poll.
func (r *Recorder) browserScriptOut(bundleID, out string) error {
	if out == "" {
		return nil
	}
	tab, _, _ := strings.Cut(out, "\n")
	url, title := jsonx.TrimJS(tab), ""
	if u, t, found := strings.Cut(tab, "\t"); found {
		url, title = jsonx.TrimJS(u), jsonx.TrimJS(t)
	}
	if url == "" || !(strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://")) {
		return nil
	}
	return r.recordBrowserVisit(bundleID, url, title)
}

func (r *Recorder) recordBrowserVisit(bundleID, url, title string) error {
	if r.sessionID == "" {
		return nil // the session closed while the poll ran
	}
	if p := r.lastBrowserVisit; p != nil && p.app == bundleID && p.url == url && p.title == title {
		return nil
	}
	var appName any = bundleID
	if r.front.appName != nil {
		appName = r.front.appName
	}
	ts := r.nowMs()
	data := jsonx.NewObject()
	data.Set("url", url)
	data.Set("title", title)
	data.Set("bundleId", bundleID)
	if err := r.st.insertEvent(r.sessionID, ts, "browser_visit", appName, data); err != nil {
		return err
	}
	// Also the browser title as a window_title event, so the analyzer's
	// title stream stays coherent across apps.
	if title != "" {
		d := jsonx.NewObject()
		d.Set("title", title)
		d.Set("bundleId", bundleID)
		d.Set("source", "browser")
		if err := r.st.insertEvent(r.sessionID, ts, "window_title", appName, d); err != nil {
			return err
		}
	}
	r.lastBrowserVisit = &browserVisit{app: bundleID, url: url, title: title}
	return nil
}

// ── Daily summary ─────────────────────────────────────────────────

// maybeGenerateYesterdaysSummary runs off the lock; errPrefix "" is the
// startup kick, whose throw Node swallows.
func (r *Recorder) maybeGenerateYesterdaysSummary(errPrefix string) {
	key := r.clock.Now().AddDate(0, 0, -1).Format("2006-01-02")
	gen := r.opt.DailySummary
	r.async(func() {
		done, err := r.st.dailySummaryDone(key)
		if err != nil {
			if errPrefix != "" {
				r.logf("%s %v", errPrefix, err)
			}
			return
		}
		if done || gen == nil {
			return
		}
		switch err := gen(r.ctx, key); {
		case err == nil:
			r.logf("[ActivityRecorder] Generated daily summary for %s", key)
		case errors.Is(err, ErrSummaryDeferred):
		default:
			r.logf("[ActivityRecorder] Failed to generate summary for %s: %v", key, err)
		}
	})
}
