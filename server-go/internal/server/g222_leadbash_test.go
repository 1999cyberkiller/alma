package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/lead"
)

// G222: Runner.LeadBash refuses what bash.ts' leadBashGate refuses, for a
// chat that leads only (the leads Go keeps, else their store).
func TestG222LeadBash(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("ALMA_USER_DATA_DIR", dir)
	file := filepath.Join(dir, "leads", "leads.json")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"version":2,"leads":{"alma:t":{"ref":"alma:t","active":true,"children":[]}},"handoffs":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Server{{}, {leads: lead.New(lead.Options{File: file})}} {
		if got := s.leadBash("t", "astra-app lead status"); got != "" {
			t.Fatalf("alma refused: %q", got)
		}
		got := s.leadBash("t", "rm -rf build")
		if why := lead.BashRefusal("rm -rf build"); why == "" || got != lead.BashDenial(why) || !strings.HasPrefix(got, "Refused: ") {
			t.Fatalf("rm: %q", got)
		}
		if got := s.leadBash("other", "rm -rf build"); got != "" {
			t.Fatalf("not a lead: %q", got)
		}
		if got := s.leadBash("", "rm -rf build"); got != "" {
			t.Fatalf("no thread: %q", got)
		}
	}
	t.Setenv("ALMA_NODE_LEAD_BASH", "1")
	if leadBashInGo() {
		t.Fatal("kill switch")
	}
}
