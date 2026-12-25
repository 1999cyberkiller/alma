//go:build !windows

package sidecar

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func fa6HideConsole(*exec.Cmd) {}

func fa6Contain(pid int) uintptr  { return 0 }
func fa6TerminateJob(job uintptr) {}
func fa6CloseJob(job uintptr)     {}

// fa6PidFile records the server this app started on port:
// "<pid>\n<name>\n<app pid>".
func fa6PidFile(port int) string {
	dir := DataDir()
	if dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(d, "astra-app")
	}
	return filepath.Join(dir, fmt.Sprintf("native-server-%d.pid", port))
}

func fa6WritePid(port, pid int, name string, owner int) {
	f := fa6PidFile(port)
	if f == "" || os.MkdirAll(filepath.Dir(f), 0o700) != nil {
		return
	}
	_ = os.WriteFile(f, []byte(strconv.Itoa(pid)+"\n"+name+"\n"+strconv.Itoa(owner)+"\n"), 0o600)
}

func fa6RemovePid(port int) {
	if f := fa6PidFile(port); f != "" {
		_ = os.Remove(f)
	}
}

// fa6ReapOrphan stops the server a crashed app left on port: the pid file
// names a live process that still runs the program it started.
func fa6ReapOrphan(ctx context.Context, base string, port int) {
	f := fa6PidFile(port)
	if f == "" {
		return
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) >= 3 {
		// The app that started it still runs (this one, or another
		// instance): it is not an orphan.
		if owner, err := strconv.Atoi(lines[2]); err == nil && owner > 1 && syscall.Kill(owner, 0) == nil {
			return
		}
	}
	defer os.Remove(f)
	pid, err := strconv.Atoi(lines[0])
	if err != nil || pid <= 1 || len(lines) < 2 || syscall.Kill(pid, 0) != nil {
		return
	}
	out, err := exec.Command("ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	if err != nil || !strings.Contains(string(out), lines[1]) {
		return // the pid is someone else's now
	}
	if strings.Contains(string(out), "--daemon") {
		return // managed background daemon: never reap as an orphan
	}
	if h, ok := ProbeHealth(ctx, base); ok && h.Daemon && !h.isForeignUser() && fa6ListenerPid(port) == pid {
		return // running background daemon answering on this port
	}
	log.Printf("alma-server %d was left by an earlier run: stopping it", pid)
	_ = syscall.Kill(pid, syscall.SIGTERM)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && syscall.Kill(pid, 0) == nil {
		time.Sleep(100 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		time.Sleep(200 * time.Millisecond)
	}
	for i := 0; i < 20 && Healthy(ctx, base); i++ {
		time.Sleep(100 * time.Millisecond)
	}
}

func fa6InJob(pid int) bool { return false }
