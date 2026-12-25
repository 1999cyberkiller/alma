package main

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// k2Opts are the packaging options of the k2_*.go files: fetched vendor
// tools and Node, the NSIS install folder, AppImages, and publishing.
type k2Opts struct {
	vendor        string // fetch | repo | none
	fetchNode     string // Node version to download for the target
	winInstallDir string // NSIS install folder name
	appImage      bool
	explicit      map[string]bool // flags given on the command line

	publishDir  string // publish this release folder ...
	publishURL  string // ... to where this serves it ...
	uploadCmd   string // ... with this command per file
	verifyDir   string // only verify a release folder
	publishOnly bool
}

// k2Flags registers the k2 flags (before flag.Parse).
func (p *packer) k2Flags() {
	flag.StringVar(&p.k2.vendor, "vendor", envOr("ALMA_VENDOR", "fetch"), "bun, uv, rtk and lark-cli: fetch (download the pinned, SHA-256 checked builds, as origin's package script does; also builds bin/tui.mjs and bin/alma-computer-use-mcp.mjs when missing), repo (the checkout's vendor/ as it is) or none")
	flag.StringVar(&p.k2.fetchNode, "fetch-node", os.Getenv("ALMA_FETCH_NODE"), "download this Node version (e.g. 22.22.0) for the target from nodejs.org, checked against its SHASUMS256.txt, instead of -node (for cross builds such as darwin/amd64 on an arm64 Mac)")
	flag.StringVar(&p.k2.winInstallDir, "win-install-dir", envOr("ALMA_WIN_INSTALL_DIR", appName), "Windows: the NSIS install folder under %LOCALAPPDATA%\\Programs (Electron Alma's, which the installer takes over)")
	flag.BoolVar(&p.k2.appImage, "appimage", true, "Linux: also make <product>-<v>-linux-<arch>.AppImage (needs mksquashfs; skipped without it unless given explicitly)")
	flag.StringVar(&p.k2.verifyDir, "verify", "", "only verify a release folder: every file its feeds list is there with the size and sha512 they say, and blockmaps match")
	flag.StringVar(&p.k2.publishDir, "publish", "", "only publish a release folder: verify it, hold back feeds -publish-url already serves a newer version of, upload artifacts and then feeds with -upload-cmd, and check -publish-url serves them")
	flag.StringVar(&p.k2.publishURL, "publish-url", "", "base URL the published files are served from (with -publish)")
	flag.StringVar(&p.k2.uploadCmd, "upload-cmd", "", "with -publish: the command that uploads one file, run by sh -c with $FILE (local path) and $NAME (published name), e.g. 'aws s3 cp \"$FILE\" \"s3://bucket/$NAME\"'")
}

// k2Parsed runs after flag.Parse: it notes which flags were given, and
// reports whether a -verify or -publish run replaces packaging.
func (p *packer) k2Parsed() (bool, error) {
	p.k2.explicit = map[string]bool{}
	flag.Visit(func(f *flag.Flag) { p.k2.explicit[f.Name] = true })
	switch p.k2.vendor {
	case "fetch", "repo", "none":
	default:
		return true, fmt.Errorf("-vendor %q: want fetch, repo or none", p.k2.vendor)
	}
	if p.k2.verifyDir != "" {
		_, err := k2VerifyRelease(p.k2.verifyDir)
		return true, err
	}
	if p.k2.publishDir != "" {
		return true, k2Publish(p.k2.publishDir, p.k2.publishURL, p.k2.uploadCmd)
	}
	return false, nil
}

// k2Prepare runs before staging: the Node to bundle, the CLI bundles, and
// the Windows installer, which origin always ships (-installer=false
// leaves it out).
func (p *packer) k2Prepare() error {
	if p.goos == "windows" && !p.k2.explicit["installer"] {
		p.installer = true
	}
	if err := p.m12PinNode(); err != nil { // m12_macos12.go
		return err
	}
	if p.k2.fetchNode != "" {
		if p.k2.explicit["node"] {
			return fmt.Errorf("-node and -fetch-node: give one")
		}
		node, err := k2FetchNode(p.k2.fetchNode, p.goos, p.goarch)
		if err != nil {
			return err
		}
		p.node, p.m12.nodeVersion = node, strings.TrimPrefix(p.k2.fetchNode, "v")
	}
	return p.k2EnsureCLI()
}

// k2Config adds the k2 settings to the generated mygo.json.
func (p *packer) k2Config(cfg map[string]any) {
	win, _ := cfg["windows"].(map[string]any)
	if win == nil {
		win = map[string]any{}
	}
	// Electron Alma installs in %LOCALAPPDATA%\Programs\Alma; the native
	// app (another identifier, so another uninstall entry) gets its own
	// folder, so neither installer closes or overwrites the other.
	if d := strings.TrimSpace(p.k2.winInstallDir); d != "" {
		win["installDirName"] = d
	}
	cfg["windows"] = win
}

// k2FetchNode downloads Node version v for goos/goarch from nodejs.org,
// checks it against the release's SHASUMS256.txt, and returns the node
// binary, cached.
func k2FetchNode(v, goos, goarch string) (string, error) {
	v = strings.TrimPrefix(v, "v")
	osn := map[string]string{"darwin": "darwin", "linux": "linux", "windows": "win"}[goos]
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[goarch]
	if osn == "" || arch == "" {
		return "", fmt.Errorf("-fetch-node: no Node build for %s/%s", goos, goarch)
	}
	base := "node-v" + v + "-" + osn + "-" + arch
	archive := base + ".tar.gz"
	bin := "node"
	if goos == "windows" {
		archive, bin = base+".zip", "node.exe"
	}
	dir, err := k2CacheDir("node", base)
	if err != nil {
		return "", err
	}
	node := filepath.Join(dir, "bin", bin) // npmFor finds ../lib/node_modules/npm
	if goos == "windows" {
		node = filepath.Join(dir, bin) // and node_modules\npm next to node.exe
	}
	if exists(node) && exists(filepath.Join(dir, ".almapack-ok")) {
		return node, nil
	}
	dist := "https://nodejs.org/dist/v" + v + "/"
	sum, err := k2NodeSum(dist+"SHASUMS256.txt", archive)
	if err != nil {
		return "", err
	}
	logf("Fetching Node %s for %s/%s", v, goos, goarch)
	tmp, err := k2Download(dist+archive, sum)
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp)
	os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	// The binary, and npm with it (npmFor finds lib/node_modules/npm).
	if err := k2UnpackTree(tmp, archive, base+"/", dir); err != nil {
		return "", err
	}
	if !exists(node) {
		return "", fmt.Errorf("%s holds no %s", archive, bin)
	}
	return node, os.WriteFile(filepath.Join(dir, ".almapack-ok"), []byte(sum+"\n"), 0o644)
}

// k2NodeSum is archive's SHA-256 in a Node release's SHASUMS256.txt.
func k2NodeSum(url, archive string) (string, error) {
	client := &http.Client{Timeout: time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", url, resp.Status)
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && f[1] == archive && len(f[0]) == 64 {
			return f[0], nil
		}
	}
	return "", fmt.Errorf("%s lists no %s", url, archive)
}

// k2UnpackTree extracts the files under prefix of a .zip or .tar.gz into
// dir, with their modes (Node's bin/ and lib/node_modules/npm; symlinks
// are left out: npmFor runs npm-cli.js itself).
func k2UnpackTree(archive, name, prefix, dir string) error {
	write := func(rel string, mode os.FileMode, r io.Reader) error {
		rel = filepath.FromSlash(rel)
		if rel == "" || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			return nil
		}
		to := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode|0o600)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, r); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	}
	if strings.HasSuffix(name, ".zip") {
		zr, err := zip.OpenReader(archive)
		if err != nil {
			return err
		}
		defer zr.Close()
		for _, f := range zr.File {
			rel, ok := strings.CutPrefix(f.Name, prefix)
			if !ok || f.FileInfo().IsDir() {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return err
			}
			err = write(rel, 0o755, rc)
			rc.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		rel, ok := strings.CutPrefix(h.Name, prefix)
		if !ok || h.Typeflag != tar.TypeReg {
			continue
		}
		if err := write(rel, os.FileMode(h.Mode).Perm(), tr); err != nil {
			return err
		}
	}
}
