package ai

import (
	"context"
	"iter"
	"regexp"
	"testing"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/provider"
)

type deferMockModel struct{}

func (deferMockModel) Provider() string                                          { return "mock" }
func (deferMockModel) ModelID() string                                           { return "m1" }
func (deferMockModel) SupportedURLs(context.Context) map[string][]*regexp.Regexp { return nil }
func (deferMockModel) DoGenerate(context.Context, provider.CallOptions) (*provider.GenerateResult, error) {
	panic("unused")
}
func (deferMockModel) DoStream(context.Context, provider.CallOptions) (*provider.StreamResult, error) {
	seq := iter.Seq[provider.StreamPart](func(yield func(provider.StreamPart) bool) {
		for _, p := range []provider.StreamPart{
			{Type: provider.StreamStreamStart, Warnings: []provider.Warning{}},
			{Type: provider.StreamTextStart, ID: "t1"},
			{Type: provider.StreamTextDelta, ID: "t1", Delta: "checking now"},
			{Type: provider.StreamTextEnd, ID: "t1"},
			{Type: provider.StreamToolCall, ToolCallID: "call_1", ToolName: "Bash", Input: `{"command":"astra-app lead wait"}`},
			{Type: provider.StreamToolCall, ToolCallID: "call_2", ToolName: "AttemptCompletion", Input: `{"result":"done"}`},
			{Type: provider.StreamFinish, FinishReason: &provider.FinishReason{Unified: "tool-calls"}},
		} {
			if !yield(p) {
				return
			}
		}
	})
	return &provider.StreamResult{Stream: seq}, nil
}

func TestStreamTextDeferToolCalls(t *testing.T) {
	bashExecuted := false
	completionExecuted := false
	ts := &ToolSet{Tools: map[string]*Tool{}}
	ts.Add("Bash", &Tool{
		InputSchema: JSONSchema(jsjson.Obj("type", "object")),
		Execute: func(any, ToolExecutionOptions) (any, error) {
			bashExecuted = true
			return "ran", nil
		},
	})
	ts.Add("AttemptCompletion", &Tool{
		InputSchema: JSONSchema(jsjson.Obj("type", "object")),
		Execute: func(any, ToolExecutionOptions) (any, error) {
			completionExecuted = true
			return "completed", nil
		},
	})
	const skipMsg = "skipped because user steered"
	res := StreamText(context.Background(), StreamTextOptions{
		Model: deferMockModel{},
		PromptOptions: PromptOptions{
			Messages: []ModelMessage{{Role: "user", Parts: []ModelPart{{Type: "text", Text: "wait"}}}},
		},
		Tools: ts,
		DeferToolCalls: func(toolName string) (bool, any) {
			return toolName != "AttemptCompletion", skipMsg
		},
		StopWhen: []StopCondition{func([]*StepResult) bool { return true }},
	})
	results := map[string]StreamPart{}
	for p := range res.Stream() {
		if p.Type == "tool-result" {
			results[p.ToolCallID] = p
		}
	}
	if bashExecuted {
		t.Fatal("deferred Bash Execute was called")
	}
	if !completionExecuted {
		t.Fatal("exempt AttemptCompletion Execute was not called")
	}
	if r := results["call_1"]; r.Output != skipMsg {
		t.Fatalf("got synthetic tool-result for call_1 = %+v, want output %q", r, skipMsg)
	}
	if r := results["call_2"]; r.Output != "completed" {
		t.Fatalf("got tool-result for call_2 = %+v, want output completed", r)
	}
	end := res.End()
	if len(end.ResponseMessages) != 2 {
		t.Fatalf("ResponseMessages len = %d, want 2 (assistant tool-calls + tool results): %+v", len(end.ResponseMessages), end.ResponseMessages)
	}
	if end.ResponseMessages[0].Role != "assistant" || end.ResponseMessages[1].Role != "tool" {
		t.Fatalf("roles = %q, %q", end.ResponseMessages[0].Role, end.ResponseMessages[1].Role)
	}
	if len(end.ResponseMessages[1].Parts) != 2 {
		t.Fatalf("tool result parts = %+v, want 2", end.ResponseMessages[1].Parts)
	}
}
