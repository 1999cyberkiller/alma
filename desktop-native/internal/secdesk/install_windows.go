//go:build windows

package secdesk

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// ExeName is the helper's file name, next to Alma.exe and in InstallDir.
const ExeName = "alma-screen.exe"

// InstallDir is where the service runs from: under Program Files, which
// only administrators can write. A SYSTEM service run from Alma's own
// per-user folder would let anything running as the user replace it.
func InstallDir() string {
	pf := os.Getenv("ProgramW6432")
	if pf == "" {
		pf = os.Getenv("ProgramFiles")
	}
	if pf == "" {
		pf = `C:\Program Files`
	}
	return filepath.Join(pf, "Astra Screen")
}

// Install (elevated): copy this executable to InstallDir, (re)create the
// service there, let services send Ctrl+Alt+Del, and start it.
func Install() error {
	src, err := os.Executable()
	if err != nil {
		return err
	}
	dir := InstallDir()
	dst := filepath.Join(dir, ExeName)
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect to the service manager: %w", err)
	}
	defer m.Disconnect()
	// Stop the running one so its file can be replaced.
	if s, err := m.OpenService(ServiceName); err == nil {
		stopService(s)
		s.Close()
	}
	if !strings.EqualFold(filepath.Clean(src), filepath.Clean(dst)) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := copyFile(src, dst); err != nil {
			return fmt.Errorf("copy %s: %w", dst, err)
		}
	}
	bin := syscall.EscapeArg(dst) + " service"
	s, err := m.OpenService(ServiceName)
	if err == nil {
		cfg, err := s.Config()
		if err == nil {
			cfg.BinaryPathName = bin
			cfg.StartType = mgr.StartAutomatic
			cfg.ServiceStartName = "LocalSystem"
			cfg.DisplayName = "Astra Screen"
			cfg.Description = "Lets Alma on your phone see and unlock this computer's lock screen and answer its security prompts."
			err = s.UpdateConfig(cfg)
		}
		if err != nil {
			s.Close()
			return fmt.Errorf("update the service: %w", err)
		}
	} else {
		s, err = m.CreateService(ServiceName, dst, mgr.Config{
			DisplayName:      "Astra Screen",
			Description:      "Lets Alma on your phone see and unlock this computer's lock screen and answer its security prompts.",
			StartType:        mgr.StartAutomatic,
			ServiceStartName: "LocalSystem",
		}, "service")
		if err != nil {
			return fmt.Errorf("create the service: %w", err)
		}
	}
	defer s.Close()
	_ = s.SetRecoveryActions([]mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: time.Second},
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}, 86400)
	allowSAS()
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return fmt.Errorf("start the service: %w", err)
	}
	return nil
}

// Uninstall (elevated): stop and delete the service and its folder.
func Uninstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if s, err := m.OpenService(ServiceName); err == nil {
		stopService(s)
		err := s.Delete()
		s.Close()
		if err != nil {
			return fmt.Errorf("delete the service: %w", err)
		}
	}
	dir := InstallDir()
	for i := 0; i < 20; i++ {
		if err := os.RemoveAll(dir); err == nil {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	return nil
}

func stopService(s *mgr.Service) {
	st, err := s.Control(svc.Stop)
	if err != nil {
		return
	}
	for deadline := time.Now().Add(10 * time.Second); st.State != svc.Stopped && time.Now().Before(deadline); {
		time.Sleep(200 * time.Millisecond)
		if st, err = s.Query(); err != nil {
			return
		}
	}
}

// allowSAS lets services send Ctrl+Alt+Del (SoftwareSASGeneration: 1
// services, 2 ease-of-access apps, 3 both), keeping what was allowed.
func allowSAS() {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("SoftwareSASGeneration")
	if err != nil {
		v = 0
	}
	if v&1 == 0 {
		_ = k.SetDWordValue("SoftwareSASGeneration", uint32(v|1))
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	// The old one may still be held a moment after its service stopped.
	for i := 0; ; i++ {
		err = os.Rename(tmp, dst)
		if err == nil || i == 20 {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	return err
}

// Installed says whether the service exists, and the version its
// executable answers Hello with is checked by Dial.
func Installed() bool {
	h, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false
	}
	defer windows.CloseServiceHandle(h)
	s, err := windows.OpenService(h, windows.StringToUTF16Ptr(ServiceName), windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return false
	}
	windows.CloseServiceHandle(s)
	return true
}

// servicePID is the running service's process id (0: not running). Users
// may query a service's status, and nobody can make the SCM report a
// rogue process: Dial checks the pipe's server against it.
func servicePID() uint32 {
	h, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return 0
	}
	defer windows.CloseServiceHandle(h)
	s, err := windows.OpenService(h, windows.StringToUTF16Ptr(ServiceName), windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return 0
	}
	defer windows.CloseServiceHandle(s)
	var st windows.SERVICE_STATUS_PROCESS
	var need uint32
	if windows.QueryServiceStatusEx(s, windows.SC_STATUS_PROCESS_INFO, (*byte)(unsafe.Pointer(&st)), uint32(unsafe.Sizeof(st)), &need) != nil {
		return 0
	}
	if st.CurrentState != windows.SERVICE_RUNNING {
		return 0
	}
	return st.ProcessId
}

// RunElevated runs exe with args through a UAC prompt and waits for it;
// a non-zero exit is an error. Declining the prompt is ErrDeclined.
func RunElevated(exe string, args string) error {
	type shellExecuteInfo struct {
		Size       uint32
		Mask       uint32
		Hwnd       uintptr
		Verb       *uint16
		File       *uint16
		Parameters *uint16
		Directory  *uint16
		Show       int32
		InstApp    uintptr
		IDList     uintptr
		Class      *uint16
		KeyClass   uintptr
		HotKey     uint32
		IconOrMon  uintptr
		Process    windows.Handle
	}
	const seeMaskNoCloseProcess, seeMaskNoAsync, swHide = 0x40, 0x100, 0
	info := shellExecuteInfo{
		Mask:       seeMaskNoCloseProcess | seeMaskNoAsync,
		Verb:       windows.StringToUTF16Ptr("runas"),
		File:       windows.StringToUTF16Ptr(exe),
		Parameters: windows.StringToUTF16Ptr(args),
		Show:       swHide,
	}
	info.Size = uint32(unsafe.Sizeof(info))
	proc := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")
	if r, _, err := proc.Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return ErrDeclined
		}
		return err
	}
	if info.Process == 0 {
		return errors.New("the elevated helper didn't start")
	}
	defer windows.CloseHandle(info.Process)
	_, _ = windows.WaitForSingleObject(info.Process, 120_000)
	var code uint32
	if err := windows.GetExitCodeProcess(info.Process, &code); err != nil {
		return err
	}
	if code != 0 {
		msg, _ := os.ReadFile(ResultFile())
		if s := strings.TrimSpace(string(msg)); s != "" {
			return errors.New(s)
		}
		return fmt.Errorf("the helper exited with %d", code)
	}
	return nil
}

// ErrDeclined: the UAC prompt was answered No.
var ErrDeclined = errors.New("administrator approval was declined")

// ResultFile is where an elevated install/uninstall leaves its error,
// since its output can't reach the app.
func ResultFile() string {
	return filepath.Join(os.Getenv("ProgramData"), "Astra Screen", "last-error.txt")
}
