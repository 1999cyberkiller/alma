//go:build contract

package contract

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// G13f: a group turn in Go — the group's title, members and forum topic,
// its log and README.md, and the people, history and rules blocks of the
// turn's context. A forum supergroup with a rules file and a profile of
// the speaker; two turns that name the bot, the first in topic 5.
// Recorded: the bot's sends, the turn's context (clocks named), the group
// log, and the group's README section. In go mode a turn makes no bridge
// call to Node.
func TestCtTelegramG13f(t *testing.T) {
	const (
		group  = -100779
		member = 7302
	)
	pre := newClient(t)
	c := pre
	home := ctSandboxHome(t, pre)
	cfg := filepath.Join(home, ".config", "astra-app")
	groups := filepath.Join(cfg, "groups")
	people := filepath.Join(cfg, "people")
	readme := filepath.Join(groups, "README.md")
	rules := filepath.Join(groups, fmt.Sprintf("%d.rules.md", group))
	profile := filepath.Join(people, "ct_g13f_gina.md")
	logs := func() []string { n, _ := filepath.Glob(filepath.Join(groups, fmt.Sprintf("%d_*.log", group))); return n }
	clear := func() {
		for _, n := range logs() {
			os.Remove(n)
		}
		os.Remove(rules)
		os.Remove(profile)
	}
	clear()
	oldReadme, readmeErr := os.ReadFile(readme)
	t.Cleanup(func() {
		time.Sleep(500 * time.Millisecond)
		clear()
		if readmeErr == nil {
			_ = os.WriteFile(readme, oldReadme, 0o644)
		}
	})
	os.MkdirAll(groups, 0o755)
	os.MkdirAll(people, 0o755)
	os.WriteFile(rules, []byte("  1. Speak English.\n2. No spoilers.  \n"), 0o644)
	// Complete already, so Node's ensure and enrich writes (which race the
	// turn's reads) leave it alone.
	os.WriteFile(profile, []byte("---\ntelegram_id: 7302\nusername: \"@ct_g13f_gina\"\nstatus: \"member\"\nname: Gina\n---\nLikes chess openings.\n"), 0o644)

	llm := ctLLM(t)
	has := func(s string) func(*mockllm.Request) bool {
		return func(r *mockllm.Request) bool { return strings.Contains(string(r.Body), s) }
	}
	llm.On(has(`Answer ONLY \"YES\" or \"NO\"`), mockllm.Reply{Text: "NO"})
	llm.On(has(`Reply with ONLY \"YES\" or \"NO\"`), mockllm.Reply{Text: "NO"})
	llm.On(has("single emoji reaction"), mockllm.Reply{Text: "none"})
	llm.On(has("chat conversation sentiment"), mockllm.Reply{Text: `{"emotion":"neutral","intensity":0.1}`})
	llm.On(has("COMMITMENT or PROMISE"), mockllm.Reply{Text: "NO"})
	// Turn two's text carries the group history, which names g13f-one.
	llm.On(tfStream("g13f-two"), mockllm.Reply{Text: "g13f reply two"})
	llm.On(tfStream("g13f-one"), mockllm.Reply{Text: "**Bold** g13f reply one"})

	_, model := ctProvider(t, pre, llm, "custom")
	pid := model[:strings.Index(model, ":")]
	h := newTGUpdates(t, "656:ct-g13f", 994, []any{"7301"}, map[string]any{"defaultModel": model})
	pidRe := regexp.MustCompile(regexp.QuoteMeta(pid))
	homeRe := strings.NewReplacer(home, "<home>")
	h.norm = func(s string) string { return homeRe.Replace(ctAuthNormalize(pidRe.ReplaceAllString(s, "<pid>"))) }
	okJSON := func(result any) func(http.ResponseWriter, *http.Request, string) {
		return func(w http.ResponseWriter, _ *http.Request, _ string) {
			ctAuthWrite(w, 200, map[string]any{"ok": true, "result": result})
		}
	}
	gchat := map[string]any{"id": group, "type": "supergroup", "title": "CT G13f Club", "is_forum": true}
	h.m.on("POST", h.api+"/getUserProfilePhotos", okJSON(map[string]any{"total_count": 0, "photos": []any{}}))
	h.m.on("POST", h.api+"/getChatMember", okJSON(map[string]any{"status": "member", "user": map[string]any{"id": member, "is_bot": false, "first_name": "Gina"}}))
	h.m.on("POST", h.api+"/getChat", okJSON(gchat))
	h.m.on("POST", h.api+"/getChatMemberCount", okJSON(3))

	msgID := 70
	say := func(thread int, text string) map[string]any {
		msgID++
		m := map[string]any{
			"message_id": msgID, "date": 1, "text": text, "chat": gchat,
			"from": map[string]any{"id": member, "is_bot": false, "first_name": "Gina", "username": "ct_g13f_gina"},
		}
		if thread != 0 {
			m["message_thread_id"] = thread
			m["is_topic_message"] = true
		}
		return h.update("message", m)
	}

	bridgeRe := regexp.MustCompile(`\[GoBridge\] call POST /__alma_go/telegram-rt op=bridge:`)
	bridgeCalls := regexp.MustCompile(`\[GoBridge\] call POST /__alma_go/telegram-rt op=bridge:[A-Za-z-]+`)
	inGo := tgSliceInGo("ALMA_NODE_TG_GROUP") && tgSliceInGo("ALMA_NODE_TG_LEDGER") &&
		os.Getenv("ALMA_NODE_CHANNEL_TELEGRAM") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" && os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
	traced := os.Getenv("ALMA_GO_BRIDGE_TRACE") == "1" && strings.HasPrefix(os.Getenv("ALMA_CT_SERVER"), "go")
	calls := func() string {
		counts := map[string]int{}
		for _, m := range bridgeCalls.FindAllString(b24Log(t), -1) {
			counts[m[strings.LastIndex(m, ":")+1:]]++
		}
		return fmt.Sprint(counts)
	}
	// turn sends batch and records the sends (and whether it typed, and
	// in which topic) once want came; the profile lookups race them.
	turn := func(label string, want int, batch ...any) {
		t.Helper()
		start := tgLogCount(t, bridgeRe)
		h.batches <- batch
		var got []string
		var typing []string
		deadline := time.Now().Add(60 * time.Second)
		quiet := time.Now()
		for {
			for _, q := range h.m.take() {
				switch {
				case strings.HasSuffix(q.Path, "/sendMessage"):
					got = append(got, h.norm(q.String()))
					quiet = time.Now()
				case strings.HasSuffix(q.Path, "/sendChatAction"):
					typing = append(typing, h.norm(q.String()))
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
		sort.Strings(typing)
		if len(typing) > 0 {
			h.record(label + " typing " + typing[0])
		}
		for _, g := range got {
			h.record(label + " > " + g)
		}
		if n := tgLogCount(t, bridgeRe); n >= 0 && traced {
			d := n - start
			t.Logf("%s: %d bridge calls to Node (all so far: %s)", label, d, calls())
			if inGo && d != 0 {
				t.Errorf("%s: %d bridge calls to Node in go mode, want 0: %s", label, d, calls())
			}
		}
	}

	turn("one", 1, say(5, "alma g13f-one which opening should I learn"))
	turn("two", 1, say(0, "alma g13f-two and after that?"))

	// The /model picker in the owner's chat: the command, a provider, a
	// model, back.
	pchat := map[string]any{"id": 7301, "type": "private", "first_name": "Boss"}
	pfrom := map[string]any{"id": 7301, "is_bot": false, "first_name": "Boss", "username": "ct_g13f_boss"}
	press := func(data string) map[string]any {
		return h.update("callback_query", map[string]any{"id": "cq-" + data, "from": pfrom, "data": data,
			"message": map[string]any{"message_id": 555, "date": 1, "chat": pchat, "text": "picker"}})
	}
	picker := func(label string, want int, u map[string]any) {
		t.Helper()
		start := tgLogCount(t, bridgeRe)
		h.step(label, want, u)
		if n := tgLogCount(t, bridgeRe); n >= 0 && traced && inGo && tgSliceInGo("ALMA_NODE_TG_PICKER") && tgSliceInGo("ALMA_NODE_TG_CALLBACK") && n != start {
			t.Errorf("%s: %d bridge calls to Node in go mode: %s", label, n-start, calls())
		}
	}
	msgID++
	picker("model", 1, h.update("message", map[string]any{"message_id": msgID, "date": 1, "text": "/model", "chat": pchat, "from": pfrom}))
	picker("mp", 2, press("mp:"+pid))
	picker("ms", 2, press("ms:"+pid+":0"))
	picker("mb", 2, press("mb"))
	h.record("defaultModel " + h.norm(fmt.Sprint(tgGet(c.get("/api/settings").Want(200).Obj(), "telegram", "defaultModel"))))

	clock := regexp.MustCompile(`\[(\d\d:\d\d|24:\d\d)\] `)
	countRe := regexp.MustCompile(`You know \d+ people`)
	osRe := regexp.MustCompile(`user's (macOS|Linux|Windows) computer`)
	sentAt := regexp.MustCompile(`\[Message sent-at: [^\]]*\]`)
	for _, r := range llm.Requests() {
		if !r.Stream {
			continue
		}
		// Two first: its history names g13f-one.
		for _, k := range []string{"g13f-two", "g13f-one"} {
			if !tfStream(k)(&r) {
				continue
			}
			s, ok := tgBetween(r, "[System: The user is chatting with you via Telegram", "\x00")
			if !ok {
				t.Errorf("%s: no platform hint", k)
				continue
			}
			s = sentAt.ReplaceAllString(s, "[Message sent-at: <ts>]")
			s = osRe.ReplaceAllString(countRe.ReplaceAllString(clock.ReplaceAllString(s, "[hh:mm] "), "You know <n> people"), "user's <os> computer")
			for _, l := range strings.Split(h.norm(s), "\n") {
				h.record("context " + k + " | " + l)
			}
			break
		}
	}

	ls := logs()
	if len(ls) != 1 {
		t.Fatalf("group logs: %v", ls)
	}
	data, err := os.ReadFile(ls[0])
	if err != nil {
		t.Fatalf("group log: %v", err)
	}
	lineClock := regexp.MustCompile(`(?m)^\[\d\d:\d\d:\d\d\]`)
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		h.record("grouplog " + lineClock.ReplaceAllString(l, "[TIME]"))
	}
	// README.md: written 10 s after the first change.
	time.Sleep(11 * time.Second)
	rb, _ := os.ReadFile(readme)
	sect := string(rb)
	if i := strings.Index(sect, "### CT G13f Club\n"); i >= 0 {
		sect = sect[i:]
		if j := strings.Index(sect, "\n\n"); j >= 0 {
			sect = sect[:j]
		}
	} else {
		sect = "(no section)"
	}
	sect = regexp.MustCompile(`\*\*Last active:\*\* .*`).ReplaceAllString(sect, "**Last active:** <iso>")
	for _, l := range strings.Split(sect, "\n") {
		h.record("readme " + l)
	}
	h.golden("telegram-g13f.golden.txt")
}
