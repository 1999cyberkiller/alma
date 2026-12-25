package main

import (
	"archive/zip"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/nupdate"
)

// notaryArgs are notarytool's credentials from the environment, the same
// variables electron-builder's notarize reads; nil when none are set.
func notaryArgs() []string {
	switch {
	case os.Getenv("APPLE_API_KEY") != "" && os.Getenv("APPLE_API_KEY_ID") != "" && os.Getenv("APPLE_API_ISSUER") != "":
		return []string{"--key", os.Getenv("APPLE_API_KEY"), "--key-id", os.Getenv("APPLE_API_KEY_ID"), "--issuer", os.Getenv("APPLE_API_ISSUER")}
	case os.Getenv("APPLE_ID") != "" && os.Getenv("APPLE_APP_SPECIFIC_PASSWORD") != "" && os.Getenv("APPLE_TEAM_ID") != "":
		return []string{"--apple-id", os.Getenv("APPLE_ID"), "--password", os.Getenv("APPLE_APP_SPECIFIC_PASSWORD"), "--team-id", os.Getenv("APPLE_TEAM_ID")}
	case os.Getenv("APPLE_KEYCHAIN_PROFILE") != "":
		args := []string{"--keychain-profile", os.Getenv("APPLE_KEYCHAIN_PROFILE")}
		if k := os.Getenv("APPLE_KEYCHAIN"); k != "" {
			args = append(args, "--keychain", k)
		}
		return args
	}
	return nil
}

// notarize submits the signed app to Apple's notary service and staples
// the ticket, when a real identity signed it and credentials are set.
func (p *packer) notarize(app string) error {
	if out, err := output("", "/usr/bin/codesign", "--verify", "--deep", "--strict", "--verbose=2", app); err != nil {
		return fmt.Errorf("the signed app does not verify: %w", err)
	} else {
		logf("codesign --verify: %s", strings.ReplaceAll(out, "\n", "; "))
	}
	creds := notaryArgs()
	switch {
	case os.Getenv("ALMA_SKIP_NOTARIZE") == "1":
		logf("Not notarizing: ALMA_SKIP_NOTARIZE=1")
		return nil
	case p.identity == "":
		logf("Not notarizing: signed ad hoc")
		return nil
	case creds == nil:
		logf("Not notarizing: no APPLE_API_KEY/APPLE_API_KEY_ID/APPLE_API_ISSUER, APPLE_ID/APPLE_APP_SPECIFIC_PASSWORD/APPLE_TEAM_ID or APPLE_KEYCHAIN_PROFILE")
		return nil
	}
	work, err := os.MkdirTemp("", "almapack-notarize-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	zipPath := filepath.Join(work, appName+".zip")
	if err := command("", nil, "/usr/bin/ditto", "-c", "-k", "--sequesterRsrc", "--keepParent", app, zipPath); err != nil {
		return err
	}
	logf("xcrun notarytool submit --wait")
	if err := command("", nil, "/usr/bin/xcrun", append([]string{"notarytool", "submit", zipPath, "--wait"}, creds...)...); err != nil {
		return err
	}
	return command("", nil, "/usr/bin/xcrun", "stapler", "staple", app)
}

// packagingArtifact reports whether a file mygo writes next to the app is
// a package of it rather than part of it.
func packagingArtifact(name string) bool {
	for _, suf := range []string{".deb", ".tar.gz", ".zip", ".blockmap", ".dmg", ".rpm", ".AppImage", ".sha256", "SHA256SUMS"} {
		if strings.HasSuffix(name, suf) {
			return true
		}
	}
	return name == "PKGBUILD" || name == ".SRCINFO" || name == "install.sh" || name == "install.ps1" || strings.Contains(name, "-setup-")
}

// release writes the update zip, a disk image if asked, and the feed.
func (p *packer) release(app string) error {
	rel := filepath.Join(p.out, "release")
	if err := os.MkdirAll(rel, 0o755); err != nil {
		return err
	}
	name := nupdate.ArtifactName(p.version, p.goos, p.goarch, "zip")
	zipPath := filepath.Join(rel, name)
	os.Remove(zipPath)
	if p.goos == "darwin" {
		// One top-level Alma.app, as the updater requires; ditto keeps
		// the symlinks and attributes a signature covers.
		if err := command("", nil, "/usr/bin/ditto", "-c", "-k", "--sequesterRsrc", "--keepParent", app, zipPath); err != nil {
			return err
		}
	} else {
		if p.goos == "linux" {
			if err := x4PatchDesktopFilesInDir(app); err != nil {
				return err
			}
		}
		if err := p.zipApp(app, zipPath); err != nil {
			return err
		}
	}
	if p.goos == "darwin" && p.dmg {
		dmg := filepath.Join(rel, nupdate.ArtifactName(p.version, p.goos, p.goarch, "dmg"))
		if err := makeDMG(app, dmg); err != nil {
			return err
		}
		if p.identity != "" {
			if err := command("", nil, "/usr/bin/codesign", "--force", "--sign", p.identity, "--timestamp", dmg); err != nil {
				return err
			}
			if creds := notaryArgs(); creds != nil && os.Getenv("ALMA_SKIP_NOTARIZE") != "1" {
				if err := command("", nil, "/usr/bin/xcrun", append([]string{"notarytool", "submit", dmg, "--wait"}, creds...)...); err != nil {
					return err
				}
				if err := command("", nil, "/usr/bin/xcrun", "stapler", "staple", dmg); err != nil {
					return err
				}
			}
		}
		logf("Wrote %s", dmg)
	}
	sum, size, err := sha512File(zipPath)
	if err != nil {
		return err
	}
	file := nupdate.File{URL: name, SHA512: sum, Size: size}
	// <zip>.blockmap: what a differential download diffs against
	// (nupdate/c3_differential.go); upload it with the zip.
	if bm, err := nupdate.MakeBlockmapFile(zipPath); err != nil {
		return err
	} else if data, err := bm.Marshal(); err != nil {
		return err
	} else if err := os.WriteFile(zipPath+".blockmap", data, 0o644); err != nil {
		return err
	}

	// One feed per platform, as electron-builder writes them; the other
	// architecture's file of the same version stays in a mac feed.
	feedPath := filepath.Join(rel, nupdate.FeedName(p.channel, p.goos, p.goarch))
	feed := &nupdate.Feed{Version: p.version, Product: nupdate.Product}
	if b, err := os.ReadFile(feedPath); err == nil {
		if old, err := nupdate.ParseFeed(string(b)); err == nil && old.Version == p.version && old.Product == nupdate.Product {
			for _, f := range old.Files {
				if f.URL != name {
					feed.Files = append(feed.Files, f)
				}
			}
			feed.ReleaseNotes = old.ReleaseNotes
		}
	}
	feed.Files = append(feed.Files, file)
	if feed.Files, err = p.k2ReleaseFiles(app, rel, feed.Files); err != nil {
		return err
	}
	feed.Path, feed.SHA512 = file.URL, file.SHA512
	p.z1FeedPath(feed)
	feed.ReleaseDate = time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	if p.notes != "" {
		feed.ReleaseNotes = p.notes
	}
	if err := os.WriteFile(feedPath, feed.Marshal(), 0o644); err != nil {
		return err
	}
	logf("Wrote %s (%d bytes) and %s", zipPath, size, feedPath)
	return nil
}

// zipApp zips the installed files of a Windows or Linux build under one
// top-level Alma/ directory.
func (p *packer) zipApp(dir, zipPath string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	f, err := os.Create(zipPath)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for _, e := range entries {
		if packagingArtifact(e.Name()) {
			continue
		}
		root := filepath.Join(dir, e.Name())
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(dir, path)
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			h, err := zip.FileInfoHeader(info)
			if err != nil {
				return err
			}
			h.Name = appName + "/" + filepath.ToSlash(rel)
			if info.IsDir() {
				h.Name += "/"
				_, err := zw.CreateHeader(h)
				return err
			}
			if info.Mode()&fs.ModeSymlink != 0 {
				target, err := os.Readlink(path)
				if err != nil {
					return err
				}
				w, err := zw.CreateHeader(h)
				if err != nil {
					return err
				}
				_, err = w.Write([]byte(filepath.ToSlash(target)))
				return err
			}
			h.Method = zipMethod(path)
			w, err := zw.CreateHeader(h)
			if err != nil {
				return err
			}
			in, err := os.Open(path)
			if err != nil {
				return err
			}
			defer in.Close()
			_, err = io.Copy(w, in)
			return err
		})
		if err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return f.Close()
}

// zipMethod deflates a file unless it is compressed already: deflating a
// .gz again saves nothing and costs the time.
func zipMethod(path string) uint16 {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".gz", ".br", ".zst", ".xz", ".bz2", ".zip", ".7z":
		return zip.Store
	}
	return zip.Deflate
}

func sha512File(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha512.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	if n == 0 {
		return "", 0, errors.New(path + " is empty")
	}
	return base64.StdEncoding.EncodeToString(h.Sum(nil)), n, nil
}
