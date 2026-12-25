package nupdate

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A feed as electron-builder publishes it for the Electron app.
const electronFeed = `version: 0.4.382
files:
  - url: astra-app-0.4.382-mac-arm64.zip
    sha512: 3k0x0eX0qG6VbqDPl9zZr4Zq1Rd1vQ1lH7m2Yb3d7A9i0x8u3W3oVb1Gw8aQm9mJXy5zq0pQx1Ff9gE7m4m1Ow==
    size: 182736451
  - url: astra-app-0.4.382-mac-arm64.dmg
    sha512: Xx7A0bq1D0cS7l2bq0QfN2v1oC0t8wq0dYQ8K9b5e0c4zq3o4m9rT7Wn3p8aR5b0vT5fF8gY4o9pL2kQ1x0mVw==
    size: 190123456
    blockMapSize: 201234
path: astra-app-0.4.382-mac-arm64.zip
sha512: 3k0x0eX0qG6VbqDPl9zZr4Zq1Rd1vQ1lH7m2Yb3d7A9i0x8u3W3oVb1Gw8aQm9mJXy5zq0pQx1Ff9gE7m4m1Ow==
releaseDate: '2026-10-30T08:12:44.123Z'
releaseNotes: |
  ## What's new
  - Faster thread search

  - Fixes
`

func TestParseElectronFeed(t *testing.T) {
	f, err := ParseFeed(electronFeed)
	if err != nil {
		t.Fatal(err)
	}
	if f.Version != "0.4.382" || f.Product != "" || len(f.Files) != 2 || f.Files[0].Size != 182736451 || f.Path != "astra-app-0.4.382-mac-arm64.zip" {
		t.Fatalf("parsed %+v", f)
	}
	if f.ReleaseDate != "2026-10-30T08:12:44.123Z" {
		t.Fatalf("releaseDate %q", f.ReleaseDate)
	}
	if want := "## What's new\n- Faster thread search\n\n- Fixes\n"; f.ReleaseNotes != want {
		t.Fatalf("notes %q", f.ReleaseNotes)
	}
	again, err := ParseFeed(string(f.Marshal()))
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(again) != fmt.Sprint(f) {
		t.Fatalf("round trip:\n%+v\n%+v", again, f)
	}
}

func TestCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"0.4.10", "0.4.9", 1},
		{"1.0.0", "1.0", 0},
		{"v1.2.3", "1.2.3", 0},
		{"1.2.0-beta.1", "1.2.0", -1},
		{"1.2.0-beta.2", "1.2.0-beta.10", -1},
		{"1.2.0-alpha", "1.2.0-beta", -1},
		{"0.1.0", "0.2.0", -1},
	} {
		if got := Compare(c.a, c.b); got != c.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestNames(t *testing.T) {
	for _, c := range []struct{ goos, goarch, feed, zip string }{
		{"darwin", "arm64", "latest-mac.yml", "astra-app-1.0.0-mac-arm64.zip"},
		{"darwin", "amd64", "latest-mac.yml", "astra-app-1.0.0-mac-x64.zip"},
		{"windows", "amd64", "latest.yml", "astra-app-1.0.0-win-x64.zip"},
		{"linux", "amd64", "latest-linux.yml", "astra-app-1.0.0-linux-x64.zip"},
		{"linux", "arm64", "latest-linux-arm64.yml", "astra-app-1.0.0-linux-arm64.zip"},
	} {
		if got := FeedName(DefaultChannel, c.goos, c.goarch); got != c.feed {
			t.Errorf("FeedName(%s/%s) = %s", c.goos, c.goarch, got)
		}
		if got := ArtifactName("1.0.0", c.goos, c.goarch, "zip"); got != c.zip {
			t.Errorf("ArtifactName(%s/%s) = %s", c.goos, c.goarch, got)
		}
	}
	// The installers keep electron-builder's names, so Electron's
	// updaters pick them from the same feed (z1_latest.go).
	for _, c := range []struct{ goos, goarch, ext, want string }{
		{"darwin", "arm64", "dmg", "astra-app-1.0.0-mac-arm64.dmg"},
		{"windows", "amd64", "exe", "astra-app-1.0.0-win-x64.exe"},
		{"linux", "amd64", "AppImage", "astra-app-1.0.0-linux-x86_64.AppImage"},
		{"linux", "amd64", "deb", "astra-app-1.0.0-linux-amd64.deb"},
		{"linux", "amd64", "rpm", "astra-app-1.0.0-linux-x86_64.rpm"},
		{"linux", "arm64", "AppImage", "astra-app-1.0.0-linux-arm64.AppImage"},
		{"linux", "arm64", "deb", "astra-app-1.0.0-linux-arm64.deb"},
		{"linux", "arm64", "rpm", "astra-app-1.0.0-linux-aarch64.rpm"},
	} {
		if got := ArtifactName("1.0.0", c.goos, c.goarch, c.ext); got != c.want {
			t.Errorf("ArtifactName(%s/%s %s) = %s", c.goos, c.goarch, c.ext, got)
		}
	}
}

func TestLoadConfig(t *testing.T) {
	res := t.TempDir()
	if _, err := Load(res, "/x/Alma", "1.0.0"); !errors.Is(err, ErrNotPackaged) {
		t.Fatalf("no config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(res, ConfigFile), []byte(ConfigText("https://example.test/feeds/", "native-beta")), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "Astra.app", "Contents", "MacOS", "Alma")
	if runtime.GOOS != "darwin" {
		exe = filepath.Join(t.TempDir(), "Alma", "alma")
	}
	c, err := Load(res, exe, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if c.URL != "https://example.test/feeds/" || c.Channel != "native-beta" || c.Product != Product {
		t.Fatalf("config %+v", c)
	}
	t.Setenv("ALMA_UPDATE_CHANNEL", "native-nightly")
	t.Setenv("ALMA_UPDATE_URL", "http://127.0.0.1:9/")
	c, err = Load(res, exe, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if c.Channel != "native-nightly" || c.URL != "http://127.0.0.1:9/" {
		t.Fatalf("overrides %+v", c)
	}
	if c.FeedURL() != "http://127.0.0.1:9/"+FeedName("native-nightly", c.GOOS, c.GOARCH) {
		t.Fatalf("feed url %s", c.FeedURL())
	}
}

// fakeApp makes an installed app of a version: an .app bundle on macOS, a
// directory with an executable elsewhere. It returns the app and its exe.
func fakeApp(t *testing.T, dir, version string) (string, string) {
	t.Helper()
	if runtime.GOOS == "darwin" {
		app := filepath.Join(dir, "Astra.app")
		must(t, os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755))
		plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>me.cyberkiller1999.astra.desk.native.test</string>
<key>CFBundleExecutable</key><string>Alma</string>
<key>CFBundleShortVersionString</key><string>%s</string>
</dict></plist>
`, version)
		must(t, os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(plist), 0o644))
		exe := filepath.Join(app, "Contents", "MacOS", "Alma")
		must(t, os.WriteFile(exe, []byte("#!/bin/sh\necho "+version+"\n"), 0o755))
		must(t, os.WriteFile(filepath.Join(app, "Contents", "VERSION"), []byte(version), 0o644))
		return app, exe
	}
	app := filepath.Join(dir, "Alma")
	must(t, os.MkdirAll(app, 0o755))
	exe := filepath.Join(app, "alma")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	// Relaunching runs the exe: it leaves a marker next to the app.
	must(t, os.WriteFile(exe, []byte("#!/bin/sh\ntouch \"$(dirname \"$0\")/../relaunched\"\n"), 0o755))
	must(t, os.WriteFile(filepath.Join(app, "VERSION"), []byte(version), 0o644))
	return app, exe
}

func versionFile(app string) string {
	if strings.HasSuffix(app, ".app") {
		return filepath.Join(app, "Contents", "VERSION")
	}
	return filepath.Join(app, "VERSION")
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// zipDir zips dir as the packager does: dir itself is the one top-level
// entry.
func zipDir(t *testing.T, dir string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	base := filepath.Dir(dir)
	must(t, filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(base, p)
		h, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		h.Name = filepath.ToSlash(rel)
		if info.IsDir() {
			h.Name += "/"
			_, err = zw.CreateHeader(h)
			return err
		}
		h.Method = zip.Deflate
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		_, err = w.Write(b)
		return err
	}))
	must(t, zw.Close())
	return buf.Bytes()
}

type fakeFeed struct {
	srv  *httptest.Server
	feed []byte
	zip  []byte
	hits map[string]int
}

// newFakeFeed serves a native feed for version, offering artifact (whose
// sha512 is shaOf's, so a test can serve one zip while the feed describes
// another).
func newFakeFeed(t *testing.T, version, product string, artifact, shaOf []byte) *fakeFeed {
	t.Helper()
	ff := &fakeFeed{zip: artifact, hits: map[string]int{}}
	sum := sha512.Sum512(shaOf)
	name := ArtifactName(version, runtime.GOOS, runtime.GOARCH, "zip")
	feed := &Feed{
		Version:      version,
		Product:      product,
		Files:        []File{{URL: name, SHA512: base64.StdEncoding.EncodeToString(sum[:]), Size: int64(len(shaOf))}},
		Path:         name,
		SHA512:       base64.StdEncoding.EncodeToString(sum[:]),
		ReleaseDate:  "2026-11-01T00:00:00.000Z",
		ReleaseNotes: "- Native packaging\n",
	}
	ff.feed = feed.Marshal()
	feedName := FeedName(DefaultChannel, runtime.GOOS, runtime.GOARCH)
	ff.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ff.hits[r.URL.Path]++
		switch r.URL.Path {
		case "/feeds/" + feedName:
			w.Write(ff.feed)
		case "/feeds/" + name:
			w.Write(ff.zip)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ff.srv.Close)
	return ff
}

func testConfig(ff *fakeFeed, target, exe, version string) *Config {
	return &Config{URL: ff.srv.URL + "/feeds/", Channel: DefaultChannel, Product: Product, Version: version,
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Target: target, Exe: exe}
}

// sleeper is a process standing in for the running app: the helper waits
// for it to exit.
func sleeper(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sleep", "30")
	must(t, cmd.Start())
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	return cmd
}

func TestCheckAndInstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the swap helper is PowerShell there; covered by the packaged run")
	}
	installDir := t.TempDir()
	target, exe := fakeApp(t, installDir, "1.0.0")
	next, _ := fakeApp(t, t.TempDir(), "1.1.0")
	artifact := zipDir(t, next)
	ff := newFakeFeed(t, "1.1.0", Product, artifact, artifact)

	app := sleeper(t)
	u := &Updater{Config: testConfig(ff, target, exe, "1.0.0"), Pid: app.Process.Pid}
	up, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if up.Version != "1.1.0" || up.Notes != "- Native packaging\n" {
		t.Fatalf("update %+v", up)
	}
	var last, total int64
	if err := up.Install(context.Background(), func(d, n int64) { last, total = d, n }); err != nil {
		t.Fatal(err)
	}
	if last != int64(len(artifact)) || total != int64(len(artifact)) {
		t.Fatalf("progress %d/%d of %d", last, total, len(artifact))
	}
	if !u.Staged() {
		t.Fatal("not staged")
	}
	// Nothing is swapped while the app runs.
	time.Sleep(500 * time.Millisecond)
	if b, _ := os.ReadFile(versionFile(target)); string(b) != "1.0.0" {
		t.Fatalf("swapped while running: %q", b)
	}
	relaunch := runtime.GOOS != "darwin" // `open` on a fake bundle would hit LaunchServices
	if relaunch {
		must(t, u.MarkRelaunch())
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
	// The work dir goes away and leaves only the app behind.
	for {
		entries, _ := os.ReadDir(installDir)
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		want := filepath.Base(target)
		if relaunch {
			want += " relaunched"
		}
		if strings.Join(names, " ") == want {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("install dir holds %v, want %s", names, want)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Now up to date.
	u2 := &Updater{Config: testConfig(ff, target, exe, "1.1.0")}
	if _, err := u2.Check(context.Background()); !errors.Is(err, ErrNoUpdate) {
		t.Fatalf("after install: %v", err)
	}
}

func TestInstallRejectsBadSHA(t *testing.T) {
	installDir := t.TempDir()
	target, exe := fakeApp(t, installDir, "1.0.0")
	next, _ := fakeApp(t, t.TempDir(), "1.1.0")
	artifact := zipDir(t, next)
	tampered := append([]byte(nil), artifact...)
	tampered[len(tampered)/2] ^= 0xff
	ff := newFakeFeed(t, "1.1.0", Product, tampered, artifact)
	u := &Updater{Config: testConfig(ff, target, exe, "1.0.0"), Pid: -1}
	up, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	err = up.Install(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "sha512 mismatch") {
		t.Fatalf("install of a tampered zip: %v", err)
	}
	if u.Staged() {
		t.Fatal("staged a tampered update")
	}
	entries, _ := os.ReadDir(installDir)
	if len(entries) != 1 {
		t.Fatalf("left %d entries behind", len(entries))
	}
}

func TestInstallRejectsOtherApp(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("bundle identity check is macOS only")
	}
	installDir := t.TempDir()
	target, exe := fakeApp(t, installDir, "1.0.0")
	next, _ := fakeApp(t, t.TempDir(), "1.2.0") // feed says 1.1.0
	artifact := zipDir(t, next)
	ff := newFakeFeed(t, "1.1.0", Product, artifact, artifact)
	u := &Updater{Config: testConfig(ff, target, exe, "1.0.0"), Pid: -1}
	up, err := u.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := up.Install(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("install of a mislabelled bundle: %v", err)
	}
}

func TestCheckRefusesElectronFeed(t *testing.T) {
	target, exe := fakeApp(t, t.TempDir(), "1.0.0")
	ff := newFakeFeed(t, "9.9.9", "", []byte("x"), []byte("x"))
	u := &Updater{Config: testConfig(ff, target, exe, "1.0.0")}
	if _, err := u.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "not a astra-app-native feed") {
		t.Fatalf("feed without the product marker: %v", err)
	}
}

func TestCheckURLs(t *testing.T) {
	for raw, ok := range map[string]bool{
		"https://updates.alma.now/native-mac.yml": true,
		"http://127.0.0.1:8080/native-mac.yml":    true,
		"http://localhost/native-mac.yml":         true,
		"http://updates.alma.now/native-mac.yml":  false,
		"file:///etc/passwd":                      false,
	} {
		if _, err := checkURL(raw); (err == nil) != ok {
			t.Errorf("checkURL(%s): %v", raw, err)
		}
	}
}

func TestUnzipRefusesEscape(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("../evil")
	w.Write([]byte("x"))
	zw.Close()
	p := filepath.Join(t.TempDir(), "a.zip")
	must(t, os.WriteFile(p, buf.Bytes(), 0o644))
	if err := unzip(p, filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("unzipped an entry outside the destination")
	}
}

func TestPickFile(t *testing.T) {
	f := &Feed{Files: []File{
		{URL: "astra-app-1.0.0-mac-x64.zip", SHA512: "a"},
		{URL: "astra-app-1.0.0-mac-arm64.dmg", SHA512: "b"},
		{URL: "astra-app-1.0.0-mac-arm64.zip", SHA512: "c"},
	}}
	if got, ok := PickFile(f, "darwin", "arm64"); !ok || got.SHA512 != "c" {
		t.Fatalf("arm64: %+v", got)
	}
	if got, ok := PickFile(f, "darwin", "amd64"); !ok || got.SHA512 != "a" {
		t.Fatalf("x64: %+v", got)
	}
	if _, ok := PickFile(f, "linux", "amd64"); ok {
		t.Fatal("picked a mac zip for linux")
	}
}

// An Intel build under Rosetta updates to the Apple-silicon build.
func TestUpdateArchRosetta(t *testing.T) {
	for _, tc := range []struct {
		goos, goarch string
		translated   bool
		want         string
	}{
		{"darwin", "amd64", true, "arm64"},
		{"darwin", "amd64", false, "amd64"},
		{"darwin", "arm64", false, "arm64"},
		{"windows", "amd64", true, "amd64"},
		{"linux", "amd64", true, "amd64"},
	} {
		if got := UpdateArch(tc.goos, tc.goarch, tc.translated); got != tc.want {
			t.Errorf("UpdateArch(%s, %s, %v) = %s, want %s", tc.goos, tc.goarch, tc.translated, got, tc.want)
		}
	}
	if ArtifactName("1.2.3", "darwin", UpdateArch("darwin", "amd64", true), "zip") != "astra-app-1.2.3-mac-arm64.zip" {
		t.Errorf("artifact: %s", ArtifactName("1.2.3", "darwin", UpdateArch("darwin", "amd64", true), "zip"))
	}
}
