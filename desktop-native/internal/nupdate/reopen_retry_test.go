package nupdate

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// macOS open can fail right after the old app quit (LaunchServices still
// holds it, -600) or return without the app starting: the helper tries
// again until the new app's process runs, then stops
// (yetone/alma-releases#950).
func TestReopenRetriesUntilAppRuns(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh helper")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "Duruo.app")
	work := filepath.Join(dir, ".Duruo.app.update-1")
	newApp := filepath.Join(work, "new")
	must(t, os.MkdirAll(target, 0o755))
	must(t, os.MkdirAll(filepath.Join(newApp, "Contents", "MacOS"), 0o755))
	// The app: a short-lived process whose command line names its bundle.
	must(t, os.WriteFile(filepath.Join(newApp, "Contents", "MacOS", "Duruo"), []byte("#!/bin/sh\nsleep 4\n"), 0o755))
	must(t, os.WriteFile(filepath.Join(work, "relaunch"), nil, 0o644))
	script := filepath.Join(work, "swap.sh")
	must(t, os.WriteFile(script, []byte(unixHelper), 0o755))

	// A fake open: fails twice (-600), then exits 0 without starting the
	// app, then starts it.
	bin := filepath.Join(dir, "bin")
	must(t, os.MkdirAll(bin, 0o755))
	calls := filepath.Join(dir, "calls")
	fake := `#!/bin/sh
echo x >>"` + calls + `"
n=$(wc -l <"` + calls + `" | tr -d ' ')
case "$n" in
1|2) echo "LSOpenURLsWithRole() failed with error -600" >&2; exit 1 ;;
3) exit 0 ;;
esac
"$1/Contents/MacOS/Duruo" >/dev/null 2>&1 &
exit 0
`
	open := filepath.Join(bin, "open")
	must(t, os.WriteFile(open, []byte(fake), 0o755))

	ge1Run(t, "/bin/sh", script, ge1DeadPid(t), target, newApp, work, open, target)
	count := func() int {
		b, _ := os.ReadFile(calls)
		return strings.Count(string(b), "x")
	}
	deadline := time.Now().Add(15 * time.Second)
	for count() < 4 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if n := count(); n != 4 {
		t.Fatalf("open ran %d times, want 4", n)
	}
	// Running now: no more tries.
	time.Sleep(2 * time.Second)
	if n := count(); n != 4 {
		t.Errorf("open ran %d times after the app started, want 4", n)
	}
	if _, err := os.Stat(work); !os.IsNotExist(err) {
		t.Errorf("work dir left: %v", err)
	}
}

// Elsewhere the relaunch runs the app itself: it is run once, whatever it
// exits with, so an app that crashes is not started again and again.
func TestReopenRunsAppOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh helper")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "alma")
	work := filepath.Join(dir, ".alma.update-1")
	newApp := filepath.Join(work, "new")
	must(t, os.MkdirAll(target, 0o755))
	must(t, os.MkdirAll(newApp, 0o755))
	must(t, os.WriteFile(filepath.Join(work, "relaunch"), nil, 0o644))
	script := filepath.Join(work, "swap.sh")
	must(t, os.WriteFile(script, []byte(unixHelper), 0o755))
	calls := filepath.Join(dir, "calls")
	app := filepath.Join(dir, "app")
	must(t, os.WriteFile(app, []byte("#!/bin/sh\necho x >>\""+calls+"\"\nexit 1\n"), 0o755))

	ge1Run(t, "/bin/sh", script, ge1DeadPid(t), target, newApp, work, app)
	time.Sleep(1500 * time.Millisecond)
	b, _ := os.ReadFile(calls)
	if n := strings.Count(string(b), "x"); n != 1 {
		t.Errorf("app ran %d times, want 1", n)
	}
}
