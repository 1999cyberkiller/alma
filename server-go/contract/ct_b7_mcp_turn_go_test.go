//go:build contract

package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// B7: turns that call MCP tools and the MCP resource tools. With
// ALMA_GO_TURNS=1 the go modes run these calls in Go (internal/turns/mcp.go);
// node mode runs them in Node. Every mode must send the model the same tool
// results and persist the same tool parts: both are compared with one
// golden, testdata/b7-mcp-turn.golden.json.

// b7MCPServer registers the stdio fixture with its B7 tools and returns the
// server name.
func b7MCPServer(t *testing.T, c *ctClient) string {
	t.Helper()
	node, script := ctMCPScript(t)
	name := uniq("ct-b7")
	// route: POST /api/mcp-servers
	c.post("/api/mcp-servers", map[string]any{
		"name":   name,
		"config": map[string]any{"command": node, "args": []string{script, name, "b7"}},
	}).Want(201)
	t.Cleanup(func() { ctMCPRemove(t, c, name) })
	ctMCPWaitConnected(t, c, name)
	return name
}

// b7Calls are the calls the model makes in one step, by call id.
func b7Calls(server string) []mockllm.ToolCall {
	tool := func(n string) string { return server + "__" + n }
	return []mockllm.ToolCall{
		{ID: "call_b7_echo", Name: tool("echo"), Args: `{"text":"hi b7"}`},
		{ID: "call_b7_count", Name: tool("b7_count"), Args: `{"n":7,"label":"seven"}`},
		{ID: "call_b7_image", Name: tool("b7_image"), Args: `{}`},
		{ID: "call_b7_embedded", Name: tool("b7_embedded"), Args: `{}`},
		{ID: "call_b7_long", Name: tool("b7_long"), Args: `{}`},
		{ID: "call_b7_empty", Name: tool("b7_empty"), Args: `{}`},
		{ID: "call_b7_structured", Name: tool("b7_structured"), Args: `{}`},
		{ID: "call_b7_fail", Name: tool("b7_fail"), Args: `{}`},
		{ID: "call_b7_rpc", Name: tool("b7_rpc_error"), Args: `{}`},
		{ID: "call_b7_secret", Name: tool("b7_secret"), Args: `{}`},
		{ID: "call_b7_list", Name: "mcp_list_resources", Args: `{"server_name":"` + server + `"}`},
		{ID: "call_b7_read", Name: "mcp_read_resource", Args: `{"server_name":"` + server + `","uri":"ct://doc/hello"}`},
		{ID: "call_b7_blob", Name: "mcp_read_resource", Args: `{"server_name":"` + server + `","uri":"ct://doc/blob"}`},
		{ID: "call_b7_missing", Name: "mcp_read_resource", Args: `{"server_name":"` + server + `","uri":"ct://doc/nope"}`},
	}
}

var (
	b7OverflowRe = regexp.MustCompile(`[^\s"\\]*tool-overflow[/\\]+`)
	b7SpillRe    = regexp.MustCompile(`-[0-9a-f]{8,40}\.(txt|json|md|log)`)
)

// b7Normalize makes a value comparable across runs: the random server name
// and the overflow directory are replaced, and the spill file's hash (its
// name carries the tool id) is dropped.
func b7Normalize(v any, server string) any {
	b, _ := json.Marshal(v)
	s := strings.ReplaceAll(string(b), server, "<srv>")
	s = b7OverflowRe.ReplaceAllString(s, "<overflow>/")
	s = b7SpillRe.ReplaceAllString(s, "-<hash>.$1")
	var out any
	_ = json.Unmarshal([]byte(s), &out)
	return out
}

// b7ToolResults collects every object in a request body that carries a tool
// result (chat: role tool / tool_call_id; Anthropic: tool_result /
// tool_use_id), by call id.
func b7ToolResults(v any, into map[string]any) {
	switch x := v.(type) {
	case map[string]any:
		if id, _ := x["tool_call_id"].(string); id != "" {
			into[id] = x
		}
		if id, _ := x["tool_use_id"].(string); id != "" && x["type"] == "tool_result" {
			into[id] = x
		}
		for _, e := range x {
			b7ToolResults(e, into)
		}
	case []any:
		for _, e := range x {
			b7ToolResults(e, into)
		}
	}
}

func b7Turn(t *testing.T, c *ctClient, llm *mockllm.Server, model, server, tag string, kind mockllm.Kind) map[string]any {
	t.Helper()
	tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
	calls := b7Calls(server)
	llm.Once(func(r *mockllm.Request) bool {
		return r.Stream && strings.Contains(r.LastUserText(), tag) && !r.HasToolResult("call_b7_echo")
	},
		mockllm.Reply{ToolCalls: calls})
	llm.On(func(r *mockllm.Request) bool { return r.Stream && r.HasToolResult("call_b7_echo") }, mockllm.Reply{Text: "b7 done"})

	var keys []string
	for _, tc := range calls {
		keys = append(keys, tc.Name)
	}
	ws := wsDial(t, "/ws/threads")
	mark := ws.mark()
	ws.send(map[string]any{"type": "generate_response", "data": map[string]any{
		"threadId": tid, "model": model, "enabledMCPServerIds": []string{server}, "tools": keys,
		"userMessage": map[string]any{"role": "user", "parts": []any{map[string]any{"type": "text", "text": tag}}},
	}})
	evs := turnEvents(t, ws, mark, tid)
	done := indexOf(evs, 0, isType("generation_completed"))
	if done < 0 {
		t.Fatalf("turn did not complete; types %v", evTypes(evs))
	}

	var second *mockllm.Request
	reqs := llm.RequestsOf(kind)
	for i := range reqs {
		if reqs[i].Stream && reqs[i].HasToolResult("call_b7_echo") {
			second = &reqs[i]
		}
	}
	if second == nil {
		t.Fatalf("no request with the tool results (%d requests)", len(reqs))
	}
	results := map[string]any{}
	b7ToolResults(second.JSON, results)

	msgs := c.get("/api/threads/" + esc(tid) + "/messages").Want(200).Arr()
	if len(msgs) != 2 || !strings.Contains(assistantText(msgs[1]), "b7 done") {
		t.Fatalf("persisted %d messages: %v", len(msgs), msgs)
	}
	parts := map[string]any{}
	ps, _ := dig(msgs[1], "message", "parts").([]any)
	for _, p := range ps {
		m, _ := p.(map[string]any)
		id, _ := m["toolCallId"].(string)
		if id == "" {
			continue
		}
		keep := map[string]any{}
		for _, k := range []string{"type", "state", "input", "output", "errorText"} {
			if v, ok := m[k]; ok {
				keep[k] = v
			}
		}
		parts[id] = keep
	}
	return b7Normalize(map[string]any{"modelToolResults": results, "persistedToolParts": parts}, server).(map[string]any)
}

// b7Preview keeps 40 runes of a compacted result's head and tail. The
// compaction marker carries the overflow path (<HOME>/.config/astra-app/
// tool-overflow, HOME the run's mktemp -d sandbox), so the preview's budget
// and its cut points move with the sandbox's length (/var/folders/… on
// macOS, /tmp on Linux); the counts in the marker do not.
func b7Preview(v any) any {
	const keep = 40
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = b7Preview(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = b7Preview(e)
		}
		return out
	case string:
		// The model side carries the tool result as a JSON string.
		if strings.HasPrefix(x, "[") || strings.HasPrefix(x, "{") {
			var inner any
			if json.Unmarshal([]byte(x), &inner) == nil {
				b, _ := json.Marshal(b7Preview(inner))
				return string(b)
			}
		}
		i := strings.Index(x, "\n...[alma compacted ")
		j := strings.LastIndex(x, "]...\n")
		if i < 0 || j < i {
			return x
		}
		head, tail := []rune(x[:i]), []rune(x[j+len("]...\n"):])
		if len(head) > keep {
			head = append(head[:keep:keep], '…')
		}
		if len(tail) > keep {
			tail = append([]rune{'…'}, tail[len(tail)-keep:]...)
		}
		return string(head) + x[i:j+len("]...\n")] + string(tail)
	}
	return v
}

// b7Golden compares got with the golden entry key; a missing or different
// entry fails with got in full (paste it into the golden after checking it
// against node mode).
func b7Golden(t *testing.T, key string, got map[string]any) {
	t.Helper()
	raw, _ := os.ReadFile(filepath.Join("testdata", "b7-mcp-turn.golden.json"))
	var golden map[string]any
	_ = json.Unmarshal(raw, &golden)
	want := b7Preview(golden[key])
	got = b7Preview(got).(map[string]any)
	gb, _ := json.MarshalIndent(got, "", "  ")
	wb, _ := json.MarshalIndent(want, "", "  ")
	if string(gb) == string(wb) {
		return
	}
	if w, ok := want.(map[string]any); ok {
		for _, sec := range []string{"modelToolResults", "persistedToolParts"} {
			gs, _ := got[sec].(map[string]any)
			ws, _ := w[sec].(map[string]any)
			ids := map[string]bool{}
			for id := range gs {
				ids[id] = true
			}
			for id := range ws {
				ids[id] = true
			}
			var sorted []string
			for id := range ids {
				sorted = append(sorted, id)
			}
			sort.Strings(sorted)
			for _, id := range sorted {
				a, _ := json.Marshal(gs[id])
				b, _ := json.Marshal(ws[id])
				if string(a) != string(b) {
					t.Errorf("%s %s:\n got %.3000s\nwant %.3000s", sec, id, a, b)
				}
			}
		}
	}
	t.Fatalf("%s differs from the golden; got:\n%s", key, gb)
}

func TestB7MCPTurnChat(t *testing.T) {
	c := newClient(t)
	server := b7MCPServer(t, c)
	llm := ctLLM(t)
	model := b6Provider(t, c, "moonshot", llm.URL+"/v1", "mock-b7-chat", nil)
	b7Golden(t, "chat", b7Turn(t, c, llm, model, server, "ct-b7-chat", mockllm.KindChat))
}

func TestB7MCPTurnAnthropic(t *testing.T) {
	c := newClient(t)
	server := b7MCPServer(t, c)
	llm := ctLLM(t)
	model := b6Provider(t, c, "kimi-coding-plan", llm.URL+"/v1", "mock-b7-ant", nil)
	b7Golden(t, "anthropic", b7Turn(t, c, llm, model, server, "ct-b7-ant", mockllm.KindAnthropic))
}
