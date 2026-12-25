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

// G30, BashOutput's filter and the Bash tool's PR detection in a Node-less
// turn: a fresh lazy server's turn runs a Bash call printing a pull request
// URL (the thread's workspace is no worktree: Go logs the skip) and starts a
// background shell; the next turn reads it with BashOutput and a filter,
// which Go applies as new RegExp(filter, 'i') would. Node never starts.
// With ALMA_NODE_BASH_FILTER=1 the filter wakes Node. Run alone, on a fresh
// server:
//
//	ALMA_GO_LAZY_NODE=1 ALMA_CT_LAZY_FRESH=1 CT_RUN='^TestCtG30IdleBashOps$' sh server-go/scripts/contract.sh go
func TestCtG30IdleBashOps(t *testing.T) {
	logPath := os.Getenv("ALMA_CT_SERVER_LOG")
	if os.Getenv("ALMA_CT_SERVER") != "go" || os.Getenv("ALMA_GO_LAZY_NODE") != "1" || os.Getenv("ALMA_CT_LAZY_FRESH") != "1" ||
		os.Getenv("ALMA_GO_TURN_BEGIN") == "0" || os.Getenv("ALMA_GO_IDLE_TURN") == "0" || os.Getenv("ALMA_NODE_GEN_BASH") == "1" || logPath == "" {
		t.Skip("idle Bash ops: go mode, fresh lazy server, Go's turns and Bash block on")
	}
	g21NoNode(t, logPath, "boot")
	tasksFile := filepath.Join(filepath.Dir(os.Getenv("ALMA_CT_DATA")), ".config", "astra-app", "tasks", "tasks.json")
	if err := os.Rename(tasksFile, tasksFile+".ct-g30"); err == nil {
		t.Cleanup(func() { os.Rename(tasksFile+".ct-g30", tasksFile) })
	}
	c := newClient(t)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")
	ws := ctWorkspace(t, c, t.TempDir())
	tid := str(ctThread(t, c, map[string]any{"model": model, "workspaceId": ws["id"]})["id"])
	sock := wsDial(t, "/ws/threads")
	sock.waitFor(0, 10*time.Second, "generating_snapshot", isType("generating_snapshot"))
	tools := []any{"Bash", "BashOutput", "Read"}

	gate := t.TempDir() + "/go"
	t.Cleanup(func() { os.WriteFile(gate, nil, 0o644) })
	prArgs, _ := json.Marshal(map[string]any{"command": "echo 'https://github.com/ct-o/ct-r/pull/7'", "description": "pr"})
	bgArgs, _ := json.Marshal(map[string]any{"command": `printf 'alpha\nct-BETA one\nbeta two\ngamma\n'; while [ ! -e '` + gate + `' ]; do sleep 0.1; done`,
		"description": "bg", "run_in_background": true})
	llm.Once(tfStream("ct-g30 start"), mockllm.Reply{ToolCalls: []mockllm.ToolCall{
		{ID: "call_ct_g30_pr", Name: "Bash", Args: string(prArgs)},
		{ID: "call_ct_g30_bg", Name: "Bash", Args: string(bgArgs)},
	}})
	llm.On(tfStream("ct-g30 start"), mockllm.Reply{Text: "ct-g30 started"})
	llm.On(tfStream("A background task you started has finished"), mockllm.Reply{Text: "ct-g30 resumed"})
	evs := turnEvents(t, sock, tfSend(sock, "generate_response", map[string]any{
		"threadId": tid, "model": model, "enabledMCPServerIds": []any{}, "tools": tools, "userMessage": tfUser("ct-g30 start"),
	}), tid)
	if indexOf(evs, 0, isType("generation_completed")) < 0 {
		t.Fatalf("turn: types %v", evTypes(evs))
	}
	tfIdle(t, c, tid)
	var bashID string
	for _, m := range c.get("/api/threads/" + esc(tid) + "/messages").Want(200).Arr() {
		parts, _ := dig(m, "message", "parts").([]any)
		for _, p := range parts {
			if dig(p, "toolCallId") == "call_ct_g30_bg" {
				bashID = str(dig(p, "output", "bash_id"))
			}
		}
	}
	if bashID == "" {
		t.Fatal("no bash_id for the background shell")
	}
	eventually(t, 10*time.Second, "the PR detection's log line", func() bool {
		b, _ := os.ReadFile(logPath)
		return strings.Contains(string(b), "[Bash PR Detection] Workspace is not a worktree, skipping PR persistence")
	})
	g21NoNode(t, logPath, "the PR detection")

	readArgs, _ := json.Marshal(map[string]any{"bash_id": bashID, "block": true, "timeout": 2000, "filter": `^ct-\w+|TWO$`})
	llm.Once(tfStream("ct-g30 read"), mockllm.Reply{ToolCalls: []mockllm.ToolCall{{ID: "call_ct_g30_read", Name: "BashOutput", Args: string(readArgs)}}})
	llm.On(tfStream("ct-g30 read"), mockllm.Reply{Text: "ct-g30 read done"})
	evs = turnEvents(t, sock, tfSend(sock, "generate_response", map[string]any{
		"threadId": tid, "model": model, "enabledMCPServerIds": []any{}, "tools": tools, "userMessage": tfUser("ct-g30 read"),
	}), tid)
	if indexOf(evs, 0, isType("generation_completed")) < 0 {
		t.Fatalf("read turn: types %v", evTypes(evs))
	}
	tfIdle(t, c, tid)
	var out any
	for _, m := range c.get("/api/threads/" + esc(tid) + "/messages").Want(200).Arr() {
		parts, _ := dig(m, "message", "parts").([]any)
		for _, p := range parts {
			if dig(p, "toolCallId") == "call_ct_g30_read" {
				out = dig(p, "output", "stdout")
			}
		}
	}
	if os.Getenv("ALMA_NODE_BASH_FILTER") == "1" {
		if b, _ := os.ReadFile(logPath); !strings.Contains(string(b), "[GoLazy] wake") {
			t.Fatal("kill switch: the filter did not go to Node")
		}
	} else {
		g21NoNode(t, logPath, "the filtered BashOutput")
	}
	if out != "ct-BETA one\nbeta two" {
		t.Fatalf("filtered stdout %q", out)
	}
}
