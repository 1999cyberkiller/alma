package server

// G293: a Node-less turn's Bash block on Windows. goNativeBashConfig
// (electron/server.ts) gives one there when getShellInfo() is Git Bash
// (PowerShell keeps Bash on Node's tool shell); Go's runner
// (turns/native_bash_windows.go) already runs it. Built here are the
// win32 halves of what the block holds: process.env read as Windows reads
// it (names case-insensitive), the paths of the entry script, the running
// CLI's wrappers (alma and alma.cmd), getEnhancedEnv (';', the
// %LOCALAPPDATA%\Alma\bin dir, no dev-tool dirs), almaScratchDir with
// os.tmpdir()'s win32 fallback, and rtkNativeConfig (rtk.exe, %APPDATA%).
//
// Kill switch: ALMA_NODE_WIN_BASH=1 (Windows Bash is on Node's tool shell
// again).
//
// G300: a PowerShell tool shell gets the block too (ShellType
// "powershell": the CLI dir bound with $env:PATH, RTK's `& '...' `
// prefix with no rewrite). Kill switch: ALMA_NODE_WIN_PWSH=1.

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/winshell"
)

// winBashInGo: Windows turns get Go's Bash block.
func winBashInGo() bool { return os.Getenv("ALMA_NODE_WIN_BASH") != "1" }

// envKeyFold is the key of e that names k on Windows (names compare
// case-insensitively), "" when none does.
func envKeyFold(e *orderedEnv, k string) string {
	if _, ok := e.m[k]; ok {
		return k
	}
	for _, x := range e.keys {
		if strings.EqualFold(x, k) {
			return x
		}
	}
	return ""
}

func getFold(e *orderedEnv, k string) string {
	if x := envKeyFold(e, k); x != "" {
		return e.m[x]
	}
	return ""
}

// setFold is process.env[k] = v on Windows: an existing variable keeps its
// name.
func setFold(e *orderedEnv, k, v string) {
	if x := envKeyFold(e, k); x != "" {
		k = x
	}
	e.set(k, v)
}

func delFold(e *orderedEnv, k string) {
	if x := envKeyFold(e, k); x != "" {
		e.del(x)
	}
}

// nodeScriptDirsWin are the entry's __dirname and process.resourcesPath on
// Windows (locateResources). The installed app has no links on the way to
// its script, where realpath leaves a path as spelled; EvalSymlinks would
// respell it (case, short names), so it is not applied.
func (s *Server) nodeScriptDirsWin(e *orderedEnv) (dirname, resources string, ok bool) {
	if s.nodeScript == "" {
		return "", "", false
	}
	script, err := filepath.Abs(s.nodeScript)
	if err != nil {
		return "", "", false
	}
	dirname = filepath.Dir(script)
	res := getFold(e, "ALMA_RESOURCES_PATH")
	if res == "" {
		res = filepath.Join(dirname, "..", "resources")
	}
	if _, err := os.Stat(res); err == nil {
		resources = res
	}
	return dirname, resources, true
}

// nodeProcessEnvWin is nodeProcessEnv on Windows: the variables Go starts
// the child with (CreateProcess's block: the last of a name, compared
// case-insensitively, in its place), then server-entry.ts's and
// server.ts's changes, each on the variable of that name in any case.
func (s *Server) nodeProcessEnvWin() (*orderedEnv, bool) {
	all := append(append([]string(nil), s.nodeEnv...), "ALMA_STDIN_WATCHDOG=1")
	last := map[string]int{}
	for i, kv := range all {
		k, _, _ := strings.Cut(kv, "=")
		last[strings.ToUpper(k)] = i
	}
	e := &orderedEnv{m: map[string]string{}}
	for i, kv := range all {
		k, v, _ := strings.Cut(kv, "=")
		if k != "" && last[strings.ToUpper(k)] == i {
			e.keys = append(e.keys, k)
			e.m[k] = v
		}
	}
	setFold(e, "ALMA_HEADLESS", "1")
	if getFold(e, "ALMA_STDIN_WATCHDOG") == "1" {
		delFold(e, "ALMA_STDIN_WATCHDOG")
	}
	if getFold(e, "ALMA_VERSION") == "" {
		v := bundleVersion(s.nodeScript)
		if v == "" {
			return nil, false
		}
		setFold(e, "ALMA_VERSION", v)
	}
	if getFold(e, "ALMA_WEB_DIR") == "" {
		_, res, ok := s.nodeScriptDirsWin(e)
		if !ok {
			return nil, false
		}
		if res != "" {
			if _, err := os.Stat(filepath.Join(res, "web", "index.html")); err == nil {
				setFold(e, "ALMA_WEB_DIR", filepath.Join(res, "web"))
			}
		}
	}
	for _, k := range nodeDeletedEnv {
		delFold(e, k)
	}
	for _, k := range []string{"ALMA_SERVER_VERSIONS", "ALMA_SERVER_HOME", "ALMA_SAFE_STORAGE_KEY", "ALMA_SAFE_STORAGE_ELECTRON_KEY",
		"ALMA_SAFE_STORAGE_ELECTRON_CBC_KEY", "ALMA_DAEMON", "ALMA_KEYCHAIN_SERVICE"} {
		delFold(e, k)
	}
	return e, true
}

// winTmpdir is os.tmpdir() on win32.
func winTmpdir(e *orderedEnv) string {
	p := getFold(e, "TEMP")
	if p == "" {
		p = getFold(e, "TMP")
	}
	if p == "" {
		root := getFold(e, "SystemRoot")
		if root == "" {
			root = getFold(e, "windir")
		}
		p = root + `\temp`
	}
	if len(p) > 1 && p[len(p)-1] == '\\' && p[len(p)-2] != ':' {
		p = p[:len(p)-1]
	}
	return p
}

// bashScratchDirWin is almaScratchDir() on win32.
func bashScratchDirWin(e *orderedEnv, home string) string {
	base := getFold(e, "ALMA_USER_DATA_DIR")
	if base == "" {
		base = filepath.Join(home, ".config", "astra-app")
	}
	dir := filepath.Join(base, "scratch")
	if os.MkdirAll(dir, 0o777) == nil {
		return dir
	}
	return winTmpdir(e)
}

// bashEnhancedEnvWin is { ...getEnhancedEnv(), CI: '1', DEBIAN_FRONTEND:
// 'noninteractive' } on win32: process.env's own names, with PATH, TMPDIR,
// TMP and TEMP set under those names (a Path stays beside the PATH).
func bashEnhancedEnvWin(e *orderedEnv, home, cliDir, dirname, scratch string) map[string]string {
	envPath := getFold(e, "PATH")
	have := strings.Split(envPath, ";")
	local := getFold(e, "LOCALAPPDATA")
	if local == "" {
		local = filepath.Join(home, "AppData", "Local")
	}
	var add []string
	if cliDir != "" {
		add = append(add, cliDir)
	}
	add = append(add, filepath.Join(local, "Astra", "bin"), filepath.Join(dirname, "..", "..", "bin"))
	var dirs []string
	for _, d := range add {
		if !containsStr(have, d) {
			dirs = append(dirs, d)
		}
	}
	enhanced := envPath
	if len(dirs) > 0 {
		enhanced = strings.Join(dirs, ";") + ";" + envPath
	}
	sweepScratchOnce(scratch)
	out := make(map[string]string, len(e.keys)+8)
	for _, k := range e.keys {
		out[k] = e.m[k]
	}
	out["PATH"] = enhanced
	out["TMPDIR"], out["TMP"], out["TEMP"] = scratch, scratch, scratch
	if p := getFold(e, "API_SERVER_PORT"); p != "" {
		out["ALMA_API_URL"] = "http://localhost:" + p
	}
	out["CI"] = "1"
	out["DEBIAN_FRONTEND"] = "noninteractive"
	return out
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// rtkBinaryDirWin is getRtkBinaryDir() on win32: resources\rtk, the dev
// vendor\rtk\win32-<arch>, then ~\.cargo\bin, each holding rtk.exe.
func rtkBinaryDirWin(home, resources, dirname string) string {
	const bin = "rtk.exe"
	if resources != "" {
		if d := filepath.Join(resources, "rtk"); fileExists(filepath.Join(d, bin)) {
			return d
		}
	}
	arch := runtime.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	if d := filepath.Join(dirname, "..", "..", "vendor", "rtk", "win32-"+arch); fileExists(filepath.Join(d, bin)) {
		return d
	}
	if d := filepath.Join(home, ".cargo", "bin"); fileExists(filepath.Join(d, bin)) {
		return d
	}
	return ""
}

// bashRtkWin is rtkNativeConfig() for a local workspace: under Git Bash the
// binary's path in forward slashes, quoted, as the prefix; under PowerShell
// getRtkInvocationPrefix's call operator, and no rewrite.
func bashRtkWin(ctx context.Context, db *sql.DB, e *orderedEnv, home, resources, dirname string, pwsh bool) *nodebridge.TurnNativeRtk {
	if !rtkEnabledSetting(ctx, db) {
		return nil
	}
	dir := rtkBinaryDirWin(home, resources, dirname)
	if dir == "" {
		return nil
	}
	bin := filepath.Join(dir, "rtk.exe")
	appData := getFold(e, "APPDATA")
	if appData == "" {
		appData = filepath.Join(home, "AppData", "Roaming")
	}
	if pwsh {
		return &nodebridge.TurnNativeRtk{
			Prefix:     "& '" + strings.ReplaceAll(bin, "'", "''") + "' ",
			DBPath:     filepath.Join(appData, "astra-app", "rtk-tracking.db"),
			PowerShell: true,
		}
	}
	return &nodebridge.TurnNativeRtk{
		Prefix: shellQuoteSingle(strings.ReplaceAll(bin, `\`, "/")) + " ",
		DBPath: filepath.Join(appData, "astra-app", "rtk-tracking.db"),
		Binary: bin,
	}
}

// goBashBlockWin is goNativeBashConfig(threadID).bash on win32, after the
// checks every platform makes (goBashBlock).
func (s *Server) goBashBlockWin(ctx context.Context, db *sql.DB, threadID string) (*nodebridge.TurnNativeBash, string) {
	pref, ok := winShellPref(ctx, db)
	if !ok {
		return nil, "the shell on Windows: settings unreadable"
	}
	e, ok := s.nodeProcessEnvWin()
	if !ok {
		return nil, "Node's process.env is unknown"
	}
	sh := winshell.Resolve(pref, func(k string) string { return getFold(e, k) }, winshell.FileExists)
	pwsh := sh.Type == "powershell"
	if pwsh && os.Getenv("ALMA_NODE_WIN_PWSH") == "1" {
		return nil, "PowerShell (ALMA_NODE_WIN_PWSH)"
	}
	if !pwsh && sh.Type != "bash" {
		return nil, "shell " + sh.Type
	}
	dirname, resources, ok := s.nodeScriptDirsWin(e)
	if !ok {
		return nil, "Node's paths are unknown"
	}
	home := getFold(e, "USERPROFILE")
	if home == "" {
		var err error
		if home, err = os.UserHomeDir(); err != nil {
			return nil, "no home dir"
		}
	}
	scratch := bashScratchDirWin(e, home)
	cliDir := s.bashCliDir(resources, dirname, scratch)
	return &nodebridge.TurnNativeBash{
		Shell:      sh.Path,
		ShellArgs:  sh.Args,
		CliDir:     cliDir,
		Env:        bashEnhancedEnvWin(e, home, cliDir, dirname, scratch),
		ScratchDir: scratch,
		Rtk:        bashRtkWin(ctx, db, e, home, resources, dirname, pwsh),
		ChatID:     bashChatID(ctx, db, threadID),
		ShellType:  sh.Type,
	}, ""
}
