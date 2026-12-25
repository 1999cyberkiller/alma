//go:build contract

package contract

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// G13d: a Telegram bot's offset and seen set, and the brain's Bot API
// sends (sendMessage, the keyboards, answerCallbackQuery, sendChatAction,
// setReaction), are Go's. A private turn, /model and two picker presses,
// a redelivered batch, then a turn again; recorded: every request the bot
// makes (typing actions once per step), the getUpdates offsets in order,
// and the chat log. In go mode a callback-only batch never reaches Node
// (the server log says so).
func TestCtTelegramG13d(t *testing.T) {
	llm := ctLLM(t)
	c0 := newClient(t)
	home := ctSandboxHome(t, c0)
	chats := filepath.Join(home, ".config", "astra-app", "chats")
	clearLogs := func() {
		names, _ := filepath.Glob(filepath.Join(chats, "7373_*.log"))
		for _, n := range names {
			os.Remove(n)
		}
	}
	clearLogs()
	t.Cleanup(clearLogs)
	_, model := ctProvider(t, c0, llm, "custom")
	pid := model[:strings.Index(model, ":")]
	body := func(r *mockllm.Request) string { return string(r.Body) }
	llm.On(func(r *mockllm.Request) bool { return strings.Contains(body(r), "single emoji reaction") }, mockllm.Reply{Text: "none"})
	llm.On(mockllm.MatchUserText("g13d-one"), mockllm.Reply{Text: "First reply."})
	llm.On(mockllm.MatchUserText("g13d-two"), mockllm.Reply{Text: "Second reply."})

	const chat = 7373
	h := newTGUpdates(t, "654:ct-g13d", 992, []any{fmt.Sprint(chat)}, map[string]any{"defaultModel": model})
	pidRe := regexp.MustCompile(regexp.QuoteMeta(pid))
	h.norm = func(s string) string { return ctAuthNormalize(pidRe.ReplaceAllString(s, "<pid>")) }

	// getUpdates again, with each request's offset noted.
	var offsets []string
	h.m.on("POST", h.api+"/getUpdates", func(w http.ResponseWriter, r *http.Request, b string) {
		h.mu.Lock()
		h.polls++
		var v map[string]any
		if json.Unmarshal([]byte(b), &v) == nil {
			o := fmt.Sprint(v["offset"])
			if len(offsets) == 0 || offsets[len(offsets)-1] != o {
				offsets = append(offsets, o)
			}
		}
		h.mu.Unlock()
		select {
		case b := <-h.batches:
			ctAuthWrite(w, 200, map[string]any{"ok": true, "result": b})
		case <-time.After(300 * time.Millisecond):
			ctAuthWrite(w, 200, map[string]any{"ok": true, "result": []any{}})
		case <-r.Context().Done():
		}
	})
	time.Sleep(500 * time.Millisecond)
	h.m.take()
	h.mu.Lock()
	offsets = nil
	h.mu.Unlock()

	from := map[string]any{"id": chat, "is_bot": false, "first_name": "Tia", "username": "ct_g13d_user"}
	pchat := map[string]any{"id": chat, "type": "private", "first_name": "Tia"}
	msgID := 80
	text := func(s string) map[string]any {
		msgID++
		return h.update("message", map[string]any{"message_id": msgID, "date": 1, "text": s, "chat": pchat, "from": from})
	}
	cb := func(id, data string, mid int) map[string]any {
		return h.update("callback_query", map[string]any{"id": id, "from": from, "chat_instance": "ci", "data": data,
			"message": map[string]any{"message_id": mid, "date": 1, "chat": pchat}})
	}
	// step: batch in, then the requests once want of them (typing aside)
	// came and nothing more for a moment.
	step := func(label string, want int, batch ...any) {
		t.Helper()
		h.batches <- batch
		var got []ctAuthReq
		typing := 0
		deadline := time.Now().Add(60 * time.Second)
		quiet := time.Now()
		for {
			for _, q := range h.m.take() {
				switch {
				case strings.HasSuffix(q.Path, "/getUpdates"):
					continue
				case strings.HasSuffix(q.Path, "/sendChatAction"):
					if typing == 0 {
						h.record(label + " typing > " + h.norm(q.String()))
					}
					typing++
				default:
					got = append(got, q)
				}
				quiet = time.Now()
			}
			if len(got) >= want && time.Since(quiet) > 1500*time.Millisecond {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d of %d requests: %v", label, len(got), want, got)
			}
			time.Sleep(50 * time.Millisecond)
		}
		if len(got) != want {
			t.Errorf("%s: %d requests, want %d", label, len(got), want)
		}
		for _, q := range got {
			h.record(label + " > " + h.norm(q.String()))
		}
	}

	first := text("hello g13d-one")
	step("turn", 1, first)
	step("model", 1, text("/model"))
	step("provider", 2, cb("cq-g13d-1", "mp:"+pid, 1201))
	step("back", 2, cb("cq-g13d-2", "mb", 1201))
	step("redelivered", 0, first)
	step("again", 1, text("more g13d-two"))

	h.mu.Lock()
	h.record("offsets " + strings.Join(offsets, " "))
	h.mu.Unlock()
	day := time.Now().UTC().Format("2006-01-02")
	data, _ := os.ReadFile(filepath.Join(chats, fmt.Sprintf("%d_%s.log", chat, day)))
	clockRe := regexp.MustCompile(`(?m)^\[\d\d:\d\d:\d\d\]`)
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		h.record("chatlog " + h.norm(clockRe.ReplaceAllString(l, "[TIME]")))
	}
	h.golden("telegram-g13d.golden.txt")

	n := tgLogCount(t, regexp.MustCompile(`\[TelegramBot\] batch of 1 taken in Go`))
	inGo := tgSliceInGo("ALMA_NODE_TG_OFFSET") && os.Getenv("ALMA_NODE_CHANNEL_TELEGRAM") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1"
	if n >= 0 && inGo && n < 2 {
		t.Errorf("%d callback batches taken in Go, want 2", n)
	}
	if n > 0 && !inGo {
		t.Errorf("%d batches taken in Go with the offset Node's", n)
	}
}
