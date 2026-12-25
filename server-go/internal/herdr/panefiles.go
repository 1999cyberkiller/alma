package herdr

// B62: the pane's folder for the phone to browse, read-only —
// GET /api/herdr/files, /api/herdr/files/content and /api/herdr/files/binary
// in electron/herdr/index.ts. The folder is the pane's cwd in the hub's
// snapshot (asked of Node); the containment check, the tree, the text
// preview and the bytes are Go's.
//
// G312: Node mounts no herdr route while Go runs herdr (ALMA_GO_HERDR=1),
// so every defer here was a 404. One folder at a time (`dir`, which the
// iOS and Android file browsers always send), a remote host's tree, the
// 500s with Node's fs error text and any file extension are Go's now.

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/workspaces"
)

// PaneCwd is herdr's cwdOf(pane) in Node (nodebridge.Client.HerdrPaneCwd):
// "" when the pane has no folder, found=false before Node registered the
// herdr routes.
type PaneCwd func(ctx context.Context, pane string) (cwd string, found bool, err error)

// paneQuery is query() for routes that read req.query values with
// String(): a bracketed key (qs makes it an object) is left to Node.
// normalizePaneRef strips a leading "herdr:" ref prefix (as `astra-app legion status`
// and `astra-app lead` print, e.g. "herdr:hc:t1") so callers can pass either form.
func normalizePaneRef(p string) string {
	return strings.TrimPrefix(p, "herdr:")
}

func paneQuery(r *http.Request) (map[string]string, bool) {
	q, ok := query(r)
	if !ok {
		return nil, false
	}
	for k := range q {
		if strings.ContainsAny(k, "[]") {
			return nil, false
		}
	}
	if p, ok := q["pane"]; ok && strings.HasPrefix(p, "herdr:") {
		q["pane"] = normalizePaneRef(p)
	}
	return q, true
}

// realpath is fs.realpathSync.
func realpath(p string) (string, bool) {
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", false
	}
	a, err := filepath.Abs(r)
	return a, err == nil
}

// paneFilePath is paneFilePath in electron/herdr/files.ts: the real path
// of rel inside root, "" when it is missing or leads out.
func paneFilePath(root, rel string) string {
	realRoot, ok := realpath(root)
	if !ok {
		return ""
	}
	rel = strings.TrimLeft(rel, "/")
	p := rel
	if !filepath.IsAbs(rel) {
		p = filepath.Join(realRoot, rel)
	}
	real, ok := realpath(p)
	if !ok {
		return ""
	}
	if real == realRoot {
		return real
	}
	prefix := realRoot
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	if strings.HasPrefix(real, prefix) {
		return real
	}
	return ""
}

// paneRoot is paneRoot(): the pane's folder, or a 404 sent (root "").
func (s *Service) paneRoot(w http.ResponseWriter, r *http.Request) (q map[string]string, root string, err error) {
	if s.PaneCwd == nil {
		return nil, "", httpx.ErrDefer
	}
	q, ok := paneQuery(r)
	if !ok {
		return nil, "", httpx.ErrDefer
	}
	cwd, found, err := s.PaneCwd(r.Context(), q["pane"])
	if err != nil || !found {
		return nil, "", httpx.ErrDefer
	}
	if cwd == "" {
		httpx.Error(w, r, http.StatusNotFound, "no folder for this pane")
		return nil, "", nil
	}
	return q, cwd, nil
}

// paneFail is the routes' catch: 500 {error: err.message}.
func paneFail(w http.ResponseWriter, r *http.Request, msg string) error {
	httpx.Error(w, r, http.StatusInternalServerError, msg)
	return nil
}

func (s *Service) paneFiles(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, root, err := s.paneRoot(w, r)
	if err != nil || root == "" {
		return err
	}
	real := paneFilePath(root, "")
	if real == "" {
		httpx.Error(w, r, http.StatusNotFound, "folder not found")
		return nil
	}
	showHidden := q["showHiddenFiles"] == "true"
	// `dir`: that one folder's entries, read as the phone opens it, its
	// subfolders' children left empty (Discord: xsw). The answer echoes
	// dir, so a phone knows a whole tree came back from an older Alma.
	dir, oneLevel := q["dir"]
	start, depth := "", -1
	if oneLevel {
		start, depth = strings.Trim(strings.ReplaceAll(dir, `\`, "/"), "/"), 1
		folder := paneFilePath(root, start)
		if st, err := os.Stat(folder); folder == "" || err != nil || !st.IsDir() {
			httpx.Error(w, r, http.StatusNotFound, "folder not found")
			return nil
		}
	}
	var files any
	if host := s.remoteHost(r.Context(), real); host != "" && start == "" {
		// A remote host's workspace: its daemon walks the whole tree.
		if s.RemoteTree == nil {
			return httpx.ErrDefer
		}
		if files, err = s.RemoteTree(r.Context(), host, real, showHidden); err != nil {
			return paneFail(w, r, err.Error())
		}
	} else {
		tree, err := workspaces.TreeAt(real, start, showHidden, depth)
		if err != nil {
			var pe *fs.PathError
			if errors.As(err, &pe) {
				return paneFail(w, r, nodeFSError(err, "scandir", pe.Path).msg)
			}
			return paneFail(w, r, err.Error())
		}
		files = tree
	}
	o := obj("files", files, "root", root)
	if oneLevel {
		o.Set("dir", start)
	}
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// remoteHost is resolveHostIdForPath: "" for a local folder, and when the
// database cannot say.
func (s *Service) remoteHost(ctx context.Context, p string) string {
	var db *sql.DB
	if s.DB != nil {
		db = s.DB()
	}
	if db == nil {
		return ""
	}
	host, _ := workspaces.RemoteHost(ctx, db, p)
	return host
}

func (s *Service) paneFileContent(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, root, err := s.paneRoot(w, r)
	if err != nil || root == "" {
		return err
	}
	file := paneFilePath(root, q["path"])
	if file == "" {
		httpx.Error(w, r, http.StatusNotFound, "File not found")
		return nil
	}
	vals := url.Values{}
	if v, ok := q["maxBytes"]; ok {
		vals.Set("maxBytes", v)
	}
	maxBytes, ok := workspaces.MaxBytesParam(vals)
	if !ok {
		return httpx.ErrDefer
	}
	res, err := workspaces.PreviewErr(file, maxBytes)
	switch {
	case err == nil:
		httpx.JSON(w, r, http.StatusOK, res)
		return nil
	case errors.Is(err, workspaces.ErrIsDir):
		httpx.Error(w, r, http.StatusBadRequest, "Path is a directory")
		return nil
	case errors.Is(err, httpx.ErrDefer):
		return httpx.ErrDefer // a pipe or device: Node would block reading it
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return paneFail(w, r, nodeFSError(err, pe.Op, pe.Path).msg)
	}
	return paneFail(w, r, err.Error())
}

const paneBinaryLimit = 50 * 1024 * 1024

func (s *Service) paneFileBinary(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	// Windows too (G310): Node mounts no herdr route while Go runs herdr.
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return httpx.ErrDefer
	}
	q, root, err := s.paneRoot(w, r)
	if err != nil || root == "" {
		return err
	}
	file := paneFilePath(root, q["path"])
	var st os.FileInfo
	if file != "" {
		st, _ = os.Stat(file)
	}
	if st == nil || !st.Mode().IsRegular() {
		httpx.Error(w, r, http.StatusNotFound, "File not found")
		return nil
	}
	if st.Size() > paneBinaryLimit {
		httpx.Error(w, r, http.StatusRequestEntityTooLarge, "Too large to preview")
		return nil
	}
	typ, ok := sendTypes[strings.ToLower(extname(file))]
	if !ok {
		typ = "application/octet-stream"
	}
	f, err := os.Open(file)
	if err == nil {
		defer f.Close()
		st, err = f.Stat()
	}
	if err != nil || !st.Mode().IsRegular() {
		httpx.Error(w, r, http.StatusNotFound, "File not found") // gone since
		return nil
	}
	serveStaticFile(w, r, f, st, typ, "no-store")
	return nil
}
