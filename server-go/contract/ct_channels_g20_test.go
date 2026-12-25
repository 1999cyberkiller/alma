//go:build contract

package contract

import (
	"encoding/json"
	"fmt"
	"io"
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

// G20: what a Discord or Feishu turn asks of its bot in Node. The calls Go
// now answers itself — the thread ops (workspace, create-thread,
// update-thread), the chat log (chat-log, inbound), Discord's commitment
// check and an empty media step, Feishu's empty tool-result-files — leave
// what the turns leave behind unchanged: the bot's sends, the threads'
// rows (title, model, workspace, parent), the ~/.config/astra-app/groups logs
// and the commitment classifier's requests. Recorded from Node; in go mode
// each turn may only call Node for send, bot and turn-input (the discord.js
// and lark-cli transport and the bot's group history, PLAN.md G20), and
// each G20 kill switch brings its calls back.

// g20Ops counts the server log's op=bridge calls to one bot by op.
func g20Ops(t *testing.T, rt string) map[string]int {
	re := regexp.MustCompile(`\[GoBridge\] call POST /__alma_go/` + rt + ` op=bridge:([A-Za-z-]+)`)
	out := map[string]int{}
	for _, m := range re.FindAllStringSubmatch(b24Log(t), -1) {
		out[m[1]]++
	}
	return out
}

// g20Bridge checks one turn's calls: in go mode only the Node-only ops,
// with a kill switch on at least one of the ops it brings back.
func g20Bridge(t *testing.T, label, rt string, before map[string]int, keep map[string]bool, inGo bool, back []string) {
	t.Helper()
	if os.Getenv("ALMA_GO_BRIDGE_TRACE") != "1" || !strings.HasPrefix(os.Getenv("ALMA_CT_SERVER"), "go") {
		return
	}
	d := map[string]int{}
	for k, v := range g20Ops(t, rt) {
		if v-before[k] > 0 {
			d[k] = v - before[k]
		}
	}
	t.Logf("%s: bridge calls to Node %v", label, d)
	if inGo {
		for k := range d {
			if !keep[k] {
				t.Errorf("%s: %d %s call(s) to Node in go mode: %v", label, d[k], k, d)
			}
		}
		return
	}
	for _, k := range back {
		if d[k] > 0 {
			return
		}
	}
	if len(back) > 0 {
		t.Errorf("%s: none of %v went to Node with a kill switch on: %v", label, back, d)
	}
}

// g20Threads records the threads made since known (their rows, by title),
// with workspace ids, the model's provider and parent ids named.
func g20Threads(t *testing.T, c *ctClient, label string, known map[string]bool, norm func(string) string) []string {
	t.Helper()
	type row struct{ id, title, line string }
	var rows []row
	byID := map[string]string{}
	for _, x := range c.get("/api/threads?showExternal=true").Want(200).Arr() {
		m, _ := x.(map[string]any)
		if m == nil || known[str(m["id"])] {
			continue
		}
		id := str(m["id"])
		th := c.get("/api/threads/" + esc(id)).Want(200).Obj()
		if inner, ok := th["thread"].(map[string]any); ok {
			th = inner
		}
		byID[id] = str(th["title"])
		r := map[string]any{}
		for _, k := range []string{"title", "model", "workspaceId", "parentThreadId", "isIncognito"} {
			r[k] = th[k]
		}
		rows = append(rows, row{id: id, title: str(th["title"]), line: jsonStr(r)})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].line < rows[j].line })
	var out []string
	for _, r := range rows {
		l := r.line
		for id, title := range byID {
			l = strings.ReplaceAll(l, id, "<"+title+">")
		}
		out = append(out, label+" thread "+norm(l))
	}
	return out
}

// g20ChatLog is a groups log, its clock named.
func g20ChatLog(home, name string, norm func(string) string) []string {
	day := time.Now().UTC().Format("2006-01-02")
	b, err := os.ReadFile(filepath.Join(home, ".config", "astra-app", "groups", name+"_"+day+".log"))
	if err != nil {
		return []string{"chatlog " + name + " missing"}
	}
	clockRe := regexp.MustCompile(`(?m)^\[\d\d:\d\d:\d\d\]`)
	var out []string
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		out = append(out, "chatlog "+name+" "+norm(clockRe.ReplaceAllString(l, "[TIME]")))
	}
	return out
}

func g20Golden(t *testing.T, lines []string, name string) {
	t.Helper()
	got := strings.Join(lines, "\n") + "\n"
	golden := filepath.Join("testdata", name)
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

// g20Setup is the provider, tool model, the two workspaces (W mapped to
// the group channel, W2 made the default later) and the normalizer.
func g20Setup(t *testing.T, c *ctClient, llm *mockllm.Server, home string) (model, wID, w2ID string, norm func(string) string, known map[string]bool) {
	t.Helper()
	_, model = ctProvider(t, c, llm, "custom")
	pid := model[:strings.Index(model, ":")]
	mcToolModel(t, c, model)
	var ids []string
	for _, n := range []string{"ct-g20-ws", "ct-g20-ws2"} {
		dir := filepath.Join(home, n)
		os.MkdirAll(dir, 0o755)
		t.Cleanup(func() { os.RemoveAll(dir) })
		ids = append(ids, str(ctWorkspace(t, c, dir)["id"]))
	}
	defID := ""
	for _, x := range c.get("/api/workspaces").Want(200).Arr() {
		if m, _ := x.(map[string]any); m["isDefault"] == true {
			defID = str(m["id"])
		}
	}
	if defID == "" {
		t.Fatal("no default workspace")
	}
	known = map[string]bool{}
	for _, x := range c.get("/api/threads?showExternal=true").Want(200).Arr() {
		if m, _ := x.(map[string]any); m != nil {
			known[str(m["id"])] = true
		}
	}
	t.Cleanup(func() {
		for _, x := range c.get("/api/threads?showExternal=true").Want(200).Arr() {
			if m, _ := x.(map[string]any); m != nil && !known[str(m["id"])] {
				c.del("/api/threads/" + esc(str(m["id"])))
			}
		}
	})
	pidRe := regexp.MustCompile(regexp.QuoteMeta(pid))
	wsRe := strings.NewReplacer(ids[0], "<W>", ids[1], "<W2>", defID, "<default>")
	norm = func(s string) string { return wsRe.Replace(ctAuthNormalize(pidRe.ReplaceAllString(s, "<pid>"))) }
	return model, ids[0], ids[1], norm, known
}

func g20Commitments(llm *mockllm.Server, norm func(string) string) []string {
	var out []string
	for _, r := range llm.Requests() {
		if strings.Contains(string(r.Body), "COMMITMENT or PROMISE") {
			out = append(out, "llm commitment "+norm(string(r.Body)))
		}
	}
	return out
}

// TestCtDiscordG20: a DM (a new thread in the default workspace), a guild
// mention (the channel's thread in its mapped workspace), /new in the DM
// (a thread whose parent is the DM's), and a DM after the default
// workspace changed (the thread moved to it).
func TestCtDiscordG20(t *testing.T) {
	c := newClient(t)
	m := ctAuthServer(t)
	home := ctSandboxHome(t, c)
	gw := ctDiscordGateway(t)
	llm := ctLLM(t)
	model, wID, w2ID, norm, known := g20Setup(t, c, llm, home)

	people := filepath.Join(home, ".config", "astra-app", "people")
	os.MkdirAll(people, 0o755)
	os.WriteFile(filepath.Join(people, "Owner.md"), []byte("---\ndiscord_id: \"901\"\ndiscord_username: \"owner\"\n---\nDiscord user. First seen in Discord chat."), 0o644)
	os.WriteFile(filepath.Join(people, "Owner.avatar.discord.jpg"), []byte("jpg"), 0o644)
	groups := filepath.Join(home, ".config", "astra-app", "groups")
	clearGroups := func() {
		for _, n := range []string{"discord-state.json"} {
			os.Remove(filepath.Join(groups, n))
		}
		ls, _ := filepath.Glob(filepath.Join(groups, "discord_*.log"))
		for _, l := range ls {
			os.Remove(l)
		}
	}
	clearGroups()
	t.Cleanup(clearGroups)

	body := func(r *mockllm.Request) string { return string(r.Body) }
	llm.On(func(r *mockllm.Request) bool { return strings.Contains(body(r), "COMMITMENT or PROMISE") }, mockllm.Reply{Text: "NO"})
	llm.On(mockllm.MatchUserText("ctg20-dm2"), mockllm.Reply{Text: "Second DM answer."})
	llm.On(mockllm.MatchUserText("ctg20-guild"), mockllm.Reply{Text: "Guild answer from the mock."})
	llm.On(mockllm.MatchUserText("ctg20-dm1"), mockllm.Reply{Text: "First DM answer,\nover two lines."})
	llm.On(mockllm.MatchUserText("ctg20-link"), mockllm.Reply{Text: "Read the page and the note."})

	const api = "/discord.com/api/v10"
	const token = "ct-discord-g20-token"
	m.json("GET", api+"/gateway/bot", 200, map[string]any{
		"url": gw.url, "shards": 1,
		"session_start_limit": map[string]any{"total": 1000, "remaining": 999, "reset_after": 14400000, "max_concurrency": 1},
	})
	var sendMu sync.Mutex
	sendN := 300
	for _, ch := range []string{"651", "700"} {
		ch := ch
		m.on("POST", api+"/channels/"+ch+"/messages", func(w http.ResponseWriter, _ *http.Request, body string) {
			sendMu.Lock()
			sendN++
			id := sendN
			sendMu.Unlock()
			var in struct {
				Content string `json:"content"`
			}
			json.Unmarshal([]byte(body), &in)
			msg := ctDiscordMessage(fmt.Sprint(id), ctDiscordBot, in.Content)
			msg["channel_id"] = ch
			if ch == "651" {
				delete(msg, "guild_id")
			}
			ctAuthWrite(w, 200, msg)
		})
		m.on("POST", api+"/channels/"+ch+"/typing", func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(204) })
	}
	sends := func() int {
		return m.hitCount("POST", api+"/channels/651/messages") + m.hitCount("POST", api+"/channels/700/messages")
	}
	// G20c: a DM's link (fetched into the turn's context) and an
	// attachment (inlined), both served here.
	local := "http://127.0.0.1:" + os.Getenv("ALMA_CT_AUTH_PORT")
	m.on("GET", "/ctg20/page", func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, "<html><head><title> The ctg20 page </title></head><body><script>x()</script><p>Page body &amp; more words here.</p></body></html>")
	})
	m.on("GET", "/ctg20/note.txt", func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "note body")
	})
	var attach []any

	inGo := os.Getenv("ALMA_CT_SERVER") != "node"
	for _, e := range []string{"ALMA_NODE_DISCORD", "ALMA_NODE_CHANNEL_DISCORD", "ALMA_NODE_GEN_OWNER", "ALMA_NODE_GEN_REGISTRY", "ALMA_NODE_DC_THREADS", "ALMA_NODE_DC_LOG", "ALMA_NODE_DC_SIGNALS", "ALMA_NODE_DC_MEDIA", "ALMA_NODE_DC_LEDGER", "ALMA_NODE_DC_INPUT", "ALMA_NODE_DC_SEND"} {
		if os.Getenv(e) == "1" {
			inGo = false
		}
	}
	var back []string
	for e, ops := range map[string][]string{
		"ALMA_NODE_DC_THREADS": {"workspace"}, "ALMA_NODE_DC_LOG": {"inbound", "chat-log"},
		"ALMA_NODE_DC_SIGNALS": {"commitment"}, "ALMA_NODE_DC_MEDIA": {"media"},
		// G20c: the sends and the turn input need the ledger.
		"ALMA_NODE_DC_LEDGER": {"send", "turn-input"}, "ALMA_NODE_DC_SEND": {"send", "bot"},
		"ALMA_NODE_DC_INPUT": {"turn-input"},
	} {
		if os.Getenv(e) == "1" {
			back = append(back, ops...)
		}
	}
	// G20c: none. (The ⚡ on a turn's first tool call is still a bot call.)
	keep := map[string]bool{}

	var lines []string
	inheritRe := regexp.MustCompile(`from [a-z0-9]+…`)
	msgID := 610
	step := func(label, ch, text string, mention bool, want int) {
		t.Helper()
		ops := g20Ops(t, "discord-rt")
		before := sends()
		msgID++
		msg := ctDiscordMessage(fmt.Sprint(msgID), ctDiscordOwner, text)
		msg["channel_id"] = ch
		if ch == "651" {
			delete(msg, "guild_id")
			delete(msg, "member")
		}
		if mention {
			msg["mentions"] = []any{ctDiscordBot}
		}
		if attach != nil {
			msg["attachments"], attach = attach, nil
		}
		gw.dispatch("MESSAGE_CREATE", msg)
		deadline := time.Now().Add(60 * time.Second)
		for sends() < before+want {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d of %d sends; requests %v\nso far:\n%s", label, sends()-before, want, m.take(), strings.Join(lines, "\n"))
			}
			time.Sleep(50 * time.Millisecond)
		}
		// Past the bridge's 2 s finally timer.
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
			case q.Method == "POST" && strings.HasSuffix(q.Path, "/messages"):
				var in struct {
					Content string `json:"content"`
				}
				json.Unmarshal([]byte(q.Body), &in)
				lines = append(lines, fmt.Sprintf("%s > %s %q", label, q.Path, inheritRe.ReplaceAllString(ctDiscordBrainNorm(in.Content), "from ID…")))
			default:
				other = append(other, label+" other > "+ctDiscordNormalize(q.String()))
			}
		}
		sort.Strings(other)
		lines = append(lines, other...)
		lines = append(lines, fmt.Sprintf("%s typing %v", label, typing))
		// A command is no turn: of the switches, only the thread ops' and
		// the sends' apply.
		b := back
		if strings.HasPrefix(text, "/") {
			b = nil
			for _, op := range back {
				if op == "workspace" || op == "send" {
					b = append(b, op)
				}
			}
		}
		g20Bridge(t, label, "discord-rt", ops, keep, inGo, b)
		lines = append(lines, g20Threads(t, c, label, known, norm)...)
	}

	ctPatchSettingsUndo(t, c, map[string]any{"discord": map[string]any{
		"enabled": true, "botToken": token, "defaultModel": model, "channelWorkspaceMap": map[string]any{"700": wID},
	}})
	gw.waitFor(t, `"op":3,`)
	m.take()

	step("dm1", "651", "hello ctg20-dm1", false, 1)
	step("guild", "700", "<@900> hi ctg20-guild", true, 1)
	step("new", "651", "/new Fresh DM", false, 1)
	ctPatchSettingsUndo(t, c, map[string]any{"general": map[string]any{"defaultWorkspaceId": w2ID}})
	step("dm2", "651", "again ctg20-dm2", false, 1)
	attach = []any{map[string]any{
		"id": "880", "filename": "note.txt", "size": 9, "content_type": "text/plain",
		"url": local + "/ctg20/note.txt", "proxy_url": local + "/ctg20/note.txt",
	}}
	step("link", "651", "look "+local+"/ctg20/page ctg20-link", false, 1)

	// The link turn's text names the mock's port.
	portRe := regexp.MustCompile(`127\.0\.0\.1:\d+`)
	portNorm := func(s string) string { return portRe.ReplaceAllString(norm(s), "127.0.0.1:<port>") }
	lines = append(lines, g20ChatLog(home, "discord_651", portNorm)...)
	lines = append(lines, g20ChatLog(home, "discord_700", portNorm)...)
	lines = append(lines, g20Commitments(llm, norm)...)

	// G20c: each turn's context (the platform hint, the history, the
	// sender's profile, the link's page) and its parts (the attachment).
	clock := regexp.MustCompile(`\[(\d\d:\d\d|24:\d\d)\] `)
	countRe := regexp.MustCompile(`You know \d+ people`)
	osRe := regexp.MustCompile(`user's (macOS|Linux|Windows) computer`)
	reqs := llm.Requests()
	for _, k := range []string{"ctg20-dm1", "ctg20-guild", "ctg20-dm2", "ctg20-link"} {
		found := false
		for _, r := range reqs {
			if !r.Stream || !strings.Contains(string(r.Body), k) {
				continue
			}
			ctx, ok := tgBetween(r, "[System: The user is chatting via ", "\x00")
			if !ok {
				continue
			}
			found = true
			if i := strings.Index(ctx, "\n\n[Message sent-at: "); i >= 0 {
				ctx = ctx[:i]
			}
			ctx = osRe.ReplaceAllString(countRe.ReplaceAllString(clock.ReplaceAllString(ctx, "[hh:mm] "), "You know <n> people"), "user's <os> computer")
			if k != "ctg20-dm1" {
				if i := strings.Index(ctx, "\nSELFIE RULES: "); i >= 0 {
					ctx = ctx[i+1:]
				}
			}
			ctx = inheritRe.ReplaceAllString(ctDiscordBrainNorm(ctx), "from ID…")
			for _, l := range strings.Split(portNorm(ctx), "\n") {
				lines = append(lines, "context "+k+" | "+l)
			}
			if k == "ctg20-link" {
				rb := string(r.Body)
				lines = append(lines, fmt.Sprintf("parts %s | note base64 %v, text %v, named %v", k, strings.Contains(rb, "bm90ZSBib2R5"), strings.Contains(rb, "note body"), strings.Contains(rb, "note.txt")))
			}
			break
		}
		if !found {
			t.Errorf("%s: no turn context in the model requests", k)
		}
	}

	c.put("/api/settings", map[string]any{"discord": map[string]any{"enabled": false, "botToken": token}}).Want(200)
	gw.waitFor(t, "gw 1 closed")
	// The group ledger's state file, saved 2 s after the last change.
	time.Sleep(3000 * time.Millisecond)
	m.take()
	if st, err := os.ReadFile(filepath.Join(groups, "discord-state.json")); err != nil {
		t.Errorf("discord-state.json: %v", err)
	} else {
		numRe := regexp.MustCompile(`("(?:timestamp|651|700)": )\d+`)
		atRe := regexp.MustCompile(`"savedAt": "[^"]*"`)
		for _, l := range strings.Split(string(st), "\n") {
			l = inheritRe.ReplaceAllString(ctDiscordBrainNorm(l), "from ID…")
			lines = append(lines, "state | "+atRe.ReplaceAllString(numRe.ReplaceAllString(l, "${1}<ms>"), `"savedAt": "<iso>"`))
		}
	}
	g20Golden(t, lines, "discord-g20.golden.txt")
}

// TestCtFeishuG20: a DM, a group message that names Alma (its chat mapped
// to W), and the DM again after the default workspace changed, against the
// fake lark-cli of B95.
func TestCtFeishuG20(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	sandbox := b33Sandbox(t)
	llm := ctLLM(t)
	model, wID, w2ID, norm, known := g20Setup(t, c, llm, home)

	script, err := os.ReadFile(filepath.Join("..", "internal", "feishu", "testdata", "lark-cli"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(script)
	for _, r := range [][2]string{
		{`"event consume") exec sleep 120 ;;`, `"event consume") touch "$D/events"; exec tail -n 0 -f "$D/events" ;;
"api DELETE") echo '{"code":0,"data":{}}' ;;`},
		{`echo "$(pwd)|$*" >> "$D/log"`, `printf '%s|%s\n' "$(pwd)" "$*" >> "$D/log"`},
		// G20b: the fourth message replies to the bot's group answer (om_2).
		{`	*/bot/v3/info)`, `	*/om_g20in4) printf '%s\n' '{"code":0,"data":{"items":[{"message_id":"om_g20in4","chat_id":"oc_g20grp","msg_type":"text","body":{"content":"{\"text\":\"alma, about that ctg20-fsquote\"}"},"sender":{"id":"ou_owner","sender_type":"user"},"parent_id":"om_2"}]}}' ;;
	*/bot/v3/info)`},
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
	groups := filepath.Join(home, ".config", "astra-app", "groups")
	clearGroups := func() {
		os.Remove(filepath.Join(groups, "feishu-state.json"))
		ls, _ := filepath.Glob(filepath.Join(groups, "feishu_*.log"))
		for _, l := range ls {
			os.Remove(l)
		}
	}
	clearGroups()
	t.Cleanup(clearGroups)
	// G20b: the sender's people profile, matched by feishu_id.
	people := filepath.Join(home, ".config", "astra-app", "people")
	profile := filepath.Join(people, "Ctg20 Owner.md")
	if err := os.MkdirAll(people, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(profile, []byte("feishu_id: ou_owner\nnote: the G20 owner profile\n"), 0o644)
	t.Cleanup(func() { os.Remove(profile) })

	body := func(r *mockllm.Request) string { return string(r.Body) }
	llm.On(func(r *mockllm.Request) bool { return strings.Contains(body(r), "single emoji reaction") }, mockllm.Reply{Text: "none"})
	llm.On(func(r *mockllm.Request) bool { return strings.Contains(body(r), `Reply with ONLY \"YES\" or \"NO\"`) }, mockllm.Reply{Text: "NO"})
	llm.On(mockllm.MatchUserText("ctg20-fsquote"), mockllm.Reply{Text: "Quoted answer."})
	llm.On(mockllm.MatchUserText("ctg20-fs2"), mockllm.Reply{Text: "Second DM answer."})
	llm.On(mockllm.MatchUserText("ctg20-fsgroup"), mockllm.Reply{Text: "Group answer from the mock."})
	llm.On(mockllm.MatchUserText("ctg20-fs1"), mockllm.Reply{Text: "First DM answer,\nover two lines."})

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

	inGo := os.Getenv("ALMA_CT_SERVER") != "node"
	for _, e := range []string{"ALMA_NODE_FEISHU", "ALMA_NODE_CHANNEL_FEISHU", "ALMA_NODE_GEN_OWNER", "ALMA_NODE_GEN_REGISTRY", "ALMA_NODE_FS_THREADS", "ALMA_NODE_FS_LOG", "ALMA_NODE_FS_LEDGER", "ALMA_NODE_FS_SEND", "ALMA_NODE_FS_INPUT", "ALMA_NODE_FS_EVENTS"} {
		if os.Getenv(e) == "1" {
			inGo = false
		}
	}
	var back []string
	if os.Getenv("ALMA_NODE_FS_THREADS") == "1" {
		back = append(back, "workspace")
	}
	if os.Getenv("ALMA_NODE_FS_LOG") == "1" {
		back = append(back, "inbound", "chat-log", "tool-result-files")
	}
	// G20b: the ledger keeps the sends and the turn input (both need it).
	if os.Getenv("ALMA_NODE_FS_LEDGER") == "1" {
		back = append(back, "bot", "turn-input")
	}
	if os.Getenv("ALMA_NODE_FS_SEND") == "1" {
		back = append(back, "bot")
	}
	if os.Getenv("ALMA_NODE_FS_INPUT") == "1" {
		back = append(back, "turn-input")
	}
	keep := map[string]bool{}

	dataRe := regexp.MustCompile(` --data (\{.*\})$`)
	pathRe := regexp.MustCompile(`api POST (\S+)`)
	var lines []string
	seen := len(logLines())
	evN := 0
	step := func(label, chatID, chatType, text string, want int) {
		t.Helper()
		ops := g20Ops(t, "feishu-rt")
		before := sends()
		evN++
		ev := map[string]any{
			"event_id": fmt.Sprintf("ev_g20_%d", evN), "message_id": fmt.Sprintf("om_g20in%d", evN),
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
				t.Fatalf("%s: %d of %d sends\nlog:\n%s", label, sends()-before, want, strings.Join(logLines()[seen:], "\n"))
			}
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(2500 * time.Millisecond)
		all := logLines()
		if n := sends() - before; n != want {
			t.Errorf("%s: %d sends, want %d", label, n, want)
		}
		var reactions []string
		for _, l := range all[seen:] {
			_, args, _ := strings.Cut(l, "|")
			if strings.Contains(args, "/reactions") {
				f := strings.Fields(args)
				for i := range f {
					if f[i] == "api" && i+2 < len(f) {
						reactions = append(reactions, strings.TrimSpace(fmt.Sprintf("%s reaction %s %s %s", label, f[i+1], f[i+2], dataRe.FindString(args))))
						break
					}
				}
				continue
			}
			if !isSend(args) {
				continue
			}
			var d struct {
				ReceiveID string `json:"receive_id"`
				MsgType   string `json:"msg_type"`
				Content   string `json:"content"`
			}
			if m := dataRe.FindStringSubmatch(args); m != nil {
				json.Unmarshal([]byte(m[1]), &d)
			}
			ct := struct{ Text string }{larkText(d.Content)}
			p := ""
			if m := pathRe.FindStringSubmatch(args); m != nil {
				p = m[1]
			}
			lines = append(lines, fmt.Sprintf("%s > %s to=%q type=%s %q", label, p, d.ReceiveID, d.MsgType, ct.Text))
		}
		sort.Strings(reactions)
		lines = append(lines, reactions...)
		seen = len(all)
		g20Bridge(t, label, "feishu-rt", ops, keep, inGo, back)
		lines = append(lines, g20Threads(t, c, label, known, norm)...)
	}

	ctPatchSettingsUndo(t, c, map[string]any{"feishu": map[string]any{
		"enabled": true, "defaultModel": model, "channelWorkspaceMap": map[string]any{"oc_g20grp": wID},
	}})
	deadline := time.Now().Add(30 * time.Second)
	for !strings.Contains(strings.Join(logLines(), "\n"), "event consume") {
		if time.Now().After(deadline) {
			t.Fatalf("no event consumer:\n%s", strings.Join(logLines(), "\n"))
		}
		time.Sleep(100 * time.Millisecond)
	}
	seen = len(logLines())
	time.Sleep(500 * time.Millisecond)

	step("dm1", "oc_g20dm", "p2p", "hello ctg20-fs1", 1)
	step("group", "oc_g20grp", "group", "alma, answer ctg20-fsgroup please", 1)
	ctPatchSettingsUndo(t, c, map[string]any{"general": map[string]any{"defaultWorkspaceId": w2ID}})
	step("dm2", "oc_g20dm", "p2p", "again ctg20-fs2", 1)
	step("quote", "oc_g20grp", "group", "alma, about that ctg20-fsquote", 1)

	lines = append(lines, g20ChatLog(home, "feishu_oc_g20dm", norm)...)
	lines = append(lines, g20ChatLog(home, "feishu_oc_g20grp", norm)...)

	// G20b: each turn's context (the platform hint, the chat history, the
	// sender's profile) and its user text (the quoted reply).
	clock := regexp.MustCompile(`\[(\d\d:\d\d|24:\d\d)\] `)
	countRe := regexp.MustCompile(`You know \d+ people`)
	osRe := regexp.MustCompile(`user's (macOS|Linux|Windows) computer`)
	reqs := llm.Requests()
	for _, k := range []string{"ctg20-fs1", "ctg20-fsgroup", "ctg20-fs2", "ctg20-fsquote"} {
		found := false
		for _, r := range reqs {
			if !r.Stream || !strings.Contains(string(r.Body), k) {
				continue
			}
			ctx, ok := tgBetween(r, "[System: The user is chatting via ", "\x00")
			if !ok {
				continue
			}
			found = true
			// The send time the generation stamps on the turn is not the bridge's.
			if i := strings.Index(ctx, "\n\n[Message sent-at: "); i >= 0 {
				ctx = ctx[:i]
			}
			ctx = osRe.ReplaceAllString(countRe.ReplaceAllString(clock.ReplaceAllString(ctx, "[hh:mm] "), "You know <n> people"), "user's <os> computer")
			if k != "ctg20-fs1" {
				// The hint's fixed text once; then what follows the selfie rules.
				if i := strings.Index(ctx, "\nSELFIE RULES: "); i >= 0 {
					ctx = ctx[i+1:]
				}
			}
			for _, l := range strings.Split(norm(ctx), "\n") {
				lines = append(lines, "context "+k+" | "+l)
			}
			if u, ok := tgBetween(r, "（你回复了：", "\x00"); ok {
				for _, l := range strings.Split(norm(u), "\n") {
					lines = append(lines, "user "+k+" | "+l)
				}
			}
			break
		}
		if !found {
			t.Errorf("%s: no turn context in the model requests", k)
		}
	}

	c.put("/api/settings", map[string]any{"feishu": map[string]any{"enabled": false}}).Want(200)
	// The group ledger's state file, saved 2 s after the last change.
	time.Sleep(3000 * time.Millisecond)
	if st, err := os.ReadFile(filepath.Join(groups, "feishu-state.json")); err != nil {
		t.Errorf("feishu-state.json: %v", err)
	} else {
		numRe := regexp.MustCompile(`("(?:timestamp|oc_g20\w+)": )\d+`)
		atRe := regexp.MustCompile(`"savedAt": "[^"]*"`)
		for _, l := range strings.Split(string(st), "\n") {
			lines = append(lines, "state | "+atRe.ReplaceAllString(numRe.ReplaceAllString(l, "${1}<ms>"), `"savedAt": "<iso>"`))
		}
	}
	g20Golden(t, lines, "feishu-g20.golden.txt")
}
