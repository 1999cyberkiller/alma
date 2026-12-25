package secrets

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func testKeyBase64() string {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i + 1)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func TestDaemonKeyServicesOrderAndDedup(t *testing.T) {
	got := DaemonKeyServices("")
	want := []string{"app.duruo.desktop", "app.duruo.desktop.native", "Duruo"}
	if !slices.Equal(got, want) {
		t.Fatalf("DaemonKeyServices(\"\") = %v, want %v", got, want)
	}

	got = DaemonKeyServices("com.custom.alma")
	want = []string{"com.custom.alma", "app.duruo.desktop", "app.duruo.desktop.native", "Duruo"}
	if !slices.Equal(got, want) {
		t.Fatalf("DaemonKeyServices(custom) = %v, want %v", got, want)
	}

	got = DaemonKeyServices("app.duruo.desktop")
	want = []string{"app.duruo.desktop", "app.duruo.desktop.native", "Duruo"}
	if !slices.Equal(got, want) {
		t.Fatalf("DaemonKeyServices(dup) = %v, want %v", got, want)
	}
}

func TestLoadDaemonKeyWithMockProvider(t *testing.T) {
	wantKey := testKeyBase64()

	origLookup := daemonKeyLookup
	origFallback := daemonKeyFallback
	t.Cleanup(func() {
		daemonKeyLookup = origLookup
		daemonKeyFallback = origFallback
	})

	t.Run("picks explicit service first", func(t *testing.T) {
		var probed []string
		daemonKeyLookup = func(_ context.Context, service, account string) (string, error) {
			if account != DaemonKeyAccount {
				t.Errorf("account = %q, want %q", account, DaemonKeyAccount)
			}
			probed = append(probed, service)
			if service == "app.duruo.desktop.test" {
				return "  " + wantKey + "\n", nil
			}
			return "", ErrDaemonKeyNotFound
		}
		daemonKeyFallback = func(string) (string, error) { return "", ErrDaemonKeyNotFound }

		got, src, err := LoadDaemonKey(context.Background(), "app.duruo.desktop.test", "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != wantKey || src != "app.duruo.desktop.test" {
			t.Fatalf("got (%q, %q), want (%q, app.duruo.desktop.test)", got, src, wantKey)
		}
		if !slices.Equal(probed, []string{"app.duruo.desktop.test"}) {
			t.Fatalf("probed = %v, want only explicit service", probed)
		}
	})

	t.Run("falls back through service list and skips invalid entries", func(t *testing.T) {
		var probed []string
		daemonKeyLookup = func(_ context.Context, service, _ string) (string, error) {
			probed = append(probed, service)
			switch service {
			case "app.duruo.desktop":
				return "not-32-bytes", nil
			case "app.duruo.desktop.native":
				return wantKey, nil
			default:
				return "", ErrDaemonKeyNotFound
			}
		}
		daemonKeyFallback = func(string) (string, error) { return "", ErrDaemonKeyNotFound }

		got, src, err := LoadDaemonKey(context.Background(), "", "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != wantKey || src != "app.duruo.desktop.native" {
			t.Fatalf("got (%q, %q), want (%q, app.duruo.desktop.native)", got, src, wantKey)
		}
		if !slices.Equal(probed, []string{"app.duruo.desktop", "app.duruo.desktop.native"}) {
			t.Fatalf("probed = %v", probed)
		}
	})

	t.Run("uses fallback keyfile when credential store unavailable", func(t *testing.T) {
		daemonKeyLookup = func(context.Context, string, string) (string, error) {
			return "", errors.ErrUnsupported
		}
		daemonKeyFallback = func(dataDir string) (string, error) {
			if dataDir != "/tmp/alma-data" {
				t.Errorf("dataDir = %q", dataDir)
			}
			return wantKey, nil
		}

		got, src, err := LoadDaemonKey(context.Background(), "", "/tmp/alma-data")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != wantKey || src != "keyfile" {
			t.Fatalf("got (%q, %q), want (%q, keyfile)", got, src, wantKey)
		}
	})

	t.Run("returns ErrDaemonKeyNotFound when nothing found", func(t *testing.T) {
		daemonKeyLookup = func(context.Context, string, string) (string, error) {
			return "", ErrDaemonKeyNotFound
		}
		daemonKeyFallback = func(string) (string, error) {
			return "", ErrDaemonKeyNotFound
		}

		_, _, err := LoadDaemonKey(context.Background(), "", "")
		if !errors.Is(err, ErrDaemonKeyNotFound) {
			t.Fatalf("err = %v, want ErrDaemonKeyNotFound", err)
		}
	})
}

func TestMirroredKeyFilePathsIncludesDataDir(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "."+DaemonKeyAccount+".key")
	if err := os.WriteFile(p, []byte(testKeyBase64()), 0o600); err != nil {
		t.Fatal(err)
	}
	paths := mirroredKeyFilePaths(dir)
	if !slices.Contains(paths, p) {
		t.Fatalf("mirroredKeyFilePaths(%q) = %v, missing %q", dir, paths, p)
	}
}
