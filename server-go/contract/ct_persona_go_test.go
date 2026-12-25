//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// ctPut writes a file under the sandbox home and puts back what was there.
func ctPut(t *testing.T, p, s string) {
	t.Helper()
	old, err := os.ReadFile(p)
	had := err == nil
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if had {
			os.WriteFile(p, old, 0o644)
		} else {
			os.Remove(p)
		}
	})
}

// go-bridge(persona): USER.md, SOUL.md, SECURITY.md, the file memory, the
// selfie album, the active tasks and the travel status reach the turn's
// prompt (Go's persona.Load in go mode, loadPersonaContextInNode in node
// mode).
func TestPersonaContextTurn(t *testing.T) {
	c := newClient(t)
	cfg := filepath.Join(ctSandboxHome(t, c), ".config", "astra-app")
	tag := uniq("ct-persona")
	today := time.Now().Format("2006-01-02")
	ctPut(t, filepath.Join(cfg, "USER.md"), "---\nname: \"Ct Owner\"\n---\nprofile "+tag)
	ctPut(t, filepath.Join(cfg, "SOUL.md"), "我住在 Ct 的 Mac 里。soul "+tag)
	ctPut(t, filepath.Join(cfg, "SECURITY.md"), "security "+tag)
	ctPut(t, filepath.Join(cfg, "MEMORY.md"), "memory "+tag)
	ctPut(t, filepath.Join(cfg, "memory", today+".md"), "note "+tag)
	ctPut(t, filepath.Join(cfg, "selfies", "ct.png"), "x")
	ctPut(t, filepath.Join(cfg, "tasks.json"), `{"tasks":[{"id":"ct1","title":"task `+tag+`","status":"in_progress","steps":["a","b"],"currentStep":1},{"id":"ct2","title":"x","status":"done"}]}`)
	ctPut(t, filepath.Join(cfg, "travels", "status.json"), `{"traveling":true,"destination":"京都","day":2,"departedAt":"d","budget":3,"mood":"ok","events":[{"day":1,"summary":"temple"}]}`)

	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)
	llm.On(func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), tag) }, mockllm.Reply{Text: "done " + tag})
	tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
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
		"USER PROFILE (", "profile " + tag,
		"SOUL (", "我正在京都旅行中！soul " + tag,
		"SECURITY RULES (HIGHEST PRIORITY", "security " + tag,
		"## Long-term Memory (" + filepath.Join(cfg, "MEMORY.md") + ")\nmemory " + tag,
		"## Today's Notes (" + today + ")\nnote " + tag,
		"You have 1 saved selfie(s)", "OWNER (Ct Owner)",
		"ACTIVE TASKS — You have 1 ongoing task(s)", "🔄 ct1: task " + tag + " [step 2/2: b] (in_progress)",
		"You ARE currently in 京都 right now (Day 2, departed d). Budget: ¥3. Mood: ok.\nRecent experiences:\n  Day 1: temple",
	} {
		if !strings.Contains(unq, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if t.Failed() {
		t.Logf("request: %.4000s", unq)
	}
}
