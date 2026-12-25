package feishubridge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func parseObj(t *testing.T, s string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		t.Fatalf("not an object: %s", s)
	}
	return o
}

// fakeRT is Node's /__alma_go/feishu-rt: it records every bot call and
// answers sendMessageWithOutcome with outcomes in turn.
type fakeRT struct {
	mu       sync.Mutex
	calls    []string
	outcomes []string
	settings string
	topic    string // the threadId a sendMessageWithOutcome reply landed in
}

func (f *fakeRT) rt(_ context.Context, body *jsonx.Object) (*jsonx.Object, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	call := str(body.Val("call"))
	args, _ := jsonx.AsObject(body.Val("args"))
	var result any
	if call == "bot" {
		method := str(args.Val("method"))
		a, _ := args.Val("args").([]any)
		f.calls = append(f.calls, method+" "+string(jsonx.Marshal(a)))
		switch method {
		case "sendMessage":
			result = "om_1"
		case "sendMessageWithOutcome":
			d := "sent"
			if len(f.outcomes) > 0 {
				d, f.outcomes = f.outcomes[0], f.outcomes[1:]
			}
			result = obj("messageId", "om_1", "delivery", d)
			if f.topic != "" {
				result = obj("messageId", "om_1", "delivery", d, "threadId", f.topic)
			}
		}
	} else {
		f.calls = append(f.calls, call)
	}
	return obj("ok", true, "result", result), nil
}

func (f *fakeRT) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls
	f.calls = nil
	return c
}

func newTestBot(t *testing.T, f *fakeRT) *Bot {
	t.Helper()
	// G20: the chat log lines are Go's; they go to a sandbox HOME.
	t.Setenv("HOME", t.TempDir())
	s := New(Config{
		RT: f.rt,
		Settings: func(context.Context) (*jsonx.Object, error) {
			if f.settings == "" {
				return jsonx.NewObject(), nil
			}
			return parseObj(t, f.settings), nil
		},
		Logf: t.Logf,
	})
	b := newBot(s, "brain-1", "feishu")
	t.Cleanup(b.cancel)
	return b
}

// A turn's first row (message_added) carries the first text chunk and the
// deltas follow it: the reply is the frame's text plus the deltas, each once.
func TestReplyAssembly(t *testing.T) {
	b := newTestBot(t, &fakeRT{})
	g := &gen{channelID: "oc_1", threadID: "t1"}
	b.gens["t1"] = g
	frame := func(s string) {
		b.handleWsMessage(parseObj(t, `{"type":"message_added","data":{"threadId":"t1","id":"a1","message":{"id":"a1","role":"assistant","parts":[{"type":"text","text":"`+s+`"}]}}}`))
	}
	delta := func(s string) {
		b.handleWsMessage(parseObj(t, `{"type":"message_delta","data":{"threadId":"t1","messageId":"a1","deltas":[{"type":"text_append","partType":"text","text":"`+s+`"}]}}`))
	}
	frame("Short ")
	delta("answer ")
	frame("Short answer ")
	delta("from the mock.")
	frame("Short ")
	if g.accumulatedText != "Short answer from the mock." {
		t.Fatalf("got %q", g.accumulatedText)
	}
}

// The first tool call sends what the reply has so far, in the user's topic
// when they wrote in one; the final reply then leaves it out.
func TestEarlySendAndFinalReply(t *testing.T) {
	f := &fakeRT{}
	b := newTestBot(t, f)
	g := &gen{channelID: "oc_1", threadID: "t1", userMessageID: "om_u", isGroupChat: true, inTopic: true}
	b.gens["t1"] = g
	b.handleWsMessage(parseObj(t, `{"type":"message_delta","data":{"threadId":"t1","messageId":"a1","deltas":[
		{"type":"text_append","partType":"text","text":"Looking it up. "},
		{"type":"part_add","part":{"type":"tool-Bash"}},
		{"type":"part_add","part":{"type":"tool-Read"}},
		{"type":"text_append","partType":"text","text":"Found it."}]}}`))
	if g.earlySentText != "Looking it up." || g.toolStatus != 2 {
		t.Fatalf("early %q tools %d", g.earlySentText, g.toolStatus)
	}
	// The early send runs on its own; wait for it.
	for i := 0; ; i++ {
		f.mu.Lock()
		n := len(f.calls)
		f.mu.Unlock()
		if n > 0 {
			break
		}
		if i > 200 {
			t.Fatal("no early send")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// No database: the final text is the accumulated text.
	attempted, err := b.deliver(g, "t1")
	if err != nil || !attempted {
		t.Fatalf("deliver: %v %v", attempted, err)
	}
	got := strings.Join(f.take(), "\n")
	want := strings.Join([]string{
		`sendMessage ["oc_1","Looking it up.","om_u",true]`,
		`sendMessageWithOutcome ["oc_1","Found it.","om_u",true]`,
		`tool-result-files`,
	}, "\n")
	if got != want {
		t.Fatalf("calls:\n%s\nwant:\n%s", got, want)
	}
}

// A definite rejection of a reply in a group is retried once, without the
// reply target; an unknown outcome is never resent.
func TestReplyRetry(t *testing.T) {
	for _, tc := range []struct {
		outcome string
		sends   int
	}{{"failed", 2}, {"unknown", 1}, {"sent", 1}} {
		f := &fakeRT{outcomes: []string{tc.outcome}}
		b := newTestBot(t, f)
		g := &gen{channelID: "oc_1", threadID: "t1", userMessageID: "om_u", isGroupChat: true, accumulatedText: "Hi."}
		if _, err := b.deliver(g, "t1"); err != nil {
			t.Fatal(err)
		}
		n := 0
		var last string
		for _, c := range f.take() {
			if strings.HasPrefix(c, "sendMessageWithOutcome") {
				n++
				last = c
			}
		}
		if n != tc.sends {
			t.Fatalf("%s: %d sends", tc.outcome, n)
		}
		if tc.sends == 2 && last != `sendMessageWithOutcome ["oc_1","Hi."]` {
			t.Fatalf("retry %s", last)
		}
	}
}

func TestFilePaths(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "a.png")
	doc := filepath.Join(dir, "b.PDF")
	for _, p := range []string{img, doc} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := &fakeRT{}
	b := newTestBot(t, f)
	g := &gen{channelID: "oc_1", threadID: "t1", accumulatedText: "Here " + img + " and " + doc + " and /no/such.csv done"}
	if _, err := b.deliver(g, "t1"); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(f.take(), "\n")
	want := strings.Join([]string{
		`sendMessageWithOutcome ["oc_1","Here and and done"]`,
		`sendPhoto ["oc_1",` + string(jsonx.Marshal(img)) + `]`,
		`sendFile ["oc_1",` + string(jsonx.Marshal(doc)) + `]`,
		`tool-result-files`,
	}, "\n")
	if got != want {
		t.Fatalf("calls:\n%s\nwant:\n%s", got, want)
	}
}

// In a topic the attachments are replies to the user's message, like the
// text: sent to the chat they went to the group (a new topic in a topic
// group) while the text stayed in the topic (Discord: smithereens).
func TestFilePathsInTopic(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "a.png")
	doc := filepath.Join(dir, "b.xlsx")
	for _, p := range []string{img, doc} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := &fakeRT{}
	b := newTestBot(t, f)
	g := &gen{channelID: "oc_1", threadID: "t1", userMessageID: "om_u", isGroupChat: true, inTopic: true, accumulatedText: "Here " + img + " and " + doc}
	if _, err := b.deliver(g, "t1"); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(f.take(), "\n")
	for _, want := range []string{
		`sendPhoto ["oc_1",` + string(jsonx.Marshal(img)) + `,null,"om_u",true]`,
		`sendFile ["oc_1",` + string(jsonx.Marshal(doc)) + `,null,"om_u",true]`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("calls:\n%s\nwant %s", got, want)
		}
	}
}

func TestSentStatusSuppressed(t *testing.T) {
	f := &fakeRT{}
	b := newTestBot(t, f)
	for _, s := range []string{"(sent)", "已发送.", "*Done*", "（消息已发送）"} {
		if a, err := b.deliver(&gen{channelID: "oc_1", accumulatedText: s}, "t1"); a || err != nil {
			t.Fatalf("%q: %v %v", s, a, err)
		}
	}
	if c := f.take(); len(c) != 0 {
		t.Fatalf("calls %v", c)
	}
}

func TestSilentReplySuppressed(t *testing.T) {
	f := &fakeRT{}
	b := newTestBot(t, f)
	for _, s := range []string{"NO_REPLY", "  no_reply\n", "`NO_REPLY`", "**NO_REPLY**", "[NO_REPLY]", "SILENT_REPLY"} {
		g := &gen{channelID: "oc_1", threadID: "t1", userMessageID: "om_u", isGroupChat: true, accumulatedText: s}
		if a, err := b.deliver(g, "t1"); a || err != nil {
			t.Fatalf("%q: %v %v", s, a, err)
		}
	}
	if c := f.take(); len(c) != 0 {
		t.Fatalf("expected no bot calls for silent replies, got %v", c)
	}

	// NO_REPLY before a tool call must not be sent as an early acknowledgement.
	g := &gen{channelID: "oc_1", threadID: "t2", userMessageID: "om_u", isGroupChat: true}
	b.gens["t2"] = g
	b.handleWsMessage(parseObj(t, `{"type":"message_delta","data":{"threadId":"t2","messageId":"a1","deltas":[
		{"type":"text_append","partType":"text","text":"NO_REPLY"},
		{"type":"part_add","part":{"type":"tool-Bash"}}]}}`))
	if g.earlySentText != "" {
		t.Fatalf("earlySentText = %q, want empty", g.earlySentText)
	}
	if c := f.take(); len(c) != 0 {
		t.Fatalf("expected no early send for NO_REPLY, got %v", c)
	}
}

func TestGroupEmptyStreamErrorSuppressed(t *testing.T) {
	f := &fakeRT{}
	b := newTestBot(t, f)

	// Group chat suppresses empty-stream retry exhaustion error spam.
	b.gens["t_grp"] = &gen{channelID: "oc_grp", threadID: "t_grp", isGroupChat: true}
	b.handleGenerationError("t_grp", "LLM returned empty response after multiple retries. Please try again.")
	time.Sleep(30 * time.Millisecond)
	if c := f.take(); len(c) != 0 {
		t.Fatalf("expected group empty-stream error to be suppressed, got %v", c)
	}

	// DM still surfaces empty-stream errors.
	b.gens["t_dm"] = &gen{channelID: "oc_dm", threadID: "t_dm", isGroupChat: false}
	b.handleGenerationError("t_dm", "LLM returned empty response after multiple retries. Please try again.")
	for i := 0; i < 100 && len(f.calls) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if c := f.take(); len(c) != 1 || !strings.Contains(c[0], "LLM returned empty response") {
		t.Fatalf("expected DM empty-stream error to be delivered, got %v", c)
	}

	// Real provider errors in group chats are still surfaced.
	b.gens["t_auth"] = &gen{channelID: "oc_grp", threadID: "t_auth", isGroupChat: true}
	b.handleGenerationError("t_auth", "Error: 401 Unauthorized")
	for i := 0; i < 100 && len(f.calls) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if c := f.take(); len(c) != 1 || !strings.Contains(c[0], "401 Unauthorized") {
		t.Fatalf("expected group auth error to be delivered, got %v", c)
	}
}

func TestPlatformHintIncludesGroupSilentReplyOnlyForGroups(t *testing.T) {
	b := newTestBot(t, &fakeRT{})
	home := t.TempDir()
	grp := b.platformHint("oc_grp", true, home)
	if !strings.Contains(grp, "GROUP SILENT REPLY") || !strings.Contains(grp, "NO_REPLY") {
		t.Fatalf("group platformHint missing silent reply instruction:\n%s", grp)
	}
	dm := b.platformHint("oc_dm", false, home)
	if strings.Contains(dm, "GROUP SILENT REPLY") {
		t.Fatalf("DM platformHint should not include GROUP SILENT REPLY:\n%s", dm)
	}
}

func TestSummarizeError(t *testing.T) {
	for in, want := range map[string]string{
		"":                                       "生成失败",
		"\n  Boom happened\n    at foo (x.js:1)": "Boom happened",
		"   at only.js\n":                        "at only.js",
		"Error: 401 Unauthorized":                "Error: 401 Unauthorized\n💡 模型提供商登录已失效，请在 Alma 设置 → 模型提供商 中重新登录。",
		strings.Repeat("长", 600):                 strings.Repeat("长", 500),
	} {
		if got := summarizeError(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestCommands(t *testing.T) {
	f := &fakeRT{settings: `{"feishu":{"defaultModel":"p:m"},"lark":{"defaultModel":"p:l"}}`}
	b := newTestBot(t, f)
	b.handleCommand("oc_1", "ou_1", "help", "", false)
	b.handleCommand("oc_1", "ou_1", "model", "", false)
	b.handleCommand("oc_1", "ou_1", "stop", "", false)
	b.gens["t1"] = &gen{channelID: "oc_1", threadID: "t1"}
	b.handleCommand("oc_1", "ou_1", "stop", "", false)
	got := f.take()
	want := []string{
		"sendMessage " + string(jsonx.Marshal([]any{"oc_1", help})),
		`sendMessage ["oc_1","🤖 当前模型: p:m"]`,
		`sendMessage ["oc_1","当前没有活跃的生成任务"]`,
		`sendMessage ["oc_1","🛑 生成已停止"]`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(b.gens) != 0 {
		t.Fatal("stop left the generation")
	}
	// /new needs the database: it fails with the command's message.
	b.handleCommand("oc_1", "ou_1", "new", "x", false)
	if got := f.take(); len(got) != 1 || got[0] != `sendMessage ["oc_1","❌ 命令执行失败"]` {
		t.Fatalf("new: %v", got)
	}
}

func TestMappingUserID(t *testing.T) {
	if mappingUserID(false, "ou_1", "t") != "ou_1" || mappingUserID(true, "ou_1", "omt_1") != "group:topic:omt_1" || mappingUserID(true, "ou_1", "") != "group" {
		t.Fatal("mappingUserID")
	}
}

// G20: the reply's chat log line is Go's: feishu_<chat>_<date>.log, the
// bot as [Alma]; ALMA_NODE_FS_LOG=1 hands it back to Node.
func TestChatLogInGo(t *testing.T) {
	f := &fakeRT{}
	b := newTestBot(t, f)
	g := &gen{channelID: "oc_9", threadID: "t1", accumulatedText: "Two\nlines."}
	if _, err := b.deliver(g, "t1"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.take(), "\n"); got != "sendMessageWithOutcome [\"oc_9\",\"Two\\nlines.\"]\ntool-result-files" {
		t.Fatalf("calls:\n%s", got)
	}
	names, _ := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".config", "astra-app", "groups", "feishu_oc_9_*.log"))
	if len(names) != 1 {
		t.Fatalf("logs %v", names)
	}
	data, _ := os.ReadFile(names[0])
	if line := string(data); len(line) < 11 || line[10:] != " [Alma]: Two lines.\n" {
		t.Fatalf("line %q", line)
	}
	t.Setenv(EnvNodeLog, "1")
	g = &gen{channelID: "oc_9", threadID: "t2", accumulatedText: "Another reply."}
	if _, err := b.deliver(g, "t2"); err != nil {
		t.Fatal(err)
	}
	if got := f.take(); len(got) == 0 || got[0] != "chat-log" {
		t.Fatalf("switch: %v", got)
	}
}

// Discord: SleepyJoe — "@所有人" in a group reached the bot as "@_all 测试"
// with no mention of the bot, so it never answered.
func TestGroupAddressedAtAll(t *testing.T) {
	cases := []struct {
		ms   []mention
		text string
		want bool
	}{
		{nil, "@_all 测试", true},
		{nil, "测试", false},
		{nil, "ask alma", true},
		{[]mention{{openID: "ou_bot"}}, "@_user_1 hi", true},
		{[]mention{{openID: "ou_other", name: "Bob"}}, "@_user_1 hi", false},
	}
	for _, c := range cases {
		if got := groupAddressed(c.ms, "ou_bot", c.text); got != c.want {
			t.Errorf("groupAddressed(%v, %q) = %v, want %v", c.ms, c.text, got, c.want)
		}
	}
	v, err := jsonx.Parse([]byte(`{"content":[[{"tag":"at","user_id":"all","user_name":"所有人"},{"tag":"text","text":"测试"}]]}`))
	if err != nil {
		t.Fatal(err)
	}
	post, _ := jsonx.AsObject(v)
	text, _ := extractPostContent(post)
	if text != "@_all 测试" || !groupAddressed(nil, "ou_bot", text) {
		t.Errorf("rich-text @所有人 = %q, want it to address the bot", text)
	}
}
