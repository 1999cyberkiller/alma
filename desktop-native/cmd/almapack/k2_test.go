package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/nupdate"
)

func k2Tool(t *testing.T, name string) k2VendorTool {
	for _, tool := range k2VendorTools {
		if tool.name == name {
			return tool
		}
	}
	t.Fatalf("no vendor tool %s", name)
	return k2VendorTool{}
}

func TestK2VendorKeep(t *testing.T) {
	cases := []struct {
		tool, entry, platform, want string
	}{
		{"bun", "bun-darwin-aarch64/bun", "darwin-arm64", "bun"},
		{"bun", "bun-windows-x64/bun.exe", "win32-x64", "bun.exe"},
		{"bun", "bun-windows-x64-baseline/bun.exe", "win32-x64", "bun.exe"},
		{"bun", "bun-linux-x64-baseline/bun", "linux-x64", "bun"},
		{"bun", "bun-darwin-aarch64/LICENSE", "darwin-arm64", ""},
		{"bun", "bun", "darwin-arm64", ""}, // not in the archive's folder
		{"uv", "uv-aarch64-apple-darwin/uv", "darwin-arm64", "uv"},
		{"uv", "uv-aarch64-apple-darwin/uvx", "darwin-arm64", ""},
		{"uv", "uv.exe", "win32-x64", "uv.exe"},
		{"uv", "uvx.exe", "win32-x64", "uvx.exe"},
		{"uv", "sub/uv.exe", "win32-x64", ""},
		{"rtk", "rtk", "linux-x64", "rtk"},
		{"rtk", "rtk.exe", "win32-x64", "rtk.exe"},
		{"rtk", "README.md", "linux-x64", ""},
		{"lark-cli", "lark-cli-1.0.51-darwin-arm64/lark-cli", "darwin-arm64", "lark-cli"},
		{"lark-cli", "CHANGELOG.md", "darwin-arm64", ""},
	}
	for _, c := range cases {
		if got := k2Tool(t, c.tool).keep(c.entry, c.platform); got != c.want {
			t.Errorf("%s keep(%q, %s) = %q, want %q", c.tool, c.entry, c.platform, got, c.want)
		}
	}
	// Linux and Windows x64 take bun's baseline build, which runs without
	// AVX2 (Discord: Taichi94).
	for _, plat := range []string{"linux-x64", "win32-x64"} {
		if u := k2Tool(t, "bun").assets[plat].url; !strings.Contains(u, "-x64-baseline.zip") {
			t.Errorf("bun %s: %s is not the baseline build", plat, u)
		}
	}
	// Every tool has the five platforms origin ships, with full pins.
	for _, tool := range k2VendorTools {
		for _, plat := range []string{"darwin-arm64", "darwin-x64", "linux-x64", "linux-arm64", "win32-x64"} {
			a, ok := tool.assets[plat]
			if !ok || len(a.sha256) != 64 || !strings.Contains(a.url, tool.version) {
				t.Errorf("%s %s: asset %+v", tool.name, plat, a)
			}
		}
	}
}

func TestK2CheckRepo(t *testing.T) {
	repo := t.TempDir()
	bun := k2Tool(t, "bun")
	if err := bun.checkRepo(repo); err != nil {
		t.Fatalf("no script: %v", err)
	}
	os.MkdirAll(filepath.Join(repo, "scripts"), 0o755)
	script := filepath.Join(repo, "scripts", "download-bun.ts")
	os.WriteFile(script, []byte("const BUN_VERSION = '"+bun.version+"';\n"), 0o644)
	if err := bun.checkRepo(repo); err != nil {
		t.Fatalf("same version: %v", err)
	}
	os.WriteFile(script, []byte("const BUN_VERSION = \"9.9.9\";\n"), 0o644)
	if err := bun.checkRepo(repo); err == nil || !strings.Contains(err.Error(), "9.9.9") {
		t.Fatalf("other version: %v", err)
	}
	// The real checkout's scripts agree with the pins (when there is one).
	if b, err := os.ReadFile("../../../scripts/download-bun.ts"); err == nil && len(b) > 0 {
		for _, tool := range k2VendorTools {
			if err := tool.checkRepo("../../.."); err != nil {
				t.Error(err)
			}
		}
	}
}

func TestK2Unpack(t *testing.T) {
	dir := t.TempDir()
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	for _, n := range []string{"bun-x/bun", "bun-x/LICENSE", "__MACOSX/bun-x/bun"} {
		w, _ := zw.Create(n)
		w.Write([]byte("zip:" + n))
	}
	zw.Close()
	zpath := filepath.Join(dir, "a.zip")
	os.WriteFile(zpath, zbuf.Bytes(), 0o644)
	out := filepath.Join(dir, "zout")
	os.MkdirAll(out, 0o755)
	n, err := k2Unpack(zpath, "https://x/a.zip", out, func(e string) string { return k2Tool(t, "bun").keep(e, "darwin-arm64") })
	if err != nil || n != 1 {
		t.Fatalf("zip: n=%d err=%v", n, err)
	}
	if b, _ := os.ReadFile(filepath.Join(out, "bun")); string(b) != "zip:bun-x/bun" {
		t.Fatalf("zip bun = %q", b)
	}

	var tbuf bytes.Buffer
	gz := gzip.NewWriter(&tbuf)
	tw := tar.NewWriter(gz)
	for _, n := range []string{"uv-x/uv", "uv-x/uvx"} {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(n)), Typeflag: tar.TypeReg})
		tw.Write([]byte(n))
	}
	tw.WriteHeader(&tar.Header{Name: "uv-x/link", Linkname: "uv", Typeflag: tar.TypeSymlink})
	tw.Close()
	gz.Close()
	tpath := filepath.Join(dir, "a.tar.gz")
	os.WriteFile(tpath, tbuf.Bytes(), 0o644)
	out = filepath.Join(dir, "tout")
	os.MkdirAll(out, 0o755)
	n, err = k2Unpack(tpath, "https://x/a.tar.gz", out, func(e string) string { return k2Tool(t, "uv").keep(e, "linux-x64") })
	if err != nil || n != 1 {
		t.Fatalf("tar: n=%d err=%v", n, err)
	}
	fi, err := os.Stat(filepath.Join(out, "uv"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 == 0 {
		t.Fatalf("uv not executable: %v", fi.Mode())
	}
	if _, err := k2Unpack(tpath, "https://x/a.7z", out, func(string) string { return "x" }); err == nil {
		t.Fatal("7z accepted")
	}
}

func TestK2OtherArchPrebuild(t *testing.T) {
	cases := []struct {
		rel, goarch string
		want        bool
	}{
		{"x/node_modules/foo/prebuilds/darwin-x64/foo.node", "arm64", true},
		{"x/node_modules/foo/prebuilds/darwin-arm64/foo.node", "arm64", false},
		{"x/node_modules/foo/prebuilds/darwin-x64+arm64/foo.node", "amd64", false},
		{"x/node_modules/foo/build/Release/foo.node", "amd64", false},
		{"alma-server/lib/node_modules/node-pty/third_party/conpty/1.23.251008001/win10-arm64/conpty.dll", "amd64", true},
		{"alma-server/lib/node_modules/node-pty/third_party/conpty/1.23.251008001/win10-x64/conpty.dll", "amd64", false},
	}
	for _, c := range cases {
		if got := k2OtherArchPrebuild(c.rel, c.goarch); got != c.want {
			t.Errorf("k2OtherArchPrebuild(%q, %s) = %v", c.rel, c.goarch, got)
		}
	}
}

func TestK2BinaryArch(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ok, isBin := k2BinaryArch(exe, runtime.GOOS, runtime.GOARCH)
	if !isBin || !ok {
		t.Fatalf("test binary: ok=%v isBin=%v", ok, isBin)
	}
	other := map[string]string{"amd64": "arm64", "arm64": "amd64"}[runtime.GOARCH]
	if ok, isBin := k2BinaryArch(exe, runtime.GOOS, other); !isBin || ok {
		t.Fatalf("test binary as %s: ok=%v isBin=%v", other, ok, isBin)
	}
	txt := filepath.Join(t.TempDir(), "a.txt")
	os.WriteFile(txt, []byte("hello world"), 0o644)
	if _, isBin := k2BinaryArch(txt, runtime.GOOS, runtime.GOARCH); isBin {
		t.Fatal("text file is a binary")
	}
}

// k2Release makes a release folder: v's zip and installer in a feed.
func k2Release(t *testing.T, dir, v string) {
	t.Helper()
	os.MkdirAll(dir, 0o755)
	feed := &nupdate.Feed{Version: v, Product: nupdate.Product}
	for _, ext := range []string{"zip", "exe"} {
		path := filepath.Join(dir, nupdate.ArtifactName(v, "windows", "amd64", ext))
		b := make([]byte, 200<<10)
		rand.Read(b)
		os.WriteFile(path, b, 0o644)
		f, err := k2FeedFile(path)
		if err != nil {
			t.Fatal(err)
		}
		feed.Files = append(feed.Files, f)
	}
	feed.Path, feed.SHA512 = feed.Files[0].URL, feed.Files[0].SHA512
	os.WriteFile(filepath.Join(dir, nupdate.FeedName("native", "windows", "amd64")), feed.Marshal(), 0o644)
}

func TestK2VerifyRelease(t *testing.T) {
	dir := t.TempDir()
	k2Release(t, dir, "1.2.0")
	feeds, err := k2VerifyRelease(dir)
	if err != nil || len(feeds) != 1 {
		t.Fatalf("good release: %v", err)
	}
	exe := filepath.Join(dir, nupdate.ArtifactName("1.2.0", "windows", "amd64", "exe"))

	// A changed artifact, a wrong blockmap, a missing one.
	b, _ := os.ReadFile(exe)
	b[100] ^= 1
	os.WriteFile(exe, b, 0o644)
	if _, err := k2VerifyRelease(dir); err == nil || !strings.Contains(err.Error(), "sha512") {
		t.Fatalf("changed artifact: %v", err)
	}
	b[100] ^= 1
	os.WriteFile(exe, b, 0o644)
	bm, _ := nupdate.MakeBlockmap(bytes.NewReader(b[:1000]))
	data, _ := bm.Marshal()
	os.WriteFile(exe+".blockmap", data, 0o644)
	if _, err := k2VerifyRelease(dir); err == nil || !strings.Contains(err.Error(), "covers") {
		t.Fatalf("short blockmap: %v", err)
	}
	k2FeedFile(exe)
	os.Remove(exe)
	if _, err := k2VerifyRelease(dir); err == nil || !strings.Contains(err.Error(), "not staged") {
		t.Fatalf("missing artifact: %v", err)
	}
	if _, err := k2VerifyRelease(t.TempDir()); err == nil {
		t.Fatal("empty folder verified")
	}
}

func TestK2Publish(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("-upload-cmd runs with sh")
	}
	defer func(b time.Duration) { k2Backoff = b }(k2Backoff)
	k2Backoff = time.Millisecond
	served := t.TempDir()
	srv := httptest.NewServer(http.FileServer(http.Dir(served)))
	defer srv.Close()
	upload := `cp "$FILE" "` + served + `/$NAME"`

	rel := t.TempDir()
	k2Release(t, rel, "1.2.0")
	if err := k2Publish(rel, srv.URL, ""); err == nil {
		t.Fatal("published without -upload-cmd")
	}
	if err := k2Publish(rel, srv.URL, upload); err != nil {
		t.Fatal(err)
	}
	var names []string
	ents, _ := os.ReadDir(served)
	for _, e := range ents {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	want := []string{
		"astra-app-1.2.0-win-x64.exe", "astra-app-1.2.0-win-x64.exe.blockmap",
		"astra-app-1.2.0-win-x64.zip", "astra-app-1.2.0-win-x64.zip.blockmap",
		"native.yml",
	}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Fatalf("served %v, want %v", names, want)
	}

	// An older release uploads its artifacts but leaves the newer feed.
	old := t.TempDir()
	k2Release(t, old, "1.1.0")
	if err := k2Publish(old, srv.URL, upload); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(served, "native.yml"))
	if f, err := nupdate.ParseFeed(string(b)); err != nil || f.Version != "1.2.0" {
		t.Fatalf("feed after publishing 1.1.0: %v %v", f, err)
	}
	if !exists(filepath.Join(served, "astra-app-1.1.0-win-x64.zip")) {
		t.Fatal("1.1.0 artifacts not uploaded")
	}

	// An upload command that stores other bytes fails the check.
	bad := t.TempDir()
	k2Release(t, bad, "1.3.0")
	err := k2Publish(bad, srv.URL, `echo x > "`+served+`/$NAME"`)
	if err == nil || !strings.Contains(err.Error(), "does not serve") {
		t.Fatalf("bad upload: %v", err)
	}

	// A failing upload command stops before any feed is uploaded.
	fail := t.TempDir()
	k2Release(t, fail, "1.4.0")
	os.Remove(filepath.Join(served, "native.yml"))
	if err := k2UploadAll(fail, "exit 3", []string{"native.yml"}, 1); err == nil {
		t.Fatal("failing upload succeeded")
	}
	if exists(filepath.Join(served, "native.yml")) {
		t.Fatal("feed uploaded")
	}
}

// TestK2VendorFetch downloads every pinned vendor archive and checks it
// against its pin and unpacks to the tool (K2_NET=1: about 300 MB).
func TestK2VendorFetch(t *testing.T) {
	if os.Getenv("K2_NET") != "1" {
		t.Skip("K2_NET=1 downloads every vendor archive")
	}
	t.Setenv("ALMAPACK_CACHE", t.TempDir())
	for _, tool := range k2VendorTools {
		for plat := range tool.assets {
			dir, err := tool.fetch(plat)
			if err != nil {
				t.Errorf("%s %s: %v", tool.name, plat, err)
				continue
			}
			ents, _ := os.ReadDir(dir)
			var names []string
			for _, e := range ents {
				names = append(names, e.Name())
			}
			t.Logf("%s %s: %v", tool.name, plat, names)
			bin := tool.name
			if strings.HasPrefix(plat, "win32") {
				bin += ".exe"
			}
			if !exists(filepath.Join(dir, bin)) {
				t.Errorf("%s %s: no %s in %v", tool.name, plat, bin, names)
			}
			// Cached the second time: no download.
			if again, err := tool.fetch(plat); err != nil || again != dir {
				t.Errorf("%s %s cached: %v", tool.name, plat, err)
			}
		}
	}
	for arch, rt := range k2AppImageRuntime {
		f, err := k2Download(rt.url, rt.sha256)
		if err != nil {
			t.Errorf("AppImage runtime %s: %v", arch, err)
			continue
		}
		os.Remove(f)
	}
}
