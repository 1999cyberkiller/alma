package telegrambridge

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// G13f: groupMeta's writers, the group log and README.md as
// telegram-bot.ts writes them.
func TestGroupMetaG13f(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	g := newGroupMeta(func(string, ...any) {})
	dir := filepath.Join(home, ".config", "astra-app", "groups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# old\n## Notes\n  keep me\nand me  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "-55_2026-01-01.log"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g.op(obj("call", "meta", "chatId", float64(-9), "title", "Nine", "type", "group"))
	g.op(obj("call", "meta", "chatId", float64(-8), "title", "Eight", "type", "supergroup"))
	g.op(obj("call", "meta", "chatId", float64(-9), "title", "Nine!", "type", "supergroup"))
	g.op(obj("call", "member", "chatId", float64(-9), "name", "Ann", "username", "ann", "isBot", false, "userId", float64(5)))
	g.op(obj("call", "member", "chatId", float64(-1), "name", "Nobody", "isBot", false))
	ts := float64(time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC).UnixMilli())
	g.added(-9, "Bob", "hi\nthere", false, nil, false, nil, ts, float64(44))
	g.added(-9, "Ann", "again", false, "ann2", false, nil, ts, nil)
	g.added(-9, "Alma", "me", true, nil, true, nil, ts, float64(45))
	g.added(-9, "Bot2", "beep", true, "b2", true, nil, ts, nil)
	g.op(obj("call", "member", "chatId", float64(-8), "name", "Robo", "username", "robo", "isBot", true))
	g.op(obj("call", "meta-left", "chatId", float64(-8)))
	g.op(obj("call", "topic", "chatId", float64(-9), "topicId", float64(3)))
	g.op(obj("call", "topic", "chatId", float64(-9), "topicId", nil))
	if g.topic(-9) != float64(3) || g.memberCount(-9) != 2 || g.memberCount(-1) != 0 {
		t.Fatalf("topic %v members %d", g.topic(-9), g.memberCount(-9))
	}
	log, err := os.ReadFile(filepath.Join(dir, "-9_2026-03-04.log"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "[05:06:07] [msg:44] [Bob]: hi there\n[05:06:07] [Ann]: again\n[05:06:07] [msg:45] [Alma (BOT)]: me\n[05:06:07] [Bot2 (BOT)]: beep\n"; string(log) != want {
		t.Fatalf("log %q", log)
	}
	v, _ := g.op(obj("call", "meta-view"))
	if got := string(jsonx.Marshal(v)); got != `[[-9,{"title":"Nine!","type":"supergroup","members":2}],[-8,{"title":"Eight [LEFT]","type":"supergroup","members":1}]]` {
		t.Fatalf("view %s", got)
	}
	v, _ = g.op(obj("call", "meta-view", "chatId", float64(-8)))
	if got := string(jsonx.Marshal(v)); got != `[[-8,{"title":"Eight [LEFT]","type":"supergroup","members":1}]]` {
		t.Fatalf("view one %s", got)
	}
	g.mu.Lock()
	if g.timer == nil {
		t.Fatal("no README write pending")
	}
	g.timer.Stop()
	g.timer = nil
	g.meta[-8].lastActive = ts
	g.mu.Unlock()
	g.op(obj("call", "readme", "now", true))
	readme, err := os.ReadFile(filepath.Join(dir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	want := "# Telegram Groups\n\nAuto-generated directory of Alma's Telegram group chats.\n\n## Groups\n\n" +
		"### Nine!\n- **Chat ID:** `-9`\n- **Type:** supergroup\n- **Known members:** Ann (@ann2), Bob\n- **Log files:** 1 day(s)\n- **Last active:** 2026-03-04 05:06:07\n- **View history:** `alma group history -9`\n- **Search:** `alma group search <keyword>`\n\n" +
		"### Eight [LEFT]\n- **Chat ID:** `-8`\n- **Type:** supergroup\n- **Known members:** Robo (@robo 🤖)\n- **Log files:** 0 day(s)\n- **Last active:** 2026-03-04 05:06:07\n- **View history:** `alma group history -8`\n- **Search:** `alma group search <keyword>`\n\n" +
		"### Unknown Group\n- **Chat ID:** `-55`\n- **Log files:** 1 day(s)\n- **View history:** `alma group history -55`\n\n" +
		"## File Format\n\nLog files: `<chatId>_<YYYY-MM-DD>.log`\nEach line: `[HH:MM:SS] [SenderName]: message text`\nBot messages: `[HH:MM:SS] [Alma]: message text`\n\n## Notes\nkeep me\nand me\n"
	if string(readme) != want {
		t.Fatalf("README\n%s\nwant\n%s", readme, want)
	}
	// meta-init replaces the entry in place; members carry no username.
	g.op(obj("call", "meta-init", "chatId", float64(-9), "title", "T", "type", "group", "members", []any{"X", "Y"}, "lastActive", ts))
	v, _ = g.op(obj("call", "meta-view"))
	if got := string(jsonx.Marshal(v)); !strings.HasPrefix(got, `[[-9,{"title":"T","type":"group","members":2}]`) {
		t.Fatalf("init %s", got)
	}
}

// tsTemplate is the template literal after marker in TypeScript source,
// its ${…} expressions cut out: the literal's parts, unescaped.
func tsTemplate(t *testing.T, src, marker string) []string {
	t.Helper()
	i := strings.Index(src, marker)
	if i < 0 {
		t.Fatalf("no %q in message-bridge.ts", marker)
	}
	i += len(marker)
	var parts []string
	var cur strings.Builder
	for {
		c := src[i]
		switch {
		case c == '\\':
			m := map[byte]string{'n': "\n", '`': "`", '\\': "\\", '"': `"`, '$': "$"}[src[i+1]]
			if m == "" {
				t.Fatalf("escape \\%c", src[i+1])
			}
			cur.WriteString(m)
			i += 2
		case c == '`':
			return append(parts, cur.String())
		case c == '$' && src[i+1] == '{':
			j := strings.IndexByte(src[i:], '}')
			parts = append(parts, cur.String())
			cur.Reset()
			i += j + 1
		default:
			cur.WriteByte(c)
			i++
		}
	}
}

// G13f: the group templates are message-bridge.ts's, byte for byte (an
// editor that strips trailing spaces breaks them silently).
func TestGroupTemplatesG13f(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "channels", "message-bridge.ts"))
	if err != nil {
		t.Skip("no message-bridge.ts:", err)
	}
	src := string(b)
	for _, c := range []struct {
		marker string
		parts  []string
	}{
		{"const groupHint = isGroup\n            ? `", groupHintParts},
		{"peopleContext = `", peopleContextParts},
		{"senderProfile = `", speakerProfileParts},
		{"groupChatContext = `", groupHistoryParts},
		{"groupRulesContext = `", groupRulesParts},
		{"${isGroup ? `", groupNameParts},
	} {
		got := tsTemplate(t, src, c.marker)
		if strings.Join(got, "\x00") != strings.Join(c.parts, "\x00") {
			t.Errorf("%q: the Go template differs from message-bridge.ts", c.marker)
		}
	}
	// The platform hint's tail: frequently.${groupHint}${peopleContext}]
	if !strings.Contains(src, "Do this naturally and frequently.${groupHint}${peopleContext}]`;") ||
		!strings.Contains(src, "(username: @${username || 'unknown'})${isGroup ? ` in a GROUP CHAT") {
		t.Error("platformHint's group slots moved")
	}
	p := platformHintText("u", "<G>", "Linux", "", "1", "<T>")
	if !regexp.MustCompile(`^\[System: The user is chatting with you via Telegram \(username: @u\)<G>\. But`).MatchString(p) || !strings.HasSuffix(p, "frequently.<T>]") {
		t.Errorf("platformHintText slots: %q…%q", p[:80], p[len(p)-30:])
	}
}
