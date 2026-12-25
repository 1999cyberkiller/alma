package server

import (
	"path/filepath"
	"runtime"
	"testing"
)

// G296: run_script's setup on Windows (empty stand-in files, never run).
func TestG296PTCSetupWin(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the win32 setup")
	}
	t.Setenv("ALMA_NODE_WIN_PATHS", "")
	root := t.TempDir()
	script := filepath.Join(root, "app", "server", "server.mjs")
	touch(t, script)
	bin := filepath.Join(root, "bin", "alma")
	touch(t, bin)
	s := &Server{nodeScript: script, nodeEnv: []string{"alma_port=24001", "Path=x"}}
	p, why := s.goPTCSetup()
	if p == nil || p.APIBaseURL != "http://localhost:24001" || p.AlmaBin != bin || p.Preamble == "" {
		t.Fatalf("setup %+v %q", p, why)
	}
	s.nodeEnv = append(s.nodeEnv, "Alma_Api_Url=http://example.invalid:1", "alma_bin="+script)
	if p, why = s.goPTCSetup(); p == nil || p.APIBaseURL != "http://example.invalid:1" || p.AlmaBin != script {
		t.Fatalf("env setup %+v %q", p, why)
	}
	t.Setenv("ALMA_NODE_WIN_PATHS", "1")
	if p, _ = s.goPTCSetup(); p != nil {
		t.Fatal("kill switch")
	}
}
