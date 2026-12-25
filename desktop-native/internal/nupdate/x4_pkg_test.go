package nupdate

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// x4FakeTools puts fake sudo tools and package managers first on PATH (and
// only those: x4LookPath's system dirs are off): each records its argv in
// <dir>/calls and the sudo tools run the rest of their argv.
func x4FakeTools(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		var body string
		switch n {
		case "pkexec":
			body = `[ "$1" = --disable-internal-agent ] && shift; exec "$@"`
		case "kdesudo":
			body = `shift 3; exec /bin/sh -c "$1"`
		default:
			body = `[ -n "$X4_FAIL" ] && exit 3; exit 0`
		}
		script := "#!/bin/sh\necho \"" + n + " $*\" >>\"" + filepath.Join(dir, "calls") + "\"\n" + body + "\n"
		must(t, os.WriteFile(filepath.Join(dir, n), []byte(script), 0o755))
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+"/bin"+string(os.PathListSeparator)+"/usr/bin")
	old := x4LookPath
	x4LookPath = func(name string) string {
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); err == nil {
			return p
		}
		return ""
	}
	t.Cleanup(func() { x4LookPath = old })
	return dir
}

func TestX4SudoAndInstallCommands(t *testing.T) {
	dir := x4FakeTools(t, "kdesudo", "pkexec", "zypper", "rpm")
	sudo := X4SudoCommand("Alma")
	if strings.Join(sudo, "|") != filepath.Join(dir, "kdesudo")+"|--comment|Alma would like to update|-c" {
		t.Errorf("sudo %q", sudo)
	}
	cmd, err := X4InstallCommand(X4KindRPM, "/x/it's.rpm")
	if err != nil || cmd != "'"+filepath.Join(dir, "zypper")+"' --no-refresh install --allow-unsigned-rpm -y -f '/x/it'\\''s.rpm'" {
		t.Errorf("rpm %q %v", cmd, err)
	}
	if _, err := X4InstallCommand(X4KindDeb, "/x.deb"); err == nil {
		t.Error("deb without dpkg")
	}

	x4FakeTools(t, "pkexec", "dpkg")
	if s := X4SudoCommand("Alma"); len(s) != 2 || s[1] != "--disable-internal-agent" {
		t.Errorf("pkexec %q", s)
	}
	if cmd, _ := X4InstallCommand(X4KindDeb, "/x.deb"); cmd != "dpkg -i '/x.deb' || apt-get install -f -y" {
		t.Errorf("deb %q", cmd)
	}
	if _, err := X4InstallCommand(X4KindRPM, "/x.rpm"); err == nil || !strings.Contains(err.Error(), "looked for dnf, yum, zypper, rpm") {
		t.Errorf("rpm without a manager: %v", err)
	}
	if !x4PackageEnabled(&Config{K2Kind: X4KindDeb}) || x4PackageEnabled(&Config{K2Kind: X4KindRPM}) {
		t.Error("enabled")
	}
	x4FakeTools(t, "dpkg")
	if (&Config{Target: "/opt/astra-app", GOOS: "linux", K2Kind: X4KindDeb}).Enabled() {
		t.Error("enabled without a sudo tool")
	}
}

func TestX4DetectAndPick(t *testing.T) {
	t.Setenv("ALMA_UPDATE_KIND", "")
	t.Setenv("APPIMAGE", "")
	dir := t.TempDir()
	c := &Config{GOOS: "linux", GOARCH: "amd64", Target: dir}
	k2DetectKind(c)
	if c.K2Kind != "" {
		t.Fatalf("kind %q without package-type", c.K2Kind)
	}
	must(t, os.WriteFile(filepath.Join(dir, X4PackageTypeFile), []byte("rpm\n"), 0o644))
	k2DetectKind(c)
	if c.K2Kind != X4KindRPM || c.Target != dir {
		t.Fatalf("%+v", c)
	}
	f := &Feed{Files: []File{
		{URL: "astra-app-1.1.0-linux-x64.zip", SHA512: "z"},
		{URL: "astra-app-1.1.0-linux-x86_64.AppImage", SHA512: "a"},
		{URL: "astra-app-1.1.0-linux-amd64.deb", SHA512: "d"},
		{URL: "astra-app-1.1.0-linux-x86_64.rpm", SHA512: "r"},
	}}
	if file, kind, ok := k2PickFile(f, c); !ok || kind != X4KindRPM || file.SHA512 != "r" {
		t.Errorf("rpm pick %q %q %v", file.SHA512, kind, ok)
	}
	c.K2Kind = X4KindDeb
	if file, kind, ok := k2PickFile(f, c); !ok || kind != X4KindDeb || file.SHA512 != "d" {
		t.Errorf("deb pick %q %q %v", file.SHA512, kind, ok)
	}
	if _, _, ok := k2PickFile(&Feed{Files: f.Files[:2]}, c); ok {
		t.Error("a deb install took a zip or AppImage")
	}
	u := &Updater{Config: c, CacheDir: t.TempDir()}
	if u.c3BasePath() != "" {
		t.Error("a package diffs against the zip cache")
	}
}

func TestX4CheckPackage(t *testing.T) {
	dir := t.TempDir()
	deb := filepath.Join(dir, "a.deb")
	must(t, os.WriteFile(deb, []byte("!<arch>\ndebian-binary   0  0 0 100644 4  `\n2.0\n"), 0o644))
	rpm := filepath.Join(dir, "a.rpm")
	must(t, os.WriteFile(rpm, append([]byte{0xed, 0xab, 0xee, 0xdb, 3, 0}, make([]byte, 90)...), 0o644))
	if x4CheckPackage(X4KindDeb, deb) != nil || x4CheckPackage(X4KindRPM, rpm) != nil {
		t.Error("good packages refused")
	}
	if x4CheckPackage(X4KindDeb, rpm) == nil || x4CheckPackage(X4KindRPM, deb) == nil {
		t.Error("swapped packages taken")
	}
}

// The deb path end to end: the package picked from the feed, downloaded
// whole, installed through the sudo tool only once the app has exited,
// then the app relaunched; a failing install leaves "failed" and still
// relaunches the old version.
func TestX4PackageInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux packages")
	}
	for _, fail := range []bool{false, true} {
		tools := x4FakeTools(t, "pkexec", "dpkg")
		if fail {
			t.Setenv("X4_FAIL", "1")
		} else {
			t.Setenv("X4_FAIL", "")
		}
		installDir := t.TempDir()
		relaunched := filepath.Join(t.TempDir(), "relaunched")
		exe := filepath.Join(installDir, "alma")
		must(t, os.WriteFile(exe, []byte("#!/bin/sh\ntouch '"+relaunched+"'\n"), 0o755))
		deb := []byte("!<arch>\ndebian-binary   0     0     0     100644  4         `\n2.0\n" + strings.Repeat("x", 4096))
		s := newC3Server(t)
		name := ArtifactName("1.1.0", runtime.GOOS, runtime.GOARCH, "deb")
		k2Serve(t, s, "1.1.0", name, deb, false)
		c := &Config{URL: s.srv.URL + "/feeds/", Channel: DefaultChannel, Product: Product, Version: "1.0.0",
			GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Target: installDir, Exe: exe, K2Kind: X4KindDeb}
		app := sleeper(t)
		cache := t.TempDir()
		u := &Updater{Config: c, Pid: app.Process.Pid, CacheDir: cache}
		up, err := u.Check(context.Background())
		must(t, err)
		if up.k2Kind != X4KindDeb {
			t.Fatalf("update %+v", up)
		}
		must(t, up.Install(context.Background(), nil))
		must(t, u.MarkRelaunch())
		if _, err := os.Stat(filepath.Join(tools, "calls")); err == nil {
			t.Fatal("installed while the app runs")
		}
		app.Process.Kill()
		app.Wait()
		k2WaitFor(t, "the relaunch", func() bool { _, err := os.Stat(relaunched); return err == nil })
		k2WaitFor(t, "the install", func() bool {
			b, _ := os.ReadFile(filepath.Join(tools, "calls"))
			return strings.Contains(string(b), "dpkg -i "+filepath.Join(u.staged, "alma-1.1.0.deb"))
		})
		b, _ := os.ReadFile(filepath.Join(tools, "calls"))
		if !strings.HasPrefix(string(b), "pkexec --disable-internal-agent /bin/bash "+filepath.Join(u.staged, "run.sh")) {
			t.Errorf("calls %q", b)
		}
		if fail {
			k2WaitFor(t, "failed", func() bool { _, err := os.Stat(filepath.Join(u.staged, "failed")); return err == nil })
		} else {
			k2WaitFor(t, "the cleanup", func() bool { _, err := os.Stat(u.staged); return os.IsNotExist(err) })
		}
	}
}
