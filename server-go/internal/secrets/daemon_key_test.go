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
	want := []string{"me.cyberkiller1999.astra.desk", "me.cyberkiller1999.astra.desk.native", "Astra"}
	if !slices.Equal(got, want) {
		t.Fatalf("DaemonKeyServices(\"\") = %v, want %v", got, want)
	}

	got = DaemonKeyServices("com.custom.alma")
	want = []string{"com.custom.alma", "me.cyberkiller1999.astra.desk", "me.cyberkiller1999.astra.desk.native", "Astra"}
	if !slices.Equal(got, want) {
		t.Fatalf("DaemonKeyServices(custom) = %v, want %v", got, want)
	}

	got = DaemonKeyServices("me.cyberkiller1999.astra.desk")
	want = []string{"me.cyberkiller1999.astra.desk", "me.cyberkiller1999.astra.desk.native", "Astra"}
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
			if service == "me.cyberkiller1999.astra.desk.test" {
				return "  " + wantKey + "\n", nil
			}
			return "", ErrDaemonKeyNotFound
		}
		daemonKeyFallback = func(string) (string, error) { return "", ErrDaemonKeyNotFound }

		got, src, err := LoadDaemonKey(context.Background(), "me.cyberkiller1999.astra.desk.test", "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != wantKey || src != "me.cyberkiller1999.astra.desk.test" {
			t.Fatalf("got (%q, %q), want (%q, me.cyberkiller1999.astra.desk.test)", got, src, wantKey)
		}
		if !slices.Equal(probed, []string{"me.cyberkiller1999.astra.desk.test"}) {
			t.Fatalf("probed = %v, want only explicit service", probed)
		}
	})

	t.Run("falls back through service list and skips invalid entries", func(t *testing.T) {
		var probed []string
		daemonKeyLookup = func(_ context.Context, service, _ string) (string, error) {
			probed = append(probed, service)
			switch service {
			case "me.cyberkiller1999.astra.desk":
				return "not-32-bytes", nil
			case "me.cyberkiller1999.astra.desk.native":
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
		if got != wantKey || src != "me.cyberkiller1999.astra.desk.native" {
			t.Fatalf("got (%q, %q), want (%q, me.cyberkiller1999.astra.desk.native)", got, src, wantKey)
		}
		if !slices.Equal(probed, []string{"me.cyberkiller1999.astra.desk", "me.cyberkiller1999.astra.desk.native"}) {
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
