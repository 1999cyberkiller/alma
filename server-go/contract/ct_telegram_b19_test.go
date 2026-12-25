//go:build contract

package contract

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// B19: the Telegram bot's network side against an in-process mock of the
// Bot API (ALMA_TEST_AUTH_BASE sends https://api.telegram.org/… to the
// auth mock as /api.telegram.org/…). The transcript — test-telegram's
// answers, the requests the mock saw from the running bot (getMe, the
// getUpdates long poll's bodies and offsets, the replies to a batch) and
// the poll stopping when the bot is turned off — is compared with
// testdata/telegram-b19.golden.txt, recorded from Node. In go mode every
// one of those requests is made by the Go server (the wire and the poll),
// in node and go-proxy mode by Node.
func TestCtTelegramB19(t *testing.T) {
	c := newClient(t)
	m := ctAuthServer(t)
	ctSandboxHome(t, c)

	const api = "/api.telegram.org/bot"
	me := func(token, username string) {
		m.json("POST", api+token+"/getMe", 200, map[string]any{"ok": true, "result": map[string]any{"id": 777, "is_bot": true, "first_name": "CT", "username": username}})
		m.json("GET", api+token+"/getMe", 200, map[string]any{"ok": true, "result": map[string]any{"id": 777, "is_bot": true, "first_name": "CT", "username": username}})
	}
	var sendMu sync.Mutex
	sendN := 100
	sendOK := func(w http.ResponseWriter, _ *http.Request, body string) {
		if strings.Contains(body, `"chat_id":404`) {
			ctAuthWrite(w, 400, map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: chat not found"})
			return
		}
		sendMu.Lock()
		sendN++
		id := sendN
		sendMu.Unlock()
		ctAuthWrite(w, 200, map[string]any{"ok": true, "result": map[string]any{"message_id": id}})
	}

	var lines []string
	record := func(label string, v any) { lines = append(lines, label+" "+ctAuthNormalize(string(mustJSON(v)))) }
	recordReqs := func(label string) {
		for _, q := range m.take() {
			lines = append(lines, label+" > "+ctAuthNormalize(q.String()))
		}
	}

	// --- POST /api/settings/test-telegram against the mock ---
	// route: POST /api/settings/test-telegram
	m.json("GET", api+"999:ct-bad/getMe", 401, map[string]any{"ok": false, "error_code": 401, "description": "Unauthorized"})
	record("bad token", c.post("/api/settings/test-telegram", map[string]any{"botToken": "999:ct-bad"}).Want(200).Obj())
	recordReqs("bad token")

	me("555:ct-test", "ct_test_bot")
	m.json("GET", api+"555:ct-test/getUpdates", 200, map[string]any{"ok": true, "result": []any{
		map[string]any{"update_id": 1, "message": map[string]any{"message_id": 1, "chat": map[string]any{"id": 4242, "type": "private"}, "from": map[string]any{"id": 4242}}},
		map[string]any{"update_id": 2, "message": map[string]any{"message_id": 2, "chat": map[string]any{"id": -100, "type": "group"}, "from": map[string]any{"id": 5}}},
	}})
	m.on("POST", api+"555:ct-test/sendMessage", sendOK)
	record("no chat", c.post("/api/settings/test-telegram", map[string]any{"botToken": "555:ct-test"}).Want(200).Obj())
	recordReqs("no chat")
	record("discover", c.post("/api/settings/test-telegram", map[string]any{"botToken": "555:ct-test", "autoDiscover": true}).Want(200).Obj())
	recordReqs("discover")
	record("send error", c.post("/api/settings/test-telegram", map[string]any{"botToken": "555:ct-test", "chatId": 404}).Want(200).Obj())
	recordReqs("send error")

	// --- the bot: getMe, the long poll, replies to one batch ---
	const token = "123:ct-fake"
	me(token, "ct_b19_bot")
	var pollMu sync.Mutex
	polls := 0
	var pollBodies []string
	m.on("POST", api+token+"/getUpdates", func(w http.ResponseWriter, r *http.Request, body string) {
		pollMu.Lock()
		polls++
		n := polls
		if len(pollBodies) < 2 {
			pollBodies = append(pollBodies, body)
		}
		pollMu.Unlock()
		if n == 1 {
			ctAuthWrite(w, 200, map[string]any{"ok": true, "result": []any{
				// The owner's /start: MessageBridge answers with the welcome.
				map[string]any{"update_id": 500, "message": map[string]any{"message_id": 11, "date": 1, "text": "/start",
					"chat": map[string]any{"id": 42, "type": "private", "first_name": "Owner"}, "from": map[string]any{"id": 42, "is_bot": false, "first_name": "Owner"}}},
				// A stranger with no text: refused, nothing for the owner.
				map[string]any{"update_id": 501, "message": map[string]any{"message_id": 12, "date": 1,
					"chat": map[string]any{"id": 99, "type": "private", "first_name": "S"}, "from": map[string]any{"id": 99, "is_bot": false, "first_name": "S"}}},
			}})
			return
		}
		select {
		case <-time.After(300 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		ctAuthWrite(w, 200, map[string]any{"ok": true, "result": []any{}})
	})
	m.on("POST", api+token+"/sendMessage", sendOK)
	pollCount := func() int {
		pollMu.Lock()
		defer pollMu.Unlock()
		return polls
	}

	ctPatchSettingsUndo(t, c, map[string]any{"telegram": map[string]any{"enabled": true, "botToken": token, "allowedUserIds": []any{"42"}}})
	deadline := time.Now().Add(30 * time.Second)
	for m.hitCount("POST", api+token+"/sendMessage") < 2 || pollCount() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("bot did not answer: polls %d, sends %d, requests %v", pollCount(), m.hitCount("POST", api+token+"/sendMessage"), m.take())
		}
		time.Sleep(50 * time.Millisecond)
	}
	var bot []string
	for _, q := range m.take() {
		if strings.HasSuffix(q.Path, "/getUpdates") {
			continue // its first two bodies are recorded below
		}
		bot = append(bot, "bot > "+ctAuthNormalize(q.String()))
	}
	sort.Strings(bot) // the batch's replies run concurrently
	lines = append(lines, bot...)
	pollMu.Lock()
	for i, b := range pollBodies {
		lines = append(lines, fmt.Sprintf("poll %d %s", i+1, b))
	}
	pollMu.Unlock()

	// The owner's chat log is written by the bot's brain (Node).
	home := ctSandboxHome(t, c)
	logs, _ := filepath.Glob(filepath.Join(home, ".config", "astra-app", "chats", "42_*.log"))
	lines = append(lines, fmt.Sprintf("owner chat logs %d", len(logs)))

	// Off: the poll stops (its in-flight getUpdates is aborted).
	c.put("/api/settings", map[string]any{"telegram": map[string]any{"enabled": false, "botToken": token, "allowedUserIds": []any{"42"}}}).Want(200)
	time.Sleep(1500 * time.Millisecond)
	before := pollCount()
	time.Sleep(1500 * time.Millisecond)
	stopped := pollCount() == before
	lines = append(lines, fmt.Sprintf("poll stopped %v", stopped))
	m.take()

	got := strings.Join(lines, "\n") + "\n"
	golden := filepath.Join("testdata", "telegram-b19.golden.txt")
	if os.Getenv("CT_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, _ := os.ReadFile(golden)
	if got == string(want) {
		return
	}
	wl := strings.Split(string(want), "\n")
	gl := strings.Split(got, "\n")
	for i := 0; i < len(gl) || i < len(wl); i++ {
		var g, w string
		if i < len(gl) {
			g = gl[i]
		}
		if i < len(wl) {
			w = wl[i]
		}
		if g != w {
			t.Errorf("line %d:\n got %.2000s\nwant %.2000s", i+1, g, w)
			break
		}
	}
	t.Fatalf("differs from %s; got:\n%s", golden, got)
}
