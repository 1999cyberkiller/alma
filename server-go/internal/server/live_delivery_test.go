package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/proxy"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/toolapproval"
	"github.com/yetone/alma/server-go/internal/turns"
)

func liveTestWav(ms int) []byte {
	const rate = 8000
	n := rate * ms / 1000
	var data bytes.Buffer
	for i := range n {
		amp := 0.1 + 0.8*float64(i)/float64(n)
		_ = binary.Write(&data, binary.LittleEndian, int16(amp*30000*math.Sin(2*math.Pi*440*float64(i)/rate)))
	}
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+data.Len()))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16)} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(data.Len()))
	b.Write(data.Bytes())
	return b.Bytes()
}

type liveBroadcast struct {
	typ  string
	data string
}

type liveRecThreads struct {
	mu   sync.Mutex
	sent []liveBroadcast
}

func (r *liveRecThreads) Broadcast(_ context.Context, typ string, data any, _ []string) error {
	var b []byte
	switch d := data.(type) {
	case json.RawMessage:
		b = d
	case []byte:
		b = d
	default:
		b = jsonx.Marshal(d)
	}
	r.mu.Lock()
	r.sent = append(r.sent, liveBroadcast{typ, string(b)})
	r.mu.Unlock()
	return nil
}

func (r *liveRecThreads) Fence(context.Context) error { return nil }

func (r *liveRecThreads) snapshot() []liveBroadcast {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]liveBroadcast(nil), r.sent...)
}

// TestLiveVoiceAndDocumentSurviveNodeLessGoTurn exercises the full end-to-end
// flow: a real Node-less Go turn streams a Bash tool call that delivers both a
// WAV voice note and a Markdown document via HTTP while generating (and also
// checks that a deferred TTS request carries X-Alma-Go-Live-Message-Id),
// continues streaming assistant text, and completes through finalizeGo +
// localTurnFinish. Both deliveries must succeed (200) AND survive streamRowGo
// + finalizeGo in SQLite and in the final message_updated broadcast.
func TestLiveVoiceAndDocumentSurviveNodeLessGoTurn(t *testing.T) {
	t.Setenv("ALMA_NODE_GEN_LOCAL_BRIDGE", "")
	t.Setenv("ALMA_NODE_GEN_LOCAL_FINISH", "")
	t.Setenv("ALMA_NODE_GEN_LOCAL_ROW", "")
	t.Setenv("ALMA_NODE_TURN_ROW", "")
	t.Setenv("ALMA_NODE_TURN_FINALIZE", "")

	db := routetest.DB(t, `
		CREATE TABLE providers (id TEXT PRIMARY KEY, name TEXT, type TEXT, models TEXT, available_models TEXT, api_key TEXT, base_url TEXT, api_version TEXT, is_response_api INTEGER, use_max_completion_tokens INTEGER, custom_headers TEXT, image_generation_mode TEXT, api_format TEXT, acp_command TEXT, acp_args TEXT, acp_mcp_server_ids TEXT, acp_auth_method_id TEXT, acp_api_provider_id TEXT, acp_model_mapping TEXT, acp_env TEXT, copilot_account_id TEXT, icon TEXT, key_routes TEXT, enabled INTEGER, created_at TEXT, updated_at TEXT);
		CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT, is_generating INTEGER DEFAULT 0, metadata TEXT, created_at TEXT, updated_at TEXT);
		CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT, parent_id TEXT, slot_id TEXT, depth INTEGER DEFAULT 0, parent_tool_call_id TEXT, message TEXT, timestamp TEXT, metadata TEXT, created_at TEXT, updated_at TEXT);
		CREATE TABLE gallery_images (id TEXT PRIMARY KEY, message_id TEXT, thread_id TEXT, file_path TEXT, media_type TEXT, width INTEGER, height INTEGER, created_at TEXT);
		CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL, created_at TEXT, updated_at TEXT);
		CREATE TABLE agent_traces (id TEXT PRIMARY KEY, message_id TEXT, thread_id TEXT, provider_id TEXT, model_id TEXT, status TEXT, fallback_reason TEXT, fallback_source TEXT, started_at TEXT, ended_at TEXT, steps_json TEXT, created_at TEXT, updated_at TEXT);
	`)
	const ts = "2026-12-15T00:00:00.000Z"
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title, is_generating, metadata, created_at, updated_at) VALUES ('th1', 'Voice test', 1, '{"activePath":["th1--u1"],"_activePathRebuilt":true}', ?, ?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, parent_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES ('th1--u1', 'th1', NULL, 'th1--u1', 0, '{"id":"u1","role":"user","parts":[{"type":"text","text":"send voice and md"}]}', ?, '{}', ?, ?)`, ts, ts, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO app_settings (id, settings_data, created_at, updated_at) VALUES ('default', '{"security":{"autoApproveToolRequests":true}}', ?, ?)`, ts, ts); err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	workDir := t.TempDir()
	wavPath := filepath.Join(workDir, "voice.wav")
	mdPath := filepath.Join(workDir, "notes.md")
	if err := os.WriteFile(wavPath, liveTestWav(400), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mdPath, []byte("# Report\nHello from Go turn.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var reg genreg.Registry
	gid := reg.Reserve("th1", "claim-1")
	reg.Create("th1", gid)
	if !reg.GoOwnGen("th1", "turn-1", gid) || !reg.MarkLocal("th1", "turn-1") {
		t.Fatal("failed to register local turn")
	}

	rec := &liveRecThreads{}
	runner := turns.New(nil, func() *sql.DB { return db }, rec)
	runner.DataDir = dataDir
	runner.Approvals = &toolapproval.Dispatcher{DB: func() *sql.DB { return db }}
	runner.GenEntry = func(threadID string) (string, string, bool) {
		e, ok := reg.Get(threadID)
		return e.Owner, e.TurnID, ok
	}
	runner.EndGen = func(threadID, turnID string) bool {
		_, ok := reg.EndGoTurn(threadID, turnID)
		return ok
	}
	runner.FinishFacts = func(context.Context, *nodebridge.TurnPrepareResponse) *turns.FinishFacts {
		return &turns.FinishFacts{Window: 128000}
	}

	ths := &threadshttp.Service{
		DB:           func() *sql.DB { return db },
		DataDir:      dataDir,
		PublicPort:   24001,
		Busy:         reg.Busy,
		LocalGen:     reg.Local,
		NodeLessTurn: runner.NodeLessTurn,
		AwaitLiveRow: runner.AwaitLiveRow,
		Reindex:      func(context.Context, *sql.DB, string) (bool, error) { return true, nil },
		ThreadSync: func(ctx context.Context, typ string, data any) error {
			return rec.Broadcast(ctx, typ, data, nil)
		},
	}
	runner.TurnRows = ths
	runner.BroadcastRow = ths.TurnAssistantForBroadcast

	// Fake Node backend for deferred calls (e.g. send-voice with `text` TTS).
	var nodeTTSMu sync.Mutex
	var nodeTTSHeaders http.Header
	fakeNode := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nodeTTSMu.Lock()
		nodeTTSHeaders = r.Header.Clone()
		nodeTTSMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"messageId":"th1--a1","injected":true}`))
	}))
	defer fakeNode.Close()

	srv := &Server{Secret: "live-test-secret", turns: runner}
	p := proxy.New(func() string { return strings.TrimPrefix(fakeNode.URL, "http://") }, nil)
	p.ExtraHeaders = srv.proxyLiveDeliveryHeaders

	httpReg := router.New("")
	threadshttp.Register(httpReg, ths)

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rt := httpReg.Lookup(r)
		if rt == nil {
			http.NotFound(w, r)
			return
		}
		var body []byte
		if rt.WantBody {
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(r.Body)
			body = buf.Bytes()
		}
		if err := rt.Handler(w, r, body, false); err != nil {
			r.Body = io.NopCloser(bytes.NewReader(body))
			p.ServeHTTP(w, r)
		}
	}))
	defer apiSrv.Close()

	// Mock OpenAI-compatible SSE server:
	//   Step 1: emits a Bash tool call that invokes send-voice (WAV), send-document (MD),
	//           and send-voice (text TTS, deferred to Node) using $ALMA_MESSAGE_ID.
	//   Step 2: streams final assistant text so streamRowGo + finalizeGo run after the mid-turn writes.
	bashCmd := fmt.Sprintf(
		`set -eu
v=$(curl -sS -w "\n%%{http_code}" -X POST "%s/api/threads/$ALMA_THREAD_ID/send-voice" -H "Content-Type: application/json" -d "{\"filePath\":\"%s\",\"messageId\":\"$ALMA_MESSAGE_ID\"}")
echo "VOICE:$v"
f=$(curl -sS -w "\n%%{http_code}" -X POST "%s/api/threads/$ALMA_THREAD_ID/send-document" -H "Content-Type: application/json" -d "{\"filePath\":\"%s\",\"caption\":\"markdown notes\",\"messageId\":\"$ALMA_MESSAGE_ID\"}")
echo "DOC:$f"
tts=$(curl -sS -w "\n%%{http_code}" -X POST "%s/api/threads/$ALMA_THREAD_ID/send-voice" -H "Content-Type: application/json" -H "X-Alma-Go-Live-Message-Id: forged" -d "{\"text\":\"hello from tts\",\"messageId\":\"$ALMA_MESSAGE_ID\"}")
echo "TTS:$tts"`,
		apiSrv.URL, wavPath, apiSrv.URL, mdPath, apiSrv.URL,
	)
	argsJSON, _ := json.Marshal(map[string]string{"command": bashCmd, "description": "deliver voice and file"})

	var reqCount int
	var reqMu sync.Mutex
	llmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqMu.Lock()
		reqCount++
		step := reqCount
		reqMu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		emit := func(payload string) {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
			if fl != nil {
				fl.Flush()
			}
		}
		if step == 1 {
			tc, _ := json.Marshal(map[string]any{
				"choices": []any{map[string]any{
					"index": 0,
					"delta": map[string]any{
						"role": "assistant",
						"tool_calls": []any{map[string]any{
							"index": 0,
							"id":    "call_deliver_1",
							"type":  "function",
							"function": map[string]any{
								"name":      "Bash",
								"arguments": string(argsJSON),
							},
						}},
					},
				}},
			})
			emit(string(tc))
			emit(`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
			emit(`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`)
			emit("[DONE]")
			return
		}
		emit(`{"choices":[{"index":0,"delta":{"role":"assistant","content":"Voice and markdown delivered!"},"finish_reason":null}]}`)
		emit(`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		emit(`{"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":8,"total_tokens":28}}`)
		emit("[DONE]")
	}))
	defer llmSrv.Close()

	if _, err := db.Exec(`INSERT INTO providers (id, name, type, models, available_models, api_key, base_url, is_response_api, enabled, created_at, updated_at)
		VALUES ('p1', 'TestOpenAI', 'deepseek', '["m1"]', '["m1"]', 'test-key', ?, 0, 1, ?, ?)`, llmSrv.URL, ts, ts); err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	runner.OnEnd = func(threadID, turnID string) {
		if threadID == "th1" && turnID == "turn-1" {
			close(done)
		}
	}

	zero := 0.0
	fFalse := false
	nowMs := float64(time.Now().UnixMilli())
	prep := nodebridge.TurnPrepareResponse{
		Kind:             nodebridge.TurnKindGo,
		TurnID:           "turn-1",
		ThreadID:         "th1",
		ProviderID:       "p1",
		ModelID:          "m1",
		Provider:         &nodebridge.TurnProvider{ID: "p1", Name: "TestOpenAI", Type: "deepseek", BaseURL: llmSrv.URL, IsResponseAPI: &fFalse, Enabled: true},
		MessageStorageID: "th1--a1",
		UIMessageID:      "a1",
		NodeLess:         true,
		TouchPush:        true,
		TraceByGo:        true,
		TurnStartedAtMs:  nowMs,
		InsertOptions:    json.RawMessage(`{"parentId":"th1--u1","slotId":null,"depth":1,"appendToActivePath":true}`),
		FinalizeWindow:   &nodebridge.TurnFinalizeResponse{PerfOffsetMs: &zero, GenerationRequestedAt: &zero},
		ModelMessages:    json.RawMessage(`[{"role":"user","content":[{"type":"text","text":"send voice and md"}]}]`),
		Tools: []nodebridge.TurnTool{{
			Name:    "Bash",
			Builtin: "Bash",
			Native:  &nodebridge.TurnNativeTool{Kind: "Bash"},
		}},
		NativeTools: &nodebridge.TurnNativeTools{
			Root:          workDir,
			TurnMCPDirect: nodebridge.TurnMCPDirect{TimeoutMs: 30000, LongTimeoutMs: 30000, MaxTimeoutMs: 30000},
			BashGate:      &nodebridge.TurnNativeAskUser{},
			Bash: &nodebridge.TurnNativeBash{
				Shell:      "/bin/sh",
				ShellArgs:  []string{"-c"},
				Env:        map[string]string{"PATH": os.Getenv("PATH")},
				ScratchDir: workDir,
			},
		},
	}

	runner.RunPrepared(&prep)
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("Node-less Go turn did not finish in time")
	}

	// Verify final SQLite row preserved voice, endResources, streamed text, AND finalized metadata.
	var msgText, metaText string
	if err := db.QueryRow(`SELECT message, metadata FROM chat_messages WHERE id = 'th1--a1'`).Scan(&msgText, &metaText); err != nil {
		t.Fatalf("read finalized assistant row: %v", err)
	}
	if !strings.Contains(msgText, `VOICE:{\"ok\":true,\"messageId\":\"th1--a1\",\"injected\":true}\n200`) {
		t.Fatalf("send-voice did not return 200 injected: %s", msgText)
	}
	if !strings.Contains(msgText, `DOC:{\"ok\":true,\"messageId\":\"th1--a1\",\"injected\":true}\n200`) {
		t.Fatalf("send-document did not return 200 injected: %s", msgText)
	}
	if !strings.Contains(msgText, `TTS:{\"ok\":true,\"messageId\":\"th1--a1\",\"injected\":true}\n200`) {
		t.Fatalf("deferred TTS send-voice did not return 200 injected: %s", msgText)
	}

	// Verify deferred TTS call received Go's trusted live message id (replacing forged copy).
	nodeTTSMu.Lock()
	gotTTSHeaders := nodeTTSHeaders
	nodeTTSMu.Unlock()
	if gotTTSHeaders == nil || gotTTSHeaders.Get(nodebridge.SecretHeader) != "live-test-secret" || gotTTSHeaders.Get(proxy.LiveMessageHeader) != "th1--a1" {
		t.Fatalf("deferred TTS proxy headers = %v, want secret + th1--a1", gotTTSHeaders)
	}
	if !strings.Contains(msgText, "Voice and markdown delivered!") {
		t.Fatalf("final message missing follow-up text: %s", msgText)
	}
	if !strings.Contains(msgText, `\"injected\":true`) || strings.Contains(msgText, `\n409`) {
		t.Fatalf("bash tool output unexpected: %s", msgText)
	}
	mv, err := jsonx.Parse([]byte(metaText))
	if err != nil {
		t.Fatalf("parse metadata %s: %v", metaText, err)
	}
	meta, _ := jsonx.AsObject(mv)
	voiceObj, ok := jsonx.AsObject(meta.Val("voice"))
	if !ok || !strings.HasPrefix(voiceObj.Val("url").(string), "/api/gallery/cache/attachment-") {
		t.Fatalf("final metadata lost voice: %s", metaText)
	}
	resArr, ok := meta.Val("endResources").([]any)
	if !ok || len(resArr) != 1 {
		t.Fatalf("final metadata lost endResources: %s", metaText)
	}
	resObj, _ := jsonx.AsObject(resArr[0])
	if resObj.Val("path") != mdPath || resObj.Val("title") != "notes.md" || resObj.Val("description") != "markdown notes" {
		t.Fatalf("unexpected endResource: %s", metaText)
	}
	if meta.Val("turnEndReason") != "stop" || !meta.Has("usage") {
		t.Fatalf("finalize metadata missing usage/turnEndReason: %s", metaText)
	}

	// Verify the final message_updated broadcast (consumed by desktop & mobile) carries voice + endResources.
	events := rec.snapshot()
	var lastUpdated string
	for _, ev := range events {
		if ev.typ == "message_updated" && strings.Contains(ev.data, `"th1--a1"`) {
			lastUpdated = ev.data
		}
	}
	if lastUpdated == "" {
		t.Fatalf("no message_updated broadcast for th1--a1 (events: %d)", len(events))
	}
	if !strings.Contains(lastUpdated, `"voice"`) || !strings.Contains(lastUpdated, `"endResources"`) {
		t.Fatalf("final message_updated missing voice/endResources: %s", lastUpdated)
	}
}

func TestProxyLiveDeliveryThreadAndHeaders(t *testing.T) {
	for _, c := range []struct {
		method, path, want string
	}{
		{http.MethodPost, "/api/threads/t1/send-voice", "t1"},
		{http.MethodPost, "/api/threads/t1/send-voice/", "t1"},
		{http.MethodPost, "/api/threads/a%2Fb/send-document", "a/b"},
		{http.MethodPost, "/API/Threads/T2/SEND-DOCUMENT", "T2"},
		{http.MethodGet, "/api/threads/t1/send-voice", ""},
		{http.MethodPost, "/api/threads/t1/send-photo", ""},
		{http.MethodPost, "/api/threads/t1/extra/send-voice", ""},
	} {
		req := httptest.NewRequest(c.method, "http://localhost"+c.path, nil)
		if got := proxyLiveDeliveryThread(req); got != c.want {
			t.Errorf("%s %s = %q, want %q", c.method, c.path, got, c.want)
		}
	}

	var gotHeaders http.Header
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeaders = r.Header.Clone()
		w.WriteHeader(200)
	}))
	defer node.Close()

	p := proxy.New(func() string { return strings.TrimPrefix(node.URL, "http://") }, nil)
	s := &Server{Secret: "bridge-sec", turns: turns.New(nil, nil, nil)}
	p.ExtraHeaders = s.proxyLiveDeliveryHeaders

	// No active Node-less turn: forged headers are stripped and nothing is injected.
	req := httptest.NewRequest(http.MethodPost, "/api/threads/th1/send-voice", nil)
	req.Header.Set(nodebridge.SecretHeader, "forged-secret")
	req.Header.Set(proxy.LiveMessageHeader, "forged-live-id")
	p.ServeHTTP(httptest.NewRecorder(), req)
	if gotHeaders.Get(nodebridge.SecretHeader) != "" || gotHeaders.Get(proxy.LiveMessageHeader) != "" {
		t.Fatalf("forged headers leaked: %v", gotHeaders)
	}
}
