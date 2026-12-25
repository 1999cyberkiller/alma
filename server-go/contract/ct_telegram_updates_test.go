//go:build contract

package contract

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// TelegramBot.handleUpdate's preprocessing, moved to Go slice by slice
// (server-go/PLAN.md "Telegram handleUpdate in Go"): each slice's updates
// go through the B16/B19 Bot API mock, and the bot's requests, in order, are
// compared with a golden recorded from Node. In go mode the slice runs in
// Go (internal/telegrambridge/update.go) and the server log says so; its
// kill switch (ALMA_NODE_TG_<X>=1) and go-proxy keep it in Node.

// tgUpdates is a Telegram bot on the mock, polled by the server.
type tgUpdates struct {
	t     *testing.T
	c     *ctClient
	m     *ctAuthMock
	token string
	api   string

	batches  chan []any
	updateID int
	mu       sync.Mutex
	polls    int
	lines    []string
	norm     func(string) string
}

func newTGUpdates(t *testing.T, token string, botID int, allowed []any, extra map[string]any) *tgUpdates {
	t.Helper()
	c := newClient(t)
	m := ctAuthServer(t)
	ctSandboxHome(t, c)
	h := &tgUpdates{t: t, c: c, m: m, token: token, api: "/api.telegram.org/bot" + token, batches: make(chan []any, 16), updateID: 5000, norm: ctAuthNormalize}
	m.json("POST", h.api+"/getMe", 200, map[string]any{"ok": true, "result": map[string]any{"id": botID, "is_bot": true, "first_name": "CT", "username": "ct_upd_bot"}})
	sendN := 1200
	var sendMu sync.Mutex
	sent := func(w http.ResponseWriter, _ *http.Request, _ string) {
		sendMu.Lock()
		sendN++
		id := sendN
		sendMu.Unlock()
		ctAuthWrite(w, 200, map[string]any{"ok": true, "result": map[string]any{"message_id": id}})
	}
	okTrue := func(w http.ResponseWriter, _ *http.Request, _ string) {
		ctAuthWrite(w, 200, map[string]any{"ok": true, "result": true})
	}
	m.on("POST", h.api+"/sendMessage", sent)
	for _, p := range []string{"sendChatAction", "setMessageReaction", "answerCallbackQuery", "editMessageText", "editMessageReplyMarkup"} {
		m.on("POST", h.api+"/"+p, okTrue)
	}
	m.on("POST", h.api+"/getUpdates", func(w http.ResponseWriter, r *http.Request, _ string) {
		h.mu.Lock()
		h.polls++
		h.mu.Unlock()
		select {
		case b := <-h.batches:
			ctAuthWrite(w, 200, map[string]any{"ok": true, "result": b})
		case <-time.After(300 * time.Millisecond):
			ctAuthWrite(w, 200, map[string]any{"ok": true, "result": []any{}})
		case <-r.Context().Done():
		}
	})
	tg := map[string]any{"enabled": true, "botToken": token, "allowedUserIds": allowed}
	for k, v := range extra {
		tg[k] = v
	}
	ctPatchSettingsUndo(t, c, map[string]any{"telegram": tg})
	deadline := time.Now().Add(30 * time.Second)
	for h.pollCount() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("the bot did not poll: %v", m.take())
		}
		time.Sleep(50 * time.Millisecond)
	}
	m.take()
	return h
}

func (h *tgUpdates) pollCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.polls
}

// update makes one update with a fresh update_id.
func (h *tgUpdates) update(kind string, v map[string]any) map[string]any {
	h.updateID++
	return map[string]any{"update_id": h.updateID, kind: v}
}

// step delivers batch and records the bot's requests once want of them
// (polls aside) arrived and nothing more came for a moment.
func (h *tgUpdates) step(label string, want int, batch ...any) {
	h.t.Helper()
	h.batches <- batch
	var got []ctAuthReq
	deadline := time.Now().Add(30 * time.Second)
	quiet := time.Now()
	for {
		for _, q := range h.m.take() {
			if strings.HasSuffix(q.Path, "/getUpdates") {
				continue
			}
			got = append(got, q)
			quiet = time.Now()
		}
		if len(got) >= want && time.Since(quiet) > 1500*time.Millisecond {
			break
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("%s: %d of %d requests: %v", label, len(got), want, got)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(got) != want {
		h.t.Errorf("%s: %d requests, want %d", label, len(got), want)
	}
	for _, q := range got {
		h.lines = append(h.lines, label+" > "+h.norm(q.String()))
	}
	if len(got) == 0 {
		h.lines = append(h.lines, label+" > (nothing)")
	}
}

func (h *tgUpdates) record(line string) { h.lines = append(h.lines, line) }

// golden compares the transcript with testdata/<name>.
func (h *tgUpdates) golden(name string) {
	h.t.Helper()
	got := strings.Join(h.lines, "\n") + "\n"
	golden := filepath.Join("testdata", name)
	if os.Getenv("CT_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			h.t.Fatal(err)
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
			h.t.Errorf("line %d:\n got %.2000s\nwant %.2000s", i+1, g, w)
			break
		}
	}
	h.t.Fatalf("differs from %s; got:\n%s", golden, got)
}

// logCount counts the server log's lines matching re ("" log: -1).
func tgLogCount(t *testing.T, re *regexp.Regexp) int {
	t.Helper()
	data := os.Getenv("ALMA_CT_DATA")
	if data == "" {
		return -1
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(data), "server.log"))
	if err != nil {
		t.Fatalf("server log: %v", err)
	}
	return len(re.FindAllIndex(b, -1))
}

// tgSliceInGo is whether a slice runs in Go in this run: go mode, its kill
// switch off.
func tgSliceInGo(env string) bool {
	return os.Getenv("ALMA_CT_SERVER") == "go" && os.Getenv(env) != "1" && os.Getenv("ALMA_NODE_TELEGRAM") != "1"
}

// Slice 1, callback_query routing: inline keyboard presses reach the model
// picker (mp:, ms:, mb, an expired ms:), a press without data or without
// its message is dropped, and a redelivered batch is not handled twice.
func TestCtTelegramUpdatesCallback(t *testing.T) {
	llm := ctLLM(t)
	const chat = 6161
	h := newTGUpdates(t, "654:ct-upd-cb", 991, []any{fmt.Sprint(chat)}, nil)
	_, model := ctProvider(t, h.c, llm, "custom")
	pid := model[:strings.Index(model, ":")]
	pidRe := regexp.MustCompile(regexp.QuoteMeta(pid))
	h.norm = func(s string) string { return ctAuthNormalize(pidRe.ReplaceAllString(s, "<pid>")) }

	from := map[string]any{"id": chat, "is_bot": false, "first_name": "Owner", "username": "ct_owner"}
	msg := map[string]any{"message_id": 500, "date": 1, "chat": map[string]any{"id": chat, "type": "private"}}
	cb := func(id, data string, withMsg bool) map[string]any {
		q := map[string]any{"id": id, "from": from, "chat_instance": "ci"}
		if data != "" {
			q["data"] = data
		}
		if withMsg {
			q["message"] = msg
		}
		return h.update("callback_query", q)
	}

	first := cb("cq-1", "mp:"+pid, true)
	h.step("provider", 2, first)
	h.step("model", 2, cb("cq-2", "ms:"+pid+":0", true))
	s := h.c.get("/api/settings").Want(200).Obj()
	h.record("defaultModel " + pidRe.ReplaceAllString(str(tgGet(s, "telegram", "defaultModel")), "<pid>"))
	h.step("back", 2, cb("cq-3", "mb", true))
	h.step("expired", 1, cb("cq-4", "ms:ct-gone:3", true))
	h.step("dropped", 0, cb("cq-5", "", true), cb("cq-6", "mp:"+pid, false))
	// Telegram redelivers a batch it already gave: the seen set drops it.
	h.step("redelivered", 0, first)
	h.step("after", 2, cb("cq-7", "mp:"+pid, true))
	h.golden("telegram-updates-callback.golden.txt")

	n := tgLogCount(t, regexp.MustCompile(`\[TelegramBrain\] callback_query cq-\d handled in Go`))
	want := 0
	if tgSliceInGo("ALMA_NODE_TG_CALLBACK") {
		want = 5
	}
	if n >= 0 && n != want {
		t.Errorf("%d callbacks handled in Go, want %d", n, want)
	}
}

func tgGet(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// tgStrings is every string in a decoded JSON value, in document order.
func tgStrings(v any, out *[]string) {
	switch x := v.(type) {
	case string:
		*out = append(*out, x)
	case []any:
		for _, e := range x {
			tgStrings(e, out)
		}
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			tgStrings(x[k], out)
		}
	}
}

// tgBetween is the part of the request's strings from start up to end.
func tgBetween(r mockllm.Request, start, end string) (string, bool) {
	var v any
	if json.Unmarshal(r.Body, &v) != nil {
		return "", false
	}
	var ss []string
	tgStrings(v, &ss)
	for _, s := range ss {
		i := strings.Index(s, start)
		if i < 0 {
			continue
		}
		s = s[i:]
		if j := strings.Index(s, end); j >= 0 {
			s = s[:j]
		}
		return s, true
	}
	return "", false
}

// Slice 2, the group ledger: groupHistory, lastBotReplyTime and the
// owner's @username, persisted in groups/state.json. The bot starts from a
// seeded state.json (a stale entry is dropped), learns the owner's
// username from their message, puts the group's history (with its own
// replies) in front of the turn, treats a follow-up < 2 min after its reply
// as directed, spots an @mention of the owner, and saves the ledger back.
func TestCtTelegramUpdatesLedger(t *testing.T) {
	const (
		group  = -100777
		owner  = 7001
		member = 7002
	)
	pre := newClient(t)
	home := ctSandboxHome(t, pre)
	cfg := filepath.Join(home, ".config", "astra-app")
	statePath := filepath.Join(cfg, "groups", "state.json")
	userPath := filepath.Join(cfg, "USER.md")
	// A save an earlier bot left pending lands within 2 s.
	time.Sleep(2500 * time.Millisecond)
	oldState, stateErr := os.ReadFile(statePath)
	oldUser, userErr := os.ReadFile(userPath)
	t.Cleanup(func() {
		time.Sleep(2500 * time.Millisecond)
		if stateErr == nil {
			_ = os.WriteFile(statePath, oldState, 0o644)
		} else {
			_ = os.Remove(statePath)
		}
		if userErr == nil {
			_ = os.WriteFile(userPath, oldUser, 0o644)
		} else {
			_ = os.Remove(userPath)
		}
	})
	if err := os.MkdirAll(filepath.Dir(statePath), 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	seed := fmt.Sprintf(`{"lastBotReplyTime": {}, "groupHistory": {"%d": [
  {"from": "Old", "text": "ct-ledger-stale", "isBot": false, "timestamp": %d},
  {"from": "Seed", "text": "ct-ledger-seed", "isBot": false, "timestamp": %d, "messageId": 3}
]}, "ownerUsername": null, "savedAt": "2026-01-01T00:00:00.000Z"}`, group, now-3*60*60*1000, now-60*1000)
	if err := os.WriteFile(statePath, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userPath, []byte(fmt.Sprintf("---\nname: CT Boss\ntelegram_id: \"%d\"\n---\n", owner)), 0o644); err != nil {
		t.Fatal(err)
	}

	llm := ctLLM(t)
	has := func(s string) func(*mockllm.Request) bool {
		return func(r *mockllm.Request) bool { return strings.Contains(string(r.Body), s) }
	}
	llm.On(has(`Answer ONLY \"YES\" or \"NO\"`), mockllm.Reply{Text: "NO"})
	llm.On(has(`Reply with ONLY \"YES\" or \"NO\"`), mockllm.Reply{Text: "NO"})
	llm.On(has("single emoji reaction"), mockllm.Reply{Text: "none"})
	llm.On(has("chat conversation sentiment"), mockllm.Reply{Text: `{"emotion":"neutral","intensity":0.1}`})
	llm.On(tfStream("ct-ledger-follow"), mockllm.Reply{Text: "ct-ledger reply two"})
	llm.On(tfStream("ct-ledger-ask"), mockllm.Reply{Text: "ct-ledger reply one"})

	_, model := ctProvider(t, pre, llm, "custom")
	h := newTGUpdates(t, "655:ct-upd-ledger", 992, []any{fmt.Sprint(owner)}, map[string]any{"defaultModel": model})
	okJSON := func(result any) func(http.ResponseWriter, *http.Request, string) {
		return func(w http.ResponseWriter, _ *http.Request, _ string) {
			ctAuthWrite(w, 200, map[string]any{"ok": true, "result": result})
		}
	}
	h.m.on("POST", h.api+"/getUserProfilePhotos", okJSON(map[string]any{"total_count": 0, "photos": []any{}}))
	h.m.on("POST", h.api+"/getChatMember", okJSON(map[string]any{"status": "member", "user": map[string]any{"id": member, "is_bot": false, "first_name": "Member"}}))
	h.m.on("POST", h.api+"/getChat", okJSON(map[string]any{"id": group, "type": "group", "title": "CT Ledger"}))

	msgID := 60
	say := func(from int, first, username, text string) map[string]any {
		msgID++
		return h.update("message", map[string]any{
			"message_id": msgID, "date": 1, "text": text,
			"chat": map[string]any{"id": group, "type": "group", "title": "CT Ledger"},
			"from": map[string]any{"id": from, "is_bot": false, "first_name": first, "username": username},
		})
	}
	// Only the sends are compared: the profile lookups race them.
	sends := func(label string, want int, batch ...any) {
		t.Helper()
		h.batches <- batch
		var got []string
		deadline := time.Now().Add(30 * time.Second)
		quiet := time.Now()
		for {
			for _, q := range h.m.take() {
				if strings.HasSuffix(q.Path, "/sendMessage") {
					got = append(got, h.norm(q.String()))
					quiet = time.Now()
				}
			}
			if len(got) >= want && time.Since(quiet) > 3*time.Second {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d of %d sends: %v", label, len(got), want, got)
			}
			time.Sleep(50 * time.Millisecond)
		}
		if len(got) != want {
			t.Errorf("%s: %d sends, want %d", label, len(got), want)
		}
		for _, g := range got {
			h.record(label + " > " + g)
		}
		if len(got) == 0 {
			h.record(label + " > (nothing)")
		}
	}

	sends("owner", 0, say(owner, "Boss", "ct_boss", "ct-ledger-hello everyone"))
	sends("ask", 1, say(member, "Member", "ct_member", "alma ct-ledger-ask what did the boss say"))
	sends("follow", 1, say(member, "Member", "ct_member", "@ct_boss ct-ledger-follow are you there"))

	clock := regexp.MustCompile(`\[\d\d:\d\d\] `)
	for _, r := range llm.Requests() {
		if !r.IsGeneration() {
			continue
		}
		if s, ok := tgBetween(r, "Recent group chat:\n", "\n\nNew message from"); ok {
			h.record("detect " + strings.ReplaceAll(s, "\n", " | "))
		}
		if r.Stream {
			if s, ok := tgBetween(r, "⚠️ RECENT GROUP CHAT HISTORY (READ", "---END HISTORY---"); ok {
				lines := strings.Split(s, "\n")
				h.record("turn history " + strings.ReplaceAll(clock.ReplaceAllString(strings.Join(lines[min(2, len(lines)):], "\n"), "[hh:mm] "), "\n", " | "))
			}
		}
	}

	time.Sleep(2500 * time.Millisecond)
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("state.json: %v", err)
	}
	st := regexp.MustCompile(`("timestamp": |"-100777": )\d+`).ReplaceAllString(string(data), "$1<ts>")
	st = regexp.MustCompile(`"savedAt": "[^"]*"`).ReplaceAllString(st, `"savedAt": "<iso>"`)
	for _, l := range strings.Split(strings.TrimRight(st, "\n"), "\n") {
		h.record("state.json " + l)
	}
	h.golden("telegram-updates-ledger.golden.txt")

	inGo := tgSliceInGo("ALMA_NODE_TG_LEDGER")
	goLoads := tgLogCount(t, regexp.MustCompile(`\[TelegramBrain\] group ledger loaded: 0 reply times, 1 group histories`))
	nodeLoads := tgLogCount(t, regexp.MustCompile(`\[TelegramBot\] Loaded state: 0 reply times, 1 group histories`))
	mentions := tgLogCount(t, regexp.MustCompile(`\[TelegramBot\] external message owner_mention from 7002`))
	if goLoads >= 0 {
		if inGo && (goLoads != 1 || nodeLoads != 0) || !inGo && (goLoads != 0 || nodeLoads != 1) {
			t.Errorf("state.json loads: Go %d, Node %d (slice in Go: %v)", goLoads, nodeLoads, inGo)
		}
		if mentions != 1 {
			t.Errorf("%d owner_mention notices, want 1", mentions)
		}
	}
}

// Slice 3, the group detection queue: a member's message that does not
// name the bot waits 1.5 s, then is filtered and classified by the tool
// model (isDirectedAtBot). One aimed at another bot (bob) is dropped with
// no model call, a NO is kept as skipped, and two messages inside the
// debounce go to the classifier as one batch whose YES makes the latest a
// turn. The classifier's request is compared too.
func TestCtTelegramUpdatesDetect(t *testing.T) {
	const (
		group  = -100888
		member = 8102
	)
	pre := newClient(t)
	home := ctSandboxHome(t, pre)
	cfg := filepath.Join(home, ".config", "astra-app")
	statePath := filepath.Join(cfg, "groups", "state.json")
	gsPath := filepath.Join(cfg, "group-settings.json")
	time.Sleep(2500 * time.Millisecond)
	oldState, stateErr := os.ReadFile(statePath)
	oldGS, gsErr := os.ReadFile(gsPath)
	t.Cleanup(func() {
		time.Sleep(2500 * time.Millisecond)
		for _, f := range []struct {
			path string
			data []byte
			err  error
		}{{statePath, oldState, stateErr}, {gsPath, oldGS, gsErr}} {
			if f.err == nil {
				_ = os.WriteFile(f.path, f.data, 0o644)
			} else {
				_ = os.Remove(f.path)
			}
		}
	})
	_ = os.Remove(statePath)
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	// No random participation boost: the classifier alone decides.
	if err := os.WriteFile(gsPath, []byte(`{"defaults":{"randomBoostRate":0}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	llm := ctLLM(t)
	has := func(ss ...string) func(*mockllm.Request) bool {
		return func(r *mockllm.Request) bool {
			for _, s := range ss {
				if !strings.Contains(string(r.Body), s) {
					return false
				}
			}
			return true
		}
	}
	const classifier = `Answer ONLY \"YES\" or \"NO\"`
	llm.On(has(classifier, "ct-detect-two"), mockllm.Reply{Text: " yes."})
	llm.On(has(classifier), mockllm.Reply{Text: "NO"})
	llm.On(has(`Reply with ONLY \"YES\" or \"NO\"`), mockllm.Reply{Text: "NO"})
	llm.On(has("single emoji reaction"), mockllm.Reply{Text: "none"})
	llm.On(has("chat conversation sentiment"), mockllm.Reply{Text: `{"emotion":"neutral","intensity":0.1}`})
	llm.On(tfStream("ct-detect-two"), mockllm.Reply{Text: "ct-detect reply"})

	_, model := ctProvider(t, pre, llm, "custom")
	mcToolModel(t, pre, model)
	pid := model[:strings.Index(model, ":")]
	pidRe := regexp.MustCompile(regexp.QuoteMeta(pid))
	h := newTGUpdates(t, "656:ct-upd-detect", 993, []any{"8101"}, map[string]any{"defaultModel": model})
	okJSON := func(result any) func(http.ResponseWriter, *http.Request, string) {
		return func(w http.ResponseWriter, _ *http.Request, _ string) {
			ctAuthWrite(w, 200, map[string]any{"ok": true, "result": result})
		}
	}
	h.m.on("POST", h.api+"/getUserProfilePhotos", okJSON(map[string]any{"total_count": 0, "photos": []any{}}))
	h.m.on("POST", h.api+"/getChatMember", okJSON(map[string]any{"status": "member", "user": map[string]any{"id": member, "is_bot": false, "first_name": "Member"}}))
	h.m.on("POST", h.api+"/getChat", okJSON(map[string]any{"id": group, "type": "group", "title": "CT Detect"}))

	msgID := 80
	say := func(text string) map[string]any {
		msgID++
		return h.update("message", map[string]any{
			"message_id": msgID, "date": 1, "text": text,
			"chat": map[string]any{"id": group, "type": "group", "title": "CT Detect"},
			"from": map[string]any{"id": member, "is_bot": false, "first_name": "Member", "username": "ct_member"},
		})
	}
	sends := func(label string, want int, batch ...any) {
		t.Helper()
		h.batches <- batch
		var got []string
		deadline := time.Now().Add(30 * time.Second)
		quiet := time.Now()
		for {
			for _, q := range h.m.take() {
				if strings.HasSuffix(q.Path, "/sendMessage") {
					got = append(got, h.norm(q.String()))
					quiet = time.Now()
				}
			}
			if len(got) >= want && time.Since(quiet) > 4*time.Second {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d of %d sends: %v", label, len(got), want, got)
			}
			time.Sleep(50 * time.Millisecond)
		}
		if len(got) != want {
			t.Errorf("%s: %d sends, want %d", label, len(got), want)
		}
		for _, g := range got {
			h.record(label + " > " + g)
		}
		if len(got) == 0 {
			h.record(label + " > (nothing)")
		}
	}
	classified := func() int {
		n := 0
		for _, r := range llm.Requests() {
			if strings.Contains(string(r.Body), classifier) {
				n++
			}
		}
		return n
	}

	sends("bob", 0, say("hey bob ct-detect-bob are you awake"))
	h.record(fmt.Sprintf("classifier calls %d", classified()))
	sends("no", 0, say("ct-detect-no nice weather today"))
	h.record(fmt.Sprintf("classifier calls %d", classified()))
	sends("batch", 1, say("ct-detect-one anyone here?"), say("ct-detect-two what do you think about rust"))
	h.record(fmt.Sprintf("classifier calls %d", classified()))

	for _, r := range llm.Requests() {
		if !strings.Contains(string(r.Body), classifier) {
			continue
		}
		var body map[string]any
		if err := json.Unmarshal(r.Body, &body); err != nil {
			t.Fatalf("classifier body: %v", err)
		}
		keys := make([]string, 0, len(body))
		for k := range body {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k == "messages" {
				continue
			}
			h.record(fmt.Sprintf("classifier %s %s", k, pidRe.ReplaceAllString(fmt.Sprint(body[k]), "<pid>")))
		}
		msgs, _ := body["messages"].([]any)
		for _, m := range msgs {
			role := str(tgGet(m, "role"))
			content := tgGet(m, "content")
			text, ok := content.(string)
			if !ok {
				b, _ := json.Marshal(content)
				text = string(b)
			}
			if role == "system" {
				text = fmt.Sprintf("<%d chars>", len(text))
			}
			h.record("classifier " + role + " " + strings.ReplaceAll(text, "\n", " | "))
		}
	}
	h.golden("telegram-updates-detect.golden.txt")

	inGo := tgSliceInGo("ALMA_NODE_TG_DETECT") && os.Getenv("ALMA_NODE_TG_LEDGER") != "1"
	goLogs := tgLogCount(t, regexp.MustCompile(`\[TelegramBrain\] Debounced detection: \d+ messages from group -100888`))
	nodeLogs := tgLogCount(t, regexp.MustCompile(`\[TelegramBot\] Debounced detection: \d+ messages from group -100888`))
	goBob := tgLogCount(t, regexp.MustCompile(`\[TelegramBrain\] Skipping detection — message appears directed at another bot`))
	if goLogs >= 0 {
		if inGo && (goLogs != 2 || nodeLogs != 0 || goBob != 1) || !inGo && (goLogs != 0 || nodeLogs != 2 || goBob != 0) {
			t.Errorf("detections: Go %d, Node %d, Go bob skips %d (slice in Go: %v)", goLogs, nodeLogs, goBob, inGo)
		}
	}
}

// Slice 4, sentiment, reactions and stickers: a group message gets a
// passive reaction (the first emoji of the tool model's answer) and, 5 s
// later, the chat's emotion file; a reaction in another group is followed,
// one inside the shared 30 s cooldown and the bot's own are not; a sticker
// of a new set is indexed into stickers/index.json once, a known set is not
// fetched.
func TestCtTelegramUpdatesSentiment(t *testing.T) {
	const (
		group  = -100777
		other  = -100778
		member = 8202
		botID  = 994
	)
	pre := newClient(t)
	home := ctSandboxHome(t, pre)
	cfg := filepath.Join(home, ".config", "astra-app")
	emotionPath := filepath.Join(cfg, "emotions", "context", fmt.Sprintf("%d.md", group))
	indexPath := filepath.Join(cfg, "stickers", "index.json")
	gsPath := filepath.Join(cfg, "group-settings.json")
	statePath := filepath.Join(cfg, "groups", "state.json")
	time.Sleep(2500 * time.Millisecond)
	type saved struct {
		path string
		data []byte
		err  error
	}
	var backups []saved
	for _, p := range []string{emotionPath, indexPath, gsPath, statePath} {
		data, err := os.ReadFile(p)
		backups = append(backups, saved{p, data, err})
	}
	t.Cleanup(func() {
		time.Sleep(6 * time.Second) // a pending emotion analysis and state save land first
		for _, f := range backups {
			if f.err == nil {
				_ = os.WriteFile(f.path, f.data, 0o644)
			} else {
				_ = os.Remove(f.path)
			}
		}
	})
	_ = os.Remove(statePath)
	_ = os.Remove(emotionPath)
	for _, d := range []string{cfg, filepath.Dir(indexPath)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Every message is considered for a reaction; the classifier alone decides replies.
	if err := os.WriteFile(gsPath, []byte(`{"defaults":{"randomBoostRate":0,"reactionRate":1}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(indexPath, []byte(`{"known_set":[{"emoji":"🙂","file_id":"k1"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	llm := ctLLM(t)
	has := func(ss ...string) func(*mockllm.Request) bool {
		return func(r *mockllm.Request) bool {
			for _, s := range ss {
				if !strings.Contains(string(r.Body), s) {
					return false
				}
			}
			return true
		}
	}
	const (
		passive = "you react with a SINGLE emoji"
		follow  = "Someone just reacted to a message with an emoji"
		emotion = "You analyze chat conversation sentiment"
	)
	llm.On(has(`Answer ONLY \"YES\" or \"NO\"`), mockllm.Reply{Text: "NO"})
	llm.On(has(`Reply with ONLY \"YES\" or \"NO\"`), mockllm.Reply{Text: "NO"})
	llm.On(has(passive), mockllm.Reply{Text: " ❤️!\n"})
	llm.On(has(follow), mockllm.Reply{Text: "🎉"})
	llm.On(has(emotion), mockllm.Reply{Text: "amused | 0x7 |ct reason|tail\nignored|1|x"})

	_, model := ctProvider(t, pre, llm, "custom")
	mcToolModel(t, pre, model)
	h := newTGUpdates(t, "657:ct-upd-sentiment", botID, []any{"8201"}, map[string]any{"defaultModel": model})
	okJSON := func(result any) func(http.ResponseWriter, *http.Request, string) {
		return func(w http.ResponseWriter, _ *http.Request, _ string) {
			ctAuthWrite(w, 200, map[string]any{"ok": true, "result": result})
		}
	}
	h.m.on("POST", h.api+"/getUserProfilePhotos", okJSON(map[string]any{"total_count": 0, "photos": []any{}}))
	h.m.on("POST", h.api+"/getChatMember", okJSON(map[string]any{"status": "member", "user": map[string]any{"id": member, "is_bot": false, "first_name": "Member"}}))
	h.m.on("POST", h.api+"/getChat", okJSON(map[string]any{"id": group, "type": "group", "title": "CT Sentiment"}))
	h.m.on("GET", h.api+"/getStickerSet", okJSON(map[string]any{"name": "ct_set", "stickers": []any{
		map[string]any{"emoji": "😀", "file_id": "s1", "is_animated": false, "is_video": false, "width": 512},
		map[string]any{"file_id": "s2", "is_video": true},
	}}))

	now := time.Now().Unix()
	msgID := 90
	chat := map[string]any{"id": group, "type": "group", "title": "CT Sentiment"}
	from := map[string]any{"id": member, "is_bot": false, "first_name": "Member", "username": "ct_member"}
	say := func(extra map[string]any) map[string]any {
		msgID++
		m := map[string]any{"message_id": msgID, "date": now, "chat": chat, "from": from}
		for k, v := range extra {
			m[k] = v
		}
		return h.update("message", m)
	}
	react := func(chatID, userID int, emoji string) map[string]any {
		return h.update("message_reaction", map[string]any{
			"chat": map[string]any{"id": chatID, "type": "group"}, "message_id": 91, "date": now,
			"user":         map[string]any{"id": userID, "is_bot": userID == botID, "first_name": "Reactor"},
			"old_reaction": []any{}, "new_reaction": []any{map[string]any{"type": "emoji", "emoji": emoji}},
		})
	}
	// sees records the reactions and sticker-set fetches a batch causes.
	sees := func(label string, want int, batch ...any) {
		t.Helper()
		h.batches <- batch
		var got []string
		deadline := time.Now().Add(30 * time.Second)
		quiet := time.Now()
		for {
			for _, q := range h.m.take() {
				if strings.HasSuffix(q.Path, "/setMessageReaction") || strings.HasSuffix(q.Path, "/getStickerSet") || strings.HasSuffix(q.Path, "/sendMessage") {
					got = append(got, h.norm(q.String()))
					quiet = time.Now()
				}
			}
			if len(got) >= want && time.Since(quiet) > 4*time.Second {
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
		for _, g := range got {
			h.record(label + " > " + g)
		}
		if len(got) == 0 {
			h.record(label + " > (nothing)")
		}
	}
	isoRe := regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z`)
	waitFile := func(label, path string) {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for {
			if data, err := os.ReadFile(path); err == nil {
				h.record(label + " " + strings.ReplaceAll(isoRe.ReplaceAllString(string(data), "<iso>"), "\n", " | "))
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %s was not written", label, path)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	prompts := func(marker string) {
		for _, r := range llm.Requests() {
			if !strings.Contains(string(r.Body), marker) {
				continue
			}
			var body map[string]any
			if err := json.Unmarshal(r.Body, &body); err != nil {
				t.Fatalf("%s body: %v", marker, err)
			}
			msgs, _ := body["messages"].([]any)
			for _, m := range msgs {
				if role := str(tgGet(m, "role")); role != "system" {
					lines := strings.Split(fmt.Sprint(tgGet(m, "content")), "\n")
					if marker == emotion {
						// One batch's updates are handled concurrently (handleUpdate is
						// not awaited), so the stickers reach the history in any order.
						sort.Strings(lines)
					}
					h.record(fmt.Sprintf("%.12s max_tokens %v %s %s", marker, body["max_tokens"], role, strings.Join(lines, " | ")))
				}
			}
		}
	}

	sees("passive", 1, say(map[string]any{"text": "ct-senti-one that was hilarious"}))
	waitFile("emotion", emotionPath)
	sees("reactions", 1, react(other, botID, "👍"), react(other, member, "👍"), react(group, member, "😂"))
	sees("stickers", 1,
		say(map[string]any{"sticker": map[string]any{"file_id": "x1", "file_unique_id": "u1", "emoji": "😀", "set_name": "ct_set", "type": "regular", "width": 512, "height": 512, "is_animated": true, "is_video": false}}),
		say(map[string]any{"sticker": map[string]any{"file_id": "x2", "file_unique_id": "u2", "emoji": "😀", "set_name": "ct_set", "type": "regular", "width": 512, "height": 512, "is_animated": true, "is_video": false}}),
		say(map[string]any{"sticker": map[string]any{"file_id": "x3", "file_unique_id": "u3", "emoji": "🙂", "set_name": "known_set", "type": "regular", "width": 512, "height": 512, "is_animated": true, "is_video": false}}))
	waitFile("index", indexPath)
	// The stickers' emotion analysis, 5 s after the last of them.
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		n := 0
		for _, r := range llm.Requests() {
			if strings.Contains(string(r.Body), emotion) {
				n++
			}
		}
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d emotion analyses, want 2", n)
		}
	}
	time.Sleep(time.Second)
	prompts(passive)
	prompts(follow)
	prompts(emotion)
	h.golden("telegram-updates-sentiment.golden.txt")

	inGo := tgSliceInGo("ALMA_NODE_TG_SENTIMENT") && os.Getenv("ALMA_NODE_TG_DETECT") != "1" && os.Getenv("ALMA_NODE_TG_LEDGER") != "1"
	for _, l := range []string{`Passive reaction: "ct-senti-one that was hilarious" → ❤️`, `Follow reaction \(AI\): Reactor reacted 👍 → Alma reacts 🎉 on msg:91`,
		`Emotion for -100777: amused \(7/10\) — ct reason\|tail`, `Auto-indexed sticker set: ct_set \(2 stickers\)`} {
		goN := tgLogCount(t, regexp.MustCompile(`\[TelegramBrain\] `+l))
		nodeN := tgLogCount(t, regexp.MustCompile(`\[TelegramBot\] `+l))
		if goN < 0 {
			break
		}
		if inGo && (goN < 1 || nodeN != 0) || !inGo && (goN != 0 || nodeN < 1) {
			t.Errorf("%s: Go %d, Node %d (slice in Go: %v)", l, goN, nodeN, inGo)
		}
	}
}
