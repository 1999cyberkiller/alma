package acpsession

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func TestClaudeVersions(t *testing.T) {
	if ParseClaudeVersion("2.1.318 (Claude Code)\n") != "2.1.318" || ParseClaudeVersion("garbage") != "" || ParseClaudeVersion("") != "" {
		t.Fatal("parse")
	}
	for _, c := range []struct {
		a, b string
		want int
	}{{"2.1.318", "2.1.197", 1}, {"2.1.97", "2.1.197", -1}, {"2.10.0", "2.9.999", 1}, {"2.1.197", "2.1.197", 0}, {"3.0.0", "2.99.99", 1}} {
		if CompareClaudeVersions(c.a, c.b) != c.want {
			t.Fatal(c)
		}
	}
	const b = "2.1.197"
	cli := func(v string) *ClaudeCliProbe { return &ClaudeCliProbe{"/u/claude", v} }
	for _, c := range []struct {
		over string
		cli  *ClaudeCliProbe
		want ClaudeExecutableDecision
	}{
		{"", cli("2.1.318"), ClaudeExecutableDecision{"/u/claude", "cli-newer"}},
		{"", cli("2.1.197"), ClaudeExecutableDecision{"/u/claude", "cli-same"}},
		{"", cli("2.1.100"), ClaudeExecutableDecision{Reason: "cli-older"}},
		{"", nil, ClaudeExecutableDecision{Reason: "no-cli"}},
		{"", cli(""), ClaudeExecutableDecision{Reason: "cli-version-unknown"}},
		{"/mine/claude", cli("9.9.9"), ClaudeExecutableDecision{Reason: "user-override"}},
	} {
		if got := DecideClaudeCodeExecutable(c.over, c.cli, b); got != c.want {
			t.Fatal(c, got)
		}
	}
}

func TestClaudeAdapterLaunch(t *testing.T) {
	for _, c := range []struct {
		cmd  string
		args []string
		want *ClaudeAdapterLaunchKind
	}{
		{"/usr/local/bin/acp-extension-claude", nil, &ClaudeAdapterLaunchKind{"local", "/usr/local/bin/acp-extension-claude"}},
		{"cmd.exe", []string{"/d", "/s", "/c", `C:\Users\me\AppData\Roaming\npm\acp-extension-claude.cmd`}, &ClaudeAdapterLaunchKind{"local", `C:\Users\me\AppData\Roaming\npm\acp-extension-claude.cmd`}},
		{"npx", []string{"-y", "acp-extension-claude"}, &ClaudeAdapterLaunchKind{Kind: "npx"}},
		{"cmd.exe", []string{"/d", "/s", "/c", "npx.cmd", "-y", "acp-extension-claude@0.54.3"}, &ClaudeAdapterLaunchKind{Kind: "npx"}},
		{"/usr/local/bin/codex-acp", nil, nil},
		{"npx", []string{"-y", "@zed-industries/codex-acp"}, nil},
		{"npx", []string{"-y", "agy-acp"}, nil},
	} {
		if got := ClaudeAdapterLaunch(c.cmd, c.args); !reflect.DeepEqual(got, c.want) {
			t.Fatal(c, got)
		}
	}
}

func TestNpmCmdShimTarget(t *testing.T) {
	shim := `C:\Users\me\AppData\Roaming\npm\claude.cmd`
	native := "@ECHO off\r\nGOTO start\r\n:find_dp0\r\nSET dp0=%~dp0\r\nEXIT /b\r\n:start\r\nSETLOCAL\r\nCALL :find_dp0\r\n\"%dp0%\\node_modules\\@anthropic-ai\\claude-code\\bin\\claude.exe\"   %*\r\n"
	if got := NpmCmdShimTarget(shim, native); got != filepath.Join(filepath.Dir(shim), `node_modules\@anthropic-ai\claude-code\bin\claude.exe`) {
		t.Fatal(got)
	}
	js := "@IF EXIST \"%~dp0\\node.exe\" (\r\n  \"%~dp0\\node.exe\"  \"%~dp0\\node_modules\\@anthropic-ai\\claude-code\\cli.js\" %*\r\n) ELSE (\r\n  node  \"%~dp0\\node_modules\\@anthropic-ai\\claude-code\\cli.js\" %*\r\n)"
	if got := NpmCmdShimTarget(shim, js); got != filepath.Join(filepath.Dir(shim), `node_modules\@anthropic-ai\claude-code\cli.js`) {
		t.Fatal(got)
	}
	if NpmCmdShimTarget(shim, "@echo off\r\necho hi") != "" {
		t.Fatal("no target")
	}
}

func writeAdapter(t *testing.T, root, ccVersion string) string {
	t.Helper()
	pkg := filepath.Join(root, "node_modules", "acp-extension-claude")
	j := func(v any) []byte { b, _ := json.Marshal(v); return b }
	writeExe(t, filepath.Join(pkg, "package.json"), j(map[string]any{"name": "acp-extension-claude", "version": "0.54.3"}))
	writeExe(t, filepath.Join(pkg, "dist", "index.js"), []byte("#!/usr/bin/env node\n"))
	writeExe(t, filepath.Join(root, "node_modules", "@anthropic-ai", "claude-agent-sdk", "package.json"), j(map[string]any{"name": "@anthropic-ai/claude-agent-sdk", "claudeCodeVersion": ccVersion}))
	return pkg
}

func writeClaude(t *testing.T, dir, version string) string {
	t.Helper()
	name := "claude"
	if runtime.GOOS == "windows" {
		name = "claude.exe"
	}
	f := filepath.Join(dir, name)
	writeExe(t, f, []byte("#!/bin/sh\necho \""+version+" (Claude Code)\"\n"))
	return f
}

func TestClaudeExecutableOnDisk(t *testing.T) {
	tmp := t.TempDir()
	bin, npxCache := filepath.Join(tmp, "bin"), filepath.Join(tmp, "npm-cache")
	env := map[string]string{}
	h := fakeHost(t, env)
	ClearClaudeVersionCache()
	t.Cleanup(ClearClaudeVersionCache)
	quiet := func(string, ...any) {}

	pkg := writeAdapter(t, filepath.Join(tmp, "global"), "2.1.250")
	if runtime.GOOS == "windows" {
		if v, _ := h.BundledClaudeCodeVersion(ClaudeAdapterLaunchKind{"local", filepath.Join(tmp, "global", "acp-extension-claude.cmd")}, ""); v != "2.1.250" {
			t.Fatal(v)
		}
	} else {
		os.MkdirAll(bin, 0o755)
		link := filepath.Join(bin, "acp-extension-claude")
		if err := os.Symlink(filepath.Join(pkg, "dist", "index.js"), link); err != nil {
			t.Fatal(err)
		}
		// The link resolves to its real path (macOS: /var is /private/var).
		want, _ := filepath.EvalSymlinks(pkg)
		if v, src := h.BundledClaudeCodeVersion(ClaudeAdapterLaunchKind{"local", link}, ""); v != "2.1.250" || src != want {
			t.Fatal(v, src)
		}
	}
	writeAdapter(t, filepath.Join(npxCache, "_npx", "aaa"), "2.1.197")
	writeAdapter(t, filepath.Join(npxCache, "_npx", "bbb"), "2.1.260")
	if v, _ := h.BundledClaudeCodeVersion(ClaudeAdapterLaunchKind{Kind: "npx"}, npxCache); v != "2.1.260" {
		t.Fatal(v)
	}
	if v, src := h.BundledClaudeCodeVersion(ClaudeAdapterLaunchKind{Kind: "npx"}, filepath.Join(tmp, "empty")); v != FallbackBundledClaudeCodeVersion || src != "fallback" {
		t.Fatal(v, src)
	}

	cli := writeClaude(t, bin, "ignored")
	if got := h.FindUserClaudeCli(bin); got != cli {
		t.Fatal(got)
	}
	probe := func(v string) func(string, string) string { return func(string, string) string { return v } }
	npx := []string{"-y", "acp-extension-claude"}
	o := func(p string, pr func(string, string) string) ClaudeExecutableOptions {
		return ClaudeExecutableOptions{PathValue: &p, NpxCacheDir: npxCache, ProbeVersion: pr, Log: quiet}
	}
	if got := h.ClaudeCodeExecutableOverrides("npx", npx, o(bin, probe("2.1.318"))); !reflect.DeepEqual(got, map[string]string{"CLAUDE_CODE_EXECUTABLE": cli}) {
		t.Fatal(got)
	}
	if got := h.ClaudeCodeExecutableOverrides("npx", npx, o(bin, probe("2.1.100"))); len(got) != 0 {
		t.Fatal(got)
	}
	if got := h.ClaudeCodeExecutableOverrides("npx", npx, o(filepath.Join(tmp, "nothing"), nil)); len(got) != 0 {
		t.Fatal(got)
	}
	withEnv := o(bin, probe("9.9.9"))
	withEnv.Env = map[string]string{"CLAUDE_CODE_EXECUTABLE": "/mine"}
	if got := h.ClaudeCodeExecutableOverrides("npx", npx, withEnv); len(got) != 0 {
		t.Fatal(got)
	}
	env["CLAUDE_CODE_EXECUTABLE"] = "/mine"
	if got := h.ClaudeCodeExecutableOverrides("npx", npx, o(bin, probe("9.9.9"))); len(got) != 0 {
		t.Fatal(got)
	}
	delete(env, "CLAUDE_CODE_EXECUTABLE")
	if got := h.ClaudeCodeExecutableOverrides("/usr/local/bin/codex-acp", nil, o(bin, probe("9.9.9"))); len(got) != 0 {
		t.Fatal(got)
	}

	// Alma's own copy (~/.astra-app) is never taken for the user's CLI.
	own := filepath.Join(h.Home, ".astra-app", "bin")
	writeClaude(t, own, "9.9.9")
	if got := h.FindUserClaudeCli(own + h.delim() + bin); got != cli {
		t.Fatal(got)
	}
	if runtime.GOOS == "windows" {
		return
	}
	// A non-executable file isn't a CLI.
	noexec := filepath.Join(tmp, "noexec")
	writeExe(t, filepath.Join(noexec, "claude"), []byte("x"))
	os.Chmod(filepath.Join(noexec, "claude"), 0o644)
	if got := h.FindUserClaudeCli(noexec); got != "" {
		t.Fatal(got)
	}

	// A real `claude --version`, cached per path + mtime.
	real := writeClaude(t, filepath.Join(tmp, "realbin"), "2.1.318")
	rp := filepath.Dir(real) + ":/usr/bin:/bin"
	if v := h.ProbeClaudeCliVersion(real, rp); v != "2.1.318" {
		t.Fatal(v)
	}
	if v := h.ProbeClaudeCliVersion(real, rp); v != "2.1.318" {
		t.Fatal(v)
	}
	time.Sleep(20 * time.Millisecond)
	writeExe(t, real, []byte("#!/bin/sh\necho \"2.1.400 (Claude Code)\"\n"))
	if v := h.ProbeClaudeCliVersion(real, rp); v != "2.1.400" {
		t.Fatal(v)
	}
	p := filepath.Dir(real)
	if got := h.ClaudeCodeExecutableOverrides("npx", npx, ClaudeExecutableOptions{PathValue: &p, NpxCacheDir: npxCache, Log: quiet}); !reflect.DeepEqual(got, map[string]string{"CLAUDE_CODE_EXECUTABLE": real}) {
		t.Fatal(got)
	}
	failing := filepath.Join(tmp, "failbin", "claude")
	writeExe(t, failing, []byte("#!/bin/sh\nexit 3\n"))
	if v := h.ProbeClaudeCliVersion(failing, rp); v != "" {
		t.Fatal(v)
	}
	fp := filepath.Dir(failing)
	if got := h.ClaudeCodeExecutableOverrides("npx", npx, ClaudeExecutableOptions{PathValue: &fp, NpxCacheDir: npxCache, Log: quiet}); len(got) != 0 {
		t.Fatal(got)
	}
}
