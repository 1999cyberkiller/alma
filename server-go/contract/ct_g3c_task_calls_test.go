//go:build contract

package contract

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/mockllm"
)

// TestCtG3cTaskCalls: the two calls a Go-driven Task subagent made to Node
// on every step or chunk. A native Bash's output stream reaches the
// subagent's card (subagent_message_delta tool_output_streaming, on the
// subagent's message) with every chunk, and the compaction step checks the
// trigger on every step after the first and compacts only past it (a run of
// three Reads whose last step's usage crosses a 40000-token window's
// trigger). The golden is recorded in node mode; in go mode the chunks are
// pushed events and Go checks the trigger, asking Node's step only when a
// compact is due (G3c; ALMA_NODE_GEN_TASK_RUNTIME=1 leaves both to Node).
//
//	CT_UPDATE_GOLDEN=1 CT_RUN=TestCtG3cTaskCalls sh scripts/contract.sh node
//	CT_RUN=TestCtG3cTaskCalls sh scripts/contract.sh go
func TestCtG3cTaskCalls(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	dir := filepath.Join(home, ".config", "astra-app", "tasks")
	wdir := t.TempDir()
	for name, body := range map[string]string{"a.txt": "g3c file a\n", "b.txt": "g3c file b\n", "c.txt": "g3c file c\n"} {
		if err := os.WriteFile(filepath.Join(wdir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wsp := ctWorkspace(t, c, wdir)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")
	const window = 40000
	b6WindowModel(t, c, model, window)

	var lines []string
	line := func(s string) { lines = append(lines, s) }
	names := map[string]string{}
	norm := func(s string) string {
		for id, name := range names {
			s = strings.ReplaceAll(s, id, name)
		}
		s = g3cAt.ReplaceAllString(s, `"completedAt":"<at>"`)
		s = strings.ReplaceAll(s, wdir, "<wdir>")
		return strings.ReplaceAll(s, home, "<home>")
	}
	isSummary := func(r *mockllm.Request) bool {
		return strings.Contains(r.LastUserText(), "full conversation to compact")
	}
	llm.On(isSummary, mockllm.Reply{Text: "G3C SUMMARY of the reads so far."})

	turn := func(tag, callID, args string) (string, []map[string]any) {
		llm.On(func(r *mockllm.Request) bool { return r.Stream && !isSummary(r) && r.HasToolResult(callID) }, mockllm.Reply{Text: "parent done " + tag})
		llm.Once(func(r *mockllm.Request) bool {
			return r.Stream && !isSummary(r) && strings.Contains(r.LastUserText(), tag+"-go") && !r.HasToolResult(callID)
		}, mockllm.Reply{ToolCalls: []mockllm.ToolCall{{ID: callID, Name: "Task", Args: args}}})
		tid := str(ctThread(t, c, map[string]any{"model": model, "workspaceId": str(wsp["id"])})["id"])
		ws := wsDial(t, "/ws/threads")
		mark := generate(t, ws, tid, model, tag+"-go")
		evs := turnEvents(t, ws, mark, tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("%s: turn did not complete; types %v", tag, evTypes(evs))
		}
		return tid, ws.since(mark)
	}
	taskArgs := func(desc, prompt string) string {
		return `{"description":"` + desc + `","prompt":"` + prompt + `","subagent_type":"general-purpose","model":"` + model + `"}`
	}

	// A native Bash whose output comes in several chunks.
	{
		tag := uniq("ct-g3c-bash")
		names[tag] = "<tag>"
		subPrompt, bashCall, callID := "G3CBASH "+tag, "call_g3c_bash", "call_g3c_bash_task"
		llm.On(func(r *mockllm.Request) bool { return r.Stream && !isSummary(r) && r.HasToolResult(bashCall) }, mockllm.Reply{Text: "G3CBASHRESULT"})
		llm.Once(func(r *mockllm.Request) bool {
			return r.Stream && !isSummary(r) && strings.Contains(r.LastUserText(), subPrompt) && !r.HasToolResult(bashCall)
		}, mockllm.Reply{ToolCalls: []mockllm.ToolCall{{ID: bashCall, Name: "Bash",
			Args: `{"command":"printf 'g3c-out-1\\n'; printf 'g3c-err-1\\n' >&2; sleep 0.4; printf 'g3c-out-2\\n'; sleep 0.4; printf 'g3c-out-3\\n'","description":"chunks"}`}}})
		tid, frames := turn(tag, callID, taskArgs("g3c bash", subPrompt))
		var stdout, stderr strings.Builder
		n, idsOK := 0, true
		parts := map[string]bool{}
		for _, m := range frames {
			if m["type"] != "subagent_message_delta" || dig(m, "data", "context", "threadId") != tid {
				continue
			}
			deltas, _ := dig(m, "data", "deltas").([]any)
			for _, d := range deltas {
				dm, _ := d.(map[string]any)
				if dm["type"] != "tool_output_streaming" || dm["toolCallId"] != bashCall {
					continue
				}
				n++
				if dm["messageId"] != dig(m, "data", "context", "subagentMessageId") || dm["threadId"] != tid {
					idsOK = false
				}
				parts[jsjson.MarshalString(dm["partIndex"])] = true
				stdout.WriteString(str(dig(dm, "stream", "stdout")))
				stderr.WriteString(str(dig(dm, "stream", "stderr")))
			}
		}
		pk := []string{}
		for k := range parts {
			pk = append(pk, k)
		}
		line("bash stream frames>0: " + boolStr(n > 0) + " on the subagent's message: " + boolStr(idsOK) + " partIndex=" + strings.Join(pk, ","))
		line("bash stream stdout=" + jsjson.MarshalString(stdout.String()) + " stderr=" + jsjson.MarshalString(stderr.String()))
		rec := ctTaskRecord(t, dir, subPrompt, "completed")
		res, _ := rec.Get("result")
		line("bash record status=" + rec.GetString("status") + " result=" + norm(jsjson.MarshalString(res)))
	}

	// Three Reads; the third step's usage crosses the trigger (80% of the
	// 40000 window, the model's output limit being under 32000), so the
	// fourth request compacts.
	{
		tag := uniq("ct-g3c-compact")
		names[tag] = "<tag>"
		subPrompt, callID := "G3CCOMPACT "+tag, "call_g3c_compact_task"
		isSub := func(r *mockllm.Request) bool {
			return r.Stream && !isSummary(r) && bytes.Contains(r.Body, []byte(subPrompt))
		}
		read := func(id, file string) mockllm.ToolCall {
			return mockllm.ToolCall{ID: id, Name: "Read", Args: `{"file_path":"` + file + `"}`}
		}
		llm.On(func(r *mockllm.Request) bool {
			return isSub(r) && (r.HasToolResult("call_g3c_rc") || bytes.Contains(r.Body, []byte("G3C SUMMARY")))
		}, mockllm.Reply{Text: "G3CCOMPACTRESULT", Usage: &mockllm.Usage{Input: 300, Output: 10}})
		llm.On(func(r *mockllm.Request) bool { return isSub(r) && r.HasToolResult("call_g3c_rb") },
			mockllm.Reply{ToolCalls: []mockllm.ToolCall{read("call_g3c_rc", "c.txt")}, Usage: &mockllm.Usage{Input: 34000, Output: 30}})
		llm.On(func(r *mockllm.Request) bool { return isSub(r) && r.HasToolResult("call_g3c_ra") },
			mockllm.Reply{ToolCalls: []mockllm.ToolCall{read("call_g3c_rb", "b.txt")}, Usage: &mockllm.Usage{Input: 110, Output: 20}})
		llm.On(isSub, mockllm.Reply{ToolCalls: []mockllm.ToolCall{read("call_g3c_ra", "a.txt")}, Usage: &mockllm.Usage{Input: 100, Output: 20}})
		from := len(b24Log(t))
		turn(tag, callID, taskArgs("g3c compact", subPrompt))
		rec := ctTaskRecord(t, dir, subPrompt, "completed")
		taskID := rec.GetString("id")
		names[taskID] = "<task>"
		res, _ := rec.Get("result")
		line("compact record status=" + rec.GetString("status") + " result=" + norm(jsjson.MarshalString(res)))
		summaries := 0
		for _, r := range llm.Requests() {
			if isSummary(&r) && bytes.Contains(r.Body, []byte(subPrompt)) {
				summaries++
			}
		}
		line("compact summary requests=" + itoa(summaries))
		var final *mockllm.Request
		for _, r := range llm.Requests() {
			if r.Stream && !isSummary(&r) && bytes.Contains(r.Body, []byte(subPrompt)) {
				r := r
				final = &r
			}
		}
		if final == nil {
			t.Fatal("no subagent request")
		}
		msgs, _ := final.JSON["messages"].([]any)
		line("compact last request messages=" + itoa(len(msgs)) + " summary: " + boolStr(bytes.Contains(final.Body, []byte("G3C SUMMARY"))) +
			" read a: " + boolStr(final.HasToolResult("call_g3c_ra")) + " read c: " + boolStr(final.HasToolResult("call_g3c_rc")))
		if b24HasLog(t) {
			logged := b24Log(t)[from:]
			for _, l := range strings.Split(logged, "\n") {
				i := strings.Index(l, "[Agent:AutoCompact "+taskID+"]")
				if i < 0 {
					continue
				}
				l = norm(l[i:])
				if !strings.Contains(l, "previous request measured") {
					l = g3cBig.ReplaceAllString(l, "<n>")
				}
				line("compact log " + l)
			}
			got := strings.Count(logged, "[task-run] subagent "+taskID+" step ")
			want := 0
			if g3cInGo() {
				want = 2 // steps 1 and 2; step 3 asks Node's step
			}
			if got != want {
				t.Errorf("compaction trigger decided in Go %d times, want %d", got, want)
			}
		}
	}

	goldenCompare(t, "g3c_task_calls.txt", lines)
}

// g3cBig is a token count in a compaction log line: the heuristic estimate
// prices the system prompt, which carries the time and the paths.
var g3cBig = regexp.MustCompile(`\b\d{3,}\b`)

var g3cAt = regexp.MustCompile(`"completedAt":"[^"]*"`)

// g3cInGo reports whether Go checks a Task subagent's compaction trigger.
func g3cInGo() bool {
	return ctServer() == "go" && os.Getenv("ALMA_NODE_GEN_TASK_RUNTIME") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}
