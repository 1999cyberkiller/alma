//go:build contract

package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/mockllm"
)

// TestCtG3cTaskSetup: what a Task subagent's model is asked, whoever sets
// the run up. The golden is recorded in node mode (go-task-run.ts's
// run-setup builds the request); in go mode a Task on the parent's model
// (none named, or the parent's own named) is set up in Go from the turn's
// template (task_setup.go) and Node makes the run's state from the pushed
// `setup` event (G3c step 3; ALMA_NODE_TASK_SETUP=1 or the task-runtime kill
// switch keeps run-setup). Each case is the subagent's first request: its
// non-message fields, the system prompt's digest (and the whole of the first
// one), each tool's definition digest, run_script's tool list, then the
// task's log and the record's status.
//
//	CT_UPDATE_GOLDEN=1 CT_RUN=TestCtG3cTaskSetup sh scripts/contract.sh node
//	CT_RUN=TestCtG3cTaskSetup sh scripts/contract.sh go
func TestCtG3cTaskSetup(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	dir := filepath.Join(home, ".config", "astra-app", "tasks")
	wdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wdir, "a.txt"), []byte("g3c setup\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wsp := ctWorkspace(t, c, wdir)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")

	var lines []string
	line := func(s string) { lines = append(lines, s) }
	names := map[string]string{model: "<model>"}
	norm := func(s string) string {
		for id, name := range names {
			s = strings.ReplaceAll(s, id, name)
		}
		s = g3cAt.ReplaceAllString(s, `"completedAt":"<at>"`)
		s = g3cSetupDate.ReplaceAllString(s, "<date>")
		s = g3cSetupPlatform.ReplaceAllString(s, "Platform: <os>.")
		s = strings.ReplaceAll(s, wdir, "<wdir>")
		return strings.ReplaceAll(s, home, "<home>")
	}
	digest := func(s string) string {
		h := sha256.Sum256([]byte(s))
		return hex.EncodeToString(h[:6])
	}

	from := len(b24Log(t))
	first := true
	for _, tc := range []struct{ name, typ, model, extra string }{
		{"general named", "general-purpose", model, ""},
		{"general inherited", "general-purpose", "", ""},
		{"explore inherited", "Explore", "", ""},
		{"coder inherited", "coder", "", ""},
		{"coder named", "coder", model, ""},
		{"bg inherited", "general-purpose", "", `,"run_in_background":true`},
	} {
		tag := uniq("ct-g3c-setup")
		names[tag] = "<tag>"
		subPrompt, callID := "G3CSETUP "+tag, "call_g3c_setup_"+strings.ReplaceAll(tc.name, " ", "_")
		llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), subPrompt) },
			mockllm.Reply{Text: "G3CSETUPRESULT"})
		llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult(callID) }, mockllm.Reply{Text: "parent done " + tag})
		args := `{"description":"g3c setup","prompt":"` + subPrompt + `","subagent_type":"` + tc.typ + `"`
		if tc.model != "" {
			args += `,"model":"` + tc.model + `"`
		}
		args += tc.extra + `}`
		llm.Once(func(r *mockllm.Request) bool {
			return r.Stream && strings.Contains(r.LastUserText(), tag+"-go") && !r.HasToolResult(callID)
		}, mockllm.Reply{ToolCalls: []mockllm.ToolCall{{ID: callID, Name: "Task", Args: args}}})
		tid := str(ctThread(t, c, map[string]any{"model": model, "workspaceId": str(wsp["id"])})["id"])
		names[tid] = "<thread>"
		ws := wsDial(t, "/ws/threads")
		evs := turnEvents(t, ws, generate(t, ws, tid, model, tag+"-go"), tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("%s: turn did not complete; types %v", tc.name, evTypes(evs))
		}
		rec := ctTaskRecord(t, dir, subPrompt, "completed")
		names[rec.GetString("id")] = "<task>"
		req, ok := llm.WaitFor(10*time.Second, func(r *mockllm.Request) bool {
			return r.Stream && strings.Contains(r.LastUserText(), subPrompt)
		})
		if !ok {
			t.Fatalf("%s: no subagent request", tc.name)
		}

		line("== " + tc.name)
		var keys []string
		for k := range req.JSON {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch k {
			case "messages", "tools", "system":
			default:
				line("  " + k + "=" + norm(jsjson.MarshalString(req.JSON[k])))
			}
		}
		msgs, _ := req.JSON["messages"].([]any)
		var roles []string
		for _, m := range msgs {
			mm, _ := m.(map[string]any)
			roles = append(roles, str(mm["role"]))
		}
		line("  messages roles=" + strings.Join(roles, ","))
		sys := norm(ctSystemText(&req))
		line("  system len=" + strconv.Itoa(len(sys)) + " sha=" + digest(sys))
		if first {
			first = false
			for _, l := range strings.Split(sys, "\n") {
				line("  | " + l)
			}
		}
		tools, _ := req.JSON["tools"].([]any)
		for _, tl := range tools {
			tm, _ := tl.(map[string]any)
			fn, _ := tm["function"].(map[string]any)
			name := str(fn["name"])
			def := norm(jsjson.MarshalString(tl))
			line("  tool " + name + " sha=" + digest(def))
			if name == "run_script" {
				for _, l := range strings.Split(str(fn["description"]), "\n") {
					if strings.HasPrefix(l, "Callable tools:") {
						line("    " + l)
					}
				}
			}
		}
		for _, m := range ctTaskLog(t, rec) {
			line("  log " + norm(m))
		}
		res, _ := rec.Get("result")
		line("  record status=" + rec.GetString("status") + " result=" + norm(jsjson.MarshalString(res)))
	}

	logged := b24Log(t)[from:]
	if n := strings.Count(logged, "setup mismatch"); n > 0 {
		t.Errorf("Node's run-setup disagreed with Go's request %d times:\n%s", n, logged)
	}
	// G32b: Go's own build of the template (task_template.go) agrees with
	// the one Node's prepare sent.
	if os.Getenv("ALMA_CT_SERVER") == "go" && logged != "" {
		for _, l := range strings.Split(logged, "\n") {
			if strings.Contains(l, "[GoTaskSetup]") && (strings.Contains(l, "template differs") || strings.Contains(l, "template not built")) {
				t.Errorf("Go's task setup template: %s", l)
			}
		}
		if os.Getenv("ALMA_NODE_TASK_SETUP") != "1" && !strings.Contains(logged, "template agrees with Node's") {
			t.Errorf("Go's task setup template was not checked against Node's")
		}
	}
	goldenCompare(t, "g3c_task_setup.txt", lines)
}

var (
	g3cSetupDate     = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	g3cSetupPlatform = regexp.MustCompile(`Platform: [A-Za-z]+\.`)
)
