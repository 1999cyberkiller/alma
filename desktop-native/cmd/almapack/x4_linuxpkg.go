package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/nupdate"
)

// Linux packages, as origin ships them (electron-builder's deb and rpm
// targets, next to the AppImage): mygo writes the Debian package of the
// build; packaging copies it into the release with the package-type file
// electron-builder puts in the app's resources ("deb"), and makes the rpm
// from the same files ("rpm"). The native updater (nupdate/x4_pkg.go)
// reads that file to update the install through the package manager.

// x4Entry is one entry of a package's data: a directory, a file or a
// symlink, its name relative to the root ("opt/astra-app/astra-app").
type x4Entry struct {
	name string
	mode int64 // permission bits
	typ  byte  // tar.TypeDir, tar.TypeReg or tar.TypeSymlink
	link string
	data []byte
	mt   int64
}

// x4LinuxPackages writes the release's .deb and .rpm and returns their
// paths.
func (p *packer) x4LinuxPackages(app, rel string) ([]string, error) {
	debs, _ := filepath.Glob(filepath.Join(app, "*.deb"))
	if len(debs) != 1 {
		return nil, fmt.Errorf("want one Debian package in %s (mygo writes it), found %v", app, debs)
	}
	members, err := x4ReadAr(debs[0])
	if err != nil {
		return nil, fmt.Errorf("%s: %w", debs[0], err)
	}
	control, err := x4ReadTarGz(members["control.tar.gz"])
	if err != nil {
		return nil, fmt.Errorf("%s control: %w", debs[0], err)
	}
	data, err := x4ReadTarGz(members["data.tar.gz"])
	if err != nil {
		return nil, fmt.Errorf("%s data: %w", debs[0], err)
	}
	var ctl map[string]string
	ctl, err = x4Control(control)
	if err != nil {
		return nil, err
	}
	name := ctl["Package"]
	opt := "opt/" + name
	if name == "" || !x4HasEntry(data, opt) {
		return nil, fmt.Errorf("%s: no /%s in the package", debs[0], opt)
	}

	data = x4WithDesktopOpenWith(data)
	data = p.z1WithCompatLink(data, opt)
	debPath := filepath.Join(rel, nupdate.ArtifactName(p.version, p.goos, p.goarch, "deb"))
	if err := x4WriteDeb(debPath, p.z1DebControl(control), x4WithPackageType(data, opt, "deb")); err != nil {
		return nil, err
	}
	out := []string{debPath}
	if p.x4.rpm {
		rpmPath := filepath.Join(rel, nupdate.ArtifactName(p.version, p.goos, p.goarch, "rpm"))
		info := x4RPMInfo{
			name:        name,
			version:     p.version,
			goarch:      p.goarch,
			summary:     ctl["Description"],
			description: ctl["Description"] + " is a desktop application.",
			license:     "MIT",
			url:         "https://github.com/1999cyberkiller/alma",
			group:       "Utility",
			z1Post:      [2]string{p.z1RPMPostIn(), p.z1RPMPostUn()},
			z1PostTrans: p.z1RPMPostTrans(),
			requires:    x4ELFNeeds(p.exeIn(app), filepath.Join(app, "resources", filepath.FromSlash(z1RuntimeRel(p.goos)))),
		}
		if err := x4WriteRPM(rpmPath, info, x4WithPackageType(data, opt, "rpm")); err != nil {
			return nil, err
		}
		out = append(out, rpmPath)
	}
	return out, nil
}

// x4ReadAr reads the members of an ar archive.
func x4ReadAr(path string) (map[string][]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(b, []byte("!<arch>\n")) {
		return nil, errors.New("not an ar archive")
	}
	members := map[string][]byte{}
	for off := 8; off < len(b); {
		if off+60 > len(b) {
			return nil, errors.New("truncated ar header")
		}
		h := b[off : off+60]
		name := strings.TrimSuffix(strings.TrimSpace(string(h[:16])), "/")
		size, err := strconv.Atoi(strings.TrimSpace(string(h[48:58])))
		if err != nil || off+60+size > len(b) {
			return nil, fmt.Errorf("bad ar member %q", name)
		}
		members[name] = b[off+60 : off+60+size]
		off += 60 + size + size%2
	}
	return members, nil
}

// x4ReadTarGz reads a gzip compressed tar archive's entries, their names
// without the leading "./".
func x4ReadTarGz(b []byte) ([]x4Entry, error) {
	if b == nil {
		return nil, errors.New("missing")
	}
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(gz)
	var entries []x4Entry
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
		e := x4Entry{name: strings.TrimSuffix(strings.TrimPrefix(h.Name, "./"), "/"), mode: h.Mode & 0o7777, typ: h.Typeflag, link: h.Linkname, mt: h.ModTime.Unix()}
		switch h.Typeflag {
		case tar.TypeDir, tar.TypeSymlink:
		case tar.TypeReg:
			if e.data, err = io.ReadAll(tr); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("%s: entry type %q", h.Name, h.Typeflag)
		}
		if e.name == "" || e.name == "." {
			continue
		}
		entries = append(entries, e)
	}
}

// x4Control parses the control file of a control archive.
func x4Control(control []x4Entry) (map[string]string, error) {
	for _, e := range control {
		if e.name != "control" {
			continue
		}
		fields := map[string]string{}
		for _, line := range strings.Split(string(e.data), "\n") {
			if k, v, ok := strings.Cut(line, ":"); ok && !strings.HasPrefix(line, " ") {
				fields[k] = strings.TrimSpace(v)
			}
		}
		return fields, nil
	}
	return nil, errors.New("the Debian package has no control file")
}

func x4HasEntry(entries []x4Entry, name string) bool {
	for _, e := range entries {
		if e.name == name {
			return true
		}
	}
	return false
}

// x4DesktopMimeTypes are the MIME types Astra's Linux .desktop entry declares
// so file managers offer "Open with Astra" for folders and files alongside
// astra-app:// deep links.
var x4DesktopMimeTypes = []string{
	"inode/directory",
	"text/plain",
	"x-scheme-handler/" + appSlug,
}

// x4PatchDesktopEntry updates a FreeDesktop .desktop file so Exec passes %U
// (if no file/URL placeholder is already present) and MimeType includes
// inode/directory, text/plain, and x-scheme-handler/astra-app.
func x4PatchDesktopEntry(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	hasTrailingNewline := len(lines) > 0 && lines[len(lines)-1] == ""
	if hasTrailingNewline {
		lines = lines[:len(lines)-1]
	}
	inMain := false
	sawMain := false
	hasMime := false
	insertAt := -1
	out := make([]string, 0, len(lines)+1)
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "[") && strings.HasSuffix(trim, "]") {
			if inMain && !hasMime {
				insertAt = len(out)
			}
			inMain = trim == "[Desktop Entry]"
			if inMain {
				sawMain = true
			}
			out = append(out, line)
			continue
		}
		if inMain && strings.HasPrefix(line, "Exec=") {
			val := strings.TrimSpace(strings.TrimPrefix(line, "Exec="))
			if val != "" && !x4HasExecArg(val) {
				line = "Exec=" + val + " %U"
			}
		} else if inMain && strings.HasPrefix(line, "MimeType=") {
			hasMime = true
			line = "MimeType=" + x4MergeMimeTypes(strings.TrimPrefix(line, "MimeType="))
		}
		out = append(out, line)
	}
	if sawMain && !hasMime {
		mimeLine := "MimeType=" + x4MergeMimeTypes("")
		if insertAt >= 0 && insertAt <= len(out) {
			out = append(out[:insertAt], append([]string{mimeLine}, out[insertAt:]...)...)
		} else {
			out = append(out, mimeLine)
		}
	}
	res := strings.Join(out, "\n")
	if hasTrailingNewline || res != "" {
		res += "\n"
	}
	return res
}

func x4HasExecArg(execVal string) bool {
	for _, tok := range strings.Fields(execVal) {
		switch tok {
		case "%U", "%u", "%F", "%f":
			return true
		}
	}
	return false
}

func x4MergeMimeTypes(existing string) string {
	var list []string
	seen := map[string]bool{}
	add := func(m string) {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			return
		}
		seen[m] = true
		list = append(list, m)
	}
	for _, part := range strings.Split(existing, ";") {
		add(part)
	}
	for _, m := range x4DesktopMimeTypes {
		add(m)
	}
	return strings.Join(list, ";") + ";"
}

// x4WithDesktopOpenWith patches every usr/share/applications/*.desktop entry
// inside the Linux package data archive.
func x4WithDesktopOpenWith(entries []x4Entry) []x4Entry {
	out := make([]x4Entry, len(entries))
	copy(out, entries)
	for i := range out {
		e := &out[i]
		if e.typ == tar.TypeReg && strings.HasPrefix(e.name, "usr/share/applications/") && strings.HasSuffix(e.name, ".desktop") {
			e.data = []byte(x4PatchDesktopEntry(string(e.data)))
		}
	}
	return out
}

// x4PatchDesktopFilesInDir patches any top-level *.desktop files in dir
// (used for Linux AppImage and zip staging).
func x4PatchDesktopFilesInDir(dir string) error {
	desktops, err := filepath.Glob(filepath.Join(dir, "*.desktop"))
	if err != nil {
		return err
	}
	for _, p := range desktops {
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		patched := x4PatchDesktopEntry(string(b))
		if err := os.WriteFile(p, []byte(patched), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// x4WithPackageType is entries with <opt>/package-type saying kind, right
// after the <opt> directory (electron-builder writes it into resources;
// nupdate looks next to the executable, which is <opt>).
func x4WithPackageType(entries []x4Entry, opt, kind string) []x4Entry {
	var out []x4Entry
	for _, e := range entries {
		if e.name == opt+"/"+nupdate.X4PackageTypeFile {
			continue
		}
		out = append(out, e)
		if e.name == opt {
			out = append(out, x4Entry{name: opt + "/" + nupdate.X4PackageTypeFile, mode: 0o644, typ: tar.TypeReg, data: []byte(kind + "\n"), mt: e.mt})
		}
	}
	return out
}

// x4WriteDeb writes a Debian package of control's control file and the
// data entries, with their md5sums, as mygo's writeDeb does.
func x4WriteDeb(path string, control, data []x4Entry) error {
	md5sums := &bytes.Buffer{}
	for _, e := range data {
		if e.typ == tar.TypeReg {
			fmt.Fprintf(md5sums, "%x  %s\n", md5.Sum(e.data), e.name)
		}
	}
	var ctl []x4Entry
	for _, e := range control {
		if e.name == "md5sums" {
			e.data = md5sums.Bytes()
		}
		ctl = append(ctl, e)
	}
	controlTar, err := x4TarGz(ctl)
	if err != nil {
		return err
	}
	dataTar, err := x4TarGz(data)
	if err != nil {
		return err
	}
	var deb bytes.Buffer
	deb.WriteString("!<arch>\n")
	mt := int64(0)
	if len(data) > 0 {
		mt = data[0].mt
	}
	for _, m := range []struct {
		name string
		data []byte
	}{{"debian-binary", []byte("2.0\n")}, {"control.tar.gz", controlTar}, {"data.tar.gz", dataTar}} {
		fmt.Fprintf(&deb, "%-16s%-12d%-6d%-6d%-8s%-10d`\n", m.name, mt, 0, 0, "100644", len(m.data))
		deb.Write(m.data)
		if len(m.data)%2 == 1 {
			deb.WriteByte('\n')
		}
	}
	return os.WriteFile(path, deb.Bytes(), 0o644)
}

// x4TarGz writes entries as a gzip compressed tar archive, under "./" and
// owned by root.
func x4TarGz(entries []x4Entry) ([]byte, error) {
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		h := &tar.Header{Typeflag: e.typ, Name: "./" + e.name, Mode: e.mode, Linkname: e.link, Uname: "root", Gname: "root"}
		h.ModTime = x4Time(e.mt)
		switch e.typ {
		case tar.TypeDir:
			h.Name += "/"
		case tar.TypeReg:
			h.Size = int64(len(e.data))
		}
		if err := tw.WriteHeader(h); err != nil {
			return nil, err
		}
		if e.typ == tar.TypeReg {
			if _, err := tw.Write(e.data); err != nil {
				return nil, err
			}
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
