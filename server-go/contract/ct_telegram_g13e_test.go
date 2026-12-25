//go:build contract

package contract

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// G13e: what a private turn still asked its bot in Node for is Go's —
// fatigue.json, the reaction and commitment checks, the workspace, the
// thread's title and workspace, and the pending tool callbacks that POST
// /api/reaction/set answers from. Two turns (a new thread, then a moved
// default workspace); during the first, the reaction route is called the
// way the set_reaction skill calls it. Recorded: the bot's requests (sorted
// per step), the route's answers, the thread row, fatigue.json, and the
// tool-model requests. In go mode a turn makes no bridge call to Node.
func TestCtTelegramG13e(t *testing.T) {
	llm := ctLLM(t)
	c0 := newClient(t)
	home := ctSandboxHome(t, c0)
	chats := filepath.Join(home, ".config", "astra-app", "chats")
	fatigue := filepath.Join(home, ".config", "astra-app", "fatigue.json")
	clear := func() {
		names, _ := filepath.Glob(filepath.Join(chats, "7474_*.log"))
		for _, n := range names {
			os.Remove(n)
		}
		os.Remove(fatigue)
	}
	clear()
	t.Cleanup(clear)
	_, model := ctProvider(t, c0, llm, "custom")
	pid := model[:strings.Index(model, ":")]
	mcToolModel(t, c0, model)
	body := func(r *mockllm.Request) string { return string(r.Body) }
	isReact := func(r *mockllm.Request) bool { return strings.Contains(body(r), "single emoji reaction") }
	isCommit := func(r *mockllm.Request) bool { return strings.Contains(body(r), "COMMITMENT or PROMISE") }
	llm.On(isReact, mockllm.Reply{Text: "👍"})
	llm.On(isCommit, mockllm.Reply{Text: "NO"})
	gate := make(chan struct{})
	llm.On(mockllm.MatchUserText("g13e-one"), mockllm.Reply{Text: "First reply.", Gate: gate})
	llm.On(mockllm.MatchUserText("g13e-two"), mockllm.Reply{Text: "Second reply."})

	// Workspaces: W (made here) and the built-in default.
	wsDir := filepath.Join(home, "ct-g13e-ws")
	os.MkdirAll(wsDir, 0o755)
	t.Cleanup(func() { os.RemoveAll(wsDir) })
	wID := str(ctWorkspace(t, c0, wsDir)["id"])
	defID := ""
	for _, x := range c0.get("/api/workspaces").Want(200).Arr() {
		if m, _ := x.(map[string]any); m["isDefault"] == true {
			defID = str(m["id"])
		}
	}
	if defID == "" {
		t.Fatal("no default workspace")
	}

	// fatigue.json, ten minutes after the last message, awake by hand 3 h ago.
	now := time.Now().UnixMilli()
	rest := now - 3*60*60*1000
	os.MkdirAll(filepath.Dir(fatigue), 0o755)
	os.WriteFile(fatigue, []byte(fmt.Sprintf(`{"fatigue":50,"messageCount":7,"lastMessageTime":%d,"lastRestTime":%d,"manualSleep":false,"manualWake":true}`, now-10*60*1000, rest)), 0o644)

	const chat = 7474
	h := newTGUpdates(t, "654:ct-g13e", 993, []any{fmt.Sprint(chat)}, map[string]any{"defaultModel": model})
	pidRe := regexp.MustCompile(regexp.QuoteMeta(pid))
	wsRe := strings.NewReplacer(wID, "<W>", defID, "<default>")
	h.norm = func(s string) string { return wsRe.Replace(ctAuthNormalize(pidRe.ReplaceAllString(s, "<pid>"))) }
	c := h.c

	from := map[string]any{"id": chat, "is_bot": false, "first_name": "Uma", "username": "ct_g13e_user"}
	pchat := map[string]any{"id": chat, "type": "private", "first_name": "Uma"}
	msgID := 90
	text := func(s string) map[string]any {
		msgID++
		return h.update("message", map[string]any{"message_id": msgID, "date": 1, "text": s, "chat": pchat, "from": from})
	}
	bridgeRe := regexp.MustCompile(`\[GoBridge\] call POST /__alma_go/telegram-rt op=bridge:`)
	bridgeCalls := regexp.MustCompile(`\[GoBridge\] call POST /__alma_go/telegram-rt op=bridge:[A-Za-z-]+`)
	inGo := tgSliceInGo("ALMA_NODE_TG_SIGNALS") && tgSliceInGo("ALMA_NODE_TG_THREADS") && tgSliceInGo("ALMA_NODE_TG_PENDING") &&
		os.Getenv("ALMA_NODE_CHANNEL_TELEGRAM") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" && os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
	traced := os.Getenv("ALMA_GO_BRIDGE_TRACE") == "1" && strings.HasPrefix(os.Getenv("ALMA_CT_SERVER"), "go")
	calls := func() string {
		data := b24Log(t)
		counts := map[string]int{}
		for _, m := range bridgeCalls.FindAllString(data, -1) {
			counts[m[strings.LastIndex(m, ":")+1:]]++
		}
		return fmt.Sprint(counts)
	}

	// collect: the bot's requests (typing aside) once want came and
	// nothing more for a moment, sorted.
	collect := func(label string, want int) {
		t.Helper()
		var got []string
		deadline := time.Now().Add(60 * time.Second)
		quiet := time.Now()
		typing := false
		for {
			for _, q := range h.m.take() {
				switch {
				case strings.HasSuffix(q.Path, "/getUpdates"):
					continue
				case strings.HasSuffix(q.Path, "/sendChatAction"):
					typing = true
				default:
					got = append(got, h.norm(q.String()))
				}
				quiet = time.Now()
			}
			if len(got) >= want && time.Since(quiet) > 1500*time.Millisecond {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d of %d requests: %v", label, len(got), want, got)
			}
			time.Sleep(50 * time.Millisecond)
		}
		if len(got) != want {
			t.Errorf("%s: %d requests, want %d", label, len(got), want)
		}
		sort.Strings(got)
		h.record(fmt.Sprintf("%s typing=%v", label, typing))
		for _, q := range got {
			h.record(label + " > " + q)
		}
	}
	reaction := func(label string, b map[string]any, code int) {
		t.Helper()
		v := c.post("/api/reaction/set", b).Want(code).Obj()
		h.record(fmt.Sprintf("%s reaction/set %d %s", label, code, h.norm(jsonStr(v))))
	}
	known := map[string]bool{}
	for _, x := range c.get("/api/threads?showExternal=true").Want(200).Arr() {
		if m, _ := x.(map[string]any); m != nil {
			known[str(m["id"])] = true
		}
	}
	cleaned := false
	// thread is the one thread the turns made (a full GET /api/threads/:id).
	thread := func(label string) {
		t.Helper()
		var ids, titles []string
		for _, x := range c.get("/api/threads?showExternal=true").Want(200).Arr() {
			if m, _ := x.(map[string]any); m != nil && !known[str(m["id"])] {
				ids = append(ids, str(m["id"]))
				titles = append(titles, str(m["title"]))
			}
		}
		if len(ids) != 1 {
			t.Fatalf("%s: new threads %v %q, want one", label, ids, titles)
		}
		if !cleaned {
			cleaned = true
			id := ids[0]
			t.Cleanup(func() { c.del("/api/threads/" + esc(id)) })
		}
		th := c.get("/api/threads/" + esc(ids[0])).Want(200).Obj()
		if inner, ok := th["thread"].(map[string]any); ok {
			th = inner
		}
		row := map[string]any{}
		for _, k := range []string{"title", "model", "workspaceId", "parentThreadId", "reasoningEffort", "enableArtifacts", "isIncognito"} {
			row[k] = th[k]
		}
		h.record(label + " thread " + h.norm(jsonStr(row)))
	}
	turnStart := 0
	turnBridge := func(label string) {
		n := tgLogCount(t, bridgeRe)
		if n < 0 || !traced {
			return
		}
		d := n - turnStart
		t.Logf("%s: %d bridge calls to Node (all so far: %s)", label, d, calls())
		if inGo && d != 0 {
			t.Errorf("%s: %d bridge calls to Node in go mode, want 0: %s", label, d, calls())
		}
		if !inGo && os.Getenv("ALMA_CT_SERVER") == "go" && d == 0 {
			t.Errorf("%s: no bridge call with a kill switch on", label)
		}
	}

	// Turn 1: a new thread in the default workspace; the reaction route
	// while it generates.
	turnStart = tgLogCount(t, bridgeRe)
	h.batches <- []any{text("hello g13e-one")}
	if _, ok := llm.WaitFor(60*time.Second, mockllm.MatchUserText("g13e-one")); !ok {
		t.Fatal("turn 1 did not reach the model")
	}
	time.Sleep(300 * time.Millisecond)
	reaction("during", map[string]any{"emoji": "🎉"}, 200)
	reaction("during", map[string]any{"emoji": "🔥", "messageId": 4242}, 200)
	reaction("during", map[string]any{}, 400)
	close(gate)
	collect("turn1", 4)
	turnBridge("turn1")
	reaction("after", map[string]any{"emoji": "😮"}, 200)
	thread("turn1")
	h.record("turn1 fatigue " + fatigueShape(t, fatigue, rest, now))

	// Turn 2: the global default workspace is now W.
	ctPatchSettingsUndo(t, c, map[string]any{"general": map[string]any{"defaultWorkspaceId": wID}})
	turnStart = tgLogCount(t, bridgeRe)
	h.batches <- []any{text("more g13e-two")}
	collect("turn2", 2)
	turnBridge("turn2")
	thread("turn2")
	h.record("turn2 fatigue " + fatigueShape(t, fatigue, rest, now))

	// The tool-model requests, in the order of their kind.
	var reacts, commits []string
	for _, r := range llm.Requests() {
		switch {
		case isReact(&r):
			reacts = append(reacts, h.norm(string(r.Body)))
		case isCommit(&r):
			commits = append(commits, h.norm(string(r.Body)))
		}
	}
	sort.Strings(reacts)
	for _, b := range reacts {
		h.record("llm react " + b)
	}
	for _, b := range commits {
		h.record("llm commitment " + b)
	}
	day := time.Now().UTC().Format("2006-01-02")
	data, _ := os.ReadFile(filepath.Join(chats, fmt.Sprintf("%d_%s.log", chat, day)))
	clockRe := regexp.MustCompile(`(?m)^\[\d\d:\d\d:\d\d\]`)
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		h.record("chatlog " + h.norm(clockRe.ReplaceAllString(l, "[TIME]")))
	}
	h.golden("telegram-g13e.golden.txt")
}

// fatigueShape is fatigue.json with its clock values named and fatigue
// rounded: the file's layout, keys and counts as written.
func fatigueShape(t *testing.T, p string, rest, start int64) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		return "missing"
	}
	numRe := regexp.MustCompile(`("(fatigue|lastMessageTime|lastRestTime)": )(-?[0-9.e+-]+)`)
	out := numRe.ReplaceAllStringFunc(string(b), func(m string) string {
		sm := numRe.FindStringSubmatch(m)
		var f float64
		fmt.Sscan(sm[3], &f)
		switch sm[2] {
		case "fatigue":
			return sm[1] + fmt.Sprint(math.Round(f))
		case "lastRestTime":
			if int64(f) == rest {
				return sm[1] + "<rest>"
			}
		case "lastMessageTime":
			if int64(f) >= start {
				return sm[1] + "<now>"
			}
		}
		return m
	})
	return strings.ReplaceAll(out, "\n", "⏎")
}
