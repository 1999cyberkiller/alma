//go:build linux

package app

import (
	"errors"
	"os/exec"
	"strings"
)

// x3SafeStorageUnsealer opens Electron's safeStorage: "v10" with the fixed
// password, "v11" with the secret service's (secret-tool, the libsecret
// entry os_crypt keeps for the app), when one answers.
func x3SafeStorageUnsealer(string) (func(string) (string, error), error) {
	v10 := x3SSKey("peanuts", 1)
	v11 := z6wKWalletKey() // z6w_kwallet_linux.go: KDE's kwallet backends
	for _, app := range []string{"astra-app", "Astra"} {
		if v11 != nil {
			break
		}
		out, err := exec.Command("secret-tool", "lookup", "xdg:schema", "chrome_libsecret_os_crypt_password_v2", "application", app).Output()
		if err == nil && strings.TrimSpace(string(out)) != "" {
			v11 = x3SSKey(strings.TrimSpace(string(out)), 1)
			break
		}
	}
	return x3SSBase64(func(b []byte) (string, error) {
		if v11 != nil {
			if s, err := x3SSOpenCBC(b, v11, "v11"); err == nil {
				return s, nil
			}
		}
		return x3SSOpenCBC(b, v10, "v10")
	}), nil
}

// x3SafeStorageGCMKey is Windows' (x3_safestorage_windows.go): here
// Electron's key is not handed to the server.
func x3SafeStorageGCMKey(string) ([]byte, error) { return nil, errors.ErrUnsupported }

// x3SafeStorageCBCKey is macOS's (x3_safestorage_darwin.go).
func x3SafeStorageCBCKey() ([]byte, error) { return nil, errors.ErrUnsupported }
