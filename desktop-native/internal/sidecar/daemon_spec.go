package sidecar

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/daemon"
)

var (
	// ErrDaemonNotBundled is returned when background daemon installation is
	// attempted from a development checkout rather than a packaged app bundle.
	ErrDaemonNotBundled = errors.New("background daemon requires a packaged Alma app bundle")
	// ErrDaemonAppImage is returned when Alma is running from a transient
	// Linux AppImage FUSE mount that vanishes once the GUI quits.
	ErrDaemonAppImage = errors.New("background daemon is not supported from a temporary AppImage mount; install the .deb or .rpm package")
)

// CheckDaemonAvailable reports whether the current executable is a packaged
// bundle that can be registered as a background daemon (fast, no subprocesses).
func CheckDaemonAvailable() error {
	l, err := Resolve()
	if err != nil {
		return err
	}
	if !l.Bundled {
		return ErrDaemonNotBundled
	}
	if daemon.IsAppImagePath(l.Name) {
		return ErrDaemonAppImage
	}
	return nil
}

// BuildDaemonSpec constructs the daemon.Spec for the currently running
// packaged Alma bundle so launchd / systemd launches the exact same server
// binary, Node runtime, resources, PATH, and desktop data directory.
func BuildDaemonSpec(port int, appVersion, keychainService string) (daemon.Spec, error) {
	fa6FixPath()
	l, err := Resolve()
	if err != nil {
		return daemon.Spec{}, err
	}
	return buildDaemonSpecFromLaunch(l, port, appVersion, keychainService)
}

func buildDaemonSpecFromLaunch(l *Launch, port int, appVersion, keychainService string) (daemon.Spec, error) {
	if l == nil || !l.Bundled {
		return daemon.Spec{}, ErrDaemonNotBundled
	}
	if daemon.IsAppImagePath(l.Name) {
		return daemon.Spec{}, ErrDaemonAppImage
	}
	if port <= 0 || port > 65535 {
		port = Port()
	}
	env := daemon.EnvSliceToMap(l.Env)
	home, _ := os.UserHomeDir()
	env["PATH"] = daemon.MergePath(runtime.GOOS, home, env["PATH"], os.Getenv("PATH"))
	if appVersion == "" {
		if appPath := env["ALMA_APP_PATH"]; appPath != "" {
			appVersion = BundleVersion(appPath)
		} else if exe, err := os.Executable(); err == nil {
			appVersion = BundleVersion(BundleDir(exe))
		}
	}
	if appVersion != "" {
		env["ALMA_VERSION"] = appVersion
	}
	if keychainService == "" {
		keychainService = DetectKeychainService()
	}
	if keychainService != "" {
		env["ALMA_KEYCHAIN_SERVICE"] = keychainService
	}
	if ta := os.Getenv("ALMA_TOOL_APPROVAL"); ta != "" {
		env["ALMA_TOOL_APPROVAL"] = ta
	} else if env["ALMA_TOOL_APPROVAL"] == "" {
		env["ALMA_TOOL_APPROVAL"] = "ask"
	}
	dataDir := Gd1DataDir()
	return daemon.Spec{
		Program: l.Name,
		Args:    append([]string(nil), l.Args...),
		Port:    port,
		DataDir: dataDir,
		LogPath: daemon.LogPath(dataDir),
		Env:     env,
	}, nil
}

// DetectKeychainService returns the OS credential-store service name used by
// this Alma app build (matching mygo.Secrets).
func DetectKeychainService() string {
	if v := strings.TrimSpace(os.Getenv("ALMA_NATIVE_IDENTIFIER")); v != "" {
		return v
	}
	if runtime.GOOS == "darwin" {
		if exe, err := os.Executable(); err == nil {
			if real, err := filepath.EvalSymlinks(exe); err == nil {
				exe = real
			}
			dir := filepath.Dir(exe)
			if filepath.Base(dir) == "MacOS" {
				plist := filepath.Join(filepath.Dir(dir), "Info.plist")
				if id := parseBundleIdentifier(plist); id != "" {
					return id
				}
			}
		}
	}
	return "me.cyberkiller1999.astra.desk"
}

func parseBundleIdentifier(plistPath string) string {
	b, err := os.ReadFile(plistPath)
	if err != nil {
		return ""
	}
	dec := xml.NewDecoder(bytes.NewReader(b))
	wantNext := false
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			break
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "key":
			var k string
			if dec.DecodeElement(&k, &se) == nil {
				wantNext = (k == "CFBundleIdentifier")
			}
		case "string":
			if wantNext {
				var v string
				if dec.DecodeElement(&v, &se) == nil {
					return strings.TrimSpace(v)
				}
				wantNext = false
			}
		default:
			wantNext = false
		}
	}
	return ""
}

// WaitPortFree waits up to d for port to stop accepting TCP connections.
func WaitPortFree(port int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if !fa6Held(port) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return !fa6Held(port)
}

// WaitDaemonHealthy polls GET <base>/api/health until the server answers 200 OK
// (requiring h.Daemon == true and, when wantVersion != "", h.Version and
// h.GoVersion match wantVersion when reported, with no VersionMismatch).
func WaitDaemonHealthy(ctx context.Context, base, wantVersion string) (HealthInfo, bool) {
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		if h, ok := ProbeHealth(ctx, base); ok && h.Daemon {
			if wantVersion == "" || (!h.VersionMismatch && (h.Version == "" || h.Version == wantVersion) && (h.GoVersion == "" || h.GoVersion == wantVersion)) {
				return h, true
			}
		}
		select {
		case <-ctx.Done():
			// Last chance check before giving up.
			if h, ok := ProbeHealth(context.Background(), base); ok && h.Daemon {
				return h, true
			}
			return HealthInfo{}, false
		case <-ticker.C:
		}
	}
}
