package sidecar

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// X: DgdOahd58462: with port 24001 held by a server that did not answer,
// the app started its own, which moved up a port, and waited on 24001 for
// as long as the other lived: a spinner until a reboot.

// fa6StartBound is StartWith that must return within d.
func fa6StartBound(t *testing.T, d time.Duration, opts Options) *Server {
	t.Helper()
	type res struct {
		s   *Server
		err error
	}
	ch := make(chan res, 1)
	go func() {
		s, err := StartWith(context.Background(), opts)
		ch <- res{s, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatal(r.err)
		}
		t.Cleanup(r.s.Stop)
		return r.s
	case <-time.After(d):
		t.Fatalf("StartWith still waiting after %v", d)
		return nil
	}
}

// fa6Stray starts a fake server on port that this test's app did not
// start, as one left over would be.
func fa6Stray(t *testing.T, exe string, port int, env ...string) (*exec.Cmd, <-chan struct{}) {
	t.Helper()
	cmd := exec.Command(exe)
	cmd.Env = append(append(os.Environ(), "SIDECAR_FAKE_SERVER=1", "ALMA_PORT="+strconv.Itoa(port)), env...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { cmd.Wait(); close(done) }()
	t.Cleanup(func() { cmd.Process.Kill(); <-done })
	for i := 0; i < 100 && !fa6Held(port); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	return cmd, done
}

func fa6Bundle(t *testing.T, prefix string) {
	old := fa6BundlePrefix
	fa6BundlePrefix = func() string { return prefix }
	t.Cleanup(func() { fa6BundlePrefix = old })
}

func fa6Gone(done <-chan struct{}, d time.Duration) bool {
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

func fa6PidOf(t *testing.T, s *Server) string {
	t.Helper()
	return strings.TrimSpace(fa6Get(s.base(), "/fa6/pid"))
}

// A program that holds the port and never answers is left alone; the app's
// server starts on a free port and the app uses that one.
func TestFa6ClaimHungForeign(t *testing.T) {
	exe := fa6Fake(t)
	fa6Bundle(t, "") // not Alma's
	port := freePort(t)
	_, done := fa6Stray(t, exe, port, "SIDECAR_FAKE_HANG=1")
	s := fa6StartBound(t, 15*time.Second, Options{Port: port, Attach: true, Env: []string{"SIDECAR_FAKE_SERVER=1"}})
	if !s.Owned || s.Port == port || !Healthy(context.Background(), s.BaseURL) {
		t.Fatalf("server %+v", s)
	}
	if fa6Gone(done, 200*time.Millisecond) {
		t.Error("stopped a program that is not Alma's")
	}
}

// The same in-process: a listener the test itself holds (lsof names this
// process, which is never stopped).
func TestFa6ClaimHungSelf(t *testing.T) {
	fa6Fake(t)
	port := freePort(t)
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		var held []net.Conn
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			held = append(held, c)
		}
	}()
	s := fa6StartBound(t, 15*time.Second, Options{Port: port, Attach: true, Env: []string{"SIDECAR_FAKE_SERVER=1"}})
	if !s.Owned || s.Port == port || !Healthy(context.Background(), s.BaseURL) {
		t.Fatalf("server %+v", s)
	}
}

// A server that moves up a port by itself (its port taken after the app
// looked) is followed there.
func TestFa6FollowMovedServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no listener lookup on Windows: the app picks a free port first")
	}
	fa6Fake(t)
	port := freePort(t)
	s := fa6StartBound(t, 15*time.Second, Options{Port: port, Env: []string{"SIDECAR_FAKE_SERVER=1", "SIDECAR_FAKE_OFFSET=1"}})
	if s.Port != port+1 || s.BaseURL != "http://127.0.0.1:"+strconv.Itoa(port+1) || !Healthy(context.Background(), s.BaseURL) {
		t.Fatalf("server %+v, want port %d", s, port+1)
	}
}

// An older Alma's server left running (by an update, by a crash) is
// replaced, whether it answers or not, when it runs from this app's bundle
// and no running Alma started it: no pid file, or one whose app is gone,
// or whose app's pid another program has since.
func TestFa6ClaimLeftOver(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the job object ends it with the app")
	}
	exe := fa6Fake(t)
	fa6Bundle(t, filepath.Dir(exe)+string(filepath.Separator))
	sleeper := exec.Command("sleep", "60") // a live pid that is not an Alma
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { sleeper.Process.Kill(); sleeper.Wait() }()
	for _, tc := range []struct {
		name  string
		hang  bool
		owner int // 0: no pid file
	}{
		{"healthy, no pid file", false, 0},
		{"not answering, no pid file", true, 0},
		{"healthy, app gone", false, 999999},
		{"healthy, app pid reused", false, sleeper.Process.Pid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			port := freePort(t)
			var env []string
			if tc.hang {
				env = append(env, "SIDECAR_FAKE_HANG=1")
			}
			old, done := fa6Stray(t, exe, port, env...)
			if tc.owner != 0 {
				fa6WritePid(port, old.Process.Pid, exe, tc.owner)
			}
			start := time.Now()
			s := fa6StartBound(t, 20*time.Second, Options{Port: port, Attach: true, Env: []string{"SIDECAR_FAKE_SERVER=1"}})
			if !fa6Gone(done, 2*time.Second) {
				t.Fatal("the left-over server still runs")
			}
			if !s.Owned || s.Port != port || fa6PidOf(t, s) == strconv.Itoa(old.Process.Pid) || fa6PidOf(t, s) == "" {
				t.Fatalf("server %+v (old pid %d)", s, old.Process.Pid)
			}
			if p, _, _, ok := fa6PidEntry(port); !ok || strconv.Itoa(p) != fa6PidOf(t, s) {
				t.Fatalf("pid file names %d, server is %s", p, fa6PidOf(t, s))
			}
			t.Logf("replaced in %v", time.Since(start).Round(time.Millisecond))
		})
	}
}

// A pid file left by a run whose server is gone (a reboot, a kill) does not
// stand in the way, nor send a signal to whatever has that pid now.
func TestFa6ClaimStalePidFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no pid file on Windows")
	}
	exe := fa6Fake(t)
	fa6Bundle(t, filepath.Dir(exe)+string(filepath.Separator))
	other := exec.Command("sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	otherDone := make(chan struct{})
	go func() { other.Wait(); close(otherDone) }()
	defer func() { other.Process.Kill(); <-otherDone }()
	port := freePort(t)
	fa6WritePid(port, other.Process.Pid, exe, 999999) // its pid, now another program's
	s := fa6StartBound(t, 15*time.Second, Options{Port: port, Attach: true, Env: []string{"SIDECAR_FAKE_SERVER=1"}})
	if !s.Owned || s.Port != port || !Healthy(context.Background(), s.BaseURL) {
		t.Fatalf("server %+v", s)
	}
	if fa6Gone(otherDone, 200*time.Millisecond) {
		t.Error("signalled the program that has the stale pid")
	}
	if p, _, _, ok := fa6PidEntry(port); !ok || strconv.Itoa(p) != fa6PidOf(t, s) {
		t.Fatalf("pid file names %d, server is %s", p, fa6PidOf(t, s))
	}
}

// A server that is not Alma's own, or that a running Alma started, is
// attached to and left running.
func TestFa6ClaimAttaches(t *testing.T) {
	exe := fa6Fake(t)
	t.Run("not ours", func(t *testing.T) {
		fa6Bundle(t, "")
		port := freePort(t)
		other, done := fa6Stray(t, exe, port)
		s := fa6StartBound(t, 10*time.Second, Options{Port: port, Attach: true})
		if s.Owned || s.Port != port || fa6PidOf(t, s) != strconv.Itoa(other.Process.Pid) {
			t.Fatalf("server %+v", s)
		}
		if fa6Gone(done, 200*time.Millisecond) {
			t.Error("stopped a server that is not ours")
		}
	})
	t.Run("a running app's", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("no pid file on Windows")
		}
		fa6Bundle(t, filepath.Dir(exe)+string(filepath.Separator))
		port := freePort(t)
		other, done := fa6Stray(t, exe, port)
		fa6WritePid(port, other.Process.Pid, exe, os.Getpid())
		defer fa6RemovePid(port)
		s := fa6StartBound(t, 10*time.Second, Options{Port: port, Attach: true})
		if s.Owned || fa6PidOf(t, s) != strconv.Itoa(other.Process.Pid) {
			t.Fatalf("server %+v", s)
		}
		if fa6Gone(done, 200*time.Millisecond) {
			t.Error("stopped a running app's server")
		}
	})
}
