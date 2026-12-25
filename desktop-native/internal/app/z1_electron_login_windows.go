//go:build windows

package app

import "golang.org/x/sys/windows/registry"

// z1ElectronLoginItem reports whether the user's Run key has the value
// Electron's app.setLoginItemSettings wrote (named by the AppUserModelId).
func z1ElectronLoginItem() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue("me.cyberkiller1999.astra.desk")
	return err == nil
}
