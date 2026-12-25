package app

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The card of a chat opened with `astra-app herdr new --title "…" "<long task>"`
// is headed by the title, never the `<pasted content id="…"` its turn was
// named after; a chat with no title of its own names its agent. Shots go
// to N3A_SHOTS.
func TestN3aHerdrCardHeadlineSkipsPastePlaceholder(t *testing.T) {
	a := New()
	st := &herdr.State{Live: true, HerdrOnline: true, Snapshot: herdr.Snapshot{
		Workspaces: []herdr.Workspace{{ID: "w2", Label: "alma"}},
		Tabs: []herdr.Tab{
			{ID: "w2:t1", WorkspaceID: "w2", Number: 1, Label: "房间聊天 DeepSeek reasoning_content 报错"},
			{ID: "w2:t2", WorkspaceID: "w2", Number: 2, Label: "2"},
		},
		Panes: []herdr.Pane{
			{ID: "w2:p1", WorkspaceID: "w2", TabID: "w2:t1", Agent: "claude", AgentStatus: herdr.StatusWorking, TurnTitle: `<pasted content id="bb30"`},
			{ID: "w2:p2", WorkspaceID: "w2", TabID: "w2:t2", Agent: "claude", AgentStatus: herdr.StatusWorking, TurnTitle: `<pasted content id="e99f"`},
		},
	}}
	p := theme.Dark()
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Padding(16).Gap(12).Width(560).Background(p.Background).Children(func() {
			a.n3aHerdrCard(c, p, n3aHerdrChat{paneID: "w2:p1", agent: "claude", workspace: "alma"}, herdr.LocalHostID, st)
			a.n3aHerdrCard(c, p, n3aHerdrChat{paneID: "w2:p2", agent: "claude", workspace: "alma", reused: true}, herdr.LocalHostID, st)
		})
	}, 592, 150)
	tt.SetScale(2)
	tt.Frame()
	tt.Frame()
	texts := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"房间聊天 DeepSeek reasoning_content 报错", "Claude Code is on it"} {
		if !strings.Contains(texts, want) {
			t.Errorf("missing %q in\n%s", want, texts)
		}
	}
	if strings.Contains(strings.ToLower(texts), "pasted") {
		t.Errorf("a paste placeholder heads a card:\n%s", texts)
	}
	if dir := os.Getenv("N3A_SHOTS"); dir != "" {
		if f, err := os.Create(filepath.Join(dir, "herdr-card-headline.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			f.Close()
		}
	}
}
