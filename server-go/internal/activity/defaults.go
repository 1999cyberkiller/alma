package activity

// G22: activityRecorderService.ts DEFAULT_CONFIG and activityRecorderPolicy.ts
// (the sensitive-apps defaults and their upgrade), for the config a Node
// started now would hold with no settings.activityRecorder.

import (
	"path/filepath"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// sensitiveApps is DEFAULT_SENSITIVE_APPS.
var sensitiveApps = []string{
	"com.apple.keychainaccess",
	"com.apple.Passwords",
	"com.1password.1password",
	"com.agilebits.onepassword7",
	"com.bitwarden.desktop",
	"com.lastpass.LastPass",
	"com.dashlane.dashlanephonefinal",
}

// legacySensitiveApps is LEGACY_DEFAULT_SENSITIVE_APPS.
var legacySensitiveApps = [][]string{
	{"com.apple.keychainaccess", "com.1password.1password", "com.agilebits.onepassword7", "org.bitwarden.desktop", "com.lastpass.LastPass", "com.dashlane.dashlanephonefinal"},
	{"com.apple.keychainaccess", "com.1password.1password", "org.bitwarden.desktop", "com.lastpass.LastPass"},
}

func defaultSensitiveApps() []any {
	out := make([]any, len(sensitiveApps))
	for i, a := range sensitiveApps {
		out[i] = a
	}
	return out
}

func includes(list []any, x any) bool {
	for _, v := range list {
		if v == x {
			return true
		}
	}
	return false
}

// upgradeSensitiveApps is upgradeSensitiveApps, spread into a new array.
func upgradeSensitiveApps(list []any) []any {
	for _, legacy := range legacySensitiveApps {
		same := len(list) == len(legacy)
		for _, x := range legacy {
			if !same {
				break
			}
			same = includes(list, x)
		}
		if same {
			return defaultSensitiveApps()
		}
	}
	if !includes(list, "org.bitwarden.desktop") {
		return append([]any{}, list...)
	}
	out := []any{}
	for _, id := range list {
		if id == "org.bitwarden.desktop" {
			id = "com.bitwarden.desktop"
		}
		if !includes(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// DefaultConfig is normalizeConfig({...DEFAULT_CONFIG}) for os.homedir()
// home.
func DefaultConfig(home string) *jsonx.Object {
	c := jsonx.NewObject()
	c.Set("enabled", true)
	c.Set("outputDir", filepath.Join(home, ".astra-app", "activity-records"))
	c.Set("snapshotDebounceMs", 8_000.0)
	c.Set("heartbeatIntervalMs", 120_000.0)
	c.Set("idleThresholdMs", 30_000.0)
	c.Set("typingPauseMs", 1_200.0)
	c.Set("visualCheckIntervalMs", 12_000.0)
	c.Set("histogramChangeThreshold", 0.05)
	c.Set("pixelDiffThreshold", 0.02)
	c.Set("pixelTolerance", 30.0)
	c.Set("enableOcr", true)
	c.Set("ocrLanguages", []any{"en-US", "zh-Hans", "zh-Hant", "ja"})
	c.Set("ocrEveryN", 3.0)
	c.Set("ocrRedactRules", []any{})
	c.Set("enableInputMonitor", true)
	c.Set("sensitiveApps", defaultSensitiveApps())
	c.Set("maxStorageBytes", float64(10*1024*1024*1024))
	c.Set("captureFormat", "jpg")
	c.Set("jpegQuality", 55.0)
	c.Set("browserPollIntervalMs", 12_000.0)
	c.Set("nativeCaptureMac", true)
	return c
}
