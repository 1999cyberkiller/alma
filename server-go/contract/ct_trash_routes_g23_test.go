//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// G23: Recently Deleted's own routes — the list, a restore and a purge —
// answer, broadcast and write the same whichever server serves them; on a
// lazy Go server they no longer wake Node. Seeded entries (ids
// ct-g23tr-*) carry the payload snapshotThreadToTrash writes, with fixed
// timestamps: a restore puts back the thread (a deleted workspace and
// prompt app detached, a column the schema lacks dropped, is_generating
// 0), its messages (another thread's stray row left out) and side rows,
// rebuilds each message's FTS entry and reference links (role 'user', as
// Node indexes the stored string) and broadcasts thread_created; a purge
// takes the chat's own folder to the trash. FRESH, Node never starts; the
// broadcast is read on /ws/threads, so that run needs G7's local hub:
//
//	ALMA_GO_LAZY_NODE=1 ALMA_CT_LAZY_FRESH=1 ALMA_GO_TURN_BEGIN=1 CT_RUN='^TestCtTrashRoutesG23$' sh server-go/scripts/contract.sh go
func TestCtTrashRoutesG23(t *testing.T) {
	c := newClient(t)
	db := ctDB(t)
	ws := wsDial(t, "/ws/threads")
	fresh := os.Getenv("ALMA_GO_LAZY_NODE") == "1" && os.Getenv("ALMA_CT_LAZY_FRESH") == "1" && os.Getenv("ALMA_GO_TURN_BEGIN") != "0"
	logPath := os.Getenv("ALMA_CT_SERVER_LOG")
	// A route handed to Node (ALMA_NODE_TRASH_<step>=1) wakes a lazy Node,
	// and Node's start-up sweep (purgeExpiredThreadTrash, a post-listen
	// step) drops every entry deleted over 30 days ago: all the seeded ones,
	// and the restore below finds none. Such a run wakes Node before seeding
	// — after /ws/threads opened, so its client still crosses the handover —
	// and lets the sweep run first.
	handed := false
	for _, step := range []string{"LIST", "RESTORE", "PURGE"} {
		handed = handed || os.Getenv("ALMA_NODE_TRASH_"+step) == "1"
	}
	if handed && os.Getenv("ALMA_GO_LAZY_NODE") == "1" && os.Getenv("ALMA_CT_SERVER") == "go" && logPath != "" {
		ctG22WakeNode(c)
		ctEventually(t, "Node's post-listen steps (the trash sweep) ran", func() bool {
			b, _ := os.ReadFile(logPath)
			return strings.Contains(string(b), "[Startup] post-listen steps done")
		})
	}
	home := ctSandboxHome(t, c)
	const at = "2026-02-01T00:00:00.000Z"
	clean := func() {
		ctExec(t, db, `PRAGMA foreign_keys = OFF`)
		for _, q := range []string{
			`DELETE FROM chat_messages WHERE thread_id LIKE 'ct-g23tr-%'`,
			`DELETE FROM chat_threads WHERE id LIKE 'ct-g23tr-%'`,
			`DELETE FROM thread_trash WHERE thread_id LIKE 'ct-g23tr-%'`,
			`DELETE FROM turn_contexts WHERE thread_id LIKE 'ct-g23tr-%'`,
			`DELETE FROM reference_links WHERE thread_id LIKE 'ct-g23tr-%'`,
			`DELETE FROM reference_snippets WHERE thread_id LIKE 'ct-g23tr-%'`,
			`DELETE FROM usage_records WHERE thread_id LIKE 'ct-g23tr-%'`,
			`DELETE FROM messages_fts WHERE thread_id LIKE 'ct-g23tr-%'`,
			`DELETE FROM workspaces WHERE id LIKE 'ct-g23tr-%'`,
		} {
			ctExec(t, db, q)
		}
		ctExec(t, db, `PRAGMA foreign_keys = ON`)
	}
	clean()
	t.Cleanup(clean)

	ctExec(t, db, `INSERT INTO workspaces (id, path, name, created_at, updated_at) VALUES ('ct-g23tr-ws', ?, 'ws', ?, ?)`, t.TempDir(), at, at)
	name := uniq("g23tr-chat")
	dir := filepath.Join(home, "Documents", "Astra", "2026-11-26", name)
	ctWriteFile(t, dir, "notes.md", "notes")
	ctExec(t, db, `INSERT INTO workspaces (id, path, name, is_temporary, show_in_list, is_session, created_at, updated_at) VALUES ('ct-g23tr-sess', ?, 'chat', 0, 0, 1, ?, ?)`, dir, at, at)

	payload := func(id, wsID string) string {
		m := func(mid, role, text, parent string) string {
			return `{"id":"` + mid + `","thread_id":"` + id + `","parent_id":` + parent + `,"slot_id":null,"depth":0,"parent_tool_call_id":null,` +
				`"message":` + jsonStr(`{"id":"`+mid+`","role":"`+role+`","parts":[{"type":"text","text":`+jsonStr(text)+`}]}`) + `,` +
				`"timestamp":"` + at + `","metadata":"{}","created_at":"` + at + `","updated_at":"` + at + `","dropped":true}`
		}
		return `{"version":1,"tables":{` +
			`"chat_threads":[{"id":"` + id + `","title":"Trash <` + id + `> & co","model":"p:m","is_generating":1,"reasoning_effort":"high","metadata":"{\"a\":1}",` +
			`"created_at":"` + at + `","updated_at":"` + at + `","workspace_id":` + wsID + `,"artifact_workspace_id":"ct-g23tr-gone","prompt_app_id":"ct-g23tr-noapp","dropped_column":"x","is_favorited":1}],` +
			`"chat_messages":[` + m(id+"-m1", "user", "see @[Notes](alma://thread/ct-g23tr-ref) and 你好", "null") + `,` +
			m(id+"-m2", "assistant", "an answer", `"`+id+`-m1"`) + `,` +
			`{"id":"ct-g23tr-stray","thread_id":"ct-g23tr-other","depth":0,"message":"{}","timestamp":"` + at + `","created_at":"` + at + `","updated_at":"` + at + `"}],` +
			`"turn_contexts":[{"message_id":"` + id + `-m1","thread_id":"` + id + `","memory":"mem","dynamic":{"k":[1,true,null]},"created_at":"` + at + `"}],` +
			`"reference_links":[{"id":987654,"from_uri":"alma://thread/` + id + `/message/` + id + `-m1","to_uri":"alma://thread/ct-g23tr-old","to_kind":"thread","label":"Old","thread_id":"` + id + `","message_id":"` + id + `-m1","slot_id":null,"role":"assistant","source":"message","created_at":"` + at + `"},` +
			`{"id":987655,"from_uri":"alma://thread/` + id + `","to_uri":"alma://thread/ct-g23tr-pinned","to_kind":"thread","label":"Pinned","thread_id":"` + id + `","message_id":null,"slot_id":null,"role":null,"source":"manual","created_at":"` + at + `"}],` +
			`"reference_snippets":[{"id":"ct-g23tr-snip-` + id + `","thread_id":"` + id + `","message_id":"` + id + `-m2","slot_id":null,"text":"an answer","text_hash":"h","title":null,"created_at":"` + at + `"}],` +
			`"usage_records":[{"id":"ct-g23tr-u-` + id + `","message_id":"` + id + `-m2","thread_id":"` + id + `","model":"m","provider_id":"p","date":"2026-02-01","input_tokens":10,"output_tokens":2.5,"cached_input_tokens":0,"cache_write_input_tokens":0,"reasoning_tokens":0,"total_tokens":12,"timestamp":"` + at + `","created_at":"` + at + `"}]}}`
	}
	entry := func(id, wsID, deleted string) {
		var w any
		if wsID != "null" {
			w = strings.Trim(wsID, `"`)
		}
		ctExec(t, db, `INSERT INTO thread_trash (thread_id, title, workspace_id, artifact_workspace_id, message_count, deleted_at, payload) VALUES (?, ?, ?, NULL, 1, ?, ?)`,
			id, "Trash <"+id+"> & co", w, deleted, payload(id, wsID))
	}
	entry("ct-g23tr-a", `"ct-g23tr-ws"`, "2026-03-01T10:11:12.345Z")
	entry("ct-g23tr-b", "null", "2026-02-15T00:00:00.000Z")
	entry("ct-g23tr-c", "null", "2025-12-31T23:59:59.999Z")
	entry("ct-g23tr-d", `"ct-g23tr-sess"`, "2026-01-15T00:00:00.000Z")
	ctExec(t, db, `INSERT INTO chat_threads (id, title, created_at, updated_at) VALUES ('ct-g23tr-b', 'live b', ?, ?)`, at, at)

	rec := &b32Rec{}
	list := func(label string) {
		res := c.get("/api/trash/threads").Want(200)
		var mine []string
		threads, _ := dig(res.JSON(), "threads").([]any)
		for _, e := range threads {
			if m, _ := e.(map[string]any); strings.HasPrefix(str(m["id"]), "ct-g23tr-") {
				mine = append(mine, jsonStr(m))
			}
		}
		rec.line("%s list: %s", label, strings.Join(mine, " | "))
	}
	rowsOf := func(label, q string, args ...any) {
		rows, err := db.Query(q, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			var parts []string
			for i, col := range cols {
				v := vals[i]
				if b, ok := v.([]byte); ok {
					v = string(b)
				}
				parts = append(parts, col+"="+jsonStr(v)+typeTag(v))
			}
			rec.line("  %s %s", label, strings.Join(parts, " "))
		}
	}
	state := func(id string) {
		rowsOf("thread", `SELECT id, title, model, is_generating, reasoning_effort, metadata, workspace_id, artifact_workspace_id, prompt_app_id, is_favorited, created_at, updated_at FROM chat_threads WHERE id = ?`, id)
		rowsOf("message", `SELECT id, thread_id, parent_id, depth, message, timestamp, metadata FROM chat_messages WHERE thread_id = ? OR id = 'ct-g23tr-stray' ORDER BY id`, id)
		rowsOf("fts", `SELECT message_id, thread_id, content FROM messages_fts WHERE thread_id = ? ORDER BY message_id`, id)
		rowsOf("link", `SELECT from_uri, to_uri, to_kind, label, message_id, slot_id, role, source FROM reference_links WHERE thread_id = ? ORDER BY from_uri, to_uri`, id)
		rowsOf("turn_context", `SELECT message_id, memory, dynamic, created_at FROM turn_contexts WHERE thread_id = ?`, id)
		rowsOf("snippet", `SELECT id, message_id, text FROM reference_snippets WHERE thread_id = ?`, id)
		rowsOf("usage", `SELECT id, input_tokens, output_tokens, total_tokens FROM usage_records WHERE thread_id = ?`, id)
		rowsOf("trash", `SELECT thread_id, title FROM thread_trash WHERE thread_id = ?`, id)
	}
	created := func(label string, mark int, id string) {
		ws.synced()
		for _, raw := range ws.rawSince(mark) {
			if strings.Contains(raw, `"thread_created"`) && strings.Contains(raw, `"`+id+`"`) {
				rec.line("  %s broadcast %s", label, frameStamp.ReplaceAllString(raw, ""))
			}
		}
	}

	// route: GET /api/trash/threads
	list("seeded")
	// route: POST /api/trash/threads/:id/restore
	mark := ws.mark()
	rec.resp("restore a", c.post("/api/trash/threads/ct-g23tr-a/restore", nil), false)
	eventually(t, 10*time.Second, "thread_created", func() bool {
		for _, raw := range ws.rawSince(mark) {
			if strings.Contains(raw, `"thread_created"`) && strings.Contains(raw, `"ct-g23tr-a"`) {
				return true
			}
		}
		return false
	})
	created("restore a", mark, "ct-g23tr-a")
	state("ct-g23tr-a")
	rec.resp("restore a again", c.post("/api/trash/threads/ct-g23tr-a/restore", nil), false)
	rec.resp("restore b (live)", c.post("/api/trash/threads/ct-g23tr-b/restore", nil), false)
	state("ct-g23tr-b")
	rec.resp("restore missing", c.post("/api/trash/threads/ct-g23tr-none/restore", nil), false)
	// route: DELETE /api/trash/threads/:id
	rec.resp("purge c", c.del("/api/trash/threads/ct-g23tr-c"), false)
	rec.resp("purge c again", c.del("/api/trash/threads/ct-g23tr-c"), false)
	rec.resp("purge d", c.del("/api/trash/threads/ct-g23tr-d"), false)
	ctEventually(t, "the purged chat's folder goes", func() bool {
		var n int
		db.QueryRow(`SELECT count(*) FROM workspaces WHERE id = 'ct-g23tr-sess'`).Scan(&n) //nolint:errcheck
		_, err := os.Stat(dir)
		return n == 0 && os.IsNotExist(err)
	})
	if b, err := os.ReadFile(filepath.Join(ctHomeTrash(home), name, "notes.md")); err != nil || string(b) != "notes" {
		t.Fatalf("the chat folder in the trash: %q %v", b, err)
	}
	rec.line("purge d: folder trashed, workspace row gone")
	list("after")
	if fresh && !handed && logPath != "" {
		g21NoNode(t, logPath, "trash routes")
	}
	goldenCompare(t, "trash-routes-g23.golden.txt", rec.lines)
}

// frameStamp is a frame's send time.
var frameStamp = regexp.MustCompile(`,"timestamp":"[^"]*"`)

// typeTag marks a value's SQLite storage class where JSON would hide it.
func typeTag(v any) string {
	switch v.(type) {
	case int64:
		return ":int"
	case float64:
		return ":real"
	}
	return ""
}
