package app

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Electron's safeStorage (Chromium's os_crypt), as far as opening what
// Electron's Alma sealed takes:
//   - macOS: "v10" + AES-128-CBC, the key PBKDF2-SHA1 of the keychain's
//     "astra-app Safe Storage" password, salt "saltysalt", 1003 rounds, IV 16
//     spaces.
//   - Linux: the same with one round: "v11" keyed by the secret service's
//     password, "v10" by the fixed "peanuts".
//   - Windows: "v10" + a 12-byte nonce + AES-256-GCM, the key in
//     <userData>/Local State's os_crypt.encrypted_key, sealed by DPAPI.

var x3SSUndecryptable = errors.New("the remembered host could not be decrypted")

// x3SSKey is the CBC key of a password.
func x3SSKey(password string, rounds int) []byte {
	k, _ := pbkdf2.Key(sha1.New, password, []byte("saltysalt"), rounds, 16)
	return k
}

// x3SSOpenCBC opens a macOS/Linux sealed value whose 3-byte prefix is one
// of prefixes.
func x3SSOpenCBC(enc, key []byte, prefixes ...string) (string, error) {
	ok := false
	for _, p := range prefixes {
		ok = ok || bytes.HasPrefix(enc, []byte(p))
	}
	if !ok || len(key) != 16 {
		return "", x3SSUndecryptable
	}
	body := enc[3:]
	if len(body) == 0 || len(body)%aes.BlockSize != 0 {
		return "", x3SSUndecryptable
	}
	blk, _ := aes.NewCipher(key)
	out := make([]byte, len(body))
	cipher.NewCBCDecrypter(blk, bytes.Repeat([]byte{' '}, 16)).CryptBlocks(out, body)
	pad := int(out[len(out)-1])
	if pad == 0 || pad > aes.BlockSize {
		return "", x3SSUndecryptable
	}
	for _, c := range out[len(out)-pad:] {
		if int(c) != pad {
			return "", x3SSUndecryptable
		}
	}
	return string(out[:len(out)-pad]), nil
}

// x3SSOpenGCM opens a Windows sealed value.
func x3SSOpenGCM(enc, key []byte) (string, error) {
	if !bytes.HasPrefix(enc, []byte("v10")) || len(key) != 32 || len(enc) < 3+12+16 {
		return "", x3SSUndecryptable
	}
	blk, _ := aes.NewCipher(key)
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return "", err
	}
	out, err := g.Open(nil, enc[3:15], enc[15:], nil)
	if err != nil {
		return "", x3SSUndecryptable
	}
	return string(out), nil
}

// x3SSBase64 wraps an opener of raw bytes into one of RemoteHostStore's
// base64 "sealed" strings.
func x3SSBase64(open func([]byte) (string, error)) func(string) (string, error) {
	return func(sealed string) (string, error) {
		b, err := base64.StdEncoding.DecodeString(sealed)
		if err != nil {
			return "", x3SSUndecryptable
		}
		return open(b)
	}
}

// x3ElectronSealedPluginSecrets reports whether a plugin's secrets.json
// under dir/plugin-storage (the plugin's own, or one of its providers')
// still holds what macOS Electron Alma's safeStorage sealed ("v10"), which
// only Electron's key opens (electron/plugins/context.ts
// createPluginSecretStorage).
func x3ElectronSealedPluginSecrets(dir string) bool {
	root := filepath.Join(dir, "plugin-storage")
	found := false
	seen := 0
	_ = filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil || found {
			return filepath.SkipDir
		}
		if seen++; seen > 5000 {
			return filepath.SkipAll
		}
		if e.IsDir() {
			if rel, _ := filepath.Rel(root, p); rel != "." && strings.Count(filepath.ToSlash(rel), "/") >= 3 {
				return filepath.SkipDir // <plugin>/providers/<provider> is as deep as they go
			}
			return nil
		}
		if e.Name() == "secrets.json" && x3ElectronSealedSecretsFile(p) {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func x3ElectronSealedSecretsFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return false
	}
	var env struct {
		Format string `json:"format"`
		Data   string `json:"data"`
	}
	if json.Unmarshal(b, &env) != nil || env.Format != "alma-safestorage-v1" {
		return false
	}
	sealed, err := base64.StdEncoding.DecodeString(env.Data)
	return err == nil && bytes.HasPrefix(sealed, []byte("v10"))
}

// x3ElectronSealedSecretRows reports whether the secrets table
// (electron/services/secretsService.ts) holds a value Electron Alma's
// safeStorage sealed ("enc:" + base64 of "v10"), read with macOS's
// /usr/bin/sqlite3 before the server opens the database.
func x3ElectronSealedSecretRows(dir string) bool {
	db := gd1SettingsDBPath(dir)
	if _, err := os.Stat(db); err != nil {
		return false
	}
	out, err := exec.Command("/usr/bin/sqlite3", "-readonly", db,
		`SELECT 1 FROM secrets WHERE substr(encrypted_value, 1, 8) = 'enc:djEw' LIMIT 1`).Output()
	return err == nil && strings.TrimSpace(string(out)) == "1"
}
