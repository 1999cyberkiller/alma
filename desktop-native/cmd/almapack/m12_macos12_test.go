package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// m12Macho is a minimal arm64 Mach-O executable whose one load command
// says it needs macOS major.minor: LC_BUILD_VERSION, or LC_VERSION_MIN_MACOSX
// when old.
func m12Macho(major, minor uint32, old bool) []byte {
	le := binary.LittleEndian
	var lc []byte
	if old {
		lc = make([]byte, 16)
		le.PutUint32(lc[0:], m12LCVersionMinMacOSX)
		le.PutUint32(lc[4:], 16)
		le.PutUint32(lc[8:], m12Version(major, minor))
		le.PutUint32(lc[12:], m12Version(26, 2))
	} else {
		lc = make([]byte, 24)
		le.PutUint32(lc[0:], m12LCBuildVersion)
		le.PutUint32(lc[4:], 24)
		le.PutUint32(lc[8:], m12PlatformMacOS)
		le.PutUint32(lc[12:], m12Version(major, minor))
		le.PutUint32(lc[16:], m12Version(26, 2))
	}
	h := make([]byte, 32)
	le.PutUint32(h[0:], 0xfeedfacf) // MH_MAGIC_64
	le.PutUint32(h[4:], 0x0100000c) // CPU_TYPE_ARM64
	le.PutUint32(h[12:], 2)         // MH_EXECUTE
	le.PutUint32(h[16:], 1)         // ncmds
	le.PutUint32(h[20:], uint32(len(lc)))
	return append(h, lc...)
}

func m12App(t *testing.T, min string, files map[string][]byte) string {
	t.Helper()
	app := filepath.Join(t.TempDir(), "Astra.app")
	files["Contents/Info.plist"] = []byte("<?xml version=\"1.0\"?>\n<plist version=\"1.0\"><dict>\n\t<key>CFBundleName</key>\n\t<string>Alma</string>\n\t<key>LSMinimumSystemVersion</key>\n\t<string>" + min + "</string>\n</dict></plist>\n")
	for rel, b := range files {
		p := filepath.Join(app, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return app
}

func TestM12MinOS(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		name         string
		b            []byte
		major, minor uint32
	}{
		{"build", m12Macho(13, 5, false), 13, 5},
		{"versionmin", m12Macho(10, 7, true), 10, 7},
	} {
		p := filepath.Join(dir, c.name)
		os.WriteFile(p, c.b, 0o755)
		mins, ok := m12MinOS(p)
		if !ok || len(mins) != 1 || mins[0] != m12Version(c.major, c.minor) {
			t.Errorf("%s: m12MinOS = %v, %v; want %d.%d", c.name, mins, ok, c.major, c.minor)
		}
	}
	p := filepath.Join(dir, "text")
	os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755)
	if _, ok := m12MinOS(p); ok {
		t.Error("a script is not a Mach-O")
	}
}

func TestM12CheckMinOS(t *testing.T) {
	ok := map[string][]byte{
		"Contents/MacOS/Astra": m12Macho(12, 0, false),
		"Contents/Resources/resources/alma-server/runtime/alma-server":                                 m12Macho(11, 0, false),
		"Contents/Resources/resources/alma-server/lib/node_modules/bufferutil/prebuilds/x.node":        m12Macho(10, 7, true),
		"Contents/Resources/resources/bun/bun":                                                         m12Macho(13, 0, false),
		"Contents/Resources/resources/alma-server/lib/node_modules/onnxruntime-node/bin/x/b.node":      m12Macho(13, 3, false),
		"Contents/Resources/resources/alma-server/lib/node_modules/sqlite-vec-darwin-arm64/vec0.dylib": m12Macho(14, 0, false),
		"Contents/Resources/resources/Alma Computer Use.app/Contents/MacOS/AlmaComputerUse":            m12Macho(13, 0, false),
	}
	if err := m12CheckApp(m12App(t, "12.0", ok)); err != nil {
		t.Fatalf("m12CheckApp: %v", err)
	}

	bad := map[string][]byte{
		"Contents/MacOS/Astra": m12Macho(13, 0, false),
		"Contents/Resources/resources/alma-server/runtime/alma-server": m12Macho(13, 5, false),
	}
	err := m12CheckApp(m12App(t, "12.0", bad))
	if err == nil {
		t.Fatal("m12CheckApp passed an app whose executable needs macOS 13")
	}
	for _, want := range []string{"Contents/MacOS/Astra (macOS 13.0)", "runtime/alma-server (macOS 13.5)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not name %q:\n%v", want, err)
		}
	}

	// The limit is Info.plist's: an app that says 13.0 may hold 13.0.
	if err := m12CheckApp(m12App(t, "13.0", map[string][]byte{"Contents/MacOS/Astra": m12Macho(13, 0, false)})); err != nil {
		t.Errorf("13.0 app: %v", err)
	}
}

func TestM12Versions(t *testing.T) {
	for s, want := range map[string]uint32{"12.0": 0x0c0000, "13.5": 0x0d0500, "10.7.3": 0x0a0703, "12": 0x0c0000} {
		if v, err := m12ParseVersion(s); err != nil || v != want {
			t.Errorf("m12ParseVersion(%q) = %#x, %v; want %#x", s, v, err, want)
		}
	}
	for _, s := range []string{"", "x", "12.300", "1.2.3.4"} {
		if _, err := m12ParseVersion(s); err == nil {
			t.Errorf("m12ParseVersion(%q) passed", s)
		}
	}
	if s := m12FormatVersion(0x0d0500); s != "13.5" {
		t.Errorf("m12FormatVersion = %q", s)
	}
	if m12Major("v22.23.4") != "22" || m12NodeABI[darwinNodeMajor] != "127" {
		t.Error("darwin Node is not 22 / ABI 127")
	}
}

func TestM12PinNodeFetch(t *testing.T) {
	p := &packer{goos: "darwin", goarch: "amd64"}
	p.k2.fetchNode = "24.11.0"
	if err := p.m12PinNode(); err != nil {
		t.Fatal(err)
	}
	if p.k2.fetchNode != darwinNodeVersion {
		t.Errorf("-fetch-node 24 on macOS became %q, want %s", p.k2.fetchNode, darwinNodeVersion)
	}
	l := &packer{goos: "linux", goarch: "amd64"}
	l.k2.fetchNode = "24.11.0"
	l.m12PinNode()
	if l.k2.fetchNode != "24.11.0" {
		t.Errorf("linux -fetch-node changed to %q", l.k2.fetchNode)
	}
}
