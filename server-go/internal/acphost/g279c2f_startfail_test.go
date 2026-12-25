package acphost

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

type g279c2fSink struct{}

func (g279c2fSink) Write(p []byte) (int, error) { return len(p), nil }
func (g279c2fSink) Close() error                { return nil }

func TestG279c2fAgentStartFailure(t *testing.T) {
	local := nodebridge.TurnACPConfig{Command: "/bin/codex-acp", Agent: &nodebridge.TurnACPAgent{Command: "codex-acp"}}
	remote := nodebridge.TurnACPConfig{Command: "ssh", Agent: &nodebridge.TurnACPAgent{Command: "claude-code-acp"},
		Remote: &nodebridge.TurnACPRemote{Command: "claude-code-acp", Target: "box"}}
	cases := []struct {
		c    nodebridge.TurnACPConfig
		err  error
		want string
	}{
		{local, &acp.ExitedError{Command: "/bin/codex-acp", Code: 1, Stderr: "npm warn x\nError loading config: unknown variant `max`\n"},
			"\"codex-acp\" failed to start: Error loading config: unknown variant `max`"},
		{local, &acp.ExitedError{Command: "/bin/codex-acp", Code: 2}, `"codex-acp" exited before it was ready (exit code 2)`},
		{remote, &acp.ExitedError{Command: "ssh", Code: 127, Stderr: "sh: claude-code-acp: not found"},
			`"claude-code-acp" failed to start: "claude-code-acp" was not found on box. Install it there (an SSH project's agent runs on its host), or open the project locally.`},
		{remote, &acp.ExitedError{Command: "ssh", Code: 255}, `"claude-code-acp" failed to start: ssh could not connect to box.`},
		{remote, &acp.ExitedError{Command: "ssh", Code: 1, Stderr: "fatal: nope"}, `"claude-code-acp" failed to start: fatal: nope`},
		{local, &acp.SpawnError{Command: "/bin/codex-acp", Err: &exec.Error{Name: "/bin/codex-acp", Err: exec.ErrNotFound}},
			`"codex-acp" could not be started: "/bin/codex-acp" was not found (`},
	}
	for i, c := range cases {
		got := agentStartFailure(c.c, c.err)
		var se *AgentStartError
		if !errors.As(got, &se) || !strings.HasPrefix(se.Msg, c.want) {
			t.Errorf("case %d: %v", i, got)
		}
	}
	if agentStartFailure(local, acp.ErrConnectionClosed) != nil {
		t.Error("a closed connection with no exit is not a start failure")
	}
}

// A turn whose agent exits on start fails at once with what it said, and
// its session is gone.
func TestG279c2fModelFailsFast(t *testing.T) {
	disposed := 0
	h := New(Deps{
		Hooks:   &fakeHooks{},
		DB:      func() *sql.DB { return nil },
		APIPort: "24001",
		Spawn: func(_ string, _ []string, _ string, _ []string, w io.Writer) (*acp.AgentProcess, error) {
			_, _ = io.WriteString(w, "Error: no API key\n")
			done := make(chan struct{})
			close(done)
			return &acp.AgentProcess{Stdout: io.NopCloser(strings.NewReader("")), Stdin: g279c2fSink{}, Kill: func() error { return nil },
				Exited: done, ExitStatus: func() (int, string) { return 1, "" }}, nil
		},
		Stderr: io.Discard,
		Log:    func(string, ...any) {},
		Manager: acpsession.ManagerDeps{
			Dispose:             func(*acpsession.Session, bool) { disposed++ },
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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := nodebridge.TurnACPConfig{Command: "fake-agent", Cwd: "/work"}
	_, err := h.Model(ctx, &nodebridge.TurnPrepareResponse{ThreadID: "th", ProviderID: "p", ModelID: "m",
		ACP: &nodebridge.TurnACP{Config: c, AcpCommand: "fake-agent"}}, nil)
	var se *AgentStartError
	if !errors.As(err, &se) || se.Msg != `"fake-agent" failed to start: Error: no API key` {
		t.Fatalf("got %v", err)
	}
	if disposed != 1 {
		t.Fatalf("disposed %d", disposed)
	}
}
