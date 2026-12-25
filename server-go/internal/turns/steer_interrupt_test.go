package turns

import (
	"context"
	"encoding/json"
	"iter"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// TestRunDeferToolCallOnPendingSteer verifies scenario ①: when a steering
// message is already queued as the model finishes streaming a tool call
// (e.g. `astra-app lead wait`), the tool is NOT executed — instead a balanced
// synthetic tool-result is emitted, the steer is folded immediately into the
// next bubble, and MarkSteeringState marks it "delivered".
func TestRunDeferToolCallOnPendingSteer(t *testing.T) {
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(
			chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"call_lead","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"astra-app lead wait\"}"}}]}`, ""),
			chunk(`{}`, "tool_calls"),
		),
		sse(
			chunk(`{"role":"assistant","content":"got your steer, skipping wait"}`, ""),
			chunk(`{}`, "stop"),
		),
	}}
	b, th := newFakeBridge(), &fakeThreads{}
	b.pending = 1
	b.steers = `[{"role":"user","content":"change direction now"}]`
	var markedMu sync.Mutex
	var markedState string
	var markedIDs []string
	b.steerQueue = func(threadID string) []string {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.pending > 0 {
			return []string{"user-steer-1"}
		}
		return nil
	}
	b.setup = func(r *Runner) {
		r.MarkSteeringState = func(_ context.Context, _ string, ids []string, state string) []string {
			markedMu.Lock()
			markedState = state
			markedIDs = append([]string{}, ids...)
			markedMu.Unlock()
			return ids
		}
	}
	_, fin := startTurn(t, l, b, th, func(p map[string]any) {
		p["tools"] = []any{map[string]any{
			"name":        "Bash",
			"description": "run bash",
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"command": map[string]any{"type": "string"}}},
		}}
	})
	if fin.Error != nil || fin.Outcome == nil {
		t.Fatalf("finish = %+v", fin)
	}
	b.mu.Lock()
	toolCalls := len(b.tools)
	b.mu.Unlock()
	if toolCalls != 0 {
		t.Fatalf("expected deferred Bash tool not to execute, got %d TurnTool calls", toolCalls)
	}
	if len(l.bodies) != 2 {
		t.Fatalf("expected 2 LLM requests, got %d", len(l.bodies))
	}
	if !strings.Contains(l.bodies[1], "change direction now") || !strings.Contains(l.bodies[1], "Tool execution was skipped") {
		t.Fatalf("second request missing steer or deferred tool-result: %s", l.bodies[1])
	}
	markedMu.Lock()
	gotState, gotIDs := markedState, markedIDs
	markedMu.Unlock()
	if gotState != "delivered" || len(gotIDs) != 1 || gotIDs[0] != "user-steer-1" {
		t.Fatalf("MarkSteeringState = (%q, %v), want (delivered, [user-steer-1])", gotState, gotIDs)
	}
}

type cancellableACP struct {
	mu           sync.Mutex
	prompts      []provider.Prompt
	cancelCh     chan struct{}
	cancelCalls  atomic.Int32
	emptyFirst   bool
	emitToolCall bool
}

type cancellableACPModel struct{ h *cancellableACP }

func (m cancellableACPModel) Provider() string                                          { return "acp" }
func (m cancellableACPModel) ModelID() string                                           { return "default" }
func (m cancellableACPModel) SupportedURLs(context.Context) map[string][]*regexp.Regexp { return nil }
func (m cancellableACPModel) DoGenerate(context.Context, provider.CallOptions) (*provider.GenerateResult, error) {
	panic("unused")
}
func (m cancellableACPModel) DoStream(_ context.Context, o provider.CallOptions) (*provider.StreamResult, error) {
	h := m.h
	h.mu.Lock()
	idx := len(h.prompts)
	h.prompts = append(h.prompts, o.Prompt)
	h.mu.Unlock()
	seq := iter.Seq[provider.StreamPart](func(yield func(provider.StreamPart) bool) {
		if idx == 0 {
			if !yield(provider.StreamPart{Type: provider.StreamStreamStart}) {
				return
			}
			if h.emitToolCall {
				if !yield(provider.StreamPart{
					Type:             provider.StreamToolCall,
					ToolCallID:       "tc_long",
					ToolName:         "acp_provider_agent_dynamic_tool",
					Input:            `{"toolCallId":"tc_long","toolName":"review","args":{}}`,
					ProviderExecuted: provider.Bool(true),
				}) {
					return
				}
			}
			// Block until CancelForSteer interrupts the long ACP prompt.
			<-h.cancelCh
			if h.emptyFirst {
				_ = yield(provider.StreamPart{Type: provider.StreamError, Error: context.Canceled})
				return
			}
			_ = yield(provider.StreamPart{Type: provider.StreamFinish, FinishReason: &provider.FinishReason{Unified: "other", Raw: "cancelled"}})
			return
		}
		for _, p := range []provider.StreamPart{
			{Type: provider.StreamStreamStart},
			{Type: provider.StreamTextStart, ID: "t2"},
			{Type: provider.StreamTextDelta, ID: "t2", Delta: "paused as requested"},
			{Type: provider.StreamTextEnd, ID: "t2"},
			{Type: provider.StreamFinish, FinishReason: &provider.FinishReason{Unified: "stop"}},
		} {
			if !yield(p) {
				return
			}
		}
	})
	return &provider.StreamResult{Stream: seq}, nil
}

func (h *cancellableACP) Model(context.Context, *nodebridge.TurnPrepareResponse, *ai.ToolSet) (provider.LanguageModel, error) {
	return cancellableACPModel{h}, nil
}
func (h *cancellableACP) StreamDeps(onError func(error)) acpsession.StreamDeps {
	return acpsession.StreamDeps{OnError: onError, Log: func(string, ...any) {}}
}
func (h *cancellableACP) Denied(string, string) bool    { return false }
func (h *cancellableACP) TakeDenial(string) bool        { return false }
func (h *cancellableACP) ClearDenial(string)            {}
func (h *cancellableACP) EndCompaction(string)          {}
func (h *cancellableACP) SetTimerReset(string, func())  {}
func (h *cancellableACP) CancelForSteer(_ string) bool {
	if h.cancelCalls.Add(1) == 1 {
		close(h.cancelCh)
		return true
	}
	return false
}

// TestACPMidPromptSoftCancelForSteer verifies scenario ②: a mid-turn steer
// triggers soft session/cancel on an in-flight ACP prompt instead of waiting
// for the entire prompt to finish, both when tool parts were already emitted
// and when the cancel happens before any snapshot (emptyFirst).
func TestACPMidPromptSoftCancelForSteer(t *testing.T) {
	oldPoll := acpSteerPoll
	acpSteerPoll = 15 * time.Millisecond
	defer func() { acpSteerPoll = oldPoll }()

	for _, tc := range []struct {
		name         string
		emptyFirst   bool
		emitToolCall bool
	}{
		{name: "mid-tool-cancelled", emptyFirst: false, emitToolCall: true},
		{name: "before-first-snapshot-error", emptyFirst: true, emitToolCall: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &cancellableACP{
				cancelCh:     make(chan struct{}),
				emptyFirst:   tc.emptyFirst,
				emitToolCall: tc.emitToolCall,
			}
			b := &acpFakeBridge{fakeBridge: newFakeBridge()}
			b.steers = `[{"role":"user","content":"pause the review"}]`
			var queued atomic.Bool
			var markedState string
			var markedMu sync.Mutex

			th := &fakeThreads{}
			r := &Runner{Bridge: b, Threads: th}
			r.DB = func() *sqlDB { return nil }
			r.Model = func(*nodebridge.TurnPrepareResponse, providerutils.FetchFunc) (provider.LanguageModel, error) {
				t.Fatal("unexpected non-ACP model")
				return nil, nil
			}
			r.ACP = func() ACPHost { return h }
			r.SteerQueue = func(string) []string {
				b.mu.Lock()
				pending := b.pending
				b.mu.Unlock()
				if queued.Load() && pending > 0 {
					return []string{"user-steer-acp-1"}
				}
				return nil
			}
			r.MarkSteeringState = func(_ context.Context, _ string, ids []string, state string) []string {
				markedMu.Lock()
				markedState = state
				markedMu.Unlock()
				return ids
			}
			b.mu.Lock()
			b.runner = r
			b.mu.Unlock()

			// Queue the steer shortly after the ACP prompt starts blocking.
			go func() {
				time.Sleep(40 * time.Millisecond)
				b.mu.Lock()
				b.pending = 1
				b.mu.Unlock()
				queued.Store(true)
			}()

			p := map[string]any{
				"kind": "go", "turnId": "turn-acp-steer", "threadId": "t1", "messageStorageId": "t1--ui1", "uiMessageId": "ui1",
				"providerId": "acp-1", "modelId": "default", "systemPrompt": "sys",
				"modelMessages":   []any{map[string]any{"role": "user", "content": "run long review"}},
				"streamTimeoutMs": 5000, "toolTimeoutMs": 5000,
				"acp": map[string]any{"config": map[string]any{"command": "fake", "cwd": "/w"}, "source": "chat"},
			}
			raw, _ := json.Marshal(p)
			start := time.Now()
			r.Run(raw)
			var fin nodebridge.TurnFinishRequest
			select {
			case fin = <-b.finish:
			case <-time.After(5 * time.Second):
				t.Fatal("ACP turn did not finish after steer soft-cancel")
			}
			if fin.Error != nil || fin.Outcome == nil {
				t.Fatalf("finish = %+v", fin)
			}
			if elapsed := time.Since(start); elapsed > 3*time.Second {
				t.Fatalf("took %v, expected prompt soft-cancel", elapsed)
			}
			if h.cancelCalls.Load() != 1 {
				t.Fatalf("CancelForSteer calls = %d, want 1", h.cancelCalls.Load())
			}
			h.mu.Lock()
			prompts := len(h.prompts)
			last := ""
			if prompts > 0 {
				last = lastUserText(h.prompts[prompts-1])
			}
			h.mu.Unlock()
			if prompts != 2 || last != "pause the review" {
				t.Fatalf("prompts = %d, last user = %q", prompts, last)
			}
			markedMu.Lock()
			st := markedState
			markedMu.Unlock()
			if st != "delivered" {
				t.Fatalf("MarkSteeringState = %q, want delivered", st)
			}
		})
	}
}
