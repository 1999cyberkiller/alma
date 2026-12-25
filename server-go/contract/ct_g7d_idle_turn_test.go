//go:build contract

package contract

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// G7 (d) step 7, the idle driver: on a fresh lazy server with Go's hub
// (ALMA_GO_TURN_BEGIN=1) and ALMA_GO_IDLE_TURN=1, a plain send on a thread
// with a local workspace runs as a Node-less turn — entered, prepared,
// composed and streamed in Go — and Node never starts. Two turns in a row,
// the second a voice reply to the first, with it in its history; then a new chat with no
// workspace, whose session workspace Go provisions; between them two
// turns steered mid-stream, folded in Go. Run alone, on a fresh server:
//
//	ALMA_GO_LAZY_NODE=1 ALMA_CT_LAZY_FRESH=1 ALMA_GO_TURN_BEGIN=1 ALMA_GO_IDLE_TURN=1 CT_RUN='^TestCtG7dIdleTurn$' sh server-go/scripts/contract.sh go
func TestCtG7dIdleTurn(t *testing.T) {
	logPath := os.Getenv("ALMA_CT_SERVER_LOG")
	if os.Getenv("ALMA_CT_SERVER") != "go" || os.Getenv("ALMA_GO_LAZY_NODE") != "1" || os.Getenv("ALMA_CT_LAZY_FRESH") != "1" ||
		os.Getenv("ALMA_GO_TURN_BEGIN") == "0" || os.Getenv("ALMA_GO_IDLE_TURN") == "0" || logPath == "" {
		t.Skip("idle turn: go mode, fresh lazy server, ALMA_GO_TURN_BEGIN=1 ALMA_GO_IDLE_TURN=1 only")
	}
	g21NoNode(t, logPath, "boot")
	c := newClient(t)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")
	ws := ctWorkspace(t, c, t.TempDir())
	th := ctThread(t, c, map[string]any{"model": model, "workspaceId": ws["id"]})
	tid := str(th["id"])

	sock := wsDial(t, "/ws/threads")
	sock.waitFor(0, 10*time.Second, "generating_snapshot", isType("generating_snapshot"))
	var firstReply any // turn 1's assistant row, which turn 2 replies to
	for i, tc := range []struct{ tag, reply string }{
		{"ct-g7d-idle one", "First turn without Node"},
		{"ct-g7d-idle two", "Second turn, history in Go"},
	} {
		llm.On(mockllm.MatchUserText(tc.tag), mockllm.Reply{Text: tc.reply, ChunkSize: 7, Usage: &mockllm.Usage{Input: 30, Output: 5}})
		mark := sock.mark()
		data := map[string]any{
			"threadId": tid, "model": model, "enabledMCPServerIds": []string{},
			"userMessage": map[string]any{"role": "user", "parts": []any{map[string]any{"type": "text", "text": tc.tag}}},
		}
		if i == 1 { // what the desktop and iOS composers send
			data["userMessageMetadata"] = map[string]any{"sentAtTimeZone": "Asia/Shanghai", "optimisticId": "optimistic-ct-g7d",
				"replyTo":             map[string]any{"messageId": firstReply, "threadId": tid, "role": "assistant", "excerpt": "First turn without Node"},
				"voice":               map[string]any{"url": "http://localhost:24001/api/gallery/cache/ct-g7d.m4a", "mediaType": "audio/mp4", "durationMs": 1500.4, "waveform": []any{0.2, 0.9}},
				"slashSelectedSkills": []any{map[string]any{"id": "ct-skill", "name": "ct"}}}
		}
		sock.send(map[string]any{"type": "generate_response", "data": data})
		evs := turnEvents(t, sock, mark, tid)
		done := indexOf(evs, 0, isType("generation_completed"))
		if done < 0 {
			t.Fatalf("turn %d did not complete; types %v", i+1, evTypes(evs))
		}
		if dig(evs[done], "data", "turnEndReason") != "stop" {
			t.Fatalf("turn %d: %v", i+1, evs[done])
		}
		msgs := c.get("/api/threads/" + esc(tid) + "/messages").Want(200).Arr()
		if len(msgs) != 2*(i+1) {
			t.Fatalf("turn %d: %d messages persisted", i+1, len(msgs))
		}
		last := msgs[len(msgs)-1]
		if dig(last, "message", "role") != "assistant" || assistantText(last) != tc.reply {
			t.Fatalf("turn %d: last message %v", i+1, last)
		}
		if i == 1 {
			u := msgs[len(msgs)-2]
			if dig(u, "metadata", "sentAtTimeZone") != "Asia/Shanghai" || dig(u, "metadata", "optimisticId") != "optimistic-ct-g7d" || dig(u, "metadata", "source") != "app" ||
				dig(u, "metadata", "replyTo", "messageId") != firstReply || dig(u, "metadata", "replyTo", "excerpt") != "First turn without Node" ||
				dig(u, "metadata", "voice", "url") != "/api/gallery/cache/ct-g7d.m4a" || dig(u, "metadata", "voice", "durationMs") != 1500.0 ||
				dig(u, "metadata", "slashSelectedSkills") == nil {
				t.Fatalf("turn 2: user row %v", u)
			}
		} else {
			firstReply = dig(last, "id")
		}
		full := c.get("/api/threads/" + esc(tid)).Want(200).Obj()
		if ap, _ := dig(full, "metadata", "activePath").([]any); len(ap) != 2*(i+1) || ap[len(ap)-1] != dig(last, "id") {
			t.Fatalf("turn %d: activePath %v", i+1, dig(full, "metadata", "activePath"))
		}
		g21NoNode(t, logPath, "idle turn")
	}
	// The second request carried the first turn.
	var second *mockllm.Request
	for _, r := range llm.RequestsOf(mockllm.KindChat) {
		if r.Stream && strings.Contains(r.LastUserText(), "ct-g7d-idle two") {
			second = &r
		}
	}
	if second == nil {
		t.Fatal("no streamed request for the second turn")
	}
	if b := string(second.Body); !strings.Contains(b, "ct-g7d-idle one") || !strings.Contains(b, "First turn without Node") {
		t.Fatalf("the second request lacks the first turn: %.600s", b)
	}
	// Its user turn reads the reply's quote (compaction-view's replyContextText).
	if b := string(second.Body); !strings.Contains(b, "[The user is replying to your (the assistant’s) earlier message (message id "+str(firstReply)+")") {
		t.Fatalf("the second request lacks the reply note: %.1200s", b)
	}

	// Each turn steered while it streams (localsteer.go, steerfold_local.go):
	// by a steer_generation, then by a plain generate_response. Go writes
	// the steering row, queues it, folds it and settles the first bubble;
	// Node never starts.
	for i, typ := range []string{"steer_generation", "generate_response"} {
		base, in := fmt.Sprintf("ct-g7d-idle base%d", i+1), fmt.Sprintf("ct-g7d-idle steer%d", i+1)
		llm.On(mockllm.MatchUserText(in), mockllm.Reply{Text: fmt.Sprintf("Steered %d in Go", i+1)})
		llm.On(mockllm.MatchUserText(base), mockllm.Reply{Text: "a slow answer that streams for a while", ChunkSize: 2, Delay: 60 * time.Millisecond})
		mark := sock.mark()
		sock.send(map[string]any{"type": "generate_response", "data": map[string]any{
			"threadId": tid, "model": model, "enabledMCPServerIds": []string{},
			"userMessage": map[string]any{"role": "user", "parts": []any{map[string]any{"type": "text", "text": base}}},
		}})
		sock.waitFor(mark, 10*time.Second, "streamed text", isType("message_delta"))
		smark := sock.mark()
		sock.send(map[string]any{"type": typ, "data": map[string]any{
			"threadId": tid, "model": model, "enabledMCPServerIds": []string{},
			"userMessage": map[string]any{"role": "user", "parts": []any{map[string]any{"type": "text", "text": in}}},
		}})
		sock.waitFor(smark, 10*time.Second, "steering row", func(m map[string]any) bool {
			return m["type"] == "message_added" && dig(m, "data", "threadId") == tid && dig(m, "data", "metadata", "steering") == true
		})
		evs := turnEvents(t, sock, mark, tid)
		if done := indexOf(evs, 0, isType("generation_completed")); done < 0 || dig(evs[done], "data", "turnEndReason") != "stop" {
			t.Fatalf("%s: types %v", typ, evTypes(evs))
		}
		msgs := c.get("/api/threads/" + esc(tid) + "/messages").Want(200).Arr()
		if len(msgs) != 4+4*(i+1) {
			t.Fatalf("%s: %d messages persisted", typ, len(msgs))
		}
		first, steer, last := msgs[len(msgs)-3], msgs[len(msgs)-2], msgs[len(msgs)-1]
		if dig(steer, "metadata", "steering") != true || dig(steer, "message", "role") != "user" {
			t.Fatalf("%s: steering row %v", typ, steer)
		}
		if assistantText(last) != fmt.Sprintf("Steered %d in Go", i+1) || dig(last, "parentId") != dig(steer, "id") {
			t.Fatalf("%s: continued bubble %v", typ, last)
		}
		if parts, _ := dig(first, "message", "parts").([]any); len(parts) == 0 || !strings.HasPrefix(assistantText(first), "a slow") {
			t.Fatalf("%s: first bubble %v", typ, first)
		} else {
			for _, p := range parts {
				if typ := dig(p, "type"); (typ == "text" || typ == "reasoning") && dig(p, "state") != "done" {
					t.Fatalf("first bubble not settled: %v", p)
				}
			}
		}
		g21NoNode(t, logPath, "steered idle turn")
	}
	b, _ := os.ReadFile(logPath)
	if n := strings.Count(string(b), "steering fold of 1 message(s) run in Go (Node-less turn)"); n != 2 {
		t.Fatalf("%d Node-less folds logged, want 2", n)
	}
	if n := strings.Count(string(b), "served in Go (row and queue), Node not woken"); n != 2 {
		t.Fatalf("%d Node-less steers logged, want 2", n)
	}

	// A new chat with no workspace: Go provisions its session workspace
	// (prepareTurn's createSessionWorkspace) under the settings' root.
	root := t.TempDir()
	ctPatchSettings(t, c, map[string]any{"general": map[string]any{"sessionWorkspaceRoot": root}})
	tid2 := str(ctThread(t, c, map[string]any{"model": model})["id"])
	llm.On(mockllm.MatchUserText("ct-g7d-idle session"), mockllm.Reply{Text: "A turn in its own folder"})
	mark := sock.mark()
	sock.send(map[string]any{"type": "generate_response", "data": map[string]any{
		"threadId": tid2, "model": model, "enabledMCPServerIds": []string{},
		"userMessage": map[string]any{"role": "user", "parts": []any{map[string]any{"type": "text", "text": "ct-g7d-idle session"}}},
	}})
	evs := turnEvents(t, sock, mark, tid2)
	if done := indexOf(evs, 0, isType("generation_completed")); done < 0 || dig(evs[done], "data", "turnEndReason") != "stop" {
		t.Fatalf("session turn: types %v", evTypes(evs))
	}
	var set, created map[string]any
	early := false // prepareTurn's isGenerating mark comes before the workspace
	for _, e := range sock.since(mark) {
		switch {
		case e["type"] == "thread_generating" && dig(e, "data", "id") == tid2 && dig(e, "data", "isGenerating") == true && set == nil:
			early = dig(e, "data", "model") == model
		case e["type"] == "thread_workspace_set" && dig(e, "data", "id") == tid2:
			set = e
		case e["type"] == "workspace_created" && set != nil && dig(e, "data", "id") == dig(set, "data", "workspaceId"):
			created = e
		}
	}
	if set == nil || created == nil {
		t.Fatalf("no thread_workspace_set + workspace_created: %v", evTypes(sock.since(mark)))
	}
	if !early {
		t.Fatalf("no thread_generating (true, %s) before thread_workspace_set: %v", model, evTypes(sock.since(mark)))
	}
	wsPath := str(dig(set, "data", "workspacePath"))
	if !strings.HasPrefix(wsPath, root+string(os.PathSeparator)) || dig(created, "data", "path") != wsPath ||
		dig(created, "data", "isSession") != true || dig(created, "data", "showInList") != false {
		t.Fatalf("session workspace: %v / %v", set, created)
	}
	for _, sub := range []string{"outputs", "work", "tmp"} {
		if st, err := os.Stat(wsPath + string(os.PathSeparator) + sub); err != nil || !st.IsDir() {
			t.Fatalf("%s: %v", sub, err)
		}
	}
	if got := c.get("/api/threads/" + esc(tid2)).Want(200).Obj(); got["workspaceId"] != dig(set, "data", "workspaceId") {
		t.Fatalf("thread workspaceId %v, want %v", got["workspaceId"], dig(set, "data", "workspaceId"))
	}
	g21NoNode(t, logPath, "session workspace turn")

	b, _ = os.ReadFile(logPath)
	if n := strings.Count(string(b), ": Node-less turn "); n != 5 {
		t.Fatalf("%d Node-less turns logged, want 5", n)
	}
	time.Sleep(500 * time.Millisecond)
	g21NoNode(t, logPath, "after the turns")
}
