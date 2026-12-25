package main

import (
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yetone/alma/desktop-native/internal/nupdate"
)

// Signing as origin's electron-builder signs its releases:
//
//   - macOS: mygo signs the nested code, then the app, with the identity,
//     the hardened runtime (--options runtime), a secure timestamp and
//     build/entitlements.mac.plist (entitlements, and entitlementsInherit
//     for the nested code: x4Config); notarize() submits it with
//     notarytool and staples the ticket; the disk image is signed too.
//   - Windows: the executable, the installer and its uninstaller are
//     signed twice with the certificate of WIN_CSC_LINK or CSC_LINK
//     (signingHashAlgorithms sha1 then sha256, the second nested), with
//     electron-builder's signtool arguments, or osslsigncode's off Windows.
//   - Linux: nothing is signed (origin's deb, rpm and AppImage are not).
//
// Credentials only come from the environment and are never written into
// the generated project. -require-signing (or ALMA_REQUIRE_SIGNING=1)
// fails up front when a release would go out unsigned; -sign-dry-run
// prints what a signed release runs and packages unsigned.

// x4SignFlags registers the signing flags; x4Flags calls it.
func (p *packer) x4SignFlags() {
	flag.BoolVar(&p.x4.requireSigning, "require-signing", os.Getenv("ALMA_REQUIRE_SIGNING") == "1", "fail unless the release is signed (and, on macOS, notarized): ALMA_MAC_SIGN_IDENTITY with notarytool credentials, or WIN_CSC_LINK/CSC_LINK or ALMA_WIN_SIGN_COMMAND on Windows")
	flag.StringVar(&p.x4.winSignFile, "x4-win-sign", "", "internal: sign this Windows file with WIN_CSC_LINK/CSC_LINK (the signCommand mygo runs)")
}

// x4Parsed runs the internal signing command; done reports it ran.
func (p *packer) x4Parsed() (done bool, err error) {
	if p.x4.winSignFile == "" {
		return false, nil
	}
	return true, x4WinSign(p.x4.winSignFile)
}

// x4SignPrepare checks the signing setup before anything is built, so a
// missing credential fails in seconds rather than after the build. In a
// dry run it prints the commands and turns signing off.
func (p *packer) x4SignPrepare() error {
	if p.x4.signDryRun {
		p.x4PrintSignPlan()
		p.identity = ""
		return nil
	}
	switch p.goos {
	case "darwin":
		if p.identity == "" {
			if p.x4.requireSigning {
				return errors.New("-require-signing: no ALMA_MAC_SIGN_IDENTITY (or CSC_NAME): set the Developer ID Application identity to sign with")
			}
			return nil
		}
		if runtime.GOOS != "darwin" {
			return fmt.Errorf("ALMA_MAC_SIGN_IDENTITY is set, but signing needs macOS (codesign)")
		}
		out, err := output("", "/usr/bin/security", "find-identity", "-v", "-p", "codesigning")
		if err != nil {
			return fmt.Errorf("listing the code signing identities: %w", err)
		}
		if !strings.Contains(out, p.identity) {
			return fmt.Errorf("ALMA_MAC_SIGN_IDENTITY %q is not a valid code signing identity in the keychain (security find-identity -v -p codesigning)", p.identity)
		}
		if notaryArgs() == nil && os.Getenv("ALMA_SKIP_NOTARIZE") != "1" {
			return errors.New("ALMA_MAC_SIGN_IDENTITY is set but there are no notarization credentials: set APPLE_API_KEY/APPLE_API_KEY_ID/APPLE_API_ISSUER, APPLE_ID/APPLE_APP_SPECIFIC_PASSWORD/APPLE_TEAM_ID or APPLE_KEYCHAIN_PROFILE (or ALMA_SKIP_NOTARIZE=1 for a signed, unnotarized build)")
		}
	case "windows":
		if os.Getenv("ALMA_WIN_SIGN_COMMAND") != "" {
			return nil // stage() hands it to mygo
		}
		cert := firstEnv("WIN_CSC_LINK", "CSC_LINK")
		if cert == "" {
			if p.x4.requireSigning {
				return errors.New("-require-signing: no WIN_CSC_LINK or CSC_LINK (the .pfx/.p12 certificate, a path or base64; its password in WIN_CSC_KEY_PASSWORD or CSC_KEY_PASSWORD), nor ALMA_WIN_SIGN_COMMAND")
			}
			logf("No WIN_CSC_LINK/CSC_LINK: the Windows app and installer are not signed")
			return nil
		}
		path, err := x4CertFile(cert, filepath.Join(p.wt, "build", ".pack"))
		if err != nil {
			return err
		}
		if _, err := x4SignTool(); err != nil {
			return err
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		// The sign subcommand reads the certificate from here, and its
		// password from the environment: neither goes into mygo.json.
		os.Setenv("ALMA_X4_WIN_CERT", path)
		p.x4.winSignCommand = x4Quote(exe) + " -x4-win-sign %1"
		logf("Signing the Windows app with %s (sha1 + sha256)", filepath.Base(path))
	case "linux":
		if p.x4.requireSigning {
			logf("-require-signing: Linux packages are not signed (origin's are not either)")
		}
	}
	return nil
}

// x4CertFile is the certificate file of WIN_CSC_LINK: a path (or
// file:// URL), or the certificate in base64, which is written to a file
// only the user can read.
func x4CertFile(link, dir string) (string, error) {
	link = strings.TrimPrefix(link, "file://")
	if strings.HasPrefix(link, "~/") {
		link = expandHome(link)
	}
	if exists(link) {
		return filepath.Abs(link)
	}
	if strings.HasPrefix(link, "http://") || strings.HasPrefix(link, "https://") {
		return "", errors.New("WIN_CSC_LINK/CSC_LINK: download the certificate and pass its path (URLs are not fetched)")
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(link))
	if err != nil || len(b) < 64 {
		return "", errors.New("WIN_CSC_LINK/CSC_LINK is neither a file nor a base64 certificate")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "x4-csc-*.p12")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := f.Chmod(0o600); err != nil {
		return "", err
	}
	if _, err := f.Write(b); err != nil {
		return "", err
	}
	return f.Name(), nil
}

// x4SignTool finds signtool on Windows (PATH, then the Windows Kits) and
// osslsigncode elsewhere.
func x4SignTool() (string, error) {
	if runtime.GOOS != "windows" {
		if p, err := exec.LookPath("osslsigncode"); err == nil {
			return p, nil
		}
		return "", errors.New("signing Windows files here needs osslsigncode (brew install osslsigncode, apt install osslsigncode)")
	}
	if p, err := exec.LookPath("signtool.exe"); err == nil {
		return p, nil
	}
	kits := filepath.Join(os.Getenv("ProgramFiles(x86)"), "Windows Kits", "10", "bin")
	matches, _ := filepath.Glob(filepath.Join(kits, "*", "x64", "signtool.exe"))
	if len(matches) > 0 {
		return matches[len(matches)-1], nil
	}
	return "", errors.New("signing needs signtool.exe from the Windows SDK")
}

// x4SignToolArgs are electron-builder's arguments (computeSignToolArgs)
// for one pass: sha1 with an Authenticode timestamp, then sha256 nested
// (/as) with an RFC 3161 one. password "" leaves it out; out is the
// output file of osslsigncode, which does not sign in place.
func x4SignToolArgs(windows bool, hash, cert, password, in, out string) []string {
	const ts = "http://timestamp.digicert.com"
	nest := hash == "sha256"
	args := []string{"sign"}
	switch {
	case windows && nest:
		args = append(args, "/tr", ts)
	case windows:
		args = append(args, "/t", ts)
	case nest:
		args = append(args, "-ts", ts)
	default:
		args = append(args, "-t", ts)
	}
	if windows {
		args = append(args, "/f", cert)
	} else {
		args = append(args, "-pkcs12", cert)
	}
	// electron-builder leaves the digest out of the sha1 pass, which its
	// bundled signtool defaults to sha1; the Windows SDK's signtool now
	// refuses to sign without /fd, so it is given explicitly.
	switch {
	case windows && hash == "sha1":
		args = append(args, "/fd", "sha1")
	case windows:
		args = append(args, "/fd", hash, "/td", "sha256")
	default:
		args = append(args, "-h", hash)
	}
	if windows {
		args = append(args, "/d", appName)
	} else {
		args = append(args, "-n", appName)
	}
	if nest {
		if windows {
			args = append(args, "/as")
		} else {
			args = append(args, "-nest")
		}
	}
	if password != "" {
		if windows {
			args = append(args, "/p", password)
		} else {
			args = append(args, "-pass", password)
		}
	}
	if windows {
		return append(args, "/debug", in)
	}
	return append(args, "-in", in, "-out", out)
}

// x4WinSign signs file twice, sha1 then sha256, with the certificate
// x4SignPrepare found.
func x4WinSign(file string) error {
	cert := os.Getenv("ALMA_X4_WIN_CERT")
	if cert == "" {
		return errors.New("-x4-win-sign runs under almapack, which sets the certificate")
	}
	tool, err := x4SignTool()
	if err != nil {
		return err
	}
	password := firstEnv("WIN_CSC_KEY_PASSWORD", "CSC_KEY_PASSWORD")
	windows := runtime.GOOS == "windows"
	for _, hash := range []string{"sha1", "sha256"} {
		out := file + ".signed"
		cmd := exec.Command(tool, x4SignToolArgs(windows, hash, cert, password, file, out)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			os.Remove(out)
			// The arguments hold the password: they are not shown.
			return fmt.Errorf("%s (%s) %s: %v\n%s", filepath.Base(tool), hash, filepath.Base(file), err, b)
		}
		if !windows {
			if err := os.Rename(out, file); err != nil {
				return err
			}
		}
	}
	return nil
}

// x4Quote quotes a path for the shell mygo runs signCommand in.
func x4Quote(s string) string {
	if runtime.GOOS == "windows" {
		return `"` + s + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// x4PrintSignPlan prints, with credentials redacted, the commands a
// signed release of the target runs.
func (p *packer) x4PrintSignPlan() {
	var lines []string
	add := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
	app := filepath.Join(p.out, "app", p.goos+"-"+p.goarch)
	switch p.goos {
	case "darwin":
		id := p.identity
		if id == "" {
			id = "<ALMA_MAC_SIGN_IDENTITY: unset>"
		}
		ent := filepath.Join(p.wt, "packaging", "entitlements.mac.plist")
		app = filepath.Join(app, "Duruo.app")
		add("security find-identity -v -p codesigning   # must list %q", id)
		add("codesign --force --sign %q --options runtime --timestamp --entitlements %s <each Mach-O file and code bundle in Alma.app/Contents/Resources, innermost first>", id, ent)
		add("codesign --force --deep --sign %q --options runtime --timestamp --entitlements %s %s", id, ent, app)
		add("codesign --verify --deep --strict --verbose=2 %s", app)
		creds := "<notary credentials: unset>"
		if a := notaryArgs(); a != nil {
			creds = x4Redact(a)
		}
		add("ditto -c -k --sequesterRsrc --keepParent %s "+appName+".zip", app)
		add("xcrun notarytool submit "+appName+".zip --wait %s", creds)
		add("xcrun stapler staple %s", app)
		if p.dmg {
			add("codesign --force --sign %q --timestamp %s", id, nupdate.ArtifactName(p.version, p.goos, p.goarch, "dmg"))
		}
	case "windows":
		if sc := os.Getenv("ALMA_WIN_SIGN_COMMAND"); sc != "" {
			add("ALMA_WIN_SIGN_COMMAND (not shown) for each of Alma.exe, the installer and its uninstaller, and the bundled Node, %s", p.fa6SignPlan())
			break
		}
		cert := "<WIN_CSC_LINK/CSC_LINK: unset>"
		if firstEnv("WIN_CSC_LINK", "CSC_LINK") != "" {
			cert = "<certificate of WIN_CSC_LINK>"
		}
		password := ""
		if firstEnv("WIN_CSC_KEY_PASSWORD", "CSC_KEY_PASSWORD") != "" {
			password = "<redacted>"
		}
		files := []string{p.fa6SignPlan(), filepath.Join(app, "Duruo.exe")} // fa6_win.go: the bundled Node first
		if p.installer {
			files = append(files, "<the uninstaller, as makensis writes it>", "<the NSIS installer>")
		}
		for _, f := range files {
			for _, hash := range []string{"sha1", "sha256"} {
				add("signtool %s", strings.Join(x4SignToolArgs(true, hash, cert, password, f, ""), " "))
			}
		}
		add("# off Windows: osslsigncode %s", strings.Join(x4SignToolArgs(false, "sha256", cert, password, "<file>", "<file>.signed"), " "))
	case "linux":
		add("# nothing: Linux packages are not signed")
	}
	logf("-sign-dry-run: a signed release would run:\n    %s\n  Packaging unsigned.", strings.Join(lines, "\n    "))
}

// x4Redact shows notarytool's credential arguments with the secrets
// replaced.
func x4Redact(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = a
		if i > 0 && (args[i-1] == "--password" || args[i-1] == "--key") {
			out[i] = "<redacted>"
		}
	}
	return strings.Join(out, " ")
}
