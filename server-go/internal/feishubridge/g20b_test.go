package feishubridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/feishu"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The ledger keeps Node's Maps and file: lines stamped and kept 2 h / 50,
// Alma's replies with lastBotReplyTime, the file written as
// JSON.stringify(state, null, 2) with each chat's last 30 lines.
func TestLedgerStateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "groups", "feishu-state.json")
	old := nowMS() - groupHistoryTTLMS - 1000
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, []byte(`{"lastBotReplyTime":{"oc_a":5},"groupHistory":{"oc_a":[{"from":"x","text":"stale","isBot":false,"timestamp":`+jsonx.ToString(float64(old))+`},7,{"from":"y","text":"kept","isBot":false,"timestamp":`+jsonx.ToString(float64(nowMS()))+`}],"oc_b":[{"timestamp":1}]}}`), 0o644)
	l := newLedger(path, t.Logf)
	if v := jsonx.MarshalString(l.view("", false).Val("lastBotReply")); v != `[["oc_a",5]]` {
		t.Fatalf("lastBotReply %s", v)
	}
	if h := l.recent("oc_a", 50); len(h) != 1 || str(h[0].Val("text")) != "kept" {
		t.Fatalf("loaded history %v", jsonx.MarshalString(h))
	}
	if _, ok := l.history["oc_b"]; ok {
		t.Fatal("an all-stale chat was kept")
	}
	for i := 0; i < 55; i++ {
		l.op(parseObj(t, `{"call":"add","chatId":"oc_b","from":"u","text":"m`+jsonx.ToString(float64(i))+`","isBot":false,"userId":"ou_1","messageId":"om_`+jsonx.ToString(float64(i))+`"}`))
	}
	l.op(parseObj(t, `{"call":"reply","chatId":"oc_b","text":"hi","messageId":"om_r"}`))
	h := l.recent("oc_b", 100)
	if len(h) != groupHistoryMax || str(h[0].Val("text")) != "m6" || str(h[49].Val("from")) != "Alma" || h[49].Val("isBot") != true {
		t.Fatalf("history %d first %v last %v", len(h), jsonx.MarshalString(h[0]), jsonx.MarshalString(h[49]))
	}
	if keys := strings.Join(h[0].Keys(), ","); keys != "from,text,isBot,timestamp,messageId,userId" {
		t.Errorf("line keys %s", keys)
	}
	if keys := strings.Join(h[49].Keys(), ","); keys != "from,text,isBot,timestamp,messageId" {
		t.Errorf("reply keys %s", keys)
	}
	v := l.op(parseObj(t, `{"call":"view","chatId":"oc_b"}`)).(*jsonx.Object)
	if n := len(v.Val("history").([]any)); n != 1 {
		t.Errorf("one chat's view has %d histories", n)
	}
	l.flush()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st := parseObj(t, string(b))
	if keys := strings.Join(st.Keys(), ","); keys != "lastBotReplyTime,groupHistory,savedAt" {
		t.Errorf("state keys %s", keys)
	}
	gh, _ := jsonx.AsObject(st.Val("groupHistory"))
	if n := len(gh.Val("oc_b").([]any)); n != stateSaveKeep {
		t.Errorf("saved %d lines, want %d", n, stateSaveKeep)
	}
	if !strings.HasPrefix(string(b), "{\n  \"lastBotReplyTime\": {\n    \"oc_a\": 5,\n    \"oc_b\": ") {
		t.Errorf("not 2-space JSON:\n%.200s", b)
	}
	if _, err := time.Parse("2006-01-02T15:04:05.000Z", str(st.Val("savedAt"))); err != nil {
		t.Errorf("savedAt %v", err)
	}
}

// fakeLark is the B95 fake lark-cli on PATH, logging into dir.
func fakeLark(t *testing.T) (dir string, log func() []string) {
	t.Helper()
	script, err := os.ReadFile(filepath.Join("..", "feishu", "testdata", "lark-cli"))
	if err != nil {
		t.Fatal(err)
	}
	// printf: macOS's sh echo would read the JSON's backslashes.
	script = []byte(strings.Replace(string(script), `echo "$(pwd)|$*" >> "$D/log"`, `printf '%s|%s\n' "$(pwd)" "$*" >> "$D/log"`, 1))
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "lark-cli"), script, 0o755); err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	t.Setenv("LARK_FAKE_DIR", dir)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir, func() []string {
		b, _ := os.ReadFile(filepath.Join(dir, "log"))
		var out []string
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if _, args, ok := strings.Cut(l, "|"); ok {
				out = append(out, args)
			}
		}
		return out
	}
}

func goSendBot(t *testing.T, f *fakeRT) *Bot {
	t.Helper()
	b := newTestBot(t, f)
	b.s.cfg.CLI = &feishu.CLI{Home: t.TempDir()}
	b.profile, b.profileKnown = []string{"--profile", "alma-feishu"}, true
	b.ledger = newLedger("", t.Logf)
	return b
}

// With the ledger and the profile, the text sends and the reactions run
// lark-cli here: no bot call to Node, the reply's bookkeeping in the ledger.
func TestGoSends(t *testing.T) {
	f := &fakeRT{}
	b := goSendBot(t, f)
	dir, log := fakeLark(t)

	long := strings.Repeat("a", 20001)
	if d, err := b.sendMessageWithOutcome("oc_1", long, "om_in", true); err != nil || d != "sent" {
		t.Fatalf("delivery %q %v", d, err)
	}
	if id := b.sendMessage("oc_1", "plain", "", false); id != "om_3" {
		t.Errorf("message id %q", id)
	}
	if rid := b.addReaction("om_in", "Typing"); rid != "rx_1" {
		t.Errorf("reaction id %q", rid)
	}
	b.removeReaction("om_in", "rx_1")
	got := log()
	want := []string{
		`--profile alma-feishu api POST /open-apis/im/v1/messages/om_in/reply --as bot --data {"msg_type":"post","content":"{\"zh_cn\":{\"content\":[[{\"tag\":\"md\",\"text\":\"` + strings.Repeat("a", 20000) + `\"}]]}}","reply_in_thread":true}`,
		`--profile alma-feishu api POST /open-apis/im/v1/messages/om_in/reply --as bot --data {"msg_type":"post","content":"{\"zh_cn\":{\"content\":[[{\"tag\":\"md\",\"text\":\"a\"}]]}}","reply_in_thread":true}`,
		`--profile alma-feishu api POST /open-apis/im/v1/messages --as bot --params {"receive_id_type":"chat_id"} --data {"receive_id":"oc_1","msg_type":"post","content":"{\"zh_cn\":{\"content\":[[{\"tag\":\"md\",\"text\":\"plain\"}]]}}"}`,
		`--profile alma-feishu api POST /open-apis/im/v1/messages/om_in/reactions --as bot --data {"reaction_type":{"emoji_type":"Typing"}}`,
		`--profile alma-feishu api DELETE /open-apis/im/v1/messages/om_in/reactions/rx_1 --as bot`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("lark-cli calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if c := f.take(); len(c) != 0 {
		t.Errorf("bot calls to Node: %v", c)
	}
	h := b.ledger.recent("oc_1", 10)
	if len(h) != 2 || utf16Len(str(h[0].Val("text"))) != 200 || str(h[0].Val("messageId")) != "om_2" || str(h[1].Val("messageId")) != "om_3" {
		t.Errorf("ledger %s", jsonx.MarshalString(h))
	}

	// A rejection before the first chunk is "failed"; nothing is booked.
	os.WriteFile(filepath.Join(dir, "api-fails"), nil, 0o644)
	if d, _ := b.sendMessageWithOutcome("oc_2", "x", "", false); d != "failed" {
		t.Errorf("rejected delivery %q", d)
	}
	if len(b.ledger.recent("oc_2", 10)) != 0 {
		t.Error("a failed send was booked")
	}

	// A cut through a surrogate pair is Node's send.
	b.sendMessage("oc_3", strings.Repeat("a", 199)+"😀", "", false)
	if c := f.take(); len(c) != 1 || !strings.HasPrefix(c[0], "sendMessage ") {
		t.Errorf("surrogate cut: %v", c)
	}

	// ALMA_NODE_FS_SEND brings the bot calls back.
	t.Setenv(EnvNodeSend, "1")
	b.addReaction("om_in", "Typing")
	if c := f.take(); len(c) != 1 || !strings.HasPrefix(c[0], "addReaction ") {
		t.Errorf("kill switch: %v", c)
	}
}

// The turn input: the quoted reply, the hint with the owner, the history,
// the profile found by feishu_id and the people count.
func TestTurnInputLocal(t *testing.T) {
	f := &fakeRT{}
	b := goSendBot(t, f)
	home, _ := os.UserHomeDir()
	alma := filepath.Join(home, ".config", "astra-app")
	os.MkdirAll(filepath.Join(alma, "people"), 0o755)
	os.WriteFile(filepath.Join(alma, "USER.md"), []byte("---\nname: \"Yet One\"\nfeishu_id: ou_owner\n---\n"), 0o644)
	os.WriteFile(filepath.Join(alma, "people", "Zed.md"), []byte("  feishu_id: ou_zed\nlikes tea\n"), 0o644)
	os.WriteFile(filepath.Join(alma, "people", "amy.md"), []byte("amy"), 0o644)
	img := filepath.Join(t.TempDir(), "p.PNG")
	os.WriteFile(img, []byte("png"), 0o644)

	b.ledger.add("oc_g", parseObj(t, `{"from":"ou_zed","text":"first","isBot":false,"messageId":"om_q"}`))
	b.ledger.reply("oc_g", "answer", "om_a")
	m := inboundMessage{chatID: "oc_g", userID: "ou_zed", replyToMessageID: "om_q", imagePaths: []any{img, "/nonexistent.jpg"}}
	in, err := b.turnInput(m, "[From: ou_zed [id:ou_zed]] hi", true)
	if err != nil {
		t.Fatal(err)
	}
	o := in.(*jsonx.Object)
	parts := o.Val("parts").([]any)
	if len(parts) != 2 || str(get(parts[0], "text")) != "（你回复了：first）\n[From: ou_zed [id:ou_zed]] hi" || str(get(parts[1], "url")) != "data:image/png;base64,cG5n" {
		t.Errorf("parts %s", jsonx.MarshalString(parts))
	}
	ec := str(o.Val("ephemeralContext"))
	for _, s := range []string{
		"[System: The user is chatting via Feishu (飞书) (chatId: oc_g). You live on the user's " + osName() + " computer.",
		"Your owner's Feishu ID is ou_owner (name: \"Yet One\").",
		"SELFIE RULES: GROUP CHAT",
		"]\n\nRECENT CHAT HISTORY:\n[",
		"] [ou_zed]: first\n[",
		"] [Alma]: answer\n---END HISTORY---\n\n[SENDER PROFILE — Zed]:\nfeishu_id: ou_zed\nlikes tea\n[/SENDER PROFILE]\n\nPEOPLE PROFILES — You know 2 people.",
	} {
		if !strings.Contains(ec, s) {
			t.Errorf("context lacks %q:\n%s", s, ec[len(ec)-600:])
		}
	}
	if c := f.take(); len(c) != 0 {
		t.Errorf("calls to Node: %v", c)
	}

	// A history line Go cannot print as Node does leaves it to Node.
	b.ledger.add("oc_g", parseObj(t, `{"from":"x","isBot":false}`))
	if _, err := b.turnInput(m, "hi", true); err != nil {
		t.Fatal(err)
	}
	if c := f.take(); len(c) != 1 || c[0] != "turn-input" {
		t.Errorf("fallback: %v", c)
	}
}

// Each bot start reads the state file again, as FeishuBot's constructor
// does: a test's cleanup deleting the file leaves the next bot empty.
func TestLedgerReloadsPerStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feishu-state.json")
	s := New(Config{Logf: t.Logf, StatePath: func(string) string { return path }})
	l1 := s.ledgerFor("feishu")
	l1.reply("oc_old", "hi", "m1")
	l1.flush()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if v := jsonx.MarshalString(s.ledgerFor("feishu").stateLocked().Val("lastBotReplyTime")); v != "{}" {
		t.Fatalf("the old ledger came back: %s", v)
	}
}
