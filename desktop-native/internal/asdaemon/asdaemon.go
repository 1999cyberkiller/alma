// Package asdaemon is the part of electron/tools/computerUseManager.ts that
// Appshots need: an NDJSON client of the AlmaComputerUse helper daemon over
// its Unix socket (spawning the helper when nothing answers), the typed
// appshot_* commands, and the daemon's pushed appshot.monitor /
// appshot.update events.
//
// Wire format: a request is one line {"id","cmd","args"}; a reply is
// {"id","ok","data"} or {"id","ok":false,"error":{code,message,hint}};
// a pushed event is {"evt":true,"topic","payload"} with no id.
package asdaemon

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// IdleSeconds is CU_DAEMON_IDLE_SECONDS: every spawn site passes the same
// value, since whichever starts the daemon decides its lifetime.
const IdleSeconds = 900

// Timeouts are computerUseManager's CONNECT/REQUEST/SHOT_TIMEOUT_MS.
var (
	ConnectTimeout = 4 * time.Second
	RequestTimeout = 20 * time.Second
	ShotTimeout    = 30 * time.Second
)

// Error is ComputerUseError: the daemon's {code,message,hint} or one of
// the client's own (helper_missing, helper_unreachable, timeout,
// helper_disconnected, unsupported_platform, spawn_failed).
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// Hotkeys are AppshotHotkey.
const (
	DoubleCommand = "DoubleCommand"
	DoubleOption  = "DoubleOption"
	DoubleShift   = "DoubleShift"
)

// Frame is a window frame in screen points (top-left origin).
type Frame struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// Frontmost is AppshotFrontmostWindow.
type Frontmost struct {
	Found            bool    `json:"found"`
	BundleIdentifier string  `json:"bundleIdentifier,omitempty"`
	Name             string  `json:"name,omitempty"`
	PID              int     `json:"pid,omitempty"`
	WindowID         *int    `json:"windowId,omitempty"`
	WindowTitle      string  `json:"windowTitle,omitempty"`
	WindowFrame      *Frame  `json:"windowFrame,omitempty"`
	IconDataURL      string  `json:"iconDataURL,omitempty"`
	ScaleFactor      float64 `json:"scaleFactor,omitempty"`
}

// Capture is AppshotCaptureResult.
type Capture struct {
	ImagePath   string    `json:"imagePath"`
	Width       int       `json:"width"`
	Height      int       `json:"height"`
	ScaleFactor float64   `json:"scaleFactor"`
	AXText      string    `json:"axText"`
	App         Frontmost `json:"app"`
}

// MonitorStart is appshot_monitor_start's reply.
type MonitorStart struct {
	Started   bool   `json:"started"`
	Hotkey    string `json:"hotkey,omitempty"`
	Supported bool   `json:"supported"`
	Error     string `json:"error,omitempty"`
}

// MonitorEvent is an appshot.monitor payload: ready, down (with the
// frontmost window at the instant of the double tap) or error.
type MonitorEvent struct {
	Type      string     `json:"type"`
	Hotkey    string     `json:"hotkey,omitempty"`
	Frontmost *Frontmost `json:"frontmost,omitempty"`
	Message   string     `json:"message,omitempty"`
}

// UpdateEvent is an appshot.update payload: the AX text outline that
// lands after appshot_capture returned.
type UpdateEvent struct {
	Type      string `json:"type"`
	ImagePath string `json:"imagePath"`
	AXText    string `json:"axText"`
}

// CaptureArgs are appshot_capture's args.
type CaptureArgs struct {
	Bundle   string `json:"bundle,omitempty"`
	PID      int    `json:"pid,omitempty"`
	WindowID *int   `json:"window_id,omitempty"`
	OutDir   string `json:"out_dir"`
	MaxWidth int    `json:"max_width,omitempty"`
}

// helperRel is the helper binary inside its app bundle.
var helperRel = filepath.Join("Alma Computer Use.app", "Contents", "MacOS", "AlmaComputerUse")

// ResolveHelper is resolveHelperBinary: the packaged copy under the
// resources dir (ALMA_RESOURCES_PATH, which the sidecar sets to the
// bundle's alma-server/resources), then the repo's dev build in
// computer-use/ above the executable or the working directory. "" when
// none exists.
func ResolveHelper(extra ...string) string {
	var cands []string
	cands = append(cands, extra...)
	if rp := os.Getenv("ALMA_RESOURCES_PATH"); rp != "" {
		cands = append(cands, filepath.Join(rp, helperRel))
	}
	if exe, err := os.Executable(); err == nil {
		// <App>.app/Contents/MacOS/<exe> → Contents/Resources/alma-server/resources
		d := filepath.Dir(exe)
		cands = append(cands, filepath.Join(d, "..", "Resources", "alma-server", "resources", helperRel))
		for range 6 {
			cands = append(cands, filepath.Join(d, "computer-use", helperRel))
			d = filepath.Dir(d)
		}
	}
	if wd, err := os.Getwd(); err == nil {
		d := wd
		for range 4 {
			cands = append(cands, filepath.Join(d, "computer-use", helperRel))
			d = filepath.Dir(d)
		}
	}
	for _, p := range cands {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			if abs, err := filepath.Abs(p); err == nil {
				return filepath.Clean(abs)
			}
			return p
		}
	}
	return ""
}

// DataDir is the backend's userData: ALMA_DATA_DIR, else
// ~/Library/Application Support/astra-app (the headless server's darwin path),
// so the app and the server's computer-use tools meet at one daemon.
// There is no helper off macOS; there the folder is Alma's own config dir
// (%AppData%\alma, $XDG_CONFIG_HOME/alma), never a macOS-shaped folder in
// $HOME (alma-releases#122).
func DataDir() string {
	return dataDir(runtime.GOOS, os.Getenv)
}

func dataDir(goos string, getenv func(string) string) string {
	if v := getenv("ALMA_DATA_DIR"); v != "" {
		return v
	}
	home := getenv("HOME")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return os.TempDir()
		}
		home = h
	}
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "astra-app")
	case "windows":
		if v := getenv("APPDATA"); v != "" {
			return filepath.Join(v, "astra-app")
		}
		return filepath.Join(home, "AppData", "Roaming", "astra-app")
	}
	if v := getenv("XDG_CONFIG_HOME"); v != "" {
		return filepath.Join(v, "astra-app")
	}
	return filepath.Join(home, ".config", "astra-app")
}

// SocketPath is defaultSocketPath: one socket per helper binary,
// computer-use-<sha1(helper)[:8]>.sock, or computer-use.sock without one.
func SocketPath(dataDir, helper string) string {
	if helper == "" {
		return filepath.Join(dataDir, "computer-use.sock")
	}
	sum := sha1.Sum([]byte(helper))
	return filepath.Join(dataDir, "computer-use-"+hex.EncodeToString(sum[:])[:8]+".sock")
}

type wireResp struct {
	ID    string          `json:"id"`
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *Error          `json:"error"`
	Evt   bool            `json:"evt"`
	Topic string          `json:"topic"`
	Pay   json.RawMessage `json:"payload"`
}

type pending struct {
	ch chan wireResp
}

// Client talks to one daemon socket. The zero value is unusable; set
// Socket (and Helper to allow spawning). Safe for concurrent use.
type Client struct {
	Socket string
	Helper string
	// GOOS overrides runtime.GOOS (tests); calls fail with
	// unsupported_platform off darwin.
	GOOS string

	mu       sync.Mutex
	conn     net.Conn
	conning  chan struct{} // closed when the in-flight connect finishes
	connErr  error
	pend     map[string]*pending
	child    *exec.Cmd
	seq      int
	monitor  map[int]func(MonitorEvent)
	update   map[int]func(UpdateEvent)
	discon   map[int]func()
	closed   bool
	lastSpwn time.Time
}

func (c *Client) goos() string {
	if c.GOOS != "" {
		return c.GOOS
	}
	return runtime.GOOS
}

// OnMonitor subscribes to appshot.monitor events; the returned func
// unsubscribes. Listeners run on the reader goroutine.
func (c *Client) OnMonitor(fn func(MonitorEvent)) func() {
	return c.listen(func(id int) {
		if c.monitor == nil {
			c.monitor = map[int]func(MonitorEvent){}
		}
		c.monitor[id] = fn
	}, func(id int) { delete(c.monitor, id) })
}

// OnUpdate subscribes to appshot.update events.
func (c *Client) OnUpdate(fn func(UpdateEvent)) func() {
	return c.listen(func(id int) {
		if c.update == nil {
			c.update = map[int]func(UpdateEvent){}
		}
		c.update[id] = fn
	}, func(id int) { delete(c.update, id) })
}

// OnDisconnect is called whenever the daemon connection closes (and with
// it the CGEventTap), so owners can re-arm.
func (c *Client) OnDisconnect(fn func()) func() {
	return c.listen(func(id int) {
		if c.discon == nil {
			c.discon = map[int]func(){}
		}
		c.discon[id] = fn
	}, func(id int) { delete(c.discon, id) })
}

func (c *Client) listen(add, del func(int)) func() {
	c.mu.Lock()
	c.seq++
	id := c.seq
	add(id)
	c.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			del(id)
			c.mu.Unlock()
		})
	}
}

// Call sends cmd with args and waits for its reply's data (timeout 0 =
// RequestTimeout).
func (c *Client) Call(ctx context.Context, cmd string, args any, timeout time.Duration) (json.RawMessage, error) {
	if c.goos() != "darwin" {
		return nil, &Error{Code: "unsupported_platform", Message: "computer-use is macOS only (v1)."}
	}
	if v := macOSMajor(); v > 0 && v < 13 {
		// The helper is built for macOS 13 (ScreenCaptureKit, SMAppService):
		// on 12 it would not even launch.
		return nil, &Error{Code: "unsupported_platform", Message: fmt.Sprintf("Computer Use needs macOS 13 or later; this Mac runs macOS %d.", v)}
	}
	if timeout == 0 {
		timeout = RequestTimeout
	}
	conn, err := c.ensure(ctx)
	if err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	var rb [8]byte
	_, _ = rand.Read(rb[:])
	id := hex.EncodeToString(rb[:])
	line, err := json.Marshal(map[string]any{"id": id, "cmd": cmd, "args": args})
	if err != nil {
		return nil, err
	}
	p := &pending{ch: make(chan wireResp, 1)}
	c.mu.Lock()
	if c.pend == nil {
		c.pend = map[string]*pending{}
	}
	c.pend[id] = p
	c.mu.Unlock()
	drop := func() {
		c.mu.Lock()
		delete(c.pend, id)
		c.mu.Unlock()
	}
	if _, err := conn.Write(append(line, '\n')); err != nil {
		drop()
		return nil, err
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case r := <-p.ch:
		if r.Error != nil && !r.OK {
			return nil, r.Error
		}
		if !r.OK {
			return nil, &Error{Code: "internal", Message: "unknown error"}
		}
		return r.Data, nil
	case <-t.C:
		drop()
		return nil, &Error{Code: "timeout", Message: fmt.Sprintf("computer-use %s timed out after %dms", cmd, timeout.Milliseconds())}
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}

// ensure is ensureConnected: an existing daemon first, else spawn the
// helper and poll the socket every 100ms for ConnectTimeout.
func (c *Client) ensure(ctx context.Context) (net.Conn, error) {
	c.mu.Lock()
	if c.conn != nil {
		conn := c.conn
		c.mu.Unlock()
		return conn, nil
	}
	if c.closed {
		c.mu.Unlock()
		return nil, &Error{Code: "helper_stopped", Message: "daemon stopped."}
	}
	if w := c.conning; w != nil {
		c.mu.Unlock()
		select {
		case <-w:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		c.mu.Lock()
		conn, err := c.conn, c.connErr
		c.mu.Unlock()
		if conn != nil {
			return conn, nil
		}
		return nil, err
	}
	w := make(chan struct{})
	c.conning = w
	c.mu.Unlock()

	conn, err := c.connect(ctx)

	c.mu.Lock()
	c.conning = nil
	c.connErr = err
	if err == nil {
		c.conn = conn
	}
	c.mu.Unlock()
	close(w)
	if err != nil {
		return nil, err
	}
	go c.read(conn)
	return conn, nil
}

func (c *Client) connect(ctx context.Context) (net.Conn, error) {
	if c.Helper == "" {
		// A fake or already-running daemon may still answer.
		if conn, err := net.DialTimeout("unix", c.Socket, time.Second); err == nil {
			return conn, nil
		}
		return nil, &Error{Code: "helper_missing", Message: "Alma Computer Use helper not found. Run `pnpm build:computer-use` or reinstall Alma."}
	}
	if conn, err := net.DialTimeout("unix", c.Socket, time.Second); err == nil {
		return conn, nil
	}
	if err := c.spawn(); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(ConnectTimeout)
	var last error
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("unix", c.Socket, time.Second)
		if err == nil {
			return conn, nil
		}
		last = err
		select {
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, &Error{Code: "helper_unreachable", Message: fmt.Sprintf("Failed to connect to computer-use daemon at %s: %v", c.Socket, last)}
}

func (c *Client) spawn() error {
	_ = os.MkdirAll(filepath.Dir(c.Socket), 0o755)
	cmd := exec.Command(c.Helper, "daemon", "--socket", c.Socket, "--idle-seconds", fmt.Sprint(IdleSeconds))
	cmd.Stdout = nil
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return &Error{Code: "spawn_failed", Message: fmt.Sprintf("Failed to spawn computer-use daemon: %v", err)}
	}
	c.mu.Lock()
	c.child = cmd
	c.lastSpwn = time.Now()
	c.mu.Unlock()
	go func() {
		err := cmd.Wait()
		c.mu.Lock()
		if c.child == cmd {
			c.child = nil
		}
		c.mu.Unlock()
		if err != nil {
			log.Printf("[computer-use] daemon exited: %v", err)
		}
	}()
	return nil
}

func (c *Client) read(conn net.Conn) {
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var r wireResp
		if json.Unmarshal(line, &r) != nil {
			continue
		}
		if r.Evt {
			c.dispatch(r.Topic, r.Pay)
			continue
		}
		c.mu.Lock()
		p := c.pend[r.ID]
		delete(c.pend, r.ID)
		c.mu.Unlock()
		if p != nil {
			p.ch <- r
		}
	}
	conn.Close()
	c.mu.Lock()
	if c.conn == conn {
		c.conn = nil
	}
	pend := c.pend
	c.pend = nil
	ls := make([]func(), 0, len(c.discon))
	for _, fn := range c.discon {
		ls = append(ls, fn)
	}
	c.mu.Unlock()
	for _, p := range pend {
		p.ch <- wireResp{Error: &Error{Code: "helper_disconnected", Message: "computer-use daemon disconnected."}}
	}
	for _, fn := range ls {
		fn()
	}
}

func (c *Client) dispatch(topic string, payload json.RawMessage) {
	switch topic {
	case "appshot.monitor":
		var e MonitorEvent
		if json.Unmarshal(payload, &e) != nil {
			return
		}
		c.mu.Lock()
		ls := make([]func(MonitorEvent), 0, len(c.monitor))
		for _, fn := range c.monitor {
			ls = append(ls, fn)
		}
		c.mu.Unlock()
		for _, fn := range ls {
			fn(e)
		}
	case "appshot.update":
		var e UpdateEvent
		if json.Unmarshal(payload, &e) != nil {
			return
		}
		c.mu.Lock()
		ls := make([]func(UpdateEvent), 0, len(c.update))
		for _, fn := range c.update {
			ls = append(ls, fn)
		}
		c.mu.Unlock()
		for _, fn := range ls {
			fn(e)
		}
	}
}

// Close drops the connection and stops a daemon this client spawned
// (computerUseManager.teardown on before-quit).
func (c *Client) Close() {
	c.mu.Lock()
	c.closed = true
	conn, child := c.conn, c.child
	c.conn, c.child = nil, nil
	c.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
	if child != nil && child.Process != nil {
		_ = child.Process.Signal(os.Interrupt)
	}
}

func decode[T any](raw json.RawMessage, err error) (T, error) {
	var v T
	if err != nil {
		return v, err
	}
	if len(raw) > 0 {
		if e := json.Unmarshal(raw, &v); e != nil {
			return v, e
		}
	}
	return v, nil
}

// Ping is computerUseManager.ping (prewarm).
func (c *Client) Ping(ctx context.Context) error {
	_, err := c.Call(ctx, "ping", nil, 0)
	return err
}

// MonitorStart arms the double-modifier monitor ("" disarms) and
// subscribes this connection to appshot.monitor and appshot.update.
func (c *Client) MonitorStart(ctx context.Context, hotkey string) (MonitorStart, error) {
	var hk any
	if hotkey != "" {
		hk = hotkey
	}
	return decode[MonitorStart](c.Call(ctx, "appshot_monitor_start", map[string]any{"hotkey": hk}, 0))
}

// MonitorStop unsubscribes and stops the tap when no one else listens.
func (c *Client) MonitorStop(ctx context.Context) error {
	_, err := c.Call(ctx, "appshot_monitor_stop", nil, 0)
	return err
}

// Frontmost is appshot_frontmost, skipping excludeBundleID.
func (c *Client) Frontmost(ctx context.Context, excludeBundleID string) (Frontmost, error) {
	args := map[string]any{}
	if excludeBundleID != "" {
		args["exclude_bundle_id"] = excludeBundleID
	}
	return decode[Frontmost](c.Call(ctx, "appshot_frontmost", args, 0))
}

// Capture is appshot_capture (ShotTimeout).
func (c *Client) Capture(ctx context.Context, a CaptureArgs) (Capture, error) {
	return decode[Capture](c.Call(ctx, "appshot_capture", a, ShotTimeout))
}

// IsCode reports whether err is an *Error with code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}
