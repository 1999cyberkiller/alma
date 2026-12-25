package telegrambridge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

type sendRec struct {
	mu    sync.Mutex
	calls []string
	reply func(method string) (any, error)
}

func (r *sendRec) send(_ context.Context, brain, method string, body []byte) (any, error) {
	r.mu.Lock()
	r.calls = append(r.calls, brain+" "+method+" "+string(body))
	r.mu.Unlock()
	return r.reply(method)
}

func (r *sendRec) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.calls
	r.calls = nil
	return out
}

func parsed(t *testing.T, s string) any {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// G13d: the brain's sends, composed as TelegramBot's methods compose them.
func TestGoBotCallG13d(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	rec := &sendRec{reply: func(method string) (any, error) {
		if method == "sendMessage" {
			return parsed(t, `{"ok":true,"result":{"message_id":77}}`), nil
		}
		return parsed(t, `{"ok":true,"result":true}`), nil
	}}
	s := New(Config{Logf: func(string, ...any) {}, Send: rec.send})
	b := newBot(s, "br")
	long := strings.Repeat("é", 4100) + "\n"
	cases := []struct {
		method string
		args   []any
		want   string // "" : Node's
		result string
	}{
		{"sendMessage", []any{int64(5), "hi\nthere", nil, int64(9), nil}, `br sendMessage {"chat_id":5,"text":"hi\nthere","reply_parameters":{"message_id":9}}`, "77"},
		{"sendMessage", []any{int64(5), long, nil, nil, int64(3)}, `br sendMessage {"chat_id":5,"text":"` + strings.Repeat("é", 4096) + `","message_thread_id":3}`, "77"},
		{"sendMessage", []any{int64(-100), "group", nil, nil, nil}, `br sendMessage {"chat_id":-100,"text":"group"}`, "77"},
		{"sendMessage", []any{int64(5), "md", "MarkdownV2", nil, nil}, `br sendMessage {"chat_id":5,"text":"md","parse_mode":"MarkdownV2"}`, "77"},
		{"sendMessageWithInlineKeyboard", []any{int64(5), "pick", []any{[]any{obj("text", "a", "callback_data", "mp:a")}}}, `br sendMessage {"chat_id":5,"text":"pick","reply_markup":{"inline_keyboard":[[{"text":"a","callback_data":"mp:a"}]]}}`, "77"},
		{"sendMessageWithInlineKeyboard", []any{int64(-5), "pick", []any{}}, `br sendMessage {"chat_id":-5,"text":"pick","reply_markup":{"inline_keyboard":[]}}`, "77"},
		{"editMessageWithInlineKeyboard", []any{int64(-5), int64(8), "t", []any{}}, `br editMessageText {"chat_id":-5,"message_id":8,"text":"t","reply_markup":{"inline_keyboard":[]}}`, "true"},
		{"answerCallbackQuery", []any{"cq", nil}, `br answerCallbackQuery {"callback_query_id":"cq"}`, "null"},
		{"answerCallbackQuery", []any{"cq", "No"}, `br answerCallbackQuery {"callback_query_id":"cq","text":"No"}`, "null"},
		{"sendChatAction", []any{int64(5), "typing", nil}, `br sendChatAction {"chat_id":5,"action":"typing"}`, "null"},
		{"sendChatAction", []any{int64(-5), "typing", int64(4)}, `br sendChatAction {"chat_id":-5,"action":"typing","message_thread_id":4}`, "null"},
		{"sendChatAction", []any{int64(-5), "typing", nil}, `br sendChatAction {"chat_id":-5,"action":"typing"}`, "null"},
		{"setReaction", []any{int64(-5), float64(8), "👍"}, `br setMessageReaction {"chat_id":-5,"message_id":8,"reaction":[{"type":"emoji","emoji":"👍"}]}`, "true"},
		{"goFirstGrapheme", []any{"x"}, "", ""},
	}
	for _, c := range cases {
		v, handled, err := b.goBotCall(c.method, c.args)
		calls := rec.take()
		if c.want == "" {
			if handled || len(calls) != 0 {
				t.Fatalf("%s %v: handled in Go %v", c.method, c.args, calls)
			}
			continue
		}
		if !handled || err != nil || len(calls) != 1 || calls[0] != c.want || string(jsonx.Marshal(v)) != c.result {
			t.Fatalf("%s: %v %v %v %s", c.method, handled, err, calls, jsonx.Marshal(v))
		}
	}
	// sendMessage's reply line and lastBotReplyTime.
	day := time.Now().UTC().Format("2006-01-02")
	data, err := os.ReadFile(filepath.Join(home, ".config", "astra-app", "chats", "5_"+day+".log"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 3 || !strings.HasSuffix(lines[0], "] [msg:77] [Alma]: hi there") || !strings.HasSuffix(lines[1], "] [msg:77] [Alma]: "+strings.Repeat("é", 500)) || !strings.HasSuffix(lines[2], "] [msg:77] [Alma]: md") {
		t.Fatalf("chat log %q", lines)
	}
	if _, ok := s.ledger().lastReply[5]; !ok {
		t.Fatal("no lastBotReply")
	}

	// Failures: Node's answers.
	rec.reply = func(string) (any, error) { return nil, errors.New("fetch failed") }
	if v, h, err := b.goBotCall("setReaction", []any{int64(5), int64(1), "x"}); !h || err != nil || v != false {
		t.Fatalf("setReaction failed: %v %v %v", v, h, err)
	}
	if _, h, err := b.goBotCall("sendChatAction", []any{int64(5), "typing", nil}); !h || err != nil {
		t.Fatalf("sendChatAction failed: %v %v", h, err)
	}
	if _, h, err := b.goBotCall("sendMessage", []any{int64(5), "x", nil, nil, nil}); !h || err == nil {
		t.Fatalf("sendMessage failed: %v %v", h, err)
	}
	rec.reply = func(string) (any, error) { return parsed(t, `{"ok":false,"description":"Bad"}`), nil }
	if v, h, err := b.goBotCall("sendMessage", []any{int64(5), "x", nil, nil, nil}); !h || err != nil || v != nil {
		t.Fatalf("sendMessage not ok: %v %v %v", v, h, err)
	}
	if v, h, _ := b.goBotCall("setReaction", []any{int64(5), int64(1), "x"}); !h || v != false {
		t.Fatalf("setReaction not ok: %v", v)
	}
	rec.reply = func(string) (any, error) { return nil, ErrSendDefer }
	if _, h, _ := b.goBotCall("sendChatAction", []any{int64(5), "typing", nil}); h {
		t.Fatal("a deferred send was handled")
	}
	rec.take()

	// Kill switches.
	for _, env := range []string{EnvNodeSend, "ALMA_NODE_CHANNEL_TELEGRAM", "ALMA_NODE_GEN_REGISTRY"} {
		t.Setenv(env, "1")
		if _, h, _ := b.goBotCall("setReaction", []any{int64(5), int64(1), "x"}); h || len(rec.take()) != 0 {
			t.Fatalf("%s: sent from Go", env)
		}
		t.Setenv(env, "")
	}
	for _, env := range []string{EnvNodeLedger, EnvNodeChatLog} {
		t.Setenv(env, "1")
		if _, h, _ := b.goBotCall("sendMessage", []any{int64(5), "x", nil, nil, nil}); h {
			t.Fatalf("%s: sendMessage from Go", env)
		}
		t.Setenv(env, "")
	}
}

// G13f: a group's sends, with the group metadata in Go (its topic, the
// history and the group log), and a rejected parse mode retried as text.
func TestGroupSendsG13f(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ok := `{"ok":true,"result":{"message_id":91}}`
	answers := []string{}
	rec := &sendRec{reply: func(method string) (any, error) {
		if len(answers) > 0 {
			a := answers[0]
			answers = answers[1:]
			return parsed(t, a), nil
		}
		return parsed(t, ok), nil
	}}
	s := New(Config{Logf: func(string, ...any) {}, Send: rec.send})
	b := newBot(s, "br")
	if b.groups == nil {
		t.Fatal("no group metadata in Go")
	}
	b.groups.op(obj("call", "meta", "chatId", float64(-7), "title", "G", "type", "supergroup"))
	b.groups.op(obj("call", "topic", "chatId", float64(-7), "topicId", float64(12)))
	check := func(method string, args []any, want ...string) any {
		t.Helper()
		v, handled, err := b.goBotCall(method, args)
		calls := rec.take()
		if !handled || err != nil || strings.Join(calls, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%s %v: %v %v\n%s", method, args, handled, err, strings.Join(calls, "\n"))
		}
		return v
	}
	check("sendMessage", []any{int64(-7), "a\nb", nil, int64(3), nil}, `br sendMessage {"chat_id":-7,"text":"a\nb","reply_parameters":{"message_id":3},"message_thread_id":12}`)
	check("sendMessage", []any{int64(-7), strings.Repeat("😀", 150), nil, nil, int64(4)}, `br sendMessage {"chat_id":-7,"text":"`+strings.Repeat("😀", 150)+`","message_thread_id":4}`)
	check("sendChatAction", []any{int64(-7), "typing", nil}, `br sendChatAction {"chat_id":-7,"action":"typing","message_thread_id":12}`)
	check("sendMessageWithInlineKeyboard", []any{int64(-7), "k", []any{}, "HTML"}, `br sendMessage {"chat_id":-7,"text":"k","reply_markup":{"inline_keyboard":[]},"parse_mode":"HTML","message_thread_id":12}`)
	check("editMessageWithInlineKeyboard", []any{int64(-7), int64(5), "e", []any{}, "HTML"}, `br editMessageText {"chat_id":-7,"message_id":5,"text":"e","reply_markup":{"inline_keyboard":[]},"parse_mode":"HTML"}`)
	// A rejected parse mode: once more as plain text, nothing logged.
	answers = []string{`{"ok":false,"description":"can't parse"}`, `{"ok":true,"result":{"message_id":92}}`}
	if v := check("sendMessage", []any{int64(-7), "*x", "MarkdownV2", int64(3), nil},
		`br sendMessage {"chat_id":-7,"text":"*x","parse_mode":"MarkdownV2","reply_parameters":{"message_id":3},"message_thread_id":12}`,
		`br sendMessage {"chat_id":-7,"text":"*x","message_thread_id":12}`); v != float64(92) {
		t.Fatalf("retry id %v", v)
	}
	answers = []string{`{"ok":false}`}
	check("sendMessage", []any{int64(-7), "y", nil, nil, nil}, `br sendMessage {"chat_id":-7,"text":"y","message_thread_id":12}`)

	h := s.ledger().recent(-7, 10) // the retried send is not in it (as in Node)
	if len(h) != 2 || h[0].Val("text") != "a\nb" || h[0].Val("from") != "Alma" || h[0].Val("isBot") != true || h[0].Val("messageId") != float64(91) {
		t.Fatalf("history %s", jsonx.Marshal(h))
	}
	if txt := h[1].Val("text").(string); utf16Len(txt) != 200 || !strings.HasSuffix(txt, "😀") {
		t.Fatalf("cut %q", txt)
	}
	if _, ok := s.ledger().lastReply[-7]; !ok {
		t.Fatal("no lastBotReply")
	}
	day := time.Now().UTC().Format("2006-01-02")
	data, err := os.ReadFile(filepath.Join(home, ".config", "astra-app", "groups", "-7_"+day+".log"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 || !strings.HasSuffix(lines[0], "] [msg:91] [Alma (BOT)]: a b") || !strings.Contains(lines[1], "[Alma (BOT)]: 😀") {
		t.Fatalf("group log %q", lines)
	}

	// Without the group metadata in Go a group's sends are Node's.
	t.Setenv(EnvNodeGroup, "1")
	nb := newBot(s, "br2")
	for _, c := range [][]any{{"sendMessage", int64(-7), "x", nil, nil, nil}, {"sendMessageWithInlineKeyboard", int64(-7), "k", []any{}}, {"sendChatAction", int64(-7), "typing", nil}} {
		if _, h, _ := nb.goBotCall(c[0].(string), c[1:]); h || len(rec.take()) != 0 {
			t.Fatalf("%v sent from Go", c)
		}
	}
	if _, h, _ := nb.goBotCall("sendChatAction", []any{int64(-7), "typing", int64(2)}); !h {
		t.Fatal("a given topic is enough")
	}
	rec.take()
}
