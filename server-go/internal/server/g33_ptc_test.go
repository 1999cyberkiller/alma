package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/turntools"
)

func g33Server(t *testing.T, env ...string) (*Server, string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "a", "b", "dist", "server.mjs")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return &Server{nodeScript: script, nodeEnv: env}, dir
}

func touch(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, nil, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestGoPTCSetupBaseURL(t *testing.T) {
	s, _ := g33Server(t, "ALMA_PORT=23005")
	p, why := s.goPTCSetup()
	if p == nil || p.APIBaseURL != "http://localhost:23005" || p.Preamble != turntools.PTCPreamble() || p.AlmaBin != "astra-app" || p.WorkingDirectory != "" {
		t.Fatalf("setup %+v (%s)", p, why)
	}
	s, _ = g33Server(t, "ALMA_PORT=23005", "ALMA_API_URL=http://127.0.0.1:9/x")
	if p, _ := s.goPTCSetup(); p == nil || p.APIBaseURL != "http://127.0.0.1:9/x" {
		t.Fatalf("setup %+v", p)
	}
	s, _ = g33Server(t)
	if p, why := s.goPTCSetup(); p != nil || why != "no ALMA_PORT" {
		t.Fatalf("setup %+v (%s)", p, why)
	}
	if p, why := (&Server{nodeEnv: []string{"ALMA_PORT=1"}}).goPTCSetup(); p != nil || why == "" {
		t.Fatalf("no bundle: setup %+v (%s)", p, why)
	}
}

// resolveAlmaBin's order: ALMA_BIN, <cwd>/bin/alma, the bundle's
// ../../bin/alma, then ../../../bin/alma; 'astra-app' when none exists.
func TestGoPTCAlmaBin(t *testing.T) {
	s, dir := g33Server(t, "ALMA_PORT=1", "ALMA_BIN="+filepath.Join(t.TempDir(), "missing"))
	if b, _ := s.almaBin(); b != "astra-app" {
		t.Fatalf("none: %s", b)
	}
	far := filepath.Join(dir, "bin", "alma")
	touch(t, far)
	if b, _ := s.almaBin(); b != far {
		t.Fatalf("../../..: %s", b)
	}
	near := filepath.Join(dir, "a", "bin", "alma")
	touch(t, near)
	if b, _ := s.almaBin(); b != near {
		t.Fatalf("../..: %s", b)
	}
	explicit := filepath.Join(t.TempDir(), "alma-cli")
	touch(t, explicit)
	s.nodeEnv = append(s.nodeEnv, "ALMA_BIN="+explicit)
	if b, _ := s.almaBin(); b != explicit {
		t.Fatalf("ALMA_BIN: %s", b)
	}
}

func TestComparePTCSetup(t *testing.T) {
	s, _ := g33Server(t, "ALMA_PORT=23005")
	root := "/w"
	node := func(api, wd string) *nodebridge.TurnPrepareResponse {
		return &nodebridge.TurnPrepareResponse{WorkspacePath: &root, NativeTools: &nodebridge.TurnNativeTools{RunScript: &nodebridge.TurnNativeRunScript{
			PTC: &nodebridge.TurnNativePTC{Preamble: turntools.PTCPreamble(), APIBaseURL: api, AlmaBin: "astra-app", WorkingDirectory: wd}}}}
	}
	said := func(th string) string {
		v, _ := ptcCompared.Load(th)
		m, _ := v.(string)
		return m
	}
	s.comparePTCSetup("g33-agree", ptcSetupOf(node("http://localhost:23005", "/w")))
	if m := said("g33-agree"); m != "setup agrees with Node's" {
		t.Fatalf("agree: %q", m)
	}
	s.comparePTCSetup("g33-api", ptcSetupOf(node("http://localhost:1", "/w")))
	if m := said("g33-api"); m != "setup mismatch: apiBaseUrl http://localhost:23005 vs Node's http://localhost:1" {
		t.Fatalf("api: %q", m)
	}
	s.comparePTCSetup("g33-wd", ptcSetupOf(node("http://localhost:23005", "/elsewhere")))
	if m := said("g33-wd"); m != "setup mismatch: workingDirectory /w vs Node's /elsewhere" {
		t.Fatalf("wd: %q", m)
	}
}
