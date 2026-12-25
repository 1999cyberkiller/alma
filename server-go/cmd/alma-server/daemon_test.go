package main

import (
	"context"
	"encoding/base64"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestParseArgsDaemon(t *testing.T) {
	t.Setenv("ALMA_DAEMON", "")
	t.Setenv("ALMA_PORT", "")
	t.Setenv("ALMA_DATA_DIR", "")

	o := parseArgs([]string{"serve", "--daemon", "--port", "23005", "--data-dir", "/tmp/alma-test"})
	if o.err || o.command != "serve" || !o.daemon || o.port != 23005 || o.dataDir != "/tmp/alma-test" {
		t.Fatalf("parseArgs(--daemon) = %+v", o)
	}

	t.Setenv("ALMA_DAEMON", "1")
	o2 := parseArgs([]string{"serve"})
	if o2.err || !o2.daemon {
		t.Fatalf("parseArgs(ALMA_DAEMON=1) = %+v", o2)
	}

	t.Setenv("ALMA_DAEMON", "0")
	o3 := parseArgs([]string{"serve"})
	if o3.err || o3.daemon {
		t.Fatalf("parseArgs(ALMA_DAEMON=0) = %+v", o3)
	}

	o4 := parseArgs([]string{"--build-version"})
	if o4.err || o4.command != "build-version" {
		t.Fatalf("parseArgs(--build-version) = %+v", o4)
	}
}

func TestPrepareDaemonEnvLoadsKeyWithoutMutatingProcessEnv(t *testing.T) {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(42 + i)
	}
	wantKey := base64.StdEncoding.EncodeToString(raw)

	origLoader := daemonKeyLoader
	t.Cleanup(func() { daemonKeyLoader = origLoader })

	var calls int
	var gotSvc, gotDir string
	daemonKeyLoader = func(_ context.Context, svc, dir string) (string, string, error) {
		calls++
		gotSvc, gotDir = svc, dir
		return wantKey, "me.cyberkiller1999.astra.desk", nil
	}

	dir := t.TempDir()
	t.Setenv("ALMA_SAFE_STORAGE_KEY", "")
	env, dataDir := prepareDaemonEnv(context.Background(), []string{"ALMA_KEYCHAIN_SERVICE=me.cyberkiller1999.astra.desk"}, options{
		command: "serve",
		daemon:  true,
		dataDir: dir,
	})
	if calls != 1 {
		t.Fatalf("loader calls = %d, want 1", calls)
	}
	if gotSvc != "me.cyberkiller1999.astra.desk" {
		t.Fatalf("service = %q, want me.cyberkiller1999.astra.desk", gotSvc)
	}
	absDir, _ := filepath.Abs(dir)
	if dataDir != absDir || gotDir != absDir {
		t.Fatalf("dataDir = %q (gotDir=%q), want %q", dataDir, gotDir, absDir)
	}
	if got := getEnvValue(env, "ALMA_SAFE_STORAGE_KEY"); got != wantKey {
		t.Fatalf("child ALMA_SAFE_STORAGE_KEY = %q, want %q", got, wantKey)
	}
	if got := getEnvValue(env, "ALMA_DAEMON"); got != "1" {
		t.Fatalf("child ALMA_DAEMON = %q, want 1", got)
	}
	if got := getEnvValue(env, "ALMA_KEYCHAIN_SERVICE"); got != "" {
		t.Fatalf("child leaked ALMA_KEYCHAIN_SERVICE = %q", got)
	}
	if got := os.Getenv("ALMA_SAFE_STORAGE_KEY"); got != "" {
		t.Fatalf("os.Environ leaked ALMA_SAFE_STORAGE_KEY = %q", got)
	}

	// Non-daemon mode must not invoke keychain loader.
	calls = 0
	env2, _ := prepareDaemonEnv(context.Background(), nil, options{command: "serve", daemon: false, dataDir: dir})
	if calls != 0 {
		t.Fatalf("non-daemon loader calls = %d, want 0", calls)
	}
	if got := getEnvValue(env2, "ALMA_SAFE_STORAGE_KEY"); got != "" {
		t.Fatalf("non-daemon unexpectedly got key %q", got)
	}

	// Pre-set ALMA_SAFE_STORAGE_KEY must be preserved without calling loader.
	calls = 0
	env3, _ := prepareDaemonEnv(context.Background(), []string{"ALMA_SAFE_STORAGE_KEY=" + wantKey}, options{
		command: "serve",
		daemon:  true,
		dataDir: dir,
	})
	if calls != 0 {
		t.Fatalf("pre-set key should not invoke loader, got %d calls", calls)
	}
	if got := getEnvValue(env3, "ALMA_SAFE_STORAGE_KEY"); got != wantKey {
		t.Fatalf("pre-set key lost: %q", got)
	}
}

func TestListenDaemonStrictAndRetry(t *testing.T) {
	// Occupy an ephemeral port briefly, release it after 200ms, and confirm
	// listenDaemon binds the exact port instead of drifting to port+1.
	holder, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := holder.Addr().(*net.TCPAddr).Port
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = holder.Close()
	}()
	l, err := listenDaemon(port, 2*time.Second)
	if err != nil {
		t.Fatalf("listenDaemon after release failed: %v", err)
	}
	if got := l.Addr().(*net.TCPAddr).Port; got != port {
		l.Close()
		t.Fatalf("bound port = %d, want %d", got, port)
	}
	defer l.Close()

	// While held continuously, listenDaemon must fail rather than silently move to port+1.
	if l2, err := listenDaemon(port, 200*time.Millisecond); err == nil {
		l2.Close()
		t.Fatalf("expected error while port %d (%s) is held", port, strconv.Itoa(port))
	}
}
