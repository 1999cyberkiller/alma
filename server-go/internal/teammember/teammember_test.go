package teammember

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const schema = `
CREATE TABLE team_membership (
	id INTEGER PRIMARY KEY CHECK (id = 1), host_url TEXT NOT NULL, token TEXT NOT NULL,
	member_id TEXT NOT NULL, name TEXT NOT NULL, email TEXT NOT NULL DEFAULT '', avatar TEXT,
	team_name TEXT NOT NULL DEFAULT '', joined_at TEXT NOT NULL
);
CREATE TABLE team_time_clues (
 id TEXT PRIMARY KEY, message_id TEXT NOT NULL, thread_id TEXT NOT NULL, slot_id TEXT,
 channel_title TEXT NOT NULL, author TEXT NOT NULL, sent_at TEXT NOT NULL, time_zone TEXT,
 date TEXT, clue TEXT NOT NULL, end_date TEXT, ignored INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE time_clue_seen (day TEXT NOT NULL, clue_id TEXT NOT NULL, PRIMARY KEY(day, clue_id));
CREATE TABLE time_clue_index_state (message_id TEXT PRIMARY KEY, source_hash TEXT NOT NULL, parser TEXT NOT NULL);`

func TestMentionsName(t *testing.T) {
	for _, c := range []struct {
		text, name string
		want       bool
	}{
		{"hi @Ben", "Ben", true},
		{"@ben, tomorrow", "Ben", true},
		{"@Been", "Ben", false},
		{"@Ben_x", "Ben", false},
		{"@Ben2", "Ben", false},
		{"mail a@Ben", "Ben", false},
		{"x @Bennett and @Ben.", "Ben", true},
		{"(@Ben)", "  Ben ", true},
		{"@张三明天开会", "张三", true},
		{"@Mary Ann 周一", "Mary Ann", true},
		{"@Mary Anne", "Mary Ann", false},
		{"@Ben", "", false},
		{"", "Ben", false},
		{"@B.n", "B.n", true},
		{"@Ben", "B.n", false},
	} {
		if got := MentionsName(c.text, c.name); got != c.want {
			t.Errorf("MentionsName(%q, %q) = %v", c.text, c.name, got)
		}
	}
}

func TestPrivateHost(t *testing.T) {
	for h, want := range map[string]bool{
		"http://192.168.1.4:24001": true, "http://localhost:3000": true, "http://10.0.0.2": true,
		"http://172.20.1.1": true, "http://172.32.1.1": false, "http://[::1]:24001": true,
		"http://[fe80::1]:80": true, "https://relay.alma.now/t/abc": false, "not a url": false,
	} {
		if got := PrivateHost(h); got != want {
			t.Errorf("PrivateHost(%q) = %v", h, got)
		}
	}
}

func post(t *testing.T, s string) *jsonx.Object {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	o, _ := jsonx.AsObject(v)
	return o
}

// The read state's hash is JSON.stringify([text, timestamp, timeZone,
// role, me]) hashed, as Node writes it.
func TestSourceHash(t *testing.T) {
	p := post(t, `{"id":"m1","threadId":"c1","role":"user","timestamp":"2026-12-08T01:00:00.000Z",
		"parts":[{"type":"text","text":"明天 <b>&"},{"type":"file","url":"x"},{"type":"text","text":"@Ben"}],
		"metadata":{"sentAtTimeZone":"Asia/Shanghai"}}`)
	sum := sha256.Sum256([]byte(`["明天 <b>&\n@Ben","2026-12-08T01:00:00.000Z","Asia/Shanghai","user","Ben"]`))
	if got := SourceHash(p, "Ben"); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("hash %s", got)
	}
	q := post(t, `{"id":"m1","role":"user","timestamp":"t","parts":[]}`)
	sum = sha256.Sum256([]byte(`["","t",null,"user",null]`))
	if got := SourceHash(q, ""); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("hash without zone/me %s", got)
	}
}

type recorder struct {
	mu     sync.Mutex
	wakes  []string
	frames []string
	woke   chan struct{}
}

func newRecorder() *recorder { return &recorder{woke: make(chan struct{}, 8)} }

func (r *recorder) config(db *sql.DB) Config {
	return Config{
		DB:   func() *sql.DB { return db },
		HTTP: func(string) *http.Client { return http.DefaultClient },
		Wake: func(reason string) {
			r.mu.Lock()
			r.wakes = append(r.wakes, reason)
			r.mu.Unlock()
			r.woke <- struct{}{}
		},
		Broadcast: func(_ context.Context, typ string, data any) {
			r.mu.Lock()
			r.frames = append(r.frames, typ+" "+jsonx.MarshalString(data))
			r.mu.Unlock()
		},
		Retry: 10 * time.Millisecond,
	}
}

func (r *recorder) take() (wakes, frames []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	wakes, frames = r.wakes, r.frames
	r.wakes, r.frames = nil, nil
	return
}

func count(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func join(t *testing.T, db *sql.DB, host string) {
	t.Helper()
	if _, err := db.Exec(`INSERT OR REPLACE INTO team_membership (id, host_url, token, member_id, name, email, avatar, team_name, joined_at)
		VALUES (1, ?, 'tok/=1', 'mem_1', 'Ben', '', NULL, 'Old', '2026-12-01T00:00:00.000Z')`, host); err != nil {
		t.Fatal(err)
	}
}

func TestHandle(t *testing.T) {
	ctx := context.Background()
	db := routetest.DB(t, schema)
	join(t, db, "http://192.168.1.9:24001")
	rec := newRecorder()
	w := New(rec.config(db))

	// The team's name follows the host.
	w.Handle(ctx, []byte(`{"type":"team_hello","data":{"teamName":"Design"},"team":true}`))
	if m, _ := Read(ctx, db); m.TeamName != "Design" {
		t.Fatalf("team name %q", m.TeamName)
	}
	w.Handle(ctx, []byte(`{"type":"team_members_changed","data":{"teamName":""}}`))
	if m, _ := Read(ctx, db); m.TeamName != "Design" {
		t.Fatal("an empty name kept")
	}

	addressed := `{"type":"message_added","data":{"id":"m1","threadId":"c1","role":"user","timestamp":"2026-12-08T01:00:00.000Z","parts":[{"type":"text","text":"@Ben 周一交稿"}],"metadata":{"sentAtTimeZone":"Asia/Shanghai","teamAuthor":{"name":"Ann"}}}}`
	w.Handle(ctx, []byte(addressed))
	if wakes, frames := rec.take(); len(wakes) != 1 || len(frames) != 0 {
		t.Fatalf("addressed: %v %v", wakes, frames)
	}
	// Read already (Node wrote its state): no wake.
	p := post(t, `{"id":"m1","threadId":"c1","role":"user","timestamp":"2026-12-08T01:00:00.000Z","parts":[{"type":"text","text":"@Ben 周一交稿"}],"metadata":{"sentAtTimeZone":"Asia/Shanghai"}}`)
	if _, err := db.Exec(`INSERT INTO time_clue_index_state VALUES ('team:m1', ?, 'model')`, SourceHash(p, "Ben")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO team_time_clues (id, message_id, thread_id, channel_title, author, sent_at, date, clue) VALUES ('k1','m1','c1','General','Ann','t','2026-12-14','{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO time_clue_seen VALUES ('2026-12-08','k1')`); err != nil {
		t.Fatal(err)
	}
	w.Handle(ctx, []byte(addressed))
	if wakes, frames := rec.take(); len(wakes) != 0 || len(frames) != 0 {
		t.Fatalf("read: %v %v", wakes, frames)
	}
	// The Alma of the team answering "@Ben" is not Ben being addressed.
	w.Handle(ctx, []byte(`{"type":"message_added","data":{"id":"m2","threadId":"c1","role":"assistant","timestamp":"t","parts":[{"type":"text","text":"@Ben 明天"}]}}`))
	if wakes, frames := rec.take(); len(wakes) != 0 || len(frames) != 0 {
		t.Fatalf("assistant: %v %v", wakes, frames)
	}

	// An edit that takes the mention away takes the clue, its receipt and
	// its read state.
	w.Handle(ctx, []byte(`{"type":"message_updated","data":{"id":"m1","threadId":"c1","role":"user","timestamp":"2026-12-08T01:00:00.000Z","parts":[{"type":"text","text":"周一交稿"}]}}`))
	if wakes, frames := rec.take(); len(wakes) != 0 || len(frames) != 1 || frames[0] != `time_clues_changed {"team":true,"id":"m1"}` {
		t.Fatalf("edited: %v %v", wakes, frames)
	}
	if n := count(t, db, `SELECT (SELECT COUNT(*) FROM team_time_clues)+(SELECT COUNT(*) FROM time_clue_seen)+(SELECT COUNT(*) FROM time_clue_index_state)`); n != 0 {
		t.Fatalf("%d rows left", n)
	}

	// A deleted post's clues go.
	if _, err := db.Exec(`INSERT INTO team_time_clues (id, message_id, thread_id, channel_title, author, sent_at, date, clue) VALUES ('k3','m3','c1','General','Ann','t','2026-12-14','{}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO team_time_clues (id, message_id, thread_id, channel_title, author, sent_at, date, clue) VALUES ('k4','m4','c1','General','Ann','t','2026-12-14','{}')`); err != nil {
		t.Fatal(err)
	}
	w.Handle(ctx, []byte(`{"type":"message_deleted","data":{"id":"m3","threadId":"c1"}}`))
	if _, frames := rec.take(); len(frames) != 1 || frames[0] != `time_clues_changed {"team":true,"id":"m3"}` {
		t.Fatalf("deleted: %v", frames)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM team_time_clues WHERE message_id IN ('m3','m4')`); n != 1 {
		t.Fatalf("deleted: %d rows", n)
	}
	// Nothing to drop: no frame for a new post, Node's frame for an edit.
	w.Handle(ctx, []byte(`{"type":"message_added","data":{"id":"m5","threadId":"c1","role":"user","timestamp":"t","parts":[{"type":"text","text":"hello"}]}}`))
	w.Handle(ctx, []byte(`{"type":"message_updated","data":{"id":"m6","threadId":"c1","role":"user","timestamp":"t","parts":[{"type":"text","text":"hello"}]}}`))
	if _, frames := rec.take(); len(frames) != 1 || !strings.Contains(frames[0], `"m6"`) {
		t.Fatalf("plain posts: %v", frames)
	}
}

// Run: the socket, the catch-up search with the member's token, and close
// 4001 ending it.
func TestRun(t *testing.T) {
	db := routetest.DB(t, schema)
	var searched sync.WaitGroup
	searched.Add(1)
	var once sync.Once
	var dials int
	var mu sync.Mutex
	h := http.NewServeMux()
	h.HandleFunc("/ws/team", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != "tok/=1" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		mu.Lock()
		dials++
		n := dials
		mu.Unlock()
		ctx := r.Context()
		_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"team_hello","data":{"teamName":"Design"},"team":true}`))
		if n == 1 {
			_ = c.Close(websocket.StatusGoingAway, "restart") // reconnects
			return
		}
		searched.Wait()
		_ = c.Close(4001, "revoked")
	})
	h.HandleFunc("/api/team/search", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok/=1" || r.URL.Query().Get("q") != "@Ben" {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[
			{"id":"a","threadId":"c1","role":"user","timestamp":"t","parts":[{"type":"text","text":"@Bennett hi"}],"channelName":"General"},
			{"id":"b","threadId":"c1","role":"user","timestamp":"t","parts":[{"type":"text","text":"@Ben 周五"}],"channelName":"General"}]}`))
		once.Do(searched.Done)
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	join(t, db, srv.URL)
	rec := newRecorder()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		New(rec.config(db)).Run(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("Run did not end on 4001")
	}
	select {
	case <-rec.woke:
	case <-ctx.Done():
		t.Fatal("the catch-up did not wake Node")
	}
	if wakes, _ := rec.take(); len(wakes) == 0 || !strings.Contains(wakes[0], "catch-up") {
		t.Fatalf("wakes %v", wakes)
	}
	if m, _ := Read(context.Background(), db); m.TeamName != "Design" {
		t.Fatalf("team name %q", m.TeamName)
	}
	mu.Lock()
	defer mu.Unlock()
	if dials != 2 {
		t.Fatalf("%d dials", dials)
	}

	// No membership: nothing to hold.
	if _, err := db.Exec(`DELETE FROM team_membership`); err != nil {
		t.Fatal(err)
	}
	end := make(chan struct{})
	go func() { New(rec.config(db)).Run(context.Background()); close(end) }()
	select {
	case <-end:
	case <-time.After(5 * time.Second):
		t.Fatal("Run without a membership")
	}
}
