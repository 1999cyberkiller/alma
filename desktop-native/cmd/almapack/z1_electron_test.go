package main

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/nupdate"
)

// electron-updater's AppImageUpdater takes the first file that is not a deb,
// rpm or pacman, so the AppImage must lead latest-linux.yml.
func TestZ1FeedPathLeadsWithElectronsFile(t *testing.T) {
	p := &packer{goos: "linux", goarch: "amd64", version: "0.5.0"}
	feed := &nupdate.Feed{Files: []nupdate.File{
		{URL: "astra-app-0.5.0-linux-x64.zip", SHA512: "z"},
		{URL: "astra-app-0.5.0-linux-amd64.deb", SHA512: "d"},
		{URL: "astra-app-0.5.0-linux-x86_64.AppImage", SHA512: "a"},
	}}
	p.z1FeedPath(feed)
	if feed.Path != "astra-app-0.5.0-linux-x86_64.AppImage" || feed.SHA512 != "a" {
		t.Fatalf("path %q sha %q", feed.Path, feed.SHA512)
	}
	var got []string
	for _, f := range feed.Files {
		got = append(got, f.URL)
	}
	want := []string{"astra-app-0.5.0-linux-x86_64.AppImage", "astra-app-0.5.0-linux-x64.zip", "astra-app-0.5.0-linux-amd64.deb"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("files %v, want %v", got, want)
		}
	}
}
