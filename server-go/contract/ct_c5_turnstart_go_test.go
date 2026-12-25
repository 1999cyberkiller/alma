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

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// go-bridge(compaction) C5: a Go turn's turn-start auto-compaction
// (prepareTurnRequest's compactContext, and its emergency fallbackCompaction)
// runs in Go; Node keeps the decision, the broadcasts and the persist. Thread
// A compacts with a summary; thread B's summary calls fail (the turn goes on
// uncompacted); thread C's summary is bigger than what it replaces, so the
// emergency truncation applies. The summariser's transcript, the broadcasts,
// the persisted rows, the turn's request and the archives are the same in
// node and go modes (contract/testdata/c5-turnstart.golden.txt, recorded in
// node mode).

// c5SentAt is a sent-at line of the summariser's transcript.
var c5SentAt = regexp.MustCompile(`\[Message sent-at: [^\]\n]*\]`)

// c5ArchiveID is a message id in an archive heading.
var c5ArchiveID = regexp.MustCompile("id `([^`]+)`")

// c5Pad makes the seeded turns big enough that a short summary saves tokens.
var c5Pad = strings.Repeat(" filler", 60)

func TestC5TurnStartCompaction(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	llm := ctLLM(t)
	// custom (openai-chat) is a type the Go server builds the summary model for.
	model := b6Provider(t, c, "custom", llm.URL+"/v1", "mock-c5", map[string]any{"apiFormat": "openai-chat"})
	const window = 200000
	b6WindowModel(t, c, model, window)
	ws := wsDial(t, "/ws/threads")
	r := &c4Rec{t: t, labels: map[string]string{}}
	summaryOf := func(tag string) func(q *mockllm.Request) bool {
		return func(q *mockllm.Request) bool {
			return q.Stream && strings.Contains(q.LastUserText(), "full conversation to compact") && strings.Contains(q.LastUserText(), "ct-c5-"+tag+"-seed-0")
		}
	}
	isSummary := func(q *mockllm.Request) bool {
		return q.Stream && strings.Contains(q.LastUserText(), "full conversation to compact")
	}
	// seed runs five turns; the last reports a context near the window, so
	// the next send compacts before its request.
	seed := func(tid, tag string) {
		for i := 0; i < 5; i++ {
			text := fmt.Sprintf("ct-c5-%s-seed-%d hello", tag, i)
			sent := text + c5Pad
			reply := mockllm.Reply{Text: fmt.Sprintf("ct-c5-%s-reply-%d", tag, i) + c5Pad}
			if i == 4 {
				reply.Usage = &mockllm.Usage{Input: 190000, Output: 20}
			}
			llm.Once(func(q *mockllm.Request) bool {
				return q.Stream && !isSummary(q) && strings.Contains(q.LastUserText(), text)
			}, reply)
			evs := turnEvents(t, ws, generate(t, ws, tid, model, sent), tid)
			if indexOf(evs, 0, isType("generation_completed")) < 0 {
				t.Fatalf("seed %s %d did not complete; types %v", tag, i, evTypes(evs))
			}
		}
	}
	compactedTokens := map[float64]bool{}
	run := func(label, tag string) string {
		tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
		seed(tid, tag)
		goText := "ct-c5-" + tag + "-go"
		llm.Once(func(q *mockllm.Request) bool {
			return q.Stream && !isSummary(q) && strings.Contains(q.LastUserText(), goText)
		},
			mockllm.Reply{Text: "ct-c5-" + tag + " done"})
		evs := turnEvents(t, ws, generate(t, ws, tid, model, goText), tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("turn %s did not complete; types %v", label, evTypes(evs))
		}
		if indexOf(evs, 0, isType("context_compaction_started")) < 0 {
			t.Fatalf("turn %s did not compact; types %v", label, evTypes(evs))
		}
		for _, ev := range evs {
			if ev["type"] == "context_compacted" && dig(ev, "data", "success") == true {
				compactedTokens[c4Tokens(t, dig(ev, "data", "compactedTokens"))] = true
			}
		}
		r.line("thread %s", label)
		r.events(evs, window)
		r.rows(c, tid, compactedTokens)
		// The summariser's transcript, every call.
		for _, q := range llm.Requests() {
			q := q
			if summaryOf(tag)(&q) {
				r.line("summary request %s %s", label, c5SentAt.ReplaceAllString(q.LastUserText(), "[Message sent-at: <time>]"))
			}
		}
		// The turn's own request: what the compaction left of the history.
		found := false
		for _, q := range llm.Requests() {
			q := q
			if isSummary(&q) || !q.Stream || !strings.Contains(q.LastUserText(), goText) {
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
			found = true
		}
		if !found {
			t.Fatalf("no %s request", label)
		}
		dir := filepath.Join(home, ".config", "astra-app", "compaction-archive", tid)
		files, _ := filepath.Glob(filepath.Join(dir, "*.md"))
		sort.Strings(files)
		for i, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			text := c5ArchiveID.ReplaceAllStringFunc(string(b), func(m string) string { return "id `" + r.label(c5ArchiveID.FindStringSubmatch(m)[1]) + "`" })
			r.line("archive %s %d %s", label, i+1, c4Norm(strings.ReplaceAll(text, tid, "<thread>")))
		}
		return tid
	}

	llm.Once(summaryOf("a"), mockllm.Reply{Text: "## ct-c5-summary-a"})
	tidA := run("A", "a")

	llm.On(summaryOf("b"), mockllm.Reply{Status: 400, ErrorMessage: "ct-c5 summary refused"})
	tidB := run("B", "b")

	// A summary far bigger than the two turns it replaces saves nothing.
	llm.Once(summaryOf("c"), mockllm.Reply{Text: "## ct-c5-summary-c " + strings.Repeat("padding ", 1500)})
	tidC := run("C", "c")

	out := make([]string, len(r.lines))
	for i, l := range r.lines {
		out[i] = strings.NewReplacer(tidA, "<threadA>", tidB, "<threadB>", tidC, "<threadC>").Replace(l)
	}
	goldenCompare(t, "c5-turnstart.golden.txt", out)
}
