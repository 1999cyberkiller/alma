package herdr

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// pseudoyu's report: `astra-app herdr new --cwd '~/Developer/alma'` on a machine
// whose only workspace was ~ opened the chat in ~. The ~ expands to this
// machine's home, a home workspace does not hold every folder under it, and
// the workspace it opens is remembered for `astra-app herdr close`.
func TestTaskTildeCwdOpensItsOwnWorkspace(t *testing.T) {
	old := lookupHome
	defer func() { lookupHome = old }()
	lookupHome = func() (string, bool) { return "/u", true }
	oldDir := isDir
	defer func() { isDir = oldDir }()
	isDir = func(string) bool { return true }
	f := newHub()
	v, _ := jsonx.Parse([]byte(`{"workspaces":[{"workspace_id":"wh","label":"~"}],
		"tabs":[{"tab_id":"t1","workspace_id":"wh","number":1}],
		"panes":[{"pane_id":"p1","tab_id":"t1","workspace_id":"wh","agent":"claude","agent_status":"idle","cwd":"/u"}]}`))
	f.snap = v
	var created string
	f.calls["workspace.create"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		created = js(p)
		return map[string]any{"workspace": map[string]any{"workspace_id": "w7"}, "root_pane": map[string]any{"pane_id": "w7:p1"}}, nil
	}
	for _, m := range []string{"agent.start", "agent.prompt", "tab.rename"} {
		f.calls[m] = func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{}, nil }
	}
	reg, s := hubReg(f)
	s.DataDir = t.TempDir()
	// Without new_workspace: refuses to implicitly create a new workspace.
	refused := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"cwd":"~/Developer/alma","text":"go"}`, 200)
	if created != "" || refused.Val("error") == nil {
		t.Fatalf("expected not_found refusal without new_workspace, created=%s got=%s", created, js(refused))
	}
	got := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"cwd":"~/Developer/alma","text":"go","new_workspace":true}`, 200)
	if created != `{"label":"alma","cwd":"/u/Developer/alma","focus":false}` {
		t.Fatalf("workspace.create %s (%s)", created, js(got))
	}
	if ids := s.readOpened(); js(ids) != `["w7"]` {
		t.Fatalf("opened %s", js(ids))
	}
	// Continuing a chat in a workspace the user had is never remembered.
	routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"go"}`, 200)
	if ids := s.readOpened(); js(ids) != `["w7"]` {
		t.Fatalf("opened %s", js(ids))
	}
	if strings.Contains(f.ops(), "workspace.close") {
		t.Fatal(f.ops())
	}
}

func TestMarkOpenedKeepsTheNewest(t *testing.T) {
	s := &Service{DataDir: t.TempDir()}
	for _, id := range []string{"a", "b", "a"} {
		s.markOpened(id)
	}
	if js(s.readOpened()) != `["b","a"]` {
		t.Fatal(js(s.readOpened()))
	}
	(&Service{}).markOpened("x") // no DataDir: nothing, no panic
}

// A handoff from another computer named that computer's folder; herdr's
// shell could not start in it and said only `cannot start "/bin/zsh": No
// such file or directory`. A folder that is not here is said so, and
// nothing is opened.
func TestTaskCwdThatIsNotHere(t *testing.T) {
	old := lookupHome
	defer func() { lookupHome = old }()
	home := t.TempDir()
	lookupHome = func() (string, bool) { return home, true }
	f := newHub()
	v, _ := jsonx.Parse([]byte(`{"workspaces":[],"tabs":[],"panes":[]}`))
	f.snap = v
	opened := false
	f.calls["workspace.create"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		opened = true
		return map[string]any{"workspace": map[string]any{"workspace_id": "w7"}, "root_pane": map[string]any{"pane_id": "w7:p1"}}, nil
	}
	reg, s := hubReg(f)
	s.DataDir = t.TempDir()
	got := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"cwd":"/Users/someone-else/code/app/","agent":"claude","text":"go"}`, 200)
	wantJSON(t, got, `{"error":{"code":"not_found","message":"there is no folder /Users/someone-else/code/app here"}}`)
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"cwd":"~/code/app","agent":"claude","text":"go"}`, 200)
	msg, _ := json.Marshal("there is no folder " + home + "/code/app here")
	wantJSON(t, got, `{"error":{"code":"not_found","message":`+string(msg)+`}}`)
	if opened {
		t.Fatal("opened a workspace for a folder that is not here")
	}
}

// A Mac handing a chat over to a Windows computer, in a folder inside WSL
// there (/home/u/app), was told there was no such folder: the Go server
// looked for it as C:\home\u\app (Discord: -。-). It is checked and opened
// as the distro's folder.
func TestTaskCwdInWsl(t *testing.T) {
	oldHost, oldDir := hostDir, isDir
	defer func() { hostDir, isDir = oldHost, oldDir }()
	const unc = `\\wsl.localhost\Ubuntu\home\u\app`
	hostDir = func(p string) string {
		if p == "/home/u/app" || p == "/home/u/app/" {
			return unc
		}
		return ""
	}
	isDir = func(p string) bool { return p == unc }
	f := newHub()
	v, _ := jsonx.Parse([]byte(`{"workspaces":[],"tabs":[],"panes":[]}`))
	f.snap = v
	var created string
	f.calls["workspace.create"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		created = js(p)
		return map[string]any{"workspace": map[string]any{"workspace_id": "w7"}, "root_pane": map[string]any{"pane_id": "w7:p1"}}, nil
	}
	for _, m := range []string{"agent.start", "agent.prompt", "tab.rename"} {
		f.calls[m] = func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{}, nil }
	}
	reg, s := hubReg(f)
	s.DataDir = t.TempDir()
	refused := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"cwd":"/home/u/app/","agent":"pi","text":"go"}`, 200)
	if created != "" || refused.Val("error") == nil {
		t.Fatalf("expected refusal without new_workspace, created=%s got=%s", created, js(refused))
	}
	got := routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"cwd":"/home/u/app/","agent":"pi","text":"go","new_workspace":true}`, 200)
	u, _ := json.Marshal(unc)
	if want := `{"label":"app","cwd":` + string(u) + `,"focus":false}`; created != want {
		t.Fatalf("workspace.create %s (%s)", created, js(got))
	}
}
