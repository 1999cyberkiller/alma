//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// go-bridge(task-event): a Go-run subagent's progress events reach Node
// pushed on the bridge socket instead of one /turn/task-run call each.
// What the client sees is the same as in node mode, in the same order: the
// subagent's added / delta / completed events (the completed one after
// every delta, carrying the final text), between the parent's rows and its
// generation_completed; the task log holds the tool line. In go mode the
// log says the events were pushed; under ALMA_NODE_TASK_EVENT=1 it does not.

func taskEventPushInGo() bool {
	return b24Turns() && ctEnvOff("ALMA_NODE_TASK_EVENT") && ctEnvOff("ALMA_NODE_TASK_RUN")
}

func ctEnvOff(name string) bool { return os.Getenv(name) != "1" }

func TestCtTaskEventPush(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	dir := filepath.Join(home, ".config", "astra-app", "tasks")
	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)
	logFrom := 0
	if b24HasLog(t) {
		logFrom = len(b24Log(t))
	}
	tag := uniq("ct-tevent")
	subPrompt := "EVTASK " + tag
	subFinal := "EVRESULT " + tag
	parentCall, subCall := "call_tev_task", "call_tev_bash"
	llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(subCall) }, mockllm.Reply{Text: subFinal})
	llm.Once(func(r *mockllm.Request) bool {
		return r.Stream && strings.Contains(r.LastUserText(), subPrompt) && !r.HasToolResult(subCall)
	}, mockllm.Reply{ToolCalls: []mockllm.ToolCall{{ID: subCall, Name: "Bash", Args: `{"command":"echo tev-sub-ok","description":"contract test"}`}}})
	llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(parentCall) }, mockllm.Reply{Text: "parent done " + tag})
	llm.Once(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag+"-go") }, mockllm.Reply{
		ToolCalls: []mockllm.ToolCall{{ID: parentCall, Name: "Task", Args: `{"description":"event subtask","prompt":"` + subPrompt + `","subagent_type":"general-purpose","model":"` + model + `"}`}},
	})

	tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
	ws := wsDial(t, "/ws/threads")
	mark := generate(t, ws, tid, model, tag+"-go")
	evs := turnEvents(t, ws, mark, tid)
	if indexOf(evs, 0, isType("generation_completed")) < 0 {
		t.Fatalf("turn did not complete; types %v", evTypes(evs))
	}

	// The client's view, consecutive repeats collapsed (the delta count
	// follows the chunking).
	var seq []string
	final := false
	for _, m := range ws.since(mark) {
		ty := str(m["type"])
		switch {
		case strings.HasPrefix(ty, "subagent_"):
			if !strings.Contains(string(mustJSON(m)), tid) {
				continue
			}
			if ty == "subagent_message_completed" {
				final = strings.Contains(string(mustJSON(m)), subFinal)
			}
		case ty == "message_added" || ty == "generation_completed":
			if !strings.Contains(string(mustJSON(m)), tid) {
				continue
			}
			if ty == "message_added" {
				d, _ := m["data"].(map[string]any)
				msg, _ := d["message"].(map[string]any)
				ty += " " + str(msg["role"])
			}
		default:
			continue
		}
		if len(seq) == 0 || seq[len(seq)-1] != ty {
			seq = append(seq, ty)
		}
	}
	lines := []string{"events " + strings.Join(seq, " > "), "completed carries final " + boolStr(final)}

	rec := ctTaskRecord(t, dir, subPrompt, "completed")
	var roles []string
	tool := ""
	for _, l := range ctTaskLog(t, rec) {
		role, text, _ := strings.Cut(l, ": ")
		roles = append(roles, role)
		if role == "tool" {
			tool = strings.SplitN(text, "\n", 2)[0]
		}
	}
	lines = append(lines, "task log "+strings.Join(roles, ","), "tool line "+tool)
	goldenCompare(t, "task-event-push.golden.txt", lines)

	if !b24HasLog(t) {
		return
	}
	all := b24Log(t)[logFrom:]
	pushed := strings.Contains(all, "progress events pushed to Node")
	if b24Turns() && strings.Contains(all, "runs in Go (Go drives the task)") {
		if pushed != taskEventPushInGo() {
			t.Fatalf("log: pushed=%v, push in Go=%v", pushed, taskEventPushInGo())
		}
	} else if pushed {
		t.Fatal("events pushed for a run Go does not drive")
	}
	if strings.Contains(all, "[GoTaskRun] pushed event") {
		t.Fatal("Node failed a pushed event")
	}
}
