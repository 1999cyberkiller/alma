//go:build contract

package contract

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// go-bridge(mood): the parent-thread, emotion and fatigue prompts reach the
// turn's request (Go's mood.Bridge in go mode, loadMoodContextInNode in node
// mode).
func TestMoodContextTurn(t *testing.T) {
	c := newClient(t)
	db := ctDB(t)
	cfg := filepath.Join(ctSandboxHome(t, c), ".config", "astra-app")
	tag := uniq("ct-mood")
	now := time.Now()
	upd := now.Add(-30*time.Minute).UTC().Format("2006-01-02T15:04:05.000Z")
	ctPut(t, filepath.Join(cfg, "emotions", "base.md"), "---\nmood: pensive\nenergy: 4\nvalence: 4\nupdated: "+upd+"\n---\nbase "+tag+"\n")
	ctPut(t, filepath.Join(cfg, "emotions", "context", tag+".md"), "---\nmood: amused\nvalence: 9\nupdated: "+upd+"\n---\nctx "+tag)
	ctPut(t, filepath.Join(cfg, "fatigue.json"), `{"fatigue":40,"lastMessageTime":`+strconv.FormatInt(now.UnixMilli()-60000, 10)+`,"messageCount":2}`)

	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)
	llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag) }, mockllm.Reply{Text: "done " + tag})
	parent := str(ctThread(t, c, map[string]any{"model": model, "title": "Parent " + tag})["id"])
	tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
	ctExec(t, db, `UPDATE chat_threads SET parent_thread_id = ? WHERE id = ?`, parent, tid)
	ctExec(t, db, `INSERT INTO channel_mappings (id, platform, external_chat_id, external_user_id, thread_id, is_active, created_at, updated_at)
		VALUES (?, 'discord', ?, 'u', ?, 1, '2020-01-01T00:00:00.000Z', '2020-01-01T00:00:00.000Z')`, tag+"-m", tag, tid)
	t.Cleanup(func() { ctExec(t, db, `DELETE FROM channel_mappings WHERE id = ?`, tag+"-m") })

	ws := wsDial(t, "/ws/threads")
	mark := ws.mark()
	ws.send(map[string]any{"type": "generate_response", "data": map[string]any{
		"threadId": tid, "model": model, "enabledMCPServerIds": []string{},
		"userMessage": map[string]any{"role": "user", "parts": []any{map[string]any{"type": "text", "text": "hi " + tag}}},
	}})
	evs := turnEvents(t, ws, mark, tid)
	if indexOf(evs, 0, isType("generation_completed")) < 0 {
		t.Fatalf("turn did not complete; types %v", evTypes(evs))
	}
	var body string
	for _, k := range []mockllm.Kind{mockllm.KindResponses, mockllm.KindChat} {
		reqs := llm.RequestsOf(k)
		for i := range reqs {
			if reqs[i].Stream && strings.Contains(reqs[i].LastUserText(), tag) {
				body = string(reqs[i].Body)
			}
		}
	}
	unq := strings.NewReplacer(`\n`, "\n", `\"`, `"`).Replace(body)
	for _, want := range []string{
		"PARENT THREAD — This conversation was forked from thread \"Parent " + tag + "\" (" + parent + ")",
		"`alma thread messages " + parent + " --limit 20`",
		"- Base mood: pensive (energy: 4/10, valence: 4/10) — base " + tag,
		"- Context mood: amused (valence: 8/10) — ctx " + tag,
		"- BLENDED: amused (valence: 7/10, energy: 4/10)",
		"HOW TO USE",
		"FATIGUE",
	} {
		if !strings.Contains(unq, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if t.Failed() {
		t.Logf("request: %.6000s", unq)
	}
}
