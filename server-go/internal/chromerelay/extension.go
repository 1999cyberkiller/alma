package chromerelay

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
)

// relayError is an Error with Node's optional `code` (an fs error's errno
// name, or the launch errors' own codes).
type relayError struct {
	msg  string
	code string
}

func (e *relayError) Error() string { return e.msg }

// errCode is error.code (empty: undefined).
func errCode(err error) string {
	var re *relayError
	if errors.As(err, &re) {
		return re.code
	}
	return ""
}

var errnoNames = map[syscall.Errno][2]string{
	syscall.ENOENT:  {"ENOENT", "no such file or directory"},
	syscall.EEXIST:  {"EEXIST", "file already exists"},
	syscall.ENOTDIR: {"ENOTDIR", "not a directory"},
	syscall.EISDIR:  {"EISDIR", "illegal operation on a directory"},
	syscall.EACCES:  {"EACCES", "permission denied"},
	syscall.EPERM:   {"EPERM", "operation not permitted"},
	syscall.ENOSPC:  {"ENOSPC", "no space left on device"},
	syscall.EROFS:   {"EROFS", "read-only file system"},
	syscall.ELOOP:   {"ELOOP", "too many symbolic links encountered"},
	syscall.EMFILE:  {"EMFILE", "too many open files"},
	syscall.EBUSY:   {"EBUSY", "resource busy or locked"},
}

// fsError is Node's fs error text: `CODE: description, syscall 'path'`
// (copyfile adds ` -> 'dest'`).
func fsError(err error, syscallName, path, dest string) error {
	code, desc := "UNKNOWN", "unknown error"
	var errno syscall.Errno
	if errors.As(err, &errno) {
		if n, ok := errnoNames[errno]; ok {
			code, desc = n[0], n[1]
		} else {
			desc = errno.Error()
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		code, desc = "ENOENT", "no such file or directory"
	} else if errors.Is(err, fs.ErrExist) {
		code, desc = "EEXIST", "file already exists"
	} else if errors.Is(err, fs.ErrPermission) {
		code, desc = "EACCES", "permission denied"
	}
	msg := code + ": " + desc + ", " + syscallName + " '" + path + "'"
	if dest != "" {
		msg += " -> '" + dest + "'"
	}
	return &relayError{msg: msg, code: code}
}

// exists is existsSync.
func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func (h *Hub) home() (string, error) {
	if h.cfg.Home != nil {
		return h.cfg.Home()
	}
	return os.UserHomeDir()
}

// stablePath is appDirs' chromeExtensionDir().
func (h *Hub) stablePath() (string, error) {
	home, err := h.home()
	if err != nil {
		return "", err
	}
	return extensionDir(runtime.GOOS, home, h.cfg.DataDir), nil
}

// extensionDir is chromeExtensionDir (electron/appDirs.ts): ~/astra-app/chrome-extension
// on macOS and Windows; elsewhere that folder only when an earlier copy
// left its manifest.json there, else <userData>/chrome-extension.
func extensionDir(goos, home, dataDir string) string {
	legacy := filepath.Join(home, "astra-app", "chrome-extension")
	if goos == "darwin" || goos == "windows" || dataDir == "" || exists(filepath.Join(legacy, "manifest.json")) {
		return legacy
	}
	return filepath.Join(dataDir, "chrome-extension")
}

// ExtensionPath is getExtensionPath(): the stable folder, copied there
// first when it has no manifest.json.
func (h *Hub) ExtensionPath(ctx context.Context) (string, error) {
	stable, err := h.stablePath()
	if err != nil {
		return "", err
	}
	if !exists(filepath.Join(stable, "manifest.json")) {
		if _, err := h.CopyExtension(ctx, h.port()); err != nil {
			return "", err
		}
	}
	return stable, nil
}

// CopyExtension is copyExtensionToStablePath(port): the bundled extension
// copied over the stable folder, then its config.json written.
func (h *Hub) CopyExtension(ctx context.Context, port int) (string, error) {
	stable, err := h.stablePath()
	if err != nil {
		return "", err
	}
	if h.cfg.ExtensionSource == nil {
		return "", errors.New("chromerelay: no extension source")
	}
	source, err := h.cfg.ExtensionSource(ctx)
	if err != nil {
		return "", err
	}
	if !exists(filepath.Join(source, "manifest.json")) {
		return "", errors.New("The Chrome extension is missing from this install (looked in " + source + ")")
	}
	if err := mkdirp(stable); err != nil {
		return "", err
	}
	if err := copyRecursive(source, stable); err != nil {
		return "", err
	}
	p := filepath.Join(stable, "config.json")
	if err := os.WriteFile(p, h.configFile(ctx, port), 0o666); err != nil {
		return "", fsError(err, "open", p, "")
	}
	return stable, nil
}

// mkdirp is mkdirSync(p, {recursive: true}).
func mkdirp(p string) error {
	if err := os.MkdirAll(p, 0o777); err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			if errors.Is(pe.Err, syscall.ENOTDIR) {
				// An existing file in the way: Node says EEXIST for the path.
				return fsError(syscall.EEXIST, "mkdir", p, "")
			}
			return fsError(pe.Err, "mkdir", p, "")
		}
		return fsError(err, "mkdir", p, "")
	}
	return nil
}

func copyRecursive(src, dest string) error {
	if !exists(dest) {
		if err := mkdirp(dest); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return fsError(unwrapPath(err), "scandir", src, "")
	}
	for _, e := range entries {
		s := filepath.Join(src, e.Name())
		d := filepath.Join(dest, e.Name())
		if e.IsDir() { // Dirent.isDirectory(): a symlink is not
			if err := copyRecursive(s, d); err != nil {
				return err
			}
			continue
		}
		if err := copyFile(s, d); err != nil {
			return fsError(unwrapPath(err), "copyfile", s, d)
		}
	}
	return nil
}

func unwrapPath(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// copyFile is copyFileSync: dest overwritten, with the source's mode.
func copyFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if st.IsDir() {
		return syscall.EISDIR
	}
	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, st.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chmod(dest, st.Mode().Perm())
}

// browsers is the launch's candidate lists for this OS.
func (h *Hub) browsers() (loadable, branded []string) {
	home, _ := h.home()
	switch runtime.GOOS {
	case "darwin":
		loadable = []string{
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			filepath.Join(home, "Applications", "Chromium.app", "Contents", "MacOS", "Chromium"),
			"/Applications/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing",
			filepath.Join(home, "Applications", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing"),
		}
		branded = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary",
			filepath.Join(home, "Applications", "Google Chrome.app", "Contents", "MacOS", "Google Chrome"),
		}
	case "windows":
		local := os.Getenv("LOCALAPPDATA")
		pf := os.Getenv("PROGRAMFILES")
		if pf == "" {
			pf = `C:\Program Files`
		}
		pf86 := os.Getenv("PROGRAMFILES(X86)")
		if pf86 == "" {
			pf86 = `C:\Program Files (x86)`
		}
		loadable = []string{filepath.Join(local, "Chromium", "Application", "chrome.exe")}
		branded = []string{
			filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(pf86, "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(local, "Google", "Chrome", "Application", "chrome.exe"),
		}
	default:
		loadable = []string{"/usr/bin/chromium", "/usr/bin/chromium-browser", "/snap/bin/chromium"}
		branded = []string{"/usr/bin/google-chrome", "/usr/bin/google-chrome-stable"}
	}
	return loadable, branded
}

// loadable is the installed Chromium that honors --load-extension, or "".
func (h *Hub) loadable() string {
	loadable, _ := h.browsers()
	for _, p := range loadable {
		if exists(p) {
			return p
		}
	}
	return ""
}

// Launch is launchChromeWithExtension(): a Chromium build that still
// honors --load-extension, started with the stable folder.
func (h *Hub) Launch(ctx context.Context) error {
	browser := h.loadable()
	if browser == "" {
		_, branded := h.browsers()
		for _, p := range branded {
			if exists(p) {
				return &relayError{msg: "Google Chrome no longer loads extensions from the command line; install it with Load unpacked", code: "LOAD_EXTENSION_UNSUPPORTED"}
			}
		}
		return &relayError{msg: "Could not find Chrome installation", code: "CHROME_NOT_FOUND"}
	}
	ext, err := h.CopyExtension(ctx, h.port())
	if err != nil {
		return err
	}
	launch := h.cfg.Launch
	if launch == nil {
		launch = startDetached
	}
	// execFile's callback ignores the browser's exit and a failed spawn.
	_ = launch(browser, "--load-extension="+ext)
	return nil
}

func startDetached(path string, args ...string) error {
	cmd := exec.Command(path, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
