//go:build contract

package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// G28b, a background shell in a Node-less turn: on a fresh lazy server a
// turn whose model starts a run_in_background Bash runs it in Go, and
// Node stays down while the shell runs (run-status reads it as
// background-shell from Go) and while its completion waits out the
// debounce (resume-pending). Go then runs the background-resume turn
// itself, so Node never starts (with ALMA_NODE_BG_RESUME_TURN=1 Node's
// flush resumes the thread instead). Run
// alone, on a fresh server:
//
//	ALMA_GO_LAZY_NODE=1 ALMA_CT_LAZY_FRESH=1 CT_RUN='^TestCtG28bIdleBgShell$' sh server-go/scripts/contract.sh go
func TestCtG28bIdleBgShell(t *testing.T) {
	logPath := os.Getenv("ALMA_CT_SERVER_LOG")
	if os.Getenv("ALMA_CT_SERVER") != "go" || os.Getenv("ALMA_GO_LAZY_NODE") != "1" || os.Getenv("ALMA_CT_LAZY_FRESH") != "1" ||
		os.Getenv("ALMA_GO_TURN_BEGIN") == "0" || os.Getenv("ALMA_GO_IDLE_TURN") == "0" || os.Getenv("ALMA_NODE_GEN_BASH") == "1" ||
		os.Getenv("ALMA_NODE_BG_RESUME") == "1" || logPath == "" {
		t.Skip("idle background shell: go mode, fresh lazy server, Go's turns, Bash block and resume on")
	}
	g21NoNode(t, logPath, "boot")
	// The seeded cut-off subagents leave run-status to Node (as in
	// TestCtG27IdleThreadSend): they wait aside.
	tasksFile := filepath.Join(filepath.Dir(os.Getenv("ALMA_CT_DATA")), ".config", "astra-app", "tasks", "tasks.json")
	if err := os.Rename(tasksFile, tasksFile+".ct-g28b"); err == nil {
		t.Cleanup(func() { os.Rename(tasksFile+".ct-g28b", tasksFile) })
	}
	c := newClient(t)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")
	ws := ctWorkspace(t, c, t.TempDir())
	tid := str(ctThread(t, c, map[string]any{"model": model, "workspaceId": ws["id"]})["id"])
	sock := wsDial(t, "/ws/threads")
	sock.waitFor(0, 10*time.Second, "generating_snapshot", isType("generating_snapshot"))

	gate := t.TempDir() + "/go"
	cmd := `while [ ! -e '` + gate + `' ]; do sleep 0.1; done; echo ct-g28b-bg-out`
	args, _ := json.Marshal(map[string]any{"command": cmd, "description": "contract test", "run_in_background": true})
	llm.Once(tfStream("ct-g28b start"), mockllm.Reply{
		ToolCalls: []mockllm.ToolCall{{ID: "call_ct_g28b", Name: "Bash", Args: string(args)}},
	})
	llm.On(tfStream("ct-g28b start"), mockllm.Reply{Text: "ct-g28b started"})
	llm.On(tfStream("A background task you started has finished"), mockllm.Reply{Text: "ct-g28b resumed"})
	evs := turnEvents(t, sock, tfSend(sock, "generate_response", map[string]any{
		"threadId": tid, "model": model, "enabledMCPServerIds": []any{}, "tools": []any{"Bash", "BashOutput", "Read"},
		"userMessage": tfUser("ct-g28b start"),
	}), tid)
	if indexOf(evs, 0, isType("generation_completed")) < 0 {
		t.Fatalf("turn: types %v", evTypes(evs))
	}
	tfIdle(t, c, tid)
	reasons := func() string {
		b, _ := json.Marshal(c.get("/api/threads/" + esc(tid) + "/run-status").Want(200).Obj()["reasons"])
		return string(b)
	}
	if r := reasons(); r != `["background-shell"]` {
		t.Fatalf("run-status reasons %s while the shell runs", r)
	}
	g21NoNode(t, logPath, "the background shell's start")

	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	eventually(t, 10*time.Second, "resume pending", func() bool { return reasons() == `["resume-pending"]` })
	g21NoNode(t, logPath, "the background shell's completion")

	// The resume turn resumes the thread.
	var note string
	eventually(t, 90*time.Second, "resumed reply", func() bool {
		note = ""
		resumed := false
		for _, m := range c.get("/api/threads/" + esc(tid) + "/messages").Want(200).Arr() {
			if dig(m, "message", "role") == "user" && strings.Contains(assistantText(m), "A background task you started has finished") {
				note = assistantText(m)
			}
			if assistantText(m) == "ct-g28b resumed" {
				resumed = true
			}
		}
		return note != "" && resumed
	})
	if !strings.Contains(note, `"`+cmd[:40]) || !strings.Contains(note, "succeeded") || !strings.Contains(note, "ct-g28b-bg-out") {
		t.Fatalf("resume note %q", note)
	}
	if os.Getenv("ALMA_NODE_BG_RESUME_TURN") != "1" {
		g21NoNode(t, logPath, "the background-resume turn")
	}
}
