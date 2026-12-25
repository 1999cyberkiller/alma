package nupdate

import (
	"fmt"
	"strings"
)

// Native builds are published on the Electron app's own `latest` channel
// (latest-mac.yml, latest.yml, latest-linux.yml, latest-linux-arm64.yml),
// so an installed Electron app moves to the native one through its own
// electron-updater. The artifacts therefore carry electron-builder's names
// as origin's electron-builder.yml spells them (`${name}-${version}-${os}-
// ${arch}.${ext}`, name "astra-app"), with each target's own arch spelling:
// zip, dmg and exe x64/arm64, AppImage x86_64/arm64, deb amd64/arm64,
// rpm x86_64/aarch64.

// z1ArtifactPrefix is the `${name}` of electron-builder's artifactName.
const z1ArtifactPrefix = "astra-app"

// z1ArtifactName is ArtifactName.
func z1ArtifactName(version, goos, goarch, ext string) string {
	return fmt.Sprintf("%s-%s-%s-%s.%s", z1ArtifactPrefix, version, OSName(goos), z1ExtArch(goarch, ext), ext)
}

// z1ExtArch is the arch spelling electron-builder gives a target.
func z1ExtArch(goarch, ext string) string {
	switch strings.ToLower(ext) {
	case "appimage", "rpm":
		switch goarch {
		case "amd64":
			return "x86_64"
		case "arm64":
			if strings.EqualFold(ext, "rpm") {
				return "aarch64"
			}
			return "arm64"
		}
	case "deb":
		switch goarch {
		case "amd64":
			return "amd64"
		case "arm64":
			return "arm64"
		}
	}
	return ArchName(goarch)
}

// z1ArtifactSuffix is the end of every artifact name of a platform, arch
// and extension: what k2PickFile looks for in a feed.
func z1ArtifactSuffix(goos, goarch, ext string) string {
	return strings.ToLower("-" + OSName(goos) + "-" + z1ExtArch(goarch, ext) + "." + ext)
}
