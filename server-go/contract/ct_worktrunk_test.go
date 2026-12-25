//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var worktrunkStatusShape = obj{
	"isInstalled": "bool", "installing?": "bool", "version?": "string", "path?": "string", "error?": "string",
}

// wtSandboxHome is the server's HOME (the harness sandbox), from the
// personal skills dir it reports ($HOME/.config/astra-app/skills).
func wtSandboxHome(t *testing.T, c *ctClient) string {
	t.Helper()
	p := str(c.get("/api/skills-path").Want(200).Obj()["personalPath"])
	home := strings.TrimSuffix(p, filepath.Join(".config", "astra-app", "skills"))
	if home == p || home == "" {
		t.Fatalf("cannot derive the sandbox HOME from skills path %q", p)
	}
	return filepath.Clean(home)
}

func TestCtWorktrunk(t *testing.T) {
	c := newClient(t)
	// route: GET /api/worktrunk/status
	assertShape(t, "GET /api/worktrunk/status", c.get("/api/worktrunk/status").Want(200).Obj(), worktrunkStatusShape)

	// A fake managed binary in the sandbox's ~/.astra-app/bin takes priority over
	// anything on PATH, so both routes answer without downloading.
	home := wtSandboxHome(t, c)
	bin := filepath.Join(home, ".astra-app", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(bin, "wt")
	if _, err := os.Stat(wt); err == nil {
		t.Fatalf("%s already exists", wt)
	}
	if err := os.WriteFile(wt, []byte("#!/bin/sh\necho \"wt 9.9.9\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		os.Remove(wt)
		c.get("/api/worktrunk/status") // drop the cached path
	})

	st := c.get("/api/worktrunk/status").Want(200).Obj()
	assertShape(t, "status with wt", st, obj{"isInstalled": true, "installing": false, "version": "9.9.9", "path": "string"})
	if p, _ := filepath.EvalSymlinks(str(st["path"])); p != mustEval(t, wt) {
		t.Fatalf("status path %v, want %s", st["path"], wt)
	}

	// route: POST /api/worktrunk/install
	got := c.post("/api/worktrunk/install", map[string]any{}).Want(200).Obj()
	assertShape(t, "POST /api/worktrunk/install", got, worktrunkStatusShape)
	assertShape(t, "install when present", got, obj{"isInstalled": true, "installing": false, "version": "9.9.9"})

	// Without the binary the managed path is no longer reported.
	os.Remove(wt)
	if p := str(c.get("/api/worktrunk/status").Want(200).Obj()["path"]); p != "" && mustEval(t, filepath.Dir(p)) == mustEval(t, bin) {
		t.Fatalf("status still reports the removed managed binary %s", p)
	}
}

func mustEval(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		return p
	}
	return r
}
