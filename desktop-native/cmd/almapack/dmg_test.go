package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestMakeDMGLayout: the disk image shows the app beside an Applications
// alias with the folder's icon, with mygo's Finder layout and the app's icon as the volume's.
func TestMakeDMGLayout(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("hdiutil is macOS-only")
	}
	dir := t.TempDir()
	app := filepath.Join(dir, "Duruo.app")
	res := filepath.Join(app, "Contents", "Resources")
	if err := os.MkdirAll(res, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte("<plist/>"), 0o644)
	os.WriteFile(filepath.Join(res, "AppIcon.icns"), []byte("icns"), 0o644)
	dmg := filepath.Join(dir, "alma.dmg")
	if err := makeDMG(app, dmg); err != nil {
		t.Fatal(err)
	}
	mnt := filepath.Join(dir, "mnt")
	os.Mkdir(mnt, 0o755)
	disk, err := hdiutilAttach("-readonly", "-noverify", "-noautoopen", "-nobrowse", "-mountpoint", mnt, dmg)
	if err != nil {
		t.Fatal(err)
	}
	defer exec.Command("/usr/bin/hdiutil", "detach", "-force", disk).Run()
	apps := filepath.Join(mnt, "Applications")
	resolved, err := output("", "/usr/bin/osascript", "-l", "JavaScript", "-e",
		`ObjC.import("Foundation"); function run(a) { return $.NSURL.URLByResolvingAliasFileAtURLOptionsError($.NSURL.fileURLWithPath(a[0]), 0, Ref()).path.js }`, apps)
	if err != nil || resolved != "/Applications" {
		t.Errorf("Applications alias resolves to %q, %v", resolved, err)
	}
	info, err := output("", "/usr/bin/xattr", "-px", "com.apple.FinderInfo", apps)
	if b, _ := hex.DecodeString(strings.Join(strings.Fields(info), "")); err != nil || len(b) != 32 ||
		string(b[:8]) != "fdrpMACS" || b[8]&0x80 == 0 || b[8]&0x04 == 0 {
		t.Errorf("Applications FinderInfo = %q, %v; want an alias with a custom icon", info, err)
	}
	if icns, err := os.ReadFile(applicationsFolderIcon); err == nil {
		if rsrc, _ := os.ReadFile(apps + "/..namedfork/rsrc"); string(rsrc) != string(iconResourceFork(icns)) {
			t.Error("Applications lacks the folder icon resource")
		}
	}
	for _, f := range []string{"Duruo.app/Contents/Info.plist", ".DS_Store", ".VolumeIcon.icns", ".background/background.tiff"} {
		if !exists(filepath.Join(mnt, f)) {
			t.Errorf("image lacks %s", f)
		}
	}
	// The layout's background is a bookmark, which only the image it was
	// made on can give: take it from the .DS_Store, and see it lead to the
	// background on the image as mounted here.
	got, _ := os.ReadFile(filepath.Join(mnt, ".DS_Store"))
	var bg []byte
	if i := bytes.Index(got, []byte("pBBkblob")); i >= 0 && i+12 <= len(got) {
		n := int(binary.BigEndian.Uint32(got[i+8:]))
		bg = got[i+12 : min(i+12+n, len(got))]
	}
	if want, _ := dsStore(dmgRecords("Duruo.app", bg)); bg == nil || string(got) != string(want) {
		t.Error(".DS_Store is not mygo's layout with a background")
	}
	resolved, err = output("", "/usr/bin/osascript", "-l", "JavaScript", "-e",
		`ObjC.import("Foundation"); function run(a) { var d = $.NSData.alloc.initWithBase64EncodedStringOptions(a[0], 0); return $.NSURL.URLByResolvingBookmarkDataOptionsRelativeToURLBookmarkDataIsStaleError(d, 1 << 8, undefined, Ref(), Ref()).path.js }`,
		base64.StdEncoding.EncodeToString(bg))
	if want, _ := filepath.EvalSymlinks(filepath.Join(mnt, ".background", "background.tiff")); err != nil || resolved != want {
		t.Errorf("background bookmark resolves to %q, %v; want %s", resolved, err, want)
	}
}
