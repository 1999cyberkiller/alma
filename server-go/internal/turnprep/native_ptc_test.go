package turnprep

import (
	"testing"

	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// G33a: a run_script setup built in Go is used in place of Node's, with
// the turn's working directory.
func TestBuildNativePTC(t *testing.T) {
	env := map[string]string{"ALMA_GO_BRIDGE_SECRET": "x", "ALMA_GO_TOOL_APPROVAL_URL": "u"}
	goP := &nodebridge.TurnNativePTC{Preamble: "pre", APIBaseURL: "http://localhost:24001", AlmaBin: "alma", WorkingDirectory: "ignored"}
	nodeP := &nodebridge.TurnNativeTools{RunScript: &nodebridge.TurnNativeRunScript{PTC: &nodebridge.TurnNativePTC{Preamble: "node"}}}
	cases := []struct {
		name         string
		env          map[string]string
		root, hostID string
		catalog      []string
		node         *nodebridge.TurnNativeTools
		wantDir      string
		wantGo       bool
		wantBorrowed bool
	}{
		{name: "root", root: "/w", catalog: []string{"Read", "run_script"}, wantGo: true, wantDir: "/w"},
		{name: "default root", catalog: []string{"run_script"}, wantGo: true, wantDir: "/d"},
		{name: "remote", root: "/w", hostID: "h", catalog: []string{"run_script"}, wantGo: true, wantDir: ""},
		{name: "Node's setup is not used", root: "/w", catalog: []string{"run_script"}, node: nodeP, wantGo: true, wantDir: "/w"},
		{name: "no run_script", root: "/w", catalog: []string{"Read"}, node: nodeP, wantBorrowed: true},
		{name: "task runtime Node's", env: map[string]string{"ALMA_NODE_GEN_TASK_RUNTIME": "1"}, root: "/w", catalog: []string{"run_script"}},
		{name: "owner Node's", env: map[string]string{"ALMA_NODE_GEN_OWNER": "1"}, root: "/w", catalog: []string{"run_script"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := map[string]string{}
			for k, v := range env {
				e[k] = v
			}
			for k, v := range c.env {
				e[k] = v
			}
			in := NativeInputs{Getenv: envOf(e), GOOS: "darwin", Allowed: true, Root: c.root, HostID: c.hostID, DefaultRoot: "/d", Catalog: c.catalog, PTC: goP}
			cfg, borrowed := BuildNative(in, c.node)
			if cfg.RunScript == nil {
				t.Fatal("no runScript block")
			}
			got := cfg.RunScript.PTC
			switch {
			case c.wantGo:
				if got == nil || got == goP || got.Preamble != "pre" || got.APIBaseURL != goP.APIBaseURL || got.AlmaBin != "alma" || got.WorkingDirectory != c.wantDir {
					t.Fatalf("ptc %+v", got)
				}
			case c.wantBorrowed:
				if got == nil || got.Preamble != "node" {
					t.Fatalf("ptc %+v", got)
				}
			default:
				if got != nil {
					t.Fatalf("ptc %+v, want none", got)
				}
			}
			for _, b := range borrowed {
				if b == "ptc" && !c.wantBorrowed {
					t.Errorf("borrowed %v", borrowed)
				}
			}
			if goP.WorkingDirectory != "ignored" {
				t.Fatal("Go's setup was written to")
			}
		})
	}
}
