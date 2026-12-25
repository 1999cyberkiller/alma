package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// sukkk (Discord, 11-28): on Windows a Claude Code pane has no title of its
// own, and the card kept saying "Claude Code is on it" after it had finished.
func TestN3aHerdrTitleSaysOnItOnlyWhileWorking(t *testing.T) {
	pane := &herdr.Pane{ID: "w1:p2"}
	cases := []struct {
		name   string
		pane   *herdr.Pane
		status herdr.AgentStatus
		gone   bool
		want   string
	}{
		{"working", pane, herdr.StatusWorking, false, "Claude Code is on it"},
		{"done", pane, herdr.StatusDone, false, "Claude Code"},
		{"idle", pane, herdr.StatusIdle, false, "Claude Code"},
		{"blocked", pane, herdr.StatusBlocked, false, "Claude Code"},
		{"not shown yet", nil, herdr.StatusUnknown, false, "Claude Code is on it"},
		{"closed", nil, herdr.StatusUnknown, true, "Claude Code"},
		{"titled", &herdr.Pane{ID: "w1:p2", Title: "Fix login"}, herdr.StatusDone, false, "Fix login"},
		{"turn titled", &herdr.Pane{ID: "w1:p2", Title: "Fix login", TurnTitle: "Add tests"}, herdr.StatusWorking, false, "Add tests"},
	}
	for _, c := range cases {
		if got := n3aHerdrTitle(nil, c.pane, "claude", c.status, c.gone); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A chat opened with `astra-app herdr new --title "…" "<long task>"`: its tab
// carries the title, while the turn was named after the first line of the
// task, the `<pasted_content id="bb30">` tag it came wrapped in. The card read
// `<pasted content id="bb30"`; it is headed by the tab's name, as `astra-app herdr
// chats` lists it, and a placeholder turn falls through to the agent.
func TestN3aHerdrTitleTakesTheTabNameOverAPastePlaceholder(t *testing.T) {
	st := &herdr.State{Snapshot: herdr.Snapshot{Tabs: []herdr.Tab{
		{ID: "w1:t1", Number: 1, Label: "房间聊天 DeepSeek reasoning_content 报错"},
		{ID: "w1:t2", Number: 2, Label: "2"},
	}}}
	placeholder := `<pasted content id="bb30"`
	cases := []struct {
		name string
		pane *herdr.Pane
		want string
	}{
		{"tab named by --title", &herdr.Pane{ID: "w1:p1", TabID: "w1:t1", TurnTitle: placeholder}, "房间聊天 DeepSeek reasoning_content 报错"},
		{"numbered tab, placeholder turn", &herdr.Pane{ID: "w1:p2", TabID: "w1:t2", TurnTitle: placeholder}, "Claude Code is on it"},
		{"numbered tab, raw tag turn", &herdr.Pane{ID: "w1:p2", TabID: "w1:t2", TurnTitle: `<pasted_content id="bb30">`}, "Claude Code is on it"},
		{"closing tag turn", &herdr.Pane{ID: "w1:p2", TabID: "w1:t2", TurnTitle: `</pasted_content id="bb30">`}, "Claude Code is on it"},
		{"Claude Code paste chip", &herdr.Pane{ID: "w1:p2", TabID: "w1:t2", TurnTitle: "[Pasted text #1 +20 lines]", Title: "✳ Fix login"}, "Fix login"},
		{"numbered tab, real turn", &herdr.Pane{ID: "w1:p2", TabID: "w1:t2", TurnTitle: "Add tests"}, "Add tests"},
		{"pane label beats turn", &herdr.Pane{ID: "w1:p2", TabID: "w1:t2", Label: "Mine", TurnTitle: "Add tests"}, "Mine"},
	}
	for _, c := range cases {
		if got := n3aHerdrTitle(st, c.pane, "claude", herdr.StatusWorking, false); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
