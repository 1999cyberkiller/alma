//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// G27 slice 5, `alma thread send` while Node is idle: on a fresh lazy
// server POST /api/threads/:threadId/send (server/threadsend.go) starts a
// thread-send turn that runs Node-less, with the coordinating thread's
// tools and its system notice; a second send while that turn runs is
// steered into it (and answered by the follow-up turn); run-status counts
// the send; Node never starts. Run alone, on a fresh server:
//
//	ALMA_GO_LAZY_NODE=1 ALMA_CT_LAZY_FRESH=1 CT_RUN='^TestCtG27IdleThreadSend$' sh server-go/scripts/contract.sh go
func TestCtG27IdleThreadSend(t *testing.T) {
	logPath := os.Getenv("ALMA_CT_SERVER_LOG")
	if os.Getenv("ALMA_CT_SERVER") != "go" || os.Getenv("ALMA_GO_LAZY_NODE") != "1" || os.Getenv("ALMA_CT_LAZY_FRESH") != "1" ||
		os.Getenv("ALMA_GO_TURN_BEGIN") == "0" || os.Getenv("ALMA_GO_IDLE_TURN") == "0" || os.Getenv("ALMA_NODE_GO_STARTED_TURN") == "1" ||
		os.Getenv("ALMA_NODE_GEN_LAZY_THREADSEND") == "1" || os.Getenv("ALMA_NODE_LOCAL_STEER") == "1" || logPath == "" {
		t.Skip("idle thread send: go mode, fresh lazy server, Go's turns on")
	}
	g21NoNode(t, logPath, "boot")
	// contract.sh seeds tasks.json with cut-off subagents for B35, which
	// only Node's startup cleanup settles; run-status leaves them to Node
	// (loadIdleTasks), so they wait aside while this test reads it.
	tasksFile := filepath.Join(filepath.Dir(os.Getenv("ALMA_CT_DATA")), ".config", "astra-app", "tasks", "tasks.json")
	if err := os.Rename(tasksFile, tasksFile+".ct-g27t"); err == nil {
		t.Cleanup(func() { os.Rename(tasksFile+".ct-g27t", tasksFile) })
	}
	c := newClient(t)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")
	ws := ctWorkspace(t, c, t.TempDir())
	from := ctThread(t, c, map[string]any{"model": model, "workspaceId": ws["id"], "title": "ct-g27t coordinator"})
	fid := str(from["id"])
	tid := str(ctThread(t, c, map[string]any{"model": model, "workspaceId": ws["id"]})["id"])
	logCount := func(s string) int {
		b, _ := os.ReadFile(logPath)
		return strings.Count(string(b), s)
	}
	sock := wsDial(t, "/ws/threads")
	sock.waitFor(0, 10*time.Second, "generating_snapshot", isType("generating_snapshot"))

	llm.On(tfStream("ct-g27t-steer"), mockllm.Reply{Text: "ct-g27t steer reply"})
	llm.On(tfStream("ct-g27t-task"), mockllm.Reply{Text: "ct-g27t task reply"})
	llm.On(tfStream("ct-g27t hello"), mockllm.Reply{Text: "ct-g27t hi"})

	// The coordinator's interactive turn picks the tools.
	evs := turnEvents(t, sock, tfSend(sock, "generate_response", map[string]any{
		"threadId": fid, "model": model, "enabledMCPServerIds": []any{}, "tools": []any{"Read", "Glob"},
		"userMessage": tfUser("ct-g27t hello"),
	}), fid)
	if indexOf(evs, 0, isType("generation_completed")) < 0 {
		t.Fatalf("interactive turn: types %v", evTypes(evs))
	}

	// Errors answered in Go.
	if e := c.post("/api/threads/"+esc(tid)+"/send", map[string]any{"text": "  "}).Want(400).Obj(); e["error"] != "text required" {
		t.Fatalf("empty text: %v", e)
	}
	if e := c.post("/api/threads/"+esc(tid)+"/send", map[string]any{"text": "x", "fromThreadId": tid}).Want(400).Obj(); e["error"] != "cannot send to the calling thread itself" {
		t.Fatalf("self send: %v", e)
	}
	if e := c.post("/api/threads/ct-g27t-none/send", map[string]any{"text": "x"}).Want(404).Obj(); e["error"] != "Thread not found" {
		t.Fatalf("missing thread: %v", e)
	}

	resp := c.post("/api/threads/"+esc(tid)+"/send", map[string]any{"text": "ct-g27t-task ct-hold-finish", "fromThreadId": fid}).Want(202).Obj()
	if resp["ok"] != true || resp["started"] != true || resp["model"] != model || resp["threadId"] != tid {
		t.Fatalf("send: %v", resp)
	}
	eventually(t, 15*time.Second, "finish held", func() bool { return logCount("finish held") > 0 })
	rs := c.get("/api/threads/" + esc(tid) + "/run-status").Want(200).Obj()
	if r, _ := rs["reasons"].([]any); len(r) < 2 || r[0] != "generating" || r[1] != "sending" {
		t.Fatalf("run-status while the send runs: %v", rs)
	}
	st := c.post("/api/threads/"+esc(tid)+"/send", map[string]any{"text": "ct-g27t-steer now", "fromThreadId": fid}).Want(200).Obj()
	if st["steered"] != true {
		t.Fatalf("busy send: %v", st)
	}
	eventually(t, 30*time.Second, "steer answered", func() bool {
		if b24Generating(t, c, tid) {
			return false
		}
		ids, rows := tfRows(t, c, tid)
		return len(ids) == 4 && assistantText(rows[ids[3]]) == "ct-g27t steer reply"
	})
	tfIdle(t, c, tid)
	<-time.After(1500 * time.Millisecond)
	tfIdle(t, c, tid)
	rs = c.get("/api/threads/" + esc(tid) + "/run-status?reply=1").Want(200).Obj()
	if rs["busy"] != false || dig(rs, "activity", "sending") != float64(0) || dig(rs, "reply", "text") != "ct-g27t steer reply" {
		t.Fatalf("run-status after: %v", rs)
	}
	g21NoNode(t, logPath, "thread send")

	ids, rows := tfRows(t, c, tid)
	if md := dig(rows[ids[0]], "metadata"); dig(md, "automated") != true || dig(md, "fromThreadId") != fid || dig(md, "source") != "thread-send" {
		t.Fatalf("sent row metadata %v", md)
	}
	if assistantText(rows[ids[1]]) != "ct-g27t task reply" {
		t.Fatalf("task reply %v", rows[ids[1]])
	}
	if md := dig(rows[ids[2]], "metadata"); dig(md, "automated") != true || dig(md, "fromThreadId") != fid || dig(md, "steering") != true {
		t.Fatalf("steered row metadata %v", md)
	}
	if n := logCount("[ThreadSend] thread " + tid + ": turn started from Go"); n != 1 {
		t.Fatalf("%d thread-send turns started from Go, want 1", n)
	}
	if n := logCount("Node prepares it"); n != 0 {
		t.Fatalf("%d sends went to Node", n)
	}

	// The task turn's request: the coordinator's tools and the notice,
	// which no stored row carries.
	// (Pieces without quotes or angle brackets, which the body escapes.)
	notice := []string{"This message was sent by another Alma thread, " + fid, "ct-g27t coordinator", "), with `alma thread send`: that session coordinates"}
	var task *mockllm.Request
	var sets []string
	for _, rq := range llm.Requests() {
		if !rq.IsGeneration() || !rq.Stream {
			continue
		}
		sets = append(sets, ctToolNames(&rq))
		if strings.Contains(string(rq.Body), "ct-g27t-task") && task == nil {
			r := rq
			task = &r
		}
	}
	if task == nil {
		t.Fatal("no task request")
	}
	for _, n := range notice {
		if !strings.Contains(string(task.Body), n) {
			t.Fatalf("the task request lacks %q", n)
		}
	}
	if len(sets) != 3 || sets[0] == "" || sets[1] != sets[0] || sets[2] != sets[0] {
		t.Fatalf("tool lists %q, want the coordinator's three times", sets)
	}
	for _, m := range c.get("/api/threads/" + esc(tid) + "/messages").Want(200).Arr() {
		if strings.Contains(firstText(m), "system-notice") {
			t.Fatalf("the notice was stored: %v", m)
		}
	}
}
