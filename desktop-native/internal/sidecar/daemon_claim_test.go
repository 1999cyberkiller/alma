package sidecar

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/daemon"
)

func stubFa6Daemon(t *testing.T, ctrl fa6DaemonController) {
	t.Helper()
	orig := fa6Daemon
	fa6Daemon = ctrl
	t.Cleanup(func() { fa6Daemon = orig })
}

// A healthy background daemon (daemon:true, same uid) running from our own
// bundle directory MUST be attached to (Owned=false, Daemon=true) instead of
// being terminated as an orphaned leftover server.
func TestFa6ClaimAttachesToDaemon(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no listener lookup on Windows")
	}
	exe := fa6Fake(t)
	fa6Bundle(t, filepath.Dir(exe)+string(filepath.Separator))
	stubFa6Daemon(t, fa6DaemonController{
		supported: func() bool { return true },
		status:    func() daemon.Info { return daemon.Info{Supported: true, Installed: true, Program: exe} },
		buildSpec: func(port int, appVersion, keychainService string) (daemon.Spec, error) {
			return daemon.Spec{
				Program: exe,
				Port:    port,
				Env:     map[string]string{"ALMA_VERSION": "0.4.2752"},
			}, nil
		},
		install: func(daemon.Spec) error {
			t.Fatal("should not reinstall an up-to-date daemon")
			return nil
		},
		restart:        func(context.Context) error { return nil },
		upgradeTimeout: 5 * time.Second,
		bootTimeout:    5 * time.Second,
	})

	port := freePort(t)
	dProc, dDone := fa6Stray(t, exe, port, "ALMA_DAEMON=1", "SIDECAR_FAKE_VERSION=0.4.2752", "SIDECAR_FAKE_EXEC="+exe)
	s := fa6StartBound(t, 10*time.Second, Options{
		Port:       port,
		Attach:     true,
		AppVersion: "0.4.2752",
		Env:        []string{"SIDECAR_FAKE_SERVER=1"},
	})
	if s.Owned || !s.Daemon || s.Port != port {
		t.Fatalf("expected attached daemon (Owned=false, Daemon=true), got %+v", s)
	}
	if fa6PidOf(t, s) != strconv.Itoa(dProc.Process.Pid) {
		t.Fatalf("attached pid = %s, want daemon pid %d", fa6PidOf(t, s), dProc.Process.Pid)
	}
	if fa6Gone(dDone, 250*time.Millisecond) {
		t.Fatal("fa6Claim terminated the running background daemon")
	}
}

// A non-daemon server under our bundle with no live owner MUST still be
// terminated and replaced, preserving PM-353 protection.
func TestFa6ClaimStillKillsNonDaemonOrphan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no listener lookup on Windows")
	}
	exe := fa6Fake(t)
	fa6Bundle(t, filepath.Dir(exe)+string(filepath.Separator))
	port := freePort(t)
	old, done := fa6Stray(t, exe, port, "SIDECAR_FAKE_VERSION=0.4.2752")

	s := fa6StartBound(t, 15*time.Second, Options{
		Port:   port,
		Attach: true,
		Env:    []string{"SIDECAR_FAKE_SERVER=1"},
	})
	if !fa6Gone(done, 2*time.Second) {
		t.Fatal("non-daemon orphan was not terminated")
	}
	if !s.Owned || s.Daemon || s.Port != port {
		t.Fatalf("expected newly owned non-daemon server, got %+v", s)
	}
	if fa6PidOf(t, s) == strconv.Itoa(old.Process.Pid) {
		t.Fatalf("still talking to old orphan pid %d", old.Process.Pid)
	}
}

// A daemon owned by another OS user (different uid) must NOT be attached to.
func TestFa6ClaimSkipsForeignUsersDaemon(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no uid on Windows")
	}
	exe := fa6Fake(t)
	fa6Bundle(t, "")
	port := freePort(t)
	otherUID := strconv.Itoa(os.Getuid() + 1)
	_, done := fa6Stray(t, exe, port, "ALMA_DAEMON=1", "SIDECAR_FAKE_UID="+otherUID)

	s := fa6StartBound(t, 15*time.Second, Options{
		Port:   port,
		Attach: true,
		Env:    []string{"SIDECAR_FAKE_SERVER=1"},
	})
	if !s.Owned || s.Daemon || s.Port == port {
		t.Fatalf("expected own server on a free port, got %+v (foreign port=%d)", s, port)
	}
	if fa6Gone(done, 200*time.Millisecond) {
		t.Fatal("stopped another user's daemon")
	}
}

// When desktop launches with a newer version than the running background daemon,
// fa6Claim upgrades the daemon unit/plist and restarts it cleanly before attaching.
func TestFa6ClaimUpgradesStaleDaemon(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no listener lookup on Windows")
	}
	exe := fa6Fake(t)
	fa6Bundle(t, filepath.Dir(exe)+string(filepath.Separator))
	port := freePort(t)

	oldProc, oldDone := fa6Stray(t, exe, port, "ALMA_DAEMON=1", "SIDECAR_FAKE_VERSION=0.4.2700", "SIDECAR_FAKE_EXEC=/old/Astra.app/alma-server")

	var installCalls atomic.Int32
	var newProc *exec.Cmd
	var newDone <-chan struct{}

	stubFa6Daemon(t, fa6DaemonController{
		supported: func() bool { return true },
		status: func() daemon.Info {
			return daemon.Info{
				Supported: true,
				Installed: true,
				Program:   "/old/Astra.app/alma-server",
				Port:      port,
			}
		},
		buildSpec: func(p int, appVersion, keychainService string) (daemon.Spec, error) {
			return daemon.Spec{
				Program: exe,
				Port:    p,
				Env:     map[string]string{"ALMA_VERSION": appVersion},
			}, nil
		},
		install: func(spec daemon.Spec) error {
			installCalls.Add(1)
			if spec.Program != exe {
				return fmt.Errorf("spec.Program = %q, want %q", spec.Program, exe)
			}
			// Simulate launchctl bootout + bootstrap into the new version.
			_ = oldProc.Process.Kill()
			<-oldDone
			WaitPortFree(port, 3*time.Second)
			newProc, newDone = fa6Stray(t, exe, port, "ALMA_DAEMON=1", "SIDECAR_FAKE_VERSION=0.4.2752", "SIDECAR_FAKE_EXEC="+exe)
			return nil
		},
		restart:        func(context.Context) error { return nil },
		upgradeTimeout: 10 * time.Second,
		bootTimeout:    5 * time.Second,
	})

	s := fa6StartBound(t, 15*time.Second, Options{
		Port:       port,
		Attach:     true,
		AppVersion: "0.4.2752",
		Env:        []string{"SIDECAR_FAKE_SERVER=1"},
	})
	if installCalls.Load() != 1 {
		t.Fatalf("installCalls = %d, want 1", installCalls.Load())
	}
	if s.Owned || !s.Daemon || s.Port != port {
		t.Fatalf("expected attached upgraded daemon, got %+v", s)
	}
	if newProc == nil || fa6PidOf(t, s) != strconv.Itoa(newProc.Process.Pid) {
		t.Fatalf("attached pid = %s, want upgraded pid %v", fa6PidOf(t, s), newProc)
	}
	if fa6Gone(newDone, 200*time.Millisecond) {
		t.Fatal("upgraded daemon exited unexpectedly")
	}
	h, ok := ProbeHealth(context.Background(), s.BaseURL)
	if !ok || !h.Daemon || h.Version != "0.4.2752" {
		t.Fatalf("health after upgrade = (%+v, %v)", h, ok)
	}
}

// Even if a stale desktop pid file points to a running daemon's PID,
// fa6ReapOrphan must remove the stale file without killing the daemon.
func TestFa6ReapOrphanSkipsDaemon(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no pid file on Windows")
	}
	exe := fa6Fake(t)
	port := freePort(t)
	dProc, dDone := fa6Stray(t, exe, port, "ALMA_DAEMON=1")
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	fa6WritePid(port, dProc.Process.Pid, exe, 999999)

	fa6ReapOrphan(context.Background(), base, port)
	if fa6Gone(dDone, 250*time.Millisecond) {
		t.Fatal("fa6ReapOrphan killed a running background daemon")
	}
	if _, err := os.Stat(fa6PidFile(port)); err == nil {
		t.Fatal("stale pid file should have been removed")
	}
}

func TestBuildDaemonSpecAndBundleVersion(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte("alma-server 0.4.2752\nnode v22.23.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := BundleVersion(dir); got != "0.4.2752" {
		t.Fatalf("BundleVersion(VERSION) = %q, want 0.4.2752", got)
	}

	// Fallback to lib/server.mjs header when VERSION is absent.
	dir2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir2, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir2, "lib", "server.mjs"), []byte("// alma-version: 0.4.2753\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := BundleVersion(dir2); got != "0.4.2753" {
		t.Fatalf("BundleVersion(server.mjs) = %q, want 0.4.2753", got)
	}

	// Non-bundled launch rejected.
	if _, err := buildDaemonSpecFromLaunch(&Launch{Name: "node", Bundled: false}, 24001, "", ""); !errors.Is(err, ErrDaemonNotBundled) {
		t.Fatalf("non-bundled err = %v, want ErrDaemonNotBundled", err)
	}

	// AppImage FUSE mount rejected.
	if _, err := buildDaemonSpecFromLaunch(&Launch{Name: "/tmp/.mount_Alma123/usr/bin/alma-server", Bundled: true}, 24001, "", ""); !errors.Is(err, ErrDaemonAppImage) {
		t.Fatalf("appimage err = %v, want ErrDaemonAppImage", err)
	}

	// Bundled Go launch builds full spec.
	spec, err := buildDaemonSpecFromLaunch(&Launch{
		Name:    filepath.Join(dir, "go", "alma-server"),
		Bundled: true,
		Env: []string{
			"ALMA_RESOURCES_PATH=" + filepath.Join(dir, "resources"),
			"ALMA_APP_PATH=" + dir,
			"ALMA_NODE_BIN=" + filepath.Join(dir, "runtime", "alma-server"),
			"ALMA_NODE_SERVER=" + filepath.Join(dir, "lib", "server.mjs"),
			"ALMA_NATIVE_BUNDLE=1",
		},
	}, 24001, "", "me.cyberkiller1999.astra.desk")
	if err != nil {
		t.Fatalf("buildDaemonSpecFromLaunch: %v", err)
	}
	if spec.Port != 24001 || spec.Env["ALMA_VERSION"] != "0.4.2752" || spec.Env["ALMA_KEYCHAIN_SERVICE"] != "me.cyberkiller1999.astra.desk" {
		t.Fatalf("unexpected spec: %+v", spec)
	}
	if !strings.Contains(spec.Env["PATH"], filepath.Join(dir, "runtime")) && runtime.GOOS != "windows" {
		// SanitizeEnv puts ALMA_NODE_BIN dir into PATH when rendered; check raw env too.
		senv := daemon.SanitizeEnv(spec, runtime.GOOS, "/Users/test")
		if !strings.Contains(senv["PATH"], filepath.Join(dir, "runtime")) {
			t.Fatalf("sanitized PATH missing runtime dir: %q", senv["PATH"])
		}
	}

	// parseBundleIdentifier reads Info.plist CFBundleIdentifier.
	plistPath := filepath.Join(dir, "Info.plist")
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>CFBundleName</key><string>Alma</string>
  <key>CFBundleIdentifier</key><string>me.cyberkiller1999.astra.desk</string>
</dict></plist>`
	if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := parseBundleIdentifier(plistPath); got != "me.cyberkiller1999.astra.desk" {
		t.Fatalf("parseBundleIdentifier = %q, want me.cyberkiller1999.astra.desk", got)
	}
}

// When the daemon is installed on port but currently stopped, fa6ClaimInfo
// refreshes & starts the installed daemon and attaches to it instead of
// spawning an app-owned sidecar.
func TestFa6StartInstalledDaemonRefreshesAndAttaches(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("background daemon is launchd/systemd only")
	}
	exe := fa6Fake(t)
	port := freePort(t)
	base := "http://127.0.0.1:" + strconv.Itoa(port)

	origHooks := fa6Daemon
	t.Cleanup(func() { fa6Daemon = origHooks })
	t.Setenv("ALMA_SERVER_CMD", "")

	var installCalls atomic.Int32
	fa6Daemon = fa6DaemonController{
		supported: func() bool { return true },
		status: func() daemon.Info {
			return daemon.Info{Supported: true, Installed: true, Running: false, Port: port}
		},
		buildSpec: func(p int, appVersion, _ string) (daemon.Spec, error) {
			return daemon.Spec{
				Program: exe,
				Port:    p,
				DataDir: t.TempDir(),
				Env:     map[string]string{"ALMA_VERSION": appVersion},
			}, nil
		},
		install: func(spec daemon.Spec) error {
			installCalls.Add(1)
			fa6Stray(t, exe, port, "ALMA_DAEMON=1", "SIDECAR_FAKE_VERSION="+spec.Env["ALMA_VERSION"])
			return nil
		},
		bootTimeout: 5 * time.Second,
	}

	attach, isDaemon := fa6ClaimInfo(context.Background(), base, port, Options{AppVersion: "0.4.2752"})
	if !attach || !isDaemon {
		t.Fatalf("fa6ClaimInfo = (%v, %v), want (true, true)", attach, isDaemon)
	}
	if installCalls.Load() != 1 {
		t.Fatalf("installCalls = %d, want 1", installCalls.Load())
	}
	h, ok := ProbeHealth(context.Background(), base)
	if !ok || !h.Daemon || h.Version != "0.4.2752" {
		t.Fatalf("health after start = (%+v, %v)", h, ok)
	}
}

// After an update the daemon restarts, and its restart can outlast
// upgradeTimeout (it waited on the keychain: bot@telestargate, 0.4.2950).
// The app waited 20 seconds, then started a server of its own on the next
// port with the same data folder — two servers, two leads.json in memory,
// two Telegram pollers. A daemon still on its way up is waited for.
func TestFa6ClaimWaitsForSlowUpgradedDaemon(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no listener lookup on Windows")
	}
	exe := fa6Fake(t)
	fa6Bundle(t, filepath.Dir(exe)+string(filepath.Separator))
	port := freePort(t)
	oldProc, oldDone := fa6Stray(t, exe, port, "ALMA_DAEMON=1", "SIDECAR_FAKE_VERSION=0.4.2949", "SIDECAR_FAKE_EXEC=/old/Astra.app/alma-server")

	var newPid atomic.Int64
	var newDone <-chan struct{}
	stubFa6Daemon(t, fa6DaemonController{
		supported: func() bool { return true },
		status: func() daemon.Info {
			pid := int(newPid.Load())
			return daemon.Info{Supported: true, Installed: true, Program: "/old/Astra.app/alma-server", Port: port, Running: pid > 0, PID: pid}
		},
		buildSpec: func(p int, appVersion, keychainService string) (daemon.Spec, error) {
			return daemon.Spec{Program: exe, Port: p, Env: map[string]string{"ALMA_VERSION": appVersion}}, nil
		},
		install: func(spec daemon.Spec) error {
			_ = oldProc.Process.Kill()
			<-oldDone
			WaitPortFree(port, 3*time.Second)
			var p *exec.Cmd
			p, newDone = fa6Stray(t, exe, port, "ALMA_DAEMON=1", "SIDECAR_FAKE_VERSION=0.4.2950", "SIDECAR_FAKE_EXEC="+exe, "SIDECAR_FAKE_HEALTHY_AFTER=4s")
			newPid.Store(int64(p.Process.Pid))
			return nil
		},
		restart:        func(context.Context) error { return nil },
		upgradeTimeout: 1 * time.Second,
		bootTimeout:    1 * time.Second,
		slowTimeout:    20 * time.Second,
	})
	oldPoll := fa6DaemonPoll
	fa6DaemonPoll = 200 * time.Millisecond
	t.Cleanup(func() { fa6DaemonPoll = oldPoll })

	s := fa6StartBound(t, 25*time.Second, Options{
		Port:       port,
		Attach:     true,
		AppVersion: "0.4.2950",
		Env:        []string{"SIDECAR_FAKE_SERVER=1"},
	})
	if s.Owned || !s.Daemon || s.Port != port {
		t.Fatalf("expected the upgraded daemon attached on %d, got %+v (a second server on the same data folder)", port, s)
	}
	if got := fa6PidOf(t, s); got != strconv.FormatInt(newPid.Load(), 10) {
		t.Fatalf("attached pid = %s, want the daemon's %d", got, newPid.Load())
	}
	if fa6Held(port + 1) {
		t.Fatalf("something listens on %d too", port+1)
	}
	if fa6Gone(newDone, 200*time.Millisecond) {
		t.Fatal("the daemon exited")
	}
}

// A daemon that is there but never answers within slowTimeout is still
// this data folder's server: attached to, never doubled.
func TestFa6ClaimAttachesToStuckDaemonRatherThanDoubling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no listener lookup on Windows")
	}
	exe := fa6Fake(t)
	fa6Bundle(t, filepath.Dir(exe)+string(filepath.Separator))
	port := freePort(t)
	oldProc, oldDone := fa6Stray(t, exe, port, "ALMA_DAEMON=1", "SIDECAR_FAKE_VERSION=0.4.2949", "SIDECAR_FAKE_EXEC=/old/Astra.app/alma-server")
	var newPid atomic.Int64
	stubFa6Daemon(t, fa6DaemonController{
		supported: func() bool { return true },
		status: func() daemon.Info {
			pid := int(newPid.Load())
			return daemon.Info{Supported: true, Installed: true, Program: "/old/Astra.app/alma-server", Port: port, Running: pid > 0, PID: pid}
		},
		buildSpec: func(p int, appVersion, keychainService string) (daemon.Spec, error) {
			return daemon.Spec{Program: exe, Port: p, Env: map[string]string{"ALMA_VERSION": appVersion}}, nil
		},
		install: func(spec daemon.Spec) error {
			_ = oldProc.Process.Kill()
			<-oldDone
			WaitPortFree(port, 3*time.Second)
			p, _ := fa6Stray(t, exe, port, "ALMA_DAEMON=1", "SIDECAR_FAKE_VERSION=0.4.2950", "SIDECAR_FAKE_HEALTHY_AFTER=1h")
			newPid.Store(int64(p.Process.Pid))
			return nil
		},
		restart:        func(context.Context) error { return nil },
		upgradeTimeout: 500 * time.Millisecond,
		bootTimeout:    500 * time.Millisecond,
		slowTimeout:    2 * time.Second,
	})
	oldPoll := fa6DaemonPoll
	fa6DaemonPoll = 200 * time.Millisecond
	t.Cleanup(func() { fa6DaemonPoll = oldPoll })

	s := fa6StartBound(t, 15*time.Second, Options{Port: port, Attach: true, AppVersion: "0.4.2950", Env: []string{"SIDECAR_FAKE_SERVER=1"}})
	if s.Owned || !s.Daemon || s.Port != port {
		t.Fatalf("expected to attach to the daemon on %d, got %+v", port, s)
	}
}

// A daemon that went away after the update leaves the app to start its own.
func TestFa6ClaimStartsOwnWhenUpgradedDaemonIsGone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no listener lookup on Windows")
	}
	exe := fa6Fake(t)
	fa6Bundle(t, filepath.Dir(exe)+string(filepath.Separator))
	port := freePort(t)
	oldProc, oldDone := fa6Stray(t, exe, port, "ALMA_DAEMON=1", "SIDECAR_FAKE_VERSION=0.4.2949", "SIDECAR_FAKE_EXEC=/old/Astra.app/alma-server")
	stubFa6Daemon(t, fa6DaemonController{
		supported: func() bool { return true },
		status: func() daemon.Info {
			return daemon.Info{Supported: true, Installed: true, Program: "/old/Astra.app/alma-server", Port: port}
		},
		buildSpec: func(p int, appVersion, keychainService string) (daemon.Spec, error) {
			return daemon.Spec{Program: exe, Port: p, Env: map[string]string{"ALMA_VERSION": appVersion}}, nil
		},
		install: func(spec daemon.Spec) error {
			_ = oldProc.Process.Kill()
			<-oldDone
			return nil // and it never comes back
		},
		restart:        func(context.Context) error { return nil },
		upgradeTimeout: 500 * time.Millisecond,
		bootTimeout:    500 * time.Millisecond,
		slowTimeout:    5 * time.Second,
	})
	s := fa6StartBound(t, 15*time.Second, Options{Port: port, Attach: true, AppVersion: "0.4.2950", Env: []string{"SIDECAR_FAKE_SERVER=1"}})
	if !s.Owned || s.Daemon {
		t.Fatalf("expected a server of the app's own, got %+v", s)
	}
}
