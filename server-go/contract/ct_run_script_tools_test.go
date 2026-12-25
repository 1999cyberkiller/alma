//go:build contract

package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// TestCtRunScriptTools: run_script (PTC) in a turn, on a fake bun that runs
// only the shell after the code's #CT-SH line (the TS preamble is skipped).
// One run calls Read through /api/tools/invoke with the run's session, one
// fails, one times out and one prints past the 256k hard cap. What the model
// sees and the persisted parts are the golden (recorded in node mode). In go
// mode the Go turn runs the tool (native_runscript.go), unless
// ALMA_NODE_RUN_SCRIPT=1: Go's sandbox puts bun in its own process group and
// Node's does not, which the fake bun writes down.
//
//	CT_UPDATE_GOLDEN=1 CT_RUN=TestCtRunScriptTools sh scripts/contract.sh node
//	CT_RUN=TestCtRunScriptTools sh scripts/contract.sh go
//	ALMA_NODE_RUN_SCRIPT=1 CT_RUN=TestCtRunScriptTools sh scripts/contract.sh go
func TestCtRunScriptTools(t *testing.T) {
	c := newClient(t)
	sandbox := b33Sandbox(t)
	pgidLog := filepath.Join(sandbox, "bun", "ct-runscript-pgid.log")
	_ = os.Remove(pgidLog)
	b33WriteExec(t, filepath.Join(sandbox, "bun", "bun"), `#!/bin/sh
own=shared
[ "$(ps -o pgid= -p $$ 2>/dev/null | tr -d ' ')" = "$$" ] && own=own
echo "$own" >>`+rsShellQuote(pgidLog)+`
sed -n '/^#CT-SH$/,$p' "$2" >"$2.sh"
exec /bin/sh "$2.sh"
`)
	t.Cleanup(func() { os.Remove(pgidLog) })
	readFile := filepath.Join(sandbox, "ct-runscript.txt")
	if err := os.WriteFile(readFile, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(readFile) })

	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")
	tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
	ws := wsDial(t, "/ws/threads")

	args := func(code, extra string) string {
		b, _ := json.Marshal("#CT-SH\n" + code)
		return `{"description":"ct","code":` + string(b) + extra + `}`
	}
	invoke := `curl -s -X POST -H 'Content-Type: application/json' -d "{\"name\":\"Read\",\"args\":{\"file_path\":\"` + readFile +
		`\"},\"session\":\"$ALMA_PTC_SESSION\",\"token\":\"$ALMA_PTC_TOKEN\"}" "$ALMA_API_URL/api/tools/invoke" | head -c 300; echo`
	calls := []mockllm.ToolCall{
		{ID: "call_rs_ok", Name: "run_script", Args: args("echo hello\necho warn >&2\n"+invoke+"\n[ -n \"$ALMA_BIN\" ] && echo bin-set\n", "")},
		{ID: "call_rs_fail", Name: "run_script", Args: args("echo partial\necho boom >&2\nexit 3\n", `,"language":"javascript"`)},
		{ID: "call_rs_timeout", Name: "run_script", Args: args("echo started\nexec sleep 5\n", `,"timeout_ms":400`)},
		{ID: "call_rs_big", Name: "run_script", Args: args("head -c 300000 /dev/zero | tr '\\0' a\necho big >&2\n", "")},
	}
	const tag = "ct-run-script-tools"
	mine := func(r *mockllm.Request) bool { return r.Stream && strings.Contains(string(r.Body), tag) }
	prev := ""
	for _, call := range calls {
		after, cur := prev, call
		llm.Once(func(r *mockllm.Request) bool {
			return mine(r) && (after == "" || r.HasToolResult(after)) && !r.HasToolResult(cur.ID)
		}, mockllm.Reply{ToolCalls: []mockllm.ToolCall{cur}})
		prev = call.ID
	}
	last := prev
	llm.On(func(r *mockllm.Request) bool { return mine(r) && r.HasToolResult(last) }, mockllm.Reply{Text: tag + " done"})
	turnEvents(t, ws, generate(t, ws, tid, model, tag+" go"), tid)

	session := regexp.MustCompile(`ptc-\d+-[0-9a-f]{12}`)
	duration := regexp.MustCompile(`(\\*"durationMs\\*":)\d+`)
	spill := regexp.MustCompile(`saved to [^ "\\]*run_script-(stdout|stderr)-[0-9a-f]{12}\.\w+`)
	// The hard cap's note carries the overflow path (<sandbox>/.config/astra-app/
	// tool-overflow/…), so the big run's compacted counts move with the
	// sandbox's length (mktemp -d: /var/folders/… on macOS, /tmp on Linux):
	// they are written relative to it.
	home := len(sandbox)
	counts := regexp.MustCompile(`(compacted |\(2 lines, )(\d+)( chars| bytes)`)
	norm := func(s string) string {
		s = counts.ReplaceAllStringFunc(s, func(m string) string {
			g := counts.FindStringSubmatch(m)
			n, _ := strconv.Atoi(g[2])
			return g[1] + itoa(n-home) + "+<home>" + g[3]
		})
		s = strings.ReplaceAll(s, readFile, "<file>")
		s = strings.ReplaceAll(s, sandbox, "<sandbox>")
		s = session.ReplaceAllString(s, "<session>")
		s = duration.ReplaceAllString(s, "${1}<N>")
		return spill.ReplaceAllString(s, "saved to <overflow>/run_script-$1-<hash>")
	}
	// The big run's 300000 a's (model side: what is left of them) are one token.
	as := regexp.MustCompile(`a{200,}`)
	squash := func(s string) string {
		return as.ReplaceAllStringFunc(s, func(m string) string { return "<a×" + itoa(len(m)+2*home) + "-2<home>>" })
	}
	var lines []string
	results := map[string]string{}
	for _, r := range llm.RequestsOf(mockllm.KindChat) {
		if !r.Stream {
			continue
		}
		var body struct {
			Messages []map[string]any `json:"messages"`
		}
		if err := json.Unmarshal(r.Body, &body); err != nil {
			t.Fatal(err)
		}
		for _, m := range body.Messages {
			if id, _ := m["tool_call_id"].(string); strings.HasPrefix(id, "call_rs_") {
				b, _ := json.Marshal(m)
				results[id] = string(b)
			}
		}
	}
	parts := map[string]string{}
	for _, m := range c.get("/api/threads/" + esc(tid) + "/messages").Want(200).Arr() {
		ps, _ := dig(m, "message", "parts").([]any)
		for _, p := range ps {
			if id := str(dig(p, "toolCallId")); strings.HasPrefix(id, "call_rs_") {
				b, _ := json.Marshal(map[string]any{"state": dig(p, "state"), "errorText": dig(p, "errorText"), "output": dig(p, "output")})
				parts[id] = string(b)
			}
		}
	}
	for _, call := range calls {
		if results[call.ID] == "" || parts[call.ID] == "" {
			t.Errorf("%s: no result", call.ID)
		}
		lines = append(lines, call.ID+" model: "+squash(norm(results[call.ID])), call.ID+" part: "+squash(norm(parts[call.ID])))
	}
	goldenCompare(t, "run-script-tools.golden.txt", lines)

	// Who ran the sandbox.
	b, _ := os.ReadFile(pgidLog)
	want := "shared"
	if ctServer() == "go" && os.Getenv("ALMA_NODE_RUN_SCRIPT") != "1" {
		want = "own"
	}
	runs := strings.Fields(string(b))
	if len(runs) != len(calls) {
		t.Errorf("bun ran %d times, want %d: %q", len(runs), len(calls), runs)
	}
	for i, r := range runs {
		if r != want {
			t.Errorf("run %d: bun's process group %s, want %s (who ran the sandbox)", i, r, want)
		}
	}
}

func rsShellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
