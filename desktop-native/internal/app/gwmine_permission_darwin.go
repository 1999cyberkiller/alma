//go:build darwin

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// settingsWindowLocator.ts: System Settings' largest layer-0 window, from
// CGWindowList, in top-left global points. A compiled Swift helper (cached)
// answers in ~10ms; JXA through osascript is the fallback.

const gwmLocatorSwift = `
import AppKit
import CoreGraphics
import Foundation

func main() {
    let bundleID = "com.apple.systempreferences"
    let runners = NSRunningApplication.runningApplications(withBundleIdentifier: bundleID)
    guard let app = runners.first else {
        print("{\"ok\":false,\"reason\":\"not_running\"}")
        return
    }

    guard let rawList = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], .zero) as? [[String: Any]] else {
        print("{\"ok\":false,\"reason\":\"window_list_failed\"}")
        return
    }

    let pid = app.processIdentifier
    let candidates: [CGRect] = rawList.compactMap { info in
        guard let owner = info[kCGWindowOwnerPID as String] as? pid_t, owner == pid else { return nil }
        guard let layer = info[kCGWindowLayer as String] as? Int, layer == 0 else { return nil }
        guard let bounds = info[kCGWindowBounds as String] as? [String: CGFloat] else { return nil }
        let cg = CGRect(
            x: bounds["X"] ?? 0,
            y: bounds["Y"] ?? 0,
            width: bounds["Width"] ?? 0,
            height: bounds["Height"] ?? 0
        )
        guard cg.width > 320, cg.height > 240 else { return nil }
        return cg
    }

    guard let f = candidates.max(by: { $0.width * $0.height < $1.width * $1.height }) else {
        print("{\"ok\":false,\"reason\":\"no_settings_window\"}")
        return
    }

    let frontmost = (NSWorkspace.shared.frontmostApplication?.bundleIdentifier == bundleID)
    print("{\"ok\":true,\"frontmost\":" + (frontmost ? "true" : "false") +
          ",\"x\":" + String(format: "%.1f", f.minX) +
          ",\"y\":" + String(format: "%.1f", f.minY) +
          ",\"width\":" + String(format: "%.1f", f.width) +
          ",\"height\":" + String(format: "%.1f", f.height) + "}")
}

main()
`

const gwmLocatorJXA = `
ObjC.import('Cocoa');
function run() {
    const bundleID = 'com.apple.systempreferences';
    const apps = $.NSRunningApplication.runningApplicationsWithBundleIdentifier(bundleID);
    if (apps.count == 0) return JSON.stringify({ ok: false, reason: 'not_running' });
    const pid = apps.objectAtIndex(0).processIdentifier;
    const cfList = $.CGWindowListCopyWindowInfo(
        $.kCGWindowListOptionOnScreenOnly | $.kCGWindowListExcludeDesktopElements, 0);
    const arr = ObjC.deepUnwrap(ObjC.castRefToObject(cfList)) || [];
    let best = null;
    for (const w of arr) {
        if (w.kCGWindowOwnerPID !== pid) continue;
        if (w.kCGWindowLayer !== 0) continue;
        const b = w.kCGWindowBounds;
        if (!b || b.Width < 320 || b.Height < 240) continue;
        if (!best || b.Width * b.Height > best.Width * best.Height) best = b;
    }
    if (!best) return JSON.stringify({ ok: false, reason: 'no_settings_window' });
    const front = $.NSWorkspace.sharedWorkspace.frontmostApplication.bundleIdentifier.js === bundleID;
    return JSON.stringify({ ok: true, frontmost: front, x: best.X, y: best.Y, width: best.Width, height: best.Height });
}
`

var (
	gwmLocMu      sync.Mutex
	gwmLocBin     string
	gwmLocNoSwift bool
)

// gwmLocDir is the native app's own cache (not Electron's ~/.astra-app/cache).
func gwmLocDir() string {
	d, err := os.UserCacheDir()
	if err != nil {
		d = os.TempDir()
	}
	return filepath.Join(d, "astra-app-native", "settings-window-locator")
}

func gwmLocEnsureBinary() string {
	gwmLocMu.Lock()
	defer gwmLocMu.Unlock()
	if gwmLocNoSwift {
		return ""
	}
	if gwmLocBin != "" {
		if _, err := os.Stat(gwmLocBin); err == nil {
			return gwmLocBin
		}
	}
	dir := gwmLocDir()
	target := filepath.Join(dir, "locator")
	src := filepath.Join(dir, "locator.swift")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		gwmLocNoSwift = true
		return ""
	}
	_, binErr := os.Stat(target)
	old, _ := os.ReadFile(src)
	need := binErr != nil
	if string(old) != gwmLocatorSwift {
		_ = os.WriteFile(src, []byte(gwmLocatorSwift), 0o644)
		need = true
	}
	if need {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := exec.CommandContext(ctx, "/usr/bin/swiftc", "-O", "-o", target, src).Run(); err != nil {
			gwmLocNoSwift = true
			return ""
		}
	}
	gwmLocBin = target
	return target
}

// darwinHelperEnv drops Alma's LaunchServices bundle identifier so unbundled
// macOS helpers (osascript, swiftc probes, screencapture) do not check in under
// me.cyberkiller1999.astra.desk and flash extra Alma icons in the Dock.
func darwinHelperEnv(base []string) []string {
	if base == nil {
		base = os.Environ()
	}
	env := make([]string, 0, len(base))
	for _, kv := range base {
		if !strings.HasPrefix(kv, "__CFBundleIdentifier=") {
			env = append(env, kv)
		}
	}
	return env
}

func gwmLocRun(timeout time.Duration, name string, args ...string) ([]byte, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = darwinHelperEnv(nil)
	out, err := cmd.Output()
	return out, err == nil && ctx.Err() == nil
}

func gwmLocParse(out []byte) (mygo.Rectangle, bool) {
	var r struct {
		OK                  bool    `json:"ok"`
		X, Y, Width, Height float64 `json:"-"`
	}
	var raw map[string]any
	if json.Unmarshal(bytes.TrimSpace(out), &raw) != nil {
		return mygo.Rectangle{}, false
	}
	r.OK, _ = raw["ok"].(bool)
	if !r.OK {
		return mygo.Rectangle{}, false
	}
	num := func(k string) int { v, _ := raw[k].(float64); return int(v + 0.5) }
	return mygo.Rectangle{X: num("x"), Y: num("y"), Width: num("width"), Height: num("height")}, true
}

// gwmPermLocateOS is findSystemSettingsWindow(250).
func gwmPermLocateOS() (mygo.Rectangle, bool) {
	if bin := gwmLocEnsureBinary(); bin != "" {
		if out, ok := gwmLocRun(250*time.Millisecond, bin); ok {
			return gwmLocParse(out)
		}
	}
	jxa := filepath.Join(gwmLocDir(), "locator.jxa")
	if old, _ := os.ReadFile(jxa); string(old) != gwmLocatorJXA {
		_ = os.MkdirAll(filepath.Dir(jxa), 0o755)
		if os.WriteFile(jxa, []byte(gwmLocatorJXA), 0o644) != nil {
			return mygo.Rectangle{}, false
		}
	}
	out, ok := gwmLocRun(time.Second, "/usr/bin/osascript", "-l", "JavaScript", jxa)
	if !ok {
		return mygo.Rectangle{}, false
	}
	return gwmLocParse(out)
}

// gwmOwnBundlePath is resolveOwnBundlePath: .../Astra.app from the
// executable, or "" when not running from a bundle.
func gwmOwnBundlePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if strings.HasSuffix(app, ".app") {
		if _, err := os.Stat(app); err == nil {
			return app
		}
	}
	return ""
}

// gwmRevealOwnBundle is permission-overlay:reveal-in-finder.
func gwmRevealOwnBundle() bool {
	p := gwmOwnBundlePath()
	if p == "" {
		return false
	}
	return exec.Command("/usr/bin/open", "-R", p).Run() == nil
}
