// Package daemon manages Alma's persistent background server service across
// platforms: launchd LaunchAgent on macOS and systemd --user unit on Linux.
//
// Security invariant: raw encryption keys (ALMA_SAFE_STORAGE_KEY, etc.) are
// NEVER written into service definition files on disk. The daemon server
// reads its safe-storage key directly from the OS credential store in memory
// at startup (server-go/internal/secrets/daemon_key.go).
package daemon

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

const (
	// LaunchdLabel is the macOS LaunchAgent label and plist basename.
	LaunchdLabel = "me.cyberkiller1999.astra.desk.server"
	// SystemdUnitName is the Linux systemd user unit filename.
	SystemdUnitName = "astra-app-server.service"
	// DefaultPort is the default Alma API port.
	DefaultPort = 24001
)

// ErrUnsupported is returned on platforms without a managed background daemon
// (Windows, WebAssembly, or Linux without systemd).
var ErrUnsupported = errors.New("background daemon is not supported on this platform")

// secretEnvKeys are strictly forbidden from ever being written into plist or
// systemd unit files on disk.
var secretEnvKeys = map[string]bool{
	"ALMA_SAFE_STORAGE_KEY":              true,
	"ALMA_SAFE_STORAGE_ELECTRON_KEY":     true,
	"ALMA_SAFE_STORAGE_ELECTRON_CBC_KEY": true,
}

// Spec describes the background alma-server service to install.
type Spec struct {
	// Program is the executable to run (e.g. bundled go/alma-server or runtime/alma-server).
	Program string
	// Args are optional arguments passed before "serve" (e.g. lib/server.mjs when running Node directly).
	Args []string
	// Port is the loopback TCP port (default 24001).
	Port int
	// DataDir is the desktop user data directory (default DefaultDataDir()).
	DataDir string
	// LogPath is where stdout/stderr are written (default <DataDir>/logs/daemon.log).
	LogPath string
	// WorkingDir is the service's working directory (default user home or DataDir).
	WorkingDir string
	// Env holds environment variables to set on the service. Secret keys are
	// stripped automatically before rendering.
	Env map[string]string
}

// Info reports the current OS daemon installation and runtime state.
type Info struct {
	Supported  bool
	Platform   string // "launchd", "systemd", or runtime.GOOS
	Installed  bool
	Loaded     bool
	Running    bool
	PID        int
	Program    string
	Port       int
	DataDir    string
	ConfigPath string
	LogPath    string
}

// Supported reports whether this OS/environment supports the managed daemon.
func Supported() bool { return platformSupported() }

// ManagerName returns the human-facing OS service manager name ("launchd",
// "systemd", or "").
func ManagerName() string {
	switch runtime.GOOS {
	case "darwin":
		return "launchd"
	case "linux":
		return "systemd"
	default:
		return ""
	}
}

// ConfigPath returns the plist or systemd unit path for the current user.
func ConfigPath() string { return platformConfigPath() }

// LogPath returns the daemon log file path for dataDir.
func LogPath(dataDir string) string {
	if dataDir == "" {
		dataDir = DefaultDataDir()
	}
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, "logs", "daemon.log")
}

// DefaultDataDir returns the Alma desktop app's userData directory for the
// current OS (matching sidecar.DataDir / Electron userData).
func DefaultDataDir() string {
	home, _ := os.UserHomeDir()
	return defaultDataDirFor(runtime.GOOS, home, os.Getenv)
}

func defaultDataDirFor(goos, home string, getenv func(string) string) string {
	if d := strings.TrimSpace(getenv("ALMA_DATA_DIR")); d != "" {
		return d
	}
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "astra-app")
	case "windows":
		if a := getenv("APPDATA"); a != "" {
			return filepath.Join(a, "astra-app")
		}
		return filepath.Join(home, "AppData", "Roaming", "astra-app")
	default:
		if x := getenv("XDG_CONFIG_HOME"); x != "" {
			return filepath.Join(x, "astra-app")
		}
		return filepath.Join(home, ".config", "astra-app")
	}
}

// Status inspects the installed service definition and live OS manager state.
func Status() Info { return platformStatus() }

// WriteConfig validates spec, ensures parent and log directories exist, and
// writes the plist or systemd unit file atomically without loading/starting it.
func WriteConfig(spec Spec) (string, error) { return platformWriteConfig(spec) }

// Install writes the service definition and loads/starts the background daemon.
func Install(spec Spec) error { return platformInstall(spec) }

// Uninstall stops, unloads/disables, and removes the background daemon config.
func Uninstall() error { return platformUninstall() }

// Restart restarts an already-installed background daemon cleanly.
func Restart(ctx context.Context) error { return platformRestart(ctx) }

// EnvSliceToMap converts a slice of "KEY=VALUE" strings into a map (later
// entries win).
func EnvSliceToMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			out[k] = v
		}
	}
	return out
}

// IsAppImagePath reports whether p points inside a temporary Linux AppImage
// FUSE mount that vanishes when the GUI exits.
func IsAppImagePath(p string) bool {
	return strings.HasPrefix(p, "/tmp/.mount_")
}

// MergePath joins and deduplicates PATH entries while guaranteeing standard
// system and user binary directories are present for launchd/systemd sessions.
func MergePath(goos, home string, lists ...string) string {
	sep := ":"
	if goos == "windows" {
		sep = ";"
	}
	var all []string
	all = append(all, lists...)
	switch goos {
	case "darwin":
		defaults := []string{
			"/opt/homebrew/bin",
			"/opt/homebrew/sbin",
			"/usr/local/bin",
		}
		if home != "" {
			defaults = append(defaults,
				filepath.Join(home, ".local", "bin"),
				filepath.Join(home, ".bun", "bin"),
				filepath.Join(home, ".cargo", "bin"),
			)
		}
		defaults = append(defaults, "/usr/bin", "/bin", "/usr/sbin", "/sbin")
		all = append(all, strings.Join(defaults, sep))
	case "linux":
		var defaults []string
		if home != "" {
			defaults = append(defaults,
				filepath.Join(home, ".local", "bin"),
				filepath.Join(home, ".bun", "bin"),
				filepath.Join(home, ".cargo", "bin"),
			)
		}
		defaults = append(defaults, "/usr/local/bin", "/usr/bin", "/bin")
		all = append(all, strings.Join(defaults, sep))
	}
	seen := map[string]bool{}
	var out []string
	for _, list := range all {
		for _, entry := range strings.Split(list, sep) {
			entry = strings.TrimSpace(entry)
			if entry == "" || seen[entry] {
				continue
			}
			seen[entry] = true
			out = append(out, entry)
		}
	}
	return strings.Join(out, sep)
}

func normalizeSpec(spec Spec, goos, home string) (Spec, error) {
	spec.Program = strings.TrimSpace(spec.Program)
	if spec.Program == "" {
		return spec, errors.New("daemon: Program path is required")
	}
	if spec.Port <= 0 || spec.Port > 65535 {
		spec.Port = DefaultPort
	}
	if strings.TrimSpace(spec.DataDir) == "" {
		spec.DataDir = defaultDataDirFor(goos, home, os.Getenv)
	}
	if strings.TrimSpace(spec.DataDir) == "" {
		return spec, errors.New("daemon: DataDir is required")
	}
	if strings.TrimSpace(spec.LogPath) == "" {
		spec.LogPath = filepath.Join(spec.DataDir, "logs", "daemon.log")
	}
	spec.WorkingDir = strings.TrimSpace(spec.WorkingDir)
	if spec.WorkingDir == "" {
		if home != "" {
			spec.WorkingDir = home
		} else {
			spec.WorkingDir = spec.DataDir
		}
	}
	spec.Env = SanitizeEnv(spec, goos, home)
	return spec, nil
}

// SanitizeEnv builds the safe, deterministic environment map written into a
// service file. Raw safeStorage encryption keys are always stripped.
func SanitizeEnv(spec Spec, goos, home string) map[string]string {
	out := make(map[string]string, len(spec.Env)+6)
	for k, v := range spec.Env {
		if k == "" || secretEnvKeys[k] {
			continue
		}
		out[k] = v
	}
	port := spec.Port
	if port <= 0 || port > 65535 {
		port = DefaultPort
	}
	out["ALMA_DAEMON"] = "1"
	out["ALMA_PORT"] = strconv.Itoa(port)
	if spec.DataDir != "" {
		out["ALMA_DATA_DIR"] = spec.DataDir
	}
	if out["ALMA_TOOL_APPROVAL"] == "" {
		out["ALMA_TOOL_APPROVAL"] = "ask"
	}
	if home != "" && out["HOME"] == "" {
		out["HOME"] = home
	}
	var pathLists []string
	if nb := out["ALMA_NODE_BIN"]; nb != "" {
		pathLists = append(pathLists, filepath.Dir(nb))
	}
	if cur := out["PATH"]; cur != "" {
		pathLists = append(pathLists, cur)
	}
	out["PATH"] = MergePath(goos, home, pathLists...)
	return out
}

// ProgramArgs builds the full argv for launching alma-server in daemon mode.
func ProgramArgs(spec Spec) []string {
	port := spec.Port
	if port <= 0 || port > 65535 {
		port = DefaultPort
	}
	argv := make([]string, 0, 1+len(spec.Args)+6)
	argv = append(argv, spec.Program)
	argv = append(argv, spec.Args...)
	argv = append(argv, "serve", "--daemon", "--port", strconv.Itoa(port))
	if spec.DataDir != "" {
		argv = append(argv, "--data-dir", spec.DataDir)
	}
	return argv
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// RenderLaunchdPlist renders the macOS LaunchAgent plist XML for spec.
func RenderLaunchdPlist(spec Spec) (string, error) {
	home, _ := os.UserHomeDir()
	if h := spec.Env["HOME"]; h != "" {
		home = h
	}
	norm, err := normalizeSpec(spec, "darwin", home)
	if err != nil {
		return "", err
	}
	argv := ProgramArgs(norm)
	keys := make([]string, 0, len(norm.Env))
	for k := range norm.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	b.WriteString("<plist version=\"1.0\">\n")
	b.WriteString("<dict>\n")
	b.WriteString("\t<key>Label</key>\n")
	b.WriteString("\t<string>" + xmlEscape(LaunchdLabel) + "</string>\n")
	b.WriteString("\t<key>ProgramArguments</key>\n")
	b.WriteString("\t<array>\n")
	for _, a := range argv {
		b.WriteString("\t\t<string>" + xmlEscape(a) + "</string>\n")
	}
	b.WriteString("\t</array>\n")
	b.WriteString("\t<key>EnvironmentVariables</key>\n")
	b.WriteString("\t<dict>\n")
	for _, k := range keys {
		b.WriteString("\t\t<key>" + xmlEscape(k) + "</key>\n")
		b.WriteString("\t\t<string>" + xmlEscape(norm.Env[k]) + "</string>\n")
	}
	b.WriteString("\t</dict>\n")
	b.WriteString("\t<key>WorkingDirectory</key>\n")
	b.WriteString("\t<string>" + xmlEscape(norm.WorkingDir) + "</string>\n")
	b.WriteString("\t<key>RunAtLoad</key>\n")
	b.WriteString("\t<true/>\n")
	b.WriteString("\t<key>KeepAlive</key>\n")
	b.WriteString("\t<dict>\n")
	b.WriteString("\t\t<key>SuccessfulExit</key>\n")
	b.WriteString("\t\t<false/>\n")
	b.WriteString("\t</dict>\n")
	b.WriteString("\t<key>ThrottleInterval</key>\n")
	b.WriteString("\t<integer>3</integer>\n")
	b.WriteString("\t<key>StandardOutPath</key>\n")
	b.WriteString("\t<string>" + xmlEscape(norm.LogPath) + "</string>\n")
	b.WriteString("\t<key>StandardErrorPath</key>\n")
	b.WriteString("\t<string>" + xmlEscape(norm.LogPath) + "</string>\n")
	b.WriteString("</dict>\n")
	b.WriteString("</plist>\n")
	return b.String(), nil
}

// ParseLaunchdPlist extracts Program, Port, DataDir and LogPath from a plist.
func ParseLaunchdPlist(data []byte) (program string, port int, dataDir string, logPath string) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var (
		depth       int
		topKey      string
		inProgArgs  bool
		inEnvDict   bool
		envKey      string
		progArgs    []string
		envMap      = map[string]string{}
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "dict":
				depth++
				if depth == 2 && topKey == "EnvironmentVariables" {
					inEnvDict = true
				}
			case "array":
				if depth == 1 && topKey == "ProgramArguments" {
					inProgArgs = true
				}
			case "key":
				var val string
				if dec.DecodeElement(&val, &t) == nil {
					if depth == 1 {
						topKey = val
					} else if inEnvDict {
						envKey = val
					}
				}
			case "string":
				var val string
				if dec.DecodeElement(&val, &t) == nil {
					switch {
					case inProgArgs:
						progArgs = append(progArgs, val)
					case inEnvDict && envKey != "":
						envMap[envKey] = val
						envKey = ""
					case depth == 1 && topKey == "StandardOutPath":
						logPath = val
					}
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "dict":
				if depth == 2 {
					inEnvDict = false
					envKey = ""
				}
				depth--
			case "array":
				inProgArgs = false
			}
		}
	}
	if len(progArgs) > 0 {
		program = progArgs[0]
		for i := 1; i < len(progArgs); i++ {
			switch progArgs[i] {
			case "--port", "-p":
				if i+1 < len(progArgs) {
					if p, err := strconv.Atoi(progArgs[i+1]); err == nil && p > 0 {
						port = p
					}
				}
			case "--data-dir":
				if i+1 < len(progArgs) {
					dataDir = progArgs[i+1]
				}
			}
		}
	}
	if port == 0 && envMap["ALMA_PORT"] != "" {
		port, _ = strconv.Atoi(envMap["ALMA_PORT"])
	}
	if dataDir == "" {
		dataDir = envMap["ALMA_DATA_DIR"]
	}
	return program, port, dataDir, logPath
}

// systemdEscapeSpecifiers escapes '%' specifiers for systemd directives that
// take a raw unquoted path (WorkingDirectory=, StandardOutput=append:...,
// StandardError=append:...). Systemd does NOT strip quotes or unescape C-style
// escapes on those directives; wrapping them in quotes makes systemd reject
// the path as non-absolute.
func systemdEscapeSpecifiers(s string) string {
	return strings.ReplaceAll(s, "%", "%%")
}

// systemdQuote quotes an argument for systemd ExecStart / Environment values.
// When escapeDollar is true (ExecStart= arguments after argv[0]), '$' is
// doubled to '$$' so systemd does not perform environment variable expansion.
func systemdQuote(s string, escapeDollar bool) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '%':
			b.WriteString(`%%`)
		case '$':
			if escapeDollar {
				b.WriteString(`$$`)
			} else {
				b.WriteByte('$')
			}
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// RenderSystemdUnit renders the Linux systemd --user unit file for spec.
func RenderSystemdUnit(spec Spec) (string, error) {
	home, _ := os.UserHomeDir()
	if h := spec.Env["HOME"]; h != "" {
		home = h
	}
	norm, err := normalizeSpec(spec, "linux", home)
	if err != nil {
		return "", err
	}
	argv := ProgramArgs(norm)
	quotedArgs := make([]string, len(argv))
	for i, a := range argv {
		quotedArgs[i] = systemdQuote(a, i > 0)
	}
	keys := make([]string, 0, len(norm.Env))
	for k := range norm.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=Alma Background Server\n")
	b.WriteString("After=network-online.target\n\n")
	b.WriteString("[Service]\n")
	b.WriteString("Type=simple\n")
	b.WriteString("WorkingDirectory=" + systemdEscapeSpecifiers(norm.WorkingDir) + "\n")
	b.WriteString("ExecStart=" + strings.Join(quotedArgs, " ") + "\n")
	for _, k := range keys {
		b.WriteString("Environment=" + systemdQuote(k+"="+norm.Env[k], false) + "\n")
	}
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=3\n")
	b.WriteString("StandardOutput=append:" + systemdEscapeSpecifiers(norm.LogPath) + "\n")
	b.WriteString("StandardError=append:" + systemdEscapeSpecifiers(norm.LogPath) + "\n\n")
	b.WriteString("[Install]\n")
	b.WriteString("WantedBy=default.target\n")
	return b.String(), nil
}

// ParseSystemdUnit extracts Program, Port, DataDir and LogPath from a systemd unit file.
func ParseSystemdUnit(text string) (program string, port int, dataDir string, logPath string) {
	envMap := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if v, ok := strings.CutPrefix(line, "ExecStart="); ok {
			args := splitSystemdArgs(v)
			if len(args) > 0 {
				program = args[0]
				for i := 1; i < len(args); i++ {
					switch args[i] {
					case "--port", "-p":
						if i+1 < len(args) {
							if p, err := strconv.Atoi(args[i+1]); err == nil && p > 0 {
								port = p
							}
						}
					case "--data-dir":
						if i+1 < len(args) {
							dataDir = strings.ReplaceAll(args[i+1], "$$", "$")
						}
					}
				}
			}
		} else if v, ok := strings.CutPrefix(line, "Environment="); ok {
			parts := splitSystemdArgs(v)
			for _, p := range parts {
				if k, val, ok := strings.Cut(p, "="); ok {
					envMap[k] = val
				}
			}
		} else if v, ok := strings.CutPrefix(line, "StandardOutput="); ok {
			v = strings.TrimPrefix(v, "append:")
			v = strings.TrimPrefix(v, "file:")
			logPath = strings.ReplaceAll(v, "%%", "%")
		}
	}
	if port == 0 && envMap["ALMA_PORT"] != "" {
		port, _ = strconv.Atoi(envMap["ALMA_PORT"])
	}
	if dataDir == "" {
		dataDir = envMap["ALMA_DATA_DIR"]
	}
	return program, port, dataDir, logPath
}

func splitSystemdArgs(s string) []string {
	var args []string
	var cur strings.Builder
	inQuote := false
	inToken := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inQuote {
			if c == '\\' && i+1 < len(s) {
				i++
				switch s[i] {
				case 'n':
					cur.WriteByte('\n')
				case 'r':
					cur.WriteByte('\r')
				default:
					cur.WriteByte(s[i])
				}
				continue
			}
			if c == '%' && i+1 < len(s) && s[i+1] == '%' {
				cur.WriteByte('%')
				i++
				continue
			}
			if c == '"' {
				inQuote = false
				continue
			}
			cur.WriteByte(c)
			continue
		}
		switch c {
		case ' ', '\t':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		case '"':
			inQuote = true
			inToken = true
		default:
			if c == '%' && i+1 < len(s) && s[i+1] == '%' {
				cur.WriteByte('%')
				i++
				inToken = true
				continue
			}
			cur.WriteByte(c)
			inToken = true
		}
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

// writeFileAtomic writes content to path via temp file + rename.
func writeFileAtomic(path string, content []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	if err := os.WriteFile(tmp, content, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// parseLaunchctlPrint parses `launchctl print gui/<uid>/me.cyberkiller1999.astra.desk.server` output.
func parseLaunchctlPrint(out string) (loaded, running bool, pid int) {
	if strings.TrimSpace(out) == "" {
		return false, false, 0
	}
	loaded = true
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "state = "); ok {
			if strings.TrimSpace(v) == "running" {
				running = true
			}
		} else if v, ok := strings.CutPrefix(line, "pid = "); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
				pid = n
			}
		}
	}
	if pid > 0 && !running && strings.Contains(out, "state = running") {
		running = true
	}
	return loaded, running, pid
}

// parseSystemctlShow parses `systemctl --user show --property=ActiveState,SubState,MainPID,LoadState` output.
func parseSystemctlShow(out string) (loaded, running bool, pid int) {
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "LoadState":
			if v == "loaded" {
				loaded = true
			}
		case "ActiveState":
			if v == "active" {
				running = true
			}
		case "MainPID":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				pid = n
			}
		}
	}
	return loaded, running, pid
}
