package fileagents

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuiltinAndDiscover(t *testing.T) {
	if b := FindBuiltin("explore"); b == nil || b.ID != "Explore" {
		t.Fatalf("FindBuiltin(explore) = %+v", b)
	}
	if b := FindBuiltin("PLAN"); b == nil || b.ID != "Plan" {
		t.Fatalf("FindBuiltin(PLAN) = %+v", b)
	}
	if b := FindBuiltin("nope"); b != nil {
		t.Fatalf("FindBuiltin(nope) = %+v", b)
	}

	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(tmp, "repo")
	sub := filepath.Join(repo, "packages", "app")
	pluginDir := filepath.Join(tmp, "plugin-sec")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, filepath.Join(sub, ".alma", "agents", "reviewer.md"), "---\nname: code-reviewer\ndescription: Project Alma reviewer\n---\nReview PRs carefully.\n")
	writeTestFile(t, filepath.Join(sub, ".claude", "agents", "reviewer.md"), "---\nname: code-reviewer\ndescription: Shadowed\n---\nShadowed.\n")
	writeTestFile(t, filepath.Join(repo, ".claude", "agents", "top.md"), "---\nname: top-auditor\ndescription: \"Repo root auditor\\n\\nExamples: ...\"\n---\nAudit everything.\n")
	writeTestFile(t, filepath.Join(home, ".config", "astra-app", "agents", "writer.md"), "---\nname: tech-writer\ndescription: User Alma tech writer\n---\nWrite clear docs.\n")
	writeTestFile(t, filepath.Join(home, ".claude", "agents", "debugger.md"), "---\nname: debugger\ndescription: User Claude debugger\n---\nDebug root causes.\n")
	writeTestFile(t, filepath.Join(home, ".claude", "agents", "invalid.md"), "---\nname: no-desc\n---\nMissing description.\n")
	writeTestFile(t, filepath.Join(pluginDir, ".claude-plugin", "plugin.json"), `{"name":"sec"}`)
	writeTestFile(t, filepath.Join(pluginDir, "agents", "scan.md"), "---\nname: scanner\ndescription: Plugin security scanner\n---\nScan dependencies.\n")
	writeTestFile(t, filepath.Join(home, ".claude", "plugins", "installed_plugins.json"), `{"plugins":{"sec@market":[{"installPath":`+`"`+filepath.ToSlash(pluginDir)+`"`+`}]}}`)

	empty := ""
	roots := Roots{Home: home, WorkspacePath: sub, ClaudeConfigDir: &empty}
	found := Discover(roots)
	var got []string
	for _, f := range found {
		got = append(got, f.Name+"|"+f.Source+"|"+f.Description)
	}
	want := strings.Join([]string{
		"code-reviewer|project|Project Alma reviewer",
		"top-auditor|project|Repo root auditor",
		"tech-writer|user|User Alma tech writer",
		"debugger|user|User Claude debugger",
		"sec:scanner|plugin|Plugin security scanner",
	}, "\n")
	if strings.Join(got, "\n") != want {
		t.Fatalf("Discover:\ngot:\n%s\nwant:\n%s", strings.Join(got, "\n"), want)
	}

	resolved := Find("CODE-REVIEWER", roots)
	if resolved == nil || resolved.Name != "code-reviewer" || resolved.Body != "Review PRs carefully." {
		t.Fatalf("Find = %+v", resolved)
	}
	if sp := SystemPrompt(resolved); !strings.Contains(sp, `You are operating as custom subagent "code-reviewer".`) || !strings.Contains(sp, "Review PRs carefully.") {
		t.Fatalf("SystemPrompt = %q", sp)
	}
}

func TestMentionPrefixAndAliases(t *testing.T) {
	if q, ok := StripMentionPrefix("agent-Explore"); !ok || q != "Explore" {
		t.Fatalf("StripMentionPrefix(agent-Explore) = %q, %v", q, ok)
	}
	if q, ok := StripMentionPrefix("AGENT-"); !ok || q != "" {
		t.Fatalf("StripMentionPrefix(AGENT-) = %q, %v", q, ok)
	}
	if q, ok := StripMentionPrefix("Explore"); ok || q != "Explore" {
		t.Fatalf("StripMentionPrefix(Explore) = %q, %v", q, ok)
	}

	for _, yes := range []string{"sub", "subagent", "agent", "子代", "子代理", "子agent", "サブ", "суб"} {
		if !IsAliasQuery(yes) {
			t.Errorf("IsAliasQuery(%q) = false, want true", yes)
		}
	}
	for _, no := range []string{"", "at", "su", "ag", "subject", "subscribe", "alice"} {
		if IsAliasQuery(no) {
			t.Errorf("IsAliasQuery(%q) = true, want false", no)
		}
	}
}
