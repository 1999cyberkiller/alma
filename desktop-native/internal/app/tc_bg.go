package app

// tc_bg: a custom theme's full-size background image (T3Code #36680). The
// theme editor's Style picks a JPEG, PNG or WebP of up to 16 MB, copied
// into Alma's data folder so moving or deleting the original keeps the
// theme whole; the conversation pane wears it, covered and centred, under
// a veil of the scheme's background so the text keeps its contrast.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/sidecar"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const tcBgMaxBytes = 16 << 20

var tcBgExtensions = []string{"jpg", "jpeg", "png", "webp"}

// tcBgVeil is how much of the scheme's background lies over the image.
const tcBgVeil = 0.75

func tcBgDir() string {
	dir := sidecar.DataDir()
	if dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(d, "astra-app")
	}
	return filepath.Join(dir, "theme-backgrounds")
}

var errTcBgTooLarge = errors.New("image is larger than 16 MB")

// tcBgImport copies src into the backgrounds folder, named by its content
// so the same picture picked twice is kept once, and returns the copy.
func tcBgImport(src string) (string, error) {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(src), "."))
	ok := false
	for _, e := range tcBgExtensions {
		ok = ok || e == ext
	}
	if !ok {
		return "", errors.New("not a JPEG, PNG or WebP image")
	}
	st, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if st.Size() > tcBgMaxBytes {
		return "", errTcBgTooLarge
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	if _, err := ui.DecodeBitmap(data); err != nil {
		return "", err
	}
	dir := tcBgDir()
	if dir == "" {
		return "", errors.New("no data folder")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	dst := filepath.Join(dir, hex.EncodeToString(sum[:8])+"."+ext)
	if _, err := os.Stat(dst); err == nil {
		return dst, nil
	}
	tmp, err := os.CreateTemp(dir, ".bg-*")
	if err != nil {
		return "", err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), dst)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return "", err
	}
	return dst, nil
}

// tcBgCache holds decoded backgrounds by path, decoded off the main
// thread; a path that fails to load stays nil.
var tcBgCache = struct {
	sync.Mutex
	bm      map[string]*ui.Bitmap
	loading map[string]bool
}{bm: map[string]*ui.Bitmap{}, loading: map[string]bool{}}

// tcBgBitmap is path's decoded picture, or nil while it loads (redraw
// asks for a frame once it has).
func tcBgBitmap(path string, redraw func()) *ui.Bitmap {
	if path == "" {
		return nil
	}
	c := &tcBgCache
	c.Lock()
	defer c.Unlock()
	if bm, ok := c.bm[path]; ok {
		return bm
	}
	if c.loading[path] {
		return nil
	}
	c.loading[path] = true
	go func() {
		var bm *ui.Bitmap
		if st, err := os.Stat(path); err == nil && st.Size() <= tcBgMaxBytes {
			if data, err := os.ReadFile(path); err == nil {
				bm, _ = ui.DecodeBitmap(data)
				if bm != nil {
					bm.ReleasePixelsOnUpload()
				}
			}
		}
		c.Lock()
		c.bm[path], c.loading[path] = bm, false
		c.Unlock()
		if bm != nil && redraw != nil {
			redraw()
		}
	}()
	return nil
}

// tcBackground is the background image of the scheme showing, or nil.
func (a *App) tcBackground(p *theme.Palette) *ui.Bitmap {
	if p == nil {
		return nil
	}
	path := a.tcStyleOf(a.tcSchemeName(p.Dark)).bg
	if path == "" {
		return nil
	}
	return tcBgBitmap(path, func() { a.update(func() {}) })
}

// tcBgPaint has pane wear the scheme's background image, if it has one.
func (a *App) tcBgPaint(pane ui.Element, p *theme.Palette) {
	bm := a.tcBackground(p)
	if bm == nil {
		return
	}
	veil := p.Background.Alpha(tcBgVeil)
	pane.Draw(func(pt *ui.Painter, r ui.Rect) {
		pt.Image(bm, r, ui.Cover)
		pt.Fill(r, veil, 0)
	})
}
