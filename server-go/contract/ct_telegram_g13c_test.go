//go:build contract

package contract

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// G13c: a Telegram private chat's turn input (MessageBridge.buildTurnInput:
// the platform hint, the owner hint from USER.md, the sender's people
// profile, the user text) is built by the Go bot, and the turn's
// deliver-media and log-sent are answered there when nothing is to be sent.
// A message with a link still goes to Node (it fetches the page, here a
// local one). Recorded: the bot's sends and, for each turn, the model's last
// user message (ephemeral context + parts). Bot API mock and LLM mock only.
func TestCtTelegramTurnInputG13c(t *testing.T) {
	c := newClient(t)
	m := ctAuthServer(t)
	home := ctSandboxHome(t, c)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")

	body := func(r *mockllm.Request) string { return string(r.Body) }
	llm.On(func(r *mockllm.Request) bool { return strings.Contains(body(r), "single emoji reaction") }, mockllm.Reply{Text: "none"})
	llm.On(func(r *mockllm.Request) bool { return strings.Contains(body(r), `Reply with ONLY \"YES\" or \"NO\"`) }, mockllm.Reply{Text: "NO"})
	llm.On(mockllm.MatchUserText("g13c-plain"), mockllm.Reply{Text: "Plain reply."})
	llm.On(mockllm.MatchUserText("g13c-owner"), mockllm.Reply{Text: "Owner reply."})
	llm.On(mockllm.MatchUserText("g13c-link"), mockllm.Reply{Text: "Link reply."})

	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<html><head><title>G13c page</title></head><body><nav>menu</nav><p>The local page's body text, long enough to be kept by the bridge.</p></body></html>")
	}))
	defer page.Close()

	// Files the turn input reads, removed afterwards (the HOME is shared).
	userMD := filepath.Join(home, ".config", "astra-app", "USER.md")
	peopleDir := filepath.Join(home, ".config", "astra-app", "people")
	tiaMD := filepath.Join(peopleDir, "G13cTia.md")
	zedMD := filepath.Join(peopleDir, "G13cZed.md")
	oldUser, userErr := os.ReadFile(userMD)
	_, peopleErr := os.Stat(peopleDir)
	os.Remove(userMD)
	t.Cleanup(func() {
		if userErr == nil {
			os.WriteFile(userMD, oldUser, 0o644)
		} else {
			os.Remove(userMD)
		}
		os.Remove(tiaMD)
		os.Remove(zedMD)
		if peopleErr != nil {
			os.Remove(peopleDir)
		}
	})

	const api = "/api.telegram.org/bot"
	const token = "654:ct-g13c"
	const chat = 4545
	m.json("POST", api+token+"/getMe", 200, map[string]any{"ok": true, "result": map[string]any{"id": 779, "is_bot": true, "first_name": "CT", "username": "ct_g13c_bot"}})
	var sendMu sync.Mutex
	sendN := 1300
	m.on("POST", api+token+"/sendMessage", func(w http.ResponseWriter, _ *http.Request, _ string) {
		sendMu.Lock()
		sendN++
		id := sendN
		sendMu.Unlock()
		ctAuthWrite(w, 200, map[string]any{"ok": true, "result": map[string]any{"message_id": id}})
	})
	okTrue := func(w http.ResponseWriter, _ *http.Request, _ string) {
		ctAuthWrite(w, 200, map[string]any{"ok": true, "result": true})
	}
	m.on("POST", api+token+"/sendChatAction", okTrue)
	m.on("POST", api+token+"/setMessageReaction", okTrue)

	batches := make(chan []any, 16)
	updateID := 900
	msgID := 60
	send := func(text string) {
		updateID++
		msgID++
		batches <- []any{map[string]any{"update_id": updateID, "message": map[string]any{
			"message_id": msgID, "date": 1, "text": text,
			"chat": map[string]any{"id": chat, "type": "private", "first_name": "Tia"},
			"from": map[string]any{"id": chat, "is_bot": false, "first_name": "Tia", "username": "ct_g13c_user"},
		}}}
	}
	var pollMu sync.Mutex
	polls := 0
	m.on("POST", api+token+"/getUpdates", func(w http.ResponseWriter, r *http.Request, _ string) {
		pollMu.Lock()
		polls++
		pollMu.Unlock()
		select {
		case b := <-batches:
			ctAuthWrite(w, 200, map[string]any{"ok": true, "result": b})
		case <-time.After(300 * time.Millisecond):
			ctAuthWrite(w, 200, map[string]any{"ok": true, "result": []any{}})
		case <-r.Context().Done():
		}
	})
	pollCount := func() int {
		pollMu.Lock()
		defer pollMu.Unlock()
		return polls
	}

	portRe := regexp.MustCompile(`127\.0\.0\.1:\d+`)
	osRe := regexp.MustCompile(`user's (macOS|Linux|Windows) computer`)
	sentAtRe := regexp.MustCompile(`\[Message sent-at: [^\]]*\]`)
	// Another test's recent group lines would add a cross-group section
	// (in either mode); it is not this test's.
	crossRe := regexp.MustCompile(`(?s)\n\n⚠️ RECENT GROUP INTERACTIONS WITH THIS USER.*?---END CROSS-GROUP CONTEXT---`)
	norm := func(s string) string {
		s = strings.ReplaceAll(s, home, "~HOME")
		s = portRe.ReplaceAllString(s, "127.0.0.1:PORT")
		s = osRe.ReplaceAllString(s, "user's OS computer")
		s = sentAtRe.ReplaceAllString(s, "[Message sent-at: <time>]")
		return crossRe.ReplaceAllString(s, "")
	}
	var lines []string
	sends := func() int { return m.hitCount("POST", api+token+"/sendMessage") }
	step := func(label, text, marker string, want int) {
		t.Helper()
		before := sends()
		send(text)
		deadline := time.Now().Add(60 * time.Second)
		for sends() < before+want {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d of %d sends; requests %v", label, sends()-before, want, m.take())
			}
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(1500 * time.Millisecond)
		if n := sends() - before; n != want {
			t.Errorf("%s: %d sends, want %d", label, n, want)
		}
		var other []string
		for _, q := range m.take() {
			switch {
			case strings.HasSuffix(q.Path, "/getUpdates"), strings.HasSuffix(q.Path, "/sendChatAction"):
			case strings.HasSuffix(q.Path, "/sendMessage"):
				lines = append(lines, label+" > "+norm(ctAuthNormalize(q.String())))
			default:
				other = append(other, label+" other > "+norm(ctAuthNormalize(q.String())))
			}
		}
		lines = append(lines, other...)
		// The turn's model request: its last user message, as sent.
		var last *mockllm.Request
		reqs := llm.Requests()
		for i := range reqs {
			if reqs[i].IsGeneration() && strings.Contains(reqs[i].LastUserText(), marker) {
				last = &reqs[i]
			}
		}
		if last == nil {
			t.Fatalf("%s: no generation request with %q", label, marker)
		}
		msgs, _ := last.JSON["messages"].([]any)
		var content any
		for i := len(msgs) - 1; i >= 0; i-- {
			if mm, _ := msgs[i].(map[string]any); mm["role"] == "user" {
				content = mm["content"]
				break
			}
		}
		// From the platform hint on: what is before it (the date, the
		// emotion state) is not the turn input's.
		if ps, ok := content.([]any); ok {
			for _, p := range ps {
				if pm, _ := p.(map[string]any); pm != nil {
					if txt, ok := pm["text"].(string); ok {
						if i := strings.Index(txt, "[System: The user is chatting"); i >= 0 {
							pm["text"] = txt[i:]
						}
					}
				}
			}
		}
		b, _ := json.Marshal(content)
		lines = append(lines, label+" request > "+norm(string(b)))
	}

	ctPatchSettingsUndo(t, c, map[string]any{"telegram": map[string]any{
		"enabled": true, "botToken": token, "allowedUserIds": []any{fmt.Sprint(chat)}, "defaultModel": model,
	}})
	deadline := time.Now().Add(30 * time.Second)
	for pollCount() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("the bot did not poll: %v", m.take())
		}
		time.Sleep(50 * time.Millisecond)
	}
	m.take()

	// No USER.md, no people: no owner hint, the gossip id is allowedUserIds[0].
	step("plain", "hello g13c-plain", "g13c-plain", 1)

	// The owner by telegram_id, and a people file that names the sender's id.
	if err := os.MkdirAll(peopleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userMD, []byte("---\nname: \"CT Owner\"\ntelegram_id: \"4545\"\n---\nThe owner.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tiaMD, []byte("---\ntelegram_id: 4545\nusername: ct_g13c_user\n---\nLikes tea.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zedMD, []byte("Someone else.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	step("owner", "ping g13c-owner", "g13c-owner", 1)

	// A link: Node builds this one (it fetches the page).
	step("link", "read "+page.URL+"/doc g13c-link", "g13c-link", 1)

	goldenCompare(t, "telegram-g13c.golden.txt", lines)
}
