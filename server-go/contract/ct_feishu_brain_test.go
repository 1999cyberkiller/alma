//go:build contract

package contract

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// The Feishu bot's brain (FeishuBridge): the chat → thread mapping, a DM
// turn started over /ws/threads and its reply, a long reply, a group
// message that names Alma (answered as a reply to it), a slash command
// typed as a message (the bot prefixes every text, so it is a turn, not a
// command), and a turn whose stream fails, against the fake lark-cli of B95
// on the sandbox PATH and a mock LLM. Events come from the fake's `event
// consume`, which follows a file the test appends to. The transcript — the
// bot's sends, in order — is compared with testdata/feishu-brain.golden.txt,
// recorded from Node. In go mode the brain runs in Go
// (internal/feishubridge) and Node's FeishuBot keeps the lark-cli
// transport; ALMA_NODE_FEISHU=1 keeps the whole bot in Node. Nothing here
// reaches open.feishu.cn: lark-cli is the fake.
func TestCtFeishuBrain(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	sandbox := b33Sandbox(t)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")

	script, err := os.ReadFile(filepath.Join("..", "internal", "feishu", "testdata", "lark-cli"))
	if err != nil {
		t.Fatal(err)
	}
	// The event stream follows a file; reactions can be taken back; the log
	// keeps a reply's escapes (sh's echo may expand \n).
	s := string(script)
	for _, r := range [][2]string{
		{`"event consume") exec sleep 120 ;;`, `"event consume") touch "$D/events"; exec tail -n 0 -f "$D/events" ;;
"api DELETE") echo '{"code":0,"data":{}}' ;;`},
		{`echo "$(pwd)|$*" >> "$D/log"`, `printf '%s|%s\n' "$(pwd)" "$*" >> "$D/log"`},
	} {
		if !strings.Contains(s, r[0]) {
			t.Fatalf("fake lark-cli: no %q to patch", r[0])
		}
		s = strings.Replace(s, r[0], r[1], 1)
	}
	ghbin := filepath.Join(sandbox, "ghbin")
	b33WriteExec(t, filepath.Join(ghbin, "lark-cli"), s)
	state := filepath.Join(ghbin, "state")
	os.RemoveAll(state)
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	os.WriteFile(filepath.Join(state, "profiles"), []byte(`[{"name":"alma-feishu","brand":"feishu","appId":"cli_feishu","active":true}]`), 0o644)
	groupState := filepath.Join(home, ".config", "astra-app", "groups", "feishu-state.json")
	os.Remove(groupState)
	t.Cleanup(func() { os.Remove(groupState) })

	body := func(r *mockllm.Request) string { return string(r.Body) }
	llm.On(func(r *mockllm.Request) bool { return strings.Contains(body(r), "single emoji reaction") }, mockllm.Reply{Text: "none"})
	llm.On(func(r *mockllm.Request) bool { return strings.Contains(body(r), `Reply with ONLY \"YES\" or \"NO\"`) }, mockllm.Reply{Text: "NO"})
	var paras []string
	for i := 1; i <= 6; i++ {
		paras = append(paras, fmt.Sprintf("Paragraph %d of the long reply. ", i)+strings.Repeat(fmt.Sprintf("Sentence %d keeps the paragraph going. ", i), 6))
	}
	long := strings.Join(paras, "\n\n")
	// A group turn's context carries the chat's earlier messages, and the
	// first matching rule wins: the later steps' markers are checked first.
	llm.On(mockllm.MatchUserText("ctfs-fail"), mockllm.Reply{Text: "half way", StreamError: "upstream blew up mid-stream"})
	llm.On(mockllm.MatchUserText("/help"), mockllm.Reply{Text: "Help, answered as a message."})
	llm.On(mockllm.MatchUserText("ctfs-group"), mockllm.Reply{Text: "Group answer from the mock."})
	llm.On(mockllm.MatchUserText("ctfs-long"), mockllm.Reply{Text: long})
	llm.On(mockllm.MatchUserText("ctfs-short"), mockllm.Reply{Text: "Short answer from the mock."})

	logLines := func() []string {
		b, _ := os.ReadFile(filepath.Join(state, "log"))
		all := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		if len(all) == 1 && all[0] == "" {
			return nil
		}
		return all
	}
	isSend := func(args string) bool {
		return strings.Contains(args, "api POST /open-apis/im/v1/messages") && !strings.Contains(args, "/reactions")
	}
	sends := func() int {
		n := 0
		for _, l := range logLines() {
			if isSend(l) {
				n++
			}
		}
		return n
	}
	waitLog := func(what, sub string, d time.Duration) {
		t.Helper()
		deadline := time.Now().Add(d)
		for {
			for _, l := range logLines() {
				if strings.Contains(l, sub) {
					return
				}
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: no %q in the fake's log:\n%s", what, sub, strings.Join(logLines(), "\n"))
			}
			time.Sleep(100 * time.Millisecond)
		}
	}

	dataRe := regexp.MustCompile(` --data (\{.*\})$`)
	pathRe := regexp.MustCompile(`api POST (\S+)`)
	var lines []string
	var lastTexts []string
	seen := 0
	evN := 0
	step := func(label, chatID, chatType, text string, want int) {
		t.Helper()
		lastTexts = nil
		before := sends()
		evN++
		ev := map[string]any{
			"event_id": fmt.Sprintf("ev_ct_%d", evN), "message_id": fmt.Sprintf("om_in%d", evN),
			"chat_id": chatID, "chat_type": chatType, "message_type": "text",
			"content": fmt.Sprintf(`{"text":%q}`, text), "sender_id": "ou_owner", "timestamp": fmt.Sprint(evN),
		}
		raw, _ := json.Marshal(ev)
		f, err := os.OpenFile(filepath.Join(state, "events"), os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		f.Write(append(raw, '\n'))
		f.Close()
		deadline := time.Now().Add(60 * time.Second)
		for sends() < before+want {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d of %d sends\nso far:\n%s\nlog:\n%s", label, sends()-before, want, strings.Join(lines, "\n"), strings.Join(logLines()[seen:], "\n"))
			}
			time.Sleep(50 * time.Millisecond)
		}
		// Past the bridge's finally timers and the typing reaction's removal.
		time.Sleep(2500 * time.Millisecond)
		all := logLines()
		if n := sends() - before; n != want {
			t.Errorf("%s: %d sends, want %d", label, n, want)
		}
		added, removed := 0, 0
		for _, l := range all[seen:] {
			_, args, _ := strings.Cut(l, "|")
			switch {
			case strings.Contains(args, "api POST") && strings.Contains(args, "/reactions"):
				added++
			case strings.Contains(args, "api DELETE") && strings.Contains(args, "/reactions/"):
				removed++
			case isSend(args):
				var d struct {
					ReceiveID string `json:"receive_id"`
					MsgType   string `json:"msg_type"`
					Content   string `json:"content"`
				}
				if m := dataRe.FindStringSubmatch(args); m != nil {
					json.Unmarshal([]byte(m[1]), &d)
				}
				ct := struct{ Text string }{larkText(d.Content)}
				lastTexts = append(lastTexts, ct.Text)
				p := ""
				if m := pathRe.FindStringSubmatch(args); m != nil {
					p = m[1]
				}
				txt := ct.Text
				if len(txt) > 300 {
					txt = fmt.Sprintf("%s... (%d bytes)", txt[:300], len(txt))
				}
				lines = append(lines, fmt.Sprintf("%s > %s to=%q type=%s %q", label, p, d.ReceiveID, d.MsgType, txt))
			}
		}
		seen = len(all)
		lines = append(lines, fmt.Sprintf("%s reactions +%d -%d", label, added, removed))
	}

	ctPatchSettingsUndo(t, c, map[string]any{"feishu": map[string]any{"enabled": true, "defaultModel": model}})
	waitLog("consumer", "event consume", 30*time.Second)
	seen = len(logLines())
	time.Sleep(500 * time.Millisecond)

	step("short", "oc_dm1", "p2p", "hello ctfs-short", 1)
	step("long", "oc_dm1", "p2p", "tell me ctfs-long", 1)
	squash := regexp.MustCompile(`\s+`)
	lines = append(lines, fmt.Sprintf("long full %v", strings.TrimSpace(squash.ReplaceAllString(strings.Join(lastTexts, " "), " ")) == strings.TrimSpace(squash.ReplaceAllString(long, " "))))
	step("group", "oc_grp1", "group", "alma, answer ctfs-group please", 1)
	step("help", "oc_dm1", "p2p", "/help", 1)
	step("fail", "oc_dm1", "p2p", "this one ctfs-fail", 1)

	var titles []string
	for _, th := range c.get("/api/threads?showExternal=true").Want(200).Arr() {
		if o, ok := th.(map[string]any); ok {
			title := fmt.Sprint(o["title"])
			if strings.Contains(title, "Feishu") || strings.Contains(title, "飞书") {
				titles = append(titles, title)
			}
		}
	}
	sort.Strings(titles)
	lines = append(lines, fmt.Sprintf("titles %q", titles))
	gens := 0
	for _, r := range llm.Requests() {
		if r.IsGeneration() && (strings.Contains(r.LastUserText(), "ctfs-") || strings.Contains(r.LastUserText(), "/help")) {
			gens++
		}
	}
	lines = append(lines, fmt.Sprintf("turns %d", gens))

	// Off before the next test: the bot must not outlive it.
	c.put("/api/settings", map[string]any{"feishu": map[string]any{"enabled": false}}).Want(200)
	time.Sleep(1500 * time.Millisecond)

	got := strings.Join(lines, "\n") + "\n"
	golden := filepath.Join("testdata", "feishu-brain.golden.txt")
	if os.Getenv("CT_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("golden:\n%s", got)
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

// larkText is a Feishu/Lark send's words: a text message's text, or the
// md elements of a post (c67d90d4a: replies go as a post of one md element).
func larkText(content string) string {
	var ct struct {
		Text string `json:"text"`
		ZhCN struct {
			Content [][]struct {
				Tag  string `json:"tag"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"zh_cn"`
	}
	json.Unmarshal([]byte(content), &ct)
	if ct.Text != "" {
		return ct.Text
	}
	var parts []string
	for _, line := range ct.ZhCN.Content {
		for _, el := range line {
			if el.Text != "" {
				parts = append(parts, el.Text)
			}
		}
	}
	return strings.Join(parts, "\n")
}
