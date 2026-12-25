package turns

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai/provider"
)

// B5: request shape (getAIModel's custom case) and withHostedProviderTools,
// ported from electron/tools/hostedProviderTools.test.ts.

func TestParseCustomHeaders(t *testing.T) {
	for _, raw := range []string{"", "{", "null", "1", "true", "{}"} {
		if got := parseCustomHeaders(raw); got != nil {
			t.Fatalf("%q: %v", raw, got)
		}
	}
	got := parseCustomHeaders(`{"X-B":"2","x-a":"1","X-B":"3"}`)
	// JS keeps the first position of a repeated key with the last value.
	want := []headerEntry{{"X-B", "3"}, {"x-a", "1"}}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
	h, err := sdkHeaders([]headerEntry{{"X-Org", "a"}, {"x-org", "b"}, {"Authorization", "Bearer c"}})
	if err != nil || len(h) != 2 || h["x-org"] != "b" || h["authorization"] != "Bearer c" {
		t.Fatalf("sdkHeaders %v %v", h, err)
	}
	if h, err := sdkHeaders(nil); h != nil || err != nil {
		t.Fatal("nil entries must give nil headers")
	}
}

func TestWithMaxCompletionTokens(t *testing.T) {
	var seen *http.Request
	var body []byte
	next := func(req *http.Request) (*http.Response, error) {
		seen = req
		body, _ = io.ReadAll(req.Body)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(""))}, nil
	}
	custom := []headerEntry{{"X-Org", "o"}, {"authorization", "Bearer custom"}}
	f := withMaxCompletionTokens(next, custom)

	mk := func(b string) *http.Request {
		req, _ := http.NewRequest("POST", "http://x/v1/chat/completions", bytes.NewReader([]byte(b)))
		req.Header.Set("Authorization", "Bearer sdk")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Org", "o")
		return req
	}

	// max_tokens → max_completion_tokens appended at the end, headers spread.
	if _, err := f(mk(`{"model":"m","max_tokens":5,"stream":true}`)); err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"model":"m","stream":true,"max_completion_tokens":5}` {
		t.Fatalf("body %s", body)
	}
	if got := seen.Header.Get("Authorization"); got != "Bearer custom" {
		t.Fatalf("authorization %q", got)
	}
	// The SDK record has x-org (lowercase); the custom X-Org is another key of
	// the spread object, and fetch's Headers joins the two.
	if got := seen.Header.Values("X-Org"); len(got) != 1 || got[0] != "o, o" {
		t.Fatalf("x-org %v", got)
	}
	if seen.ContentLength != int64(len(body)) {
		t.Fatalf("content length %d vs %d", seen.ContentLength, len(body))
	}

	// An existing max_completion_tokens keeps its position.
	f(mk(`{"max_completion_tokens":1,"max_tokens":7}`))
	if string(body) != `{"max_completion_tokens":7}` {
		t.Fatalf("body %s", body)
	}

	// No max_tokens: body and headers untouched.
	f(mk(`{"model":"m"}`))
	if string(body) != `{"model":"m"}` || seen.Header.Get("Authorization") != "Bearer sdk" {
		t.Fatalf("passthrough %s %v", body, seen.Header)
	}
	f(mk(`not json`))
	if string(body) != `not json` {
		t.Fatalf("passthrough %s", body)
	}
}

var pngBase64 = "iVBORw0KGgo" + strings.Repeat("A", 2048)

func TestSniffBase64ImageMediaType(t *testing.T) {
	cases := map[string]string{
		pngBase64:                              "image/png",
		"/9j/" + strings.Repeat("A", 2048):     "image/jpeg",
		"R0lGODlh" + strings.Repeat("A", 2048): "image/gif",
		"UklGR" + strings.Repeat("A", 2048):    "image/webp",
		"iVBORw0KGgo":                          "",
		"ZZZZ" + strings.Repeat("A", 2048):     "",
	}
	for in, want := range cases {
		if got := sniffBase64ImageMediaType(in); got != want {
			t.Fatalf("%.12s: %q want %q", in, got, want)
		}
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRewriteHostedImageResult(t *testing.T) {
	persist := func(b64, mt string) string {
		return "http://localhost:24001/api/gallery/cache/x." + strings.TrimPrefix(mt, "image/")
	}
	out := rewriteHostedImageResult(map[string]any{"result": pngBase64, "revised_prompt": "a cat"}, persist)
	if out == nil {
		t.Fatal("nil")
	}
	got := mustJSON(t, out)
	want := `{"revised_prompt":"a cat","image_url":"http://localhost:24001/api/gallery/cache/x.png","mime_type":"image/png","bytes":1544}`
	if got != want {
		t.Fatalf("got %s", got)
	}
	out = rewriteHostedImageResult(map[string]any{"b64_json": "data:image/png;base64," + pngBase64}, persist)
	if out == nil || strings.Contains(mustJSON(t, out), "b64_json") {
		t.Fatalf("data url: %v", out)
	}
	for _, r := range []any{map[string]any{"result": "ok"}, "plain string", map[string]any{"query": "w", "results": []any{}}} {
		if rewriteHostedImageResult(r, persist) != nil {
			t.Fatalf("rewrote %v", r)
		}
	}
	if rewriteHostedImageResult(map[string]any{"result": pngBase64}, func(string, string) string { return "" }) != nil {
		t.Fatal("persist failure must leave the result untouched")
	}
}

func collect(seq func(func(provider.StreamPart) bool)) []provider.StreamPart {
	var out []provider.StreamPart
	seq(func(p provider.StreamPart) bool { out = append(out, p); return true })
	return out
}

func fromSlice(parts []provider.StreamPart) func(func(provider.StreamPart) bool) {
	return func(yield func(provider.StreamPart) bool) {
		for _, p := range parts {
			if !yield(p) {
				return
			}
		}
	}
}

func summary(parts []provider.StreamPart) []string {
	var out []string
	for _, p := range parts {
		s := p.Type
		if p.ToolName != "" {
			s += ":" + p.ToolName
		}
		if isTrue(p.ProviderExecuted) {
			s += "+pe"
		}
		if isTrue(p.Dynamic) {
			s += "+dyn"
		}
		if p.FinishReason != nil {
			s += ":" + string(p.FinishReason.Unified)
		}
		out = append(out, s)
	}
	return out
}

func TestHostedToolStreamXSearch(t *testing.T) {
	// Grok's x_keyword_search arrives unflagged with no result; the text
	// answer follows and the step finishes with tool-calls.
	parts := []provider.StreamPart{
		{Type: provider.StreamToolInputStart, ID: "xs_1", ToolName: "x_keyword_search"},
		{Type: provider.StreamToolInputDelta, ID: "xs_1", Delta: `{"query":"magpie"}`},
		{Type: provider.StreamToolInputEnd, ID: "xs_1"},
		{Type: provider.StreamToolCall, ToolCallID: "xs_1", ToolName: "x_keyword_search", Input: `{"query":"magpie"}`},
		{Type: "text-delta", ID: "m", Delta: "People like it."},
		{Type: provider.StreamFinish, FinishReason: &provider.FinishReason{Unified: provider.FinishToolCalls, Raw: "x"}},
	}
	got := collect(hostedToolStream(fromSlice(parts), map[string]bool{"Read": true}, nil))
	want := []string{
		"tool-input-start:x_keyword_search+pe+dyn", "tool-input-delta", "tool-input-end",
		"tool-call:x_keyword_search+pe+dyn", "text-delta",
		"tool-result:x_keyword_search+dyn", "finish:stop",
	}
	if !slices.Equal(summary(got), want) {
		t.Fatalf("got %v", summary(got))
	}
	if r := mustJSON(t, got[5].Result); r != `{"status":"completed"}` {
		t.Fatalf("result %s", r)
	}
	if got[6].FinishReason.Raw != "x" || parts[5].FinishReason.Unified != provider.FinishToolCalls {
		t.Fatal("finish reason must be copied, raw kept")
	}
}

func TestHostedToolStreamFreeformAndClientCalls(t *testing.T) {
	// A freeform (string-literal input) undeclared call is server-side; a
	// declared client call alongside keeps the finish reason.
	parts := []provider.StreamPart{
		{Type: provider.StreamToolCall, ToolCallID: "c1", ToolName: "web", Input: `"find magpie"`},
		{Type: provider.StreamToolCall, ToolCallID: "c2", ToolName: "Read", Input: `{"path":"a"}`},
		{Type: provider.StreamFinish, FinishReason: &provider.FinishReason{Unified: provider.FinishToolCalls}},
	}
	got := collect(hostedToolStream(fromSlice(parts), map[string]bool{"Read": true}, nil))
	if s := summary(got); !slices.Equal(s, []string{"tool-call:web+pe+dyn", "tool-call:Read", "tool-result:web+dyn", "finish:tool-calls"}) {
		t.Fatalf("got %v", s)
	}
	if got[0].Input != `{"input":"find magpie"}` {
		t.Fatalf("input %s", got[0].Input)
	}
	// A string literal holding an object is unwrapped to it.
	if u := unwrapFreeformInput(`"{\"a\":1}"`); u != `{"a":1}` {
		t.Fatalf("unwrap %s", u)
	}
}

func TestHostedToolStreamMisspelledAndHeld(t *testing.T) {
	// An undeclared JSON-object call (a misspelled name) is left to the SDK;
	// its held input chunks are released unflagged before it.
	parts := []provider.StreamPart{
		{Type: provider.StreamToolInputStart, ID: "c1", ToolName: "Raed"},
		{Type: provider.StreamToolInputDelta, ID: "c1", Delta: "{}"},
		{Type: provider.StreamToolCall, ToolCallID: "c1", ToolName: "Raed", Input: "{}"},
		{Type: provider.StreamToolInputStart, ID: "c2", ToolName: "Other"},
		{Type: provider.StreamFinish, FinishReason: &provider.FinishReason{Unified: provider.FinishToolCalls}},
	}
	got := collect(hostedToolStream(fromSlice(parts), map[string]bool{"Read": true}, nil))
	if s := summary(got); !slices.Equal(s, []string{"tool-input-start:Raed", "tool-input-delta", "tool-call:Raed", "tool-input-start:Other", "finish:tool-calls"}) {
		t.Fatalf("got %v", s)
	}
}

func TestHostedToolStreamResultAndFlush(t *testing.T) {
	persist := func(string, string) string { return "http://cache/x.png" }
	// A flagged hosted call + image result: dynamic passthrough and rewrite.
	pe := true
	parts := []provider.StreamPart{
		{Type: provider.StreamToolCall, ToolCallID: "ig", ToolName: "image_generation", Input: "{}", ProviderExecuted: &pe},
		{Type: provider.StreamToolResult, ToolCallID: "ig", ToolName: "image_generation", Result: map[string]any{"result": pngBase64}},
		// An unanswered server call with no finish: closed at flush.
		{Type: provider.StreamToolCall, ToolCallID: "xs", ToolName: "x_search", Input: "{}"},
	}
	got := collect(hostedToolStream(fromSlice(parts), map[string]bool{}, persist))
	if s := summary(got); !slices.Equal(s, []string{"tool-call:image_generation+pe+dyn", "tool-result:image_generation+dyn", "tool-call:x_search+pe+dyn", "tool-result:x_search+dyn"}) {
		t.Fatalf("got %v", s)
	}
	if r := mustJSON(t, got[1].Result); !strings.Contains(r, `"image_url":"http://cache/x.png"`) || strings.Contains(r, "iVBOR") {
		t.Fatalf("result %s", r)
	}
	// Declared tool call untouched.
	got = collect(hostedToolStream(fromSlice([]provider.StreamPart{{Type: provider.StreamToolCall, ToolCallID: "c1", ToolName: "Read", Input: "{}", ProviderExecuted: &pe}}), map[string]bool{"Read": true}, nil))
	if s := summary(got); !slices.Equal(s, []string{"tool-call:Read+pe"}) {
		t.Fatalf("got %v", s)
	}
}
