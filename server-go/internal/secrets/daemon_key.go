package secrets

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DaemonKeyAccount is the OS credential-store account name desktop-native
// uses for the 32-byte safeStorage key (desktop-native/internal/app/ss_server_key.go).
const DaemonKeyAccount = "server-safe-storage-key"

// ErrDaemonKeyNotFound indicates no matching entry exists in the OS credential store.
var ErrDaemonKeyNotFound = errors.New("secrets: daemon key not found in credential store")

// defaultDaemonServices lists the mygo.Secrets service names desktop-native
// may have stored DaemonKeyAccount under, in priority order:
//   - me.cyberkiller1999.astra.desk: packaged release builds (almapack/stage.go)
//   - me.cyberkiller1999.astra.desk.native: local mygo.json dev builds
//   - Astra: go run fallback (mygo App.Name())
var defaultDaemonServices = []string{
	"me.cyberkiller1999.astra.desk",
	"me.cyberkiller1999.astra.desk.native",
	"Astra",
}

// daemonKeyTimeout bounds the OS credential store lookup (allowing time for
// a first-run macOS Keychain prompt without hanging daemon startup forever).
var daemonKeyTimeout = 30 * time.Second

// daemonKeyLookup reads a single (service, account) secret from the OS store.
// Replaced in unit tests.
var daemonKeyLookup = platformLookupDaemonKey

// daemonKeyFallback reads any OS-specific mirrored key file (Linux / Windows
// ks_keyfile.go) when the credential store cannot answer. Replaced in unit tests.
var daemonKeyFallback = platformFallbackDaemonKey

// DaemonKeyServices returns the deduplicated list of credential-store service
// names to probe for DaemonKeyAccount.
func DaemonKeyServices(explicit string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	add(explicit)
	for _, s := range defaultDaemonServices {
		add(s)
	}
	return out
}

// LoadDaemonKey loads the 32-byte base64 safeStorage key from the OS
// credential store (or platform mirrored key file) so a background daemon
// started by launchd/systemd decrypts the exact same secrets table and
// channel credentials as the desktop app without ever storing the raw key
// in a .plist or .service file.
func LoadDaemonKey(ctx context.Context, explicitService, dataDir string) (keyBase64, source string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tctx, cancel := context.WithTimeout(ctx, daemonKeyTimeout)
	defer cancel()

	var lastErr error
	for _, svc := range DaemonKeyServices(explicitService) {
		raw, lerr := daemonKeyLookup(tctx, svc, DaemonKeyAccount)
		if lerr == nil {
			if canonical, ok := normalizeDaemonKey(raw); ok {
				return canonical, svc, nil
			}
			lastErr = fmt.Errorf("credential store entry %q/%q is not a valid 32-byte base64 key", svc, DaemonKeyAccount)
			continue
		}
		if !errors.Is(lerr, ErrDaemonKeyNotFound) && !errors.Is(lerr, errors.ErrUnsupported) {
			lastErr = lerr
		}
		if tctx.Err() != nil {
			break
		}
	}

	if raw, ferr := daemonKeyFallback(dataDir); ferr == nil {
		if canonical, ok := normalizeDaemonKey(raw); ok {
			return canonical, "keyfile", nil
		}
	}

	if lastErr != nil {
		return "", "", lastErr
	}
	return "", "", ErrDaemonKeyNotFound
}

func normalizeDaemonKey(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	decoded := Key(trimmed)
	if len(decoded) != 32 {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(decoded), true
}

// mirroredKeyFilePaths returns candidate paths where desktop-native's
// ks_keyfile.go mirrors .server-safe-storage-key.key (PathUserData / dataDir).
func mirroredKeyFilePaths(dataDir string) []string {
	name := "." + DaemonKeyAccount + ".key"
	var dirs []string
	if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
		dirs = append(dirs, filepath.Join(cfg, "Astra"), filepath.Join(cfg, "astra-app"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
			dirs = append(dirs, filepath.Join(x, "Astra"))
		}
		dirs = append(dirs, filepath.Join(home, ".config", "Astra"))
	}
	if dataDir != "" {
		dirs = append(dirs, dataDir)
	}
	seen := map[string]bool{}
	var paths []string
	for _, d := range dirs {
		p := filepath.Join(d, name)
		if seen[p] {
			continue
		}
		seen[p] = true
		paths = append(paths, p)
	}
	return paths
}
