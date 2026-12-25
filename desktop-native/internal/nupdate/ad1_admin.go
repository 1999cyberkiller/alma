package nupdate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// A Mac app this user may not replace on their own: Alma.app, or the
// folder it is in, is not theirs to write — a standard (non-admin)
// account, or an app Electron's updater (Squirrel.Mac's ShipIt, which asks
// for an administrator when it must) or an installer left owned by root.
// Electron updated such an install after asking for an administrator's
// password; the native updater called it "only packaged builds can
// update" and never updated it again (Discord: closedai777). Now the
// update downloads and stages under the user's caches, and once the app
// has exited the helper asks macOS for an administrator (the system's own
// password dialog) to move the old app out and the new one in.

// ad1Elevate is the script that runs swap-admin.sh as root: its arguments
// are the target, the new app and the work dir. Tests stand in for root.
var ad1Elevate = `#!/bin/sh
exec /usr/bin/osascript -e 'on run argv' -e 'do shell script "/bin/sh " & quoted form of (item 1 of argv) & " " & quoted form of (item 2 of argv) & " " & quoted form of (item 3 of argv) & " " & quoted form of (item 4 of argv) with prompt "Alma wants to install an update." with administrator privileges' -e 'end run' "$3/swap-admin.sh" "$1" "$2" "$3"
`

// ad1SwapAdmin runs as root: move the installed app aside, the update in
// (the old one back if that fails), and remove the old app, which the
// user could not.
const ad1SwapAdmin = `#!/bin/sh
target="$1"; new="$2"; work="$3"
cd / || exit 1
mv "$target" "$work/old" || exit 1
if ! mv "$new" "$target"; then
  mv "$work/old" "$target"
  exit 1
fi
rm -rf "$work/old"
`

// ad1WorkRoot is where an update that needs an administrator is staged.
var ad1WorkRoot = func() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "me.cyberkiller1999.astra.desk.update"), nil
}

// ad1Translocated is an app macOS runs from a randomized read-only copy
// (Gatekeeper's App Translocation): it cannot update until it is moved to
// Applications.
func ad1Translocated(target string) bool {
	return strings.Contains(target, "/AppTranslocation/")
}

// ad1CanElevate reports whether a Mac app the probe could not write next
// to (err) updates with an administrator's password instead.
func (c *Config) ad1CanElevate(err error) bool {
	if c.GOOS != "darwin" || ad1Translocated(c.Target) {
		return false
	}
	return errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)
}

// ad1NeedsAdmin reports whether replacing the app takes an administrator:
// on macOS, when this user cannot write the app's folder or the bundle
// itself (moving a directory to another folder rewrites its "..").
func (c *Config) ad1NeedsAdmin() bool {
	if c.GOOS != "darwin" {
		return false
	}
	return !ad1Writable(filepath.Dir(c.Target)) || !ad1Writable(c.Target)
}

// ad1Stage writes the root half of the swap into work.
func ad1Stage(work string) error {
	if err := os.WriteFile(filepath.Join(work, "swap-admin.sh"), []byte(ad1SwapAdmin), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(work, "elevate.sh"), []byte(ad1Elevate), 0o755)
}
