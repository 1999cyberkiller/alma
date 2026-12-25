//go:build darwin

package app

import (
	"errors"
	"os/exec"
	"strings"

	"github.com/egoist/mygo"
)

// x3SafeStorageUnsealer opens Electron's safeStorage with the login
// keychain's "astra-app Safe Storage" password (account "astra-app Key"). The
// keychain asks the user first, as the item is Electron Alma's.
func x3SafeStorageUnsealer(string) (func(string) (string, error), error) {
	pw := ""
	for _, args := range [][]string{
		{"find-generic-password", "-w", "-s", "astra-app Safe Storage", "-a", "astra-app Key"},
		{"find-generic-password", "-w", "-s", "astra-app Safe Storage"},
	} {
		out, err := exec.Command("/usr/bin/security", args...).Output()
		if err == nil && strings.TrimSpace(string(out)) != "" {
			pw = strings.TrimSpace(string(out))
			break
		}
	}
	if pw == "" {
		return nil, errors.New(`could not read "astra-app Safe Storage" from the login Keychain`)
	}
	key := x3SSKey(pw, 1003)
	return x3SSBase64(func(b []byte) (string, error) { return x3SSOpenCBC(b, key, "v10") }), nil
}

// x3SafeStorageGCMKey is Windows' (x3_safestorage_windows.go): here
// Electron's key is not handed to the server.
func x3SafeStorageGCMKey(string) ([]byte, error) { return nil, errors.ErrUnsupported }

// x3SafeStorageCBCKey is Electron Alma's safeStorage key, from the login
// Keychain's "astra-app Safe Storage" item (account "astra-app Key"), read in this
// process: the app has Electron Alma's identity (me.cyberkiller1999.astra.desk, the same
// team), so the item's access list lets it in without /usr/bin/security's
// prompt; where macOS still asks, it asks for Alma.
func x3SafeStorageCBCKey() ([]byte, error) {
	pw, err := mygo.Secrets.Service("astra-app Safe Storage").Get("astra-app Key")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(pw)) == "" {
		return nil, errors.New(`"astra-app Safe Storage" is empty`)
	}
	return x3SSKey(string(pw), 1003), nil
}
