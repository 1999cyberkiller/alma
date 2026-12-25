package herdr

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAvailability(t *testing.T) {
	envOf := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	files := map[string]bool{}
	exists := func(p string) bool { return files[p] }
	answering := map[string]bool{}
	answers := func(p string) bool { return answering[p] }
	a := func(env map[string]string) *Availability {
		return &Availability{Env: envOf(env), Home: "/h", GOOS: "darwin", Exists: exists, Answers: answers}
	}
	if ok, why := a(nil).Available(); ok {
		t.Fatalf("nothing there: available (%s)", why)
	}
	// A socket file that takes no connection is offline (hub.isOnline false).
	files["/h/.config/herdr/herdr.sock"] = true
	if ok, _ := a(nil).Available(); ok {
		t.Fatalf("a dead herdr socket counts as online")
	}
	answering["/h/.config/herdr/herdr.sock"] = true
	if ok, why := a(nil).Available(); !ok || why != "online at /h/.config/herdr/herdr.sock" {
		t.Fatalf("herdr online: %v %s", ok, why)
	}
	// HERDR_SOCKET_PATH wins, the plain default comes last.
	got := herdrSocketCandidates(envOf(map[string]string{"HERDR_SOCKET_PATH": "/x.sock", "HERDR_SESSION": "s1"}), "/h", "darwin")
	want := []string{"/h/.config/herdr/sessions/s1/herdr.sock", "/x.sock", "/h/.config/herdr/herdr.sock"}
	if len(got) != len(want) {
		t.Fatalf("herdr sockets %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("herdr sockets %v, want %v", got, want)
		}
	}
	delete(files, "/h/.config/herdr/herdr.sock")
	// herdr-core's default socket.
	files["/h/.local/state/herdr-core/default/default.sock"] = true
	answering["/h/.local/state/herdr-core/default/default.sock"] = true
	if ok, _ := a(nil).Available(); !ok {
		t.Fatalf("herdr-core online: not available")
	}
	delete(files, "/h/.local/state/herdr-core/default/default.sock")
	// Herdr Core installed, not running: `astra-app herdr` starts it.
	files["/usr/local/bin/herdr-core"] = true
	if ok, why := a(map[string]string{"PATH": "/usr/bin:rel"}).Available(); !ok || why != "Herdr Core at /usr/local/bin/herdr-core" {
		t.Fatalf("core binary: %v %s", ok, why)
	}
	// ALMA_HERDR_SESSION: that session's socket only, no core setup.
	if ok, _ := a(map[string]string{"ALMA_HERDR_SESSION": "ct"}).Available(); ok {
		t.Fatalf("ALMA_HERDR_SESSION with only a core binary: available")
	}
	files["/h/.config/herdr/sessions/ct/herdr.sock"] = true
	answering["/h/.config/herdr/sessions/ct/herdr.sock"] = true
	if ok, _ := a(map[string]string{"ALMA_HERDR_SESSION": "ct"}).Available(); !ok {
		t.Fatalf("ALMA_HERDR_SESSION online: not available")
	}
	bins := coreBinaryCandidates(envOf(map[string]string{"HC_INSTALL_DIR": "/opt/hc", "PATH": "/a:b:/a"}), "/h", "darwin")
	wantBins := []string{"/opt/hc/herdr-core", "/h/.local/bin/herdr-core", "/a/herdr-core", "/opt/homebrew/bin/herdr-core", "/usr/local/bin/herdr-core"}
	if len(bins) != len(wantBins) {
		t.Fatalf("binaries %v", bins)
	}
	for i := range wantBins {
		if bins[i] != wantBins[i] {
			t.Fatalf("binaries %v, want %v", bins, wantBins)
		}
	}
}

// TestAvailabilityDials checks the real socket probe.
func TestAvailabilityDials(t *testing.T) {
	home, err := os.MkdirTemp("", "hav")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	sock := filepath.Join(home, ".config", "herdr", "herdr.sock")
	os.MkdirAll(filepath.Dir(sock), 0o755)
	empty := func(string) string { return "" }
	// Only the sandbox: a Herdr Core in /usr/local/bin must not count.
	inHome := func(p string) bool {
		if !strings.HasPrefix(p, home) {
			return false
		}
		_, err := os.Stat(p)
		return err == nil
	}
	if ok, _ := (&Availability{Env: empty, Home: home, Exists: inHome}).Available(); ok {
		t.Fatalf("no socket: available")
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip("unix socket:", err)
	}
	defer l.Close()
	if ok, why := (&Availability{Env: empty, Home: home, Exists: inHome}).Available(); !ok {
		t.Fatalf("listening socket: %s", why)
	}
}
