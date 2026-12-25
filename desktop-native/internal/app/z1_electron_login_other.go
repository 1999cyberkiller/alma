//go:build !windows

package app

// z1ElectronLoginItem: macOS keeps the login item of the same bundle
// (Astra.app, me.cyberkiller1999.astra.desk) across the update; Electron has none on
// Linux.
func z1ElectronLoginItem() bool { return false }
