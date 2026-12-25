package threadbriefs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const wsSchema = `
CREATE TABLE workspaces (id TEXT PRIMARY KEY, path TEXT NOT NULL, name TEXT NOT NULL, is_temporary INTEGER NOT NULL DEFAULT 0, show_in_list INTEGER NOT NULL DEFAULT 1,
  is_session INTEGER NOT NULL DEFAULT 0, is_worktree INTEGER NOT NULL DEFAULT 0, project_card TEXT, archived_at TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL DEFAULT '');
`

type b85Fake struct {
	mu       sync.Mutex
	threads  map[string]*jsonx.Object
	rows     map[string][]nodebridge.BriefRow
	replies  map[string][]string // system prompt marker → replies, in order
	prompts  []string            // system marker + "\n" + prompt
	sent     []string
	sentData []any
	tagged   []string
}

func marker(system string) string {
	switch {
	case strings.HasPrefix(system, "You summarize one conversation"):
		if strings.Contains(system, "UPDATING") {
			return "update"
		}
		return "brief"
	case strings.HasPrefix(system, "You are given several"):
		return "create"
	case strings.HasPrefix(system, "You are given a description"):
		return "link"
	case strings.HasPrefix(system, "You drafted"):
		return "revise"
	}
	return "?"
}

func (f *b85Fake) thread(id, title, created string, meta string) {
	o := jsonx.NewObject()
	o.Set("id", id)
	o.Set("title", title)
	o.Set("createdAt", created)
	o.Set("isIncognito", false)
	o.Set("workspaceId", nil)
	if meta != "" {
		m, _ := jsonx.Parse([]byte(meta))
		o.Set("metadata", m)
	} else {
		o.Set("metadata", nil)
	}
	f.threads[id] = o
}

func (f *b85Fake) sentTypes() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.sent, ",")
}

func setupB85(t *testing.T, home string) (*sql.DB, *router.Registry, *Service, *b85Fake) {
	t.Helper()
	db := routetest.DB(t, schema+wsSchema)
	f := &b85Fake{threads: map[string]*jsonx.Object{}, rows: map[string][]nodebridge.BriefRow{}, replies: map[string][]string{}}
	s := &Service{
		DB: func() *sql.DB { return db },
		ThreadSync: func(_ context.Context, typ string, data any) error {
			f.mu.Lock()
			f.sent = append(f.sent, typ)
			f.sentData = append(f.sentData, data)
			f.mu.Unlock()
			return nil
		},
		Brief: &Pipeline{
			Material: func(_ context.Context, id string) ([]nodebridge.BriefRow, bool, error) {
				f.mu.Lock()
				defer f.mu.Unlock()
				rows, ok := f.rows[id]
				return rows, ok, nil
			},
			SmallText: func(_ context.Context, system, prompt string) (string, bool, error) {
				f.mu.Lock()
				defer f.mu.Unlock()
				m := marker(system)
				f.prompts = append(f.prompts, m+"\n"+prompt)
				q := f.replies[m]
				if len(q) == 0 {
					return "", false, nil
				}
				f.replies[m] = q[1:]
				return q[0], true, nil
			},
			ThreadRow: func(_ context.Context, id string) (*jsonx.Object, error) {
				f.mu.Lock()
				defer f.mu.Unlock()
				if o := f.threads[id]; o != nil {
					return o.Clone(), nil
				}
				return nil, nil
			},
			TagTodo: func(_ context.Context, id string, rec *jsonx.Object) (*jsonx.Object, error) {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.tagged = append(f.tagged, id+":"+jsonx.MarshalString(rec.Val("what")))
				return f.threads[id], nil
			},
			Home:     func() (string, error) { return home, nil },
			Debounce: 1,
		},
	}
	reg := router.New("")
	s.Register(reg)
	return db, reg, s, f
}

func TestCondense(t *testing.T) {
	in := "a ```x\ny``` b <system-reminder>r\n</system-reminder>c<appshot k>z</appshot>\t\t<picked-element>p</picked-element> d  "
	if got := condense(in); got != "a [code] b c d" {
		t.Fatalf("got %q", got)
	}
}

func TestCollectMaterial(t *testing.T) {
	if collectMaterial(nil) != nil || collectMaterial([]nodebridge.BriefRow{{Role: "system", Text: "x"}, {Role: "user", Text: " <system-reminder>x</system-reminder> "}}) != nil {
		t.Fatal("no conversation must be nil")
	}
	m := collectMaterial([]nodebridge.BriefRow{{Role: "user", Text: "hi"}, {Role: "tool", Text: "x"}, {Role: "assistant", Text: "Sure"}})
	sum := sha256.Sum256([]byte("USER: hi\nASSISTANT: Sure"))
	if m.text != "USER: hi\nASSISTANT: Sure" || m.userTurns != 1 || m.length != 24 || m.hash != hex.EncodeToString(sum[:])[:32] {
		t.Fatalf("%+v", m)
	}
	// The assistant cut is 400 UTF-16 units; one through a pair is U+FFFD.
	m = collectMaterial([]nodebridge.BriefRow{{Role: "assistant", Text: strings.Repeat("a", 399) + "😀z"}})
	if m.length != len("ASSISTANT: ")+400 || !strings.HasSuffix(m.text, "a�") {
		t.Fatalf("cut: %d %q", m.length, m.text[len(m.text)-6:])
	}
	// Over budget the tail is kept.
	rows := []nodebridge.BriefRow{}
	for i := 0; i < 20; i++ {
		rows = append(rows, nodebridge.BriefRow{Role: "user", Text: strings.Repeat("x", 1000)})
	}
	m = collectMaterial(rows)
	if m.userTurns != 20 || m.length != len("[earlier turns omitted]\n")+12000 || !strings.HasPrefix(m.text, "[earlier turns omitted]\n") {
		t.Fatalf("tail: %d", m.length)
	}
}

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{
		"":                                    "",
		"  Hello  World ":                     "hello-world",
		`a/b:c*"d"`:                           "a-b-c-d",
		"--x--":                               "x",
		"中文 项目":                               "中文-项目",
		"a​b":                                 "ab",
		strings.Repeat("ab", 19) + " c d e f": strings.Repeat("ab", 19) + "-c",
		strings.Repeat("a", 39) + " b":        strings.Repeat("a", 39),
	} {
		if got := slugifySessionName(in); got != want {
			t.Errorf("%q: %q want %q", in, got, want)
		}
	}
}

func TestDefaultProjectLocation(t *testing.T) {
	home := t.TempDir()
	db, _, s, _ := setupB85(t, home)
	ctx := context.Background()
	loc, err := s.defaultProjectLocation(ctx, db, "  ")
	if err != nil || loc != filepath.Join(home, "Documents", "Astra", "project") {
		t.Fatalf("%q %v", loc, err)
	}
	exec(t, db, `INSERT INTO app_settings (id, settings_data) VALUES ('default', '{"general":{"sessionWorkspaceRoot":" ~/work "}}')`)
	root := filepath.Join(home, "work")
	if err := os.MkdirAll(filepath.Join(root, "my-app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if loc, _ := s.defaultProjectLocation(ctx, db, "My App"); loc != filepath.Join(root, "my-app-2") {
		t.Fatalf("taken: %q", loc)
	}
}

func waitAll(s *Service) { s.Wait() }

func TestBackfillRunsBriefs(t *testing.T) {
	db, reg, s, f := setupB85(t, t.TempDir())
	for _, body := range []string{`{}`, `{"threadIds":[]}`, `{"threadIds":"x"}`} {
		if o := routetest.Obj(t, reg, "POST", "/api/thread-briefs/backfill", body, 400); jsonx.MarshalString(o) != `{"error":"threadIds is required"}` {
			t.Fatalf("%s: %s", body, jsonx.MarshalString(o))
		}
	}
	if _, err := routetest.Do(t, reg, "POST", "/api/thread-briefs/backfill", `{"threadIds":[1]}`); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("non-string id: %v", err)
	}
	f.thread("t1", "One", "2020-01-01T00:00:00.000Z", "")
	f.thread("cron", "⏰ Cron: x", "2026-01-01T00:00:00.000Z", "")
	f.thread("cron2", "x", "2026-01-01T00:00:00.000Z", `{"isCron":true}`)
	f.thread("inc", "x", "2026-01-01T00:00:00.000Z", "")
	f.threads["inc"].Set("isIncognito", true)
	f.rows["t1"] = []nodebridge.BriefRow{{Role: "user", Text: "I will ship it tomorrow"}, {Role: "assistant", Text: "Sure"}}
	f.replies["brief"] = []string{"```json\n" + `{"topic":"Shipping","goal":"ship","objects":["Alma"],"conclusions":[],"followUp":{"what":"ship it","quote":"I will ship it tomorrow"}}` + "\n```"}
	exec(t, db, `INSERT INTO thread_brief_meta VALUES ('enabledAt', '2025-01-01T00:00:00.000Z')`)
	o := routetest.Obj(t, reg, "POST", "/api/thread-briefs/backfill", `{"threadIds":["t1","nope","cron","cron2","inc","t1"]}`, 200)
	if got := jsonx.MarshalString(o); got != `{"queued":["t1","t1"],"skipped":[{"threadId":"nope","reason":"thread not found"},{"threadId":"cron","reason":"cron thread"},{"threadId":"cron2","reason":"cron thread"},{"threadId":"inc","reason":"incognito thread"}]}` {
		t.Fatalf("got %s", got)
	}
	waitAll(s)
	var brief, hash string
	var n, turns int
	if err := db.QueryRow(`SELECT brief, content_hash, material_len, user_turns FROM thread_briefs WHERE thread_id = 't1'`).Scan(&brief, &hash, &n, &turns); err != nil {
		t.Fatal(err)
	}
	if brief != `{"topic":"Shipping","goal":"ship","objects":["Alma"],"conclusions":[],"followUp":{"what":"ship it","quote":"I will ship it tomorrow"}}` || n != len("USER: I will ship it tomorrow\nASSISTANT: Sure") || turns != 1 {
		t.Fatalf("%s %d %d", brief, n, turns)
	}
	if got := f.sentTypes(); got != "thread_updated,thread_brief_updated" {
		t.Fatalf("sent %s", got)
	}
	if len(f.tagged) != 1 || f.tagged[0] != `t1:"ship it"` {
		t.Fatalf("tagged %v", f.tagged)
	}
	if len(f.prompts) != 1 || f.prompts[0] != "brief\nConversation:\nUSER: I will ship it tomorrow\nASSISTANT: Sure" {
		t.Fatalf("prompts %q", f.prompts)
	}
	// Same material again: reused, no model call.
	routetest.Obj(t, reg, "POST", "/api/thread-briefs/backfill", `{"threadIds":["t1"]}`, 200)
	waitAll(s)
	if len(f.prompts) != 1 {
		t.Fatal("unchanged material called the model")
	}
	// New material, manual: the update prompt carries the old brief.
	f.rows["t1"] = append(f.rows["t1"], nodebridge.BriefRow{Role: "user", Text: "done"})
	f.replies["update"] = []string{`{"topic":"Shipped"}`}
	routetest.Obj(t, reg, "POST", "/api/thread-briefs/backfill", `{"threadIds":["t1"]}`, 200)
	waitAll(s)
	want := "update\nExisting brief:\ntopic: Shipping\ngoal: ship\nobjects: Alma\nfollowUp: ship it\n\n---\n\nThe conversation, including what is new:\nUSER: I will ship it tomorrow\nASSISTANT: Sure\nUSER: done"
	if len(f.prompts) != 2 || f.prompts[1] != want {
		t.Fatalf("update prompt %q", f.prompts)
	}
}

func TestScheduleGates(t *testing.T) {
	db, _, s, f := setupB85(t, t.TempDir())
	f.thread("old", "Old", "2000-01-01T00:00:00.000Z", "")
	f.thread("t", "T", "2999-01-01T00:00:00.000Z", "")
	f.rows["t"] = []nodebridge.BriefRow{{Role: "user", Text: "one"}}
	exec(t, db, `INSERT INTO app_settings (id, settings_data) VALUES ('default', '{"threadBrief":{"enabled":false}}')`)
	s.Schedule("t")
	waitAll(s)
	var n int
	db.QueryRow(`SELECT COUNT(*) FROM thread_brief_meta`).Scan(&n)
	if n != 0 || len(f.prompts) != 0 {
		t.Fatal("disabled pipeline ran")
	}
	exec(t, db, `UPDATE app_settings SET settings_data = '{"threadBrief":{"minUserTurns":2}}'`)
	s.Schedule("old")
	s.Schedule("t")
	waitAll(s)
	db.QueryRow(`SELECT COUNT(*) FROM thread_brief_meta WHERE key = 'enabledAt'`).Scan(&n)
	if n != 1 || len(f.prompts) != 0 {
		t.Fatalf("enabledAt %d, prompts %q (one user turn < minUserTurns)", n, f.prompts)
	}
	f.rows["t"] = append(f.rows["t"], nodebridge.BriefRow{Role: "user", Text: "two"})
	f.replies["brief"] = []string{`{"topic":"T"}`}
	s.Schedule("t")
	waitAll(s)
	if len(f.prompts) != 1 {
		t.Fatalf("prompts %q", f.prompts)
	}
	// A small growth is below minNewChars: reused.
	f.rows["t"] = append(f.rows["t"], nodebridge.BriefRow{Role: "user", Text: "three"})
	s.Schedule("t")
	waitAll(s)
	if len(f.prompts) != 1 || strings.Contains(f.sentTypes(), "thread_updated") {
		t.Fatalf("prompts %q sent %s", f.prompts, f.sentTypes())
	}
}

func TestServeNode(t *testing.T) {
	_, _, s, _ := setupB85(t, t.TempDir())
	for body, code := range map[string]int{`{"op":"turn-end","threadId":"x"}`: 200, `{"op":"x"}`: 400, `{"op":"turn-end"}`: 400, `nope`: 400} {
		w := httptest.NewRecorder()
		s.ServeNode(w, httptest.NewRequest("POST", NodeBridgePath, strings.NewReader(body)))
		if w.Code != code {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
}

func seedBrief(t *testing.T, db *sql.DB, id, brief, updated string) {
	exec(t, db, `INSERT INTO thread_briefs VALUES (?, ?, 'h', 0, 1, NULL, ?, ?)`, id, brief, updated, updated)
}

func TestAffinityLink(t *testing.T) {
	db, _, s, f := setupB85(t, t.TempDir())
	f.thread("t", "Talk", "2026-03-04T05:00:00.000Z", "")
	seedBrief(t, db, "t", `{"topic":"Fixing Magpie","goal":"","objects":["Magpie","code"],"conclusions":["c1"],"followUp":null}`, "2026-03-04")
	exec(t, db, `INSERT INTO workspaces (id, path, name, project_card, created_at) VALUES ('w0', '/p0', 'Other', '{"brief":"unrelated"}', '3'),
		('w1', '/p1', 'Magpie', '{"brief":"the browser","focus":"tabs"}', '2'), ('w2', '/p2', 'Magpie2', '{"brief":"Magpie again"}', '1'),
		('ws', '/s', 'Magpie', '{"brief":"Magpie"}', '9')`)
	exec(t, db, `UPDATE workspaces SET is_session = 1 WHERE id = 'ws'`)
	f.replies["link"] = []string{`{"belongs":false,"reason":"just words"}`, `{"belongs":true,"reason":" same work "}`}
	if err := s.evaluateProjectAffinity(context.Background(), "t"); err != nil {
		t.Fatal(err)
	}
	if len(f.prompts) != 2 || f.prompts[0] != "link\n### Project: Magpie\nthe browser\nCurrently: tabs\n### Conversation 1: Talk\ndate: 2026-03-04\ntopic: Fixing Magpie\nthings named: Magpie, code\nsettled:\n- c1" {
		t.Fatalf("prompts %q", f.prompts)
	}
	rows, _ := db.Query(`SELECT kind, workspace_id, thread_ids, draft, reason, status, signature FROM project_suggestions ORDER BY status DESC`)
	defer rows.Close()
	var got []string
	for rows.Next() {
		var k, ws, ids, d, r, st, sig string
		rows.Scan(&k, &ws, &ids, &d, &r, &st, &sig)
		got = append(got, strings.Join([]string{k, ws, ids, d, r, st, sig}, " | "))
	}
	want := []string{
		`link | w1 | ["t"] | {"name":"","brief":"","focus":"","threads":[],"conclusions":[],"location":""} | just words | rejected | link:w1:t`,
		`link | w2 | ["t"] | {"name":"Magpie2","brief":"Magpie again","focus":"","threads":[{"id":"t","title":"Talk","topic":"Fixing Magpie"}],"conclusions":["c1"],"location":"/p2","workspaceName":"Magpie2"} | same work | open | link:w2:t`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s", strings.Join(got, "\n"))
	}
	if f.sentTypes() != "project_suggestion" {
		t.Fatalf("sent %s", f.sentTypes())
	}
	// Answered evidence is never re-asked.
	if err := s.evaluateProjectAffinity(context.Background(), "t"); err != nil || len(f.prompts) != 2 {
		t.Fatalf("%v %d", err, len(f.prompts))
	}
}

func TestAffinityCreate(t *testing.T) {
	home := t.TempDir()
	db, _, s, f := setupB85(t, home)
	for i, id := range []string{"a", "b", "c", "d"} {
		day := "2026-03-0" + string(rune('1'+i/2))
		f.thread(id, "T"+id, day+"T00:00:00.000Z", "")
		seedBrief(t, db, id, `{"topic":"top `+id+`","goal":"g","objects":["Rust Port","x"],"conclusions":["same","only `+id+`"],"followUp":null}`, "2026-03-1"+string(rune('0'+i)))
	}
	f.thread("e", "Te", "2026-03-09T00:00:00.000Z", "")
	f.threads["e"].Set("workspaceId", "proj")
	exec(t, db, `INSERT INTO workspaces (id, path, name, created_at) VALUES ('proj', '/proj', 'P', '1')`)
	seedBrief(t, db, "e", `{"topic":"filed","objects":["Rust Port"]}`, "2026-03-20")
	f.replies["create"] = []string{"```" + `{"sameThing":true,"members":[1,2.4,"3",3,9],"name":" Rust port ","brief":"B","focus":"F","reason":"R"}` + "```"}
	if err := s.evaluateProjectAffinity(context.Background(), "a"); err != nil {
		t.Fatal(err)
	}
	if len(f.prompts) != 1 || !strings.HasPrefix(f.prompts[0], "create\n### Conversation 1: Ta\ndate: 2026-03-01\n") || !strings.Contains(f.prompts[0], "\n\n### Conversation 4: Tb\n") {
		t.Fatalf("prompt %q", f.prompts)
	}
	var sigs []string
	rows, _ := db.Query(`SELECT status || ' ' || signature || ' ' || thread_ids || ' ' || draft FROM project_suggestions ORDER BY status`)
	for rows.Next() {
		var x string
		rows.Scan(&x)
		sigs = append(sigs, x)
	}
	rows.Close()
	loc := filepath.Join(home, "Documents", "Astra", "rust-port")
	want := []string{
		`open create:a,c,d ["a","d","c"] {"name":"Rust port","brief":"B","focus":"F","threads":[{"id":"a","title":"Ta","topic":"top a"},{"id":"d","title":"Td","topic":"top d"},{"id":"c","title":"Tc","topic":"top c"}],"conclusions":["same","only a","only d","only c"],"location":` + jsonx.MarshalString(loc) + `}`,
		`rejected create:a,b,c,d ["a","d","c","b"] {"name":"","brief":"","focus":"","threads":[],"conclusions":[],"location":""}`,
	}
	if strings.Join(sigs, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s", strings.Join(sigs, "\n"))
	}
}

func TestRevise(t *testing.T) {
	home := t.TempDir()
	db, reg, _, f := setupB85(t, home)
	post := func(id, body string, code int) *jsonx.Object {
		t.Helper()
		return routetest.Obj(t, reg, "POST", "/api/project-suggestions/"+id+"/revise", body, code)
	}
	if o := post("s", `{"feedback":"  "}`, 400); jsonx.MarshalString(o) != `{"error":"feedback is required"}` {
		t.Fatal(jsonx.MarshalString(o))
	}
	const conflict = `{"error":"could not revise this suggestion"}`
	if o := post("none", `{"feedback":"x"}`, 409); jsonx.MarshalString(o) != conflict {
		t.Fatal(jsonx.MarshalString(o))
	}
	draft := `{"name":"N","brief":"B","focus":"F","threads":[{"id":"a","title":"A","topic":"ta"},{"id":"b","title":"B","topic":"tb"}],"conclusions":[],"location":"/x","revisions":[{"at":"0","feedback":"old"}]}`
	exec(t, db, `INSERT INTO project_suggestions VALUES ('s', 'create', NULL, '["a","b"]', ?, 'R', 'open', 'create:a,b', 'c', 'u'), ('d', 'create', NULL, '[]', ?, 'R', 'dismissed', 'x', 'c', 'u')`, draft, draft)
	if o := post("d", `{"feedback":"x"}`, 409); jsonx.MarshalString(o) != conflict {
		t.Fatal("dismissed revised")
	}
	// No reply, and a reply that changes nothing: 409, the row untouched.
	post("s", `{"feedback":"x"}`, 409)
	f.replies["revise"] = []string{`{"name":"N","brief":"","drop":[]}`}
	post("s", `{"feedback":"x"}`, 409)
	if want := "revise\n### Current draft\nname: N\nbrief: B\nfocus: F\n\n### Conversations in the draft\n1. A — ta\n2. B — tb\n\n### The user says\nx"; f.prompts[0] != want {
		t.Fatalf("prompt %q", f.prompts[0])
	}
	f.replies["revise"] = []string{`{"name":"New Name","drop":[2,"x",7],"reason":"why"}`}
	o := post("s", `{"feedback":" not the same "}`, 200)
	o.Delete("updatedAt")
	d, _ := jsonx.AsObject(o.Val("draft"))
	revs := d.Val("revisions").([]any)
	last, _ := jsonx.AsObject(revs[1])
	last.Delete("at")
	loc := filepath.Join(home, "Documents", "Astra", "new-name")
	want := `{"id":"s","kind":"create","workspaceId":null,"threadIds":["a"],"draft":{"name":"New Name","brief":"B","focus":"F","threads":[{"id":"a","title":"A","topic":"ta"}],"conclusions":[],"location":` + jsonx.MarshalString(loc) + `,"revisions":[{"at":"0","feedback":"old"},{"feedback":"not the same"}]},"reason":"why","status":"open","createdAt":"c"}`
	if got := jsonx.MarshalString(o); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	var sig, ids string
	db.QueryRow(`SELECT signature, thread_ids FROM project_suggestions WHERE id = 's'`).Scan(&sig, &ids)
	if sig != "create:a,b" || ids != `["a"]` || f.sentTypes() != "project_suggestion_updated" {
		t.Fatalf("%s %s %s", sig, ids, f.sentTypes())
	}
	// Draft fields JS would coerce are Node's.
	exec(t, db, `UPDATE project_suggestions SET draft = '{"name":1,"brief":"","focus":"","threads":[]}' WHERE id = 's'`)
	if _, err := routetest.Do(t, reg, "POST", "/api/project-suggestions/s/revise", `{"feedback":"x"}`); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("coerced draft: %v", err)
	}
}
