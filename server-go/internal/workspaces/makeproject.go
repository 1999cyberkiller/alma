package workspaces

// POST /api/workspaces/:id/make-project — Turn into project, Node's
// makeWorkspaceProject (electron/server.ts) and its file moves
// (electron/chat-folder-project.ts), mirrored.
//
// A chat started without a project works in a hidden folder of its own: a
// per-chat session workspace (~/Documents/Astra/<day>/<slug>, isSession) or a
// hidden temporary one. The same row becomes a listed project
// (isSession=false, isTemporary=false, showInList=true), so the chat's
// threads, id and files stay. With "path" the files move to that folder
// first (Discord: Lifesign — they stayed behind in the day folder): merged,
// a taken name getting " 2", " 3"… before its extension, nothing overwritten
// or deleted, what cannot move reported in "left". An old folder left empty
// becomes a link to the new one.

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// sessionScaffold is a session folder's outputs/work/tmp: empty ones are
// dropped rather than carried over.
var sessionScaffold = []string{"outputs", "work", "tmp"}

func (s *Service) makeProject(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	b, ok := body(r, raw, over)
	if !ok {
		return errDefer
	}
	ws, err := s.lookup(w, r, db)
	if err != nil || ws == nil {
		return err
	}
	session := ws.bool("isSession")
	if (!session && !ws.IsTemporary()) || ws.IsWorktree() {
		httpx.JSON(w, r, 409, obj("error", "This chat already has a project.", "code", "not_chat_folder", "workspace", ws.obj))
		return nil
	}
	var name *string
	if v := b.Val("name"); b.Has("name") && v != nil {
		n, _ := v.(string)
		n = jsonx.TrimJS(n)
		if n == "" {
			httpx.Error(w, r, 400, "Project name cannot be empty")
			return nil
		}
		name = &n
	}
	target := ws.Path()
	if v := b.Val("path"); b.Has("path") && v != nil && v != "" {
		p, ok := v.(string)
		if !ok || !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
			httpx.Error(w, r, 400, "Choose a folder")
			return nil
		}
		target = filepath.Clean(p)
	}
	moving := mustAbs(target) != mustAbs(ws.Path())
	moved, left := 0, []any{}
	if moving {
		if ws.RemoteHostID() != "" {
			httpx.Error(w, r, 400, "A remote chat's folder cannot move")
			return nil
		}
		existing, err := queryOne(r.Context(), db, `"path" = ? AND "remote_host_id" IS NULL`, target)
		if err != nil {
			return err
		}
		if existing != nil && existing.ID() != ws.ID() {
			httpx.JSON(w, r, 409, obj("error", "Workspace with this path already exists", "workspace", existing.obj))
			return nil
		}
		if msg := chatFolderTargetError(ws.Path(), target); msg != "" {
			httpx.Error(w, r, 400, msg)
			return nil
		}
		var drop []string
		if session {
			drop = sessionScaffold
		}
		res, err := moveChatFolder(ws.Path(), target, drop)
		if err != nil {
			httpx.Error(w, r, 500, "Failed to make a project: "+err.Error())
			return nil
		}
		moved = res.moved
		for _, l := range res.left {
			left = append(left, l)
		}
	}
	var cols []string
	var vals []any
	if moving {
		cols, vals = append(cols, "path"), append(vals, target)
	}
	if name != nil {
		cols, vals = append(cols, "name"), append(vals, *name)
	} else if moving {
		n := filepath.Base(target)
		if n == "" || n == "." || n == string(filepath.Separator) {
			n = target
		}
		cols, vals = append(cols, "name"), append(vals, n)
	}
	cols = append(cols, "is_session", "is_temporary", "show_in_list")
	vals = append(vals, 0, 0, 1)
	updated, err := updateRow(r.Context(), db, ws.ID(), cols, vals)
	if err != nil {
		return err
	}
	if updated == nil {
		httpx.Error(w, r, 404, "Workspace not found")
		return nil
	}
	httpx.JSON(w, r, 200, obj("workspace", updated.obj, "moved", moved, "left", left))
	s.effect("workspace_updated", updated.obj)
	return nil
}

// chatFolderTargetError is why dst cannot take src's files, "" when it can.
func chatFolderTargetError(src, dst string) string {
	a, b := mustAbs(src), mustAbs(dst)
	if strings.HasPrefix(b, a+string(filepath.Separator)) {
		return "Choose a folder outside the chat's folder"
	}
	if st, err := os.Lstat(b); err == nil && !st.IsDir() {
		return "Choose a folder, not a file"
	}
	return ""
}

type chatFolderMove struct {
	moved int
	left  []string // relative to the old folder, with /
}

// moveChatFolder moves everything in src into dst (created when missing),
// merging folders both have. When src ends up empty it is replaced by a
// link to dst, unless it sits inside dst. dropEmpty names top-level
// folders of src removed instead of carried over when empty. Only creating
// dst fails it.
func moveChatFolder(src, dst string, dropEmpty []string) (chatFolderMove, error) {
	var out chatFolderMove
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return out, err
	}
	if st, err := os.Lstat(src); err != nil || !st.IsDir() {
		return out, nil
	}
	drop := map[string]bool{}
	for _, n := range dropEmpty {
		drop[n] = true
	}
	mergeInto(src, dst, "", drop, &out)
	// No link from inside the new folder back to it (a project picked above
	// the day folder): that would be a loop.
	inside := strings.HasPrefix(mustAbs(src), mustAbs(dst)+string(filepath.Separator))
	if !inside && emptyDir(src) {
		if os.Remove(src) == nil {
			_ = os.Symlink(dst, src)
		}
	}
	return out, nil
}

func mergeInto(src, dst, rel string, drop map[string]bool, out *chatFolderMove) {
	ents, err := os.ReadDir(src) // sorted by name
	if err != nil {
		if rel != "" {
			out.left = append(out.left, rel)
		}
		return
	}
	for _, e := range ents {
		name := e.Name()
		s := filepath.Join(src, name)
		r := name
		if rel != "" {
			r = rel + "/" + name
		}
		st, err := os.Lstat(s)
		if err != nil {
			continue
		}
		if rel == "" && drop[name] && st.IsDir() && emptyDir(s) {
			_ = os.Remove(s)
			continue
		}
		d := filepath.Join(dst, name)
		dt, err := os.Lstat(d)
		if err != nil {
			if moveEntry(s, d) {
				out.moved++
			} else {
				out.left = append(out.left, r)
			}
			continue
		}
		if st.IsDir() && dt.IsDir() {
			mergeInto(s, d, r, drop, out)
			_ = os.Remove(s) // only when it was emptied
			continue
		}
		if name == ".DS_Store" {
			_ = os.Remove(s) // Finder's view state, the new folder has its own
			continue
		}
		if moveEntry(s, freeName(dst, name)) {
			out.moved++
		} else {
			out.left = append(out.left, r)
		}
	}
}

func emptyDir(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	names, err := f.Readdirnames(1)
	return err != nil && len(names) == 0
}

// freeName is dir/name, or dir/"name 2.ext"… when that is taken; a dotfile
// (".env") has no extension.
func freeName(dir, name string) string {
	p := filepath.Join(dir, name)
	if _, err := os.Lstat(p); err != nil {
		return p
	}
	ext := ""
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		ext = name[i:]
	}
	base := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		p = filepath.Join(dir, base+" "+strconv.Itoa(i)+ext)
		if _, err := os.Lstat(p); err != nil {
			return p
		}
	}
}

// moveEntry moves s to d (d does not exist). A move to another volume
// copies, then removes the original only once the copy is whole.
func moveEntry(s, d string) bool {
	err := os.Rename(s, d)
	if err == nil {
		return true
	}
	if !crossDevice(err) {
		return false
	}
	if err := copyAll(s, d); err != nil {
		_ = os.RemoveAll(d) // only the partial copy made here
		return false
	}
	_ = os.RemoveAll(s)
	return true
}

// crossDevice reports a rename that failed for crossing volumes (EXDEV;
// ERROR_NOT_SAME_DEVICE on Windows, which libuv maps to EXDEV for Node).
func crossDevice(err error) bool {
	if errors.Is(err, syscall.EXDEV) {
		return true
	}
	var errno syscall.Errno
	return runtime.GOOS == "windows" && errors.As(err, &errno) && errno == 17
}

// copyAll copies s to d: folders, regular files and links as they are.
func copyAll(s, d string) error {
	var paths []string // parents before their children
	if err := filepath.WalkDir(s, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		paths = append(paths, p)
		return nil
	}); err != nil {
		return err
	}
	for _, p := range paths {
		rel, _ := filepath.Rel(s, p)
		t := filepath.Join(d, rel)
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if err := os.Symlink(link, t); err != nil {
				return err
			}
		case info.IsDir():
			if err := os.Mkdir(t, info.Mode().Perm()); err != nil {
				return err
			}
		case info.Mode().IsRegular():
			if err := copyFile(p, t, info.Mode().Perm()); err != nil {
				return err
			}
		default:
			return errUnsupportedCopy
		}
	}
	return nil
}
