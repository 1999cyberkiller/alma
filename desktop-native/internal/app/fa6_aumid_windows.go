//go:build windows

package app

import (
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

// Electron Alma runs as AppUserModelID me.cyberkiller1999.astra.desk
// (app.setAppUserModelId), the ID electron-builder writes into its
// shortcuts; the taskbar groups the app's windows with its pinned button,
// and toasts are attributed, by that ID. MyGo leaves the ID to the shell,
// which derives one from the executable's path, so the shortcuts Electron
// left (the takeover keeps them) and the native app's windows were two
// taskbar buttons. Fa6WindowsIdentity writes the ID into the shortcuts
// that start this executable (Start menu, desktop, taskbar pins: the
// installer's CreateShortCut writes none) and, once the Start menu
// shortcut carries it, sets it on the process, before any window. Without
// such a shortcut (a zip or a development build) the process keeps the
// shell's ID: toasts of an ID no shortcut has are dropped.

const fa6AppUserModelID = "me.cyberkiller1999.astra.desk"

type fa6GUID struct {
	d1     uint32
	d2, d3 uint16
	d4     [8]byte
}

type fa6PropertyKey struct {
	fmtid fa6GUID
	pid   uint32
}

// fa6PropVariant is a PROPVARIANT holding a string (VT_LPWSTR).
type fa6PropVariant struct {
	vt       uint16
	_        [3]uint16
	val      uintptr
	_padding uintptr
}

var (
	fa6CLSIDShellLink    = fa6GUID{0x00021401, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	fa6IIDShellLinkW     = fa6GUID{0x000214f9, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	fa6IIDPersistFile    = fa6GUID{0x0000010b, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	fa6IIDPropertyStore  = fa6GUID{0x886d8eeb, 0x8cf2, 0x4446, [8]byte{0x8d, 0x02, 0xcd, 0xba, 0x1d, 0xbd, 0xcf, 0x99}}
	fa6PKeyAppUserModeID = fa6PropertyKey{fa6GUID{0x9f4c2855, 0x9f79, 0x4b39, [8]byte{0xa8, 0xd0, 0xe1, 0xd4, 0x2d, 0xe1, 0xd5, 0xf3}}, 5}

	fa6Ole32            = syscall.NewLazyDLL("ole32.dll")
	fa6CoInitializeEx   = fa6Ole32.NewProc("CoInitializeEx")
	fa6CoUninitialize   = fa6Ole32.NewProc("CoUninitialize")
	fa6CoCreateInstance = fa6Ole32.NewProc("CoCreateInstance")
	fa6PropVariantClear = fa6Ole32.NewProc("PropVariantClear")
	fa6Shell32          = syscall.NewLazyDLL("shell32.dll")
	fa6SetProcessAUMID  = fa6Shell32.NewProc("SetCurrentProcessExplicitAppUserModelID")
	fa6SHGetFolderPathW = fa6Shell32.NewProc("SHGetFolderPathW")
	fa6SHChangeNotify   = fa6Shell32.NewProc("SHChangeNotify")
	fa6IdentityApplied  bool // the process has the ID (e2e and logs)
)

// Fa6WindowsIdentity stamps the shortcuts and sets the process's
// AppUserModelID; main calls it before the first window. It waits at most
// 2 s for the shortcuts (Explorer may hold a new one open).
func Fa6WindowsIdentity() {
	if os.Getenv("ALMA_FA6_NO_AUMID") == "1" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	done := make(chan bool, 1)
	go func() {
		// A COM apartment of its own: the main thread's is MyGo's.
		runtime.LockOSThread()
		if r, _, _ := fa6CoInitializeEx.Call(0, 2); int32(r) >= 0 { // COINIT_APARTMENTTHREADED
			defer fa6CoUninitialize.Call()
		}
		done <- fa6StampShortcuts(exe)
	}()
	select {
	case ok := <-done:
		if ok {
			id, _ := syscall.UTF16PtrFromString(fa6AppUserModelID)
			if r, _, _ := fa6SetProcessAUMID.Call(uintptr(unsafe.Pointer(id))); int32(r) >= 0 {
				fa6IdentityApplied = true
			}
		}
	case <-time.After(2 * time.Second):
	}
}

// fa6StampShortcuts writes the ID into the shortcuts to exe and reports
// whether one in the Start menu has it.
func fa6StampShortcuts(exe string) bool {
	startMenu := false
	dirs := []string{fa6Folder("Programs", 0x02), fa6Folder("Desktop", 0x10)} // CSIDL_PROGRAMS, CSIDL_DESKTOPDIRECTORY
	if appData := fa6Folder("AppData", 0x1a); appData != "" {                 // CSIDL_APPDATA
		dirs = append(dirs, filepath.Join(appData, `Microsoft\Internet Explorer\Quick Launch\User Pinned\TaskBar`))
	}
	for i, dir := range dirs {
		if dir == "" {
			continue
		}
		links, _ := filepath.Glob(filepath.Join(dir, "*.lnk"))
		if len(links) > 400 {
			links = links[:400]
		}
		for _, l := range links {
			if fa6StampShortcut(l, exe) && i == 0 {
				startMenu = true
			}
		}
	}
	return startMenu
}

// fa6Folder is a shell folder of the user: as NSIS's $SMPROGRAMS and
// $DESKTOP, the User Shell Folders value expanded with this process's
// environment, else the shell's path by CSIDL, or "".
func fa6Folder(name string, csidl uintptr) string {
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Explorer\User Shell Folders`, registry.QUERY_VALUE); err == nil {
		v, _, err := k.GetStringValue(name)
		k.Close()
		if err == nil && v != "" {
			if x, err := registry.ExpandString(v); err == nil && filepath.IsAbs(x) {
				return x
			}
		}
	}
	buf := make([]uint16, 1024)
	if r, _, _ := fa6SHGetFolderPathW.Call(0, csidl, 0, 0, uintptr(unsafe.Pointer(&buf[0]))); int32(r) < 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}

// fa6Ptr is p, an address outside Go's heap, as a pointer.
func fa6Ptr(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

// fa6Call calls method i of the COM object obj. Pointers converted to
// uintptr in the call stay valid until it returns.
//
//go:uintptrescapes
func fa6Call(obj uintptr, i int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(fa6Ptr(obj))
	fn := *(*uintptr)(unsafe.Add(fa6Ptr(vtbl), uintptr(i)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

func fa6Release(obj uintptr) {
	if obj != 0 {
		fa6Call(obj, 2)
	}
}

// fa6StampShortcut gives the shortcut at path the app's ID when it starts
// exe, and reports whether it starts exe with the ID.
func fa6StampShortcut(path, exe string) bool {
	var link uintptr
	if r, _, _ := fa6CoCreateInstance.Call(uintptr(unsafe.Pointer(&fa6CLSIDShellLink)), 0, 1, uintptr(unsafe.Pointer(&fa6IIDShellLinkW)), uintptr(unsafe.Pointer(&link))); int32(r) < 0 || link == 0 {
		return false
	}
	defer fa6Release(link)
	var file uintptr
	if int32(fa6Call(link, 0, uintptr(unsafe.Pointer(&fa6IIDPersistFile)), uintptr(unsafe.Pointer(&file)))) < 0 || file == 0 {
		return false
	}
	defer fa6Release(file)
	p16, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	// IPersistFile::Load, STGM_READWRITE: a shortcut loaded read-only
	// refuses the property write (STG_E_ACCESSDENIED). One Explorer holds
	// open is read only, to see whether it has the ID already.
	if int32(fa6Call(file, 5, uintptr(unsafe.Pointer(p16)), 2)) < 0 &&
		int32(fa6Call(file, 5, uintptr(unsafe.Pointer(p16)), 0)) < 0 {
		return false
	}
	target := make([]uint16, 1024)
	if int32(fa6Call(link, 3, uintptr(unsafe.Pointer(&target[0])), uintptr(len(target)), 0, 0)) < 0 { // IShellLinkW::GetPath
		return false
	}
	if !fa6SamePath(syscall.UTF16ToString(target), exe) {
		return false
	}
	var store uintptr
	if int32(fa6Call(link, 0, uintptr(unsafe.Pointer(&fa6IIDPropertyStore)), uintptr(unsafe.Pointer(&store)))) < 0 || store == 0 {
		return false
	}
	defer fa6Release(store)
	if fa6ShortcutID(store) == fa6AppUserModelID {
		return true
	}
	id, _ := syscall.UTF16PtrFromString(fa6AppUserModelID)
	pv := fa6PropVariant{vt: 31, val: uintptr(unsafe.Pointer(id))}                                                  // VT_LPWSTR
	if int32(fa6Call(store, 6, uintptr(unsafe.Pointer(&fa6PKeyAppUserModeID)), uintptr(unsafe.Pointer(&pv)))) < 0 { // SetValue
		return false
	}
	runtime.KeepAlive(id)
	if int32(fa6Call(store, 7)) < 0 { // Commit
		return false
	}
	// Explorer opens a new shortcut for a few seconds, not sharing it.
	for try := 0; ; try++ {
		if int32(fa6Call(file, 6, uintptr(unsafe.Pointer(p16)), 1)) >= 0 { // IPersistFile::Save
			break
		}
		if try == 8 {
			return false
		}
		time.Sleep(150 * time.Millisecond)
	}
	fa6SHChangeNotify.Call(0x2000, 0x5, uintptr(unsafe.Pointer(p16)), 0) // SHCNE_UPDATEITEM, SHCNF_PATHW
	log.Printf("shortcut %s: AppUserModelID %s", path, fa6AppUserModelID)
	return true
}

// fa6ShortcutID is the AppUserModelID in a shortcut's property store.
func fa6ShortcutID(store uintptr) string {
	var pv fa6PropVariant
	if int32(fa6Call(store, 5, uintptr(unsafe.Pointer(&fa6PKeyAppUserModeID)), uintptr(unsafe.Pointer(&pv)))) < 0 { // GetValue
		return ""
	}
	defer fa6PropVariantClear.Call(uintptr(unsafe.Pointer(&pv)))
	if pv.vt != 31 || pv.val == 0 {
		return ""
	}
	return fa6UTF16At(pv.val)
}

// fa6UTF16At reads the NUL-terminated UTF-16 string at p.
func fa6UTF16At(p uintptr) string {
	n := 0
	for n < 4096 && *(*uint16)(unsafe.Add(fa6Ptr(p), n*2)) != 0 {
		n++
	}
	return syscall.UTF16ToString(unsafe.Slice((*uint16)(fa6Ptr(p)), n))
}

func fa6SamePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if p, err := filepath.EvalSymlinks(a); err == nil {
		a = p
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// Fa6ProcessAppUserModelID is the process's explicit AppUserModelID, or ""
// (Alma --self-test --aumid).
func Fa6ProcessAppUserModelID() string {
	get := fa6Shell32.NewProc("GetCurrentProcessExplicitAppUserModelID")
	var p uintptr
	if r, _, _ := get.Call(uintptr(unsafe.Pointer(&p))); int32(r) < 0 || p == 0 {
		return ""
	}
	defer syscall.NewLazyDLL("ole32.dll").NewProc("CoTaskMemFree").Call(p)
	return fa6UTF16At(p)
}
