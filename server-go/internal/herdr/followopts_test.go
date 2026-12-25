package herdr

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const followOptsSchema = `CREATE TABLE workspaces (id TEXT PRIMARY KEY, path TEXT NOT NULL, name TEXT NOT NULL,
	show_in_list INTEGER NOT NULL DEFAULT 1, is_worktree INTEGER NOT NULL DEFAULT 0, archived_at TEXT,
	created_at TEXT NOT NULL);
INSERT INTO workspaces (id, path, name, created_at) VALUES ('ws-old', '/a', 'Site', '2026-01-01T00:00:00Z');
INSERT INTO workspaces (id, path, name, created_at) VALUES ('ws-new', '/b', 'site', '2026-02-01T00:00:00Z');
INSERT INTO workspaces (id, path, name, created_at, archived_at) VALUES ('ws-arch', '/c', 'Gone', '2026-03-01T00:00:00Z', '2026-03-02');
INSERT INTO workspaces (id, path, name, created_at, is_worktree) VALUES ('ws-wt', '/d', 'Tree', '2026-03-01T00:00:00Z', 1);
INSERT INTO workspaces (id, path, name, created_at, show_in_list) VALUES ('ws-hid', '/e', 'Hidden', '2026-03-01T00:00:00Z', 0);`

// lastWatch is the last watch op's watch.
func (f *fakeHub) lastWatch() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.log) - 1; i >= 0; i-- {
		if f.log[i] == "watch" {
			return js(f.args[i].Val("watch"))
		}
	}
	return ""
}

// G141: `astra-app herdr follow --nudge-after/--max-nudges/--project` reach the
// watch (index.ts followOptions), checked after the chat is found.
func TestG141FollowOptions(t *testing.T) {
	f := newHub()
	f.snap = testSnap()
	f.stops = true
	f.follower["t9"] = "main"
	reg, s := hubReg(f)
	db := routetest.DB(t, followOptsSchema)
	s.DB = func() *sql.DB { return db }
	post := func(extra string) any {
		t.Helper()
		return routetest.Obj(t, reg, "POST", "/api/herdr/follow", `{"pane":"p1","task":"fix it","thread_id":"t9"`+extra+`}`, 200)
	}
	const base = `{"paneId":"p1","threadId":"main","task":"fix it","workspace":"Alma","workspaceId":"w1","agent":"claude"`
	ok := `{"ok":true,"followed":true}`

	// Nothing given (null and "" are not given): the six fields only.
	wantJSON(t, post(`,"nudge_after":null,"max_nudges":"","project":"  "`), ok)
	if w := f.lastWatch(); w != base+`}` {
		t.Fatal(w)
	}
	// Minutes (strings too, as Number reads them), rounded to ms; a whole count.
	wantJSON(t, post(`,"nudge_after":"7.5","max_nudges":0`), ok)
	if w := f.lastWatch(); w != base+`,"nudgeMs":450000,"maxNudges":0}` {
		t.Fatal(w)
	}
	wantJSON(t, post(`,"nudge_after":5.00001,"max_nudges":"3"`), ok)
	if w := f.lastWatch(); w != base+`,"nudgeMs":300001,"maxNudges":3}` {
		t.Fatal(w)
	}
	for _, v := range []string{`4.9`, `"abc"`, `true`, `{}`, `"1e999"`} {
		wantJSON(t, post(`,"nudge_after":`+v), `{"error":{"code":"bad_request","message":"--nudge-after takes minutes, at least 5"}}`)
	}
	for _, v := range []string{`-1`, `1.5`, `"x"`, `[1,2]`} {
		wantJSON(t, post(`,"max_nudges":`+v), `{"error":{"code":"bad_request","message":"--max-nudges takes a whole number, 0 for never"}}`)
	}
	// A project by id (any row), else by name, case aside: the newest of the list's.
	for _, c := range []struct{ project, id string }{
		{"ws-arch", "ws-arch"}, {" ws-old ", "ws-old"}, {"SITE", "ws-new"}, {"site", "ws-new"},
	} {
		wantJSON(t, post(`,"project":"`+c.project+`"`), ok)
		if w := f.lastWatch(); w != base+`,"projectId":"`+c.id+`"}` {
			t.Fatal(c.project, w)
		}
	}
	for _, p := range []string{"Gone", "tree", "Hidden", "nope"} {
		wantJSON(t, post(`,"project":"`+p+`"`), `{"error":{"code":"project_not_found","message":"no project \"`+p+`\""}}`)
	}
	// The chat is looked for first.
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/follow", `{"pane":"p7","task":"x","thread_id":"t9","nudge_after":1}`, 200),
		`{"error":{"code":"pane_not_found","message":"no chat p7; see astra-app herdr chats"}}`)
	// A name Go lowers its own way, or no database: Node's.
	wantDefer(t, reg, "POST", "/api/herdr/follow", `{"pane":"p1","task":"x","thread_id":"t9","project":"İstanbul"}`)
	s.DB = func() *sql.DB { return nil }
	wantDefer(t, reg, "POST", "/api/herdr/follow", `{"pane":"p1","task":"x","thread_id":"t9","project":"site"}`)
	wantJSON(t, post(`,"nudge_after":6`), ok) // no project: no lookup
}

// The runtime's watch op keeps the options, and they reach the watch.
func TestG141RuntimeWatchOptions(t *testing.T) {
	r := &Runtime{Watches: NewTaskWatches("", func() float64 { return 1000 }, func() {})}
	hub := r.RuntimeHub(RuntimeHubOptions{})
	op := func(body string) (*jsonx.Object, error) {
		v, err := jsonx.Parse([]byte(body))
		if err != nil {
			t.Fatal(err)
		}
		o, _, err := hub(t.Context(), "watch", v.(*jsonx.Object))
		return o, err
	}
	const six = `"paneId":"p1","threadId":"m","task":"t","workspace":"W","workspaceId":"w1","agent":"claude"`
	if _, err := op(`{"watch":{` + six + `,"nudgeMs":600000,"maxNudges":2,"projectId":"ws-1"}}`); err != nil {
		t.Fatal(err)
	}
	w := r.Watches.Get("p1")
	if w == nil || js(w.Val("nudgeMs")) != "600000" || js(w.Val("maxNudges")) != "2" || w.Val("projectId") != "ws-1" {
		t.Fatal(js(w))
	}
	for _, bad := range []string{`"nudgeMs":"6"`, `"maxNudges":null`, `"projectId":3`} {
		if _, err := op(`{"watch":{` + six + `,` + bad + `}}`); err == nil {
			t.Fatal(bad)
		}
	}
}

// Node's followOptions and its bridge's watch op, as ported.
func TestG141FollowOptionsNodeSource(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "herdr", "index.ts"))
	if err != nil {
		t.Skip(err)
	}
	for _, want := range []string{
		"const MIN_NUDGE_MINUTES = 5;",
		"if (!Number.isFinite(m) || m < MIN_NUDGE_MINUTES) return bad(`--nudge-after takes minutes, at least ${MIN_NUDGE_MINUTES}`);",
		"out.nudgeMs = Math.round(m * 60_000);",
		"if (!Number.isInteger(n) || n < 0) return bad('--max-nudges takes a whole number, 0 for never');",
		"if (!id) return { error: { code: 'project_not_found', message: `no project \"${project}\"` } };",
		"const opts = followOptions(b, options.projectOf);",
	} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("index.ts lost %q", want)
		}
	}
	bridge, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "go-b88-bridge.ts"))
	if err != nil {
		t.Skip(err)
	}
	if !strings.Contains(string(bridge), "for (const k of ['nudgeMs', 'maxNudges'] as const) {") {
		t.Fatal("the bridge's watch op drops the follow's options")
	}
	srv, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "server.ts"))
	if err != nil {
		t.Skip(err)
	}
	if !strings.Contains(string(srv), "const byId = databaseService.getWorkspaceById(idOrName);") {
		t.Fatal("server.ts projectOf changed")
	}
}
