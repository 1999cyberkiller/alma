package teammember

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/refs"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// fakeClues is a ReadClues that records what it was asked to read.
type fakeClues struct {
	mu    sync.Mutex
	calls []string // id|title|addressed|author|slot|text
	gate  map[string]chan struct{}
	fail  map[string]bool
}

func (f *fakeClues) read(_ context.Context, _ *sql.DB, p refs.TeamPost, title string) (refs.TimeClueResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, fmt.Sprintf("%s|%s|%v|%s|%s|%s", p.ID, title, p.Addressed, p.Author, p.SlotID, p.Text))
	g := f.gate[p.ID]
	fail := f.fail[p.ID]
	f.mu.Unlock()
	if g != nil {
		<-g
	}
	if fail {
		return refs.TimeClueResult{}, refs.ErrTimeCluesNode
	}
	if p.Addressed {
		return refs.TimeClueResult{Count: 1, Parser: "model"}, nil
	}
	return refs.TimeClueResult{Parser: "model"}, nil
}

func (f *fakeClues) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls
	f.calls = nil
	return c
}

// G225: delivered posts are read in Go, as onTeamMemberEvent reads them.
func TestG225ReadDelivered(t *testing.T) {
	ctx := context.Background()
	db := routetest.DB(t, schema)
	join(t, db, "http://192.168.1.9:24001")
	rec := newRecorder()
	fake := &fakeClues{gate: map[string]chan struct{}{}, fail: map[string]bool{"m5": true}}
	cfg := rec.config(db)
	cfg.ReadClues = fake.read
	w := New(cfg)

	w.Handle(ctx, []byte(`{"type":"team_channels_changed","data":{"channels":[{"threadId":"c1","name":"General"}]}}`))
	w.Handle(ctx, []byte(`{"type":"message_added","data":{"id":"m1","threadId":"c1","role":"user","timestamp":"2026-12-08T01:00:00.000Z","parts":[{"type":"text","text":"@Ben 周一交稿"}],"metadata":{"sentAtTimeZone":"Asia/Shanghai","teamAuthor":{"name":"Ann"}}}}`))
	w.busy.Wait()
	if c := fake.take(); len(c) != 1 || c[0] != "m1|General|true|Ann|m1|@Ben 周一交稿" {
		t.Fatalf("calls %v", c)
	}
	if wakes, frames := rec.take(); len(wakes) != 0 || len(frames) != 1 || frames[0] != `time_clues_changed {"team":true,"id":"m1"}` {
		t.Fatalf("addressed: %v %v", wakes, frames)
	}

	// Every post is read (an edit may have taken the mention away); a new
	// one with no clue says nothing, an edit always does.
	w.Handle(ctx, []byte(`{"type":"message_added","data":{"id":"m2","threadId":"c9","role":"user","timestamp":"t","parts":[{"type":"text","text":"hello"}],"metadata":{"slotId":"s2"}}}`))
	w.busy.Wait()
	w.Handle(ctx, []byte(`{"type":"message_updated","data":{"id":"m3","threadId":"c1","role":"user","timestamp":"t","parts":[]}}`))
	w.busy.Wait()
	if c := fake.take(); len(c) != 2 || c[0] != "m2||false||s2|hello" || !strings.HasPrefix(c[1], "m3|General|false") {
		t.Fatalf("calls %v", c)
	}
	if _, frames := rec.take(); len(frames) != 1 || !strings.Contains(frames[0], `"m3"`) {
		t.Fatalf("plain posts: %v", frames)
	}

	// Deliveries while the post is being read: the newest one is read
	// after it, once.
	gate := make(chan struct{})
	fake.mu.Lock()
	fake.gate["m4"] = gate
	fake.mu.Unlock()
	for i, text := range []string{"@Ben v1", "@Ben v2", "@Ben v3"} {
		w.Handle(ctx, []byte(`{"type":"message_added","data":{"id":"m4","threadId":"c1","role":"user","timestamp":"t","parts":[{"type":"text","text":"`+text+`"}]}}`))
		if i == 0 {
			// v1 is being read (held at the gate) before v2 and v3 arrive.
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
				fake.mu.Lock()
				n := len(fake.calls)
				fake.mu.Unlock()
				if n == 1 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("v1 never read")
				}
			}
		}
	}
	close(gate)
	w.busy.Wait()
	if c := fake.take(); len(c) != 2 || !strings.HasSuffix(c[0], "|@Ben v1") || !strings.HasSuffix(c[1], "|@Ben v3") {
		t.Fatalf("in flight: %v", c)
	}
	if _, frames := rec.take(); len(frames) != 1 {
		t.Fatalf("in flight frames: %v", frames)
	}

	// A post Go cannot read wakes Node.
	w.Handle(ctx, []byte(`{"type":"message_added","data":{"id":"m5","threadId":"c1","role":"user","timestamp":"t","parts":[{"type":"text","text":"@Ben 明天"}]}}`))
	w.busy.Wait()
	if wakes, frames := rec.take(); len(wakes) != 1 || wakes[0] != "team post addressed to me" || len(frames) != 0 {
		t.Fatalf("fallback: %v %v", wakes, frames)
	}
}

// G225: the catch-up reads, newest first, at most 20 posts not yet read
// by the model.
func TestG225CatchUp(t *testing.T) {
	ctx := context.Background()
	db := routetest.DB(t, schema)
	var results []string
	for i := range 22 {
		results = append(results, fmt.Sprintf(`{"id":"p%02d","threadId":"c1","role":"user","timestamp":"2026-12-08T01:00:%02d.000Z","parts":[{"type":"text","text":"@Ben 周%d"}]}`, i, i, i%7+1))
	}
	results = append(results,
		`{"id":"named","threadId":"c1","role":"user","timestamp":"2026-12-09T00:00:00.000Z","parts":[{"type":"text","text":"@Ben x"}],"channelName":""}`,
		`{"id":"done","threadId":"c1","role":"user","timestamp":"2026-12-10T00:00:00.000Z","parts":[{"type":"text","text":"@Ben 已读"}]}`)
	h := http.NewServeMux()
	h.HandleFunc("/api/team/channels", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok/=1" {
			http.Error(w, "bad", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"channels":[{"threadId":"c1","name":"General"}]}`))
	})
	h.HandleFunc("/api/team/search", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "@Ben" {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"results":[` + strings.Join(results, ",") + `]}`))
	})
	srv := httptest.NewServer(h)
	defer srv.Close()
	join(t, db, srv.URL)
	m, _ := Read(ctx, db)
	done := post(t, `{"id":"done","threadId":"c1","role":"user","timestamp":"2026-12-10T00:00:00.000Z","parts":[{"type":"text","text":"@Ben 已读"}]}`)
	if _, err := db.Exec(`INSERT INTO time_clue_index_state VALUES ('team:done', ?, 'model')`, SourceHash(done, "Ben")); err != nil {
		t.Fatal(err)
	}
	// A grammar reading is read again (the model may do better now).
	p21 := post(t, results[21])
	if _, err := db.Exec(`INSERT INTO time_clue_index_state VALUES ('team:p21', ?, 'grammar')`, SourceHash(p21, "Ben")); err != nil {
		t.Fatal(err)
	}

	rec := newRecorder()
	fake := &fakeClues{fail: map[string]bool{}}
	cfg := rec.config(db)
	cfg.ReadClues = fake.read
	w := New(cfg)
	w.catchUp(ctx, m)
	c := fake.take()
	if len(c) != catchUpLimit {
		t.Fatalf("%d reads: %v", len(c), c)
	}
	// channelName as given, an empty one included.
	if c[0] != "named||true||named|@Ben x" {
		t.Fatalf("first %q", c[0])
	}
	if !strings.HasPrefix(c[1], "p21|General|true") || !strings.HasPrefix(c[19], "p03|") {
		t.Fatalf("order %q … %q", c[1], c[19])
	}
	if _, frames := rec.take(); len(frames) != 1 || frames[0] != `time_clues_changed {"team":true}` {
		t.Fatalf("frames %v", frames)
	}

	// A post Go cannot read wakes Node, as before.
	fake.fail["named"] = true
	w.catchUp(ctx, m)
	if wakes, _ := rec.take(); len(wakes) != 1 || wakes[0] != "team post addressed to me (catch-up)" {
		t.Fatalf("wakes %v", wakes)
	}

	// The host unreachable: logged, nothing read.
	srv.Close()
	fake.take()
	w.catchUp(ctx, m)
	if c := fake.take(); len(c) != 0 {
		t.Fatalf("read without a host: %v", c)
	}
}
