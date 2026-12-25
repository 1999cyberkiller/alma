package app

// A card's files (docs/board.md, Attachments): images and other files
// added with the card or later, from the picker, by dropping them on the
// form, or by pasting. Each goes up as bytes to the board's own computer
// (POST /api/boards/attachments, which keeps it staged), and the card
// claims it by id with attach; its chat is told every file by its path
// there. On the card, the images' thumbnails and how many files there
// are; in its details, every file: an image opens over the page, any
// other file in its own app.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// bdMaxFile is the server's ATTACH_MAX_BYTES; bdMaxFiles its ATTACH_MAX.
const (
	bdMaxFile  = 50 << 20
	bdMaxFiles = 30
)

var bdIClip = lucide(`<path d="m16 6-8.414 8.586a2 2 0 0 0 2.829 2.829l8.414-8.586a4 4 0 1 0-5.657-5.657l-8.379 8.551a6 6 0 1 0 8.485 8.485l8.379-8.551"/>`)

type bdAttachment struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Kind    string `json:"kind"`
	Bytes   int64  `json:"bytes"`
	Mime    string `json:"mime"`
	AddedAt string `json:"addedAt"`
}

func (x *bdAttachment) image() bool { return x.Kind == "image" }

// bdUp is a file on its way up: id is the staged id once it's there.
type bdUp struct {
	key   string
	id    string
	name  string
	image bool
	bytes int64
	thumb ui.ImageSource
}

var bdUpSeq int

// bdFileURL is an attachment's path on its board's server; thumb > 0
// asks for a JPEG that wide.
func bdFileURL(cardID, attID string, thumb int) string {
	u := bdPath("cards", cardID, "attachments", attID)
	if thumb > 0 {
		u += "?thumb=" + strconv.Itoa(thumb)
	}
	return u
}

func bdKeepPic(st *bdState, cur string) func(string) bool {
	return func(k string) bool {
		if k == cur {
			return true
		}
		if st.lbCard != "" && st.lbID != "" {
			if k == bdFileURL(st.lbCard, st.lbID, 0) || k == bdFileURL(st.lbCard, st.lbID, 1024) {
				return true
			}
		}
		return false
	}
}

// bdPic is the picture at path on st's server, fetched once.
func (a *App) bdPic(st *bdState, path string) *cvTeamPic {
	frame := a.picFrame.Load()
	if pic := st.pics[path]; pic != nil {
		picCacheTouchAt(pic, frame)
		return pic
	}
	if st.pics == nil {
		st.pics = map[string]*cvTeamPic{}
	}
	pic := &cvTeamPic{loading: true}
	picCacheTouchAt(pic, frame)
	st.pics[path] = pic
	picCacheTrimAt(st.pics, bdKeepPic(st, path), frame, picCacheMaxEntries, picCacheMaxBytes)
	b := st.be
	if b == nil {
		pic.loading = false
		pic.failed = true
		return pic
	}
	ctx := a.ctx
	go func() {
		raw, src, err, canceled := picFetchAndDecode(
			ctx,
			false,
			func() ([]byte, error) {
				r, rerr := b.Request(ctx, http.MethodGet, path, nil, nil)
				if rerr == nil && !r.OK {
					return nil, os.ErrNotExist
				}
				return r.Raw, rerr
			},
			msgDecodeSafe,
		)
		a.update(func() {
			pic.loading = false
			if st.pics[path] != pic {
				return
			}
			if canceled {
				delete(st.pics, path)
				return
			}
			if err != nil {
				pic.failed = true
				return
			}
			pic.src, pic.data = src, raw
			now := a.picFrame.Load()
			pic.doneFrame = max(now, 1)
			picCacheTouch(pic)
			picCacheTrimAt(st.pics, bdKeepPic(st, path), now, picCacheMaxEntries, picCacheMaxBytes)
		})
	}()
	return pic
}

// bdAddFiles sends files up for form f; up, when set, hears of each one
// that has arrived (the details attach it to the card at once).
func (a *App) bdAddFiles(st *bdState, f *bdForm, files []hdcFile, have int, up func(*bdUp)) {
	f.err = ""
	for _, file := range files {
		if have+len(f.ups) >= bdMaxFiles {
			f.err = i18n.T("board.files.tooMany", "A card holds up to {{n}} files.", "n", strconv.Itoa(bdMaxFiles))
			return
		}
		name := file.name
		if file.path != "" {
			info, err := os.Stat(file.path)
			switch {
			case err != nil:
				f.err = err.Error()
				continue
			case info.IsDir(), info.Size() == 0:
				f.err = i18n.T("herdr.composer.empty", "{{name}} is empty.", "name", name)
				continue
			case info.Size() > bdMaxFile:
				f.err = i18n.T("board.files.tooBig", "{{name}} is over 50 MB.", "name", name)
				continue
			}
			file.size = info.Size()
		} else if file.size > bdMaxFile {
			f.err = i18n.T("board.files.tooBig", "{{name}} is over 50 MB.", "name", name)
			continue
		}
		if file.mime == "" {
			file.mime = cmpMediaType(name)
		}
		bdUpSeq++
		u := &bdUp{key: "up-" + strconv.Itoa(bdUpSeq), name: name, image: strings.HasPrefix(file.mime, "image/"), bytes: file.size}
		if u.image && file.data != nil {
			u.thumb, _ = msgDecodeSafe(file.data)
		}
		f.ups = append(f.ups, u)
		a.bdUpload(st, f, u, file, up)
	}
}

func (a *App) bdUpload(st *bdState, f *bdForm, u *bdUp, file hdcFile, up func(*bdUp)) {
	b := st.be
	go func() {
		data, err := file.data, error(nil)
		if data == nil {
			data, err = os.ReadFile(file.path)
		}
		var thumb ui.ImageSource
		if err == nil && u.image && u.thumb == nil {
			thumb, _ = msgDecodeSafe(data)
		}
		var out struct {
			Attachment struct {
				ID string `json:"id"`
			} `json:"attachment"`
		}
		if err == nil && b == nil {
			err = os.ErrNotExist
		}
		if err == nil {
			ctx, cancel := context.WithTimeout(a.ctx, 5*time.Minute)
			var r herdr.Response
			r, err = b.Request(ctx, http.MethodPost, bdPath("attachments")+"?name="+url.QueryEscape(file.name), bytes.NewReader(data),
				map[string]string{"content-type": file.mime})
			cancel()
			if err = bdErr(r, err); err == nil {
				err = json.Unmarshal(r.Raw, &out)
			}
		}
		a.update(func() {
			if thumb != nil {
				u.thumb = thumb
			}
			if err == nil && out.Attachment.ID == "" {
				err = os.ErrInvalid
			}
			if err != nil {
				f.ups = bdDropUp(f.ups, u.key)
				f.err = i18n.T("board.files.failed", "Couldn't add {{name}}: {{error}}", "name", u.name, "error", err.Error())
				return
			}
			u.id = out.Attachment.ID
			if up != nil {
				up(u)
			}
		})
	}()
}

func bdDropUp(list []*bdUp, key string) []*bdUp {
	out := list[:0:0]
	for _, x := range list {
		if x.key != key {
			out = append(out, x)
		}
	}
	return out
}

// bdUploading reports whether any of f's files is still on its way.
func (f *bdForm) uploading() bool {
	for _, u := range f.ups {
		if u.id == "" {
			return true
		}
	}
	return false
}

// staged is the ids of f's files that have arrived.
func (f *bdForm) staged() []string {
	var ids []string
	for _, u := range f.ups {
		if u.id != "" {
			ids = append(ids, u.id)
		}
	}
	return ids
}

func bdPathFiles(paths []string) []hdcFile {
	files := make([]hdcFile, 0, len(paths))
	for _, p := range paths {
		files = append(files, hdcFile{name: filepath.Base(p), path: p, mime: cmpMediaType(p)})
	}
	return files
}

// bdPaste takes files, or an image, off the clipboard; false leaves a
// paste of text to the field.
func (a *App) bdPaste(st *bdState, f *bdForm, have int, up func(*bdUp)) bool {
	if files, err := hdcClipFiles(); err == nil && len(files) > 0 {
		a.bdAddFiles(st, f, bdPathFiles(files), have, up)
		return true
	}
	img, ok := c3HdcClipImage()
	if !ok {
		return false
	}
	img.name = "screenshot" + bdImageExt(img.mime) // a picture on the clipboard has no name of its own
	a.bdAddFiles(st, f, []hdcFile{img}, have, up)
	return true
}

func bdImageExt(mime string) string {
	switch mime {
	case "image/jpeg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/heic":
		return ".heic"
	}
	return ".png"
}

// bdPickHook stands in for the file picker in tests.
var bdPickHook func() []string

// bdPickFiles opens the native picker; files come back on the UI thread.
func (a *App) bdPickFiles(got func([]string)) {
	if bdPickHook != nil {
		if paths := bdPickHook(); len(paths) > 0 {
			got(paths)
		}
		return
	}
	if !bdPickReady() {
		return
	}
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Multiple: true})
		if err != nil || len(paths) == 0 {
			return
		}
		a.update(func() { got(paths) })
	}()
}

// ---- on the card ----

// bdTileFiles is the card's files on the board: the first images'
// thumbnails and a paperclip with how many there are.
func (a *App) bdTileFiles(c *ui.Context, p *theme.Palette, cd *bdCard) {
	if len(cd.Attachments) == 0 {
		return
	}
	st := a.bdSt()
	ui.Row(c.Key("bd-tile-files")).Gap(4.875).AlignItems(ui.Center).Children(func() {
		shown := 0
		for i := range cd.Attachments {
			x := &cd.Attachments[i]
			if !x.image() || shown == 3 {
				continue
			}
			shown++
			pic := a.bdPic(st, bdFileURL(cd.ID, x.ID, 256))
			ui.Box(c.Key("t:"+x.ID)).Size(34, 34).Shrink(0).Radius(6).Clip().Border(1, p.Border.Alpha(.6)).Background(p.Muted.Alpha(.5)).Children(func() {
				if pic.src != nil {
					ui.Image(c, pic.src).Absolute().Left(0).Top(0).Right(0).Bottom(0).Fit(ui.Cover)
				}
			})
		}
		ui.Row(c).Gap(3.25).AlignItems(ui.Center).Margin(0, 0, 0, 2).Children(func() {
			ui.Icon(c, bdIClip).Size(11, 11).TextColor(p.MutedForeground)
			ui.Text(c, strconv.Itoa(len(cd.Attachments))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
		})
	})
}

// ---- in a form ----

// bdFileSlot is one file in a form: an image's thumbnail (or a file's
// icon, name and size), a spinner while it goes up, × on hover. size is
// the tile's height.
func bdFileSlot(c *ui.Context, p *theme.Palette, key string, size float32, image bool, thumb ui.ImageSource, name string, bytes int64,
	busy bool, onOpen, onRemove func()) {
	tile := ui.Box(c.Key(key)).Shrink(0).
		Transition(ui.ElementTransition{Duration: 160 * time.Millisecond, Ease: bdEaseOut,
			Enter: &ui.Motion{Opacity: 0, Scale: .94}, Exit: &ui.Motion{Opacity: 0, Scale: .94}})
	hovered := tile.Hovered()
	tile.Children(func() {
		b := ui.ButtonBase(c.Key("open")).Height(size).Radius(radiusMd+2).Border(1, p.Border.Alpha(.7)).Clip().Label(name)
		if onOpen != nil && !busy {
			b.Cursor(ui.CursorPointer)
		}
		if image {
			b.Width(size).Background(p.Muted.Alpha(.5))
			b.Children(func() {
				if thumb != nil {
					ui.Image(c, thumb).Absolute().Left(0).Top(0).Right(0).Bottom(0).Fit(ui.Cover)
				} else if !busy {
					ui.Icon(c, apIImage).Size(14, 14).TextColor(p.MutedForeground)
				}
			}).AlignItems(ui.Center).Justify(ui.Center)
		} else {
			b.Row().Gap(8).Padding(0, 12, 0, 8).AlignItems(ui.Center).Background(p.Muted.Alpha(.45))
			if b.Hovered() && onOpen != nil {
				b.Background(p.Muted.Alpha(.75))
			}
			b.Transition(colorFade(hoverDuration))
			b.Children(func() {
				ui.Box(c).Size(size-16, size-16).Shrink(0).Radius(radiusMd).Background(p.Background).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Icon(c, hdciFileText).Size(14, 14).TextColor(p.MutedForeground)
				})
				// LineHeight is a multiple of the font size: a point value here makes
				// the column taller than the tile and clips the name away.
				ui.Column(c).Gap(1).Shrink(0).Children(func() {
					ui.Text(c, name).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground).NoWrap().Ellipsis("…").MaxWidth(min(size*3.4, 150)).TextAlign(ui.Start)
					if bytes > 0 && size >= 40 {
						ui.Text(c, cmpFileSize(bytes)).FontSize(10.5).LineHeight(14.0 / 10.5).TextColor(p.MutedForeground).NoWrap().TextAlign(ui.Start)
					}
				})
			})
		}
		szTitleTip(c, p, b, name)
		if b.Clicked() && onOpen != nil && !busy {
			onOpen()
		}
		if busy {
			ui.Box(c.Key("busy")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(radiusMd + 2).Background(p.Background.Alpha(.55)).
				Justify(ui.Center).AlignItems(ui.Center).PassThrough().Children(func() {
				hdcSpin(c, 13, p.Foreground)
			})
		}
		if onRemove == nil {
			return
		}
		rm := ui.ButtonBase(c.Key("rm")).Absolute().Top(-5).Right(-5).Size(18, 18).Radius(9999).
			Background(p.Foreground.Alpha(.75)).Justify(ui.Center).AlignItems(ui.Center).Label(i18n.T("herdr.composer.remove", "Remove"))
		o := rm.AnimateWith(dimKey{}, boolf(hovered), hoverDuration, twDefault)
		rm.Opacity(o)
		if o <= 0 {
			rm.PassThrough()
		}
		rm.Children(func() {
			ui.Icon(c, hdciXBold).Size(9.75, 9.75).TextColor(p.Background)
		})
		if rm.Clicked() {
			onRemove()
		}
	})
}

// bdAddSlot is the tile that opens the file picker.
func bdAddSlot(c *ui.Context, p *theme.Palette, key string, size float32) bool {
	label := i18n.T("board.files.add", "Add files")
	b := ui.ButtonBase(c.Key(key)).Size(size, size).Shrink(0).Radius(radiusMd+2).Border(1, p.Border).AlignItems(ui.Center).Justify(ui.Center).
		Label(label).Cursor(ui.CursorPointer)
	fg := p.MutedForeground
	if b.Hovered() {
		b.Background(rowHover(p))
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() {
		ui.Icon(c, bdIClip).Size(14, 14).TextColor(fg)
	})
	szTitleTip(c, p, b, label)
	return b.Clicked()
}

// bdDropRing marks a form a file is dragged over.
func bdDropRing(e ui.Element, p *theme.Palette, over bool) {
	if over {
		e.Border(1.5, p.Primary.Alpha(.7)).Background(p.Primary.Alpha(.04))
	}
}

// bdComposerFiles is the add-card composer's files: what's going up, and
// nothing else (Attach is in its buttons).
func (a *App) bdComposerFiles(c *ui.Context, p *theme.Palette, f *bdForm) {
	if len(f.ups) == 0 {
		return
	}
	ui.Row(c.Key("bd-add-files")).FillWidth().Gap(6.5).Wrap().Padding(4, 0, 0, 0).Children(func() {
		for _, u := range f.ups {
			u := u
			bdFileSlot(c, p, u.key, 44, u.image, u.thumb, u.name, u.bytes, u.id == "", nil, func() { f.ups = bdDropUp(f.ups, u.key) })
		}
	})
}

// bdCardFiles is the card's files in its details: each one (an image
// opens over the page, a file in its own app, × takes it off), what's
// going up, and the tile that adds more.
func (a *App) bdCardFiles(c *ui.Context, p *theme.Palette, cd *bdCard, up func(*bdUp)) {
	st := a.bdSt()
	f := &st.detForm
	ui.Row(c.Key("bd-det-files")).FillWidth().Gap(8).Wrap().Padding(4, 0, 0, 0).Children(func() {
		for i := range cd.Attachments {
			x := cd.Attachments[i]
			var thumb ui.ImageSource
			if x.image() {
				thumb = a.bdPic(st, bdFileURL(cd.ID, x.ID, 256)).src
			}
			id := cd.ID
			bdFileSlot(c, p, "f:"+x.ID, 56, x.image(), thumb, x.Name, x.Bytes, false,
				func() { a.bdOpenFile(st, id, x) },
				func() { a.bdDetach(st, id, x.ID) })
		}
		for _, u := range f.ups {
			u := u
			bdFileSlot(c, p, u.key, 56, u.image, u.thumb, u.name, u.bytes, true, nil, nil)
		}
		if bdAddSlot(c, p, "bd-det-add-file", 56) {
			a.bdPickFiles(func(paths []string) { a.bdAddFiles(st, f, bdPathFiles(paths), len(cd.Attachments), up) })
		}
	})
}

// bdAttachUp attaches a file that has arrived to card id: shown on it at
// once, then claimed on the server.
func (a *App) bdAttachUp(st *bdState, id string, u *bdUp) {
	a.bdMutate(http.MethodPatch, bdPath("cards", id), map[string]any{"attach": []string{u.id}}, func(_ *bdCard, _ string, err error) {
		st.detForm.ups = bdDropUp(st.detForm.ups, u.key)
		if err != nil {
			a.pushToast(toastError, i18n.T("board.files.failed", "Couldn't add {{name}}: {{error}}", "name", u.name, "error", err.Error()), "")
		}
	})
}

// bdDetach takes a file off card id: gone from it at once, then on the
// server; a failure brings it back with the next fetch.
func (a *App) bdDetach(st *bdState, id, attID string) {
	if cd := st.card(id); cd != nil {
		rest := cd.Attachments[:0:0]
		for _, x := range cd.Attachments {
			if x.ID != attID {
				rest = append(rest, x)
			}
		}
		cd.Attachments = rest
	}
	a.bdMutate(http.MethodPatch, bdPath("cards", id), map[string]any{"detach": []string{attID}}, func(_ *bdCard, _ string, err error) {
		if err != nil {
			a.pushToast(toastError, i18n.T("board.files.removeFailed", "Couldn't remove the file: {{error}}", "error", err.Error()), "")
		}
	})
}

// bdOpenFile opens an image over the page, any other file in its own
// app: from where it is on this computer, else a copy fetched here.
func (a *App) bdOpenFile(st *bdState, cardID string, x bdAttachment) {
	if x.image() {
		st.lbCard, st.lbID = cardID, x.ID
		return
	}
	if bdOpenHook != nil {
		bdOpenHook(x.Path)
		return
	}
	b := st.be
	local := st.host == herdr.LocalHostID
	go func() {
		path := x.Path
		if _, err := os.Stat(path); !local || err != nil {
			path = ""
			if b != nil {
				if r, err := b.Request(a.ctx, http.MethodGet, bdFileURL(cardID, x.ID, 0), nil, nil); err == nil && r.OK {
					dir := filepath.Join(os.TempDir(), "astra-app-board-files", x.ID)
					if os.MkdirAll(dir, 0o755) == nil {
						path = filepath.Join(dir, filepath.Base(x.Name))
						if os.WriteFile(path, r.Raw, 0o644) != nil {
							path = ""
						}
					}
				}
			}
		}
		if path == "" {
			a.update(func() {
				a.pushToast(toastError, i18n.T("board.files.openFailed", "Couldn't open {{name}}", "name", x.Name), "")
			})
			return
		}
		_ = mygo.Shell.OpenPath(path)
	}()
}

// bdOpenHook stands in for opening a file in its app in tests.
var bdOpenHook func(path string)

// ---- the image over the page ----

// bdLightbox is a card's image over the page: on a dark veil, as large as
// fits; ←/→ go through the card's other images, Esc or a click closes it.
func (a *App) bdLightbox(c *ui.Context, p *theme.Palette) {
	st := a.bdSt()
	cd := st.card(st.lbCard)
	var imgs []bdAttachment
	if cd != nil {
		for _, x := range cd.Attachments {
			if x.image() {
				imgs = append(imgs, x)
			}
		}
	}
	idx := -1
	for i, x := range imgs {
		if x.ID == st.lbID {
			idx = i
		}
	}
	open := idx >= 0
	if open {
		st.lbShown = imgs[idx]
	} else {
		st.lbCard, st.lbID = "", ""
	}
	if !st.lbPres.shown(open) {
		return
	}
	x := st.lbShown
	cardID := st.lbCard
	if cardID == "" && cd == nil {
		cardID = st.lbShownCard
	}
	st.lbShownCard = cardID
	ww, wh := c.Size()
	closeLb := func() { st.lbCard, st.lbID = "", "" }
	ui.Overlay(c, func() {
		root := ui.Box(c.Key("bd-lb")).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		if open {
			root.Modal()
		} else {
			root.PassThrough()
		}
		d := bdDlgIn
		if !open {
			d = bdDlgOut
		}
		v := st.lbPres.progress(root, open, d, bdEaseOut)
		if open {
			if root.OverlayShortcut(0, ui.KeyEscape) {
				closeLb()
			}
			if len(imgs) > 1 && root.OverlayShortcut(0, ui.KeyLeft) {
				st.lbID = imgs[(idx+len(imgs)-1)%len(imgs)].ID
			}
			if len(imgs) > 1 && root.OverlayShortcut(0, ui.KeyRight) {
				st.lbID = imgs[(idx+1)%len(imgs)].ID
			}
		}
		root.Children(func() {
			back := ui.Box(c.Key("veil")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(ui.RGBA(0, 0, 0, .82*v))
			if open && back.Clicked() {
				closeLb()
			}
			full := a.bdPic(st, bdFileURL(cardID, x.ID, 0))
			src := full.src
			if src == nil {
				src = a.bdPic(st, bdFileURL(cardID, x.ID, 1024)).src
			}
			maxW, maxH := ww-96, wh-120
			w, h := maxW, maxH
			if src != nil {
				iw, ih := ui.ImageSize(src)
				if iw > 0 && ih > 0 {
					s := min(maxW/float32(iw), maxH/float32(ih), 1)
					if full.src == nil { // a thumbnail stands in: its shape, at the size the file will have
						s = min(maxW/float32(iw), maxH/float32(ih))
					}
					w, h = float32(iw)*s, float32(ih)*s
				}
			}
			img := ui.Box(c.Key("pic")).Absolute().Left((ww-w)/2).Top((wh-h)/2-8).Size(w, h).Radius(radiusMd).Clip().TransformOrigin(.5, .5).PassThrough()
			if v < 1 {
				sc := .95 + .05*v
				img.Opacity(v).Scale(sc, sc)
			}
			img.Children(func() {
				if src != nil {
					ui.Image(c, src).Absolute().Left(0).Top(0).Right(0).Bottom(0).Fit(ui.Contain)
				} else if !full.failed {
					ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						hdcSpin(c, 18, ui.RGBA(255, 255, 255, .8))
					})
				}
			})
			caption := x.Name
			if len(imgs) > 1 {
				caption = strconv.Itoa(idx+1) + " / " + strconv.Itoa(len(imgs)) + "  ·  " + caption
			}
			ui.Text(c.Key("cap"), caption).Absolute().Left(48).Right(48).Bottom(22).FontSize(textSm).LineHeight(lhSm).
				TextColor(ui.RGBA(255, 255, 255, .75*v)).TextAlign(ui.Center).SingleLine().Ellipsis("…").PassThrough()
			g := ghostIcon{w: 32, radius: 8, icon: 16, fg: ui.RGBA(255, 255, 255, .75), hoverFg: ui.RGBA(255, 255, 255, 1)}
			cb := g.build(c.Key("close"), p, apIX, i18n.T("common.close", "Close"))
			cb.Absolute().Top(14).Right(14).Opacity(v)
			if open && cb.Clicked() {
				closeLb()
			}
			if len(imgs) > 1 && open {
				pb := g.build(c.Key("prev"), p, apIChevronLeft, i18n.T("board.files.prev", "Previous"))
				pb.Absolute().Left(14).Top(wh/2 - 16)
				if pb.Clicked() {
					st.lbID = imgs[(idx+len(imgs)-1)%len(imgs)].ID
				}
				nb := g.build(c.Key("next"), p, apIChevronRight, i18n.T("board.files.next", "Next"))
				nb.Absolute().Right(14).Top(wh/2 - 16)
				if nb.Clicked() {
					st.lbID = imgs[(idx+1)%len(imgs)].ID
				}
			}
		})
	})
}
