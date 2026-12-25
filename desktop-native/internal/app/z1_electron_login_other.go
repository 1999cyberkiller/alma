//go:build !windows

package app

// z1ElectronLoginItem: macOS keeps the login item of the same bundle
// (Duruo.app, app.duruo.desktop) across the update; Electron has none on
// Linux.
func z1ElectronLoginItem() bool { return false }
