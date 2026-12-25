package lead

// X: @lingran7031 — a Grok Build lead on Windows could neither read the
// astra-app-lead skill nor run `astra-app lead spawn`: Grok runs Claude Code's hooks
// with its own tool names (read_file, run_terminal_command) and camelCase
// keys. Mirrors lead.test.ts ("lead mode hook").

import (
	"encoding/json"
	"strings"
	"testing"
)

const grokSpawn = `astra-app lead spawn --agent codex --cwd "C:\Cadence\Cadence\SPB_Data\astra-app\worktrees\Sunfull_EMS\integral-pelican" "Fix Sunfull EMS test feedback" ` +
	`"Read C:\Users\lenovo\AppData\Roaming\astra-app\herdr\uploads\20261218-063454-13a1d9b4\Sunfull EMS.docx and fix every issue it reports in this repository. ` +
	`Read Agents.md first and follow it. Change only what that feedback requires. Do not connect to field devices, write points, change the network, restart devices, or delete data. ` +
	`If the current branch is develop or main, create a short branch from develop first. Commit the finished work once so the history is traceable. Do not push and do not merge. ` +
	`Report each feedback item, the files changed, the commit hash, how you verified, and anything left unfinished."`

func grokPayload(t *testing.T, tool string, input map[string]any) any {
	t.Helper()
	b, _ := json.Marshal(map[string]any{
		"hookEventName": "pre_tool_use", "hook_event_name": "PreToolUse", "sessionId": "s", "cwd": `D:\work\EMS`,
		"toolName": tool, "toolInput": input, "tool_name": tool, "tool_input": input,
		"toolUseId": "call-1", "toolInputTruncated": false,
	})
	return obj(t, string(b))
}

func wantRefusal(t *testing.T, label, got, want string) {
	t.Helper()
	if want == "" && got != "" || want != "" && !strings.Contains(got, want) {
		t.Errorf("%s = %q, want %q", label, got, want)
	}
}

func TestGrokLeadGate(t *testing.T) {
	for _, goos := range []string{"windows", "darwin", "linux"} {
		g := func(tool string, in map[string]any) string { return hookRefusal(grokPayload(t, tool, in), goos) }
		wantRefusal(t, goos+" read skill", g("read_file", map[string]any{"target_file": `C:\Users\lenovo\.agents\skills\astra-app-lead\SKILL.md`}), "")
		wantRefusal(t, goos+" spawn", g("run_terminal_command", map[string]any{"command": grokSpawn, "description": "Start Codex"}), "")
		wantRefusal(t, goos+" wait", g("run_terminal_command", map[string]any{"command": "astra-app lead wait --timeout 9m"}), "")
		for _, tool := range []string{"grep", "list_dir", "web_fetch", "web_search", "todo_write", "ask_user_question", "get_terminal_command_output", "skill"} {
			wantRefusal(t, goos+" "+tool, g(tool, map[string]any{}), "")
		}
		for _, tool := range []string{"write", "search_replace", "hashline_edit", "spawn_subagent", "scheduler_create"} {
			wantRefusal(t, goos+" "+tool, g(tool, map[string]any{"file_path": "a.txt"}), "`"+tool+"` is not available")
		}
		wantRefusal(t, goos+" cargo", g("run_terminal_command", map[string]any{"command": "cargo build"}), "`cargo`")
		wantRefusal(t, goos+" redirect", g("run_terminal_command", map[string]any{"command": "astra-app lead status > out.txt"}), "no > redirection")
	}
	wantRefusal(t, "camel npm", hookRefusal(obj(t, `{"toolName":"run_terminal_command","toolInput":{"command":"npm test"}}`), "windows"), "`npm`")
	b, _ := json.Marshal(map[string]any{"toolName": "run_terminal_command", "toolInput": map[string]any{"command": grokSpawn}})
	wantRefusal(t, "camel spawn", hookRefusal(obj(t, string(b)), "windows"), "")
	wantRefusal(t, "claude Read", HookRefusal(obj(t, `{"tool_name":"Read","tool_input":{"file_path":"/x/SKILL.md"}}`)), "")
	wantRefusal(t, "claude Grep", HookRefusal(obj(t, `{"tool_name":"Grep","tool_input":{"pattern":"x"}}`)), "")
	wantRefusal(t, "claude Edit", HookRefusal(obj(t, `{"tool_name":"Edit","tool_input":{}}`)), "`Edit` is not available")
}

func TestPowerShellLeadGate(t *testing.T) {
	ps := func(command string) string {
		return hookRefusal(grokPayload(t, "run_terminal_command", map[string]any{"command": command}), "windows")
	}
	for _, c := range []struct{ cmd, want string }{
		{`& "C:\Users\lenovo\.local\bin\astra-app.cmd" lead status`, ""},
		{`alma.exe lead read "#1" --limit 40 | Select-String -Pattern done`, ""},
		{`astra-app lead status 2>$null | Select-Object -First 20; Start-Sleep -Seconds 5`, ""},
		{`Get-Content C:\Users\lenovo\.agents\skills\astra-app-lead\SKILL.md | Select-Object -First 80`, ""},
		// A path that ends in a backslash: PowerShell does not escape the quote.
		{`astra-app lead spawn --agent codex --cwd "C:\work\EMS\" "Fix it" "Read the docx and fix it"`, ""},
		// A here-string brief, apostrophes, > and all.
		{"@'\nDon't touch field devices; write > nothing | anywhere.\n'@ | astra-app lead spawn --agent codex \"Fix it\" --file -", ""},
		{`alma.cmd run "make it"`, "that alma command"},
		{`Remove-Item -Recurse build`, "`Remove-Item`"},
		{`astra-app lead status | Where-Object { $_ -match "x" }`, "`Where-Object`"},
		{`astra-app lead status | Select-Object @{n='x';e={Remove-Item a}}`, "script blocks"},
		{`astra-app lead status > C:\out.txt`, "no > redirection"},
		// PowerShell runs a bare ( … ) in an argument; a quoted one is text.
		{`astra-app lead read (Remove-Item a)`, "`Remove-Item`"},
		{`astra-app lead read @(Get-Content ids.txt)`, ""},
		{`astra-app lead spawn "Fix it (all of it)" "Read the docx (Sunfull EMS) and fix it"`, ""},
		// A UTF-8 pipe first, so a Chinese brief is not sent as '?'
		// (X: @lingran7031).
		{"$OutputEncoding=[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false)\n@'\n修复登录页；别动 > 配置\n'@ | astra-app lead spawn --agent codex \"修复\" --file -", ""},
		{"$OutputEncoding = [System.Text.Encoding]::UTF8; Get-Content brief.md | astra-app lead send \"#1\" --file -", ""},
		{"[Console]::InputEncoding = New-Object System.Text.UTF8Encoding $false\r\nalma lead status", ""},
		{"$OutputEncoding = [Text.UTF8Encoding]::new(); Remove-Item a", "`Remove-Item`"},
		{"$OutputEncoding = (Remove-Item a)", "is not available"},
		{"$x = [Text.UTF8Encoding]::new($false); astra-app lead status", "is not available"},
	} {
		wantRefusal(t, c.cmd, ps(c.cmd), c.want)
	}
	// Not PowerShell: a here-string is no heredoc to bash.
	wantRefusal(t, "bash here-string", hookRefusal(grokPayload(t, "run_terminal_command", map[string]any{"command": "@'\nDon't > touch\n'@ | astra-app lead spawn \"t\" --file -"}), "darwin"), "Refused")
	// Codex on Windows, as an argv.
	wantRefusal(t, "codex ps argv", HookRefusal(obj(t, `{"tool_name":"shell","tool_input":{"command":["powershell.exe","-NoProfile","-Command","astra-app lead wait"]}}`)), "")
	wantRefusal(t, "codex pwsh cargo", HookRefusal(obj(t, `{"tool_name":"shell","tool_input":{"command":["pwsh","-Command","cargo build"]}}`)), "`cargo`")
	wantRefusal(t, "claude PowerShell", hookRefusal(obj(t, `{"tool_name":"PowerShell","tool_input":{"command":"astra-app lead status | Select-Object -First 5"}}`), "windows"), "")
}
