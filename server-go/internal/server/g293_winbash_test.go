package server

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/schema"
	"github.com/yetone/alma/server-go/internal/store"
)

// G293: process.env as a Windows Node child reads it.
func TestG293NodeProcessEnvWin(t *testing.T) {
	s := &Server{nodeScript: filepath.Join(t.TempDir(), "server.mjs"), nodeEnv: []string{
		"Path=a", "ALMA_VERSION=1.2.3", "alma_go_mcp_url=u", "ALMA_HEADLESS=0", "PATH=b", "alma_stdin_watchdog=0",
	}}
	e, ok := s.nodeProcessEnvWin()
	if !ok {
		t.Fatal("not ok")
	}
	got := map[string]string{}
	for _, k := range e.keys {
		got[k] = e.m[k]
	}
	want := map[string]string{"ALMA_VERSION": "1.2.3", "ALMA_HEADLESS": "1", "PATH": "b"}
	if len(got) != len(want) {
		t.Fatalf("env %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("env %v, want %v", got, want)
		}
	}
	if getFold(e, "path") != "b" || envKeyFold(e, "nope") != "" {
		t.Fatal("fold lookups")
	}
}

func TestG293WinTmpdirAndWrapper(t *testing.T) {
	env := func(kv ...string) *orderedEnv {
		e := &orderedEnv{m: map[string]string{}}
		for i := 0; i < len(kv); i += 2 {
			e.set(kv[i], kv[i+1])
		}
		return e
	}
	for _, c := range []struct {
		e    *orderedEnv
		want string
	}{
		{env("Temp", `C:\T\`, "TMP", `D:\x`), `C:\T`},
		{env("TMP", `C:\`), `C:\`},
		{env("SystemRoot", `C:\Windows`), `C:\Windows\temp`},
		{env("windir", `E:\W`), `E:\W\temp`},
	} {
		if got := winTmpdir(c.e); got != c.want {
			t.Errorf("winTmpdir = %q, want %q", got, c.want)
		}
	}
	got := runningCliWrapperCmd(`C:\a%b\node.exe`, `C:\src\alma`, true)
	want := "@echo off\r\nsetlocal\r\nset \"ELECTRON_RUN_AS_NODE=1\"\r\n\"C:\\a%%b\\node.exe\" \"C:\\src\\alma\" %*\r\n"
	if got != want {
		t.Errorf("cmd wrapper %q", got)
	}
}

// The whole block on Windows, from fake installs in a temp dir (empty
// files: nothing here is ever run).
func TestG293WinBashBlock(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the win32 block")
	}
	t.Setenv("ALMA_NODE_WIN_BASH", "")
	t.Setenv("ALMA_NODE_GEN_BASH", "")
	root := t.TempDir()
	dbPath := filepath.Join(root, "chat_threads.db")
	if _, err := schema.Migrate(context.Background(), dbPath); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	ctx := context.Background()

	app := filepath.Join(root, "app")
	script := filepath.Join(app, "server", "server.mjs")
	touch(t, script)
	res := filepath.Join(app, "resources")
	touch(t, filepath.Join(res, "cli", "alma"))
	touch(t, filepath.Join(res, "bun", "bun.exe"))
	touch(t, filepath.Join(res, "rtk", "rtk.exe"))
	gitCmd := filepath.Join(root, "Git", "cmd")
	touch(t, filepath.Join(gitCmd, "git.exe"))
	bash := filepath.Join(root, "Git", "bin", "bash.exe")
	touch(t, bash)
	home := filepath.Join(root, "home")
	data := filepath.Join(root, "data")
	local := filepath.Join(root, "local")
	roaming := filepath.Join(root, "roaming")
	s := &Server{nodeScript: script, nodeBin: "node", nodeEnv: []string{
		"Path=" + gitCmd + `;C:\Windows`, "UserProfile=" + home, "ALMA_USER_DATA_DIR=" + data, "LOCALAPPDATA=" + local,
		"AppData=" + roaming, "API_SERVER_PORT=24001", "ALMA_VERSION=1.2.3", "ALMA_GO_MCP_URL=u",
	}}

	b, why := s.goBashBlock(ctx, db, "t1")
	if b == nil {
		t.Fatalf("no block: %s", why)
	}
	scratch := filepath.Join(data, "scratch")
	cli := filepath.Join(scratch, "cli-"+strconv.Itoa(os.Getpid()))
	if b.Shell != bash || strings.Join(b.ShellArgs, " ") != "-l -c" || b.ScratchDir != scratch || b.CliDir != cli {
		t.Fatalf("block %+v", b)
	}
	for name, want := range map[string]string{
		"alma":     "#!/bin/sh\nexec '" + filepath.Join(res, "bun", "bun.exe") + "' '" + filepath.Join(res, "cli", "alma") + "' \"$@\"\n",
		"alma.cmd": "@echo off\r\nsetlocal\r\n\"" + filepath.Join(res, "bun", "bun.exe") + "\" \"" + filepath.Join(res, "cli", "alma") + "\" %*\r\n",
	} {
		got, err := os.ReadFile(filepath.Join(cli, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q %v", name, got, err)
		}
	}
	wantPath := strings.Join([]string{cli, filepath.Join(local, "Alma", "bin"), filepath.Join(root, "bin"), gitCmd, `C:\Windows`}, ";")
	if b.Env["PATH"] != wantPath || b.Env["Path"] != gitCmd+`;C:\Windows` {
		t.Fatalf("PATH %q, Path %q", b.Env["PATH"], b.Env["Path"])
	}
	for k, v := range map[string]string{"TEMP": scratch, "TMP": scratch, "TMPDIR": scratch, "ALMA_API_URL": "http://localhost:24001",
		"CI": "1", "DEBIAN_FRONTEND": "noninteractive", "ALMA_HEADLESS": "1"} {
		if b.Env[k] != v {
			t.Fatalf("env %s = %q", k, b.Env[k])
		}
	}
	if _, ok := b.Env["ALMA_GO_MCP_URL"]; ok {
		t.Fatal("a deleted variable")
	}
	rtk := filepath.Join(res, "rtk", "rtk.exe")
	if b.Rtk == nil || b.Rtk.Binary != rtk || b.Rtk.Prefix != "'"+strings.ReplaceAll(rtk, `\`, "/")+"' " ||
		b.Rtk.DBPath != filepath.Join(roaming, "alma", "rtk-tracking.db") {
		t.Fatalf("rtk %+v", b.Rtk)
	}

	// G300: PowerShell gets the block too (pwsh.exe where this machine has
	// it, else the bare powershell.exe; neither is run here).
	t.Setenv("ALMA_NODE_WIN_PWSH", "")
	if _, err := db.Exec(`INSERT INTO app_settings (id, settings_data, created_at, updated_at) VALUES ('default', ?, 'x', 'x')`,
		`{"general":{"windowsShell":"powershell"}}`); err != nil {
		t.Fatal(err)
	}
	b, why = s.goBashBlock(ctx, db, "t1")
	if b == nil || b.ShellType != "powershell" || strings.Join(b.ShellArgs, " ") != "-Command" ||
		(b.Shell != "powershell.exe" && !strings.HasSuffix(b.Shell, `\pwsh.exe`)) || b.CliDir != cli {
		t.Fatalf("powershell: %+v %q", b, why)
	}
	if b.Rtk == nil || b.Rtk.Prefix != "& '"+rtk+"' " || !b.Rtk.PowerShell || b.Rtk.Binary != "" {
		t.Fatalf("powershell rtk %+v", b.Rtk)
	}
	t.Setenv("ALMA_NODE_WIN_PWSH", "1")
	if b, why := s.goBashBlock(ctx, db, "t1"); b != nil || !strings.Contains(why, "ALMA_NODE_WIN_PWSH") {
		t.Fatalf("pwsh kill switch: %+v %q", b, why)
	}
	t.Setenv("ALMA_NODE_WIN_PWSH", "")
	if _, err := db.Exec(`UPDATE app_settings SET settings_data = ?`, `{"advanced":{"rtkEnabled":false}}`); err != nil {
		t.Fatal(err)
	}
	if b, _ := s.goBashBlock(ctx, db, "t1"); b == nil || b.Rtk != nil {
		t.Fatalf("rtk off: %+v", b)
	}
	// G332: stored secrets go into the block (a made-up key and value).
	s.nodeEnv = append(s.nodeEnv, "ALMA_SAFE_STORAGE_KEY=AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA=")
	if _, err := db.Exec(`INSERT INTO secrets (name, encrypted_value, note, env, created_at, updated_at) VALUES ('GH_TOKEN', 'plain:bWFkZS11cC12YWx1ZQ==', NULL, 1, 'c', 'u')`); err != nil {
		t.Fatal(err)
	}
	if b, why := s.goBashBlock(ctx, db, "t1"); b == nil || len(b.Secrets) != 1 || b.Secrets[0] != (nodebridge.TurnSecret{Name: "GH_TOKEN", Value: "made-up-value", Env: true}) {
		t.Fatalf("secrets: %+v %q", b, why)
	}
	t.Setenv("ALMA_NODE_WIN_BASH", "1")
	if b, why := s.goBashBlock(ctx, db, "t1"); b != nil || !strings.Contains(why, "ALMA_NODE_WIN_BASH") {
		t.Fatalf("kill switch: %+v %q", b, why)
	}
}
