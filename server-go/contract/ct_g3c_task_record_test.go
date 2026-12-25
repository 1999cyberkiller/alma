//go:build contract

package contract

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/mockllm"
)

// TestCtG3cTaskRecord: a Go-driven Task subagent's record, as the routes,
// TaskOutput and tasks.json see it right after the Task call answers: a
// foreground run (GET /api/agents/tasks/:id and tasks.json at once, then a
// later turn's TaskOutput), the same task resumed with a new prompt (the
// record's keys keep their places), and a background run read by a blocking
// TaskOutput. The golden is recorded in node mode; in go mode Go writes the
// record on its copy and pushes the write to Node (G3c, recordPush;
// ALMA_NODE_GEN_TASK_RUNTIME=1 leaves it to the record op).
//
//	CT_UPDATE_GOLDEN=1 CT_RUN=TestCtG3cTaskRecord sh scripts/contract.sh node
//	CT_RUN=TestCtG3cTaskRecord sh scripts/contract.sh go
func TestCtG3cTaskRecord(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	dir := filepath.Join(home, ".config", "astra-app", "tasks")
	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)
	tag := uniq("ct-g3crec")

	var lines []string
	line := func(s string) { lines = append(lines, s) }
	names := map[string]string{tag: "<tag>", model: "<model>"}
	norm := func(s string) string {
		for id, name := range names {
			s = strings.ReplaceAll(s, id, name)
		}
		s = g3cISO.ReplaceAllString(s, "<ts>")
		return strings.ReplaceAll(s, home, "<home>")
	}
	from := 0
	if b24HasLog(t) {
		from = len(b24Log(t))
	}
	tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
	names[tid] = "<thread>"
	ws := wsDial(t, "/ws/threads")
	// turn runs a turn whose first request calls tool with args; its
	// follow-up answers text.
	turn := func(step, callID, tool, args string) {
		llm.Once(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(callID) }, mockllm.Reply{Text: "done " + step})
		llm.Once(func(r *mockllm.Request) bool {
			return r.Stream && strings.Contains(r.LastUserText(), tag+"-"+step) && !r.HasToolResult(callID)
		},
			mockllm.Reply{ToolCalls: []mockllm.ToolCall{{ID: callID, Name: tool, Args: args}}})
		evs := turnEvents(t, ws, generate(t, ws, tid, model, tag+"-"+step), tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("%s: turn did not complete; types %v", step, evTypes(evs))
		}
	}
	recordLine := func(what string, rec *jsjson.Object) {
		line(what + " keys=" + strings.Join(rec.Keys(), ","))
		for _, k := range []string{"status", "prompt", "runInBackground", "resumeFrom", "result"} {
			if v, ok := rec.Get(k); ok {
				line(what + " " + k + "=" + norm(jsjson.MarshalString(v)))
			}
		}
	}
	route := func(what, id string) {
		raw := c.get("/api/agents/tasks/" + esc(id)).Want(200).Body
		v, err := jsjson.Decode(raw)
		o, _ := v.(*jsjson.Object)
		if err != nil || o == nil {
			t.Fatalf("%s: task detail %s", what, raw)
		}
		task := o
		if inner, ok := o.Get("task"); ok {
			if io, _ := inner.(*jsjson.Object); io != nil {
				task = io
			}
		}
		line(what + " route keys=" + strings.Join(o.Keys(), ","))
		recordLine(what+" route", task)
	}

	// A foreground run, read the moment the turn ends.
	promptA := "G3CREC A " + tag
	llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), promptA) }, mockllm.Reply{Text: "G3CREC RESULT A"})
	turn("fg", "call_g3crec_fg", "Task", `{"description":"g3c rec fg","prompt":"`+promptA+`","subagent_type":"general-purpose","model":"`+model+`"}`)
	recA := ctTaskRecord(t, dir, promptA, "completed")
	idA := recA.GetString("id")
	names[idA] = "<taskA>"
	route("fg", idA)
	recordLine("fg tasks.json", recA)
	turn("out", "call_g3crec_out", "TaskOutput", `{"task_id":"`+idA+`"}`)
	line("fg TaskOutput " + norm(ctLastToolText(t, llm, "call_g3crec_out")))

	// The same task resumed.
	promptB := "G3CREC B " + tag
	llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), promptB) }, mockllm.Reply{Text: "G3CREC RESULT B"})
	turn("resume", "call_g3crec_resume", "Task", `{"description":"g3c rec resume","prompt":"`+promptB+`","subagent_type":"general-purpose","model":"`+model+`","resume":"`+idA+`"}`)
	recB := ctTaskRecord(t, dir, promptB, "completed")
	if recB.GetString("id") != idA {
		names[recB.GetString("id")] = "<taskB>"
	}
	route("resume", recB.GetString("id"))
	recordLine("resume tasks.json", recB)

	// A background run and a blocking TaskOutput.
	promptC := "G3CREC C " + tag
	llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), promptC) },
		mockllm.Reply{Text: "G3CREC RESULT C", Delay: time.Second})
	turn("bg", "call_g3crec_bg", "Task", `{"description":"g3c rec bg","prompt":"`+promptC+`","subagent_type":"general-purpose","model":"`+model+`","run_in_background":true}`)
	recC := ctTaskRecord(t, dir, promptC, "running")
	idC := recC.GetString("id")
	names[idC] = "<taskC>"
	turn("wait", "call_g3crec_wait", "TaskOutput", `{"task_id":"`+idC+`","block":true,"timeout":30000}`)
	line("bg TaskOutput " + norm(ctLastToolText(t, llm, "call_g3crec_wait")))
	recordLine("bg tasks.json", ctTaskRecord(t, dir, promptC, "completed"))

	if b24HasLog(t) {
		logged := b24Log(t)[from:]
		for _, id := range []string{idA, idC} {
			got := strings.Count(logged, "[task-run] subagent "+id+": record written in Go")
			want := 0
			if g3cInGo() {
				want = 1 // once a run: A, A resumed, C
				if id == idA {
					want = 2
				}
			}
			if got != want {
				t.Errorf("task %s: record written in Go %d times, want %d", id, got, want)
			}
		}
	}

	goldenCompare(t, "g3c_task_record.txt", lines)
}

var g3cISO = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z`)
