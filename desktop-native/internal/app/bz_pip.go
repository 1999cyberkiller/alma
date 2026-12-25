package app

// The PiP panel's sizing and its completion effect (electron/pip/pipStack.ts
// + pipStackHtml.ts): the size the person left it at is remembered
// (pip-stack-state.json; only the size, the place is always the Alma
// window's bottom right above the composer), the panel reshapes once per
// source to the source's aspect, the frame sits top-centre (object-fit:
// contain; object-position: top center) and fades in, and an item whose
// session ended plays the completion effect (opacity 0, scale .94 over
// 380ms) before it leaves the stack 420ms later.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/sidecar"
)

const (
	bzPipMinW, bzPipMinH = 220, 150 // minWidth / minHeight
	bzPipComposerGap     = 12       // COMPOSER_GAP
	bzPipComposerH       = 140      // FALLBACK_COMPOSER_H
	bzPipDoneDur         = 380 * time.Millisecond
	bzPipDoneDrop        = 420 * time.Millisecond
)

var bzPipDoneEase = ui.CubicBezier(.22, 1, .36, 1)

type bzPipState struct {
	fitted     string          // the item the panel is shaped to (fittedAspectFor)
	completing map[string]bool // items playing the completion effect
	shown      string          // the item whose frame has faded in
}

type bzPipFadeKey struct{}
type bzPipDoneKey struct{}

type bzPipSaved struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

func bzPipStatePath() string {
	dir := sidecar.DataDir()
	if dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(d, "astra-app")
	}
	return filepath.Join(dir, "pip-stack-state.json")
}

// bzPipLoadSize is loadSavedSize.
func bzPipLoadSize() (int, int, bool) {
	p := bzPipStatePath()
	if p == "" {
		return 0, 0, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return 0, 0, false
	}
	var s bzPipSaved
	if json.Unmarshal(b, &s) != nil || s.Width <= 0 || s.Height <= 0 {
		return 0, 0, false
	}
	return s.Width, s.Height, true
}

// bzPipSave is saveBounds.
func bzPipSave(win *mygo.Window) {
	if win == nil || win.IsDestroyed() {
		return
	}
	b := win.Bounds()
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	p := bzPipStatePath()
	if p == "" {
		return
	}
	go func() {
		data, _ := json.Marshal(bzPipSaved{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height})
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, data, 0o644)
	}()
}

// bzPipBounds is defaultBounds at the remembered size: the Alma window's
// bottom right, resting COMPOSER_GAP above the composer, in the work area.
func (a *App) bzPipBounds() mygo.Rectangle {
	w, h := bzPipSize()
	if a.win != nil && !a.win.IsDestroyed() {
		b := a.win.Bounds()
		if b.Width > 0 {
			wa := mygo.Screen.DisplayMatching(b).WorkArea
			bottom := b.Y + b.Height - bzPipComposerH
			if cb, ok := a.bzComposerTop(); ok {
				bottom = cb
			}
			x := b.X + b.Width - w - bpPipMargin
			y := bottom - bzPipComposerGap - h
			x = max(wa.X+bpPipMargin, min(x, wa.X+wa.Width-w-bpPipMargin))
			y = max(wa.Y+bpPipMargin, min(y, wa.Y+wa.Height-h-bpPipMargin))
			return mygo.Rectangle{X: x, Y: y, Width: w, Height: h}
		}
	}
	wa := mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint()).WorkArea
	return mygo.Rectangle{X: wa.X + wa.Width - w - bpPipMargin, Y: wa.Y + wa.Height - h - bpPipMargin, Width: w, Height: h}
}

// bzPipSize is the size the panel opens at: the remembered one, or the
// default, never under the minimum.
func bzPipSize() (int, int) {
	w, h, ok := bzPipLoadSize()
	if !ok {
		w, h = bpPipW, bpPipH
	}
	return max(w, bzPipMinW), max(h, bzPipMinH)
}

// bzComposerTop is composerTopOnScreen: the screen y of the composer the
// main view drew last, when it drew one.
func (a *App) bzComposerTop() (int, bool) {
	r := a.bzS().composer
	if r.H <= 0 || a.win == nil {
		return 0, false
	}
	cb := a.win.ContentBounds()
	return cb.Y + int(r.Y), true
}

// bzNoteComposer keeps the composer's window rect for bzComposerTop.
func (a *App) bzNoteComposer(r ui.Rect) { a.bzS().composer = r }

// bzPipWatch saves the size whenever the person moves or resizes the panel.
func (a *App) bzPipWatch(win *mygo.Window) {
	win.OnMove(func() { bzPipSave(win) })
	win.OnResize(func() { bzPipSave(win) })
}

// bzPipFit is fitPipToContent: once per source, keep the width, take the
// source's aspect for the height (clamped to 120 … half the work area),
// growing upward from the bottom edge.
func (a *App) bzPipFit(id string, img ui.ImageSource) {
	ps := &a.bpS().pip
	z := &a.bzS().pip
	cw, ch := ui.ImageSize(img)
	if ps.win == nil || cw <= 0 || ch <= 0 || z.fitted == id {
		return
	}
	if it := a.bpPipActive(); it == nil || it.id != id {
		return
	}
	z.fitted = id
	win := ps.win
	go func() {
		b := win.Bounds()
		if b.Width <= 0 {
			return
		}
		wa := mygo.Screen.DisplayMatching(b).WorkArea
		target := int(float32(b.Width)*(ch/cw) + .5)
		h := max(120, min(target, wa.Height/2))
		if d := h - b.Height; d > -4 && d < 4 {
			return
		}
		y := b.Y + b.Height - h
		y = max(wa.Y+8, min(y, wa.Y+wa.Height-h-8))
		win.SetBounds(mygo.Rectangle{X: b.X, Y: y, Width: b.Width, Height: h})
		bzPipSave(win)
	}()
}

// bzPipRefit is resetPipFit: the next source reshapes the panel again.
func (a *App) bzPipRefit() { a.bzS().pip.fitted = "" }

// bzPipComplete is invalidatePresentation: the item plays the completion
// effect, then leaves the stack. It reports whether the item is (still)
// completing, so the caller keeps it for now.
func (a *App) bzPipComplete(id string) bool {
	z := &a.bzS().pip
	if z.completing == nil {
		z.completing = map[string]bool{}
	}
	if z.completing[id] {
		return true
	}
	z.completing[id] = true
	if w := a.bpS().pip.win; w != nil {
		w.Invalidate()
	}
	time.AfterFunc(bzPipDoneDrop, func() {
		a.update(func() {
			delete(z.completing, id)
			for _, it := range a.bpS().pip.items {
				if it.id == id {
					a.bpPipRetire(id)
					return
				}
			}
		})
	})
	return true
}

func (a *App) bzPipCompleting(id string) bool { return a.bzS().pip.completing[id] }

// bzPipFrame draws the frame top-centre in the panel, fading in, and the
// agent's pointer on it; the completion effect fades and shrinks it.
func (a *App) bzPipFrame(c *ui.Context, frame ui.ImageSource, cursor *[2]float64, it *bpPipItem) {
	z := &a.bzS().pip
	pw, ph := c.Size()
	iw, ih := ui.ImageSize(frame)
	dw, dh := pw, ph
	if iw > 0 && ih > 0 {
		s := min(pw/iw, ph/ih)
		dw, dh = iw*s, ih*s
	}
	ox := (pw - dw) / 2 // object-position: top center
	id := ""
	if it != nil {
		id = it.id
	}
	img := ui.Image(c.Key("bz-pip-shot-"+id), frame).Absolute().Left(ox).Top(0).Size(dw, dh).Fit(ui.Contain)
	if z.shown != id {
		z.shown = id
		img.Jump(bzPipFadeKey{}, 0)
		img.Jump(bzPipDoneKey{}, 0)
	}
	fade := img.AnimateWith(bzPipFadeKey{}, 1, 180*time.Millisecond, cssEase) // opacity .18s ease
	done := img.AnimateWith(bzPipDoneKey{}, boolf(a.bzPipCompleting(id)), bzPipDoneDur, bzPipDoneEase)
	img.Opacity(fade*(1-done)).TransformOrigin(0.5, 0.5).Scale(1-.06*done, 1-.06*done)
	if cursor != nil && done == 0 {
		// The agent's pointer, mapped onto the letterboxed picture.
		x, y := ox+float32(cursor[0])*dw, float32(cursor[1])*dh
		ui.Box(c.Key("bp-pip-cur")).Absolute().Left(x-11).Top(y-11).Size(22, 22).Radius(11).
			Border(2, ui.RGBA(255, 255, 255, 0.9)).Shadow(0, 1, 6, 0, ui.RGBA(0, 0, 0, 0.45)).PassThrough().
			Children(func() {
				ui.Box(c).Absolute().Left(5).Top(5).Size(8, 8).Radius(4).Background(ui.RGBA(255, 255, 255, 0.95))
			})
	}
}
