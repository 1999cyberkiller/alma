package worktrunk

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func tarGz(t *testing.T, files map[string]string) []byte {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for name, body := range files {
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(body))
	}
	tw.Close()
	zw.Close()
	return b.Bytes()
}

func zipOf(t *testing.T, files map[string]string) []byte {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for name, body := range files {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()
	return b.Bytes()
}

const script = "#!/bin/sh\necho 'wt 9.8.7 (abc)'\n"

func TestB59Install(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script binaries")
	}
	home := t.TempDir()
	var asset []byte
	var uas []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uas = append(uas, r.Header.Get("User-Agent")+" "+r.URL.Path)
		switch {
		case strings.HasPrefix(r.URL.Path, "/loop"):
			http.Redirect(w, r, "https://"+r.Host+"/loop", http.StatusFound)
		case strings.HasPrefix(r.URL.Path, "/r/"):
			http.Redirect(w, r, "https://"+r.Host+"/d/"+strings.TrimPrefix(r.URL.Path, "/r/"), http.StatusMovedPermanently)
		case strings.HasPrefix(r.URL.Path, "/d/"):
			w.Write(asset)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	old := releaseBase
	defer func() { releaseBase = old }()
	rt := &Runtime{Home: func() string { return home }, Env: func(string) string { return "" }, GOOS: "darwin", Arch: "arm64", HTTP: srv.Client()}
	reg := router.New("")
	Register(reg, rt)
	do := func(method, body string) string {
		t.Helper()
		rec, err := routetest.Do(t, reg, method, map[string]string{"GET": "/api/worktrunk/status", "POST": "/api/worktrunk/install"}[method], body)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(rec.Body.String())
	}
	if got := do("GET", ""); got != `{"isInstalled":false,"installing":false}` {
		t.Fatal(got)
	}
	if _, err := routetest.Do(t, reg, "POST", "/api/worktrunk/install", ""); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("empty body: %v", err)
	}
	managed := filepath.Join(home, ".astra-app", "bin", "wt")

	releaseBase = "https://" + srv.Listener.Addr().String() + "/r/"
	asset = tarGz(t, map[string]string{"wt-aarch64-apple-darwin/wt": script, "wt-aarch64-apple-darwin/README": "x"})
	want := `{"isInstalled":true,"installing":false,"version":"9.8.7","path":"` + managed + `"}`
	if got := do("POST", `{"version":"1.2.3"}`); got != want {
		t.Fatal(got)
	}
	if uas[len(uas)-1] != "Alma-App /d/v1.2.3/wt-aarch64-apple-darwin.tar.gz" {
		t.Fatal(uas)
	}
	if _, err := os.Stat(filepath.Join(home, ".astra-app", "bin", "wt-aarch64-apple-darwin")); !os.IsNotExist(err) {
		t.Fatal("nested dir kept")
	}
	if fi, _ := os.Stat(managed); fi.Mode().Perm() != 0o755 {
		t.Fatal(fi.Mode())
	}
	n := len(uas)
	if got := do("POST", `{}`); got != want || len(uas) != n {
		t.Fatal("not force should not download", got)
	}
	if got := do("GET", ""); got != want {
		t.Fatal(got)
	}

	asset = tarGz(t, map[string]string{"other": "x"})
	os.Remove(managed)
	if got := do("POST", `{"forceReinstall":true}`); got != `{"isInstalled":false,"installing":false,"error":"Binary not found in archive"}` {
		t.Fatal(got)
	}
	if uas[len(uas)-1] != "Alma-App /d/v0.14.2/wt-aarch64-apple-darwin.tar.gz" {
		t.Fatal(uas)
	}
	releaseBase = "https://" + srv.Listener.Addr().String() + "/nope/"
	if got := do("POST", `{"forceReinstall":1}`); got != `{"isInstalled":false,"installing":false,"error":"Download failed with status 404"}` {
		t.Fatal(got)
	}
	releaseBase = "https://" + srv.Listener.Addr().String() + "/loop/"
	if got := do("POST", `{"forceReinstall":1}`); got != `{"isInstalled":false,"installing":false,"error":"Too many redirects"}` {
		t.Fatal(got)
	}
	rt.GOOS = "freebsd"
	if got := do("POST", `{"forceReinstall":1}`); got != `{"isInstalled":false,"installing":false,"error":"Unsupported platform: freebsd-arm64"}` {
		t.Fatal(got)
	}
	rt.GOOS, rt.Arch = "linux", "amd64"
	releaseBase = "https://" + srv.Listener.Addr().String() + "/r/"
	asset = tarGz(t, map[string]string{"wt": script})
	if got := do("POST", `{"forceReinstall":true,"version":"2.0.0"}`); got != want {
		t.Fatal(got)
	}
	if uas[len(uas)-1] != "Alma-App /d/v2.0.0/wt-x86_64-unknown-linux-gnu.tar.gz" {
		t.Fatal(uas)
	}
}

func TestB59Detect(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix paths")
	}
	home := t.TempDir()
	pathDir := t.TempDir()
	rt := &Runtime{Home: func() string { return home }, Env: func(k string) string {
		if k == "PATH" {
			return "/nonexistent-b59:" + pathDir
		}
		return ""
	}, GOOS: "linux", Arch: "amd64"}
	if rt.path() != "" {
		t.Fatal("found")
	}
	cargo := filepath.Join(home, ".cargo", "bin", "wt")
	os.MkdirAll(cargo, 0o755) // a directory counts, as existsSync
	if rt.path() != cargo {
		t.Fatal(rt.path())
	}
	inPath := filepath.Join(pathDir, "wt")
	os.WriteFile(inPath, []byte("#!/bin/sh\nexit 3\n"), 0o755)
	if rt.path() != cargo {
		t.Fatal("cache should hold while it exists")
	}
	rt.cached = ""
	if rt.path() != inPath {
		t.Fatal(rt.path())
	}
	if v := version(t.Context(), inPath); v != "" {
		t.Fatal(v)
	}
	os.WriteFile(inPath, []byte("#!/bin/sh\necho '  dev build  '\n"), 0o755)
	if v := version(t.Context(), inPath); v != "dev build" {
		t.Fatal(v)
	}
}

func TestB59Zip(t *testing.T) {
	dir := t.TempDir()
	p, err := extractZip(zipOf(t, map[string]string{"pkg/wt.exe": "bin"}), dir, "wt.exe")
	if err != nil || p != filepath.Join(dir, "wt.exe") {
		t.Fatal(p, err)
	}
	dir = t.TempDir()
	if _, err := extractZip(zipOf(t, map[string]string{"a/b.txt": "x"}), dir, "wt.exe"); err == nil || err.Error() != "Binary not found in archive" {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a", "b.txt")); err != nil {
		t.Fatal("extract all", err)
	}
	if _, err := extractTarGz(tarGz(t, map[string]string{"../wt": "x"}), t.TempDir(), "wt"); err == nil {
		t.Fatal("escape accepted")
	}
}
