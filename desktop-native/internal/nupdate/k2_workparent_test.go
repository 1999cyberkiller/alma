package nupdate

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An installer's work folder waits in the updater's cache, not beside the
// install (Discord: 小布haly); an AppImage's stays beside the file it
// replaces.
func TestK2WorkParentInstallerInCache(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache", "astra-app-native-updater")
	target := filepath.Join(dir, "Code", "Agent", "Alma")
	u := &Updater{Config: &Config{Target: target}, CacheDir: cache}
	if got := u.k2WorkParent(K2KindNSIS); got != cache {
		t.Fatalf("NSIS work parent = %q, want %q", got, cache)
	}
	if fi, err := os.Stat(cache); err != nil || !fi.IsDir() {
		t.Fatalf("cache dir not made: %v", err)
	}
	if got := u.k2WorkParent(K2KindAppImage); got != filepath.Dir(target) {
		t.Fatalf("AppImage work parent = %q, want %q", got, filepath.Dir(target))
	}
	u.CacheDir = ""
	if got := u.k2WorkParent(K2KindNSIS); got != filepath.Dir(target) {
		t.Fatalf("NSIS without a cache = %q, want %q", got, filepath.Dir(target))
	}
}

// CleanLeftovers also clears old work folders in the cache.
func TestCleanLeftoversInCache(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	old := filepath.Join(cache, ".Alma.update-123")
	base := filepath.Join(cache, "installer.exe")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(base, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	os.Chtimes(old, past, past)
	u := &Updater{Config: &Config{Target: filepath.Join(dir, "app", "Alma")}, CacheDir: cache}
	u.CleanLeftovers()
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("old work folder kept: %v", err)
	}
	if _, err := os.Stat(base); err != nil {
		t.Fatalf("differential base removed: %v", err)
	}
}
