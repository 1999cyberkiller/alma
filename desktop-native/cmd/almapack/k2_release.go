package main

import (
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/nupdate"
)

// k2CheckArch checks every Mach-O, ELF and PE file of the built app runs
// on the target architecture: a darwin/amd64 build made on an arm64 Mac
// (origin ships arm64 and x64 Macs separately, never universal) must not
// carry an arm64 Node or tool. Native builds of other architectures in a
// prebuilds/<platform>-<arch> folder are allowed (node-gyp-build picks
// its own); anything else of another architecture fails the build.
func (p *packer) k2CheckArch(app string) error {
	checked, skipped := 0, 0
	var bad []string
	err := filepath.WalkDir(app, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		ok, isBin := k2BinaryArch(path, p.goos, p.goarch)
		if !isBin {
			return nil
		}
		if ok {
			checked++
			return nil
		}
		rel, _ := filepath.Rel(app, path)
		if k2OtherArchPrebuild(rel, p.goarch) {
			skipped++
			return nil
		}
		bad = append(bad, rel)
		return nil
	})
	if err != nil {
		return err
	}
	if len(bad) > 0 {
		if len(bad) > 20 {
			bad = append(bad[:20], fmt.Sprintf("… and %d more", len(bad)-20))
		}
		return fmt.Errorf("binaries not built for %s/%s:\n  %s", p.goos, p.goarch, strings.Join(bad, "\n  "))
	}
	logf("Architecture check: %d binaries run on %s/%s (%d other-arch prebuilds left to node-gyp-build)", checked, p.goos, p.goarch, skipped)
	return nil
}

// k2OtherArchPrebuild reports whether rel lies in a folder of prebuilt
// binaries for another architecture than goarch, which the module picks
// from at run time: prebuilds/<os>-<arch> (prebuilds/darwin-x64+arm64
// holds both) or a folder named <os>-<arch>, as node-pty's
// third_party/conpty/<v>/win10-arm64.
func k2OtherArchPrebuild(rel, goarch string) bool {
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[goarch]
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "prebuilds" {
			return !strings.Contains(parts[i+1], arch)
		}
		if m := k2ArchDir.FindStringSubmatch(parts[i]); m != nil {
			return m[1] != arch
		}
	}
	return false
}

var k2ArchDir = regexp.MustCompile(`^(?:win10|win32|windows|darwin|macos|linux)-(x64|arm64|ia32|x86)$`)

// k2BinaryArch reports whether path is an executable format of goos
// (isBin) and, if so, whether it holds code for goarch.
func k2BinaryArch(path, goos, goarch string) (ok, isBin bool) {
	f, err := os.Open(path)
	if err != nil {
		return false, false
	}
	magic := make([]byte, 4)
	_, err = io.ReadFull(f, magic)
	f.Close()
	if err != nil {
		return false, false
	}
	switch goos {
	case "darwin":
		want := map[string]macho.Cpu{"amd64": macho.CpuAmd64, "arm64": macho.CpuArm64}[goarch]
		if ff, err := macho.OpenFat(path); err == nil {
			defer ff.Close()
			for _, a := range ff.Arches {
				if a.Cpu == want {
					return true, true
				}
			}
			return false, true
		}
		if mf, err := macho.Open(path); err == nil {
			defer mf.Close()
			return mf.Cpu == want, true
		}
	case "linux":
		if string(magic) != "\x7fELF" {
			return false, false
		}
		ef, err := elf.Open(path)
		if err != nil {
			return false, false
		}
		defer ef.Close()
		want := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[goarch]
		return ef.Machine == want, true
	case "windows":
		if string(magic[:2]) != "MZ" {
			return false, false
		}
		pf, err := pe.Open(path)
		if err != nil {
			return false, false
		}
		defer pf.Close()
		switch pf.Machine {
		case pe.IMAGE_FILE_MACHINE_AMD64:
			return goarch == "amd64", true
		case pe.IMAGE_FILE_MACHINE_ARM64:
			return goarch == "arm64", true
		case pe.IMAGE_FILE_MACHINE_I386:
			// 32-bit helpers run on x64 Windows (and arm64's emulation).
			return true, true
		}
		return false, true
	}
	return false, false
}

// k2ReleaseFiles adds the release's other artifacts to the feed, each with
// its blockmap, as electron-builder's feeds list them: the disk image
// (macOS), the NSIS installer (Windows: NSIS installs update with it) and
// the AppImage (Linux: AppImages update by replacing it). Old entries of
// the same names are replaced.
func (p *packer) k2ReleaseFiles(app, rel string, files []nupdate.File) ([]nupdate.File, error) {
	var extra []string
	switch p.goos {
	case "darwin":
		if dmg := filepath.Join(rel, nupdate.ArtifactName(p.version, p.goos, p.goarch, "dmg")); p.dmg && exists(dmg) {
			extra = append(extra, dmg)
		}
	case "windows":
		if !p.installer {
			break
		}
		matches, _ := filepath.Glob(filepath.Join(app, "*-setup-*-"+p.goarch+".exe"))
		if len(matches) != 1 {
			return nil, fmt.Errorf("want one NSIS installer in %s, found %v", app, matches)
		}
		dst := filepath.Join(rel, nupdate.ArtifactName(p.version, p.goos, p.goarch, "exe"))
		if err := copyFile(matches[0], dst, 0o755); err != nil {
			return nil, err
		}
		extra = append(extra, dst)
	case "linux":
		img, err := p.k2AppImage(app, rel)
		if err != nil {
			return nil, err
		}
		if img != "" {
			extra = append(extra, img)
		}
		pkgs, err := p.x4LinuxPackages(app, rel) // x4_linuxpkg.go: .deb and .rpm
		if err != nil {
			return nil, err
		}
		extra = append(extra, pkgs...)
	}
	for _, path := range extra {
		f, err := k2FeedFile(path)
		if err != nil {
			return nil, err
		}
		kept := files[:0]
		for _, old := range files {
			if old.URL != f.URL {
				kept = append(kept, old)
			}
		}
		files = append(kept, f)
		logf("Wrote %s (%d bytes) and its blockmap", path, f.Size)
	}
	return files, nil
}

// k2FeedFile is the feed entry of a release file, after writing its
// blockmap.
func k2FeedFile(path string) (nupdate.File, error) {
	sum, size, err := sha512File(path)
	if err != nil {
		return nupdate.File{}, err
	}
	bm, err := nupdate.MakeBlockmapFile(path)
	if err != nil {
		return nupdate.File{}, err
	}
	data, err := bm.Marshal()
	if err != nil {
		return nupdate.File{}, err
	}
	if err := os.WriteFile(path+".blockmap", data, 0o644); err != nil {
		return nupdate.File{}, err
	}
	return nupdate.File{URL: filepath.Base(path), SHA512: sum, Size: size}, nil
}

// The AppImage runtime (type 2, static, the one appimagetool embeds),
// pinned by release and SHA-256.
var k2AppImageRuntime = map[string]k2Asset{
	"amd64": {"https://github.com/AppImage/type2-runtime/releases/download/20251108/runtime-x86_64", "2fca8b443c92510f1483a883f60061ad09b46b978b2631c807cd873a47ec260d"},
	"arm64": {"https://github.com/AppImage/type2-runtime/releases/download/20251108/runtime-aarch64", "00cbdfcf917cc6c0ff6d3347d59e0ca1f7f45a6df1a428a0d6d8a78664d87444"},
}

// k2AppImage makes the AppImage of a Linux build as appimagetool does: an
// AppDir (the app's files, AppRun, its desktop entry and icon at the root)
// in a SquashFS image behind the type 2 runtime. It returns "" when
// mksquashfs is missing and -appimage was not given explicitly.
func (p *packer) k2AppImage(app, rel string) (string, error) {
	if !p.k2.appImage {
		return "", nil
	}
	mksquashfs, err := exec.LookPath("mksquashfs")
	if err != nil {
		if p.k2.explicit["appimage"] {
			return "", errors.New("-appimage needs mksquashfs (squashfs-tools)")
		}
		logf("Not making an AppImage: no mksquashfs (install squashfs-tools)")
		return "", nil
	}
	rt, ok := k2AppImageRuntime[p.goarch]
	if !ok {
		return "", fmt.Errorf("no AppImage runtime for %s", p.goarch)
	}
	cache, err := k2CacheDir("appimage-runtime")
	if err != nil {
		return "", err
	}
	runtimePath := filepath.Join(cache, filepath.Base(rt.url))
	if b, err := os.ReadFile(runtimePath + ".sha256"); err != nil || strings.TrimSpace(string(b)) != rt.sha256 {
		tmp, err := k2Download(rt.url, rt.sha256)
		if err != nil {
			return "", err
		}
		defer os.Remove(tmp)
		if err := copyFile(tmp, runtimePath, 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(runtimePath+".sha256", []byte(rt.sha256+"\n"), 0o644); err != nil {
			return "", err
		}
	}

	work, err := os.MkdirTemp(p.out, ".appimage-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	appDir := filepath.Join(work, "Duruo.AppDir")
	entries, err := os.ReadDir(app)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if packagingArtifact(e.Name()) {
			continue
		}
		if err := copyTree(filepath.Join(app, e.Name()), filepath.Join(appDir, e.Name())); err != nil {
			return "", err
		}
	}
	exe := filepath.Base(p.exeIn(app))
	if !exists(filepath.Join(appDir, exe)) {
		return "", fmt.Errorf("no %s in %s", exe, app)
	}
	desktops, _ := filepath.Glob(filepath.Join(appDir, "*.desktop"))
	if len(desktops) != 1 {
		return "", fmt.Errorf("want one desktop entry in %s, found %v", app, desktops)
	}
	if err := x4PatchDesktopFilesInDir(appDir); err != nil {
		return "", err
	}
	if err := os.Symlink(exe, filepath.Join(appDir, "AppRun")); err != nil {
		return "", err
	}
	if icon := strings.TrimSuffix(filepath.Base(desktops[0]), ".desktop") + ".png"; exists(filepath.Join(appDir, icon)) {
		if err := os.Symlink(icon, filepath.Join(appDir, ".DirIcon")); err != nil {
			return "", err
		}
	}
	if v, err := exec.LookPath("desktop-file-validate"); err == nil {
		if out, err := exec.Command(v, desktops[0]).CombinedOutput(); err != nil {
			logf("warning: desktop-file-validate: %s", strings.TrimSpace(string(out)))
		}
	}
	sq := filepath.Join(work, "app.squashfs")
	logf("mksquashfs %s", appDir)
	if err := command("", nil, mksquashfs, appDir, sq, "-root-owned", "-noappend", "-comp", "zstd", "-quiet", "-no-progress"); err != nil {
		return "", err
	}
	out := filepath.Join(rel, nupdate.ArtifactName(p.version, p.goos, p.goarch, "AppImage"))
	if err := k2Concat(out, runtimePath, sq); err != nil {
		return "", err
	}
	return out, nil
}

// k2Concat writes the files one after the other into out, executable.
func k2Concat(out string, parts ...string) error {
	f, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	for _, part := range parts {
		in, err := os.Open(part)
		if err != nil {
			f.Close()
			return err
		}
		_, err = io.Copy(f, in)
		in.Close()
		if err != nil {
			f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Chmod(out, 0o755)
}
