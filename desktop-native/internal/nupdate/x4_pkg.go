package nupdate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Linux package installs, as electron-updater's DebUpdater and RpmUpdater
// (with origin's electron/rpm-updater-patch.ts) have them: an app the .deb
// or .rpm put in /opt/<name> carries a package-type file next to its
// executable ("deb" or "rpm", the file electron-builder writes into
// resources), written by cmd/almapack. Such an install updates by
// downloading the next version's package (no differential download, as
// upstream) and installing it with the system's package manager through
// the first of gksudo, kdesudo, pkexec and beesu; a helper does that once
// the app has quit, then relaunches it when asked to.
const (
	X4KindDeb = "deb"
	X4KindRPM = "rpm"
)

// X4PackageTypeFile is the file next to the executable naming the package
// that installed it.
const X4PackageTypeFile = "package-type"

func x4IsPackage(kind string) bool { return kind == X4KindDeb || kind == X4KindRPM }

// x4DetectPackage sets c.K2Kind for an app a .deb or .rpm installed.
func x4DetectPackage(c *Config) {
	b, err := os.ReadFile(filepath.Join(c.Target, X4PackageTypeFile))
	if err != nil {
		return
	}
	switch kind := strings.TrimSpace(string(b)); kind {
	case X4KindDeb, X4KindRPM:
		c.K2Kind = kind
	}
}

// x4LookPath finds a command on PATH, then in the system directories a
// desktop session's PATH may lack.
var x4LookPath = func(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, dir := range []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin", "/usr/local/bin"} {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// X4SudoCommand is electron-updater's wrapSudo: the first of gksudo,
// kdesudo, pkexec and beesu with its arguments, or nil when none is there.
func X4SudoCommand(appName string) []string {
	comment := appName + " would like to update"
	for _, name := range []string{"gksudo", "kdesudo", "pkexec", "beesu"} {
		p := x4LookPath(name)
		if p == "" {
			continue
		}
		switch name {
		case "kdesudo":
			return []string{p, "--comment", comment, "-c"}
		case "gksudo":
			return []string{p, "--message", comment}
		case "pkexec":
			return []string{p, "--disable-internal-agent"}
		}
		return []string{p}
	}
	return nil
}

// X4InstallCommand is the shell command, run as root, that installs pkg:
// DebUpdater's `dpkg -i pkg || apt-get install -f -y`, and for an rpm the
// first of dnf, yum, zypper and rpm (origin's planRpmInstall). The error
// is upstream's when there is no package manager.
func X4InstallCommand(kind, pkg string) (string, error) {
	q := x4ShellQuote(pkg)
	switch kind {
	case X4KindDeb:
		if x4LookPath("dpkg") == "" {
			return "", errors.New("no dpkg found for the Debian package update. Install the downloaded package manually")
		}
		return "dpkg -i " + q + " || apt-get install -f -y", nil
	case X4KindRPM:
		for _, m := range []struct{ name, args string }{
			{"dnf", "-y install"},
			{"yum", "-y install"},
			{"zypper", "--no-refresh install --allow-unsigned-rpm -y -f"},
			{"rpm", "-Uvh --force --nodeps"},
		} {
			if p := x4LookPath(m.name); p != "" {
				return x4ShellQuote(p) + " " + m.args + " " + q, nil
			}
		}
		return "", errors.New("no usable package manager found for the RPM update (looked for dnf, yum, zypper, rpm). Install the downloaded package manually")
	}
	return "", fmt.Errorf("nupdate: %q is not a package kind", kind)
}

func x4ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// x4PackageEnabled is Enabled for a package install: it can update when a
// sudo tool and the package manager are there.
func x4PackageEnabled(c *Config) bool {
	if X4SudoCommand("Astra") == nil {
		return false
	}
	_, err := X4InstallCommand(c.K2Kind, "pkg")
	return err == nil
}

// x4CheckPackage checks a downloaded package is a .deb (an ar archive
// starting with debian-binary) or an .rpm (the rpm lead).
func x4CheckPackage(kind, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, 21)
	if _, err := io.ReadFull(f, head); err != nil {
		return fmt.Errorf("nupdate: the update is not a %s package: %w", kind, err)
	}
	switch kind {
	case X4KindDeb:
		if string(head[:8]) == "!<arch>\n" && string(head[8:21]) == "debian-binary" {
			return nil
		}
	case X4KindRPM:
		if bytes.Equal(head[:4], []byte{0xed, 0xab, 0xee, 0xdb}) {
			return nil
		}
	}
	return fmt.Errorf("nupdate: the update is not a %s package", kind)
}

// x4Install downloads and checks a .deb or .rpm update and starts the
// helper that installs it once this process exits.
func (up *Update) x4Install(ctx context.Context, progress func(done, total int64)) error {
	u := up.u
	c := u.Config
	sudo := X4SudoCommand(c.Product)
	if sudo == nil {
		return errors.New("nupdate: installing the update needs gksudo, kdesudo, pkexec or beesu")
	}
	// The install folder (/opt/<name>) is root's: the package waits in a
	// folder of the user's.
	parent := u.CacheDir
	if parent == "" {
		parent = os.TempDir()
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return fmt.Errorf("nupdate: %w", err)
	}
	cleanStale(parent, "alma-package", u.hd1StagedDir())
	work, err := os.MkdirTemp(parent, ".alma-package.update-")
	if err != nil {
		return fmt.Errorf("nupdate: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(work)
		}
	}()
	pkg := filepath.Join(work, "alma-"+up.Version+"."+up.k2Kind)
	if err := u.download(ctx, up, pkg, progress); err != nil {
		return err
	}
	if err := x4CheckPackage(up.k2Kind, pkg); err != nil {
		return err
	}
	// dpkg and the rpm tools run as root, which may not read the user's
	// folder.
	os.Chmod(work, 0o755)
	os.Chmod(pkg, 0o644)
	install, err := X4InstallCommand(up.k2Kind, pkg)
	if err != nil {
		return fmt.Errorf("nupdate: %w", err)
	}
	// The command goes in a script of its own, so no path is quoted twice
	// in the sudo tool's command string.
	if err := os.WriteFile(filepath.Join(work, "run.sh"), []byte("#!/bin/bash\n"+install+"\n"), 0o755); err != nil {
		return err
	}
	script := filepath.Join(work, "install.sh")
	if err := os.WriteFile(script, []byte(x4PackageHelper), 0o755); err != nil {
		return err
	}
	pid := u.Pid
	if pid == 0 {
		pid = os.Getpid()
	}
	args := append([]string{script, fmt.Sprint(pid), work, c.Exe}, sudo...)
	cmd := exec.Command("/bin/sh", args...)
	// Not work: the helper removes it, and the app it relaunches would
	// inherit a deleted working directory (Discord: 3wann).
	cmd.Dir = "/"
	if err := ge1Arm(c, work); err != nil {
		return err
	}
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("nupdate: helper: %w", err)
	}
	go cmd.Wait()
	if err := u.hd1Stage(work, up.Version, cmd); err != nil {
		return err // the app is going with the update staged before
	}
	ok = true
	return nil
}

// The package helper: wait for the app to exit, run the install command
// (run.sh) as root through the sudo tool (kdesudo and gksudo take a
// command string, pkexec and beesu the argv), relaunch
// when asked to (the old version too, when the install failed, leaving
// "failed" and the log), then remove the work dir.
const x4PackageHelper = `#!/bin/sh
pid="$1"; work="$2"; exe="$3"; shift 3
cd / || exit 1
while kill -0 "$pid" 2>/dev/null; do sleep 0.2; done
if [ -f "$work/on-quit-only" ] && [ ! -f "$work/quit" ] && [ ! -f "$work/relaunch" ]; then rm -rf "$work"; exit 0; fi
case "$1" in
  *kdesudo|*gksudo) "$@" "/bin/bash '$work/run.sh'" >"$work/log" 2>&1 ;;
  *) "$@" /bin/bash "$work/run.sh" >"$work/log" 2>&1 ;;
esac
code=$?
if [ -f "$work/relaunch" ]; then "$exe" >/dev/null 2>&1 & fi
if [ "$code" -ne 0 ]; then
  echo "install exit code $code" >"$work/failed"
  exit 1
fi
rm -rf "$work"
`
