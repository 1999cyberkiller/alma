//go:build contract

package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/mockllm"
)

// ctToolOutput is the text a request carries back to the model as the
// result of the tool call callID (Responses or Chat Completions).
func ctToolOutput(r *mockllm.Request, callID string) string {
	if items, ok := r.JSON["input"].([]any); ok {
		for _, it := range items {
			m, _ := it.(map[string]any)
			if m["type"] == "function_call_output" && m["call_id"] == callID {
				if s, ok := m["output"].(string); ok {
					return s
				}
				b, _ := json.Marshal(m["output"])
				return string(b)
			}
		}
	}
	msgs, _ := r.JSON["messages"].([]any)
	for _, it := range msgs {
		m, _ := it.(map[string]any)
		if m["role"] == "tool" && m["tool_call_id"] == callID {
			if s, ok := m["content"].(string); ok {
				return s
			}
			b, _ := json.Marshal(m["content"])
			return string(b)
		}
	}
	return ""
}

func ctLastToolText(t *testing.T, llm *mockllm.Server, callID string) string {
	t.Helper()
	reqs := llm.RequestsOf(mockllm.KindResponses)
	reqs = append(reqs, llm.RequestsOf(mockllm.KindChat)...)
	var text string
	for i := range reqs {
		if reqs[i].HasToolResult(callID) {
			if s := ctToolOutput(&reqs[i], callID); s != "" {
				text = s
			}
		}
	}
	if text == "" {
		t.Fatalf("no request carries the result of %s", callID)
	}
	return text
}

func ctLastToolOutput(t *testing.T, llm *mockllm.Server, callID string) *jsjson.Object {
	t.Helper()
	text := ctLastToolText(t, llm, callID)
	v, err := jsjson.DecodeString(text)
	o, ok := v.(*jsjson.Object)
	if err != nil || !ok {
		t.Fatalf("tool result of %s is not a JSON object: %v %q", callID, err, text)
	}
	return o
}

// ctTaskRecord waits for tasks.json to hold the record with this prompt in
// status want, and answers it decoded in its key order.
func ctTaskRecord(t *testing.T, dir, prompt, want string) *jsjson.Object {
	t.Helper()
	var raw []byte
	deadline := time.Now().Add(15 * time.Second)
	for {
		raw, _ = os.ReadFile(filepath.Join(dir, "tasks.json"))
		if v, err := jsjson.Decode(raw); err == nil {
			list, _ := v.([]any)
			for _, r := range list {
				if o, _ := r.(*jsjson.Object); o != nil && o.GetString("prompt") == prompt && o.GetString("status") == want {
					return o
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no %s record for %q in tasks.json: %.3000s", want, prompt, raw)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// taskRecordOrder is createTask's key order; JSON.stringify leaves out the
// keys that are undefined.
var taskRecordOrder = []string{"id", "description", "prompt", "subagentType", "agentProfileId", "agentProfileName", "agentExecutionMode",
	"missionId", "runId", "handoffId", "model", "reasoningEffort", "resumeFrom", "runInBackground", "parentThreadId", "parentMessageId",
	"parentToolCallId", "workspacePath", "status", "createdAt", "updatedAt"}

func ctCheckRecordOrder(t *testing.T, rec *jsjson.Object) {
	t.Helper()
	pos := map[string]int{}
	for i, k := range rec.Keys() {
		pos[k] = i
	}
	last := -1
	for _, k := range taskRecordOrder {
		i, ok := pos[k]
		if !ok {
			continue
		}
		if i < last {
			t.Errorf("record key %q out of createTask's order: %v", k, rec.Keys())
		}
		last = i
	}
	for _, k := range []string{"id", "description", "prompt", "subagentType", "parentThreadId", "parentMessageId", "parentToolCallId", "workspacePath", "createdAt"} {
		if _, ok := pos[k]; !ok {
			t.Errorf("record has no %q: %v", k, rec.Keys())
		}
	}
}

// go-bridge(task): a Go turn's Task call runs on Go's native dispatcher
// (turns/native_task.go): Go builds the task record, its agent-crew rows
// and the tool's answer; Node runs the subagent. The answer, the record in
// tasks.json and the crew rows are the same in node and go modes.
func TestCtTaskNative(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	dir := filepath.Join(home, ".config", "astra-app", "tasks")
	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)

	for _, tc := range []struct {
		name, args string
		model      bool // the record's model is the caller's
		agent      bool // the managed agent "developer"
	}{
		{name: "pinned model", args: `"subagent_type":"general-purpose","model":"` + model + `"`, model: true},
		{name: "inherited model", args: `"subagent_type":"general-purpose"`},
		{name: "managed agent", args: `"agent_id":"developer","model":"` + model + `"`, model: true, agent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tag := uniq("ct-tnative")
			subPrompt := "SUBTASK " + tag
			subFinal := "SUBRESULT " + tag
			parentCall := "call_native_task_" + strings.ReplaceAll(tc.name, " ", "_")
			desc := "contract native " + tag
			llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) }, mockllm.Reply{Text: subFinal})
			llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(parentCall) }, mockllm.Reply{Text: "parent done " + tag})
			llm.Once(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag+"-go") }, mockllm.Reply{
				ToolCalls: []mockllm.ToolCall{{ID: parentCall, Name: "Task", Args: `{"description":"` + desc + `","prompt":"` + subPrompt + `",` + tc.args + `}`}},
			})
			tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
			ws := wsDial(t, "/ws/threads")
			evs := turnEvents(t, ws, generate(t, ws, tid, model, tag+"-go"), tid)
			if indexOf(evs, 0, isType("generation_completed")) < 0 {
				t.Fatalf("turn did not complete; types %v", evTypes(evs))
			}

			// The answer: task.ts's keys and texts.
			out := ctLastToolOutput(t, llm, parentCall)
			if got := strings.Join(out.Keys(), ","); got != "taskId,status,result,createdAt,updatedAt,message" {
				t.Errorf("answer keys = %s", got)
			}
			if out.GetString("message") != "Agent completed successfully." || out.GetString("status") != "completed" || !strings.Contains(out.GetString("result"), subFinal) {
				t.Fatalf("answer = %s", jsjson.MarshalString(out))
			}
			taskID := out.GetString("taskId")

			// The record.
			rec := ctTaskRecord(t, dir, subPrompt, "completed")
			ctCheckRecordOrder(t, rec)
			if rec.GetString("id") != taskID || rec.GetString("description") != desc || rec.GetString("parentThreadId") != tid || rec.GetString("parentToolCallId") != parentCall {
				t.Errorf("record = %s", jsjson.MarshalString(rec))
			}
			if _, ok := rec.Get("model"); ok != tc.model || tc.model && rec.GetString("model") != model {
				t.Errorf("record model = %v (want caller's: %v)", rec.GetString("model"), tc.model)
			}
			if _, ok := rec.Get("runInBackground"); ok {
				t.Errorf("a foreground record has runInBackground")
			}
			wantType, wantAgent, wantName := "general-purpose", "general-purpose", "general-purpose"
			if tc.agent {
				wantType, wantAgent, wantName = "coder", "developer", "Developer"
				if rec.GetString("agentProfileId") != "developer" || rec.GetString("agentProfileName") != "Developer" || rec.GetString("agentExecutionMode") != "coder" {
					t.Errorf("record profile = %s", jsjson.MarshalString(rec))
				}
			} else if _, ok := rec.Get("agentProfileId"); ok {
				t.Errorf("record has a profile: %s", jsjson.MarshalString(rec))
			}
			if rec.GetString("subagentType") != wantType {
				t.Errorf("subagentType = %q", rec.GetString("subagentType"))
			}

			// The crew rows.
			db := ctDB(t)
			var runID, agentID, agentName, mode, runModel, missionID, handoffID, missionThread, rootMsg, title string
			if err := db.QueryRow(`SELECT r.id, r.agent_id, r.agent_name, r.execution_mode, coalesce(r.model, ''), r.mission_id, coalesce(r.spawned_by_handoff_id, ''), m.thread_id, m.root_message_id, m.title
				FROM agent_runs r JOIN agent_missions m ON m.id = r.mission_id WHERE r.task_id = ?`, taskID).
				Scan(&runID, &agentID, &agentName, &mode, &runModel, &missionID, &handoffID, &missionThread, &rootMsg, &title); err != nil {
				t.Fatalf("crew run for %s: %v", taskID, err)
			}
			if agentID != wantAgent || agentName != wantName || mode != wantType || missionThread != tid || title != desc || rootMsg != rec.GetString("parentMessageId") {
				t.Errorf("run = %s %s %s mission %s %s %q", agentID, agentName, mode, missionThread, rootMsg, title)
			}
			if tc.model && runModel != model || !tc.model && runModel != "" {
				t.Errorf("run model = %q", runModel)
			}
			if rec.GetString("runId") != runID || rec.GetString("missionId") != missionID || rec.GetString("handoffId") != handoffID {
				t.Errorf("record crew ids %s %s %s, rows %s %s %s", rec.GetString("missionId"), rec.GetString("runId"), rec.GetString("handoffId"), missionID, runID, handoffID)
			}
			var toRun, packet string
			if err := db.QueryRow(`SELECT coalesce(to_run_id, ''), packet FROM agent_handoffs WHERE id = ?`, handoffID).Scan(&toRun, &packet); err != nil {
				t.Fatal(err)
			}
			wantPacket := `{"goal":"` + desc + `","context":["` + subPrompt + `"],"constraints":[],"deliverable":"Return a concise summary of the work completed and the important outcomes.","acceptanceCriteria":[],"artifactRefs":[],"writeBack":"summary"}`
			if toRun != runID || packet != wantPacket {
				t.Errorf("handoff to %s packet %s", toRun, packet)
			}
		})
	}

	t.Run("background", func(t *testing.T) {
		tag := uniq("ct-tnative-bg")
		subPrompt := "BGTASK " + tag
		subFinal := "BGRESULT " + tag
		launch, wait := "call_native_bg_task", "call_native_bg_output"
		llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) },
			mockllm.Reply{Text: subFinal, Delay: 400 * time.Millisecond})
		llm.Once(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(launch) }, mockllm.Reply{Text: "launched " + tag})
		llm.Once(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag+"-bg") }, mockllm.Reply{
			ToolCalls: []mockllm.ToolCall{{ID: launch, Name: "Task", Args: `{"description":"contract bg ` + tag + `","prompt":"` + subPrompt + `","subagent_type":"general-purpose","model":"` + model + `","run_in_background":true}`}},
		})
		tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
		ws := wsDial(t, "/ws/threads")
		evs := turnEvents(t, ws, generate(t, ws, tid, model, tag+"-bg"), tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("launch turn did not complete; types %v", evTypes(evs))
		}
		out := ctLastToolOutput(t, llm, launch)
		if got := strings.Join(out.Keys(), ","); got != "taskId,status,createdAt,updatedAt,message" {
			t.Errorf("answer keys = %s", got)
		}
		const started = "Agent started in background. If you have nothing else to do meanwhile, wait for it with TaskOutput (block: true) instead of ending your turn; the conversation resumes automatically when it finishes."
		if out.GetString("status") != "running" || out.GetString("message") != started {
			t.Fatalf("answer = %s", jsjson.MarshalString(out))
		}
		taskID := out.GetString("taskId")

		llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(wait) }, mockllm.Reply{Text: "waited " + tag})
		llm.Once(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag+"-wait") }, mockllm.Reply{
			ToolCalls: []mockllm.ToolCall{{ID: wait, Name: "TaskOutput", Args: `{"task_id":"` + taskID + `","block":true,"timeout":60000}`}},
		})
		evs = turnEvents(t, ws, generate(t, ws, tid, model, tag+"-wait"), tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("wait turn did not complete; types %v", evTypes(evs))
		}
		if res := ctLastToolText(t, llm, wait); !strings.Contains(res, subFinal) || !strings.Contains(res, "completed") {
			t.Fatalf("TaskOutput = %s", res)
		}
		rec := ctTaskRecord(t, dir, subPrompt, "completed")
		ctCheckRecordOrder(t, rec)
		if rec.GetString("id") != taskID || rec.GetString("parentToolCallId") != launch {
			t.Errorf("record = %s", jsjson.MarshalString(rec))
		}
		if v, _ := rec.Get("runInBackground"); v != true {
			t.Errorf("runInBackground = %v", v)
		}
	})
}
