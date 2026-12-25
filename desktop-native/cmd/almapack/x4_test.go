package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func x4Write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func x4Read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const x4Orig = "a\nb\nc\nd\ne\nf\ng\n"

const x4Patch = `diff --git a/src/x.ts b/src/x.ts
--- a/src/x.ts
+++ b/src/x.ts
@@ -2,3 +2,4 @@
 b
 c
+NEW
 d
diff --git a/src/new.ts b/src/new.ts
new file mode 100644
--- /dev/null
+++ b/src/new.ts
@@ -0,0 +1,2 @@
+one
+two
`

func TestX4ApplyPatch(t *testing.T) {
	root := t.TempDir()
	// Two lines more at the top: the hunk applies at an offset.
	x4Write(t, filepath.Join(root, "src/x.ts"), "0\n1\n"+x4Orig)
	applied, err := x4ApplyPatch(root, []byte(x4Patch))
	if err != nil || !applied {
		t.Fatalf("apply: %v %v", applied, err)
	}
	if got := x4Read(t, filepath.Join(root, "src/x.ts")); got != "0\n1\na\nb\nc\nNEW\nd\ne\nf\ng\n" {
		t.Fatalf("got %q", got)
	}
	if got := x4Read(t, filepath.Join(root, "src/new.ts")); got != "one\ntwo\n" {
		t.Fatalf("new file %q", got)
	}
	// Again: already applied, nothing changes.
	applied, err = x4ApplyPatch(root, []byte(x4Patch))
	if err != nil || applied {
		t.Fatalf("reapply: %v %v", applied, err)
	}

	// The context moved on: a clear error, and nothing written (the new
	// file of the same patch included).
	root = t.TempDir()
	x4Write(t, filepath.Join(root, "src/x.ts"), "a\nb\nC changed\nd\n")
	_, err = x4ApplyPatch(root, []byte(x4Patch))
	if err == nil || !strings.Contains(err.Error(), "src/x.ts") {
		t.Fatalf("mismatch: %v", err)
	}
	if x4Read(t, filepath.Join(root, "src/x.ts")) != "a\nb\nC changed\nd\n" || exists(filepath.Join(root, "src/new.ts")) {
		t.Fatal("a failed patch wrote files")
	}

	// A path out of the tree is refused.
	if _, err := x4ApplyPatch(root, []byte("--- a/../x\n+++ b/../x\n@@ -1 +1 @@\n-a\n+b\n")); err == nil {
		t.Fatal("applied out of the tree")
	}
}

func TestX4Series(t *testing.T) {
	dir := t.TempDir()
	x4Write(t, filepath.Join(dir, "a.patch"), x4Patch)
	x4Write(t, filepath.Join(dir, "b.patch"), x4Patch)
	x4Write(t, filepath.Join(dir, "SERIES"), "# comment\na.patch /api/a\n")
	if _, err := x4ReadSeries(dir); err == nil || !strings.Contains(err.Error(), "b.patch") {
		t.Fatalf("unlisted patch: %v", err)
	}
	x4Write(t, filepath.Join(dir, "SERIES"), "a.patch /api/a\nb.patch b_marker\n")
	s, err := x4ReadSeries(dir)
	if err != nil || len(s) != 2 || s[1].marker != "b_marker" {
		t.Fatalf("%v %v", s, err)
	}
	mjs := filepath.Join(dir, "server.mjs")
	x4Write(t, mjs, "app.get('/api/a')")
	if err := x4CheckMarkers(mjs, s); err == nil || !strings.Contains(err.Error(), "b.patch") {
		t.Fatalf("markers: %v", err)
	}
}

// TestX4RealServerPatches applies server-patches/ to origin's tree
// ($X4_ORIGIN, a checkout of the Electron reference), in SERIES order.
func TestX4RealServerPatches(t *testing.T) {
	origin := os.Getenv("X4_ORIGIN")
	if origin == "" {
		t.Skip("X4_ORIGIN not set")
	}
	wt, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	series, err := x4ReadSeries(filepath.Join(wt, "server-patches"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := exec.Command("cp", "-R", filepath.Join(expandHome(origin), "electron"), filepath.Join(root, "electron")).Run(); err != nil {
		t.Fatal(err)
	}
	for _, s := range series {
		if s.name != x4Upstream {
			b, err := os.ReadFile(filepath.Join(wt, "server-patches", s.name))
			if err != nil {
				t.Fatal(err)
			}
			applied, err := x4ApplyPatch(root, b)
			if err != nil || !applied {
				t.Fatalf("%s: %v %v", s.name, applied, err)
			}
		}
		out, _ := exec.Command("grep", "-rlF", s.marker, filepath.Join(root, "electron")).Output()
		if len(out) == 0 {
			t.Errorf("%s: marker %q not in the patched tree", s.name, s.marker)
		}
	}
}

// x4FakeDeb writes a Debian package as mygo's writeDeb lays it out.
func x4FakeDeb(t *testing.T, dir string) string {
	t.Helper()
	data := []x4Entry{
		{name: "opt", typ: tar.TypeDir, mode: 0o755, mt: 1700000000},
		{name: "opt/astra-app", typ: tar.TypeDir, mode: 0o755, mt: 1700000000},
		{name: "usr", typ: tar.TypeDir, mode: 0o755, mt: 1700000000},
		{name: "usr/share", typ: tar.TypeDir, mode: 0o755, mt: 1700000000},
		{name: "usr/share/applications", typ: tar.TypeDir, mode: 0o755, mt: 1700000000},
		{name: "opt/astra-app/astra-app", typ: tar.TypeReg, mode: 0o755, data: []byte("\x7fELF not really"), mt: 1700000000},
		{name: "opt/astra-app/resources", typ: tar.TypeDir, mode: 0o755, mt: 1700000000},
		{name: "opt/astra-app/resources/a.txt", typ: tar.TypeReg, mode: 0o644, data: []byte("abc"), mt: 1700000000},
		{name: "opt/astra-app/resources/link", typ: tar.TypeSymlink, mode: 0o777, link: "a.txt", mt: 1700000000},
		{name: "usr/share/applications/astra-app.desktop", typ: tar.TypeReg, mode: 0o644, data: []byte("[Desktop Entry]\nType=Application\nName=Alma\nExec=/opt/astra-app/astra-app\nMimeType=x-scheme-handler/astra-app;\n"), mt: 1700000000},
	}
	control := []x4Entry{
		{name: "control", typ: tar.TypeReg, mode: 0o644, data: []byte("Package: astra-app\nVersion: 1.2.3~beta.1\nArchitecture: amd64\nDescription: Alma\n Alma is a desktop application.\n"), mt: 1700000000},
		{name: "md5sums", typ: tar.TypeReg, mode: 0o644, data: []byte("x"), mt: 1700000000},
	}
	path := filepath.Join(dir, "astra-app_1.2.3~beta.1_amd64.deb")
	if err := x4WriteDeb(path, control, data); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestX4LinuxPackages(t *testing.T) {
	app, rel := t.TempDir(), t.TempDir()
	x4FakeDeb(t, app)
	p := &packer{goos: "linux", goarch: "amd64", version: "1.2.3-beta.1", x4: x4Opts{rpm: true}}
	out, err := p.x4LinuxPackages(app, rel)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 || filepath.Base(out[0]) != "astra-app-1.2.3-beta.1-linux-amd64.deb" || filepath.Base(out[1]) != "astra-app-1.2.3-beta.1-linux-x86_64.rpm" {
		t.Fatalf("out %v", out)
	}

	// The deb: the same files plus opt/astra-app/package-type "deb", in md5sums.
	members, err := x4ReadAr(out[0])
	if err != nil {
		t.Fatal(err)
	}
	data, err := x4ReadTarGz(members["data.tar.gz"])
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range data {
		names = append(names, e.name)
		if e.name == "opt/astra-app/package-type" && string(e.data) != "deb\n" {
			t.Errorf("package-type %q", e.data)
		}
		if e.name == "usr/share/applications/astra-app.desktop" {
			got := string(e.data)
			if !strings.Contains(got, "Exec=/opt/astra-app/astra-app %U\n") {
				t.Errorf("deb desktop Exec not patched: %q", got)
			}
			for _, mime := range []string{"inode/directory;", "text/plain;", "x-scheme-handler/astra-app;"} {
				if !strings.Contains(got, mime) {
					t.Errorf("deb desktop missing %s: %q", mime, got)
				}
			}
		}
	}
	if strings.Join(names[:3], " ") != "opt opt/astra-app opt/astra-app/package-type" || len(names) != 11 {
		t.Errorf("deb data %v", names)
	}
	control, _ := x4ReadTarGz(members["control.tar.gz"])
	for _, e := range control {
		if e.name == "md5sums" && !strings.Contains(string(e.data), "  opt/astra-app/package-type\n") {
			t.Errorf("md5sums %q", e.data)
		}
	}
	if string(members["debian-binary"]) != "2.0\n" {
		t.Error("debian-binary")
	}
	if dpkg, err := exec.LookPath("dpkg-deb"); err == nil {
		b, err := exec.Command(dpkg, "-c", out[0]).CombinedOutput()
		if err != nil || !strings.Contains(string(b), "./opt/astra-app/package-type") {
			t.Errorf("dpkg-deb -c: %v\n%s", err, b)
		}
	}

	// The rpm: the lead, the signature and main headers, the payload of
	// /opt/astra-app's tree and the desktop entry, with package-type "rpm".
	b, err := os.ReadFile(out[1])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte{0xed, 0xab, 0xee, 0xdb, 3, 0}) {
		t.Fatal("no rpm lead")
	}
	off := 96
	sigTags, n := x4ParseRPMHeader(t, b[off:])
	off += n
	if off%8 != 0 {
		off += 8 - off%8
	}
	hdr, n := x4ParseRPMHeader(t, b[off:])
	hdrBytes := b[off : off+n]
	off += n
	if got := binary.BigEndian.Uint32(sigTags[1000]); int(got) != len(b)-off+len(hdrBytes) {
		t.Errorf("SIZE %d, want %d", got, len(b)-off+len(hdrBytes))
	}
	if string(x4CString(hdr[1000])) != "astra-app" || string(x4CString(hdr[1001])) != "1.2.3~beta.1" || string(x4CString(hdr[1022])) != "x86_64" {
		t.Errorf("name/version/arch %q %q %q", hdr[1000], hdr[1001], hdr[1022])
	}
	gz, err := gzip.NewReader(bytes.NewReader(b[off:]))
	if err != nil {
		t.Fatal(err)
	}
	cpio, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	files := x4ParseCpio(t, cpio)
	want := "./opt/astra-app ./opt/astra-app/astra-app ./opt/astra-app/package-type ./opt/astra-app/resources ./opt/astra-app/resources/a.txt ./opt/astra-app/resources/link ./usr/share/applications/astra-app.desktop"
	var got []string
	for _, f := range files {
		got = append(got, f.name)
	}
	if strings.Join(got, " ") != want {
		t.Errorf("payload %v", got)
	}
	for _, f := range files {
		if f.name == "./opt/astra-app/package-type" && f.body != "rpm\n" {
			t.Errorf("rpm package-type %q", f.body)
		}
		if f.name == "./opt/astra-app/resources/link" && (f.body != "a.txt" || f.mode&0o170000 != 0o120000) {
			t.Errorf("link %q %o", f.body, f.mode)
		}
		if f.name == "./usr/share/applications/astra-app.desktop" {
			if !strings.Contains(f.body, "Exec=/opt/astra-app/astra-app %U\n") {
				t.Errorf("rpm desktop Exec not patched: %q", f.body)
			}
			for _, mime := range []string{"inode/directory;", "text/plain;", "x-scheme-handler/astra-app;"} {
				if !strings.Contains(f.body, mime) {
					t.Errorf("rpm desktop missing %s: %q", mime, f.body)
				}
			}
		}
	}
	if rpm, err := exec.LookPath("rpm"); err == nil {
		b, err := exec.Command(rpm, "-q", "-p", "--nosignature", "--queryformat", "%{NAME}-%{VERSION}-%{RELEASE}.%{ARCH} %{SUMMARY}\\n[%{FILEMODES:perms} %{FILEUSERNAME} %{FILENAMES} %{FILELINKTOS}\\n][R %{REQUIRENAME} %{REQUIREFLAGS:depflags} %{REQUIREVERSION}\\n][P %{PROVIDENAME} = %{PROVIDEVERSION}\\n]", out[1]).CombinedOutput()
		t.Logf("rpm -q -i -l -p:\n%s", b)
		if err != nil || !strings.Contains(string(b), "/opt/astra-app/package-type") || strings.Contains(string(b), "error") {
			t.Errorf("rpm -q -i -l -p: %v", err)
		}
		if keys, err := exec.LookPath("rpmkeys"); err == nil {
			b, err = exec.Command(keys, "--checksig", "--nosignature", out[1]).CombinedOutput()
			t.Logf("rpmkeys --checksig: %s", b)
			if err != nil || !strings.Contains(string(b), "digests OK") {
				t.Errorf("rpmkeys --checksig: %v", err)
			}
		}
	}
}

func x4CString(b []byte) []byte {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return b[:i]
	}
	return b
}

// x4ParseRPMHeader reads a header: tag → its data (to the end of the
// store), checking the region entry and trailer.
func x4ParseRPMHeader(t *testing.T, b []byte) (map[int32][]byte, int) {
	t.Helper()
	if !bytes.HasPrefix(b, []byte{0x8e, 0xad, 0xe8, 0x01}) {
		t.Fatal("no header magic")
	}
	n := int(binary.BigEndian.Uint32(b[8:]))
	dl := int(binary.BigEndian.Uint32(b[12:]))
	store := b[16+16*n : 16+16*n+dl]
	tags := map[int32][]byte{}
	prevEnd := int32(0)
	for i := 0; i < n; i++ {
		e := b[16+16*i:]
		tag := int32(binary.BigEndian.Uint32(e))
		typ := int32(binary.BigEndian.Uint32(e[4:]))
		off := int32(binary.BigEndian.Uint32(e[8:]))
		if i == 0 {
			if tag != 62 && tag != 63 || typ != 7 {
				t.Fatalf("first entry %d/%d is no region", tag, typ)
			}
			tr := store[off:]
			if got := int32(binary.BigEndian.Uint32(tr[8:])); got != int32(-16*n) {
				t.Fatalf("region trailer %d, want %d", got, -16*n)
			}
			continue
		}
		if off < prevEnd {
			t.Fatalf("tag %d overlaps", tag)
		}
		prevEnd = off
		if typ == 4 && off%4 != 0 || typ == 3 && off%2 != 0 {
			t.Fatalf("tag %d misaligned", tag)
		}
		tags[tag] = store[off:]
	}
	return tags, 16 + 16*n + dl
}

type x4CpioFile struct {
	name, body string
	mode       uint64
}

func x4ParseCpio(t *testing.T, b []byte) []x4CpioFile {
	t.Helper()
	var out []x4CpioFile
	for off := 0; ; {
		if string(b[off:off+6]) != "070701" {
			t.Fatalf("cpio magic at %d", off)
		}
		field := func(i int) int {
			v, _ := strconv.ParseUint(string(b[off+6+8*i:off+14+8*i]), 16, 32)
			return int(v)
		}
		mode, size, nameSize := field(1), field(6), field(11)
		name := string(b[off+110 : off+110+nameSize-1])
		off += 110 + nameSize
		off = (off + 3) &^ 3
		body := string(b[off : off+size])
		off += size
		off = (off + 3) &^ 3
		if name == "TRAILER!!!" {
			return out
		}
		out = append(out, x4CpioFile{name, body, uint64(mode)})
	}
}

// TestX4UpstreamSeries: "-" entries need no patch file, and a series of
// only those builds nothing extra (all upstream).
func TestX4UpstreamSeries(t *testing.T) {
	dir := t.TempDir()
	x4Write(t, filepath.Join(dir, "SERIES"), "- /api/a\n-  b_marker\n")
	s, err := x4ReadSeries(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 2 || !x4AllUpstream(s) {
		t.Fatalf("series %+v", s)
	}
	mjs := filepath.Join(dir, "server.mjs")
	x4Write(t, mjs, "x /api/a y b_marker")
	if err := x4CheckMarkers(mjs, s); err != nil {
		t.Fatal(err)
	}
	x4Write(t, mjs, "x /api/a")
	if err := x4CheckMarkers(mjs, s); err == nil || !strings.Contains(err.Error(), "b_marker") {
		t.Fatalf("missing marker not reported: %v", err)
	}
	if x4AllUpstream(append(s, x4SeriesEntry{"c.patch", "c"})) {
		t.Fatal("a real patch is not upstream")
	}
}

func TestX4PatchDesktopEntry(t *testing.T) {
	in := "[Desktop Entry]\nType=Application\nName=Alma\nExec=alma %U\nIcon=alma\nCategories=Utility;\nTerminal=false\nMimeType=x-scheme-handler/astra-app;\n"
	got := x4PatchDesktopEntry(in)
	if !strings.Contains(got, "Exec=alma %U\n") {
		t.Fatalf("Exec modified unexpectedly: %q", got)
	}
	if !strings.Contains(got, "MimeType=x-scheme-handler/astra-app;inode/directory;text/plain;\n") {
		t.Fatalf("MimeType = %q", got)
	}
	// Idempotent: patching twice never duplicates entries or %U.
	if again := x4PatchDesktopEntry(got); again != got {
		t.Fatalf("not idempotent:\nfirst:  %q\nsecond: %q", got, again)
	}

	// Missing MimeType and %U, plus a second section that must stay untouched.
	noMime := "[Desktop Entry]\nType=Application\nName=Alma\nExec=/opt/astra-app/astra-app\n\n[Desktop Action New]\nName=New\nExec=/opt/astra-app/astra-app --new\n"
	patched := x4PatchDesktopEntry(noMime)
	if !strings.Contains(patched, "Exec=/opt/astra-app/astra-app %U\n") {
		t.Fatalf("main Exec missing %%U: %q", patched)
	}
	if !strings.Contains(patched, "MimeType=inode/directory;text/plain;x-scheme-handler/astra-app;\n") {
		t.Fatalf("missing inserted MimeType: %q", patched)
	}
	if !strings.Contains(patched, "[Desktop Action New]\nName=New\nExec=/opt/astra-app/astra-app --new\n") {
		t.Fatalf("secondary section should stay untouched: %q", patched)
	}

	// Directory helper updates *.desktop in place.
	dir := t.TempDir()
	p := filepath.Join(dir, "alma.desktop")
	x4Write(t, p, "[Desktop Entry]\nExec=alma\nMimeType=x-scheme-handler/astra-app;\n")
	if err := x4PatchDesktopFilesInDir(dir); err != nil {
		t.Fatal(err)
	}
	disk := x4Read(t, p)
	if !strings.Contains(disk, "Exec=alma %U\n") || !strings.Contains(disk, "inode/directory;") || !strings.Contains(disk, "text/plain;") {
		t.Fatalf("patched file = %q", disk)
	}
}
