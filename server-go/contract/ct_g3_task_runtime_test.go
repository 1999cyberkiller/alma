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

// TestCtG3TaskRuntime: the Task tool's runs in a turn — a foreground
// subagent in a thread with no workspace and in one with a workspace, a
// resume of it, a background run read back with TaskOutput, and a run
// stopped while its subagent streams. What the model sees and the task
// records (the subagent context's thread, message and workspace) are the
// golden, recorded in node mode. In go mode the Go turn answers
// go-task-bridge's `begin` itself (G3a; ALMA_NODE_GEN_TASK_RUNTIME=1 leaves
// it to Node).
//
//	CT_UPDATE_GOLDEN=1 CT_RUN=TestCtG3TaskRuntime sh scripts/contract.sh node
//	CT_RUN=TestCtG3TaskRuntime sh scripts/contract.sh go
func TestCtG3TaskRuntime(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	dir := filepath.Join(home, ".config", "astra-app", "tasks")
	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)
	root := mcTempRoot(t)
	wsObj := mcWorkspace(t, c, root)
	wsRoot := str(wsObj["path"])
	if wsRoot == "" {
		wsRoot = root
	}

	var lines []string
	line := func(s string) { lines = append(lines, s) }
	ids := map[string]string{}
	norm := func(s string) string {
		for id, name := range ids {
			s = strings.ReplaceAll(s, id, name)
		}
		s = strings.ReplaceAll(s, wsRoot, "<root>")
		s = g3ChatDir.ReplaceAllString(s, "/<date>/chat-<thread>")
		return strings.ReplaceAll(s, home, "<home>")
	}
	// rowWith names the assistant row of tid whose parts hold callID.
	rowWith := func(tid, id, callID string) string {
		rids, rows := tfRows(t, c, tid)
		for _, rid := range rids {
			b, _ := json.Marshal(rows[rid])
			if rid == id && dig(rows[rid], "message", "role") == "assistant" && strings.Contains(string(b), callID) {
				return "<row of " + callID + ">"
			}
		}
		return "<other " + id + ">"
	}
	answer := func(name string, out *jsjson.Object, final string) {
		res := out.GetString("result")
		line(name + " answer keys=" + strings.Join(out.Keys(), ",") + " status=" + out.GetString("status") +
			" message=" + norm(out.GetString("message")) + " result-has-final=" + boolStr(final != "" && strings.Contains(res, final)))
	}
	record := func(name, tid, callID string, rec *jsjson.Object) {
		line(name + " record keys=" + strings.Join(rec.Keys(), ","))
		pt := rec.GetString("parentThreadId")
		if pt == tid {
			pt = "<thread>"
		}
		bg, _ := rec.Get("runInBackground")
		line(name + " record subagentType=" + rec.GetString("subagentType") + " status=" + rec.GetString("status") +
			" parentThreadId=" + pt + " parentMessageId=" + rowWith(tid, rec.GetString("parentMessageId"), callID) +
			" parentToolCallId=" + rec.GetString("parentToolCallId") + " workspacePath=" + norm(rec.GetString("workspacePath")) +
			" resumeFrom=" + norm(rec.GetString("resumeFrom")) + " runInBackground=" + norm(jsjson.MarshalString(bg)))
	}
	// run is one turn whose model calls Task with args, then ends.
	run := func(tid, tag, callID, args string) {
		llm.Once(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(callID) }, mockllm.Reply{Text: "parent done " + tag})
		llm.Once(func(r *mockllm.Request) bool {
			return r.Stream && strings.Contains(r.LastUserText(), tag+"-go") && !r.HasToolResult(callID)
		}, mockllm.Reply{
			ToolCalls: []mockllm.ToolCall{{ID: callID, Name: "Task", Args: args}},
		})
		ws := wsDial(t, "/ws/threads")
		evs := turnEvents(t, ws, generate(t, ws, tid, model, tag+"-go"), tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("%s: turn did not complete; types %v", tag, evTypes(evs))
		}
	}

	// Foreground, no workspace and in a workspace.
	var fgID, fgTid string
	for _, tc := range []struct{ name, workspace string }{{"fg", ""}, {"fg-ws", str(wsObj["id"])}} {
		tag := uniq("ct-g3-" + tc.name)
		subPrompt, subFinal, callID := "G3SUB "+tag, "G3RESULT "+tag, "call_g3_"+strings.ReplaceAll(tc.name, "-", "_")
		llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) }, mockllm.Reply{Text: subFinal})
		th := map[string]any{"model": model}
		if tc.workspace != "" {
			th["workspaceId"] = tc.workspace
		}
		tid := str(ctThread(t, c, th)["id"])
		run(tid, tag, callID, `{"description":"g3 `+tc.name+`","prompt":"`+subPrompt+`","subagent_type":"general-purpose","model":"`+model+`"}`)
		out := ctLastToolOutput(t, llm, callID)
		ids[out.GetString("taskId")] = "<task " + tc.name + ">"
		answer(tc.name, out, subFinal)
		rec := ctTaskRecord(t, dir, subPrompt, "completed")
		ctCheckRecordOrder(t, rec)
		record(tc.name, tid, callID, rec)
		if tc.name == "fg" {
			fgID, fgTid = out.GetString("taskId"), tid
		}
	}

	// Resume the first run in its thread.
	{
		tag := uniq("ct-g3-resume")
		subPrompt, subFinal, callID := "G3RESUME "+tag, "G3RESUMED "+tag, "call_g3_resume"
		llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) }, mockllm.Reply{Text: subFinal})
		run(fgTid, tag, callID, `{"description":"g3 resume","prompt":"`+subPrompt+`","subagent_type":"general-purpose","model":"`+model+`","resume":"`+fgID+`"}`)
		out := ctLastToolOutput(t, llm, callID)
		if id := out.GetString("taskId"); ids[id] == "" {
			ids[id] = "<task resume>"
		}
		answer("resume", out, subFinal)
		rec := ctTaskRecord(t, dir, subPrompt, "completed")
		record("resume", fgTid, callID, rec)
	}

	// Background, read back with TaskOutput.
	{
		tag := uniq("ct-g3-bg")
		subPrompt, subFinal := "G3BG "+tag, "G3BGRESULT "+tag
		launch, wait := "call_g3_bg", "call_g3_bg_output"
		llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) },
			mockllm.Reply{Text: subFinal, Delay: 300 * time.Millisecond})
		tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
		run(tid, tag, launch, `{"description":"g3 bg","prompt":"`+subPrompt+`","subagent_type":"general-purpose","model":"`+model+`","run_in_background":true}`)
		out := ctLastToolOutput(t, llm, launch)
		taskID := out.GetString("taskId")
		ids[taskID] = "<task bg>"
		answer("bg", out, "")

		llm.Once(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(wait) }, mockllm.Reply{Text: "waited " + tag})
		llm.Once(func(r *mockllm.Request) bool {
			return r.Stream && strings.Contains(r.LastUserText(), tag+"-wait") && !r.HasToolResult(wait)
		}, mockllm.Reply{
			ToolCalls: []mockllm.ToolCall{{ID: wait, Name: "TaskOutput", Args: `{"task_id":"` + taskID + `","block":true,"timeout":60000}`}},
		})
		ws := wsDial(t, "/ws/threads")
		evs := turnEvents(t, ws, generate(t, ws, tid, model, tag+"-wait"), tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("wait turn did not complete; types %v", evTypes(evs))
		}
		res := ctLastToolText(t, llm, wait)
		line("bg TaskOutput has-final=" + boolStr(strings.Contains(res, subFinal)) + " completed=" + boolStr(strings.Contains(res, "completed")))
		rec := ctTaskRecord(t, dir, subPrompt, "completed")
		record("bg", tid, launch, rec)
	}

	// Stopped while the subagent streams.
	{
		tag := uniq("ct-g3-abort")
		subPrompt, callID := "G3ABORT "+tag, "call_g3_abort"
		llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) },
			mockllm.Reply{Text: "partial", Hold: true})
		llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(callID) }, mockllm.Reply{Text: "after stop " + tag})
		llm.Once(func(r *mockllm.Request) bool {
			return r.Stream && strings.Contains(r.LastUserText(), tag+"-go") && !r.HasToolResult(callID)
		}, mockllm.Reply{
			ToolCalls: []mockllm.ToolCall{{ID: callID, Name: "Task", Args: `{"description":"g3 abort","prompt":"` + subPrompt + `","subagent_type":"general-purpose","model":"` + model + `"}`}},
		})
		tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
		ws := wsDial(t, "/ws/threads")
		mark := generate(t, ws, tid, model, tag+"-go")
		if _, ok := llm.WaitFor(30*time.Second, func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) }); !ok {
			t.Fatal("the subagent never asked the model")
		}
		time.Sleep(300 * time.Millisecond)
		tfSend(ws, "stop_generation", map[string]any{"threadId": tid})
		evs := turnEvents(t, ws, mark, tid)
		line("abort turn end=" + evTypes(evs)[indexOf(evs, 0, func(m map[string]any) bool {
			return m["type"] == "generation_completed" || m["type"] == "generation_error" || m["type"] == "generation_stopped"
		})])
		rec := g3SettledRecord(t, dir, subPrompt)
		// Not the golden: node mode's stopped foreground run stays running
		// in tasks.json (its subagent's request is not cancelled), a Go run
		// ends failed with its messages and result (PLAN.md G3a).
		t.Logf("abort record status=%s keys=%s", rec.GetString("status"), strings.Join(rec.Keys(), ","))
		pt := rec.GetString("parentThreadId")
		if pt == tid {
			pt = "<thread>"
		}
		line("abort record parentThreadId=" + pt + " parentMessageId=" + rowWith(tid, rec.GetString("parentMessageId"), callID) +
			" parentToolCallId=" + rec.GetString("parentToolCallId") + " workspacePath=" + norm(rec.GetString("workspacePath")))
	}

	goldenCompare(t, "g3_task_runtime.txt", lines)
}

// g3SettledRecord waits up to 3 s for the record with this prompt to be
// completed or failed, and answers the record it last read.
// g3ChatDir is a thread's default workspace, Documents/Astra/<day>/chat-<id>.
var g3ChatDir = regexp.MustCompile(`/\d{4}-\d{2}-\d{2}/chat-[0-9a-z]+`)

func g3SettledRecord(t *testing.T, dir, prompt string) *jsjson.Object {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		raw, _ := os.ReadFile(filepath.Join(dir, "tasks.json"))
		var mine *jsjson.Object
		if v, err := jsjson.Decode(raw); err == nil {
			list, _ := v.([]any)
			for _, r := range list {
				if o, _ := r.(*jsjson.Object); o != nil && o.GetString("prompt") == prompt {
					mine = o
				}
			}
		}
		if s := mine.GetString("status"); mine != nil && (s == "completed" || s == "failed") {
			return mine
		}
		if time.Now().After(deadline) {
			// A foreground run stopped with its turn stays running in
			// tasks.json (Node saves no settled record for it).
			if mine == nil {
				t.Fatalf("no record for %q in tasks.json", prompt)
			}
			return mine
		}
		time.Sleep(100 * time.Millisecond)
	}
}
