//go:build contract

package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// G22: reads a lazy Go server answers while Node is idle — taskManager's
// records (tasks.json under the sandbox HOME), the thread loops, the
// local-embedding progress, the whisper models (their directory made as
// Node's constructor makes it), the speech engines (a fresh speech runtime)
// and the local TTS status (the child's paths from Go), the Chrome relay's
// and Computer Use's status (the bundled extension and the helper found
// from the child's paths), the recorder's default config and the team reads
// of a server in no team, the plugin reads with no plugin installed, the
// tools list, and the cron, heartbeat and personal reads of services Node
// starts at boot (no job, the heartbeat off, no personal state), the team
// status of a server neither hosting nor joined, herdr's info and setup (and
// POST /api/herdr/close's offline answer, and POST /api/herdr/put's) with no herdr on the machine, the speech model status and the reference
// search (skills, MCP servers, memories, the host's time zone and the
// thread hits the message FTS tops up). Each answer must be Node's, byte for byte, once a route only
// Node serves woke it. Run alone on a fresh lazy server the first
// answers are Go's:
//
//	ALMA_GO_LAZY_NODE=1 ALMA_CT_LAZY_FRESH=1 CT_RUN='^TestCtG22IdleReads$' sh server-go/scripts/contract.sh go
func TestCtG22IdleReads(t *testing.T) {
	c := newClient(t)
	data := os.Getenv("ALMA_CT_DATA")
	if data == "" {
		t.Skip("ALMA_CT_DATA is not set")
	}
	// contract.sh seeds tasks.json with running and created tasks for
	// TestCtAgentsB35: Node's startup cleanup marks those, so their reads are
	// Node's. Run alone on a fresh lazy server, before Node loaded the file,
	// the test puts its own settled records there (and the seed back after).
	fresh := os.Getenv("ALMA_GO_LAZY_NODE") == "1" && os.Getenv("ALMA_CT_LAZY_FRESH") == "1"
	if fresh {
		tasks := filepath.Join(filepath.Dir(data), ".config", "astra-app", "tasks", "tasks.json")
		rec := `[{"id":"g22-a","status":"completed","prompt":"say hi","subagentType":"general","2":"two","result":{"success":true,"result":"hi \u2603","completedAt":"2026-11-25T00:00:00.000Z"},"messages":[{"role":"user","content":"say hi"}],"createdAt":1764028800000,"updatedAt":"2026-11-25T00:00:01.000Z"},` +
			`{"id":"g22-b","status":"failed","n":1.5e300,"neg":-0,"updatedAt":1764028900000.7,"messages":[]},{"id":""},{"other":true},` +
			`{"id":"g22-a","status":"completed","prompt":"replaced","updatedAt":"2026-11-25T00:00:02.000Z","messages":[]}]`
		ctG22SwapFile(t, tasks, []byte(rec))
	}

	// The app's first GET /api/workspaces makes the default workspace, a
	// row a booted Node would have made already.
	c.get("/api/workspaces").Want(200)

	// Threads only the message FTS finds for the reference search's
	// top-up: their excerpts (the last reply, inline references stripped;
	// a message with no text).
	tok := mcToken("g22fts")
	db := ctDB(t)
	for i, m := range []string{
		`{"id":"a0","role":"user","parts":[{"type":"text","text":"hello @[Notes](alma://thread/g22x), not indexed"}]}`,
		`{"id":"a1","role":"assistant","parts":[{"type":"reasoning","text":"hm"},{"type":"text","text":"first"},{"type":"text","text":"  see @[Notes](alma://thread/g22x) for\n` + tok + `  "},{"type":"text","text":"  "}]}`,
		`{"id":"b0","role":"user","parts":[]}`,
	} {
		th := tok + "-" + string("aab"[i])
		at := "2020-01-0" + string(rune('1'+i)) + "T00:00:00.000Z"
		ctExec(t, db, `INSERT OR IGNORE INTO chat_threads (id, title, created_at, updated_at) VALUES (?, ?, ?, ?)`, th, "G22 "+string("aab"[i]), at, at)
		mid := th + "-m" + string(rune('0'+i))
		ctExec(t, db, `INSERT INTO chat_messages (id, thread_id, depth, message, timestamp, created_at, updated_at) VALUES (?, ?, 0, ?, ?, ?, ?)`, mid, th, m, at, at, at)
		if i > 0 { // the excerpt is the window's first message, a0
			ctExec(t, db, `INSERT INTO messages_fts(message_id, thread_id, content) VALUES (?, ?, ?)`, mid, th, "x "+tok)
		}
	}
	t.Cleanup(func() {
		ctExec(t, db, `DELETE FROM messages_fts WHERE thread_id LIKE ?`, tok+"-%")
		ctExec(t, db, `DELETE FROM chat_messages WHERE thread_id LIKE ?`, tok+"-%")
		ctExec(t, db, `DELETE FROM chat_threads WHERE id LIKE ?`, tok+"-%")
	})

	paths := []string{
		"/api/refs/search?q=" + tok + "&kinds=thread", "/api/refs/search?q=" + tok + "&kinds=thread&limitPerKind=1",
		"/api/refs/search?q=" + tok + "&kinds=thread&threadId=" + tok + "-a",
		"/api/agents/tasks/g22-a", "/api/agents/tasks/g22-b", "/api/agents/tasks/none",
		"/api/loops", "/api/local-embeddings/progress", "/api/whisper/models",
		"/api/tts/speech/engines", "/api/tts/local-status",
		"/api/chrome-relay/status", "/api/computer-use/status", "/api/activity-recorder/config",
		"/api/team/channels", "/api/team/channels/g22/messages", "/api/team/files/g22.txt",
		"/api/team/search?q=g22", "/api/team/policy", "/api/team/members", "/api/team/drafts",
		"/api/plugin-sign-in/prompts", "/api/plugins/ui-host", "/api/plugins/commands", "/api/plugin-themes",
		"/api/plugins", "/api/plugins/updates/known", "/api/plugins/updates", "/api/tools/list",
		"/api/cron/jobs", "/api/heartbeat/config", "/api/heartbeat/status", "/api/personal", "/api/personal/approvals",
		"/api/team/status", "/api/herdr/info", "/api/herdr/setup", "/api/tts/speech/model-status",
		"/api/refs/search?q=g22", "/api/refs/search?q=", "/api/refs/search?q=today&kinds=date",
		"/api/personal/runs",
		"/api/personal/past", "/api/personal/runs/g23-none", // G23
	}
	first := map[string]*ctResp{}
	for _, p := range paths {
		first[p] = c.get(p)
	}
	// The search itself is Go's whether or not Node is up (only its runtime
	// parts were Node's), so the FTS top-up is held to Node's answer here:
	// node mode runs the same wants.
	th := func(id, sub string) string {
		return `{"uri":"alma://thread/` + tok + id + `","kind":"thread","id":"` + tok + id + `","title":"G22 ` + id[1:] + `","subtitle":"` + sub + `","score":10}`
	}
	for p, want := range map[string]string{
		paths[0]: `{"query":"` + tok + `","results":[` + th("-b", "") + `,` + th("-a", "hello @Notes, not indexed") + `]}`,
		paths[1]: `{"query":"` + tok + `","results":[` + th("-b", "") + `]}`,
		paths[2]: `{"query":"` + tok + `","results":[` + th("-b", "") + `]}`,
	} {
		if got := strings.TrimSpace(string(first[p].Body)); first[p].Status != 200 || got != want {
			t.Fatalf("%s: %d %s, want %s", p, first[p].Status, got, want)
		}
	}
	// G23: `astra-app herdr close` on that machine, the hub's offline answer.
	closeBody := map[string]any{"pane": "g22-pane"}
	closed := c.post("/api/herdr/close", closeBody)
	// G23: `astra-app herdr put` there: its body check, then no such pane.
	putBodies := []any{
		map[string]any{"pane": " g22-pane ", "name": "sub/a 1.txt", "data": "aGk="},
		map[string]any{"pane": "g22-pane", "name": "..", "data": ""},
		map[string]any{"pane": "g22-pane", "name": "a.txt"},
		map[string]any{},
	}
	var puts []*ctResp
	for _, b := range putBodies {
		puts = append(puts, c.post("/api/herdr/put", b))
	}
	agents := c.get("/api/agents")
	if log := os.Getenv("ALMA_CT_SERVER_LOG"); fresh && log != "" {
		g21NoNode(t, log, "idle reads")
	}
	ctG22WakeNode(c)
	for _, p := range paths {
		second := c.get(p)
		if first[p].Status != second.Status || string(first[p].Body) != string(second.Body) {
			t.Fatalf("%s: idle %d %s, Node's %d %s", p, first[p].Status, first[p].Body, second.Status, second.Body)
		}
	}
	if again := c.post("/api/herdr/close", closeBody); closed.Status != again.Status || string(closed.Body) != string(again.Body) {
		t.Fatalf("herdr close: idle %d %s, Node's %d %s", closed.Status, closed.Body, again.Status, again.Body)
	}
	for i, b := range putBodies {
		if again := c.post("/api/herdr/put", b); puts[i].Status != again.Status || string(puts[i].Body) != string(again.Body) {
			t.Fatalf("herdr put %d: idle %d %s, Node's %d %s", i, puts[i].Status, puts[i].Body, again.Status, again.Body)
		}
	}
	if !fresh {
		return // /api/agents lists live tasks: an earlier test's may settle between the reads
	}
	again := c.get("/api/agents")
	if agents.Status != again.Status || string(agents.Body) != string(again.Body) {
		t.Fatalf("/api/agents: idle %d %.600s, Node's %d %.600s", agents.Status, agents.Body, again.Status, again.Body)
	}
}

// ctG22SwapFile puts body at p for the test and the old file (or none)
// back after it.
func ctG22SwapFile(t *testing.T, p string, body []byte) {
	t.Helper()
	old, err := os.ReadFile(p)
	had := err == nil
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, body, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if had {
			os.WriteFile(p, old, 0o644)
		} else {
			os.Remove(p)
		}
	})
}

// ctG22SettledTasks drops the seed's running and created tasks from
// tasks.json for a fresh lazy run alone, so the agents reads are Go's.
func ctG22SettledTasks(t *testing.T) {
	t.Helper()
	data := os.Getenv("ALMA_CT_DATA")
	if data == "" {
		return
	}
	p := filepath.Join(filepath.Dir(data), ".config", "astra-app", "tasks", "tasks.json")
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var all []map[string]any
	if json.Unmarshal(b, &all) != nil {
		return
	}
	kept := []map[string]any{}
	for _, r := range all {
		if st, _ := r["status"].(string); st != "running" && st != "created" {
			kept = append(kept, r)
		}
	}
	nb, _ := json.Marshal(kept)
	ctG22SwapFile(t, p, nb)
}

// ctG22WakeNode starts a lazy Node child (and waits for it): a route no
// Go handler knows goes to Node through the proxy, which wakes it. It
// carries a body: a plain request to a path no Node route takes is the
// catch-all's 404, which an idle server answers itself (G23). On a lazy
// server, a missing wake fails the test, as every comparison after it would
// set Go against Go (the first wake is logged, and Node stays up).
func ctG22WakeNode(c *ctClient) {
	c.t.Helper()
	c.post("/api/ct-g22-wake-node", map[string]any{"wake": true})
	log := os.Getenv("ALMA_CT_SERVER_LOG")
	if os.Getenv("ALMA_GO_LAZY_NODE") == "1" && os.Getenv("ALMA_CT_SERVER") == "go" && log != "" {
		if b, _ := os.ReadFile(log); !strings.Contains(string(b), "[GoLazy] wake") {
			c.t.Fatalf("ctG22WakeNode: Node is not up")
		}
	}
}
