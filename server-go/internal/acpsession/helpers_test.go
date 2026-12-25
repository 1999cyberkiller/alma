package acpsession

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func jsonMap(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func chunk(text string) map[string]any {
	return map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text}}
}

func TestCompactionStatus(t *testing.T) {
	if s := CompactionStatusOf(chunk("Compacting...")); s == nil || s.Kind != CompactionStarted || !IsCompactionStatusOnly(s) {
		t.Fatalf("start: %+v", s)
	}
	if s := CompactionStatusOf(chunk("\n\nCompacting completed.")); s == nil || s.Kind != CompactionCompleted || !IsCompactionStatusOnly(s) {
		t.Fatalf("done: %+v", s)
	}
	for in, want := range map[string]string{
		"\n\nCompacting failed: prompt is too long":               "Compacting failed: prompt is too long",
		"\n\nCompacting failed.":                                  "Compacting failed.",
		"\n\nCompacting failed: too_few_groupsPrompt is too long": "Compacting failed: Prompt is too long (too_few_groups)",
	} {
		s := CompactionStatusOf(chunk(in))
		if s == nil || s.Kind != CompactionFailed || s.Text != want || IsCompactionStatusOnly(s) {
			t.Fatalf("%q: %+v", in, s)
		}
	}
	if got := FormatCompactionFailure("Compacting failed: too_few_groups"); got != "Compacting failed: too_few_groups" {
		t.Fatal(got)
	}
	for _, u := range []any{
		chunk("Compacting... the logs now"), chunk("The compaction completed."), chunk("Compacting failed builds are common"),
		map[string]any{"sessionUpdate": "agent_thought_chunk", "content": map[string]any{"type": "text", "text": "Compacting..."}},
		map[string]any{"sessionUpdate": "usage_update", "used": 0.0, "size": 1e6}, nil,
	} {
		if s := CompactionStatusOf(u); s != nil {
			t.Fatalf("%v: %+v", u, s)
		}
	}
}

func failed(t *testing.T, extra string) map[string]any {
	m := jsonMap(t, extra)
	m["sessionUpdate"], m["toolCallId"], m["status"] = "tool_call_update", "call_1", "failed"
	return m
}

func TestToolErrorText(t *testing.T) {
	cases := []struct{ extra, want string }{
		{`{"rawOutput":{"formatted_output":"Error: only the personal agent's conversations follow herdr chats (not_followed)\n","exit_code":1},"_meta":{"terminal_exit":{"exit_code":1}}}`,
			"Error: only the personal agent's conversations follow herdr chats (not_followed)\n(exit code 1)"},
		{`{"rawOutput":{"stderr":"boom","stdout":"partial","exit_code":2}}`, "boom\npartial\n(exit code 2)"},
		{`{"rawOutput":null,"_meta":{"terminal_output":{"data":"zsh: command not found: almaa\n"},"terminal_exit":{"exit_code":127}}}`, "zsh: command not found: almaa\n(exit code 127)"},
		{`{"content":[{"type":"content","content":{"type":"text","text":"Permission denied"}}]}`, "Permission denied"},
		{`{"rawOutput":{"error":{"message":"MCP server gone"}}}`, "MCP server gone"},
		{`{"rawOutput":"plain failure"}`, "plain failure"},
		{`{"rawOutput":{"exit_code":3}}`, "Command failed (exit code 3) with no output"},
		{`{}`, "Tool failed with no output"},
		{`{"rawOutput":{"formatted_output":"Exit code: 1\nWall time: 0.1s\nOutput:\nnope","exit_code":1}}`, "Exit code: 1\nWall time: 0.1s\nOutput:\nnope"},
	}
	for _, c := range cases {
		if got, ok := ToolErrorText(failed(t, c.extra)); !ok || got != c.want {
			t.Fatalf("%s: %q", c.extra, got)
		}
	}
	for _, u := range []any{jsonMap(t, `{"sessionUpdate":"tool_call_update","status":"completed","rawOutput":{}}`), jsonMap(t, `{"sessionUpdate":"agent_message_chunk"}`), nil} {
		if _, ok := ToolErrorText(u); ok {
			t.Fatalf("%v", u)
		}
	}
}

func TestWithReadableToolError(t *testing.T) {
	u := failed(t, `{"rawOutput":{"formatted_output":"bad","exit_code":1},"title":"astra-app herdr follow"}`)
	n := map[string]any{"sessionId": "s", "update": u}
	out := WithReadableToolError(n)
	ou := out["update"].(map[string]any)
	want := []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": "bad\n(exit code 1)"}}}
	if !reflect.DeepEqual(ou["rawOutput"], want) || ou["title"] != "astra-app herdr follow" || ou["toolCallId"] != "call_1" || out["sessionId"] != "s" {
		t.Fatalf("%v", out)
	}
	if !reflect.DeepEqual(u["rawOutput"], map[string]any{"formatted_output": "bad", "exit_code": 1.0}) {
		t.Fatalf("original changed: %v", u)
	}
	ok := map[string]any{"sessionId": "s", "update": jsonMap(t, `{"sessionUpdate":"tool_call_update","status":"completed","rawOutput":{"formatted_output":"ok"}}`)}
	if got := WithReadableToolError(ok); reflect.ValueOf(got).Pointer() != reflect.ValueOf(ok).Pointer() {
		t.Fatal("not the same map")
	}
}

func TestReportedWindow(t *testing.T) {
	if w, ok := ReportedWindowFromSessionUpdate(jsonMap(t, `{"sessionUpdate":"usage_update","used":1200,"size":265000,"cost":{"amount":0.1,"currency":"USD"}}`), true); !ok || w != 265000 {
		t.Fatal(w)
	}
	for _, s := range []string{
		`{"sessionUpdate":"usage_update","used":1200,"size":200000}`,
		`{"sessionUpdate":"agent_message_chunk","size":265000,"cost":{}}`,
		`{"sessionUpdate":"usage_update","size":50000000,"cost":{}}`,
	} {
		if _, ok := ReportedWindowFromSessionUpdate(jsonMap(t, s), true); ok {
			t.Fatal(s)
		}
	}
	if _, ok := ReportedWindowFromSessionUpdate(nil, true); ok {
		t.Fatal("nil")
	}
	// Another agent's costless size (pi-acp on a free model) counts.
	free := `{"sessionUpdate":"usage_update","used":140000,"size":1048576}`
	if w, ok := ReportedWindowFromSessionUpdate(jsonMap(t, free), false); !ok || w != 1048576 {
		t.Fatal(w, ok)
	}
	if _, ok := ReportedWindowFromSessionUpdate(jsonMap(t, `{"sessionUpdate":"usage_update","size":50000000}`), false); ok {
		t.Fatal("implausible")
	}
}

func TestContextWindowOrder(t *testing.T) {
	tmp := t.TempDir()
	cfg := filepath.Join(tmp, "claude")
	env := map[string]string{"CLAUDE_CONFIG_DIR": cfg}
	getenv := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	write := func(s string) {
		os.MkdirAll(cfg, 0o755)
		os.WriteFile(filepath.Join(cfg, "settings.json"), []byte(s), 0o644)
		// a new mtime for the cache
		settingsCache.Lock()
		settingsCache.settings = nil
		settingsCache.Unlock()
	}
	if _, ok := ClaudeCodeConfiguredContextWindow(getenv, tmp); ok {
		t.Fatal("none configured")
	}
	write(`{"env":{"ANTHROPIC_MODEL":"my-gateway-model","CLAUDE_CODE_MAX_CONTEXT_TOKENS":"265000"}}`)
	if w, _ := ClaudeCodeConfiguredContextWindow(getenv, tmp); w != 265000 {
		t.Fatal(w)
	}
	env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = "300000"
	if w, _ := ClaudeCodeConfiguredContextWindow(getenv, tmp); w != 300000 {
		t.Fatal(w)
	}
	delete(env, "CLAUDE_CODE_MAX_CONTEXT_TOKENS")
	write(`{"env":{"CLAUDE_CODE_MAX_CONTEXT_TOKENS":"lots","CLAUDE_CODE_AUTO_COMPACT_WINDOW":256000}}`)
	if w, _ := ClaudeCodeConfiguredContextWindow(getenv, tmp); w != 256000 {
		t.Fatal(w)
	}
	if !IsClaudeCodeAcp("claude-code-acp", nil) || !IsClaudeCodeAcp("npx", []string{"-y", "@zed-industries/claude-agent-acp"}) || IsClaudeCodeAcp("codex-acp", nil) {
		t.Fatal("isClaudeCode")
	}

	t.Setenv("CLAUDE_CONFIG_DIR", cfg)
	t.Setenv("CLAUDE_CODE_MAX_CONTEXT_TOKENS", "")
	os.Unsetenv("CLAUDE_CODE_MAX_CONTEXT_TOKENS")
	t.Setenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW", "")
	os.Unsetenv("CLAUDE_CODE_AUTO_COMPACT_WINDOW")
	write(`{"env":{"CLAUDE_CODE_MAX_CONTEXT_TOKENS":"265000"}}`)
	reported := map[string]int{}
	look := func(k string) (int, bool) { w, ok := reported[k]; return w, ok }
	base := ContextWindowInput{ProviderID: "cc", ModelID: "default", IsClaudeCode: true}
	check := func(in ContextWindowInput, want int) {
		t.Helper()
		if w, _ := ResolveContextWindow(in, look); w != want {
			t.Fatalf("%+v: %d, want %d", in, w, want)
		}
	}
	check(base, 265000)
	d := base
	d.Declared = 200000
	check(d, 200000)
	m := d
	m.ModelID = "opus[1m]"
	check(m, 1000000)
	ds := d
	ds.Description = "Opus 4.8 with 1M context"
	check(ds, 1000000)
	reported[ContextWindowKey("cc", "default")] = 272000
	check(d, 272000)
	o := d
	o.UserOverride = 150000
	check(o, 150000)
	other := base
	other.ModelID = "other"
	other.IsClaudeCode = false
	check(other, 0)
}
