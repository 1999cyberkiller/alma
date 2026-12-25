package telegrambridge

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// A group message's words reach the history, the group log and state.json
// as sent: formatting entities, captions, an @mention of the bot and rich
// messages (Bot API 10.1, words only in rich_message) never turn them into
// "[media]" (X: @Orz_C). Only media without a caption is "[media]".
func TestGroupHistoryKeepsMessageText(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".config", "astra-app"), 0o755); err != nil {
		t.Fatal(err)
	}
	rig := &ownedRig{settings: `{"telegram":{"enabled":true,"botToken":"tok1","ownerId":"7"}}`}
	rt := &rtLog{}
	send := &sendRec{reply: func(string) (any, error) {
		return parsed(t, `{"ok":true,"result":{"message_id":500}}`), nil
	}}
	s := New(rig.cfg(t, rt, send))
	s.Boot()
	b := s.owned()
	if b == nil || !b.groupInGo() || !s.groupMediaInGo() {
		s.Close()
		t.Fatal("no owned bot, or its group branch / group media is not Go's")
	}

	const chat = `"chat":{"id":-1001234,"type":"supergroup","title":"测试群"}`
	const amy = `"from":{"id":8,"is_bot":false,"first_name":"Amy","username":"amy","language_code":"zh-hans"}`
	cases := []struct {
		name, update, want string
	}{
		{"plain text",
			`{"update_id":1,"message":{"message_id":11,"date":1765300000,` + chat + `,` + amy + `,"text":"今天天气不错"}}`,
			"今天天气不错"},
		{"bold, url, mention and bot_command entities",
			`{"update_id":2,"message":{"message_id":12,"date":1765300001,` + chat + `,` + amy + `,"text":"/status 看看重点 https://t.me/alma_test @someone","entities":[{"offset":0,"length":7,"type":"bot_command"},{"offset":10,"length":2,"type":"bold"},{"offset":13,"length":22,"type":"url"},{"offset":36,"length":8,"type":"mention"}],"link_preview_options":{"is_disabled":true}}}`,
			"/status 看看重点 https://t.me/alma_test @someone"},
		{"text_link and custom emoji entities, every character \\u-escaped as the Bot API sends it",
			`{"update_id":3,"message":{"message_id":13,"date":1765300002,` + chat + `,` + amy + `,"text":"\u770b\u8fd9\u4e2a\u94fe\u63a5 \ud83d\ude00","entities":[{"offset":0,"length":5,"type":"text_link","url":"https://example.com/a"},{"offset":6,"length":2,"type":"custom_emoji","custom_emoji_id":"5368324170671202286"}]}}`,
			"看这个链接 😀"},
		{"photo with caption and caption entities",
			`{"update_id":4,"message":{"message_id":14,"date":1765300003,` + chat + `,` + amy + `,"photo":[{"file_id":"ph-s","file_unique_id":"u1","width":90,"height":90,"file_size":1000},{"file_id":"ph-l","file_unique_id":"u2","width":1280,"height":1280,"file_size":90000}],"caption":"日落 #sunset 很美","caption_entities":[{"offset":3,"length":7,"type":"hashtag"},{"offset":11,"length":2,"type":"italic"}]}}`,
			"日落 #sunset 很美"},
		{"document with caption",
			`{"update_id":5,"message":{"message_id":15,"date":1765300004,` + chat + `,` + amy + `,"document":{"file_id":"doc-1","file_unique_id":"u3","file_name":"notes.pdf","mime_type":"application/pdf","file_size":2048},"caption":"会议纪要请看"}}`,
			"会议纪要请看"},
		{"forwarded text, a reply",
			`{"update_id":6,"message":{"message_id":16,"date":1765300005,` + chat + `,` + amy + `,"forward_origin":{"type":"user","date":1765200000,"sender_user":{"id":31,"is_bot":false,"first_name":"Bob"}},"reply_to_message":{"message_id":11,"date":1765300000,` + chat + `,"from":{"id":31,"is_bot":false,"first_name":"Bob"},"text":"原消息"},"text":"转发的内容","entities":[{"offset":0,"length":2,"type":"underline"}]}}`,
			"转发的内容"},
		{"an @mention of the bot",
			`{"update_id":7,"message":{"message_id":17,"date":1765300006,` + chat + `,` + amy + `,"text":"@AlmaBot 帮我总结一下","entities":[{"offset":0,"length":8,"type":"mention"}]}}`,
			"@AlmaBot 帮我总结一下"},
		{"photo without a caption",
			`{"update_id":8,"message":{"message_id":18,"date":1765300007,` + chat + `,` + amy + `,"photo":[{"file_id":"ph-2","file_unique_id":"u4","width":800,"height":600}]}}`,
			"[media]"},
		// Rich messages (Bot API 10.1): the words are only in rich_message.
		{"rich message: a paragraph with bold, url and mention rich texts",
			`{"update_id":9,"message":{"message_id":19,"date":1765300008,` + chat + `,` + amy + `,"rich_message":{"blocks":[{"type":"paragraph","text":["今天的",{"type":"bold","text":"重点"},"：",{"type":"url","text":"https://t.me/alma_test","url":"https://t.me/alma_test"}," ",{"type":"mention","text":"@someone","username":"someone"}," ",{"type":"custom_emoji","custom_emoji_id":"5368324170671202286","alternative_text":"😀"}]}]}}}`,
			"今天的重点：https://t.me/alma_test @someone 😀"},
		{"rich message: a heading and a list",
			`{"update_id":10,"message":{"message_id":20,"date":1765300009,` + chat + `,` + amy + `,"rich_message":{"blocks":[{"type":"heading","text":{"type":"italic","text":"周报"},"size":2},{"type":"list","items":[{"label":"1.","blocks":[{"type":"paragraph","text":"完成 A"}]},{"label":"2.","blocks":[{"type":"paragraph","text":["开始 ",{"type":"code","text":"B"}]}]}]},{"type":"divider"}]}}}`,
			"周报\n1. 完成 A\n2. 开始 B"},
		{"rich message: a photo block with a caption",
			`{"update_id":11,"message":{"message_id":21,"date":1765300010,` + chat + `,` + amy + `,"rich_message":{"blocks":[{"type":"paragraph","text":"看图"},{"type":"photo","photo":[{"file_id":"rp-1","file_unique_id":"u5","width":800,"height":600}],"caption":{"text":["夕阳 ",{"type":"hashtag","text":"#sunset"}]}}]}}}`,
			"看图\n[photo] 夕阳 #sunset"},
		{"rich message: an @mention of the bot, replying to a rich message",
			`{"update_id":12,"message":{"message_id":22,"date":1765300011,` + chat + `,` + amy + `,"reply_to_message":{"message_id":19,"date":1765300008,` + chat + `,"from":{"id":31,"is_bot":false,"first_name":"Bob"},"rich_message":{"blocks":[{"type":"paragraph","text":"原来的富文本消息"}]}},"rich_message":{"blocks":[{"type":"paragraph","text":[{"type":"mention","text":"@AlmaBot","username":"AlmaBot"}," 帮我看看这个"]}]}}}`,
			"@AlmaBot 帮我看看这个"},
	}
	var dmu sync.Mutex
	var delivered []string
	b.deliverHook = func(m inboundMessage) {
		dmu.Lock()
		delivered = append(delivered, m.text)
		dmu.Unlock()
	}
	for _, c := range cases {
		b.ownedUpdate(b.ctx, parsed(t, c.update))
	}
	lastID := float64(10 + len(cases))
	// The bot was asked, and its turn has the words and the rich message it
	// replies to.
	dmu.Lock()
	turn := strings.Join(delivered, "\n")
	dmu.Unlock()
	for _, w := range []string{"帮我看看这个", "原来的富文本消息", "帮我总结一下"} {
		if !strings.Contains(turn, w) {
			t.Errorf("no %q in the turns the bot got: %q", w, turn)
		}
	}
	b.mu.Lock()
	for _, tm := range b.det.timers {
		tm.Stop()
	}
	b.mu.Unlock()

	// The history (what a turn and state.json are made of).
	view := s.ledger().op(obj("call", "view", "chatId", float64(-1001234))).(*jsonx.Object)
	hist := view.Val("history").([]any)
	if len(hist) != 1 {
		t.Fatalf("history %s", jsonx.MarshalString(view))
	}
	entries := hist[0].([]any)[1].([]any)
	byID := map[float64]string{}
	for _, e := range entries {
		o := e.(*jsonx.Object)
		id, _ := o.Val("messageId").(float64)
		byID[id], _ = o.Val("text").(string)
	}
	for i, c := range cases {
		got, ok := byID[float64(11+i)]
		if !ok {
			t.Errorf("%s: not in the history %s", c.name, jsonx.MarshalString(view))
			continue
		}
		if c.want == "[media]" {
			if !strings.HasPrefix(got, "[media]") {
				t.Errorf("%s: history %q, want [media]", c.name, got)
			}
		} else if got != c.want && !strings.HasPrefix(got, c.want+" [") {
			t.Errorf("%s: history %q, want %q", c.name, got, c.want)
		}
	}

	// The group log.
	logs, _ := filepath.Glob(filepath.Join(home, ".config", "astra-app", "groups", "-1001234_*.log"))
	if len(logs) != 1 {
		t.Fatalf("group logs %v", logs)
	}
	raw, err := os.ReadFile(logs[0])
	if err != nil {
		t.Fatal(err)
	}
	log := string(raw)
	for i, c := range cases {
		tag := "[msg:" + jsonx.FormatNumber(float64(11+i)) + "] [Amy]: " + strings.ReplaceAll(c.want, "\n", " ")
		if !strings.Contains(log, tag) {
			t.Errorf("%s: no %q in the group log:\n%s", c.name, tag, log)
		}
	}

	// state.json, once the ledger is saved.
	s.Close()
	deadline := time.Now().Add(3 * time.Second)
	var state string
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(filepath.Join(home, ".config", "astra-app", "groups", "state.json")); err == nil {
			state = string(raw)
			if strings.Contains(state, `"messageId": `+jsonx.FormatNumber(lastID)) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, c := range cases {
		if c.want == "[media]" {
			continue
		}
		if !strings.Contains(state, jsonx.MarshalString(c.want)) {
			t.Errorf("%s: %q not in state.json:\n%s", c.name, c.want, state)
		}
	}
}
