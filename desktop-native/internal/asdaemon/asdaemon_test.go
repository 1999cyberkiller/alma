package asdaemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDaemon is a minimal AlmaComputerUse daemon on a Unix socket: it
// answers each request line with handle's (data, error) and lets the
// test push events to every connection.
type fakeDaemon struct {
	ln     net.Listener
	mu     sync.Mutex
	conns  []net.Conn
	reqs   []map[string]any
	handle func(cmd string, args map[string]any) (any, *Error)
}

func newFake(t *testing.T, handle func(string, map[string]any) (any, *Error)) (*fakeDaemon, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "asd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "cu.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeDaemon{ln: ln, handle: handle}
	t.Cleanup(func() { f.close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.conns = append(f.conns, c)
			f.mu.Unlock()
			go f.serve(c)
		}
	}()
	return f, sock
}

func (f *fakeDaemon) serve(c net.Conn) {
	sc := bufio.NewScanner(c)
	for sc.Scan() {
		var req struct {
			ID   string         `json:"id"`
			Cmd  string         `json:"cmd"`
			Args map[string]any `json:"args"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil {
			continue
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, map[string]any{"cmd": req.Cmd, "args": req.Args})
		f.mu.Unlock()
		data, e := f.handle(req.Cmd, req.Args)
		if data == "noreply" {
			continue
		}
		out := map[string]any{"id": req.ID, "ok": e == nil}
		if e != nil {
			out["error"] = e
		} else {
			out["data"] = data
		}
		b, _ := json.Marshal(out)
		f.mu.Lock()
		c.Write(append(b, '\n'))
		f.mu.Unlock()
	}
}

func (f *fakeDaemon) push(topic string, payload any) {
	b, _ := json.Marshal(map[string]any{"evt": true, "topic": topic, "payload": payload})
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.conns {
		c.Write(append(b, '\n'))
	}
}

func (f *fakeDaemon) dropAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.conns {
		c.Close()
	}
	f.conns = nil
}

func (f *fakeDaemon) close() {
	f.ln.Close()
	f.dropAll()
}

func (f *fakeDaemon) lastReq() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.reqs) == 0 {
		return nil
	}
	return f.reqs[len(f.reqs)-1]
}

func client(sock string) *Client { return &Client{Socket: sock, GOOS: "darwin"} }

func TestAsDaemonCommands(t *testing.T) {
	wid := 42
	f, sock := newFake(t, func(cmd string, args map[string]any) (any, *Error) {
		switch cmd {
		case "ping":
			return map[string]any{"pong": true}, nil
		case "appshot_monitor_start":
			return map[string]any{"started": true, "hotkey": args["hotkey"], "supported": true}, nil
		case "appshot_monitor_stop":
			return map[string]any{"stopped": true}, nil
		case "appshot_frontmost":
			return map[string]any{"found": true, "bundleIdentifier": "com.apple.Safari", "name": "Safari", "pid": 7,
				"windowId": wid, "windowTitle": "Docs", "windowFrame": map[string]any{"x": 10, "y": 20, "width": 800, "height": 600},
				"iconDataURL": "data:image/png;base64,AA==", "scaleFactor": 2}, nil
		case "appshot_capture":
			return map[string]any{"imagePath": "/tmp/x.jpg", "width": 800, "height": 600, "scaleFactor": 2, "axText": "hello",
				"app": map[string]any{"found": true, "bundleIdentifier": args["bundle"], "name": "Safari"}}, nil
		}
		return nil, &Error{Code: "invalid_arg", Message: "unknown cmd: " + cmd}
	})
	c := client(sock)
	defer c.Close()
	ctx := context.Background()

	if err := c.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	ms, err := c.MonitorStart(ctx, DoubleShift)
	if err != nil || !ms.Started || ms.Hotkey != DoubleShift || !ms.Supported {
		t.Fatalf("monitor start: %+v %v", ms, err)
	}
	if _, err := c.MonitorStart(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if a := f.lastReq()["args"].(map[string]any); a["hotkey"] != nil {
		t.Fatalf("disarm sends hotkey null, got %v", a["hotkey"])
	}
	if err := c.MonitorStop(ctx); err != nil {
		t.Fatal(err)
	}
	fm, err := c.Frontmost(ctx, "me.cyberkiller1999.astra.desk.native")
	if err != nil || !fm.Found || fm.BundleIdentifier != "com.apple.Safari" || fm.WindowID == nil || *fm.WindowID != 42 ||
		fm.WindowFrame == nil || fm.WindowFrame.Width != 800 || fm.ScaleFactor != 2 {
		t.Fatalf("frontmost: %+v %v", fm, err)
	}
	if a := f.lastReq()["args"].(map[string]any); a["exclude_bundle_id"] != "me.cyberkiller1999.astra.desk.native" {
		t.Fatalf("exclude: %v", a)
	}
	cap, err := c.Capture(ctx, CaptureArgs{Bundle: "com.apple.Safari", PID: 7, WindowID: &wid, OutDir: "/tmp/out"})
	if err != nil || cap.ImagePath != "/tmp/x.jpg" || cap.AXText != "hello" || cap.App.BundleIdentifier != "com.apple.Safari" {
		t.Fatalf("capture: %+v %v", cap, err)
	}
	a := f.lastReq()["args"].(map[string]any)
	if a["out_dir"] != "/tmp/out" || a["window_id"] != float64(42) || a["pid"] != float64(7) {
		t.Fatalf("capture args: %v", a)
	}
	_, err = c.Call(ctx, "bogus", nil, 0)
	if !IsCode(err, "invalid_arg") || !strings.Contains(err.Error(), "unknown cmd") {
		t.Fatalf("error reply: %v", err)
	}
}

func TestAsDaemonEventsAndDisconnect(t *testing.T) {
	f, sock := newFake(t, func(cmd string, args map[string]any) (any, *Error) {
		if cmd == "hang" {
			return "noreply", nil
		}
		return map[string]any{"started": true, "supported": true}, nil
	})
	c := client(sock)
	defer c.Close()
	mon := make(chan MonitorEvent, 4)
	upd := make(chan UpdateEvent, 4)
	disc := make(chan struct{}, 4)
	offM := c.OnMonitor(func(e MonitorEvent) { mon <- e })
	c.OnUpdate(func(e UpdateEvent) { upd <- e })
	c.OnDisconnect(func() { disc <- struct{}{} })
	if _, err := c.MonitorStart(context.Background(), DoubleCommand); err != nil {
		t.Fatal(err)
	}
	f.push("appshot.monitor", map[string]any{"type": "down", "hotkey": "DoubleCommand",
		"frontmost": map[string]any{"found": true, "bundleIdentifier": "com.apple.Notes", "pid": 9}})
	f.push("appshot.update", map[string]any{"type": "axText", "imagePath": "/a.jpg", "axText": "outline"})
	select {
	case e := <-mon:
		if e.Type != "down" || e.Frontmost == nil || e.Frontmost.BundleIdentifier != "com.apple.Notes" {
			t.Fatalf("monitor event: %+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no monitor event")
	}
	select {
	case e := <-upd:
		if e.ImagePath != "/a.jpg" || e.AXText != "outline" {
			t.Fatalf("update event: %+v", e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no update event")
	}
	offM()
	f.push("appshot.monitor", map[string]any{"type": "ready"})

	// A request in flight fails with helper_disconnected when the daemon
	// goes away, and the disconnect listeners run.
	errc := make(chan error, 1)
	go func() {
		_, err := c.Call(context.Background(), "hang", nil, 5*time.Second)
		errc <- err
	}()
	time.Sleep(200 * time.Millisecond)
	f.dropAll()
	select {
	case err := <-errc:
		if !IsCode(err, "helper_disconnected") {
			t.Fatalf("in-flight: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight call did not fail")
	}
	select {
	case <-disc:
	case <-time.After(3 * time.Second):
		t.Fatal("no disconnect callback")
	}
	select {
	case e := <-mon:
		t.Fatalf("unsubscribed listener got %+v", e)
	default:
	}
	// The next call reconnects.
	if _, err := c.MonitorStart(context.Background(), DoubleCommand); err != nil {
		t.Fatalf("reconnect: %v", err)
	}
}

func TestAsDaemonTimeoutAndUnsupported(t *testing.T) {
	_, sock := newFake(t, func(string, map[string]any) (any, *Error) { return "noreply", nil })
	c := client(sock)
	defer c.Close()
	_, err := c.Call(context.Background(), "ping", nil, 150*time.Millisecond)
	if !IsCode(err, "timeout") || !strings.Contains(err.Error(), "ping timed out after 150ms") {
		t.Fatalf("timeout: %v", err)
	}
	w := &Client{Socket: sock, GOOS: "windows"}
	if err := w.Ping(context.Background()); !IsCode(err, "unsupported_platform") {
		t.Fatalf("windows: %v", err)
	}
	missing := &Client{Socket: filepath.Join(os.TempDir(), "as-nope.sock"), GOOS: "darwin"}
	if err := missing.Ping(context.Background()); !IsCode(err, "helper_missing") {
		t.Fatalf("no helper: %v", err)
	}
	// macOS 12: the helper (built for 13) is never launched.
	saved := macOSMajor
	macOSMajor = func() int { return 12 }
	defer func() { macOSMajor = saved }()
	if err := missing.Ping(context.Background()); !IsCode(err, "unsupported_platform") || !strings.Contains(err.Error(), "macOS 13") {
		t.Fatalf("macOS 12: %v", err)
	}
}

func TestAsDaemonSpawn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the computer-use daemon is macOS-only; this spawns a shell script over a Unix socket path")
	}
	// A helper that is a shell script serving nothing: spawn happens,
	// then the connect poll gives up with helper_unreachable.
	dir, _ := os.MkdirTemp("", "asd")
	defer os.RemoveAll(dir)
	helper := filepath.Join(dir, "helper.sh")
	argsOut := filepath.Join(dir, "args")
	os.WriteFile(helper, []byte("#!/bin/sh\necho \"$@\" > "+argsOut+"\n"), 0o755)
	old := ConnectTimeout
	ConnectTimeout = 400 * time.Millisecond
	defer func() { ConnectTimeout = old }()
	c := &Client{Socket: filepath.Join(dir, "s.sock"), Helper: helper, GOOS: "darwin"}
	err := c.Ping(context.Background())
	if !IsCode(err, "helper_unreachable") {
		t.Fatalf("spawn: %v", err)
	}
	b, _ := os.ReadFile(argsOut)
	if got := strings.TrimSpace(string(b)); got != "daemon --socket "+c.Socket+" --idle-seconds 900" {
		t.Fatalf("spawn args: %q", got)
	}
}

func TestAsDaemonSocketPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the computer-use daemon is macOS-only; this spawns a shell script over a Unix socket path")
	}
	if got := SocketPath("/d", ""); got != "/d/computer-use.sock" {
		t.Fatal(got)
	}
	// sha1("/x/AlmaComputerUse")[:8], as defaultSocketPath computes it.
	got := SocketPath("/d", "/x/AlmaComputerUse")
	if got != "/d/computer-use-2ccb79ca.sock" {
		t.Fatal(got)
	}
	t.Setenv("ALMA_DATA_DIR", "/sandbox")
	if DataDir() != "/sandbox" {
		t.Fatal(DataDir())
	}
	dir, _ := os.MkdirTemp("", "asd")
	defer os.RemoveAll(dir)
	h := filepath.Join(dir, helperRel)
	os.MkdirAll(filepath.Dir(h), 0o755)
	os.WriteFile(h, []byte("x"), 0o755)
	t.Setenv("ALMA_RESOURCES_PATH", dir)
	if r := ResolveHelper(); !strings.HasSuffix(r, "AlmaComputerUse") {
		t.Fatalf("resolve: %q", r)
	}
}

// alma-releases#122: off macOS the computer-use folder is Alma's config
// dir, never ~/Library/Application Support in a Linux $HOME.
func TestDataDirPerPlatform(t *testing.T) {
	env := func(kv map[string]string) func(string) string {
		return func(k string) string { return kv[k] }
	}
	cases := []struct {
		goos string
		env  map[string]string
		want string
	}{
		{"darwin", map[string]string{"HOME": "/h"}, filepath.Join("/h", "Library", "Application Support", "astra-app")},
		{"linux", map[string]string{"HOME": "/h"}, filepath.Join("/h", ".config", "astra-app")},
		{"linux", map[string]string{"HOME": "/h", "XDG_CONFIG_HOME": "/x"}, filepath.Join("/x", "astra-app")},
		{"freebsd", map[string]string{"HOME": "/h"}, filepath.Join("/h", ".config", "astra-app")},
		{"windows", map[string]string{"HOME": "/h", "APPDATA": "/ad"}, filepath.Join("/ad", "astra-app")},
		{"linux", map[string]string{"HOME": "/h", "ALMA_DATA_DIR": "/d"}, "/d"},
	}
	for _, c := range cases {
		if got := dataDir(c.goos, env(c.env)); got != c.want {
			t.Errorf("%s %v: got %q, want %q", c.goos, c.env, got, c.want)
		}
	}
}
