//go:build e2e

package app

// A repository's worktrees from its workspace (Discord: ekozhan): the
// Worktree… dialog lists them, opens one or makes a new one, a worktree's
// workspace stands under its repository's own, and Remove worktree… says
// why when the computer keeps it.

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestE2EHdWorktrees(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	h := &hdNewTabHost{delay: 100 * time.Millisecond, git: true, wts: []any{
		map[string]any{"path": "/Users/me/code/alma", "branch": "main", "main": true, "here": true, "workspace": "w1"},
		map[string]any{"path": "/Users/me/astra-app/worktrees/alma/feature-login", "branch": "feature/login", "main": false, "here": false, "workspace": "w2"},
		map[string]any{"path": "/Users/me/code/alma-hotfix", "branch": "hotfix/crash-on-start", "main": false, "here": false},
	}}
	fake := hdNewTabFake(t, h)
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	view := func(c *ui.Context) {
		pl := a.palette(c)
		a.w3Begin(pl, nil)
		cgDocRoot(ui.Box(c).Fill().Background(pl.Background)).Children(func() {
			a.hdE2EPage(c, pl, "hdwts-main")
			a.hdsSidebar(c, pl, 1)
			a.sbChrome(c, pl)
		})
		a.palShortcuts(c)
		a.toaster(c, pl)
	}
	a.sbInit()
	a.hdsConnect(fake)
	tt := ui.NewTester(view, 1280, 820)
	tt.SetScale(2)
	t.Cleanup(a.Close)
	e := &artE2E{a: a, tt: tt, p: p}
	e.wait(t, "herdr live", func() bool {
		sel := a.hdsSelected()
		return sel.Store != nil && sel.State.Live && len(sel.State.Snapshot.Panes) == 5
	})
	both := func(name string) {
		t.Helper()
		for _, scheme := range []string{"dark", "light"} {
			a.themeSetting = scheme
			tt.SetDark(scheme == "dark")
			e.idle(400 * time.Millisecond)
			shot(t, tt, name+"-"+scheme)
		}
	}
	space := func(id string) herdr.Workspace { return *a.hdsSelected().State.Snapshot.FindWorkspace(id) }
	a.hdsOpenPane(herdr.LocalHostID, "p3")
	a.hds.byWorkspace = true
	a.hdsSetProject(herdr.LocalHostID, "")
	e.wait(t, "p3's chat", func() bool { return tt.HasText("Chat of p3.") })
	e.idle(400 * time.Millisecond)
	if space("w1").WorktreeOf != "" || space("w2").WorktreeOf != "/Users/me/code/alma" {
		t.Fatalf("w1 %+v w2 %+v", space("w1"), space("w2"))
	}
	both("hdwts-nested")

	// The dialog's list: one that's open goes to its workspace.
	open := func(id string) {
		t.Helper()
		a.hdsOpenWorktree(space(id))
		e.wait(t, "the list", func() bool { return tt.HasText("hotfix/crash-on-start") && tt.HasText("New worktree") })
		e.idle(400 * time.Millisecond)
	}
	open("w1")
	both("hdwts-dialog")
	if !tt.HasText("Base branch") || !tt.HasText("alma-hotfix") {
		t.Fatalf("texts: %s", strings.Join(tt.Texts(), " | "))
	}
	a.hdsGoWorktree(a.hdsSelected(), &a.hds.worktree.list[1])
	e.idle(400 * time.Millisecond)
	if a.hds.worktree.open || a.hdsProject(herdr.LocalHostID) != "w2" {
		t.Fatalf("open=%v project %q", a.hds.worktree.open, a.hdsProject(herdr.LocalHostID))
	}

	created := func() map[string]any {
		h.mu.Lock()
		defer h.mu.Unlock()
		for i := len(h.method) - 1; i >= 0; i-- {
			if h.method[i] == "workspace.create" {
				return h.params[i]
			}
		}
		return nil
	}
	// One that isn't gets a workspace of its own, on a new chat's page.
	open("w1")
	if err := tt.Click("hotfix/crash-on-start"); err != nil {
		t.Fatal(err)
	}
	e.wait(t, "the new workspace", func() bool { return !a.hds.worktree.open && a.hds.creating != nil && a.hds.creating.ws.ID == "w9" })
	if got := created(); got["cwd"] != "/Users/me/code/alma-hotfix" || got["label"] != "hotfix/crash-on-start" || got["worktree"] != nil {
		t.Fatalf("created %v", got)
	}
	e.idle(500 * time.Millisecond)
	both("hdwts-opened")

	// A new one starts from the base branch typed.
	open("w1")
	was := a.hds.creating
	tt.Type("develop")
	e.idle(100 * time.Millisecond)
	if err := tt.Click("New worktree"); err != nil {
		t.Fatal(err)
	}
	e.wait(t, "the new worktree", func() bool { return !a.hds.worktree.open && a.hds.creating != was })
	got := created()
	if ask, _ := got["worktree"].(map[string]any); got["cwd"] != "/Users/me/code/alma" || ask["name"] != "branch" || ask["base"] != "develop" {
		t.Fatalf("created %v", got)
	}

	// Remove worktree… is only in a worktree's own menu.
	e.idle(400 * time.Millisecond)
	for _, id := range []string{"w1", "w2"} {
		w := space(id)
		a.hdsOpenCtx(&hdsCtxMenu{ws: &w, x: 60, y: 200})
		tt.Frame() // nothing else asks for one
		e.idle(400 * time.Millisecond)
		if !tt.HasText("Rename workspace…") {
			t.Fatalf("%s: no menu", id)
		}
		if has := tt.HasText("Remove worktree…"); has != (id == "w2") {
			t.Fatalf("%s: Remove worktree… %v", id, has)
		}
	}
	both("hdwts-menu")
	h.mu.Lock()
	h.wtNo = "dirty"
	h.mu.Unlock()
	if err := tt.Click("Remove worktree…"); err != nil {
		t.Fatal(err)
	}
	e.idle(500 * time.Millisecond)
	both("hdwts-confirm")
	if !tt.HasText("Remove the worktree feature/login?") {
		t.Fatalf("texts: %s", strings.Join(tt.Texts(), " | "))
	}
	if err := tt.Click("Remove worktree"); err != nil {
		t.Fatal(err)
	}
	e.wait(t, "why not", func() bool { return tt.HasText("it has changes that aren't committed") })
	e.idle(400 * time.Millisecond)
	both("hdwts-refused")
	h.mu.Lock()
	h.wtNo = ""
	h.mu.Unlock()
	a.hdsAsk(&hdsPending{kind: "closeWorktree", ws: space("w2")})
	tt.Frame()
	e.idle(500 * time.Millisecond)
	if err := tt.Click("Remove worktree"); err != nil {
		t.Fatal(err)
	}
	e.wait(t, "removed", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.gone) == 1 && h.gone[0] == "w2"
	})
}
