package chromerelay

// Keeping the extension's folder up to date. The browser runs what is in the
// stable folder (extensionDir), a copy Alma put there once, so a newer Alma
// writes its own over it, and the extension reads itself again (greet).

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// gone are files an earlier version had and this one doesn't.
var gone = []string{"options.html", "options.js"}

// RefreshExtension brings a folder Alma put on disk before up to the
// extension this one carries, when that isn't older, and its config.json to
// this server. A folder that isn't there is left so: it is written when the
// user is shown it.
func (h *Hub) RefreshExtension(ctx context.Context) { h.refreshExtension(ctx) }

func (h *Hub) refreshExtension(ctx context.Context) {
	h.refreshMu.Lock()
	defer h.refreshMu.Unlock()
	stable, err := h.stablePath()
	if err != nil || h.cfg.ExtensionSource == nil || !exists(filepath.Join(stable, "manifest.json")) {
		return
	}
	source, err := h.cfg.ExtensionSource(ctx)
	if err != nil || !exists(filepath.Join(source, "manifest.json")) || older(folderVersion(source), folderVersion(stable)) {
		return
	}
	if err := syncFolder(source, stable); err != nil {
		h.cfg.Logf("[ChromeRelay] extension folder: %v", err)
		return
	}
	for _, f := range gone {
		if !exists(filepath.Join(source, f)) {
			os.Remove(filepath.Join(stable, f))
		}
	}
	h.refreshConfig(ctx, filepath.Join(stable, "config.json"))
}

// refreshConfig points the extension at this server, unless it points at
// another that answers: two Almas on one computer don't take it from each
// other.
func (h *Hub) refreshConfig(ctx context.Context, p string) {
	port := h.port()
	old, _ := os.ReadFile(p)
	var c struct {
		Port int `json:"port"`
	}
	if json.Unmarshal(old, &c) == nil && c.Port > 0 && c.Port != port {
		if conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(c.Port)), time.Second); err == nil {
			conn.Close()
			return
		}
	}
	b := h.configFile(ctx, port)
	if !bytes.Equal(old, b) {
		if err := replaceFile(p, b, 0o600); err != nil {
			h.cfg.Logf("[ChromeRelay] extension config: %v", err)
		}
	}
}

func (h *Hub) port() int {
	if h.cfg.PublicPort > 0 {
		return h.cfg.PublicPort
	}
	return 24001
}

// configFile is config.json's text: where the extension finds Alma.
func (h *Hub) configFile(ctx context.Context, port int) []byte {
	cfg := jsonx.NewObject()
	cfg.Set("port", float64(port))
	cfg.Set("token", h.Token(ctx))
	return jsonx.MarshalIndent(cfg, "  ")
}

// syncFolder writes the files of src that differ in dest, the manifest last:
// a browser that starts in the middle finds a version whose files are there.
func syncFolder(src, dest string) error {
	var manifest []byte
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dest, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o777)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if old, err := os.ReadFile(to); err == nil && bytes.Equal(old, b) {
			return nil
		}
		if rel == "manifest.json" {
			manifest = b
			return nil
		}
		return replaceFile(to, b, 0o644)
	})
	if err == nil && manifest != nil {
		err = replaceFile(filepath.Join(dest, "manifest.json"), manifest, 0o644)
	}
	return err
}

// replaceFile writes p in one step, so nobody reads half of it.
func replaceFile(p string, b []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(p), ".alma-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, mode)
	}
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// folderVersion is the version of the extension in dir ("" for none).
func folderVersion(dir string) string {
	var m struct {
		Version string `json:"version"`
	}
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil || json.Unmarshal(b, &m) != nil {
		return ""
	}
	return m.Version
}

// unpackedID is the id Chrome gives an extension loaded unpacked from dir:
// the first 16 bytes of its real path's SHA-256, each half a letter from a.
// On Windows the path is UTF-16 with the drive's letter in capitals.
func unpackedID(dir string) string {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	raw := []byte(dir)
	if runtime.GOOS == "windows" {
		if len(dir) > 1 && dir[1] == ':' {
			dir = strings.ToUpper(dir[:1]) + dir[1:]
		}
		raw = raw[:0]
		for _, u := range utf16.Encode([]rune(dir)) {
			raw = append(raw, byte(u), byte(u>>8))
		}
	}
	sum := sha256.Sum256(raw)
	var id strings.Builder
	for _, b := range sum[:16] {
		id.WriteByte('a' + b>>4)
		id.WriteByte('a' + b&15)
	}
	return id.String()
}
