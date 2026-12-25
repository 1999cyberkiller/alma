//go:build contract

package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// c6ToolRun is a Bash result's run-specific fields in an archive's pretty JSON.
var c6ToolRun = regexp.MustCompile(`"(cwd|durationMs)": ("[^"]*"|\d+)`)

// go-bridge(compaction) C6: POST /api/threads/:id/compact's compactContext
// runs in Go (turns/compaction_manual.go); Node keeps the route, the
// broadcasts and persistCompactionResult. Thread M1 folds its oldest turn
// into a summary; thread M2's last turn is one agentic assistant row bigger
// than the target, so the compaction splits inside it (partialCompactions);
// thread M3's summary calls fail. The answers, broadcasts, rows, the
// summariser transcripts, the next turn's request and the archives are the
// same in node and go modes (contract/testdata/c6-manual.golden.txt,
// recorded in node mode).
func TestC6ManualCompaction(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	llm := ctLLM(t)
	model := b6Provider(t, c, "custom", llm.URL+"/v1", "mock-c6", map[string]any{"apiFormat": "openai-chat"})
	const window = 200000
	b6WindowModel(t, c, model, window)
	ws := wsDial(t, "/ws/threads")
	r := &c4Rec{t: t, labels: map[string]string{}}
	isSummary := func(q *mockllm.Request) bool {
		return q.Stream && strings.Contains(q.LastUserText(), "full conversation to compact")
	}
	summaryOf := func(tag string) func(q *mockllm.Request) bool {
		return func(q *mockllm.Request) bool {
			return isSummary(q) && strings.Contains(q.LastUserText(), "ct-c6-"+tag+"-seed-0")
		}
	}
	turn := func(tid, text string, replies ...mockllm.Reply) {
		for _, reply := range replies {
			llm.Once(func(q *mockllm.Request) bool {
				return q.Stream && !isSummary(q) && strings.Contains(q.LastUserText(), text)
			}, reply)
		}
		evs := turnEvents(t, ws, generate(t, ws, tid, model, text), tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("turn %q did not complete; types %v", text, evTypes(evs))
		}
		if indexOf(evs, 0, isType("context_compaction_started")) >= 0 {
			t.Fatalf("turn %q compacted by itself", text)
		}
	}
	compactedTokens := map[float64]bool{}
	compact := func(label, tag, tid string) {
		mark := ws.mark()
		ans := c.post("/api/threads/"+esc(tid)+"/compact", map[string]any{}).Want(200).Obj()
		ws.waitFor(mark, 30*time.Second, "context_compacted", func(m map[string]any) bool {
			return m["type"] == "context_compacted" && dig(m, "data", "threadId") == tid
		})
		if ans["success"] == true {
			ws.waitFor(mark, 10*time.Second, "context_usage_update", func(m map[string]any) bool {
				return m["type"] == "context_usage_update" && dig(m, "data", "threadId") == tid
			})
		}
		var evs []map[string]any
		for _, m := range ws.since(mark) {
			if dig(m, "data", "threadId") == tid || dig(m, "data", "id") == tid {
				evs = append(evs, m)
			}
		}
		// A usage update from the turn before may land after the mark.
		if i := indexOf(evs, 0, isType("context_compaction_started")); i > 0 {
			evs = evs[i:]
		}
		for _, ev := range evs {
			if ev["type"] == "context_compacted" && dig(ev, "data", "success") == true {
				compactedTokens[c4Tokens(t, dig(ev, "data", "compactedTokens"))] = true
			}
		}
		saved, _ := ans["savedTokens"].(float64)
		r.line("thread %s", label)
		r.line("answer success=%v compactedCount=%v saved>0=%v error=%v code=%v", ans["success"], ans["compactedCount"], saved > 0, ans["error"], ans["code"])
		r.events(evs, window)
		r.rows(c, tid, compactedTokens)
		for _, m := range c.get("/api/threads/" + esc(tid) + "/messages").Want(200).Arr() {
			if pb := dig(m, "metadata", "compactedPartsBefore"); pb != nil {
				r.line("row %s compactedPartsBefore=%v", r.label(str(dig(m, "id"))), pb)
			}
		}
		for _, q := range llm.Requests() {
			q := q
			if summaryOf(tag)(&q) {
				r.line("summary request %s %s", label, c4Norm(c5SentAt.ReplaceAllString(q.LastUserText(), "[Message sent-at: <time>]")))
			}
		}
		// The next turn sends what the compaction left of the history.
		next := "ct-c6-" + tag + "-next"
		turn(tid, next, mockllm.Reply{Text: "ct-c6-" + tag + " done"})
		for _, q := range llm.Requests() {
			q := q
			if isSummary(&q) || !q.Stream || !strings.Contains(q.LastUserText(), next) {
				continue
			}
			var body map[string]any
			if err := json.Unmarshal(q.Body, &body); err != nil {
				t.Fatalf("%s body: %v", label, err)
			}
			var msgs []any
			raw, _ := body["messages"].([]any)
			for _, m := range raw {
				if dig(m, "role") != "system" {
					msgs = append(msgs, c4NormAll(m))
				}
			}
			pretty, _ := json.MarshalIndent(msgs, "", "  ")
			r.line("request %s %s", label, pretty)
		}
		files, _ := filepath.Glob(filepath.Join(home, ".config", "astra-app", "compaction-archive", tid, "*.md"))
		sort.Strings(files)
		for i, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			text := c5ArchiveID.ReplaceAllStringFunc(string(b), func(m string) string { return "id `" + r.label(c5ArchiveID.FindStringSubmatch(m)[1]) + "`" })
			r.line("archive %s %d %s", label, i+1, c4Norm(strings.ReplaceAll(text, tid, "<thread>")))
		}
	}
	seed := func(tid, tag string, n int) {
		for i := 0; i < n; i++ {
			turn(tid, fmt.Sprintf("ct-c6-%s-seed-%d hello", tag, i)+c5Pad, mockllm.Reply{Text: fmt.Sprintf("ct-c6-%s-reply-%d", tag, i) + c5Pad})
		}
	}

	tidM1 := str(ctThread(t, c, map[string]any{"model": model})["id"])
	seed(tidM1, "m1", 3)
	llm.Once(summaryOf("m1"), mockllm.Reply{Text: "## ct-c6-summary-m1"})
	compact("M1", "m1", tidM1)

	// M2: one small turn, then an agentic turn of four big steps.
	tidM2 := str(ctThread(t, c, map[string]any{"model": model})["id"])
	seed(tidM2, "m2", 1)
	big := strings.Repeat("ct-c6 step text ", 7000)
	var steps []mockllm.Reply
	for i := 0; i < 4; i++ {
		steps = append(steps, mockllm.Reply{Text: fmt.Sprintf("step %d ", i) + big,
			ToolCalls: []mockllm.ToolCall{{ID: fmt.Sprintf("ct-c6-call-%d", i), Name: "Bash", Args: fmt.Sprintf(`{"command":"echo ct-c6-%d","description":"contract test"}`, i)}}})
	}
	steps = append(steps, mockllm.Reply{Text: "ct-c6-m2 agentic done"})
	turn(tidM2, "ct-c6-m2-agentic", steps...)
	llm.Once(summaryOf("m2"), mockllm.Reply{Text: "## ct-c6-summary-m2"})
	compact("M2", "m2", tidM2)

	tidM3 := str(ctThread(t, c, map[string]any{"model": model})["id"])
	seed(tidM3, "m3", 3)
	llm.On(summaryOf("m3"), mockllm.Reply{Status: 400, ErrorMessage: "ct-c6 summary refused"})
	compact("M3", "m3", tidM3)

	out := make([]string, len(r.lines))
	for i, l := range r.lines {
		out[i] = c6ToolRun.ReplaceAllString(strings.NewReplacer(tidM1, "<threadM1>", tidM2, "<threadM2>", tidM3, "<threadM3>").Replace(l), `"$1": "<run>"`)
	}
	goldenCompare(t, "c6-manual.golden.txt", out)
}
