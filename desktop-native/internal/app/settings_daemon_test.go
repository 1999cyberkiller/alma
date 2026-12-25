package app

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/daemon"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/sidecar"
)

func stubDaemonOps(t *testing.T, ops daemonController) {
	t.Helper()
	orig := daemonOps
	daemonOps = ops
	t.Cleanup(func() { daemonOps = orig })
}

func harnessPort(t *testing.T, base string) int {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil {
		t.Fatalf("parse %q: %v", base, err)
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil || p <= 0 {
		t.Fatalf("no ephemeral port in %q", base)
	}
	return p
}

func TestSettingsDaemonSearchAndRow(t *testing.T) {
	stubDaemonOps(t, daemonController{
		supported:   func() bool { return true },
		managerName: func() string { return "launchd" },
		status: func() daemon.Info {
			return daemon.Info{Supported: true, Platform: "launchd", Installed: true, Running: true}
		},
		checkAvailable: func() error { return nil },
	})

	sAdvOpen = map[string]bool{}
	t.Cleanup(func() { sAdvOpen = map[string]bool{} })
	sh := newSettingsHarness(t, "general", 2400)
	t.Cleanup(sh.a.Close)
	sh.frames(25)

	if !sh.tt.HasText("Background daemon") {
		t.Fatalf("Background daemon row not drawn: %q", sh.tt.Texts())
	}
	if !sh.tt.HasText("Running via launchd") {
		t.Fatalf("Running badge not drawn: %q", sh.tt.Texts())
	}

	for _, tc := range []struct{ lang, query string }{
		{"en", "background daemon launchd"},
		{"zh", "后台常驻"},
	} {
		i18n.SetLanguage(tc.lang)
		sAdvOpen = map[string]bool{}
		var hit *settingsHit
		for _, h := range sh.a.settingsSearch(tc.query) {
			if h.tab == "general" && h.anchor == "settings-general-daemon" {
				h := h
				hit = &h
				break
			}
		}
		if hit == nil {
			t.Fatalf("lang=%s query=%q: no settings hit for settings-general-daemon", tc.lang, tc.query)
		}
		sh.a.settingsJump(*hit)
		sh.frames(5)
		if a2Anc.id != "settings-general-daemon" || a2Anc.reveal {
			t.Fatalf("lang=%s: row not reached (id=%q reveal=%v)", tc.lang, a2Anc.id, a2Anc.reveal)
		}
		if sAdvOpen["general"] {
			t.Fatalf("lang=%s: jump unexpectedly opened Advanced", tc.lang)
		}
		sh.frames(300)
	}
}

func TestSettingsDaemonToggleOnAndOffHandoff(t *testing.T) {
	var installed atomic.Bool
	var running atomic.Bool
	var keyEnsured, wroteCfg, installCalls, uninstallCalls, startOwnedCalls atomic.Int32

	sh := newSettingsHarness(t, "general", 2400)
	t.Cleanup(sh.a.Close)
	base := sh.a.client.Base
	port := harnessPort(t, base)

	stubDaemonOps(t, daemonController{
		supported:   func() bool { return true },
		managerName: func() string { return "launchd" },
		status: func() daemon.Info {
			return daemon.Info{
				Supported: true,
				Platform:  "launchd",
				Installed: installed.Load(),
				Running:   running.Load(),
			}
		},
		checkAvailable: func() error { return nil },
		ensureSafeStorageKey: func() []string {
			keyEnsured.Add(1)
			return []string{"ALMA_SAFE_STORAGE_KEY=mock"}
		},
		appVersion:      func() string { return "0.4.2752" },
		keychainService: func() string { return "me.cyberkiller1999.astra.desk" },
		buildSpec: func(p int, appVersion, keychainService string) (daemon.Spec, error) {
			return daemon.Spec{
				Program: "/Applications/Astra.app/Contents/Resources/alma-server/go/alma-server",
				Port:    p,
				DataDir: "/Users/test/Library/Application Support/astra-app",
				Env: map[string]string{
					"ALMA_VERSION":          appVersion,
					"ALMA_KEYCHAIN_SERVICE": keychainService,
				},
			}, nil
		},
		writeConfig: func(spec daemon.Spec) (string, error) {
			wroteCfg.Add(1)
			return "/tmp/test.plist", nil
		},
		install: func(spec daemon.Spec) error {
			installCalls.Add(1)
			installed.Store(true)
			running.Store(true)
			return nil
		},
		uninstall: func() error {
			uninstallCalls.Add(1)
			installed.Store(false)
			running.Store(false)
			return nil
		},
		waitPortFree: func(p int, d time.Duration) bool { return true },
		waitDaemonHealthy: func(ctx context.Context, b, wantVersion string) (sidecar.HealthInfo, bool) {
			return sidecar.HealthInfo{Status: "ok", Daemon: true, Version: "0.4.2752"}, true
		},
		startOwned: func(ctx context.Context, p int, onSpawn func(*sidecar.Server)) (*sidecar.Server, error) {
			startOwnedCalls.Add(1)
			s := &sidecar.Server{BaseURL: base, Port: p, Owned: true, Daemon: false}
			if onSpawn != nil {
				onSpawn(s)
			}
			return s, nil
		},
		handoffTimeout: 2 * time.Second,
	})

	var holder atomic.Pointer[sidecar.Server]
	holder.Store(&sidecar.Server{BaseURL: base, Port: port, Owned: true, Daemon: false})
	sh.a.SetSidecarHolder(&holder)
	sh.frames(25)

	// Toggle ON: switches from owned sidecar to managed daemon.
	sh.clickSwitch(t, "Background daemon")
	for i := 0; i < 200; i++ {
		sh.frames(1)
		snap := sh.a.daemonState().snapshot()
		if !snap.busy && snap.info.Installed {
			break
		}
	}
	if keyEnsured.Load() != 1 || wroteCfg.Load() != 1 || installCalls.Load() != 1 {
		t.Fatalf("enable counts: key=%d cfg=%d install=%d", keyEnsured.Load(), wroteCfg.Load(), installCalls.Load())
	}
	cur := holder.Load()
	if cur == nil || cur.Owned || !cur.Daemon {
		t.Fatalf("after enable, holder = %+v, want Owned=false Daemon=true", cur)
	}
	if !sh.tt.HasText("Running via launchd") {
		t.Fatalf("expected Running via launchd badge, got %q", sh.tt.Texts())
	}

	// Toggle OFF: uninstalls daemon and restarts app-owned sidecar.
	sh.clickSwitch(t, "Background daemon")
	for i := 0; i < 200; i++ {
		sh.frames(1)
		snap := sh.a.daemonState().snapshot()
		if !snap.busy && !snap.info.Installed {
			break
		}
	}
	if uninstallCalls.Load() != 1 || startOwnedCalls.Load() != 1 {
		t.Fatalf("disable counts: uninstall=%d startOwned=%d", uninstallCalls.Load(), startOwnedCalls.Load())
	}
	cur = holder.Load()
	if cur == nil || !cur.Owned || cur.Daemon {
		t.Fatalf("after disable, holder = %+v, want Owned=true Daemon=false", cur)
	}
}

func TestSettingsDaemonEnableRollbackOnFailure(t *testing.T) {
	var uninstallCalls, startOwnedCalls atomic.Int32

	sh := newSettingsHarness(t, "general", 2400)
	t.Cleanup(sh.a.Close)
	base := sh.a.client.Base
	port := harnessPort(t, base)

	stubDaemonOps(t, daemonController{
		supported:            func() bool { return true },
		managerName:          func() string { return "launchd" },
		status:               func() daemon.Info { return daemon.Info{Supported: true, Platform: "launchd"} },
		checkAvailable:       func() error { return nil },
		ensureSafeStorageKey: func() []string { return nil },
		appVersion:           func() string { return "0.4.2752" },
		keychainService:      func() string { return "me.cyberkiller1999.astra.desk" },
		buildSpec: func(p int, appVersion, keychainService string) (daemon.Spec, error) {
			return daemon.Spec{Program: "/Applications/Astra.app/alma-server", Port: p}, nil
		},
		writeConfig: func(spec daemon.Spec) (string, error) { return "/tmp/test.plist", nil },
		install: func(spec daemon.Spec) error {
			return errors.New("launchctl bootstrap failed")
		},
		uninstall: func() error {
			uninstallCalls.Add(1)
			return nil
		},
		waitPortFree: func(p int, d time.Duration) bool { return true },
		waitDaemonHealthy: func(ctx context.Context, b, wantVersion string) (sidecar.HealthInfo, bool) {
			return sidecar.HealthInfo{}, false
		},
		startOwned: func(ctx context.Context, p int, onSpawn func(*sidecar.Server)) (*sidecar.Server, error) {
			startOwnedCalls.Add(1)
			s := &sidecar.Server{BaseURL: base, Port: p, Owned: true}
			if onSpawn != nil {
				onSpawn(s)
			}
			return s, nil
		},
		handoffTimeout: time.Second,
	})

	var holder atomic.Pointer[sidecar.Server]
	holder.Store(&sidecar.Server{BaseURL: base, Port: port, Owned: true})
	sh.a.SetSidecarHolder(&holder)
	sh.frames(25)

	sh.clickSwitch(t, "Background daemon")
	for i := 0; i < 200; i++ {
		sh.frames(1)
		snap := sh.a.daemonState().snapshot()
		if !snap.busy && snap.errMsg != "" {
			break
		}
	}
	snap := sh.a.daemonState().snapshot()
	if snap.errMsg == "" {
		t.Fatal("expected error message after failed install")
	}
	if uninstallCalls.Load() != 1 || startOwnedCalls.Load() != 1 {
		t.Fatalf("expected rollback uninstall=1 startOwned=1, got uninstall=%d startOwned=%d",
			uninstallCalls.Load(), startOwnedCalls.Load())
	}
	if cur := holder.Load(); cur == nil || !cur.Owned {
		t.Fatalf("after rollback, holder = %+v, want Owned=true", cur)
	}
}

func TestSettingsDaemonUnavailableInDevMode(t *testing.T) {
	stubDaemonOps(t, daemonController{
		supported:      func() bool { return true },
		managerName:    func() string { return "launchd" },
		status:         func() daemon.Info { return daemon.Info{Supported: true, Platform: "launchd"} },
		checkAvailable: func() error { return sidecar.ErrDaemonNotBundled },
	})

	sh := newSettingsHarness(t, "general", 2400)
	t.Cleanup(sh.a.Close)
	sh.frames(25)
	if !sh.tt.HasText("Unavailable") {
		t.Fatalf("expected Unavailable badge in dev mode, got %q", sh.tt.Texts())
	}
}
