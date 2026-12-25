package teamhost

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const viewsSchema = `
CREATE TABLE team_members (id TEXT PRIMARY KEY, name TEXT NOT NULL, role TEXT NOT NULL, status TEXT NOT NULL, token_hash TEXT,
  invited_at TEXT NOT NULL, joined_at TEXT, revoked_at TEXT, last_seen_at TEXT, avatar TEXT);
CREATE TABLE team_channels (thread_id TEXT PRIMARY KEY, name TEXT NOT NULL, kind TEXT NOT NULL DEFAULT 'channel', created_at TEXT NOT NULL, archived_at TEXT);
CREATE TABLE chat_threads (id TEXT PRIMARY KEY NOT NULL, title TEXT NOT NULL, model TEXT, tools TEXT, tools_compact_view INTEGER,
 prompt_app_id TEXT, workspace_id TEXT, artifact_workspace_id TEXT,
 is_generating INTEGER DEFAULT 0, is_favorited INTEGER DEFAULT 0, is_favorite_pinned INTEGER DEFAULT 0, favorite_pinned_order INTEGER,
 sidebar_pin_slot INTEGER, is_incognito INTEGER DEFAULT 0, enable_artifacts INTEGER DEFAULT 0, parent_thread_id TEXT,
 reasoning_effort TEXT DEFAULT 'medium', fast_mode INTEGER, skill_ids TEXT, metadata TEXT DEFAULT '{}', created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE chat_messages (id TEXT PRIMARY KEY NOT NULL, thread_id TEXT NOT NULL REFERENCES chat_threads(id) ON DELETE CASCADE, parent_id TEXT, slot_id TEXT,
 depth INTEGER NOT NULL DEFAULT 0, parent_tool_call_id TEXT, message TEXT NOT NULL, timestamp TEXT NOT NULL, metadata TEXT DEFAULT '{}',
 created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
`

const chron = `{"firstUserMessageAt":"2026-01-01T00:00:00.000Z","lastUserMessageAt":"2026-01-01T00:00:00.000Z","coverage":"active-path"}`

// newViewsFake is a listener reading a real chat database, with Node's
// busy op answered from busyIDs.
func newViewsFake(t *testing.T, busyIDs ...string) (*fakeNode, *Runtime, *sql.DB) {
	t.Helper()
	db := routetest.DB(t, viewsSchema)
	f, rt := newFake(t)
	inner := rt.cfg.RT
	rt.cfg.RT = func(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
		if b.Val("op") != "busy" {
			return inner(ctx, b)
		}
		f.mu.Lock()
		f.calls = append(f.calls, "busy "+jsonx.MarshalString(b.Val("ids")))
		f.mu.Unlock()
		var out []any
		for _, id := range b.Val("ids").([]any) {
			hit := false
			for _, x := range busyIDs {
				hit = hit || x == id
			}
			out = append(out, hit)
		}
		o := jsonx.NewObject()
		o.Set("busy", out)
		return o, nil
	}
	rt.cfg.DB = func() *sql.DB { return db }
	rt.cfg.DataDir = t.TempDir()
	rt.cfg.PublicPort = 24001
	rt.cfg.Settings = func(context.Context) (*jsonx.Object, error) {
		v, _ := jsonx.Parse([]byte(`{"team":{"host":{"name":"Org","email":"org@example.test"}}}`))
		o, _ := jsonx.AsObject(v)
		return o, nil
	}
	addMember(t, db, "m1", "Ann", "alma_tm_good")
	return f, rt, db
}

func vexec(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}

// teamThread is a settled channel thread (getThreadWithMessages reads it
// without writing): a user message, then an assistant one.
func teamThread(t *testing.T, db *sql.DB, id, name, kind, created, userMsg, userMeta, asstMsg string) {
	t.Helper()
	vexec(t, db, `INSERT INTO team_channels (thread_id, name, kind, created_at) VALUES (?, ?, ?, ?)`, id, name, kind, created)
	vexec(t, db, `INSERT INTO chat_threads (id, title, metadata, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		id, "Title "+id, `{"activePath":["`+id+`-u","`+id+`-a"],"_activePathRebuilt":true,"chronology":`+chron+`}`, created, "2026-02-0"+created[len(created)-1:]+"T00:00:00.000Z")
	vexec(t, db, `INSERT INTO chat_messages (id, thread_id, slot_id, message, metadata, timestamp, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id+"-u", id, id+"-u", userMsg, userMeta, "2026-01-01T00:00:00.000Z", "2026-01-01T00:00:00.000Z", "2026-01-01T00:00:00.000Z")
	vexec(t, db, `INSERT INTO chat_messages (id, thread_id, parent_id, slot_id, depth, message, timestamp, created_at, updated_at) VALUES (?, ?, ?, ?, 1, ?, ?, ?, ?)`,
		id+"-a", id, id+"-u", id+"-a", asstMsg, "2026-01-01T00:00:0"+created[len(created)-1:]+".000Z", "2026-01-01T00:00:01.000Z", "2026-01-01T00:00:01.000Z")
}

func TestGoChannelViews(t *testing.T) {
	f, rt, db := newViewsFake(t, "c2")
	teamThread(t, db, "c1", "general", "channel", "2026-01-01", `{"role":"user","parts":[{"type":"text","text":"Hello Deploy"},{"type":"file","url":"http://localhost:24001/api/gallery/cache/a%20b.png","mediaType":"image/png"}]}`, `{"source":"team","teamAuthor":{"memberId":"m1","name":"Ann"}}`,
		`{"role":"assistant","parts":[{"type":"text","text":"ok"},{"type":"tool-x","output":{"image_url":"http://localhost:24001/api/gallery/cache/z.png?x#y"}}]}`)
	teamThread(t, db, "c2", "shared", "thread", "2026-01-02", `{"role":"user","parts":[{"type":"text","text":"deploy now"}]}`, `{}`,
		`{"role":"assistant","parts":[{"type":"file","url":"http://localhost:9/api/gallery/cache/q.png"}]}`)

	// channels: thread kind is named by its title; generating from Node.
	res, body := get(t, rt, "GET", "/api/team/channels", "Bearer alma_tm_good", nil)
	want := `{"channels":[{"threadId":"c1","name":"general","kind":"channel","createdAt":"2026-01-01","archivedAt":null,"generating":false,"messageCount":2,"lastMessageAt":"2026-02-01T00:00:00.000Z"},` +
		`{"threadId":"c2","name":"Title c2","kind":"thread","createdAt":"2026-01-02","archivedAt":null,"generating":true,"messageCount":2,"lastMessageAt":"2026-02-02T00:00:00.000Z"}]}`
	if res.StatusCode != 200 || body != want {
		t.Fatalf("channels: %d %s", res.StatusCode, body)
	}
	if !strings.Contains(strings.Join(f.calls, "|"), `busy ["c1","c2"]`) {
		t.Fatalf("calls: %v", f.calls)
	}
	if res, body := get(t, rt, "GET", "/api/team/channels", "Bearer nope", nil); res.StatusCode != 401 || body != `{"error":"Unauthorized"}` {
		t.Fatalf("channels unauth: %d %s", res.StatusCode, body)
	}

	// messages: files rewritten, the organizer named, enrich metadata kept.
	res, body = get(t, rt, "GET", "/api/team/channels/c1/messages", "Bearer alma_tm_good", nil)
	want = `{"messages":[{"id":"c1-u","threadId":"c1","role":"user","parts":[{"type":"text","text":"Hello Deploy"},{"type":"file","url":"/api/team/files/a%20b.png","mediaType":"image/png"}],"timestamp":"2026-01-01T00:00:00.000Z","metadata":{"source":"team","teamAuthor":{"memberId":"m1","name":"Ann"},"slotId":"c1-u","depth":0,"versionIndex":0,"versionCount":1}},` +
		`{"id":"c1-a","threadId":"c1","role":"assistant","parts":[{"type":"text","text":"ok"},{"type":"tool-x","output":{"image_url":"/api/team/files/z.png"}}],"timestamp":"2026-01-01T00:00:01.000Z","metadata":{"slotId":"c1-a","depth":1,"versionIndex":0,"versionCount":1}}]}`
	if res.StatusCode != 200 || body != want {
		t.Fatalf("messages: %d %s", res.StatusCode, body)
	}
	res, body = get(t, rt, "GET", "/api/team/channels/c2/messages", "Bearer alma_tm_good", nil)
	if res.StatusCode != 200 || !strings.Contains(body, `"teamAuthor":{"memberId":"organizer","name":"Org","avatar":"`) || !strings.Contains(body, `"url":"http://localhost:9/api/gallery/cache/q.png"`) {
		t.Fatalf("messages c2: %d %s", res.StatusCode, body)
	}
	if res, body := get(t, rt, "GET", "/api/team/channels/nope/messages", "Bearer alma_tm_good", nil); res.StatusCode != 404 || body != `{"error":"Not a team channel"}` {
		t.Fatalf("messages 404: %d %s", res.StatusCode, body)
	}

	// search: case-insensitive, newest first, with the channel's name.
	res, body = get(t, rt, "GET", "/api/team/search?q=+DEPLOY+", "Bearer alma_tm_good", nil)
	if res.StatusCode != 200 || !strings.HasPrefix(body, `{"results":[{"id":"c1-u",`) || !strings.Contains(body, `"channelName":"general","channelKind":"channel"},{"id":"c2-u"`) ||
		!strings.HasSuffix(body, `"channelName":"Title c2","channelKind":"thread"}]}`) {
		t.Fatalf("search: %d %s", res.StatusCode, body)
	}
	for _, q := range []string{"", "?q=", "?q=a&q=b", "?x=deploy"} {
		if res, body := get(t, rt, "GET", "/api/team/search"+q, "Bearer alma_tm_good", nil); res.StatusCode != 200 || body != `{"results":[]}` {
			t.Fatalf("search %q: %d %s", q, res.StatusCode, body)
		}
	}
	for _, c := range f.calls {
		if strings.HasPrefix(c, "view") {
			t.Fatalf("a view went through Node: %v", f.calls)
		}
	}
}

// What Go cannot answer as Node does goes through the bridge's view op.
func TestGoChannelViewsDefer(t *testing.T) {
	f, rt, db := newViewsFake(t)
	teamThread(t, db, "c1", "general", "channel", "2026-01-01", `{"role":"user","parts":[{"type":"text","text":"ΣΑΣ"}]}`, `{}`,
		`{"role":"assistant","parts":[{"type":"tool-shot","state":"output-available","output":{"image_base64":"AAAAAAAAAAAAAAAAAAAA"}}]}`)
	for _, p := range []string{"/api/team/channels/c1/messages", "/api/team/search?q=x", "/api/team/search?q=%E0", "/api/team/channels/%E0/messages"} {
		f.calls = nil
		get(t, rt, "GET", p, "Bearer alma_tm_good", nil)
		if len(f.calls) == 0 || !strings.HasPrefix(f.calls[len(f.calls)-1], "view:") {
			t.Fatalf("%s: not deferred: %v", p, f.calls)
		}
	}
	// A generating thread is Node's to read.
	vexec(t, db, `UPDATE chat_threads SET is_generating = 1`)
	vexec(t, db, `UPDATE chat_messages SET message = '{"role":"assistant","parts":[]}' WHERE id = 'c1-a'`)
	f.calls = nil
	get(t, rt, "GET", "/api/team/channels/c1/messages", "Bearer alma_tm_good", nil)
	if len(f.calls) != 1 || f.calls[0] != "view:messages" {
		t.Fatalf("generating: %v", f.calls)
	}
	// The kill switch.
	t.Setenv(ChannelsEnv, "1")
	f.calls = nil
	get(t, rt, "GET", "/api/team/channels", "Bearer alma_tm_good", nil)
	if len(f.calls) != 1 || f.calls[0] != "view:channels" {
		t.Fatalf("kill switch: %v", f.calls)
	}
}

func TestSearchQuery(t *testing.T) {
	for raw, want := range map[string]string{"q=a+b": "a b", "x=1&q=%41": "A", "q": "", "q=a=b": "a=b", "&&q=z&": "z", "Q=a": ""} {
		if got, ok := searchQuery(raw); !ok || got != want {
			t.Fatalf("%q: %q %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"q=%", "q=%E0", "%zz=1"} {
		if _, ok := searchQuery(raw); ok {
			t.Fatalf("%q decoded", raw)
		}
	}
}
