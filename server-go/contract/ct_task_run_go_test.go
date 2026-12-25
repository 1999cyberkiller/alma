//go:build contract

package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/mockllm"
)

// ctTaskCrew is a task's crew rows: the run's status and output summary, its
// handoff's status and result summary, the mission's status.
type ctTaskCrew struct {
	RunStatus, RunOutput, HandoffStatus, HandoffResult, MissionStatus string
}

func ctTaskCrewRows(t *testing.T, taskID string) ctTaskCrew {
	t.Helper()
	var c ctTaskCrew
	err := ctDB(t).QueryRow(`SELECT r.status, coalesce(r.output_summary, ''), coalesce(h.status, ''), coalesce(h.result_summary, ''), m.status
		FROM agent_runs r JOIN agent_missions m ON m.id = r.mission_id LEFT JOIN agent_handoffs h ON h.id = r.spawned_by_handoff_id
		WHERE r.task_id = ?`, taskID).Scan(&c.RunStatus, &c.RunOutput, &c.HandoffStatus, &c.HandoffResult, &c.MissionStatus)
	if err != nil {
		t.Fatalf("crew rows of %s: %v", taskID, err)
	}
	return c
}

var ctIsoRe = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z$`)

// ctTaskLog is the record's log as role: content lines.
func ctTaskLog(t *testing.T, rec *jsjson.Object) []string {
	t.Helper()
	v, _ := rec.Get("messages")
	list, _ := v.([]any)
	var out []string
	for _, it := range list {
		m, _ := it.(*jsjson.Object)
		if m == nil {
			continue
		}
		if !ctIsoRe.MatchString(m.GetString("timestamp")) {
			t.Errorf("log timestamp %q", m.GetString("timestamp"))
		}
		out = append(out, m.GetString("role")+": "+m.GetString("content"))
	}
	return out
}

// go-bridge(task-run): a Go turn's Task call runs its subagent in Go
// (turns/task_run.go) for the built-in lanes: the loop, the record's status
// and result, the crew rows and the tool log lines are Go's. The answer, the
// record in tasks.json, its log and the crew rows are the same in node and
// go modes — a run with a tool call, a failed run and a background run.
func TestCtTaskRun(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	dir := filepath.Join(home, ".config", "astra-app", "tasks")
	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)

	t.Run("tool call", func(t *testing.T) {
		tag := uniq("ct-trun")
		subPrompt := "RUNTASK " + tag
		subFinal := "RUNRESULT " + tag
		file := filepath.Join(home, "ct-task-run-"+tag+".txt")
		if err := os.WriteFile(file, []byte("hello from "+tag+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		readCall, parentCall := "call_trun_read", "call_trun_task"
		desc := "contract run " + tag
		llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(readCall) }, mockllm.Reply{Text: subFinal})
		llm.Once(func(r *mockllm.Request) bool {
			return r.Stream && strings.Contains(r.LastUserText(), subPrompt) && !r.HasToolResult(readCall)
		}, mockllm.Reply{ToolCalls: []mockllm.ToolCall{{ID: readCall, Name: "Read", Args: `{"file_path":"` + file + `"}`}}})
		llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(parentCall) }, mockllm.Reply{Text: "parent done " + tag})
		llm.Once(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag+"-go") }, mockllm.Reply{
			ToolCalls: []mockllm.ToolCall{{ID: parentCall, Name: "Task", Args: `{"description":"` + desc + `","prompt":"` + subPrompt + `","subagent_type":"general-purpose","model":"` + model + `"}`}},
		})
		tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
		ws := wsDial(t, "/ws/threads")
		evs := turnEvents(t, ws, generate(t, ws, tid, model, tag+"-go"), tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("turn did not complete; types %v", evTypes(evs))
		}
		out := ctLastToolOutput(t, llm, parentCall)
		if got := strings.Join(out.Keys(), ","); got != "taskId,status,result,createdAt,updatedAt,message" {
			t.Errorf("answer keys = %s", got)
		}
		if out.GetString("status") != "completed" || out.GetString("result") != subFinal || out.GetString("message") != "Agent completed successfully." {
			t.Fatalf("answer = %s", jsjson.MarshalString(out))
		}
		taskID := out.GetString("taskId")

		// The subagent's second request carries the Read result.
		if res := ctLastToolText(t, llm, readCall); !strings.Contains(res, "hello from "+tag) {
			t.Errorf("Read result = %q", res)
		}

		rec := ctTaskRecord(t, dir, subPrompt, "completed")
		ctCheckRecordOrder(t, rec)
		if rec.GetString("id") != taskID {
			t.Errorf("record = %s", jsjson.MarshalString(rec))
		}
		res, _ := rec.Get("result")
		ro, _ := res.(*jsjson.Object)
		if ro == nil || strings.Join(ro.Keys(), ",") != "success,result,completedAt" || ro.GetString("result") != subFinal || !ctIsoRe.MatchString(ro.GetString("completedAt")) {
			t.Errorf("record result = %s", jsjson.MarshalString(res))
		}
		if v, _ := ro.Get("success"); v != true {
			t.Errorf("success = %v", v)
		}
		lines := ctTaskLog(t, rec)
		var tools []string
		for _, l := range lines {
			if strings.HasPrefix(l, "tool: ") {
				tools = append(tools, l)
			}
		}
		// The validated input (Read's offset default) and its output.
		in, _ := json.Marshal(map[string]any{"file_path": file, "offset": 1})
		if len(tools) != 1 || !strings.HasPrefix(tools[0], "tool: ✅ #1 Read "+string(in)+"\n→ ") || !strings.Contains(tools[0], "hello from "+tag) {
			t.Errorf("tool log = %q (log %q)", tools, lines)
		}
		t.Logf("log: %q", lines)

		crew := ctTaskCrewRows(t, taskID)
		if crew != (ctTaskCrew{RunStatus: "completed", RunOutput: subFinal, HandoffStatus: "completed", HandoffResult: subFinal, MissionStatus: "completed"}) {
			t.Errorf("crew = %+v", crew)
		}
	})

	t.Run("failure", func(t *testing.T) {
		tag := uniq("ct-trun-fail")
		subPrompt := "FAILTASK " + tag
		parentCall := "call_trun_fail"
		llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) },
			mockllm.Reply{Status: 400, ErrorMessage: "ct subagent refused " + tag})
		llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(parentCall) }, mockllm.Reply{Text: "parent saw failure " + tag})
		llm.Once(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag+"-go") }, mockllm.Reply{
			ToolCalls: []mockllm.ToolCall{{ID: parentCall, Name: "Task", Args: `{"description":"contract fail ` + tag + `","prompt":"` + subPrompt + `","subagent_type":"Explore","model":"` + model + `"}`}},
		})
		tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
		ws := wsDial(t, "/ws/threads")
		evs := turnEvents(t, ws, generate(t, ws, tid, model, tag+"-go"), tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("turn did not complete; types %v", evTypes(evs))
		}
		out := ctLastToolOutput(t, llm, parentCall)
		wantErr := "ct subagent refused " + tag
		if got := strings.Join(out.Keys(), ","); got != "taskId,status,error,createdAt,updatedAt,message" {
			t.Errorf("answer keys = %s", got)
		}
		if out.GetString("status") != "failed" || out.GetString("error") != wantErr || out.GetString("message") != "Agent failed: "+wantErr {
			t.Fatalf("answer = %s", jsjson.MarshalString(out))
		}
		taskID := out.GetString("taskId")

		rec := ctTaskRecord(t, dir, subPrompt, "failed")
		ctCheckRecordOrder(t, rec)
		res, _ := rec.Get("result")
		ro, _ := res.(*jsjson.Object)
		if ro == nil || strings.Join(ro.Keys(), ",") != "success,result,error,completedAt,failure" || ro.GetString("error") != wantErr || ro.GetString("result") != "" {
			t.Fatalf("record result = %s", jsjson.MarshalString(res))
		}
		fv, _ := ro.Get("failure")
		f, _ := fv.(*jsjson.Object)
		if f == nil || strings.Join(f.Keys(), ",") != "name,stack,toolCallCount" || f.GetString("name") != "Error" || !strings.HasPrefix(f.GetString("stack"), "Error: "+wantErr+"\n    at ") {
			t.Errorf("failure = %s", jsjson.MarshalString(fv))
		}
		if n, _ := f.Get("toolCallCount"); n != float64(0) {
			t.Errorf("toolCallCount = %v", n)
		}
		lines := ctTaskLog(t, rec)
		var failLine string
		for _, l := range lines {
			if strings.HasPrefix(l, "system: ❌") {
				failLine = l
			}
		}
		// The UI stream's error (readUIMessageStream's onError: a plain
		// Error with the provider's message) is the failure's cause.
		if !strings.HasPrefix(failLine, "system: ❌ Error: "+wantErr+"\nabort signal: aborted=false\nError: "+wantErr+"\n    at ") {
			t.Errorf("failure log = %q", lines)
		}
		t.Logf("log: %q", lines)

		crew := ctTaskCrewRows(t, taskID)
		if crew != (ctTaskCrew{RunStatus: "failed", RunOutput: wantErr, HandoffStatus: "failed", HandoffResult: wantErr, MissionStatus: "failed"}) {
			t.Errorf("crew = %+v", crew)
		}
	})

	t.Run("background", func(t *testing.T) {
		tag := uniq("ct-trun-bg")
		subPrompt := "BGRUN " + tag
		subFinal := "BGRUNRESULT " + tag
		launch := "call_trun_bg"
		llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) },
			mockllm.Reply{Text: subFinal, Delay: 300 * time.Millisecond})
		llm.Once(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(launch) }, mockllm.Reply{Text: "launched " + tag})
		llm.Once(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag+"-bg") }, mockllm.Reply{
			ToolCalls: []mockllm.ToolCall{{ID: launch, Name: "Task", Args: `{"description":"contract bg run ` + tag + `","prompt":"` + subPrompt + `","subagent_type":"Plan","model":"` + model + `","run_in_background":true}`}},
		})
		tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
		ws := wsDial(t, "/ws/threads")
		evs := turnEvents(t, ws, generate(t, ws, tid, model, tag+"-bg"), tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("launch turn did not complete; types %v", evTypes(evs))
		}
		out := ctLastToolOutput(t, llm, launch)
		if got := strings.Join(out.Keys(), ","); got != "taskId,status,createdAt,updatedAt,message" || out.GetString("status") != "running" {
			t.Fatalf("answer = %s", jsjson.MarshalString(out))
		}
		taskID := out.GetString("taskId")
		// The run outlives the launch turn.
		rec := ctTaskRecord(t, dir, subPrompt, "completed")
		ctCheckRecordOrder(t, rec)
		res, _ := rec.Get("result")
		ro, _ := res.(*jsjson.Object)
		if rec.GetString("id") != taskID || ro == nil || ro.GetString("result") != subFinal {
			t.Errorf("record = %s", jsjson.MarshalString(rec))
		}
		if v, _ := rec.Get("runInBackground"); v != true {
			t.Errorf("runInBackground = %v", v)
		}
		deadline := time.Now().Add(10 * time.Second)
		for {
			crew := ctTaskCrewRows(t, taskID)
			if crew == (ctTaskCrew{RunStatus: "completed", RunOutput: subFinal, HandoffStatus: "completed", HandoffResult: subFinal, MissionStatus: "completed"}) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("crew = %+v", crew)
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
}

// go-bridge(task-run): a coder without a model runs Settings' coding agent.
// The built-in one runs in Go like the other lanes; a selection that falls
// back to it (an unknown provider) logs executeAgent's warning first. The
// record, its log and the answer are the same in node and go modes. Claude
// Code and an ACP provider stay Node's (never exercised here: they spawn a
// real agent).
func TestCtTaskRunCoder(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	dir := filepath.Join(home, ".config", "astra-app", "tasks")
	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)

	for _, tc := range []struct{ name, selection, warning string }{
		{"builtin", "__builtin__", ""},
		{"unknown provider", "ct-no-such-coder-provider", "⚠️ Configured coding agent provider was not found. Falling back to the built-in agent."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctPatchSettingsUndo(t, c, map[string]any{"chat": map[string]any{"coderAgentProviderId": tc.selection}})
			tag := uniq("ct-trun-coder")
			subPrompt := "CODERTASK " + tag
			subFinal := "CODERRESULT " + tag
			parentCall := "call_trun_coder_" + strings.ReplaceAll(tc.name, " ", "_")
			llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) }, mockllm.Reply{Text: subFinal})
			llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(parentCall) }, mockllm.Reply{Text: "parent done " + tag})
			llm.Once(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag+"-go") }, mockllm.Reply{
				ToolCalls: []mockllm.ToolCall{{ID: parentCall, Name: "Task", Args: `{"description":"contract coder ` + tag + `","prompt":"` + subPrompt + `","subagent_type":"coder"}`}},
			})
			tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
			ws := wsDial(t, "/ws/threads")
			evs := turnEvents(t, ws, generate(t, ws, tid, model, tag+"-go"), tid)
			if indexOf(evs, 0, isType("generation_completed")) < 0 {
				t.Fatalf("turn did not complete; types %v", evTypes(evs))
			}
			out := ctLastToolOutput(t, llm, parentCall)
			if out.GetString("status") != "completed" || out.GetString("result") != subFinal || out.GetString("message") != "Agent completed successfully." {
				t.Fatalf("answer = %s", jsjson.MarshalString(out))
			}
			rec := ctTaskRecord(t, dir, subPrompt, "completed")
			ctCheckRecordOrder(t, rec)
			if m, ok := rec.Get("model"); ok && m != "" {
				t.Fatalf("record has a model %v: not the coder-without-model lane", m)
			}
			if rec.GetString("id") != out.GetString("taskId") || rec.GetString("subagentType") != "coder" {
				t.Errorf("record = %s", jsjson.MarshalString(rec))
			}
			res, _ := rec.Get("result")
			if ro, _ := res.(*jsjson.Object); ro == nil || strings.Join(ro.Keys(), ",") != "success,result,completedAt" || ro.GetString("result") != subFinal {
				t.Errorf("record result = %s", jsjson.MarshalString(res))
			}
			lines := ctTaskLog(t, rec)
			t.Logf("log: %q", lines)
			var system []string
			for _, l := range lines {
				if strings.HasPrefix(l, "system: ") {
					system = append(system, strings.TrimPrefix(l, "system: "))
				}
				if strings.Contains(l, "Claude Code") || strings.Contains(l, "acpx") || strings.Contains(l, "🚀") {
					t.Errorf("an external agent ran: %q", l)
				}
			}
			warnings := 0
			for _, s := range system {
				if strings.HasPrefix(s, "⚠️") {
					warnings++
				}
			}
			switch {
			case tc.warning == "" && warnings != 0:
				t.Errorf("unexpected warning in %q", system)
			case tc.warning != "" && (warnings != 1 || len(system) == 0 || system[0] != tc.warning):
				t.Errorf("system lines = %q, want %q first", system, tc.warning)
			}
			crew := ctTaskCrewRows(t, out.GetString("taskId"))
			if crew != (ctTaskCrew{RunStatus: "completed", RunOutput: subFinal, HandoffStatus: "completed", HandoffResult: subFinal, MissionStatus: "completed"}) {
				t.Errorf("crew = %+v", crew)
			}
		})
	}
}
