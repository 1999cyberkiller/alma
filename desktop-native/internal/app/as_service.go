package app

import (
	"context"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/asdaemon"
)

// Appshots: electron/services/appshotService.ts with the parts of
// useAppshotShortcut.ts that route a capture. A double tap of a bare
// modifier, caught by the AlmaComputerUse daemon's CGEventTap, captures
// the frontmost window; the shutter plays, the shot flies into the
// composer (gwmPlayAppshotFly) and lands there as an image chip badged
// with the source app's icon (as_composer.go). macOS only: elsewhere the
// service reports supported=false and Settings shows the notice.

// asFlyMs is the overlay's duration; the chip lands at 65% of it.
const asFlyMs = 1100

// asError is AppshotState.error.
type asError struct{ code, message string }

// asService is the AppshotService singleton, one per App.
type asService struct {
	mu sync.Mutex

	resolved bool
	helper   string // the AlmaComputerUse binary; "" = not found
	cl       *asdaemon.Client
	dataDir  string // the backend's userData (socket, appshots/, the WAV)

	hotkey string // configuredHotkey; "" = none
	off    func()
	err    *asError

	capturing atomic.Bool
	rearm     atomic.Bool
	restored  bool // startup restore ran

	// UI-thread state.
	form    ui.Rect // the composer form's bounds (the drop target)
	formKey string  // which composer drew it
	formSeq uint64  // bumps per composer frame
	focus   bool    // focus the textarea on the next composer frame
	ctxs    map[string]*asCtx
}

func (a *App) asSvc() *asService {
	if a.as == nil {
		a.as = &asService{}
	}
	return a.as
}

// asResolve finds the helper once: the server's own (so both meet at one
// daemon), else the bundle's or the repo's dev build.
func (a *App) asResolve() {
	s := a.asSvc()
	s.mu.Lock()
	done := s.resolved
	s.mu.Unlock()
	if done {
		return
	}
	helper := ""
	if runtime.GOOS == "darwin" {
		if cl := a.client; cl != nil {
			ctx, cancel := context.WithTimeout(a.ctx, 3*time.Second)
			if st, err := cl.CUStatus(ctx); err == nil && st.HelperPath != nil {
				if fi, err := os.Stat(*st.HelperPath); err == nil && !fi.IsDir() {
					helper = *st.HelperPath
				}
			}
			cancel()
		}
		if helper == "" {
			helper = asdaemon.ResolveHelper()
		}
	}
	dir := asdaemon.DataDir()
	s.mu.Lock()
	if !s.resolved {
		s.resolved = true
		s.helper = helper
		s.dataDir = dir
		s.cl = &asdaemon.Client{Socket: asdaemon.SocketPath(dir, helper), Helper: helper}
	}
	s.mu.Unlock()
}

// supported is isSupported: macOS and the helper exists.
func (s *asService) supported() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return runtime.GOOS == "darwin" && s.helper != "" && s.cl != nil
}

// asSnapshot is getState for the Settings page.
type asSnapshot struct {
	supported bool
	hotkey    string
	active    bool
	err       *asError
}

func (s *asService) state() asSnapshot {
	sup := s.supported()
	s.mu.Lock()
	defer s.mu.Unlock()
	var e *asError
	if s.err != nil {
		c := *s.err
		e = &c
	}
	return asSnapshot{supported: sup, hotkey: s.hotkey, active: s.off != nil && s.hotkey != "", err: e}
}

// asOnSettings runs on the UI thread once the settings load (app.go): the
// startup prewarm (spawn the helper, write the shutter) and restore of the
// stored appshots.hotkey.
func (a *App) asOnSettings(tree map[string]any) {
	s := a.asSvc()
	if s.restored {
		return
	}
	s.restored = true
	hk := ""
	if m, ok := tree["appshots"].(map[string]any); ok {
		hk, _ = m["hotkey"].(string)
	}
	go func() {
		a.asResolve()
		if !s.supported() {
			s.mu.Lock()
			s.hotkey = ""
			s.mu.Unlock()
			return
		}
		asPrewarmShutter(s.dataDir)
		if err := s.cl.Ping(a.ctx); err != nil {
			log.Printf("[Appshots] prewarm failed: %v", err)
		}
		a.asRestore(hk)
	}()
}

// asRestore is restore(hotkey). Off the UI thread.
func (a *App) asRestore(hk string) {
	s := a.asSvc()
	if !s.supported() {
		s.mu.Lock()
		s.hotkey = ""
		s.mu.Unlock()
		return
	}
	a.asSetHotkey(hk)
}

// asPrewarm is prewarm(): ping the daemon so the first setHotkey does not
// pay its cold start. Off the UI thread; returns the error text or "".
func (a *App) asPrewarm() (ok bool, errText string) {
	a.asResolve()
	s := a.asSvc()
	if !s.supported() {
		return false, "unsupported_platform"
	}
	if err := s.cl.Ping(a.ctx); err != nil {
		return false, err.Error()
	}
	return true, ""
}

// asSetHotkey is setHotkey: arm the monitor for hk ("" disarms). Off the
// UI thread; the state lands under the service's lock and the windows
// redraw.
func (a *App) asSetHotkey(hk string) asSnapshot {
	defer a.update(func() {})
	a.asResolve()
	s := a.asSvc()
	if !s.supported() {
		s.mu.Lock()
		s.hotkey = ""
		s.err = &asError{"unsupported_platform", "Appshots requires macOS and the Alma Computer Use helper."}
		s.mu.Unlock()
		return s.state()
	}
	if hk == "" {
		a.asDisarm()
		return s.state()
	}
	s.mu.Lock()
	cl := s.cl
	if s.off == nil {
		offM := cl.OnMonitor(func(e asdaemon.MonitorEvent) { a.asHandleEvent(e) })
		offU := cl.OnUpdate(func(u asdaemon.UpdateEvent) {
			a.update(func() { a.asContextUpdate(u.ImagePath, u.AXText) })
		})
		offD := cl.OnDisconnect(func() { a.asDisconnected() })
		s.off = func() { offM(); offU(); offD() }
	}
	s.mu.Unlock()
	res, err := cl.MonitorStart(a.ctx, hk)
	s.mu.Lock()
	defer s.mu.Unlock()
	unsub := func() {
		if s.off != nil {
			s.off()
			s.off = nil
		}
	}
	switch {
	case err != nil:
		log.Printf("[appshot] monitor start error: %v", err)
		s.err = &asError{"daemon_unreachable", err.Error()}
		unsub()
	case res.Started:
		s.hotkey = hk
		s.err = nil
	default:
		log.Printf("[appshot] monitor failed to start: %s", res.Error)
		code := "ax_not_granted"
		if res.Supported {
			code = "monitor_refused"
		}
		msg := res.Error
		if msg == "" {
			msg = "The Appshots hotkey monitor could not start."
		}
		s.err = &asError{code, msg}
		unsub()
	}
	var e *asError
	if s.err != nil {
		c := *s.err
		e = &c
	}
	return asSnapshot{supported: true, hotkey: s.hotkey, active: s.off != nil && s.hotkey != "", err: e}
}

// asDisarm clears the state first, then stops the tap (the daemon may be
// down; that is fine).
func (a *App) asDisarm() {
	s := a.asSvc()
	s.mu.Lock()
	if s.off != nil {
		s.off()
		s.off = nil
	}
	s.hotkey = ""
	s.err = nil
	cl := s.cl
	s.mu.Unlock()
	if cl != nil {
		_ = cl.MonitorStop(a.ctx)
	}
}

// asDisconnected is handleDaemonDisconnect: the CGEventTap died with the
// daemon; re-arm once after 1.5s.
func (a *App) asDisconnected() {
	s := a.asSvc()
	s.mu.Lock()
	hk := s.hotkey
	s.mu.Unlock()
	if hk == "" || !s.rearm.CompareAndSwap(false, true) {
		return
	}
	time.AfterFunc(1500*time.Millisecond, func() {
		s.rearm.Store(false)
		s.mu.Lock()
		hk := s.hotkey
		cl := s.cl
		s.mu.Unlock()
		if hk == "" || cl == nil || a.ctx.Err() != nil {
			return
		}
		res, err := cl.MonitorStart(a.ctx, hk)
		switch {
		case err != nil:
			log.Printf("[appshot] re-arm failed: %v", err)
		case res.Started:
			s.mu.Lock()
			s.err = nil
			s.mu.Unlock()
			log.Printf("[appshot] re-armed hotkey monitor after daemon reconnect")
		default:
			log.Printf("[appshot] re-arm refused: %s", res.Error)
		}
	})
}

// asHandleEvent is handleEvent: a double tap captures (single flight),
// the shutter first.
func (a *App) asHandleEvent(e asdaemon.MonitorEvent) {
	if e.Type != "down" {
		return
	}
	s := a.asSvc()
	if !s.capturing.CompareAndSwap(false, true) {
		return
	}
	asPlayShutter(s.dataDir)
	go func() {
		defer s.capturing.Store(false)
		if _, err := a.asDispatch(e.Frontmost); err != nil {
			log.Printf("[appshot] capture error: %v", err)
		}
	}()
}

// asCaptureNow is captureNow (Settings' "Capture now"). Off the UI thread.
func (a *App) asCaptureNow() error {
	s := a.asSvc()
	if !s.supported() || !s.capturing.CompareAndSwap(false, true) {
		return nil
	}
	defer s.capturing.Store(false)
	_, err := a.asDispatch(nil)
	return err
}

// asDispatch is dispatchCapture: route (target=new hops home), resolve the
// frontmost window, capture it into <userData>/appshots, fly it into the
// composer, bring Alma forward, and land the chip at 65% of the flight.
// Failures are logged only, as appshot-shortcut-failed only sets a phase
// nothing draws.
func (a *App) asDispatch(cached *asdaemon.Frontmost) (*asdaemon.Capture, error) {
	s := a.asSvc()
	s.mu.Lock()
	cl, dir := s.cl, s.dataDir
	s.mu.Unlock()
	requestID := fmt.Sprintf("appshot-%d-%s", time.Now().UnixMilli(), asRandID())

	// appshot-shortcut-starting: target=new leaves the thread for the hero.
	a.update(func() {
		if a.asTarget() == "new" && a.current != "" {
			a.navigate("")
		}
	})

	var target asdaemon.Frontmost
	if cached != nil && cached.Found && cached.BundleIdentifier != "" && cached.PID != os.Getpid() {
		target = *cached
	} else {
		// The monitor's cache skips only the Electron app; skip ourselves.
		excl := "me.cyberkiller1999.astra.desk"
		if cached != nil && cached.PID == os.Getpid() && cached.BundleIdentifier != "" {
			excl = cached.BundleIdentifier
		} else if id := asBundleID(); id != "" {
			excl = id
		}
		t, err := cl.Frontmost(a.ctx, excl)
		if err != nil {
			return nil, fmt.Errorf("frontmost lookup failed: %w", err)
		}
		target = t
	}
	if !target.Found || target.BundleIdentifier == "" {
		return nil, fmt.Errorf("no_target")
	}
	outDir := filepath.Join(dir, "appshots")
	_ = os.MkdirAll(outDir, 0o755)
	res, err := cl.Capture(a.ctx, asdaemon.CaptureArgs{
		Bundle: target.BundleIdentifier, PID: target.PID, WindowID: target.WindowID, OutDir: outDir,
	})
	if err != nil {
		return nil, fmt.Errorf("capture failed: %w", err)
	}

	img, _ := os.ReadFile(res.ImagePath)
	icon := asDecodeIcon(res.App.IconDataURL)
	dst := a.asMeasureDest()
	started := make(chan bool, 1)
	a.update(func() {
		ok := false
		if a.win != nil && target.WindowFrame != nil && len(img) > 0 {
			f := target.WindowFrame
			src := mygo.Rectangle{X: int(f.X), Y: int(f.Y), Width: int(f.Width), Height: int(f.Height)}
			var icn ui.ImageSource
			if icon != nil {
				icn = icon
			}
			a.gwmPlayAppshotFly(img, src, dst, icn)
			ok = true
		}
		a.asBringForward()
		started <- ok
	})
	overlay := <-started
	land := func() {
		a.asAttach(res, requestID, img, icon)
	}
	if overlay {
		time.AfterFunc(asFlyMs*65/100*time.Millisecond, land)
	} else {
		land()
	}
	return &res, nil
}

// asBringForward shows and focuses the main window, over a full-screen
// app too: visible on all workspaces until it next loses focus.
func (a *App) asBringForward() {
	w := a.win
	if w == nil || w.IsDestroyed() {
		return
	}
	if runtime.GOOS == "darwin" {
		w.SetVisibleOnAllWorkspaces(true)
		var off func()
		off = w.OnBlur(func() {
			w.SetVisibleOnAllWorkspaces(false)
			if off != nil {
				off()
			}
		})
	}
	if w.IsMinimized() {
		w.Restore()
	}
	w.Show()
	w.Focus()
}

// asMeasureDest is measureComposerDestFrame: a 56px chip square where new
// attachment chips appear, from the composer form's bounds (retried while
// a just-navigated hero composer mounts), in screen coordinates; nil
// falls back to the window's bottom-right.
func (a *App) asMeasureDest() *mygo.Rectangle {
	s := a.asSvc()
	for i := range 5 {
		ch := make(chan *mygo.Rectangle, 1)
		a.update(func() {
			if a.win == nil || s.formKey != a.current || s.form.W < 80 || s.form.H < 40 {
				ch <- nil
				return
			}
			cb := a.win.ContentBounds()
			r := s.form
			up := float32(32) // the centred hero grows both ways
			if float32(cb.Height)-(r.Y+r.H) < 80 {
				up = 64 // bottom-pinned thread composer grows upward
			}
			cx, cy := r.X+41, r.Y-up+39
			ch <- &mygo.Rectangle{X: cb.X + int(cx-28), Y: cb.Y + int(cy-28), Width: 56, Height: 56}
		})
		if r := <-ch; r != nil {
			return r
		}
		if i < 4 {
			time.Sleep(80 * time.Millisecond)
		}
	}
	return nil
}

// asNoteForm records the composer form's bounds each frame (composer.go).
func (a *App) asNoteForm(form ui.Element) {
	s := a.asSvc()
	s.form = form.Bounds()
	s.formKey = a.current
	s.formSeq++
}

// asTarget is settings.appshots.target ("current" by default).
func (a *App) asTarget() string {
	if m, ok := a.settingsTree["appshots"].(map[string]any); ok {
		if t, _ := m["target"].(string); t != "" {
			return t
		}
	}
	return "current"
}

// asRandID is Math.random().toString(36).slice(2, 8).
func asRandID() string {
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	b := make([]byte, 6)
	for i := range b {
		b[i] = digits[rand.IntN(len(digits))]
	}
	return string(b)
}

// asPlistString reads a <key>k</key><string>v</string> pair.
func asPlistString(plist, key string) string {
	m := regexp.MustCompile(`<key>` + regexp.QuoteMeta(key) + `</key>\s*<string>([^<]*)</string>`).FindStringSubmatch(plist)
	if m == nil {
		return ""
	}
	return m[1]
}

// asBundleID is this app's bundle identifier from Info.plist, when run
// from a bundle.
func asBundleID() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "..", "Info.plist"))
	if err != nil {
		return ""
	}
	return asPlistString(string(b), "CFBundleIdentifier")
}

// asClose disarms on quit (the daemon's tap would otherwise outlive us
// until its idle timeout) and drops the connection.
func (a *App) asClose() {
	s := a.as
	if s == nil {
		return
	}
	s.mu.Lock()
	cl, armed := s.cl, s.off != nil
	if s.off != nil {
		s.off()
		s.off = nil
	}
	s.mu.Unlock()
	if cl == nil {
		return
	}
	if armed {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		_ = cl.MonitorStop(ctx)
		cancel()
	}
	cl.Close()
}
