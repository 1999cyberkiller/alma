package acphost

import (
	"context"
	"database/sql"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/acpsession"
)

// G398: an ACP provider's test is one session of a throwaway agent, its
// models counted and the agent ended.
func TestG398ProbeSession(t *testing.T) {
	var mu sync.Mutex
	disposed := 0
	var envs [][]string
	var spawn acp.SpawnFunc
	h := New(Deps{
		Hooks:   &fakeHooks{},
		DB:      func() *sql.DB { return nil },
		APIPort: "24001",
		Spawn: func(c string, a []string, cwd string, env []string, w io.Writer) (*acp.AgentProcess, error) {
			mu.Lock()
			envs = append(envs, env)
			mu.Unlock()
			return spawn(c, a, cwd, env, w)
		},
		Stderr: io.Discard,
		Log:    func(string, ...any) {},
		Manager: acpsession.ManagerDeps{
			Dispose: func(s *acpsession.Session, _ bool) {
				mu.Lock()
				disposed++
				mu.Unlock()
				s.Agent.Close()
			},
			ClaudeExecutableEnv: func(string, []string, map[string]*string) map[string]string {
				return map[string]string{"CLAUDE_EXE_TEST": "1"}
			},
			ListProcesses:     func() []acpsession.ProcessInfo { return nil },
			KillTurnCommands:  func(acpsession.TurnCommandPlan) int { return 0 },
			WriteTurnState:    func(string, acpsession.TurnState) {},
			RemoveTurnFile:    func(string) {},
			TurnDir:           filepath.Join(t.TempDir(), "turns"),
			CancelGrace:       10 * time.Millisecond,
			DisableAutoReaper: true,
		},
	})
	t.Cleanup(h.CleanupAll)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	key := "sk-test"
	l := ProbeLaunch{AcpCommand: "codex-acp", Command: "fake-agent", Cwd: "/work", APIEnv: map[string]*string{"OPENAI_API_KEY": &key}}

	// configOptions' model choices.
	spawn = (&fakeAgent{efforts: []string{"low"}}).spawn
	if n, err := h.ProbeSession(ctx, l); n != 2 || err != nil {
		t.Fatalf("config options: %d %v", n, err)
	}
	env := strings.Join(envs[0], "\n")
	if !strings.Contains(env, "OPENAI_API_KEY=sk-test") || !strings.Contains(env, "CLAUDE_EXE_TEST=1") {
		t.Errorf("env lacks the API env or Claude overrides")
	}
	// No models: none counted, no error.
	spawn = (&fakeAgent{}).spawn
	if n, err := h.ProbeSession(ctx, l); n != 0 || err != nil {
		t.Fatalf("no models: %d %v", n, err)
	}
	// An agent that exits on start: what it said, under the configured name.
	spawn = func(_ string, _ []string, _ string, _ []string, w io.Writer) (*acp.AgentProcess, error) {
		_, _ = io.WriteString(w, "Error: no API key\n")
		done := make(chan struct{})
		close(done)
		return &acp.AgentProcess{Stdout: io.NopCloser(strings.NewReader("")), Stdin: g279c2fSink{}, Kill: func() error { return nil },
			Exited: done, ExitStatus: func() (int, string) { return 1, "" }}, nil
	}
	if _, err := h.ProbeSession(ctx, l); err == nil || err.Error() != `"codex-acp" failed to start: Error: no API key` {
		t.Fatalf("exit: %v", err)
	}
	// A JSON-RPC error: its message and detail.
	spawn = func(string, []string, string, []string, io.Writer) (*acp.AgentProcess, error) {
		toR, toW := io.Pipe()
		fromR, fromW := io.Pipe()
		acp.NewConnection(toR, fromW, func(_ context.Context, method string, _ any) (any, error) {
			if method == acp.MethodInitialize {
				return jsjson.Obj("protocolVersion", 1, "agentCapabilities", jsjson.NewObject(), "authMethods", []any{}), nil
			}
			return nil, &acp.RequestError{Code: -32603, Message: "Internal error", Data: jsjson.Obj("details", "auth required")}
		}, func(context.Context, string, any) error { return nil })
		var once sync.Once
		return &acp.AgentProcess{Stdout: fromR, Stdin: toW, Kill: func() error {
			once.Do(func() { toR.Close(); fromW.Close() })
			return nil
		}}, nil
	}
	if _, err := h.ProbeSession(ctx, l); err == nil || err.Error() != "Internal error: auth required" {
		t.Fatalf("rpc error: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if disposed != 4 {
		t.Errorf("disposed %d agents, want 4", disposed)
	}

	// models.availableModels when there are no config options.
	resp := jsjson.Obj("sessionId", "s", "models", jsjson.Obj("availableModels", []any{"a", "b", "c"}))
	if n := probeModelCount(resp); n != 3 {
		t.Errorf("availableModels: %d", n)
	}
	resp = jsjson.Obj("configOptions", []any{jsjson.Obj("category", "model", "options", []any{}), jsjson.Obj("category", "model", "options", []any{1})},
		"models", jsjson.Obj("availableModels", []any{"a"}))
	if n := probeModelCount(resp); n != 1 {
		t.Errorf("first model option empty, fallback: %d", n)
	}
	// Grouped SessionConfigSelectGroup choices (dsh --profile acp) count leaf models (X: @CNSA0422).
	resp = jsjson.Obj("configOptions", []any{
		jsjson.Obj("id", "model", "category", "model", "type", "select", "options", []any{
			jsjson.Obj("group", "magpie", "name", "Magpie", "options", []any{
				jsjson.Obj("value", `["magpie","claude-opus-4-6"]`, "name", "claude-opus-4-6"),
				jsjson.Obj("value", `["magpie","gpt-5"]`, "name", "gpt-5"),
			}),
			jsjson.Obj("group", "empty", "name", "Empty", "options", []any{}),
		}),
	})
	if n := probeModelCount(resp); n != 2 {
		t.Errorf("grouped configOptions: %d, want 2", n)
	}
}
