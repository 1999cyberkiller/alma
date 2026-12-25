package nupdate

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestGe1OnExit(t *testing.T) {
	for _, c := range []struct {
		gated, quit, relaunch bool
		install, reopen       bool
	}{
		// macOS: Squirrel installs on any termination, crash included.
		{false, false, false, true, false},
		{false, true, false, true, false},
		{false, false, true, true, true},
		{false, true, true, true, true},
		// Windows and Linux: only from a normal quit, or Restart to update.
		{true, false, false, false, false},
		{true, true, false, true, false},
		{true, false, true, true, true},
		{true, true, true, true, true},
	} {
		install, reopen := Ge1OnExit(c.gated, c.quit, c.relaunch)
		if install != c.install || reopen != c.reopen {
			t.Errorf("Ge1OnExit(%v, %v, %v) = %v, %v", c.gated, c.quit, c.relaunch, install, reopen)
		}
	}
	for goos, want := range map[string]bool{"darwin": false, "windows": true, "linux": true} {
		if got := Ge1InstallOnQuitOnly(goos); got != want {
			t.Errorf("Ge1InstallOnQuitOnly(%s) = %v", goos, got)
		}
		work := t.TempDir()
		must(t, ge1Arm(&Config{GOOS: goos}, work))
		if _, err := os.Stat(filepath.Join(work, ge1GateFile)); (err == nil) != want {
			t.Errorf("%s: gate file %v", goos, err)
		}
	}
}

func TestGe1MarkQuit(t *testing.T) {
	u := &Updater{}
	if err := u.MarkQuit(); err == nil {
		t.Fatal("MarkQuit with nothing staged")
	}
	u.staged = t.TempDir()
	must(t, u.MarkQuit())
	if _, err := os.Stat(filepath.Join(u.staged, ge1QuitFile)); err != nil {
		t.Fatal(err)
	}
}

// ge1Case is one exit: the markers the helper finds once the app is gone.
type ge1Case struct{ gated, quit, relaunch bool }

func (c ge1Case) String() string {
	return fmt.Sprintf("gated=%v,quit=%v,relaunch=%v", c.gated, c.quit, c.relaunch)
}

func ge1Cases() []ge1Case {
	var cs []ge1Case
	for i := 0; i < 8; i++ {
		cs = append(cs, ge1Case{i&4 != 0, i&2 != 0, i&1 != 0})
	}
	return cs
}

func (c ge1Case) mark(t *testing.T, work string) {
	t.Helper()
	for name, on := range map[string]bool{ge1GateFile: c.gated, ge1QuitFile: c.quit, "relaunch": c.relaunch} {
		if on {
			must(t, os.WriteFile(filepath.Join(work, name), nil, 0o644))
		}
	}
}

// ge1DeadPid is the pid of a process that has exited: the app, gone.
func ge1DeadPid(t *testing.T) string {
	t.Helper()
	cmd := exec.Command("true")
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd", "/c", "exit")
	}
	must(t, cmd.Run())
	return fmt.Sprint(cmd.Process.Pid)
}

func ge1Run(t *testing.T, name string, args ...string) {
	t.Helper()
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", name, err, out)
	}
}

func ge1PS(t *testing.T, script string, args ...string) {
	t.Helper()
	ge1Run(t, "powershell.exe", append([]string{"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script}, args...)...)
}

func ge1Read(p string) string { b, _ := os.ReadFile(p); return strings.TrimSpace(string(b)) }

// ge1Check compares what a helper did with Ge1OnExit: installed, reopened
// (the relaunch command leaves marker), and the work dir gone either way.
func ge1Check(t *testing.T, c ge1Case, installed bool, work, marker string) {
	t.Helper()
	install, reopen := Ge1OnExit(c.gated, c.quit, c.relaunch)
	if installed != install {
		t.Errorf("installed=%v, want %v", installed, install)
	}
	if _, err := os.Stat(filepath.Join(work, "failed")); err == nil {
		t.Errorf("failed: %s", ge1Read(filepath.Join(work, "failed")))
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Errorf("work dir left: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	if !reopen {
		deadline = time.Now().Add(500 * time.Millisecond)
	}
	opened := false
	for !opened && time.Now().Before(deadline) {
		_, err := os.Stat(marker)
		opened = err == nil
		if !opened {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if opened != reopen {
		t.Errorf("reopened=%v, want %v", opened, reopen)
	}
}

// The zip swap helper (macOS, and the zip kinds elsewhere).
func TestGe1UnixHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh helper")
	}
	for _, c := range ge1Cases() {
		t.Run(c.String(), func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "Astra.app")
			work := filepath.Join(dir, ".Astra.app.update-1")
			newApp := filepath.Join(work, "new")
			must(t, os.MkdirAll(target, 0o755))
			must(t, os.MkdirAll(newApp, 0o755))
			must(t, os.WriteFile(filepath.Join(target, "VERSION"), []byte("1.0.0"), 0o644))
			must(t, os.WriteFile(filepath.Join(newApp, "VERSION"), []byte("1.1.0"), 0o644))
			script := filepath.Join(work, "swap.sh")
			must(t, os.WriteFile(script, []byte(unixHelper), 0o755))
			c.mark(t, work)
			marker := filepath.Join(dir, "reopened")
			ge1Run(t, "/bin/sh", script, ge1DeadPid(t), target, newApp, work, "/bin/sh", "-c", "touch '"+marker+"'")
			ge1Check(t, c, ge1Read(filepath.Join(target, "VERSION")) == "1.1.0", work, marker)
		})
	}
}

// AppImageUpdater: the file replaced on quit, the app not started again.
func TestGe1AppImageHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh helper")
	}
	for _, c := range ge1Cases() {
		t.Run(c.String(), func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "Alma-1.0.0.AppImage")
			dest := filepath.Join(dir, "Alma-1.1.0.AppImage")
			work := filepath.Join(dir, ".Alma.AppImage.update-1")
			must(t, os.MkdirAll(work, 0o755))
			marker := filepath.Join(dir, "reopened")
			img := "#!/bin/sh\ntouch '" + marker + "'\n"
			must(t, os.WriteFile(target, []byte("old"), 0o755))
			must(t, os.WriteFile(filepath.Join(work, "new.AppImage"), []byte(img), 0o755))
			script := filepath.Join(work, "swap.sh")
			must(t, os.WriteFile(script, []byte(k2AppImageHelper), 0o755))
			c.mark(t, work)
			ge1Run(t, "/bin/sh", script, ge1DeadPid(t), target, filepath.Join(work, "new.AppImage"), work, dest)
			installed := ge1Read(dest) == strings.TrimSpace(img)
			if _, err := os.Stat(target); installed == (err == nil) {
				t.Errorf("old AppImage: %v", err)
			}
			ge1Check(t, c, installed, work, marker)
		})
	}
}

// A launcher the user made for the AppImage (a .desktop file) runs the
// new one once the update renamed it; other launchers stay as they were.
func TestK2AppImageHelperLaunchers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh helper")
	}
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	apps := filepath.Join(home, ".local", "share", "applications")
	must(t, os.MkdirAll(apps, 0o755))
	must(t, os.MkdirAll(filepath.Join(home, "Desktop"), 0o755))
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	target := filepath.Join(dir, "Apps", "Alma-1.0.0.AppImage")
	dest := filepath.Join(dir, "Apps", "Alma-1.1.0.AppImage")
	must(t, os.MkdirAll(filepath.Dir(target), 0o755))
	must(t, os.WriteFile(target, []byte("old"), 0o755))
	work := filepath.Join(dir, "Apps", ".Alma.AppImage.update-1")
	must(t, os.MkdirAll(work, 0o755))
	must(t, os.WriteFile(filepath.Join(work, "new.AppImage"), []byte("new"), 0o755))
	must(t, os.WriteFile(filepath.Join(work, "quit"), nil, 0o644))
	entry := "[Desktop Entry]\nType=Application\nName=Alma\nComment=from " + target + "\nExec=\"" + target + "\" --no-sandbox %U\nTryExec=" + target + "\nIcon=alma\n"
	mine := filepath.Join(apps, "alma.desktop")
	onDesk := filepath.Join(home, "Desktop", "Alma.desktop")
	other := filepath.Join(apps, "other.desktop")
	must(t, os.WriteFile(mine, []byte(entry), 0o644))
	must(t, os.WriteFile(onDesk, []byte(entry), 0o755))
	must(t, os.WriteFile(other, []byte("[Desktop Entry]\nExec=/usr/bin/other\n"), 0o644))
	script := filepath.Join(work, "swap.sh")
	must(t, os.WriteFile(script, []byte(k2AppImageHelper), 0o755))
	ge1Run(t, "/bin/sh", script, ge1DeadPid(t), target, filepath.Join(work, "new.AppImage"), work, dest)

	want := "[Desktop Entry]\nType=Application\nName=Alma\nComment=from " + target + "\nExec=\"" + dest + "\" --no-sandbox %U\nTryExec=" + dest + "\nIcon=alma\n"
	for _, f := range []string{mine, onDesk} {
		if got, _ := os.ReadFile(f); string(got) != want {
			t.Errorf("%s:\n%s\nwant\n%s", f, got, want)
		}
	}
	if st, err := os.Stat(onDesk); err != nil || st.Mode().Perm() != 0o755 {
		t.Errorf("desktop launcher mode: %v %v", st, err)
	}
	if got, _ := os.ReadFile(other); string(got) != "[Desktop Entry]\nExec=/usr/bin/other\n" {
		t.Errorf("other launcher changed: %s", got)
	}
	if ge1Read(dest) != "new" {
		t.Errorf("dest: %q", ge1Read(dest))
	}
}

// DebUpdater / RpmUpdater: the package installed on quit through the sudo
// tool (env standing in), the app not started again.
func TestGe1PackageHelper(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh helper")
	}
	for _, c := range ge1Cases() {
		t.Run(c.String(), func(t *testing.T) {
			dir := t.TempDir()
			work := filepath.Join(dir, ".alma-package.update-1")
			must(t, os.MkdirAll(work, 0o755))
			installed := filepath.Join(dir, "installed")
			must(t, os.WriteFile(filepath.Join(work, "run.sh"), []byte("#!/bin/bash\ntouch '"+installed+"'\n"), 0o755))
			marker := filepath.Join(dir, "reopened")
			exe := filepath.Join(dir, "alma")
			must(t, os.WriteFile(exe, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o755))
			script := filepath.Join(work, "install.sh")
			must(t, os.WriteFile(script, []byte(x4PackageHelper), 0o755))
			c.mark(t, work)
			ge1Run(t, "/bin/sh", script, ge1DeadPid(t), work, exe, "env")
			_, err := os.Stat(installed)
			ge1Check(t, c, err == nil, work, marker)
		})
	}
}

// The zip swap helper in PowerShell.
func TestGe1WindowsHelper(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell helper")
	}
	for _, c := range ge1Cases() {
		t.Run(c.String(), func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "Alma Native")
			work := filepath.Join(dir, ".Alma Native.update-1")
			newApp := filepath.Join(work, "new")
			must(t, os.MkdirAll(target, 0o755))
			must(t, os.MkdirAll(newApp, 0o755))
			must(t, os.WriteFile(filepath.Join(target, "VERSION"), []byte("1.0.0"), 0o644))
			must(t, os.WriteFile(filepath.Join(newApp, "VERSION"), []byte("1.1.0"), 0o644))
			marker := filepath.Join(dir, "reopened")
			bat := "@echo x>\"" + marker + "\"\r\n"
			must(t, os.WriteFile(filepath.Join(newApp, "Alma.bat"), []byte(bat), 0o644))
			must(t, os.WriteFile(filepath.Join(target, "Alma.bat"), []byte(bat), 0o644))
			script := filepath.Join(work, "swap.ps1")
			must(t, os.WriteFile(script, []byte(windowsHelper), 0o644))
			c.mark(t, work)
			ge1PS(t, script, ge1DeadPid(t), target, newApp, work, filepath.Join(target, "Alma.bat"))
			ge1Check(t, c, ge1Read(filepath.Join(target, "VERSION")) == "1.1.0", work, marker)
		})
	}
}

// NsisUpdater: the installer run silently (/S /D=, no --force-run) on quit,
// the app not started again. The test binary is the installer (TestMain).
func TestGe1NSISHelper(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("PowerShell helper")
	}
	self, err := os.Executable()
	must(t, err)
	bin, err := os.ReadFile(self)
	must(t, err)
	t.Setenv("K2_FAKE_INSTALLER", "1.1.0")
	for _, c := range ge1Cases() {
		t.Run(c.String(), func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "Alma Native")
			work := filepath.Join(dir, ".Alma Native.update-1")
			must(t, os.MkdirAll(target, 0o755))
			must(t, os.MkdirAll(work, 0o755))
			must(t, os.WriteFile(filepath.Join(target, "VERSION"), []byte("1.0.0"), 0o644))
			marker := filepath.Join(dir, "reopened")
			exe := filepath.Join(target, "Alma.bat")
			must(t, os.WriteFile(exe, []byte("@echo x>\""+marker+"\"\r\n"), 0o644))
			inst := filepath.Join(work, "alma-next.exe")
			must(t, os.WriteFile(inst, bin, 0o755))
			script := filepath.Join(work, "install.ps1")
			must(t, os.WriteFile(script, []byte(k2NSISHelper), 0o644))
			c.mark(t, work)
			ge1PS(t, script, ge1DeadPid(t), target, inst, work, exe)
			ge1Check(t, c, ge1Read(filepath.Join(target, "VERSION")) == "1.1.0", work, marker)
		})
	}
}

// The whole path from a local fake feed (check, download, sha512, unpack,
// verify, the helper), then the app exits: by a crash (no marker) or by a
// normal quit (MarkQuit), never Restart to update. macOS installs either
// way, as Squirrel.Mac does; Windows and Linux on a normal quit only. The
// app is never started again. Windows runs the same in the k2 e2e script.
func TestGe1InstallOnQuit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the swap helper is PowerShell there; scripts/k2-update-e2e-win.ps1")
	}
	for _, normal := range []bool{false, true} {
		t.Run(fmt.Sprint("normalQuit=", normal), func(t *testing.T) {
			installDir := t.TempDir()
			target, exe := fakeApp(t, installDir, "1.0.0")
			next, _ := fakeApp(t, t.TempDir(), "1.1.0")
			artifact := zipDir(t, next)
			ff := newFakeFeed(t, "1.1.0", Product, artifact, artifact)
			app := sleeper(t)
			u := &Updater{Config: testConfig(ff, target, exe, "1.0.0"), Pid: app.Process.Pid}
			up, err := u.Check(context.Background())
			must(t, err)
			must(t, up.Install(context.Background(), nil))
			if normal {
				must(t, u.MarkQuit())
			}
			app.Process.Kill()
			app.Wait()
			install, _ := Ge1OnExit(Ge1InstallOnQuitOnly(runtime.GOOS), normal, false)
			want := map[bool]string{true: "1.1.0", false: "1.0.0"}[install]
			deadline := time.Now().Add(15 * time.Second)
			for {
				entries, _ := os.ReadDir(installDir)
				if len(entries) == 1 {
					break // the work dir gone: the helper is done
				}
				if time.Now().After(deadline) {
					t.Fatalf("helper not done: %d entries", len(entries))
				}
				time.Sleep(100 * time.Millisecond)
			}
			if b, _ := os.ReadFile(versionFile(target)); string(b) != want {
				t.Fatalf("%s: version %q, want %q", runtime.GOOS, b, want)
			}
		})
	}
}
