//go:build contract

package contract

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// go-bridge(tasks): a Task call's record lands in ~/.config/astra-app/tasks —
// tasks.json and logs/<id>.jsonl — as taskManager wrote them. In go mode the
// Go server writes both from the mirror pushes (internal/tasks/store.go).
func TestCtTaskStore(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	dir := filepath.Join(home, ".config", "astra-app", "tasks")
	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)
	tag := uniq("ct-tstore")
	subPrompt := "SUBTASK " + tag
	parentCall := "call_store_task"
	llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) }, mockllm.Reply{Text: "SUBRESULT " + tag})
	llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(parentCall) }, mockllm.Reply{Text: "parent done " + tag})
	llm.Once(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag+"-go") }, mockllm.Reply{
		ToolCalls: []mockllm.ToolCall{{ID: parentCall, Name: "Task", Args: `{"description":"contract store","prompt":"` + subPrompt + `","subagent_type":"general-purpose","model":"` + model + `"}`}},
	})
	tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
	ws := wsDial(t, "/ws/threads")
	evs := turnEvents(t, ws, generate(t, ws, tid, model, tag+"-go"), tid)
	if indexOf(evs, 0, isType("generation_completed")) < 0 {
		t.Fatalf("turn did not complete; types %v", evTypes(evs))
	}

	var rec map[string]any
	var raw []byte
	deadline := time.Now().Add(10 * time.Second)
	for rec == nil || rec["status"] != "completed" {
		if time.Now().After(deadline) {
			t.Fatalf("no completed record for %s in tasks.json: %.2000s", tag, raw)
		}
		time.Sleep(100 * time.Millisecond)
		raw, _ = os.ReadFile(filepath.Join(dir, "tasks.json"))
		var list []map[string]any
		if json.Unmarshal(raw, &list) != nil {
			continue
		}
		for _, r := range list {
			if r["prompt"] == subPrompt {
				rec = r
			}
		}
	}
	// JSON.stringify(recent, null, 2).
	if !bytes.HasPrefix(raw, []byte("[\n  {\n    \"id\": ")) {
		t.Fatalf("tasks.json layout: %.200s", raw)
	}
	if rec["description"] != "contract store" || dig(rec, "result", "success") != true || !strings.Contains(str(dig(rec, "result", "result")), "SUBRESULT "+tag) {
		t.Fatalf("record: %v", rec)
	}
	logs, err := os.ReadFile(filepath.Join(dir, "logs", str(rec["id"])+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(logs), "\n"), "\n")
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil || first["role"] != "system" || first["content"] != "Using preferred agent model: "+model {
		t.Fatalf("log %v: %s", err, logs)
	}
	t.Logf("%d log lines; record keys %d", len(lines), len(rec))
}
