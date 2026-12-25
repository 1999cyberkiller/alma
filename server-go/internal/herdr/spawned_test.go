package herdr

import (
	"strconv"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// psiKENT's report: Claude Code processes Alma started for tasks stayed up
// after the tasks were done (98 of them). A chat `astra-app herdr new` opens
// with a task is written down, so Node's sleep sweep quits its agent soon
// after the task is over; a chat opened empty (for the user) and one only
// continued are not.
func TestTaskRemembersTheChatsItOpenedForATask(t *testing.T) {
	f := newHub()
	f.snap = testSnap()
	f.calls["tab.create"] = func(*jsonx.Object) (any, *jsonx.Object) {
		return map[string]any{"tab": map[string]any{"tab_id": "t9"}, "root_pane": map[string]any{"pane_id": "w1:p9"}}, nil
	}
	for _, m := range []string{"agent.start", "agent.prompt", "tab.rename"} {
		f.calls[m] = func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{}, nil }
	}
	reg, s := hubReg(f)
	s.DataDir = t.TempDir()
	routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"workspace":"Alma","text":"fix the bug"}`, 200)
	if ids := s.readSpawned(); js(ids) != `["w1:p9"]` {
		t.Fatalf("spawned %s", js(ids))
	}
	// Continuing a chat: not one Alma opened.
	routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"pane":"p1","text":"go on"}`, 200)
	// Opened with no task: the user's, waiting for them.
	f.calls["tab.create"] = func(*jsonx.Object) (any, *jsonx.Object) {
		return map[string]any{"tab": map[string]any{"tab_id": "t10"}, "root_pane": map[string]any{"pane_id": "w1:p10"}}, nil
	}
	routetest.Obj(t, reg, "POST", "/api/herdr/task", `{"workspace":"Alma"}`, 200)
	if ids := s.readSpawned(); js(ids) != `["w1:p9"]` {
		t.Fatalf("spawned %s", js(ids))
	}
}

func TestMarkSpawnedKeepsTheNewest(t *testing.T) {
	s := &Service{DataDir: t.TempDir()}
	for i := 0; i < spawnedMax+3; i++ {
		s.markSpawned("p" + strconv.Itoa(i))
	}
	ids := s.readSpawned()
	if len(ids) != spawnedMax {
		t.Fatalf("kept %d", len(ids))
	}
	s.markSpawned(ids[0])
	if got := s.readSpawned(); got[len(got)-1] != ids[0] || len(got) != spawnedMax {
		t.Fatalf("re-marked %v", got[len(got)-3:])
	}
	(&Service{}).markSpawned("x") // no DataDir: nothing, no panic
}
