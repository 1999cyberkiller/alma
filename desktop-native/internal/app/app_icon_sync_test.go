package app

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAppIconDesktopRewrite(t *testing.T) {
	const in = "[Desktop Entry]\nName=Alma\nExec=/opt/Alma.AppImage %U\nIcon=alma\n\n[Desktop Action new]\nExec=x\n"
	got, ok := appDesktopRewrite(in, "/d/alma-alt1.png", false)
	want := "[Desktop Entry]\nName=Alma\nExec=/opt/Alma.AppImage %U\nIcon=/d/alma-alt1.png\nX-Alma-Original-Icon=alma\n\n[Desktop Action new]\nExec=x\n"
	if !ok || got != want {
		t.Fatalf("apply:\n%q\n%q", got, want)
	}
	if _, ok := appDesktopRewrite(got, "/d/alma-alt1.png", false); ok {
		t.Fatal("re-apply changed the entry")
	}
	back, ok := appDesktopRewrite(got, "", true)
	if !ok || back != in {
		t.Fatalf("restore:\n%q", back)
	}
	if _, ok := appDesktopRewrite(in, "", true); ok {
		t.Fatal("restore without original changed the entry")
	}
	if !appDesktopLaunches(in, []string{"/opt/Alma.AppImage"}) || appDesktopLaunches(in, []string{"/opt/Alma"}) {
		t.Fatal("launches")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.desktop"), []byte(in), 0o644)
	os.WriteFile(filepath.Join(dir, "b.desktop"), []byte("[Desktop Entry]\nExec=/opt/Other.AppImage\nIcon=o\n"), 0o644)
	if n := appIconSyncDesktop([]string{"/opt/Alma.AppImage"}, "/d/i.png", dir); n != 1 {
		t.Fatalf("synced %d", n)
	}
	if !appIconBundleNeedsApply(true, false, "", "s") || appIconBundleNeedsApply(false, false, "x", "s") || appIconBundleNeedsApply(true, true, "s", "s") || !appIconBundleNeedsApply(false, true, "s", "s") {
		t.Fatal("needsApply")
	}
}

// A package's entry is in /usr/share, out of reach: a user entry of the same
// name shadows it with the chosen icon, and goes when the icon goes back
// (Discord: Alex, Omarchy).
func TestAppIconSyncShadowsSystemEntry(t *testing.T) {
	sys, user := t.TempDir(), filepath.Join(t.TempDir(), "applications")
	const entry = "[Desktop Entry]\nType=Application\nName=Alma\nExec=alma %U\nIcon=alma\nMimeType=x-scheme-handler/astra-app;\n"
	os.WriteFile(filepath.Join(sys, "alma.desktop"), []byte(entry), 0o644)
	runs := func(cmd string) bool { return appIconExecProgram(cmd) == "alma" }
	if !appIconSyncShadow("alma", "/d/alma-alt1.png", user, []string{t.TempDir(), sys}, runs) {
		t.Fatal("no shadow written")
	}
	b, err := os.ReadFile(filepath.Join(user, "alma.desktop"))
	want := "[Desktop Entry]\nType=Application\nName=Alma\nExec=alma %U\nIcon=/d/alma-alt1.png\nMimeType=x-scheme-handler/astra-app;\nX-Alma-Original-Icon=alma\nX-Alma-Icon-Shadow=true\n"
	if err != nil || string(b) != want {
		t.Fatalf("shadow:\n%q\n%q", b, want)
	}
	if appIconSyncShadow("alma", "/d/alma-alt1.png", user, []string{sys}, runs) {
		t.Fatal("re-sync rewrote an up-to-date shadow")
	}
	if !appIconSyncShadow("alma", "", user, []string{sys}, runs) {
		t.Fatal("restore kept the shadow")
	}
	if _, err := os.Stat(filepath.Join(user, "alma.desktop")); !os.IsNotExist(err) {
		t.Fatal("shadow still there")
	}
	// Another program's entry of that name is not ours to shadow.
	if appIconSyncShadow("alma", "/d/i.png", user, []string{sys}, func(string) bool { return false }) {
		t.Fatal("shadowed an entry that runs something else")
	}
	// The user's own entry (install script) is never replaced.
	own := "[Desktop Entry]\nExec=\"/home/u/.local/alma.app/alma\" %U\nIcon=/home/u/.local/alma.app/alma.png\n"
	os.MkdirAll(user, 0o755)
	os.WriteFile(filepath.Join(user, "alma.desktop"), []byte(own), 0o644)
	if appIconSyncShadow("alma", "/d/i.png", user, []string{sys}, runs) {
		t.Fatal("replaced the user's own entry")
	}
	if n := appIconSyncDesktop([]string{"/home/u/.local/alma.app/alma"}, "/d/i.png", user); n != 1 {
		t.Fatalf("install-script entry synced %d", n)
	}
	for in, want := range map[string]string{`alma %U`: "alma", `"/a b/alma" %U`: "/a b/alma", `/opt/astra-app/astra-app`: "/opt/astra-app/astra-app", `"x\"y" --z`: `x"y`} {
		if got := appIconExecProgram(in); got != want {
			t.Fatalf("program of %q = %q, want %q", in, got, want)
		}
	}
}

// A package's entry runs "alma" from $PATH, a link to /opt/astra-app/astra-app.
func TestAppIconRunsExeThroughPathLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	root := t.TempDir()
	exe := filepath.Join(root, "opt", "alma", "alma")
	bin := filepath.Join(root, "bin")
	os.MkdirAll(filepath.Dir(exe), 0o755)
	os.MkdirAll(bin, 0o755)
	os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755)
	os.Symlink(exe, filepath.Join(bin, "alma"))
	t.Setenv("PATH", bin)
	real, _ := filepath.EvalSymlinks(exe)
	if !appIconRunsExe("alma %U", real) || !appIconRunsExe(`"`+exe+`" %U`, real) {
		t.Fatal("entry that runs the app not recognized")
	}
	if appIconRunsExe("other %U", real) || appIconRunsExe("/usr/bin/alma-other", real) {
		t.Fatal("entry that runs something else recognized")
	}
}
