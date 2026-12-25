package nupdate

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// sl1Role is set on Linux (sl1_appimage_e2e_linux_test.go).
var sl1Role func() int

// TestMain lets the test binary stand in for the running app (K2_SLEEP)
// and for an NSIS installer (K2_FAKE_INSTALLER: it writes VERSION into its
// /D= folder, as the real installer puts the new version there).
func TestMain(m *testing.M) {
	if sl1Role != nil && os.Getenv("SL1_ROLE") != "" {
		os.Exit(sl1Role()) // sl1_appimage_e2e_linux_test.go: the app inside a real AppImage
	}
	if os.Getenv("K2_SLEEP") != "" {
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	if v := os.Getenv("K2_FAKE_INSTALLER"); v != "" {
		args := strings.Join(os.Args[1:], " ")
		i := strings.Index(args, "/D=")
		if !strings.Contains(args, "/S") || i < 0 {
			os.Exit(5)
		}
		dir := args[i+3:]
		if err := os.MkdirAll(dir, 0o755); err != nil {
			os.Exit(6)
		}
		if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte(v), 0o644); err != nil {
			os.Exit(7)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func k2File(name string, b []byte) File {
	sum := sha512.Sum512(b)
	return File{URL: name, SHA512: base64.StdEncoding.EncodeToString(sum[:]), Size: int64(len(b))}
}

func TestK2PickFile(t *testing.T) {
	f := &Feed{Files: []File{
		{URL: "astra-app-1.1.0-win-x64.zip", SHA512: "z"},
		{URL: "astra-app-1.1.0-win-x64.exe", SHA512: "e"},
		{URL: "astra-app-1.1.0-linux-x64.zip", SHA512: "lz"},
		{URL: "sub/astra-app-1.1.0-linux-x86_64.AppImage", SHA512: "a"},
	}}
	for _, tc := range []struct {
		goos, kind, want, wantKind string
		ok                         bool
	}{
		{"windows", "", "z", "", true},
		{"windows", K2KindNSIS, "e", K2KindNSIS, true},
		{"linux", "", "lz", "", true},
		{"linux", K2KindAppImage, "a", K2KindAppImage, true},
	} {
		c := &Config{GOOS: tc.goos, GOARCH: "amd64", K2Kind: tc.kind}
		file, kind, ok := k2PickFile(f, c)
		if ok != tc.ok || file.SHA512 != tc.want || kind != tc.wantKind {
			t.Errorf("%s/%s: got %q %q %v", tc.goos, tc.kind, file.SHA512, kind, ok)
		}
	}
	// An NSIS install without an installer in the feed takes the zip; an
	// AppImage has nothing else to take.
	zipOnly := &Feed{Files: []File{{URL: "astra-app-1.1.0-win-x64.zip", SHA512: "z"}, {URL: "astra-app-1.1.0-linux-x64.zip", SHA512: "lz"}}}
	if file, kind, ok := k2PickFile(zipOnly, &Config{GOOS: "windows", GOARCH: "amd64", K2Kind: K2KindNSIS}); !ok || kind != "" || file.SHA512 != "z" {
		t.Errorf("nsis fallback: %q %q %v", file.SHA512, kind, ok)
	}
	if _, _, ok := k2PickFile(zipOnly, &Config{GOOS: "linux", GOARCH: "amd64", K2Kind: K2KindAppImage}); ok {
		t.Error("an AppImage took a zip")
	}
	// The other arch does not match.
	if _, _, ok := k2PickFile(f, &Config{GOOS: "linux", GOARCH: "arm64", K2Kind: K2KindAppImage}); ok {
		t.Error("arm64 took the x64 AppImage")
	}
}

func TestK2AppImageDest(t *testing.T) {
	dir := filepath.Join("home", "u", "Apps")
	for _, tc := range []struct{ in, want string }{
		{"Alma.AppImage", "Alma.AppImage"},
		{"astra-app-1.0.0-linux-x86_64.AppImage", "astra-app-1.1.0-linux-x86_64.AppImage"},
		{"Alma-1.0.0.AppImage", "Alma-1.1.0.AppImage"},
	} {
		if got := K2AppImageDest(filepath.Join(dir, tc.in), "1.0.0", "1.1.0"); got != filepath.Join(dir, tc.want) {
			t.Errorf("%s: %s", tc.in, got)
		}
	}
}

// k2FakeAppImage is bytes that pass k2CheckAppImage: ELF, then "AI\x02".
func k2FakeAppImage(seed int64, n int) []byte {
	b := c3Random(seed, n)
	copy(b, "\x7fELF\x02\x01\x01\x00AI\x02")
	return b
}

func TestK2CheckAppImage(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good")
	must(t, os.WriteFile(good, k2FakeAppImage(1, 4096), 0o644))
	if err := k2CheckAppImage(good); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{
		"zip":   []byte("PK\x03\x04 not an appimage"),
		"elf":   append([]byte("\x7fELF\x02\x01\x01\x00\x00\x00\x00"), make([]byte, 100)...),
		"short": []byte("\x7fELF"),
	} {
		p := filepath.Join(dir, name)
		must(t, os.WriteFile(p, b, 0o644))
		if err := k2CheckAppImage(p); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	exe := filepath.Join(dir, "x.exe")
	must(t, os.WriteFile(exe, []byte("MZ rest"), 0o644))
	if err := k2CheckInstaller(&Config{GOOS: "linux"}, exe); err != nil {
		t.Fatal(err)
	}
	if err := k2CheckInstaller(&Config{GOOS: "linux"}, good); err == nil {
		t.Fatal("an ELF passed as an installer")
	}
}

func TestK2CheckInstallerSigner(t *testing.T) {
	old := k2Signer
	t.Cleanup(func() { k2Signer = old })
	dir := t.TempDir()
	exe, inst := filepath.Join(dir, "alma.exe"), filepath.Join(dir, "setup.exe")
	must(t, os.WriteFile(exe, []byte("MZ app"), 0o644))
	must(t, os.WriteFile(inst, []byte("MZ installer"), 0o644))
	c := &Config{GOOS: "windows", Exe: exe}
	signers := map[string]string{}
	k2Signer = func(p string) (string, bool) { s, ok := signers[p]; return s, ok }
	if err := k2CheckInstaller(c, inst); err != nil {
		t.Fatalf("unsigned app: %v", err)
	}
	signers[exe] = "CN=Alma"
	if err := k2CheckInstaller(c, inst); err == nil {
		t.Fatal("signed app took an unsigned installer")
	}
	signers[inst] = "CN=Someone Else"
	if err := k2CheckInstaller(c, inst); err == nil {
		t.Fatal("signed app took another signer's installer")
	}
	signers[inst] = "CN=Alma"
	if err := k2CheckInstaller(c, inst); err != nil {
		t.Fatal(err)
	}
}

func TestK2DetectKind(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "Alma.AppImage")
	must(t, os.WriteFile(img, k2FakeAppImage(1, 64), 0o755))
	t.Setenv("ALMA_UPDATE_KIND", "")
	t.Setenv("APPIMAGE", img)
	c := &Config{GOOS: "linux", Target: "/tmp/.mount_x/usr"}
	k2DetectKind(c)
	if c.K2Kind != K2KindAppImage || c.Target != img {
		t.Fatalf("appimage: %+v", c)
	}
	if k2ArtifactExt(c) != "AppImage" {
		t.Fatal(k2ArtifactExt(c))
	}
	t.Setenv("APPIMAGE", filepath.Join(dir, "gone.AppImage"))
	c = &Config{GOOS: "linux", Target: dir}
	k2DetectKind(c)
	if c.K2Kind != "" {
		t.Fatalf("missing appimage: %+v", c)
	}

	inst := t.TempDir()
	c = &Config{GOOS: "windows", Target: inst}
	k2DetectKind(c)
	if c.K2Kind != "" {
		t.Fatal("nsis without Uninstall.exe")
	}
	must(t, os.WriteFile(filepath.Join(inst, "Uninstall.exe"), []byte("MZ"), 0o755))
	k2DetectKind(c)
	if c.K2Kind != K2KindNSIS || k2ArtifactExt(c) != "exe" {
		t.Fatalf("nsis: %+v", c)
	}
	t.Setenv("ALMA_UPDATE_KIND", "zip")
	c = &Config{GOOS: "windows", Target: inst}
	k2DetectKind(c)
	if c.K2Kind != "" {
		t.Fatal("ALMA_UPDATE_KIND=zip ignored")
	}
}

// k2Serve puts a native feed offering file (named name) on s.
func k2Serve(t *testing.T, s *c3Server, version, name string, b []byte, blockmap bool) {
	t.Helper()
	file := k2File(name, b)
	feed := &Feed{Version: version, Product: Product, Files: []File{file}, Path: name, SHA512: file.SHA512,
		ReleaseDate: "2026-11-01T00:00:00.000Z"}
	s.files["/feeds/"+FeedName(DefaultChannel, runtime.GOOS, runtime.GOARCH)] = feed.Marshal()
	s.files["/feeds/"+name] = b
	if blockmap {
		bm, err := MakeBlockmap(bytes.NewReader(b))
		must(t, err)
		raw, err := bm.Marshal()
		must(t, err)
		s.files["/feeds/"+name+".blockmap"] = raw
	}
}

// k2WaitFor polls cond for up to 20s.
func k2WaitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// The AppImage path end to end: detection from $APPIMAGE, the AppImage
// picked from the feed, a differential download against the running
// AppImage, nothing replaced while the app runs, the versioned name
// moved to the new version's once it exits.
func TestK2AppImageInstall(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("AppImages are Linux only")
	}
	dir := t.TempDir()
	oldImg := k2FakeAppImage(3, 4<<20)
	newImg := c3Edit(oldImg)
	target := filepath.Join(dir, ArtifactName("1.0.0", "linux", runtime.GOARCH, "AppImage"))
	must(t, os.WriteFile(target, oldImg, 0o755))
	t.Setenv("ALMA_UPDATE_KIND", "")
	t.Setenv("APPIMAGE", target)

	s := newC3Server(t)
	name := ArtifactName("1.1.0", runtime.GOOS, runtime.GOARCH, "AppImage")
	k2Serve(t, s, "1.1.0", name, newImg, true)
	c := &Config{URL: s.srv.URL + "/feeds/", Channel: DefaultChannel, Product: Product, Version: "1.0.0",
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Target: filepath.Join(dir, "squashfs-root"), Exe: target}
	k2DetectKind(c)
	if c.K2Kind != K2KindAppImage {
		t.Fatalf("not detected: %+v", c)
	}
	app := sleeper(t)
	u := &Updater{Config: c, Pid: app.Process.Pid}
	up, err := u.Check(context.Background())
	must(t, err)
	if up.k2Kind != K2KindAppImage || !strings.HasSuffix(up.URL, ".AppImage") {
		t.Fatalf("update %+v", up)
	}
	must(t, up.Install(context.Background(), nil))
	if !up.Incremental() {
		t.Fatal("not differential")
	}
	if sent := s.sent.Load(); sent >= int64(len(newImg))/2 {
		t.Fatalf("sent %d of %d bytes", sent, len(newImg))
	}
	time.Sleep(500 * time.Millisecond)
	if b, _ := os.ReadFile(target); !bytes.Equal(b, oldImg) {
		t.Fatal("replaced while running")
	}
	must(t, u.MarkQuit()) // a normal quit (ge1_onquit.go)
	app.Process.Kill()
	app.Wait()
	dest := filepath.Join(dir, ArtifactName("1.1.0", "linux", runtime.GOARCH, "AppImage"))
	k2WaitFor(t, "the swap", func() bool {
		b, _ := os.ReadFile(dest)
		return bytes.Equal(b, newImg)
	})
	k2WaitFor(t, "the cleanup", func() bool {
		entries, _ := os.ReadDir(dir)
		return len(entries) == 1
	})
	if st, err := os.Stat(dest); err != nil || st.Mode()&0o111 == 0 {
		t.Fatalf("new AppImage not executable: %v", err)
	}
}

// The NSIS path end to end on Windows: detection from Uninstall.exe, the
// installer picked from the feed and downloaded differentially against the
// cached previous installer, run silently into the install folder only once
// the app has exited. The test binary is the installer (TestMain).
func TestK2NSISInstall(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the NSIS helper is PowerShell")
	}
	self, err := os.Executable()
	must(t, err)
	bin, err := os.ReadFile(self)
	must(t, err)
	// Bytes appended to a PE (an overlay) leave it runnable.
	next := append(append([]byte{}, bin...), c3Random(4, 64<<10)...)

	installDir := filepath.Join(t.TempDir(), "Alma Native")
	must(t, os.MkdirAll(installDir, 0o755))
	exe := filepath.Join(installDir, "Astra.exe")
	must(t, os.WriteFile(exe, []byte("MZ not really"), 0o755))
	must(t, os.WriteFile(filepath.Join(installDir, "Uninstall.exe"), []byte("MZ"), 0o755))
	must(t, os.WriteFile(filepath.Join(installDir, "VERSION"), []byte("1.0.0"), 0o644))
	cache := t.TempDir()
	must(t, os.WriteFile(filepath.Join(cache, "installer.exe"), bin, 0o644))
	t.Setenv("ALMA_UPDATE_KIND", "")
	t.Setenv("K2_FAKE_INSTALLER", "1.1.0")

	s := newC3Server(t)
	name := ArtifactName("1.1.0", runtime.GOOS, runtime.GOARCH, "exe")
	k2Serve(t, s, "1.1.0", name, next, true)
	c := &Config{URL: s.srv.URL + "/feeds/", Channel: DefaultChannel, Product: Product, Version: "1.0.0",
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Target: installDir, Exe: exe}
	k2DetectKind(c)
	if c.K2Kind != K2KindNSIS {
		t.Fatalf("not detected: %+v", c)
	}
	app := exec.Command(self)
	app.Env = append(os.Environ(), "K2_SLEEP=1")
	must(t, app.Start())
	t.Cleanup(func() { app.Process.Kill(); app.Wait() })

	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		filepath.Walk(filepath.Dir(installDir), func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && info.Size() < 4096 {
				b, _ := os.ReadFile(p)
				t.Logf("%s: %q", p, b)
			} else if err == nil {
				t.Logf("%s", p)
			}
			return nil
		})
	})
	u := &Updater{Config: c, Pid: app.Process.Pid, CacheDir: cache}
	up, err := u.Check(context.Background())
	must(t, err)
	if up.k2Kind != K2KindNSIS {
		t.Fatalf("update %+v", up)
	}
	must(t, up.Install(context.Background(), nil))
	if !up.Incremental() {
		t.Fatal("not differential")
	}
	if b, _ := os.ReadFile(filepath.Join(cache, "installer.exe")); !bytes.Equal(b, next) {
		t.Fatal("the installer was not kept as the next base")
	}
	time.Sleep(time.Second)
	if b, _ := os.ReadFile(filepath.Join(installDir, "VERSION")); string(b) != "1.0.0" {
		t.Fatalf("installed while running: %q", b)
	}
	must(t, u.MarkQuit()) // a normal quit (ge1_onquit.go)
	app.Process.Kill()
	app.Wait()
	k2WaitFor(t, "the installer", func() bool {
		b, _ := os.ReadFile(filepath.Join(installDir, "VERSION"))
		return string(b) == "1.1.0"
	})
	parent := filepath.Dir(installDir)
	k2WaitFor(t, "the cleanup", func() bool {
		entries, _ := os.ReadDir(parent)
		return len(entries) == 1
	})
}

func TestK2NSISHelperScript(t *testing.T) {
	for _, want := range []string{
		"Wait-Process -Id $procId",
		"Get-CimInstance Win32_Process -ErrorAction Stop",
		"Get-Process -ErrorAction Stop",
		"Stop-Process -Id $id -Force",
		"taskkill.exe",
		`"/S /D=$target"`,
		`$msg = if ($startErr) { $startErr } else { "installer exit code " + $code }`,
		`Set-Content (Join-Path $work 'failed') $msg`,
	} {
		if !strings.Contains(k2NSISHelper, want) {
			t.Errorf("k2NSISHelper missing %q", want)
		}
	}
	// Draining remaining processes in $target must happen after the on-quit-only
	// gate and before launching the NSIS installer.
	idxGate := strings.Index(k2NSISHelper, "on-quit-only")
	idxDrain := strings.Index(k2NSISHelper, "Get-TargetPids")
	idxStart := strings.Index(k2NSISHelper, `Start-Process -FilePath $installer`)
	if !(idxGate >= 0 && idxGate < idxDrain && idxDrain < idxStart) {
		t.Fatalf("unexpected k2NSISHelper ordering: gate=%d drain=%d start=%d", idxGate, idxDrain, idxStart)
	}
	for _, bad := range []string{" && ", " || ", " ?? "} {
		if strings.Contains(k2NSISHelper, bad) {
			t.Errorf("k2NSISHelper contains non-PS5.1 token %q", bad)
		}
	}
	if pwsh, err := exec.LookPath("pwsh"); err == nil {
		path := filepath.Join(t.TempDir(), "install.ps1")
		if err := os.WriteFile(path, []byte(k2NSISHelper), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(pwsh, "-NoProfile", "-Command", "$null = [scriptblock]::Create((Get-Content -Raw '"+path+"'))").CombinedOutput(); err != nil {
			t.Fatalf("pwsh cannot parse k2NSISHelper: %v\n%s", err, out)
		}
	}
}
