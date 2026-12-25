package sidecar

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// An Electron-era command (ELECTRON_RUN_AS_NODE=1 Alma
// <Resources>/cli/x.mjs) finds its script where the native bundle keeps
// Electron's resources; other arguments stay as they are.
func TestZ1NodeArgs(t *testing.T) {
	root := t.TempDir()
	var exe, bundle, old string
	if runtime.GOOS == "darwin" {
		exe = filepath.Join(root, "Duruo.app", "Contents", "MacOS", "Alma")
		old = filepath.Join(root, "Duruo.app", "Contents", "Resources")
	} else {
		exe = filepath.Join(root, "alma")
		old = filepath.Join(root, "resources")
	}
	bundle = BundleDir(exe)
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(bundle, "resources", "cli", "x.mjs")
	if err := os.MkdirAll(filepath.Dir(moved), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(moved, nil, 0o644)
	os.MkdirAll(old, 0o755)
	kept := filepath.Join(old, "kept.mjs")
	os.WriteFile(kept, nil, 0o644)
	args := []string{"--flag", filepath.Join(old, "cli", "x.mjs"), filepath.Join(old, "cli", "gone.mjs"), kept, "rel/cli/x.mjs"}
	got := z1NodeArgs(exe, bundle, args)
	want := []string{"--flag", moved, args[2], kept, "rel/cli/x.mjs"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("arg %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestZ1RunAsNodeOff(t *testing.T) {
	t.Setenv("ELECTRON_RUN_AS_NODE", "")
	if _, handled := Z1RunAsNode("/nowhere/Alma", nil); handled {
		t.Fatal("handled without ELECTRON_RUN_AS_NODE")
	}
}
