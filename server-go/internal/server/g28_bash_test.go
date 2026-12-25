package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestG28RunningCliWrapper(t *testing.T) {
	got := runningCliWrapper("/a b/node", "/x/it's/alma", true)
	want := "#!/bin/sh\nexec env ELECTRON_RUN_AS_NODE=1 '/a b/node' '/x/it'\\''s/alma' \"$@\"\n"
	if got != want {
		t.Fatalf("wrapper %q, want %q", got, want)
	}
	if got := runningCliWrapper("/r/bun", "/r/cli/alma", false); got != "#!/bin/sh\nexec '/r/bun' '/r/cli/alma' \"$@\"\n" {
		t.Fatalf("packaged wrapper %q", got)
	}
}

func TestG28EnhancedEnv(t *testing.T) {
	home := t.TempDir()
	scratch := filepath.Join(home, "scratch")
	if err := os.MkdirAll(scratch, 0o777); err != nil {
		t.Fatal(err)
	}
	e := &orderedEnv{m: map[string]string{}}
	e.set("PATH", "/usr/bin:/usr/local/bin")
	e.set("HOME", home)
	e.set("API_SERVER_PORT", "24001")
	env := bashEnhancedEnv(e, home, "/cli", "/opt/app/dist", scratch)
	parts := strings.Split(env["PATH"], ":")
	if parts[0] != "/cli" || parts[1] != filepath.Join(home, ".local", "bin") || parts[2] != "/opt/bin" {
		t.Fatalf("PATH head %q", parts[:3])
	}
	n := 0
	for _, p := range parts {
		if p == "/usr/local/bin" {
			n++
		}
	}
	if n != 1 || !strings.HasSuffix(env["PATH"], ":/usr/bin:/usr/local/bin") {
		t.Fatalf("PATH %q", env["PATH"])
	}
	if env["TMPDIR"] != scratch || env["TMP"] != scratch || env["TEMP"] != scratch || env["CI"] != "1" ||
		env["DEBIAN_FRONTEND"] != "noninteractive" || env["ALMA_API_URL"] != "http://localhost:24001" || env["HOME"] != home {
		t.Fatalf("env %v", env)
	}
}

func TestG28NvmDir(t *testing.T) {
	home := t.TempDir()
	for _, v := range []string{"v18.1.0", "v20.3.1", "v20.11.0", "v22.0.0"} {
		if err := os.MkdirAll(filepath.Join(home, ".nvm", "versions", "node", v), 0o777); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(filepath.Join(home, ".nvm", "alias"), 0o777)
	os.WriteFile(filepath.Join(home, ".nvm", "alias", "default"), []byte("20\n"), 0o666)
	e := &orderedEnv{m: map[string]string{}}
	dirs := bashDevToolDirs(e, home)
	// String order: v20.11.0 < v20.3.1, so the last v20 is v20.3.1 (as Node's sort()).
	if dirs[4] != filepath.Join(home, ".nvm", "versions", "node", "v20.3.1", "bin") {
		t.Fatalf("nvm dir %q", dirs[4])
	}
}
