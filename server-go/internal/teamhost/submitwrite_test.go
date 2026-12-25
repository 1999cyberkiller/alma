package teamhost

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// newWriteFake is the submit fake with Go's writes wired: the audit and
// policy tables, a write gate (gateOK), and Node's submit-added op recorded.
func newWriteFake(t *testing.T, gateOK *bool) (*fakeNode, *Runtime, *sql.DB) {
	t.Helper()
	f, rt := newSubmitFake(t)
	db := rt.cfg.DB()
	vexec(t, db, `CREATE TABLE team_policy (id INTEGER PRIMARY KEY CHECK (id = 1), data TEXT NOT NULL, updated_at TEXT NOT NULL)`)
	vexec(t, db, `CREATE TABLE team_audit (id INTEGER PRIMARY KEY AUTOINCREMENT, ts TEXT NOT NULL, actor TEXT NOT NULL, action TEXT NOT NULL, detail TEXT)`)
	rt.cfg.BeginWrite = func(string) (func(), bool) {
		if !*gateOK {
			return nil, false
		}
		return func() {}, true
	}
	inner := rt.cfg.RT
	rt.cfg.RT = func(ctx context.Context, b *jsonx.Object) (*jsonx.Object, error) {
		if b.Val("op") != "submit-added" {
			return inner(ctx, b)
		}
		f.mu.Lock()
		f.calls = append(f.calls, "submit-added "+jsonx.MarshalString(b))
		f.mu.Unlock()
		o := jsonx.NewObject()
		o.Set("ok", true)
		return o, nil
	}
	return f, rt, db
}

func calls(f *fakeNode, prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix+" ") {
			out = append(out, c)
		}
	}
	return out
}

func TestGoSubmitWrites(t *testing.T) {
	gate := true
	f, rt, db := newWriteFake(t, &gate)
	png := "data:image/png;base64,iVBORw0KGgo="

	// Not addressed: the row, its audit and Node's index+broadcast; no submit op.
	res, body := postSubmit(t, rt, "/api/team/channels/c1/submit", "Bearer alma_tm_good",
		`{"text":" hello ","replyToSlotId":"s1","quote":" q ","timeZone":"Europe/Berlin","files":[{"url":"`+png+`","mediaType":"IMAGE/PNG","filename":"`+strings.Repeat("f", 130)+`"}]}`)
	if res != 200 || body != `{"asked":false,"steered":false,"reason":"not_addressed"}` {
		t.Fatalf("submit: %d %s", res, body)
	}
	if c := calls(f, "submit"); len(c) != 0 {
		t.Fatalf("reached Node's submit: %v", c)
	}
	added := calls(f, "submit-added")
	if len(added) != 1 {
		t.Fatalf("submit-added: %v", f.calls)
	}
	var id, parent, slot, msg, meta string
	var depth int
	if err := db.QueryRow(`SELECT id, parent_id, slot_id, depth, message, metadata FROM chat_messages WHERE thread_id = 'c1' AND id NOT IN ('c1-u','c1-a')`).
		Scan(&id, &parent, &slot, &depth, &msg, &meta); err != nil {
		t.Fatal(err)
	}
	if added[0] != `submit-added {"op":"submit-added","threadId":"c1","messageId":"`+id+`","userPart":true}` || slot != id || parent != "c1-a" || depth != 2 {
		t.Fatalf("row %s parent %s slot %s depth %d / %v", id, parent, slot, depth, added)
	}
	uiID := strings.TrimPrefix(id, "c1--")
	sum := sha256.Sum256(must(base64.StdEncoding.DecodeString("iVBORw0KGgo=")))
	name := "inline-" + hex.EncodeToString(sum[:])[:16] + ".png"
	wantMsg := `{"id":"` + uiID + `","role":"user","parts":[{"type":"text","text":"hello"},{"type":"file","mediaType":"image/png","url":"http://localhost:24001/api/gallery/cache/` + name + `","filename":"` + strings.Repeat("f", 120) + `"}]}`
	if msg != wantMsg {
		t.Fatalf("message:\n%s\nwant\n%s", msg, wantMsg)
	}
	if _, err := os.Stat(filepath.Join(rt.cfg.DataDir, "gallery_cache", name)); err != nil {
		t.Fatalf("image: %v", err)
	}
	if !strings.HasPrefix(meta, `{"source":"team","teamAuthor":{"memberId":"m1","name":"Ann","avatar":null},"submittedAt":"`) ||
		!strings.HasSuffix(meta, `","replyToSlotId":"s1","quote":"q","sentAtTimeZone":"Europe/Berlin"}`) {
		t.Fatalf("metadata: %s", meta)
	}
	var path string
	_ = db.QueryRow(`SELECT json_extract(metadata, '$.activePath') FROM chat_threads WHERE id = 'c1'`).Scan(&path)
	if path != `["c1-u","c1-a","`+id+`"]` {
		t.Fatalf("activePath: %s", path)
	}
	var actor, action, detail string
	if err := db.QueryRow(`SELECT actor, action, detail FROM team_audit`).Scan(&actor, &action, &detail); err != nil {
		t.Fatal(err)
	}
	if actor != "m1" || action != "channel.submit" || detail != `{"threadId":"c1","chars":5,"files":1,"ask":false,"reason":"not_addressed"}` {
		t.Fatalf("audit: %s %s %s", actor, action, detail)
	}

	// No zone: "unknown".
	postSubmit(t, rt, "/api/team/channels/c1/submit", "Bearer alma_tm_good", `{"text":"x"}`)
	var last string
	_ = db.QueryRow(`SELECT metadata FROM chat_messages ORDER BY rowid DESC LIMIT 1`).Scan(&last)
	if !strings.HasSuffix(last, `"sentAtTimeZone":"unknown"}`) {
		t.Fatalf("no zone: %s", last)
	}

	// Silent mode: a mention is written here, reason silent.
	vexec(t, db, `INSERT INTO team_policy (id, data, updated_at) VALUES (1, '{"mode":"silent"}', 'x')`)
	if res, body := postSubmit(t, rt, "/api/team/channels/c1/submit", "Bearer alma_tm_good", `{"text":"hey @Alma"}`); res != 200 || body != `{"asked":false,"steered":false,"reason":"silent"}` {
		t.Fatalf("silent: %d %s", res, body)
	}
	// Rate: perMember answers this hour.
	vexec(t, db, `UPDATE team_policy SET data = '{"mode":"on_mention","rate":{"perMember":1,"perChannel":9}}'`)
	vexec(t, db, `INSERT INTO team_audit (ts, actor, action, detail) VALUES (strftime('%Y-%m-%dT%H:%M:%fZ','now'), 'm1', 'alma.answer', '{"threadId":"c9","memberId":"m1","reason":"asked"}')`)
	if res, body := postSubmit(t, rt, "/api/team/channels/c1/submit", "Bearer alma_tm_good", `{"text":"x","askTeamAlma":true}`); res != 200 || body != `{"asked":false,"steered":false,"reason":"rate_member"}` {
		t.Fatalf("rate_member: %d %s", res, body)
	}
	vexec(t, db, `UPDATE team_policy SET data = '{"mode":"topics","topics":["deploy"],"rate":{"perMember":9,"perChannel":1}}'`)
	vexec(t, db, `INSERT INTO team_audit (ts, actor, action, detail) VALUES (strftime('%Y-%m-%dT%H:%M:%fZ','now'), 'm2', 'alma.answer', '{"threadId":"c1","memberId":"m2","reason":"asked"}')`)
	if res, body := postSubmit(t, rt, "/api/team/channels/c1/submit", "Bearer alma_tm_good", `{"text":"DEPLOY it"}`); res != 200 || body != `{"asked":false,"steered":false,"reason":"rate_channel"}` {
		t.Fatalf("rate_channel: %d %s", res, body)
	}
	if c := calls(f, "submit"); len(c) != 0 {
		t.Fatalf("reached Node's submit: %v", c)
	}
	var audits int
	_ = db.QueryRow(`SELECT COUNT(*) FROM team_audit WHERE action = 'channel.submit'`).Scan(&audits)
	if audits != 5 {
		t.Fatalf("audits: %d", audits)
	}
}

// TestGoSubmitWritesToNode: everything Go does not write reaches Node's
// submit op with nothing written here.
func TestGoSubmitWritesToNode(t *testing.T) {
	gate := true
	f, rt, db := newWriteFake(t, &gate)
	count := func() (n int) {
		var a, m int
		_ = db.QueryRow(`SELECT COUNT(*) FROM team_audit`).Scan(&a)
		_ = db.QueryRow(`SELECT COUNT(*) FROM chat_messages`).Scan(&m)
		return a*100 + m
	}
	before := count()
	for _, c := range []struct{ name, body string }{
		{"asked", `{"text":"x","askTeamAlma":true}`},
		{"mention", `{"text":"(@alma) hi"}`},
		{"mention after a full-width comma", `{"text":"好，@ALMA"}`},
		{"renamed zone", `{"text":"x","timeZone":"Asia/Kolkata"}`},
		{"unknown zone", `{"text":"x","timeZone":"Mars/Base"}`},
		{"svg", `{"files":[{"url":"data:image/svg+xml;base64,PHN2Zz4=","mediaType":"image/svg+xml"}]}`},
		{"lenient base64", `{"files":[{"url":"data:image/png;base64,iVBORw0KGgo","mediaType":"image/png"}]}`},
	} {
		f.mu.Lock()
		f.calls = nil
		f.mu.Unlock()
		if res, _ := postSubmit(t, rt, "/api/team/channels/c1/submit", "Bearer alma_tm_good", c.body); res != 200 || len(calls(f, "submit")) != 1 {
			t.Fatalf("%s: %d %v", c.name, res, f.calls)
		}
	}
	vexec(t, db, `UPDATE chat_threads SET is_generating = 1 WHERE id = 'c1'`)
	f.calls = nil
	if res, _ := postSubmit(t, rt, "/api/team/channels/c1/submit", "Bearer alma_tm_good", `{"text":"x"}`); res != 200 || len(calls(f, "submit")) != 1 {
		t.Fatalf("generating: %d %v", res, f.calls)
	}
	vexec(t, db, `UPDATE chat_threads SET is_generating = 0 WHERE id = 'c1'`)
	gate = false
	f.calls = nil
	if res, _ := postSubmit(t, rt, "/api/team/channels/c1/submit", "Bearer alma_tm_good", `{"text":"x"}`); res != 200 || len(calls(f, "submit")) != 1 {
		t.Fatalf("gate: %d %v", res, f.calls)
	}
	gate = true
	t.Setenv(SubmitWritesEnv, "1")
	f.calls = nil
	if res, _ := postSubmit(t, rt, "/api/team/channels/c1/submit", "Bearer alma_tm_good", `{"text":"x"}`); res != 200 || len(calls(f, "submit")) != 1 {
		t.Fatalf("kill switch: %d %v", res, f.calls)
	}
	if got := count(); got != before {
		t.Fatalf("wrote: %d -> %d", before, got)
	}
	if c := calls(f, "submit-added"); len(c) != 0 {
		t.Fatalf("submit-added: %v", c)
	}
}

func TestMentionsTeamAlma(t *testing.T) {
	for in, want := range map[string]bool{
		"@alma": true, "hi @ALMA!": true, "(@alma)": true, "（@alma": true, "x,@alma": true, "x，@alma": true, "x:@alma": true, "x：@alma": true,
		"x　@alma": true, "x @alma": true, "@alma-bot": true, "@almaé": true,
		"x@alma": false, "@almanac": false, "@alma_x": false, "@alma1": false, "。@alma": false, "@alm": false, "": false,
	} {
		if got := mentionsTeamAlma(in); got != want {
			t.Errorf("%q: %v", in, got)
		}
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
