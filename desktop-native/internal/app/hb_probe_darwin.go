//go:build darwin

package app

// The macOS half of the Hummingbird probe (focusedWindowProbe.ts): the
// Swift helper is embedded, written next to its binary on first use and
// compiled with /usr/bin/swiftc -O, then spawned per request (Electron also
// keeps a long-lived `probe daemon`; that only saves a spawn).

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/egoist/mygo/ui"
)

//go:embed hb_probe.swift
var hbProbeSource []byte

const hbSupported = true

var (
	hbBinMu   sync.Mutex
	hbBinPath string
)

// hbProbeDir is beside Electron's ~/.astra-app/cache/focused-window-probe, not
// in it, so the two apps never rewrite each other's source and recompile.
func hbProbeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".astra-app", "cache", "focused-window-probe-native")
}

// hbEnsureBinary is ensureProbeBinary: compile when the binary is missing
// or the embedded source changed. "" when swiftc is unavailable or fails.
func hbEnsureBinary() string {
	hbBinMu.Lock()
	defer hbBinMu.Unlock()
	if hbBinPath != "" {
		if _, err := os.Stat(hbBinPath); err == nil {
			return hbBinPath
		}
	}
	dir := hbProbeDir()
	if dir == "" {
		return ""
	}
	target := filepath.Join(dir, "probe")
	src := filepath.Join(dir, "probe.swift")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	_, err := os.Stat(target)
	needs := err != nil
	if old, err := os.ReadFile(src); err != nil || !bytes.Equal(old, hbProbeSource) {
		if os.WriteFile(src, hbProbeSource, 0o644) != nil {
			return ""
		}
		needs = true
	}
	if needs {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "/usr/bin/swiftc", "-O", "-o", target, src).CombinedOutput(); err != nil {
			hbLog("swiftc failed: " + err.Error() + ": " + string(out))
			_ = os.Remove(target)
			return ""
		}
	}
	hbBinPath = target
	return target
}

func hbAXGrantedOS() bool { return permAccessibilityGranted() }

// hbWarm is warmProbeBinary (at startup, fire-and-forget).
func hbWarm() { go hbEnsureBinary() }

// hbRun is spawnWithTimeout: stdout when the command exited 0 in time.
func hbRun(timeout time.Duration, name string, args ...string) ([]byte, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = darwinHelperEnv(nil)
	out, err := cmd.Output()
	if err != nil || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, false
	}
	return out, true
}

// hbFrontAppOS is getFrontAppContext({timeoutMs}).
func hbFrontAppOS(timeoutMs int) *hbFrontApp {
	start := time.Now()
	remaining := func() time.Duration {
		return time.Duration(max(20, int64(timeoutMs)-time.Since(start).Milliseconds())) * time.Millisecond
	}
	denied := !permAccessibilityGranted()
	empty := func(bundle *string, u *string) *hbFrontApp {
		return &hbFrontApp{BundleID: bundle, URL: u, PermissionDenied: denied, DurationMs: time.Since(start).Milliseconds()}
	}
	bin := hbEnsureBinary()
	if bin == "" {
		return empty(nil, nil)
	}
	var f *hbFrontApp
	if out, ok := hbRun(remaining(), bin, "front"); ok {
		f = hbParseFront(out)
	}
	var u *string
	if f != nil && f.BundleID != nil {
		if script := hbBrowserURLScript(*f.BundleID); script != "" {
			if out, ok := hbRun(min(200*time.Millisecond, remaining()), "/usr/bin/osascript", "-e", script); ok {
				u = hbParseBrowserURL(string(out))
			}
		}
	}
	if f == nil {
		return empty(nil, nil)
	}
	f.URL = u
	f.PermissionDenied = denied
	f.DurationMs = time.Since(start).Milliseconds()
	return f
}

// hbTraverseOS is traverseApp(pid, {timeoutMs, maxChars, bundleId, url}).
func hbTraverseOS(pid int, bundleID, pageURL string) *hbTraversal {
	if pid <= 0 {
		return nil
	}
	start := time.Now()
	bin := hbEnsureBinary()
	if bin == "" {
		return nil
	}
	timeout := hbTraverseTimeoutMs * time.Millisecond
	done := func(t *hbTraversal) *hbTraversal {
		t.DurationMs = time.Since(start).Milliseconds()
		return t
	}
	if parse := hbPickParser(bundleID, pageURL); parse != nil {
		if out, ok := hbRun(timeout, bin, "traverse-tree", strconv.Itoa(pid)); ok {
			if t := hbParseTree(out, pid, hbMaxChars, parse); t != nil {
				return done(t)
			}
		}
	}
	out, ok := hbRun(timeout, bin, "traverse", strconv.Itoa(pid))
	if !ok {
		return done(hbEmptyTraversal(pid))
	}
	return done(hbParseTraverse(out, pid, hbMaxChars))
}

// ---- app icons: app.getFileIcon(appPath, {size:'normal'}) ----

var hbIconCache = struct {
	sync.Mutex
	keys []string
	m    map[string]ui.ImageSource
}{m: map[string]ui.ImageSource{}}

const hbIconCacheMax = 32

// hbAppIconOS is NSWorkspace's icon for appPath as a 64px PNG (32pt @2x),
// LRU-cached like APP_ICON_CACHE.
func hbAppIconOS(appPath string) ui.ImageSource {
	if appPath == "" {
		return nil
	}
	hbIconCache.Lock()
	if v, ok := hbIconCache.m[appPath]; ok {
		hbIconCache.Unlock()
		return v
	}
	hbIconCache.Unlock()
	png := hbIconPNG(appPath, 64)
	if len(png) == 0 {
		return nil
	}
	img, err := ui.DecodeImage(png)
	if err != nil || img == nil {
		return nil
	}
	hbIconCache.Lock()
	defer hbIconCache.Unlock()
	if len(hbIconCache.keys) >= hbIconCacheMax {
		delete(hbIconCache.m, hbIconCache.keys[0])
		hbIconCache.keys = hbIconCache.keys[1:]
	}
	hbIconCache.keys = append(hbIconCache.keys, appPath)
	hbIconCache.m[appPath] = img
	return img
}

type hbNSRect struct{ X, Y, W, H float64 }

func hbIconPNG(appPath string, px float64) []byte { return nsIconPNG(appPath, false, px) }

var nsAppKitOnce sync.Once

// nsIconPNG is the icon Finder shows for the file at path, or, with
// byType, for a file of that extension, as a px-square PNG.
func nsIconPNG(path string, byType bool, px float64) []byte {
	nsAppKitOnce.Do(func() {
		// The app has AppKit already; a process without a window (a test)
		// would find no NSWorkspace.
		_, _ = purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_GLOBAL|purego.RTLD_LAZY)
	})
	sel := objc.RegisterName
	// The pool belongs to this OS thread; keep the goroutine on it (see cvPool).
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(sel("new"))
	defer pool.Send(sel("drain"))
	ws := objc.ID(objc.GetClass("NSWorkspace")).Send(sel("sharedWorkspace"))
	b := append([]byte(path), 0)
	ns := objc.ID(objc.GetClass("NSString")).Send(sel("stringWithUTF8String:"), &b[0])
	var img objc.ID
	if byType {
		img = ws.Send(sel("iconForFileType:"), ns)
	} else {
		img = ws.Send(sel("iconForFile:"), ns)
	}
	if img == 0 {
		return nil
	}
	r := hbNSRect{0, 0, px, px}
	cg := objc.Send[uintptr](img, sel("CGImageForProposedRect:context:hints:"), unsafe.Pointer(&r), objc.ID(0), objc.ID(0))
	if cg == 0 {
		return nil
	}
	rep := objc.ID(objc.GetClass("NSBitmapImageRep")).Send(sel("alloc")).Send(sel("initWithCGImage:"), cg)
	if rep == 0 {
		return nil
	}
	defer rep.Send(sel("release"))
	props := objc.ID(objc.GetClass("NSDictionary")).Send(sel("dictionary"))
	data := rep.Send(sel("representationUsingType:properties:"), uint64(4), props) // NSBitmapImageFileTypePNG
	if data == 0 {
		return nil
	}
	n := objc.Send[uint64](data, sel("length"))
	p := objc.Send[unsafe.Pointer](data, sel("bytes"))
	if n == 0 || p == nil {
		return nil
	}
	return bytes.Clone(unsafe.Slice((*byte)(p), n))
}
