package telegrambridge

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// G39b: the group branch of Go's own bot, without Node.
func TestG39bGroupBranch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfgDir := filepath.Join(home, ".config", "astra-app")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "ignore.json"), []byte(`[{"userId":10},{"userId":"11","until":"2001-01-01T00:00:00Z"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	rig := &ownedRig{settings: `{"telegram":{"enabled":true,"botToken":"tok1","ownerId":"7"}}`}
	rt := &rtLog{}
	send := &sendRec{reply: func(string) (any, error) {
		return parsed(t, `{"ok":true,"result":{"message_id":5}}`), nil
	}}
	s := New(rig.cfg(t, rt, send))
	defer s.Close()
	s.Boot()
	b := s.owned()
	if b == nil || !b.groupInGo() {
		t.Fatal("no owned bot, or its groups are not Go's")
	}
	var mu sync.Mutex
	var turns []inboundMessage
	b.deliverHook = func(m inboundMessage) {
		mu.Lock()
		defer mu.Unlock()
		turns = append(turns, m)
	}
	turnsNow := func() []inboundMessage {
		mu.Lock()
		defer mu.Unlock()
		return append([]inboundMessage(nil), turns...)
	}
	history := func() string {
		return jsonx.MarshalString(s.ledger().op(obj("call", "view", "chatId", float64(-100))))
	}
	pending := func() int {
		b.mu.Lock()
		defer b.mu.Unlock()
		return len(b.det.pending[-100])
	}
	handle := func(js string) {
		t.Helper()
		b.ownedUpdate(b.ctx, parsed(t, js))
		b.mu.Lock() // the detection itself is detect.go's tests'
		for _, tm := range b.det.timers {
			tm.Stop()
		}
		b.mu.Unlock()
	}

	// The owner speaks: their username is learnt.
	handle(`{"update_id":1,"message":{"message_id":1,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":7,"first_name":"Boss","username":"boss"},"text":"morning"}}`)
	if !strings.Contains(history(), `"ownerUsername":"boss"`) || !strings.Contains(history(), "morning") {
		t.Fatalf("history %s", history())
	}
	if pending() != 1 {
		t.Fatalf("not queued for detection: %d", pending())
	}

	// A message that @mentions the owner reaches them; one that only
	// contains their name does not.
	handle(`{"update_id":2,"message":{"message_id":2,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy","username":"amy"},"text":"hey @Boss look"}}`)
	handle(`{"update_id":3,"message":{"message_id":3,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy","username":"amy"},"text":"mail@bossy.com"}}`)
	handle(`{"update_id":4,"message":{"message_id":4,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy"},"text":"agreed","reply_to_message":{"message_id":1,"from":{"id":7}}}}`)
	waitFor(t, "the owner's notices", func() bool {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		return len(rig.external) == 2
	})
	rig.mu.Lock()
	external := slices.Clone(rig.external)
	rig.mu.Unlock()
	// Each notice is sent on its own goroutine: a busy machine may deliver
	// them the other way round.
	slices.SortFunc(external, func(a, b ExternalMsg) int { return cmp.Compare(a.MessageID, b.MessageID) })
	if m := external[0]; m.Reason != "owner_mention" || !m.IsGroup || m.ChatTitle != "Club" || m.FromName != "Amy" || m.MessageID != 2 {
		t.Fatalf("mention %+v", m)
	}
	if m := external[1]; m.Reason != "owner_reply" || m.Text != "agreed" {
		t.Fatalf("reply %+v", m)
	}

	// An ignored user is kept in the history only; an expired entry is not
	// ignored.
	before := pending()
	handle(`{"update_id":5,"message":{"message_id":5,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":10,"first_name":"Ig"},"text":"ignored line"}}`)
	if !strings.Contains(history(), "ignored line") || pending() != before {
		t.Fatalf("ignored: pending %d→%d, %s", before, pending(), history())
	}
	handle(`{"update_id":6,"message":{"message_id":6,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":11,"first_name":"Ex"},"text":"back again"}}`)
	if pending() != before+1 {
		t.Fatalf("expired ignore entry still ignored: %d", pending())
	}

	// Addressed to the bot: a turn with the sender's prefix, the mention
	// stripped, not queued.
	before = pending()
	handle(`{"update_id":7,"message":{"message_id":7,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy","username":"amy"},"text":"@AlmaBot what's up"}}`)
	waitFor(t, "the turn", func() bool { return len(turnsNow()) == 1 })
	if m := turnsNow()[0]; m.text != "[From: Amy (@amy) [id:8] [msg:7]] what's up" || m.chatID != -100 || m.userID != 8 || m.username != "amy" || m.messageID != 7 {
		t.Fatalf("turn %+v", m)
	}
	if pending() != before {
		t.Fatal("an addressed message was queued for detection")
	}
	// By name, as a reply to the bot, from a bot (tagged).
	handle(`{"update_id":8,"message":{"message_id":8,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":12,"is_bot":true,"first_name":"Bub"},"text":"Alma, ping"}}`)
	handle(`{"update_id":9,"message":{"message_id":9,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy"},"text":"ok","reply_to_message":{"message_id":5,"from":{"id":99,"is_bot":true},"text":"hi"}}}`)
	waitFor(t, "the turns", func() bool { return len(turnsNow()) == 3 })
	if got := turnsNow()[1].text; got != "[From: Bub [id:12] [msg:8] [BOT]] Alma, ping" {
		t.Fatalf("bot turn %q", got)
	}
	if got := turnsNow()[2].text; got != `[From: Amy [id:8] [msg:9]] [Replying to Alma's message: "hi"] ok` {
		t.Fatalf("reply turn %q", got)
	}

	// Commands: another bot's is not ours, a known one is.
	before = pending()
	handle(`{"update_id":10,"message":{"message_id":10,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy"},"text":"/start@OtherBot"}}`)
	handle(`{"update_id":11,"message":{"message_id":11,"date":1,"chat":{"id":-100,"type":"supergroup","title":"Club"},"from":{"id":8,"first_name":"Amy"},"text":"/roll 6"}}`)
	if pending() != before+2 {
		t.Fatalf("others' commands not queued: %d→%d", before, pending())
	}

	// The bot joins a group: the history line and the greeting turn.
	handle(`{"update_id":12,"message":{"message_id":12,"date":1,"chat":{"id":-200,"type":"group","title":"New"},"from":{"id":8,"first_name":"Amy"},"new_chat_members":[{"id":99,"is_bot":true}]}}`)
	waitFor(t, "the greeting", func() bool { return len(turnsNow()) == 4 })
	if m := turnsNow()[3]; m.chatID != -200 || !strings.HasPrefix(m.text, `[System: You were just invited to this group "New" (chatId: -200) by Amy. FIRST, run `+"`alma group context -200`") {
		t.Fatalf("greeting %+v", m)
	}
	if h := jsonx.MarshalString(s.ledger().op(obj("call", "view", "chatId", float64(-200)))); !strings.Contains(h, "[Alma was just added to this group by Amy.") {
		t.Fatalf("join history %s", h)
	}

	// Profiles: one file per sender, with the telegram id.
	waitFor(t, "the profile", func() bool {
		data, err := os.ReadFile(filepath.Join(home, ".config", "astra-app", "people", "amy.md"))
		return err == nil && strings.Contains(string(data), "telegram_id: 8\n") && strings.Contains(string(data), `username: "@amy"`)
	})

	// Nothing went to Node's handleUpdate.
	for _, c := range rt.all() {
		if c == "update" {
			t.Fatal("a group update went to Node")
		}
	}
}

// Without Go's ledger the group update still goes to Node whole.
func TestG39bGroupToNode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(EnvNodeLedger, "1")
	rig := &ownedRig{settings: `{"telegram":{"enabled":true,"botToken":"tok1"}}`}
	rt := &rtLog{}
	s := New(rig.cfg(t, rt, &sendRec{}))
	defer s.Close()
	s.Boot()
	b := s.owned()
	if b == nil {
		t.Fatal("no owned bot")
	}
	b.ownedUpdate(b.ctx, parsed(t, `{"update_id":1,"message":{"message_id":1,"chat":{"id":-100,"type":"supergroup"},"from":{"id":8},"text":"hi"}}`))
	waitFor(t, "the update in Node", func() bool {
		for _, c := range rt.all() {
			if c == "update" {
				return true
			}
		}
		return false
	})
}

func TestG39bProfileFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for in, want := range map[string]string{"@Amy.Li": "amy_li", "a@b@c": "ab_c", "张三": "__", "😀x": "__x", "Bo-B_1": "bo-b_1"} {
		if got := profileSlug(in); got != want {
			t.Errorf("profileSlug(%q) = %q, want %q", in, got, want)
		}
	}
	s := New(Config{Logf: func(string, ...any) {}})
	defer s.Close()
	b := newBot(s, OwnedID)
	dir := filepath.Join(home, ".config", "astra-app", "people")

	b.ensureUserProfile(5, "Zoe Q", "")
	data, _ := os.ReadFile(filepath.Join(dir, "zoe_q.md"))
	want := "---\ntelegram_id: 5\ndisplay_name: \"Zoe Q\"\navatar: \"" + filepath.Join(dir, "zoe_q.avatar.telegram.jpg") + "\"\nfirst_seen: \"" + time.Now().UTC().Format("2006-01-02") + "\"\n---\n# Zoe Q\n(Profile not yet filled — observe this person and update with personality, preferences, interests)\n"
	if string(data) != want {
		t.Fatalf("new profile:\n%s\nwant:\n%s", data, want)
	}

	// A hand-written profile (found case-insensitively) gets the frontmatter.
	if err := os.WriteFile(filepath.Join(dir, "Kai.md"), []byte("# Kai\nlikes tea\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.ensureUserProfile(6, "Kai", "kai")
	data, _ = os.ReadFile(filepath.Join(dir, "Kai.md"))
	if string(data) != "---\ntelegram_id: 6\nusername: \"@kai\"\ndisplay_name: \"Kai\"\nfirst_seen: \"unknown\"\n---# Kai\nlikes tea\n" {
		t.Fatalf("prepended: %q", data)
	}

	// A profile without a username gets it.
	if err := os.WriteFile(filepath.Join(dir, "lu.md"), []byte("---\ntelegram_id: 9\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.ensureUserProfile(9, "Lu", "lu")
	data, _ = os.ReadFile(filepath.Join(dir, "lu.md"))
	if string(data) != "---\nusername: \"@lu\"\ntelegram_id: 9\n---\n" {
		t.Fatalf("username: %q", data)
	}
}

func TestG39bIgnoreList(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if isUserIgnored("1") {
		t.Fatal("ignored without a file")
	}
	dir := filepath.Join(home, ".config", "astra-app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if err := os.WriteFile(filepath.Join(dir, "ignore.json"), []byte(`[{"userId":"1"},{"userId":2,"until":"`+future+`"},{"userId":3,"until":"2000-01-01"},{"userId":4,"until":0}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"1": true, "2": true, "3": false, "4": true, "5": false} {
		if got := isUserIgnored(id); got != want {
			t.Errorf("isUserIgnored(%s) = %v, want %v", id, got, want)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "ignore.json"), []byte(`{`), 0o644); err != nil {
		t.Fatal(err)
	}
	if isUserIgnored("1") {
		t.Fatal("ignored with a broken file")
	}
}
