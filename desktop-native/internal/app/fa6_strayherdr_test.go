package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFa6MoveStrayHerdrFiles(t *testing.T) {
	root := t.TempDir()
	// ~/.config/Alma and ~/.config/astra-app on Linux; distinct names here, so
	// a case-insensitive file system keeps them apart too.
	from, to := filepath.Join(root, "mygo-userdata"), filepath.Join(root, "electron-userdata")
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			return "<missing>"
		}
		return string(b)
	}
	write(filepath.Join(from, "logs", "herdr-remote.log"), "current")
	write(filepath.Join(from, "herdr-remote-lan.json"), "{}")
	write(filepath.Join(to, "logs", "herdr-remote.log"), "stale 11-08")
	write(filepath.Join(to, "logs", "herdr-remote.log.1"), "stale older")
	write(filepath.Join(to, "logs", "native.log"), "native")

	fa6MoveStrayHerdrFiles(from, to)

	if got := read(filepath.Join(to, "logs", "herdr-remote.log")); got != "current" {
		t.Fatalf("herdr-remote.log = %q", got)
	}
	if got := read(filepath.Join(to, "logs", "herdr-remote.log.1")); got != "<missing>" {
		t.Fatalf("stale rotation kept: %q", got)
	}
	if got := read(filepath.Join(to, "herdr-remote-lan.json")); got != "{}" {
		t.Fatalf("lan file = %q", got)
	}
	if got := read(filepath.Join(to, "logs", "native.log")); got != "native" {
		t.Fatalf("native.log touched: %q", got)
	}
	if _, err := os.Stat(filepath.Join(from, "logs")); !os.IsNotExist(err) {
		t.Fatalf("old logs folder still there: %v", err)
	}

	// Same folder (macOS/Windows, case-insensitive): nothing moves.
	write(filepath.Join(to, "logs", "herdr-remote.log.1"), "rotation")
	fa6MoveStrayHerdrFiles(to, to)
	if got := read(filepath.Join(to, "logs", "herdr-remote.log.1")); got != "rotation" {
		t.Fatalf("same-folder run removed the rotation: %q", got)
	}
}
