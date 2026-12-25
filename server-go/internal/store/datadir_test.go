package store

import (
	"path/filepath"
	"testing"
)

func TestDesktopDataDirFor(t *testing.T) {
	home := func() (string, error) { return "/home/alice", nil }
	envOf := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	if got := desktopDataDirFor("darwin", envOf(nil), home); got != filepath.Join("/home/alice", "Library", "Application Support", "astra-app") {
		t.Fatalf("darwin = %q", got)
	}
	if got := desktopDataDirFor("linux", envOf(nil), home); got != filepath.Join("/home/alice", ".config", "astra-app") {
		t.Fatalf("linux default = %q", got)
	}
	if got := desktopDataDirFor("linux", envOf(map[string]string{"XDG_CONFIG_HOME": "/xdg/cfg"}), home); got != filepath.Join("/xdg/cfg", "astra-app") {
		t.Fatalf("linux xdg = %q", got)
	}
	if got := desktopDataDirFor("windows", envOf(map[string]string{"APPDATA": "/win/roaming"}), home); got != filepath.Join("/win/roaming", "astra-app") {
		t.Fatalf("windows appdata = %q", got)
	}
	if got := desktopDataDirFor("linux", envOf(map[string]string{"ALMA_DATA_DIR": "/custom/alma"}), home); got != "/custom/alma" {
		t.Fatalf("ALMA_DATA_DIR override = %q", got)
	}
}
