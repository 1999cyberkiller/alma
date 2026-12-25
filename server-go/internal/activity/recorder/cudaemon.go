package recorder

// The recorder's own lane to the computer-use daemon
// (electron/tools/computerUseManager.ts): with Node idle Go asks the daemon
// for the display shot itself, so a capture does not wake Node. The socket
// and the way to it are Node's: the socket named after the helper binary in
// userData, an existing daemon kept when it holds every grant the app has
// (adoptOrReplace), else one spawned with `daemon --socket P --idle-seconds
// 900` and polled for up to 4 s. Node, waking later, finds the daemon Go
// started on the same socket and keeps it the same way.
//
// The recorder makes one request at a time (captureInFlight), so this lane
// is one connection with one request on it; a request that runs out of time
// drops the connection and the next one opens a fresh one.

import (
	"bufio"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	cuConnectTimeout = 4 * time.Second
	cuShotTimeout    = 30 * time.Second
	cuIdleSeconds    = 900
)

// CUSocketPath is defaultSocketPath(): base is userData (macOS:
// ~/Library/Application Support/astra-app), the socket named after the helper.
func CUSocketPath(userData, helper string) string {
	if helper == "" {
		return filepath.Join(userData, "computer-use.sock")
	}
	sum := sha1.Sum([]byte(helper))
	return filepath.Join(userData, "computer-use-"+hex.EncodeToString(sum[:])[:8]+".sock")
}

// CUDaemon is a client of the computer-use daemon.
type CUDaemon struct {
	// Helper returns the helper binary ("" when there is none).
	Helper func() string
	// UserData is the socket's folder.
	UserData string
	// Grants reports the app's Screen Recording and Accessibility (the
	// native power feed); nil or both false keeps any daemon.
	Grants func() (screen, ax bool)
	// Logf writes the daemon's stderr and the lane's notes (nil: stderr).
	Logf func(format string, args ...any)

	mu      sync.Mutex
	nc      net.Conn
	rd      *bufio.Reader
	child   *exec.Cmd
	stopped bool
	seq     atomic.Uint64
}

func (d *CUDaemon) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
		return
	}
	fmt.Fprintf(os.Stderr, format+"\n", args...)
}

// Available is computerUseManager.isAvailable() on macOS.
func (d *CUDaemon) Available() bool { return d.Helper != nil && d.Helper() != "" }

type cuReply struct {
	ID    string          `json:"id"`
	Evt   bool            `json:"evt"`
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// ShotDisplay is computerUseManager.shotDisplay({one_shot: true}): the
// main display as a JPEG at out, at most maxWidth wide.
func (d *CUDaemon) ShotDisplay(out string, maxWidth int, quality float64) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ensureLocked(); err != nil {
		return "", err
	}
	data, err := d.sendLocked("shot_display", map[string]any{"out": out, "max_width": maxWidth, "quality": quality, "one_shot": true}, cuShotTimeout)
	if err != nil {
		return "", err
	}
	var r struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(data, &r) != nil || r.Path == "" {
		return "", errors.New("shot_display: no path in reply")
	}
	return r.Path, nil
}

// Call sends one command to the daemon (started or adopted first) and
// returns its reply's data.
func (d *CUDaemon) Call(cmd string, args any, timeout time.Duration) (json.RawMessage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ensureLocked(); err != nil {
		return nil, err
	}
	return d.sendLocked(cmd, args, timeout)
}

// Ensure is ensureConnected for the clients of their own (the screen
// session's lanes): a daemon vetted or spawned, and its socket. stale drops
// this client's connection first, so a daemon gone meanwhile is spawned
// again rather than found "connected".
func (d *CUDaemon) Ensure(stale bool) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if stale {
		d.closeLocked()
	}
	if err := d.ensureLocked(); err != nil {
		return "", err
	}
	sock, _ := d.socket()
	return sock, nil
}

func (d *CUDaemon) socket() (string, string) {
	helper := ""
	if d.Helper != nil {
		helper = d.Helper()
	}
	return CUSocketPath(d.UserData, helper), helper
}

func (d *CUDaemon) ensureLocked() error {
	if d.nc != nil {
		return nil
	}
	if d.stopped {
		return errors.New("Alma is quitting.")
	}
	sock, helper := d.socket()
	if helper == "" {
		return errors.New("Alma Computer Use helper not found. Run `pnpm build:computer-use` or reinstall Alma.")
	}
	if d.connectLocked(sock) == nil {
		if d.adoptOrReplaceLocked() {
			return nil
		}
	}
	d.closeLocked()
	if err := d.spawnLocked(helper, sock); err != nil {
		return err
	}
	deadline := time.Now().Add(cuConnectTimeout)
	var last error
	for time.Now().Before(deadline) {
		if last = d.connectLocked(sock); last == nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("Failed to connect to computer-use daemon at %s: %v", sock, last)
}

func (d *CUDaemon) connectLocked(sock string) error {
	nc, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		return err
	}
	d.nc, d.rd = nc, bufio.NewReaderSize(nc, 64*1024)
	return nil
}

func (d *CUDaemon) closeLocked() {
	if d.nc != nil {
		_ = d.nc.Close()
	}
	d.nc, d.rd = nil, nil
}

// adoptOrReplaceLocked keeps a daemon Go started, or one holding every
// grant the app holds; otherwise asks it to shut down.
func (d *CUDaemon) adoptOrReplaceLocked() bool {
	if d.child != nil {
		return true
	}
	var screen, ax bool
	if d.Grants != nil {
		screen, ax = d.Grants()
	}
	if !screen && !ax {
		return true
	}
	var perms struct {
		Accessibility   *bool `json:"accessibility"`
		ScreenRecording *bool `json:"screen_recording"`
	}
	if data, err := d.sendLocked("permissions", map[string]any{}, 3*time.Second); err == nil {
		_ = json.Unmarshal(data, &perms)
	}
	has := func(b *bool) bool { return b != nil && *b }
	if (!screen || has(perms.ScreenRecording)) && (!ax || has(perms.Accessibility)) {
		return true
	}
	show := func(b *bool) string {
		if b == nil {
			return "undefined"
		}
		return strconv.FormatBool(*b)
	}
	d.logf("[computer-use] replacing a daemon this process did not start (screen=%s ax=%s)", show(perms.ScreenRecording), show(perms.Accessibility))
	if d.nc != nil {
		_, _ = d.sendLocked("shutdown", map[string]any{}, 2*time.Second)
	}
	d.closeLocked()
	time.Sleep(300 * time.Millisecond)
	return false
}

func (d *CUDaemon) spawnLocked(helper, sock string) error {
	if err := os.MkdirAll(filepath.Dir(sock), 0o755); err != nil {
		return fmt.Errorf("Failed to spawn computer-use daemon: %v", err)
	}
	cmd := exec.Command(helper, "daemon", "--socket", sock, "--idle-seconds", strconv.Itoa(cuIdleSeconds))
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("Failed to spawn computer-use daemon: %v", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("Failed to spawn computer-use daemon: %v", err)
	}
	d.child = cmd
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			d.logf("%s", sc.Text())
		}
		_ = cmd.Wait()
		d.mu.Lock()
		if d.child == cmd {
			d.child = nil
		}
		d.mu.Unlock()
		if st := cmd.ProcessState; st != nil && st.ExitCode() != 0 {
			code, sig := "null", "null"
			if st.Exited() {
				code = strconv.Itoa(st.ExitCode())
			} else if s := signalName(st); s != "" {
				sig = s
			}
			d.logf("[computer-use] daemon exited code=%s sig=%s", code, sig)
		}
	}()
	return nil
}

func (d *CUDaemon) sendLocked(cmd string, args any, timeout time.Duration) (json.RawMessage, error) {
	id := "g" + strconv.FormatUint(d.seq.Add(1), 10)
	b, _ := json.Marshal(map[string]any{"id": id, "cmd": cmd, "args": args})
	nc, rd := d.nc, d.rd
	_ = nc.SetDeadline(time.Now().Add(timeout))
	if _, err := nc.Write(append(b, '\n')); err != nil {
		d.closeLocked()
		return nil, fmt.Errorf("computer-use daemon disconnected: %v", err)
	}
	for {
		line, err := rd.ReadBytes('\n')
		if err != nil {
			d.closeLocked()
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				return nil, fmt.Errorf("%s timed out after %dms", cmd, timeout.Milliseconds())
			}
			if errors.Is(err, io.EOF) {
				return nil, errors.New("computer-use daemon disconnected")
			}
			return nil, err
		}
		var r cuReply
		if json.Unmarshal(line, &r) != nil || r.Evt || r.ID != id {
			continue
		}
		_ = nc.SetDeadline(time.Time{})
		if !r.OK {
			if r.Error != nil && r.Error.Message != "" {
				return nil, errors.New(r.Error.Message)
			}
			return nil, errors.New(cmd + " failed")
		}
		return r.Data, nil
	}
}

// Close drops the connection and stops a daemon Go started (teardown).
func (d *CUDaemon) Close() {
	d.mu.Lock()
	d.stopped = true
	d.closeLocked()
	child := d.child
	d.child = nil
	d.mu.Unlock()
	if child != nil && child.Process != nil {
		_ = child.Process.Signal(sigterm)
	}
}

// Shutdown is computerUseManager.shutdown() (G227): with neither a
// connection nor a daemon of its own, nothing; otherwise the daemon is
// asked to stop and this client torn down. Unlike Close the client stays
// usable: the next request spawns a daemon again.
func (d *CUDaemon) Shutdown() {
	d.mu.Lock()
	if d.nc == nil && d.child == nil {
		d.mu.Unlock()
		return
	}
	if d.nc == nil {
		sock, _ := d.socket()
		_ = d.connectLocked(sock)
	}
	if d.nc != nil {
		_, _ = d.sendLocked("shutdown", map[string]any{}, 2*time.Second) // the daemon exits mid-request
	}
	d.closeLocked()
	child := d.child
	d.child = nil
	d.mu.Unlock()
	if child != nil && child.Process != nil {
		_ = child.Process.Signal(sigterm)
	}
}

// Started reports a daemon Go spawned that is still running (tests).
func (d *CUDaemon) Started() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.child != nil
}
