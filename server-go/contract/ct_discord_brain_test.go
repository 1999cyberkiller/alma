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

// The Discord bot's brain (DiscordBridge): the channel → thread mapping, a
// turn started over /ws/threads by a mention in the guild and its reply (a
// reply to the question), a reply over Discord's 2000 characters split into
// several messages, and the slash commands, against the scripted gateway and
// the REST mock of B20 and a mock LLM. The transcript — the bot's sends, in
// order — is compared with testdata/discord-brain.golden.txt, recorded from
// Node. In go mode the brain runs in Go (internal/discordbridge) and Node's
// DiscordBot only filters and preprocesses messages; ALMA_NODE_DISCORD=1
// keeps the whole bot in Node. Nothing here reaches discord.com: the REST API
// is the auth mock, the gateway a loopback socket, and the user's avatar is
// already cached in the sandbox HOME so the bridge never fetches it.
func TestCtDiscordBrain(t *testing.T) {
	c := newClient(t)
	m := ctAuthServer(t)
	home := ctSandboxHome(t, c)
	gw := ctDiscordGateway(t)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")

	// The profile the bridge would create, with a fresh avatar: no CDN fetch.
	people := filepath.Join(home, ".config", "astra-app", "people")
	if err := os.MkdirAll(people, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(people, "Owner.md"), []byte("---\ndiscord_id: \"901\"\ndiscord_username: \"owner\"\n---\nDiscord user. First seen in Discord chat."), 0o644)
	os.WriteFile(filepath.Join(people, "Owner.avatar.discord.jpg"), []byte("jpg"), 0o644)

	body := func(r *mockllm.Request) string { return string(r.Body) }
	// The commitment classifier the bridge may ask: no commitment.
	llm.On(func(r *mockllm.Request) bool { return strings.Contains(body(r), `Reply with ONLY \"YES\" or \"NO\"`) }, mockllm.Reply{Text: "NO"})
	var paras []string
	for i := 1; i <= 6; i++ {
		paras = append(paras, fmt.Sprintf("Paragraph %d of the long reply. ", i)+strings.Repeat(fmt.Sprintf("Sentence %d keeps the paragraph going so the whole answer passes Discord's limit. ", i), 5))
	}
	long := strings.Join(paras, "\n\n")
	if len(long) <= 2000 {
		t.Fatalf("long reply is %d characters", len(long))
	}

	// A guild turn's context carries the channel's earlier messages, and the
	// first matching rule wins: the later step's marker is checked first.
	llm.On(mockllm.MatchUserText("/frobnicate"), mockllm.Reply{Text: "Unknown command, answered as a message."})
	llm.On(mockllm.MatchUserText("ctdc-long"), mockllm.Reply{Text: long})
	llm.On(mockllm.MatchUserText("ctdc-short"), mockllm.Reply{Text: "Short answer from the mock."})

	const api = "/discord.com/api/v10"
	const token = "ct-discord-brain-token"
	m.json("GET", api+"/gateway/bot", 200, map[string]any{
		"url": gw.url, "shards": 1,
		"session_start_limit": map[string]any{"total": 1000, "remaining": 999, "reset_after": 14400000, "max_concurrency": 1},
	})
	var sendMu sync.Mutex
	sendN := 300
	m.on("POST", api+"/channels/700/messages", func(w http.ResponseWriter, _ *http.Request, body string) {
		sendMu.Lock()
		sendN++
		id := sendN
		sendMu.Unlock()
		var in struct {
			Content string `json:"content"`
		}
		json.Unmarshal([]byte(body), &in)
		ctAuthWrite(w, 200, ctDiscordMessage(fmt.Sprint(id), ctDiscordBot, in.Content))
	})
	m.on("POST", api+"/channels/700/typing", func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(204) })

	sends := func() int { return m.hitCount("POST", api+"/channels/700/messages") }
	var lines []string
	var lastContents []string
	msgID := 110
	step := func(label, text string, mention bool, want int) {
		t.Helper()
		lastContents = nil
		before := sends()
		msgID++
		msg := ctDiscordMessage(fmt.Sprint(msgID), ctDiscordOwner, text)
		if mention {
			msg["mentions"] = []any{ctDiscordBot}
		}
		gw.dispatch("MESSAGE_CREATE", msg)
		deadline := time.Now().Add(60 * time.Second)
		for sends() < before+want {
			if time.Now().After(deadline) {
				var users []string
				for _, r := range llm.Requests() {
					if r.IsGeneration() {
						users = append(users, r.LastUserText())
					}
				}
				t.Fatalf("%s: %d of %d sends; requests %v\nso far:\n%s\nllm turns: %q", label, sends()-before, want, m.take(), strings.Join(lines, "\n"), users)
			}
			time.Sleep(50 * time.Millisecond)
		}
		// Past the bridge's 2 s finally timer, so the next message does not
		// find the thread busy.
		time.Sleep(2500 * time.Millisecond)
		if n := sends() - before; n != want {
			t.Errorf("%s: %d sends, want %d", label, n, want)
		}
		typing := false
		var other []string
		for _, q := range m.take() {
			switch {
			case strings.HasSuffix(q.Path, "/typing"):
				typing = true
			case q.Method == "POST" && strings.HasSuffix(q.Path, "/channels/700/messages"):
				lines = append(lines, label+" > "+ctDiscordBrainNorm(q.String()))
				var in struct {
					Content string `json:"content"`
				}
				json.Unmarshal([]byte(q.Body), &in)
				lastContents = append(lastContents, in.Content)
			default:
				other = append(other, label+" other > "+ctDiscordNormalize(q.String()))
			}
		}
		sort.Strings(other)
		lines = append(lines, other...)
		lines = append(lines, fmt.Sprintf("%s typing %v", label, typing))
	}

	ctPatchSettingsUndo(t, c, map[string]any{"discord": map[string]any{"enabled": true, "botToken": token, "defaultModel": model}})
	gw.waitFor(t, `"op":3,`)
	m.take()

	step("help", "/help", false, 1)
	step("stop idle", "/stop", false, 1)
	step("short", "<@900> hello ctdc-short", true, 1)
	step("long", "<@900> tell me ctdc-long", true, 2)
	// The reply is the whole assistant text: every chunk, the first included.
	squash := regexp.MustCompile(`\s+`)
	lines = append(lines, fmt.Sprintf("long full %v", strings.TrimSpace(squash.ReplaceAllString(strings.Join(lastContents, " "), " ")) == strings.TrimSpace(squash.ReplaceAllString(long, " "))))
	step("model", "/model", false, 1)
	step("new", "/new Second chat", false, 1)
	step("unknown", "/frobnicate now", false, 1)

	// The guild's thread was renamed after the user; the turns ran with the
	// Discord default model.
	var titles []string
	for _, th := range c.get("/api/threads?showExternal=true").Want(200).Arr() {
		if o, ok := th.(map[string]any); ok {
			titles = append(titles, fmt.Sprint(o["title"]))
		}
	}
	sort.Strings(titles)
	lines = append(lines, fmt.Sprintf("titles %q", titles))
	gens := 0
	for _, r := range llm.Requests() {
		if r.IsGeneration() && (strings.Contains(r.LastUserText(), "ctdc-") || strings.Contains(r.LastUserText(), "/frobnicate")) {
			gens++
		}
	}
	lines = append(lines, fmt.Sprintf("turns %d", gens))

	// Off, and closed, before the next test: the bot must not outlive it.
	c.put("/api/settings", map[string]any{"discord": map[string]any{"enabled": false, "botToken": token}}).Want(200)
	gw.waitFor(t, "gw 1 closed")
	time.Sleep(500 * time.Millisecond)
	m.take()

	got := strings.Join(lines, "\n") + "\n"
	golden := filepath.Join("testdata", "discord-brain.golden.txt")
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

var ctDiscordBrainIDs = []struct {
	re  *regexp.Regexp
	rep string
}{
	{regexp.MustCompile(`ct-custom-[0-9a-f]+`), "ct-custom-X"},
	{regexp.MustCompile("Thread: `[a-z0-9]+`"), "Thread: `ID`"},
}

// ctDiscordBrainNorm is ctDiscordNormalize plus the provider and thread ids.
func ctDiscordBrainNorm(s string) string {
	s = ctDiscordNormalize(s)
	for _, n := range ctDiscordBrainIDs {
		s = n.re.ReplaceAllString(s, n.rep)
	}
	return s
}
