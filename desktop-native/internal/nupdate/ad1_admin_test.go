package nupdate

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A Mac app in a folder this user cannot write (a standard account's
// /Applications, or an app left owned by root) is not "unsupported": it
// stages under the caches and swaps as root once the app has exited
// (Discord: closedai777). The test stands in for the administrator: its
// elevate script gives the folder back before running the root half.
func TestInstallNeedsAdmin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the administrator swap is macOS's")
	}
	installDir := t.TempDir()
	target, exe := fakeApp(t, installDir, "1.0.0")
	next, _ := fakeApp(t, t.TempDir(), "1.1.0")
	artifact := zipDir(t, next)
	ff := newFakeFeed(t, "1.1.0", Product, artifact, artifact)

	root := t.TempDir()
	oldRoot, oldElevate := ad1WorkRoot, ad1Elevate
	ad1WorkRoot = func() (string, error) { return filepath.Join(root, "updates"), nil }
	ad1Elevate = "#!/bin/sh\ntouch \"" + root + "/elevated\"\nchmod u+w \"$(dirname \"$1\")\" && exec /bin/sh \"$3/swap-admin.sh\" \"$1\" \"$2\" \"$3\"\n"
	t.Cleanup(func() { ad1WorkRoot, ad1Elevate = oldRoot, oldElevate })

	must(t, os.Chmod(installDir, 0o555))
	t.Cleanup(func() { os.Chmod(installDir, 0o755) })

	c := testConfig(ff, target, exe, "1.0.0")
	if r := c.DisabledReason(); r != "" {
		t.Fatalf("an app in a folder this user cannot write is disabled: %s", r)
	}
	if !c.ad1NeedsAdmin() {
		t.Fatal("does not ask for an administrator")
	}
	app := sleeper(t)
	u := &Updater{Config: c, Pid: app.Process.Pid}
	up, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	must(t, up.Install(context.Background(), nil))
	entries, _ := os.ReadDir(filepath.Join(root, "updates"))
	if len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), ".Astra.app.update-") {
		t.Fatalf("staged in %v, want one work dir under the caches", entries)
	}
	app.Process.Kill()
	app.Wait()
	deadline := time.Now().Add(15 * time.Second)
	for {
		b, _ := os.ReadFile(versionFile(target))
		if string(b) == "1.1.0" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not swapped in: %q", b)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(root, "elevated")); err != nil {
		t.Fatal("swapped without the administrator")
	}
	for {
		left, _ := os.ReadDir(filepath.Join(root, "updates"))
		inst, _ := os.ReadDir(installDir)
		if len(left) == 0 && len(inst) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("left behind: caches %v, install dir %v", left, inst)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestDisabledReason(t *testing.T) {
	c := &Config{GOOS: "darwin", Target: "/private/var/folders/x/AppTranslocation/ABC/d/Astra.app"}
	if r := c.DisabledReason(); !strings.Contains(r, "translocated") {
		t.Fatalf("translocated app: %q", r)
	}
	if c.ad1CanElevate(os.ErrPermission) {
		t.Fatal("a translocated app asks for an administrator")
	}
	if (&Config{GOOS: "linux", Target: "/opt/x"}).ad1CanElevate(os.ErrPermission) {
		t.Fatal("Linux asks for an administrator")
	}
	if !(&Config{GOOS: "darwin", Target: "/Applications/Astra.app"}).ad1CanElevate(os.ErrPermission) {
		t.Fatal("a Mac app in an unwritable folder does not ask for an administrator")
	}
	if (&Config{GOOS: "darwin", Target: "/Volumes/Alma/Astra.app"}).ad1CanElevate(os.ErrInvalid) {
		t.Fatal("a read-only image asks for an administrator")
	}
}
