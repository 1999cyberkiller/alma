package herdr

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func setupPlanBHub(t *testing.T, snapJSON string) (*fakeHub, *router.Registry, *Service, *[]string, *[]string) {
	t.Helper()
	f := newHub()
	v, err := jsonx.Parse([]byte(snapJSON))
	if err != nil {
		t.Fatal(err)
	}
	f.snap = v
	var tabCreates, wsCreates []string
	f.calls["tab.create"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		tabCreates = append(tabCreates, js(p))
		wsID, _ := p.Val("workspace_id").(string)
		paneID := wsID + ":p9"
		tabID := wsID + ":t9"
		if o, ok := jsonx.AsObject(f.snap); ok {
			panes, _ := o.Val("panes").([]any)
			panes = append(panes, map[string]any{
				"pane_id":      paneID,
				"workspace_id": wsID,
				"tab_id":       tabID,
				"agent":        "claude",
				"agent_status": "idle",
				"cwd":          p.Val("cwd"),
			})
			o.Set("panes", panes)
		}
		return map[string]any{"pane_id": paneID}, nil
	}
	f.calls["workspace.create"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		wsCreates = append(wsCreates, js(p))
		if o, ok := jsonx.AsObject(f.snap); ok {
			panes, _ := o.Val("panes").([]any)
			panes = append(panes, map[string]any{
				"pane_id":      "w9:p1",
				"workspace_id": "w9",
				"tab_id":       "w9:t1",
				"agent":        "claude",
				"agent_status": "idle",
				"cwd":          p.Val("cwd"),
			})
			o.Set("panes", panes)
		}
		return map[string]any{
			"workspace": map[string]any{"workspace_id": "w9"},
			"root_pane": map[string]any{"pane_id": "w9:p1"},
		}, nil
	}
	for _, m := range []string{"agent.start", "agent.prompt", "tab.rename"} {
		f.calls[m] = func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{}, nil }
	}
	reg, s := hubReg(f)
	s.DataDir = t.TempDir()
	return f, reg, s, &tabCreates, &wsCreates
}

func makeFakeWorktree(t *testing.T, mainRepo, wtDir string, relative bool) {
	t.Helper()
	wtGitDir := filepath.Join(mainRepo, ".git", "worktrees", filepath.Base(wtDir))
	if err := os.MkdirAll(wtGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := wtGitDir
	if relative {
		rel, err := filepath.Rel(wtDir, wtGitDir)
		if err != nil {
			t.Fatal(err)
		}
		target = rel
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: "+target+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPlanBWorktreeAutoFoldsIntoMainWorkspace(t *testing.T) {
	base := t.TempDir()
	mainRepo := filepath.Join(base, "alma")
	wtRoot := filepath.Join(base, "wt-fix")
	wtSub := filepath.Join(wtRoot, "server-go", "internal")
	makeFakeWorktree(t, mainRepo, wtRoot, false)
	if err := os.MkdirAll(wtSub, 0o755); err != nil {
		t.Fatal(err)
	}

	wtRel := filepath.Join(base, "wt-rel")
	makeFakeWorktree(t, mainRepo, wtRel, true)

	snap := `{"workspaces":[{"workspace_id":"w2","label":"alma","folder":` + js(mainRepo) + `}],
		"tabs":[{"tab_id":"w2:t1","workspace_id":"w2","number":1}],
		"panes":[{"pane_id":"w2:p1","tab_id":"w2:t1","workspace_id":"w2","agent":"claude","agent_status":"idle","cwd":` + js(mainRepo) + `}]}`
	_, reg, _, tabCreates, wsCreates := setupPlanBHub(t, snap)

	// 1. Worktree root folds into main workspace, keeping worktree cwd.
	body1, _ := json.Marshal(map[string]any{"cwd": wtRoot, "text": "fix bug"})
	got1 := routetest.Obj(t, reg, "POST", "/api/herdr/task", string(body1), 200)
	if got1.Val("error") != nil {
		t.Fatalf("unexpected error: %s", js(got1))
	}
	if len(*wsCreates) != 0 {
		t.Fatalf("expected zero workspace.create, got %v", *wsCreates)
	}
	if len(*tabCreates) != 1 || !strings.Contains((*tabCreates)[0], `"workspace_id":"w2"`) || !strings.Contains((*tabCreates)[0], `"cwd":`+js(wtRoot)) {
		t.Fatalf("unexpected tab.create: %v", *tabCreates)
	}

	// 2. Subdirectory inside worktree also folds into main workspace.
	body2, _ := json.Marshal(map[string]any{"cwd": wtSub, "text": "fix sub"})
	got2 := routetest.Obj(t, reg, "POST", "/api/herdr/task", string(body2), 200)
	if got2.Val("error") != nil || len(*wsCreates) != 0 || len(*tabCreates) != 2 {
		t.Fatalf("subdir fold failed: got=%s tabs=%v ws=%v", js(got2), *tabCreates, *wsCreates)
	}
	if !strings.Contains((*tabCreates)[1], `"workspace_id":"w2"`) || !strings.Contains((*tabCreates)[1], `"cwd":`+js(wtSub)) {
		t.Fatalf("unexpected subdir tab.create: %v", (*tabCreates)[1])
	}

	// 3. Relative gitdir worktree folds into main workspace too.
	body3, _ := json.Marshal(map[string]any{"cwd": wtRel, "text": "fix rel"})
	got3 := routetest.Obj(t, reg, "POST", "/api/herdr/task", string(body3), 200)
	if got3.Val("error") != nil || len(*wsCreates) != 0 || len(*tabCreates) != 3 {
		t.Fatalf("relative worktree fold failed: got=%s tabs=%v ws=%v", js(got3), *tabCreates, *wsCreates)
	}
}

func TestPlanBSymlinkedPathMatchesExistingWorkspace(t *testing.T) {
	base := t.TempDir()
	realRepo := filepath.Join(base, "real-alma")
	realSub := filepath.Join(realRepo, "pkg")
	if err := os.MkdirAll(realSub, 0o755); err != nil {
		t.Fatal(err)
	}
	linkRepo := filepath.Join(base, "link-alma")
	if err := os.Symlink(realRepo, linkRepo); err != nil {
		t.Skip("symlinks not supported:", err)
	}

	snap := `{"workspaces":[{"workspace_id":"w2","label":"alma","folder":` + js(realRepo) + `}],
		"tabs":[{"tab_id":"w2:t1","workspace_id":"w2","number":1}],
		"panes":[{"pane_id":"w2:p1","tab_id":"w2:t1","workspace_id":"w2","agent":"claude","agent_status":"idle","cwd":` + js(realRepo) + `}]}`
	_, reg, _, tabCreates, wsCreates := setupPlanBHub(t, snap)

	for _, dir := range []string{linkRepo, filepath.Join(linkRepo, "pkg")} {
		body, _ := json.Marshal(map[string]any{"cwd": dir, "text": "go"})
		got := routetest.Obj(t, reg, "POST", "/api/herdr/task", string(body), 200)
		if got.Val("error") != nil {
			t.Fatalf("symlink %s failed: %s", dir, js(got))
		}
	}
	if len(*wsCreates) != 0 || len(*tabCreates) != 2 {
		t.Fatalf("expected 2 tab.create and 0 workspace.create, got tabs=%v ws=%v", *tabCreates, *wsCreates)
	}
	for _, tc := range *tabCreates {
		if !strings.Contains(tc, `"workspace_id":"w2"`) {
			t.Fatalf("expected workspace_id w2, got %s", tc)
		}
	}
}

func TestPlanBTempDirAndUnopenedWorktreeFoldIntoCallerWorkspace(t *testing.T) {
	tempDir := t.TempDir()
	// Worktree whose main repo is NOT open in Herdr.
	unopenedMain := filepath.Join(tempDir, "unopened-repo")
	unopenedWT := filepath.Join(tempDir, "unopened-wt")
	makeFakeWorktree(t, unopenedMain, unopenedWT, false)
	scratchDir := filepath.Join(tempDir, "scratch")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		t.Fatal(err)
	}

	snap := `{"workspaces":[{"workspace_id":"w2","label":"alma","folder":"/Users/me/code/alma"}],
		"tabs":[{"tab_id":"w2:t1","workspace_id":"w2","number":1}],
		"panes":[{"pane_id":"w2:p1","tab_id":"w2:t1","workspace_id":"w2","agent":"claude","agent_status":"idle","cwd":"/Users/me/code/alma"}]}`
	_, reg, s, tabCreates, wsCreates := setupPlanBHub(t, snap)
	// Put caller tab in a group to verify --no-group opt-out does not break workspace folding.
	s.GroupsChanged = func(context.Context, map[string]ThreadGroup) error { return nil }
	s.setTabGroup("w2:t1", &ThreadGroup{ID: "g1", Name: "Team"})

	// 1. Temp dir with caller_workspace folds into w2.
	body1, _ := json.Marshal(map[string]any{"cwd": scratchDir, "caller_workspace": "w2", "text": "go"})
	got1 := routetest.Obj(t, reg, "POST", "/api/herdr/task", string(body1), 200)
	if got1.Val("error") != nil || len(*wsCreates) != 0 {
		t.Fatalf("temp dir with caller_workspace failed: %s ws=%v", js(got1), *wsCreates)
	}
	if !strings.Contains((*tabCreates)[0], `"workspace_id":"w2"`) || !strings.Contains((*tabCreates)[0], `"cwd":`+js(scratchDir)) {
		t.Fatalf("unexpected tab.create: %s", (*tabCreates)[0])
	}

	// 2. Temp dir with caller_pane + no_group:true folds into w2 AND does not inherit tab group.
	body2, _ := json.Marshal(map[string]any{"cwd": scratchDir, "caller_pane": "w2:p1", "no_group": true, "text": "go"})
	got2 := routetest.Obj(t, reg, "POST", "/api/herdr/task", string(body2), 200)
	if got2.Val("error") != nil || len(*wsCreates) != 0 {
		t.Fatalf("temp dir with caller_pane failed: %s ws=%v", js(got2), *wsCreates)
	}
	if g, hasGroup := s.tabGroupOf("w2:t9"); hasGroup {
		t.Fatalf("expected no_group:true to prevent group inheritance, got %+v", g)
	}

	// 3. Worktree whose main repo is not open folds into caller_workspace.
	body3, _ := json.Marshal(map[string]any{"cwd": unopenedWT, "caller_workspace": "w2", "text": "go"})
	got3 := routetest.Obj(t, reg, "POST", "/api/herdr/task", string(body3), 200)
	if got3.Val("error") != nil || len(*wsCreates) != 0 {
		t.Fatalf("unopened worktree with caller_workspace failed: %s ws=%v", js(got3), *wsCreates)
	}
	if !strings.Contains((*tabCreates)[2], `"workspace_id":"w2"`) || !strings.Contains((*tabCreates)[2], `"cwd":`+js(unopenedWT)) {
		t.Fatalf("unexpected tab.create: %s", (*tabCreates)[2])
	}
}

func TestPlanBRefusalsAndExplicitNewWorkspace(t *testing.T) {
	oldDir := isDir
	defer func() { isDir = oldDir }()
	isDir = func(string) bool { return true }

	snap := `{"workspaces":[{"workspace_id":"w2","label":"alma","folder":"/Users/me/code/alma"}],
		"tabs":[{"tab_id":"w2:t1","workspace_id":"w2","number":1}],
		"panes":[{"pane_id":"w2:p1","tab_id":"w2:t1","workspace_id":"w2","agent":"claude","agent_status":"idle","cwd":"/Users/me/code/alma"}]}`
	_, reg, s, tabCreates, wsCreates := setupPlanBHub(t, snap)

	// 4. Unmatched non-temp cwd WITHOUT new_workspace fails even when caller_workspace & caller_pane are set.
	got := routetest.Obj(t, reg, "POST", "/api/herdr/task",
		`{"cwd":"/Users/me/code/other-project","caller_workspace":"w2","caller_pane":"w2:p1","text":"go"}`, 200)
	wantJSON(t, got, `{"error":{"code":"not_found","message":"no open herdr workspace matches \"/Users/me/code/other-project\"; run `+"`astra-app herdr workspaces`"+` and pass --workspace <name|id> to open a tab in an existing workspace, or pass --new-workspace to create a new workspace"}}`)
	if len(*wsCreates) != 0 || len(*tabCreates) != 0 {
		t.Fatalf("must not create workspace or tab on unrelated project: ws=%v tab=%v", *wsCreates, *tabCreates)
	}

	// 5. Unmatched --workspace + --cwd WITHOUT new_workspace fails with not_found and zero workspace.create.
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task",
		`{"workspace":"ghost","cwd":"/Users/me/code/ghost","text":"go"}`, 200)
	wantJSON(t, got, `{"error":{"code":"not_found","message":"no open herdr workspace matches \"ghost\"; run `+"`astra-app herdr workspaces`"+` to see open workspaces, or pass --new-workspace to create a new workspace"}}`)
	if len(*wsCreates) != 0 || len(*tabCreates) != 0 {
		t.Fatalf("must not create workspace on unmatched --workspace: ws=%v tab=%v", *wsCreates, *tabCreates)
	}

	// 6. Unmatched --cwd WITH new_workspace:true succeeds and calls workspace.create + markOpened.
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task",
		`{"cwd":"/Users/me/code/blog","new_workspace":true,"text":"go"}`, 200)
	if got.Val("error") != nil {
		t.Fatalf("explicit new_workspace failed: %s", js(got))
	}
	if len(*wsCreates) != 1 || (*wsCreates)[0] != `{"label":"blog","cwd":"/Users/me/code/blog","focus":false}` {
		t.Fatalf("expected 1 workspace.create, got %v", *wsCreates)
	}
	if ids := s.readOpened(); js(ids) != `["w9"]` {
		t.Fatalf("expected markOpened w9, got %s", js(ids))
	}

	// 7. Existing --workspace + --cwd <worktree> opens tab in existing workspace at worktree cwd.
	got = routetest.Obj(t, reg, "POST", "/api/herdr/task",
		`{"workspace":"alma","cwd":"/Users/me/astra-app/worktrees/alma/wt1","text":"go"}`, 200)
	if got.Val("error") != nil || len(*wsCreates) != 1 || len(*tabCreates) != 1 {
		t.Fatalf("existing workspace + worktree cwd failed: got=%s ws=%v tabs=%v", js(got), *wsCreates, *tabCreates)
	}
	if !strings.Contains((*tabCreates)[0], `"workspace_id":"w2"`) || !strings.Contains((*tabCreates)[0], `"cwd":"/Users/me/astra-app/worktrees/alma/wt1"`) {
		t.Fatalf("unexpected tab.create: %s", (*tabCreates)[0])
	}
}

func TestPlanBArchiveReopenClosedWorkspaceAndWorktree(t *testing.T) {
	base := t.TempDir()
	mainRepo := filepath.Join(base, "alma")
	wtDir := filepath.Join(base, "wt-archived")
	makeFakeWorktree(t, mainRepo, wtDir, false)
	closedDir := filepath.Join(base, "closed-proj")
	if err := os.MkdirAll(closedDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// homeWorkspace folds an archived worktree chat into the open main repo workspace.
	raw, _ := jsonx.Parse([]byte(`{"workspaces":[{"workspace_id":"hc:w1","label":"alma","folder":` + js(mainRepo) + `}]}`))
	snap, ok := parseSnap(raw)
	if !ok {
		t.Fatal("parseSnap")
	}
	ws, ok := homeWorkspace(snap, "gone-ws", wtDir)
	if !ok || ws == nil || ws.id != "hc:w1" {
		t.Fatalf("homeWorkspace for archived worktree = %+v, %v; want hc:w1", ws, ok)
	}

	// Archive reopen when workspace is completely closed still succeeds (passes newWorkspace: true).
	dir, home := t.TempDir(), t.TempDir()
	clock := newFakeClock()
	timers := &runtimeTimers{}
	emptySnap := jobj(t, `{"workspaces":[],"tabs":[],"panes":[]}`)
	b := &archiveBackend{fakeBackend: snapsClient(emptySnap), answer: func(string) (any, error) { return obj(), nil }}
	r := NewRuntime(RuntimeOptions{
		DataDir:         dir,
		Old:             b,
		NoCore:          true,
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Home: home, Clock: clock},
		Now:             func() float64 { return 1_800_000_000_000 },
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
		ClaudeDirs:      func() []string { return nil },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
	})
	r.Calls.Pause = func(int) {}
	r.Calls.Ps = func() string { return "" }
	r.Calls.Kill = func(float64, string) {}
	r.Start()
	defer r.Stop()
	clock.Advance(2 * time.Second)
	r.Listener.Wait()

	f, _, _, _, wsCreates := setupPlanBHub(t, `{"workspaces":[],"tabs":[],"panes":[]}`)
	reg := router.New("")
	s := &Service{DataDir: dir, Hub: f.hub, Runtime: r}
	s.sleep = func(int) {}
	s.randName = func() string { return "1a2b3c4d" }
	s.kill = func(float64, string) {}
	s.Register(reg)

	entry := r.Archive.Add(obj("agent", "claude", "session", "sess-closed", "workspace", "closed-proj", "cwd", closedDir, "tab", "Old"))
	got := routetest.Obj(t, reg, "POST", "/api/herdr/archive/reopen", `{"id":`+js(entry.Val("id"))+`}`, 200)
	if got.Val("ok") != true {
		t.Fatalf("archive reopen for closed workspace failed: %s", js(got))
	}
	if len(*wsCreates) != 1 {
		t.Fatalf("expected workspace.create for closed archive reopen, got %v", *wsCreates)
	}
}
