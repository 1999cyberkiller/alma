package acphost

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/acpsession"
)

// g442Host is a host whose agents come from spawn.
func g442Host(t *testing.T, spawn *acp.SpawnFunc, spawns *int) *Host {
	t.Helper()
	var mu sync.Mutex
	h := New(Deps{
		Hooks:   &fakeHooks{},
		DB:      func() *sql.DB { return nil },
		APIPort: "24001",
		Spawn: func(c string, a []string, cwd string, env []string, w io.Writer) (*acp.AgentProcess, error) {
			mu.Lock()
			*spawns++
			mu.Unlock()
			return (*spawn)(c, a, cwd, env, w)
		},
		Stderr: io.Discard,
		Log:    func(string, ...any) {},
		Manager: acpsession.ManagerDeps{
			Dispose:             func(s *acpsession.Session, _ bool) { s.Agent.Close() },
			ClaudeExecutableEnv: func(string, []string, map[string]*string) map[string]string { return nil },
			ListProcesses:       func() []acpsession.ProcessInfo { return nil },
			KillTurnCommands:    func(acpsession.TurnCommandPlan) int { return 0 },
			WriteTurnState:      func(string, acpsession.TurnState) {},
			RemoveTurnFile:      func(string) {},
			TurnDir:             filepath.Join(t.TempDir(), "turns"),
			CancelGrace:         10 * time.Millisecond,
			DisableAutoReaper:   true,
		},
	})
	t.Cleanup(h.CleanupAll)
	return h
}

// g442Silent is an agent that initializes but never answers session/new.
func g442Silent(stderr string) acp.SpawnFunc {
	return func(_ string, _ []string, _ string, _ []string, w io.Writer) (*acp.AgentProcess, error) {
		if stderr != "" {
			_, _ = io.WriteString(w, stderr)
		}
		toR, toW := io.Pipe()
		fromR, fromW := io.Pipe()
		block := make(chan struct{})
		acp.NewConnection(toR, fromW, func(ctx context.Context, method string, _ any) (any, error) {
			if method == acp.MethodInitialize {
				return jsjson.Obj("protocolVersion", 1, "agentCapabilities", jsjson.NewObject(), "authMethods", []any{}), nil
			}
			select {
			case <-block:
			case <-ctx.Done():
			}
			return nil, errors.New("closed")
		}, func(context.Context, string, any) error { return nil })
		var once sync.Once
		return &acp.AgentProcess{Stdout: fromR, Stdin: toW, Kill: func() error {
			once.Do(func() { close(block); toR.Close(); fromW.Close() })
			return nil
		}}, nil
	}
}

// G442: model discovery is one session of a throwaway agent, its
// session/new answer as JSON; npx gets a second try after a cache purge;
// a failure says what the agent said where it said something.
func TestG442DiscoverSession(t *testing.T) {
	var spawn acp.SpawnFunc
	spawns := 0
	h := g442Host(t, &spawn, &spawns)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	l := ProbeLaunch{AcpCommand: "claude-code-acp", Command: "fake-agent", Cwd: "/work", Timeout: 300 * time.Millisecond}

	spawn = (&fakeAgent{efforts: []string{"low", "high"}}).spawn
	b, err := h.DiscoverSession(ctx, l)
	if err != nil || !strings.Contains(string(b), `"configOptions"`) || !strings.Contains(string(b), `"sessionId"`) {
		t.Fatalf("session: %s %v", b, err)
	}

	// Silent agent, not npx: one try, the timeout message.
	spawns = 0
	purged := 0
	l.Purge = func() { purged++ }
	spawn = g442Silent("")
	_, err = h.DiscoverSession(ctx, l)
	if err == nil || err.Error() != `Timeout: "claude-code-acp" did not respond. Make sure it is installed and working.` || spawns != 1 || purged != 0 {
		t.Fatalf("timeout: %v (spawns %d, purged %d)", err, spawns, purged)
	}
	var said interface{ AcpAgentSaid() bool }
	if errors.As(err, &said) {
		t.Error("a silent agent said something")
	}

	// npx: a purge and a second try; what it printed is what it said.
	spawns = 0
	l.Launcher = "npx"
	spawn = g442Silent("Error: Invalid API key\n")
	_, err = h.DiscoverSession(ctx, l)
	if err == nil || err.Error() != `"claude-code-acp" failed to start: Error: Invalid API key` || spawns != 2 || purged != 1 {
		t.Fatalf("npx retry: %v (spawns %d, purged %d)", err, spawns, purged)
	}
	if !errors.As(err, &said) {
		t.Error("not marked as said")
	}

	// A spawn that fails outright: no retry, said under the configured name.
	spawns, purged = 0, 0
	spawn = func(string, []string, string, []string, io.Writer) (*acp.AgentProcess, error) {
		return nil, &exec.Error{Name: "fake-agent", Err: exec.ErrNotFound}
	}
	_, err = h.DiscoverSession(ctx, l)
	if err == nil || !strings.HasPrefix(err.Error(), `"claude-code-acp" could not be started: "fake-agent" was not found`) || spawns != 1 || purged != 0 || !errors.As(err, &said) {
		t.Fatalf("spawn: %v (spawns %d, purged %d)", err, spawns, purged)
	}
}

// DiscoverSession probes every choice in the "model" config option so non-default
// models (e.g. agy acp's gemini-4-hydrogen, gemini-4-carbon, claude-opus-5-5)
// carry their exact thought_level and Fast capabilities immediately on Fetch
// Models (Discord: tangcuyu).
func TestG442DiscoverSessionProbesPerModelCapabilities(t *testing.T) {
	perModel := map[string][]string{
		"gemini-4-neon":          {"low", "medium", "high", "xhigh"},
		"gemini-4-hydrogen":      {"low", "medium", "high", "xhigh"},
		"gemini-4-carbon":        {"low", "medium", "high"},
		"gemini-pro-orchestrator": {},
	}
	cur := "gemini-4-neon"
	optsFor := func(model string) []any {
		eff := []any{}
		for _, v := range perModel[model] {
			eff = append(eff, jsjson.Obj("value", v, "name", v))
		}
		out := []any{
			jsjson.Obj("id", "model", "name", "Model", "category", "model", "type", "select", "currentValue", model,
				"options", []any{
					jsjson.Obj("value", "gemini-4-neon", "name", "Gemini 4 Neon"),
					jsjson.Obj("value", "gemini-4-hydrogen", "name", "Gemini 4 Hydrogen"),
					jsjson.Obj("value", "gemini-4-carbon", "name", "Gemini 4 Carbon"),
					jsjson.Obj("value", "gemini-pro-orchestrator", "name", "Orchestrator"),
				}),
			jsjson.Obj("id", "thought_level", "name", "Thinking Level", "category", "thought_level", "type", "select", "currentValue", "high", "options", eff),
		}
		if model == "gemini-4-hydrogen" {
			out = append(out, jsjson.Obj("id", "fast-mode", "category", "speed", "type", "select", "currentValue", "off",
				"options", []any{jsjson.Obj("value", "off"), jsjson.Obj("value", "on")}))
		}
		return out
	}

	var spawn acp.SpawnFunc = func(_ string, _ []string, _ string, _ []string, _ io.Writer) (*acp.AgentProcess, error) {
		toR, toW := io.Pipe()
		fromR, fromW := io.Pipe()
		acp.NewConnection(toR, fromW, func(_ context.Context, method string, params any) (any, error) {
			switch method {
			case acp.MethodInitialize:
				return jsjson.Obj("protocolVersion", 1, "agentCapabilities", jsjson.NewObject(), "authMethods", []any{}), nil
			case acp.MethodSessionNew:
				return jsjson.Obj("sessionId", "s-agy", "configOptions", optsFor(cur)), nil
			case acp.MethodSessionSetConfigOption:
				b, _ := jsjson.Marshal(params)
				var req struct{ ConfigID, Value string }
				_ = json.Unmarshal(b, &req)
				if req.ConfigID == "model" {
					return jsjson.Obj("configOptions", optsFor(req.Value)), nil
				}
			}
			return jsjson.NewObject(), nil
		}, func(context.Context, string, any) error { return nil })
		var once sync.Once
		return &acp.AgentProcess{Stdout: fromR, Stdin: toW, Kill: func() error {
			once.Do(func() { toR.Close(); fromW.Close() })
			return nil
		}}, nil
	}
	spawns := 0
	h := g442Host(t, &spawn, &spawns)
	b, err := h.DiscoverSession(context.Background(), ProbeLaunch{AcpCommand: "agy", Command: "agy", Args: []string{"acp"}, Cwd: "/work", Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		AlmaModelCaps map[string]struct {
			EffortValues []string `json:"effortValues"`
			Fast         bool     `json:"fast"`
		} `json:"_almaModelCaps"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatalf("unmarshal: %v (%s)", err, b)
	}
	if strings.Join(got.AlmaModelCaps["gemini-4-neon"].EffortValues, ",") != "low,medium,high,xhigh" {
		t.Errorf("neon: %+v", got.AlmaModelCaps["gemini-4-neon"])
	}
	if strings.Join(got.AlmaModelCaps["gemini-4-hydrogen"].EffortValues, ",") != "low,medium,high,xhigh" || !got.AlmaModelCaps["gemini-4-hydrogen"].Fast {
		t.Errorf("hydrogen: %+v", got.AlmaModelCaps["gemini-4-hydrogen"])
	}
	if strings.Join(got.AlmaModelCaps["gemini-4-carbon"].EffortValues, ",") != "low,medium,high" || got.AlmaModelCaps["gemini-4-carbon"].Fast {
		t.Errorf("carbon: %+v", got.AlmaModelCaps["gemini-4-carbon"])
	}
	if len(got.AlmaModelCaps["gemini-pro-orchestrator"].EffortValues) != 0 {
		t.Errorf("orchestrator should have no efforts: %+v", got.AlmaModelCaps["gemini-pro-orchestrator"])
	}
}
