package herdr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// A workspace in a git repository says so, with the worktree choice its
// computer remembers; the switch moves at once, goes back when the
// computer refuses, and a new tab asks for the worktree.
func TestWorktreeSetting(t *testing.T) {
	var mu sync.Mutex
	var puts []map[string]any
	var rpcs []map[string]any
	refuse := false
	kept := WorktreeSetting{Base: "develop"} // what the computer remembers
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/info", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"online":true}`)) })
	mux.HandleFunc("/api/herdr/worktree-settings", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		puts = append(puts, body)
		no := refuse
		mu.Unlock()
		if no {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"message":"Not a branch name: a..b"}}`))
			return
		}
		mu.Lock()
		if v, ok := body["on"].(bool); ok {
			kept.On = v
		}
		if v, ok := body["base"].(string); ok {
			kept.Base = v
		}
		b, _ := json.Marshal(map[string]any{"workspace": body["workspace"], "on": kept.On, "base": kept.Base})
		mu.Unlock()
		_, _ = w.Write(b)
	})
	mux.HandleFunc("/api/herdr/rpc", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		rpcs = append(rpcs, body)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"result":{"pane_id":"p9"}}`))
	})
	mux.HandleFunc("/ws/herdr", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"snapshot","snapshot":{"workspaces":[
			{"workspace_id":"w1","label":"app","git_repo":true,"worktree_setting":{"on":false,"base":"develop"}},
			{"workspace_id":"w2","label":"notes"}],"tabs":[],"panes":[]}}`))
		<-r.Context().Done()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s := NewStore(BackendFor(LocalHostID, srv.URL, ""))
	s.Start()
	t.Cleanup(s.Stop)
	ctx := context.Background()

	for end := time.Now().Add(5 * time.Second); s.State().Snapshot.FindWorkspace("w1") == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no snapshot")
		}
	}
	w1, w2 := *s.State().Snapshot.FindWorkspace("w1"), *s.State().Snapshot.FindWorkspace("w2")
	if !w1.GitRepo || w1.Worktree != (WorktreeSetting{On: false, Base: "develop"}) {
		t.Fatalf("w1 %+v", w1)
	}
	if w2.GitRepo || w2.Worktree != (WorktreeSetting{}) {
		t.Fatalf("w2 %+v", w2)
	}

	on := true
	got, err := s.SetWorktree(ctx, "w1", &on, nil)
	if err != nil || got != (WorktreeSetting{On: true, Base: "develop"}) {
		t.Fatalf("set on: %+v, %v", got, err)
	}
	if w := s.State().Snapshot.FindWorkspace("w1"); !w.Worktree.On || w.Worktree.Base != "develop" {
		t.Fatalf("after on %+v", w.Worktree)
	}

	refuse = true
	bad := "a..b"
	if _, err := s.SetWorktree(ctx, "w1", nil, &bad); err == nil || err.Error() != "Not a branch name: a..b" {
		t.Fatalf("refused: %v", err)
	}
	if w := s.State().Snapshot.FindWorkspace("w1"); w.Worktree != (WorktreeSetting{On: true, Base: "develop"}) {
		t.Fatalf("not put back: %+v", w.Worktree)
	}

	if _, err := s.NewAgentTab(ctx, w1, "/r/app", "", true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NewAgentTab(ctx, w2, "/r/notes", "", false); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(puts) != 2 || puts[0]["on"] != true || puts[0]["base"] != nil || puts[1]["base"] != "a..b" || puts[1]["on"] != nil {
		t.Fatalf("puts %v", puts)
	}
	p0, _ := rpcs[0]["params"].(map[string]any)
	p1, _ := rpcs[1]["params"].(map[string]any)
	if rpcs[0]["method"] != "tab.create" || p0["worktree"] != true || p0["cwd"] != "/r/app" {
		t.Fatalf("rpc 0 %v", rpcs[0])
	}
	if _, ok := p1["worktree"]; ok {
		t.Fatalf("rpc 1 asked for a worktree: %v", rpcs[1])
	}
}

// A tab asked for with steps sends a progress id; the steps the host's
// Alma sends under it reach that caller alone, and only while it waits.
func TestNewAgentTabSteps(t *testing.T) {
	var s *Store
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/rpc", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Params struct {
				Worktree map[string]any `json:"worktree"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		id, _ := body.Params.Worktree["progress"].(string)
		if !strings.HasPrefix(id, "wt-") {
			t.Errorf("worktree %v", body.Params.Worktree)
		}
		// As /ws/herdr would bring them, while the call waits.
		s.apply(map[string]any{"type": "worktree_progress", "id": "someone-else", "step": "repo", "detail": "x"})
		s.apply(map[string]any{"type": "worktree_progress", "id": id, "step": "fetch", "detail": "origin"})
		s.apply(map[string]any{"type": "worktree_progress", "id": id, "step": "dir", "detail": "~/astra-app/worktrees/app/calm-fox"})
		_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"root_pane": map[string]any{"pane_id": "p1"}}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s = NewStore(BackendFor(LocalHostID, srv.URL, ""))
	var heard []WorktreeStep
	id, err := s.NewAgentTabSteps(context.Background(), Workspace{ID: "w1"}, "/r/app", "", true, func(st WorktreeStep) { heard = append(heard, st) })
	if err != nil || id != "p1" {
		t.Fatalf("id %q err %v", id, err)
	}
	if len(heard) != 2 || heard[0] != (WorktreeStep{"fetch", "origin"}) || heard[1].Step != "dir" {
		t.Fatalf("heard %+v", heard)
	}
	if len(s.worktreeSteps) != 0 {
		t.Fatalf("still listening: %v", s.worktreeSteps)
	}
	// Late news finds nobody.
	s.apply(map[string]any{"type": "worktree_progress", "id": "wt-gone", "step": "open"})
}

func TestNewAgentTabPromptSteps(t *testing.T) {
	origStart, origPrompt, origSettle := startRetryFor, promptRetry, promptSettle
	startRetryFor, promptRetry, promptSettle = 5*time.Millisecond, 5*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { startRetryFor, promptRetry, promptSettle = origStart, origPrompt, origSettle })

	var (
		s          *Store
		mu         sync.Mutex
		startCalls int
		promptCall int
		startedAs  string
		prompted   map[string]any
		mode       = "ok"
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/rpc", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		cur := mode
		mu.Unlock()
		switch body.Method {
		case "tab.create":
			if cur == "tab_fail" {
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "worktree_failed", "message": "branch exists"}})
				return
			}
			if wt, ok := body.Params["worktree"].(map[string]any); ok {
				id, _ := wt["progress"].(string)
				s.apply(map[string]any{"type": "worktree_progress", "id": id, "step": "fetch", "detail": "origin"})
				s.apply(map[string]any{"type": "worktree_progress", "id": id, "step": "open", "detail": "calm-fox"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"root_pane": map[string]any{"pane_id": "p7"}}})
		case "agent.start":
			mu.Lock()
			startCalls++
			n := startCalls
			startedAs, _ = body.Params["name"].(string)
			mu.Unlock()
			if n == 1 && cur == "ok" {
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "invalid_state", "message": "pane p7 is not an available shell"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{}})
		case "agent.prompt":
			mu.Lock()
			promptCall++
			n := promptCall
			prompted = body.Params
			mu.Unlock()
			if cur == "blocked" {
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "agent_blocked", "message": "trust this folder?"}})
				return
			}
			if n == 1 && cur == "ok" {
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "agent_not_ready", "message": "warming up"}})
				return
			}
			if n == 2 && cur == "ok" {
				_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "unavailable", "message": "terminal is still starting"}})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{}})
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s = NewStore(BackendFor(LocalHostID, srv.URL, ""))

	var heard []WorktreeStep
	id, err := s.NewAgentTabPromptSteps(context.Background(), Workspace{ID: "w1"}, "/r/app", "claude", true, "hello", func(st WorktreeStep) {
		heard = append(heard, st)
	})
	if err != nil || id != "p7" {
		t.Fatalf("ok path: id=%q err=%v", id, err)
	}
	wantSteps := []WorktreeStep{{"fetch", "origin"}, {"open", "calm-fox"}, {"agent", "Claude"}, {"send", ""}}
	if len(heard) != len(wantSteps) {
		t.Fatalf("steps=%+v want %+v", heard, wantSteps)
	}
	for i := range wantSteps {
		if heard[i] != wantSteps[i] {
			t.Fatalf("step %d = %+v want %+v", i, heard[i], wantSteps[i])
		}
	}
	if prompted["target"] != startedAs || !strings.HasPrefix(startedAs, "claude-") || prompted["text"] != "hello" {
		t.Fatalf("prompted=%v startedAs=%q", prompted, startedAs)
	}
	if startCalls != 2 || promptCall != 3 {
		t.Fatalf("retries: startCalls=%d promptCall=%d", startCalls, promptCall)
	}

	// Worktree failure returns no pane id and never invokes agent.start.
	mu.Lock()
	mode, startCalls, promptCall = "tab_fail", 0, 0
	mu.Unlock()
	id, err = s.NewAgentTabPromptSteps(context.Background(), Workspace{ID: "w1"}, "/r/app", "claude", true, "hello", nil)
	if id != "" || err == nil || !strings.Contains(err.Error(), "branch exists") || startCalls != 0 {
		t.Fatalf("tab_fail: id=%q err=%v startCalls=%d", id, err, startCalls)
	}

	// Failure after tab.create returns the created pane id alongside the error.
	mu.Lock()
	mode, startCalls, promptCall = "blocked", 0, 0
	mu.Unlock()
	id, err = s.NewAgentTabPromptSteps(context.Background(), Workspace{ID: "w1"}, "/r/app", "claude", true, "hello", nil)
	if id != "p7" || err == nil || !strings.Contains(err.Error(), "trust this folder") {
		t.Fatalf("blocked: id=%q err=%v", id, err)
	}

	// Without worktree, emits open before agent and send.
	mu.Lock()
	mode, startCalls, promptCall = "plain", 0, 0
	mu.Unlock()
	heard = nil
	id, err = s.NewAgentTabPromptSteps(context.Background(), Workspace{ID: "w1"}, "/r/app", "claude", false, "hi", func(st WorktreeStep) {
		heard = append(heard, st)
	})
	if err != nil || id != "p7" {
		t.Fatalf("plain: id=%q err=%v", id, err)
	}
	wantPlain := []WorktreeStep{{"open", ""}, {"agent", "Claude"}, {"send", ""}}
	if len(heard) != len(wantPlain) {
		t.Fatalf("plain steps=%+v want %+v", heard, wantPlain)
	}
	for i := range wantPlain {
		if heard[i] != wantPlain[i] {
			t.Fatalf("plain step %d = %+v want %+v", i, heard[i], wantPlain[i])
		}
	}
}
