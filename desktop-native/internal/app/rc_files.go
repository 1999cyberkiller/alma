package app

// A remote chat's files are on its computer: what a message, a workspace
// or an attachment names is a path there. These read, open and reveal it
// through that computer's server (GET /api/files-abs-binary), and send
// this computer's files to it (POST /api/attachments/file) instead of
// naming a path it can't see. For this computer's chat they are the
// plain disk and shell calls.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// rcFileMax is the most a remote file read into memory or sent in one
// request carries (the server's attachment limit, and the tunnel's body
// cap). A file fetched to be opened goes to the disk and has no such limit
// (api.DownloadFile).
const rcFileMax = 50 << 20

// rcUploadMax is the most a file sent to a remote chat may be: one over
// rcChunkFrom goes in chunks (api.CmpUploadFileChunks), which the remote
// computer takes up to 8 GB of (Discord: GuanM — a file over 50 MB could
// not be sent at all).
const (
	rcUploadMax = 8 << 30
	rcChunkFrom = 8 << 20
)

// rcAbsURL is the server route that reads the absolute path p on the
// chat's computer.
func rcAbsURL(c *api.Client, p string) string {
	return c.Base + "/api/files-abs-binary?path=" + url.QueryEscape(p)
}

// rcIsAbs reports whether p is absolute on either kind of computer (the
// remote one may not be this one's OS).
func rcIsAbs(p string) bool {
	return strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\\`) ||
		(len(p) > 2 && p[1] == ':' && (p[2] == '/' || p[2] == '\\'))
}

// rcJoin joins a relative rel to the directory dir of the chat's computer,
// with that computer's separator.
func rcJoin(dir, rel string) string {
	sep := "/"
	if !strings.HasPrefix(dir, "/") && strings.Contains(dir, `\`) {
		sep = `\`
		rel = strings.ReplaceAll(rel, "/", `\`)
	}
	return strings.TrimRight(dir, `/\`) + sep + strings.TrimLeft(rel, `/\`)
}

// rcSide is the computer a path names: the remote chat's, a remote herdr
// pane's (hd_art.go artSide / hdcSide), or this one (remote false).
type rcSide struct {
	remote bool
	cl     *api.Client
	host   string // its host id, for the local copy's place
	name   string // its name, for errors
}

// rcSide is the chat's computer: a remote chat's, else this one.
func (a *App) rcSide() rcSide {
	if !a.rcRemote() {
		return rcSide{}
	}
	return rcSide{remote: true, cl: a.client, host: a.rcHostID(), name: a.rcHostName()}
}

// rcReadFile reads the file p names on the chat's computer.
func (a *App) rcReadFile(ctx context.Context, p string) ([]byte, error) {
	return a.sideReadFile(ctx, a.rcSide(), p)
}

func (a *App) sideReadFile(ctx context.Context, sd rcSide, p string) ([]byte, error) {
	if !sd.remote {
		return os.ReadFile(p)
	}
	c := sd.cl
	if c == nil {
		return nil, os.ErrNotExist
	}
	return c.ArtFetchBytes(ctx, rcAbsURL(c, p), rcFileMax)
}

// rcBase is the last element of a path of either kind of computer.
func rcBase(p string) string {
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// rcLocalCopy downloads the remote file p into this computer's cache,
// where the system can open or show it; the same file goes to the same
// place, so opening it twice does not pile up copies.
func (a *App) rcLocalCopy(p string) (string, error) { return a.sideLocalCopy(a.rcSide(), p) }

func (a *App) sideLocalCopy(sd rcSide, p string) (string, error) {
	sum := sha256.Sum256([]byte(sd.host + "\x00" + p))
	dir := filepath.Join(os.TempDir(), "astra-app-remote", hex.EncodeToString(sum[:8]))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := rcBase(p)
	if name == "" || name == "." || name == ".." {
		name = "file"
	}
	out := filepath.Join(dir, name)
	if !sd.remote {
		b, err := os.ReadFile(p)
		if err != nil {
			return "", err
		}
		return out, os.WriteFile(out, b, 0o600)
	}
	if sd.cl == nil {
		return "", os.ErrNotExist
	}
	return out, sd.cl.DownloadFile(a.ctx, rcAbsURL(sd.cl, p), out)
}

// rcOpenPath opens the file p in the system's app for it: a remote chat's
// file is fetched first.
func (a *App) rcOpenPath(p string) error { return a.sideOpenPath(a.rcSide(), p) }

func (a *App) sideOpenPath(sd rcSide, p string) error {
	if webFileUI {
		a.webDownloadPath(sd, p)
		return nil
	}
	if !sd.remote {
		return mygo.Shell.OpenPath(p)
	}
	go func() {
		local, err := a.sideLocalCopy(sd, p)
		if err != nil {
			a.update(func() { a.sideFileError(sd, p, err) })
			return
		}
		a.update(func() { _ = mygo.Shell.OpenPath(local) })
	}()
	return nil
}

// rcReveal shows the file p in Finder / Explorer: a remote chat's file as
// its fetched copy.
func (a *App) rcReveal(p string) { a.sideReveal(a.rcSide(), p) }

func (a *App) sideReveal(sd rcSide, p string) {
	if webFileUI {
		a.webDownloadPath(sd, p)
		return
	}
	if !sd.remote {
		mygo.Shell.ShowItemInFolder(p)
		return
	}
	go func() {
		local, err := a.sideLocalCopy(sd, p)
		if err != nil {
			a.update(func() { a.sideFileError(sd, p, err) })
			return
		}
		a.update(func() { mygo.Shell.ShowItemInFolder(local) })
	}()
}

func (a *App) rcFileError(p string, err error) { a.sideFileError(a.rcSide(), p, err) }

func (a *App) sideFileError(sd rcSide, p string, err error) {
	name := sd.name
	if !sd.remote {
		name = a.rcHostName()
	}
	a.showError(fmt.Sprintf(i18n.T("remoteChat.fileFailed", "Couldn't get %[1]q from %[2]s: %[3]v"), rcBase(p), name, err))
}

// rcAttachFile sends a file of this computer to the remote chat's
// computer, and attaches it there by the path it got.
func (a *App) rcAttachFile(key, path, name, mediaType string, size int64) {
	cl := a.client
	if cl == nil {
		return
	}
	if size > rcUploadMax {
		a.update(func() { a.showError(fmt.Sprintf("File %q exceeds 8GB limit", name)) })
		return
	}
	at := &cmpAtt{name: name, mediaType: mediaType, size: size, uploading: true}
	a.update(func() { a.cmpAppend(key, at) })
	go func() {
		up, err := rcUpload(a.ctx, cl, path, mediaType, name, size)
		a.update(func() {
			if err != nil || up.FilePath == "" {
				a.ux24Failed(key) // ux24_upload.go, before the removal could send it
				a.cmpRemoveAtt(key, at.id)
				if errors.Is(err, api.ErrCmpNoChunks) {
					host := a.rcHostName()
					if host == "" {
						host = "the other computer"
					}
					a.showError(fmt.Sprintf("File %q exceeds 50MB limit. Update Alma on %s to send bigger files.", name, host))
					return
				}
				a.showError(fmt.Sprintf("Failed to attach %q. Please try again.", name))
				return
			}
			at.filePath, at.uploading = up.FilePath, false
			a.ux24Landed(key)
		})
	}()
}

// rcUpload sends the file at path to the remote computer: a big one in
// chunks read straight off the disk, a small one (or a big-ish one to a
// host older than chunks) in one request.
func rcUpload(ctx context.Context, cl *api.Client, path, mediaType, name string, size int64) (api.CmpUploadedFile, error) {
	if size > rcChunkFrom {
		f, err := os.Open(path)
		if err != nil {
			return api.CmpUploadedFile{}, err
		}
		up, err := cl.CmpUploadFileChunks(ctx, f, size, name, nil)
		_ = f.Close()
		if !errors.Is(err, api.ErrCmpNoChunks) || size > rcFileMax {
			return up, err
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return api.CmpUploadedFile{}, err
	}
	return cl.CmpUploadFile(ctx, data, mediaType, name)
}
