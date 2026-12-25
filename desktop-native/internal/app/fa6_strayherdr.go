package app

import (
	"log"
	"os"
	"path/filepath"
)

// fa6MoveStrayHerdrFiles brings the herdr remote's files home. Up to
// 0.4.954 herdr.RemoteHosts kept logs/herdr-remote.log and
// herdr-remote-lan.json in mygo's PathUserData, which on Linux is
// ~/.config/Alma, while native.log, mobile-relay.log and the server's data
// live in Electron's userData, ~/.config/astra-app: two log folders, and a
// stale herdr-remote.log from the Electron days in the right one (Discord:
// pseudoyu). On macOS and Windows the two are one folder and this does
// nothing. The moved files replace the stale ones; the old logs folder
// goes when empty.
func fa6MoveStrayHerdrFiles(from, to string) {
	if from == "" || to == "" {
		return
	}
	a, err := os.Stat(from)
	if err != nil {
		return
	}
	if b, err := os.Stat(to); err == nil && os.SameFile(a, b) {
		return
	}
	move := func(src, dst string) {
		if _, err := os.Stat(src); err != nil {
			return
		}
		_ = os.MkdirAll(filepath.Dir(dst), 0o700)
		if err := os.Rename(src, dst); err != nil {
			log.Printf("[logs] moving %s to %s: %v", src, dst, err)
		}
	}
	oldLogs, newLogs := filepath.Join(from, "logs"), filepath.Join(to, "logs")
	if _, err := os.Stat(filepath.Join(oldLogs, "herdr-remote.log")); err == nil {
		// The stale pair goes; the current log and its rotation take its place.
		_ = os.Remove(filepath.Join(newLogs, "herdr-remote.log"))
		_ = os.Remove(filepath.Join(newLogs, "herdr-remote.log.1"))
	}
	for _, name := range []string{"herdr-remote.log", "herdr-remote.log.1"} {
		move(filepath.Join(oldLogs, name), filepath.Join(newLogs, name))
	}
	_ = os.Remove(oldLogs) // only when empty
	move(filepath.Join(from, "herdr-remote-lan.json"), filepath.Join(to, "herdr-remote-lan.json"))
}
