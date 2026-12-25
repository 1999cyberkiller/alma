package teamhost

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const idleAuditSchema = `
CREATE TABLE team_audit (id INTEGER PRIMARY KEY AUTOINCREMENT, ts TEXT NOT NULL, actor TEXT NOT NULL, action TEXT NOT NULL, detail TEXT);
`

// idleRig is a listener started with no Node behind it (G283), over a
// temp chat database, with fake hooks.
type idleRig struct {
	f      *fakeNode
	rt     *Runtime
	db     *sql.DB
	idle   atomic.Bool
	parked atomic.Bool
	wakes  chan string
	mu     sync.Mutex
	added  []string
}

func newIdleRig(t *testing.T) *idleRig {
	t.Helper()
	r := &idleRig{f: &fakeNode{}, wakes: make(chan string, 16)}
	r.idle.Store(true)
	r.f.backend = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		w.WriteHeader(418)
		_, _ = w.Write(body)
	}))
	t.Cleanup(r.f.backend.Close)
	r.db = routetest.DB(t, viewsSchema+idleAuditSchema)
	r.rt = New(Config{
		RT:         r.f.rt,
		Secret:     "s3cret",
		ListenHost: "127.0.0.1",
		DB:         func() *sql.DB { return r.db },
		DataDir:    t.TempDir(),
		PublicPort: 24001,
		Settings: func(context.Context) (*jsonx.Object, error) {
			v, _ := jsonx.Parse([]byte(`{"team":{"host":{"name":"Org","email":"org@example.test"}}}`))
			o, _ := jsonx.AsObject(v)
			return o, nil
		},
		NodeIdle: func() bool { return r.idle.Load() },
		Wake:     func(reason string) { r.wakes <- reason },
		Busy:     func(id string) bool { return id == "c2" },
		Added: func(_ context.Context, tid, mid string, userPart bool) bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.added = append(r.added, tid+"/"+mid+"/"+map[bool]string{true: "user", false: "asst"}[userPart])
			return tid == "c1"
		},
		Parked: func() bool { return r.parked.Load() },
	})
	t.Cleanup(r.rt.Close)
	addMember(t, r.db, "m1", "Ann", "alma_tm_good")
	if err := r.rt.StartIdle(0); err != nil {
		t.Fatal(err)
	}
	if !r.rt.Idle() {
		t.Fatal("not idle")
	}
	return r
}

func (r *idleRig) dial(t *testing.T) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws://"+r.rt.Addr()+"/ws/team?token=alma_tm_good", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

func (r *idleRig) nodeCalls() []string {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return append([]string(nil), r.f.calls...)
}

func (r *idleRig) noWake(t *testing.T) {
	t.Helper()
	select {
	case w := <-r.wakes:
		t.Fatalf("woke Node: %s", w)
	default:
	}
}

func frameType(t *testing.T, s string) string {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatalf("frame %q: %v", s, err)
	}
	o, _ := jsonx.AsObject(v)
	typ, _ := o.Val("type").(string)
	return typ
}

// TestG283IdleListener: a member connects, hears presence and the hello,
// and gets the team channels' thread events, all without Node.
func TestG283IdleListener(t *testing.T) {
	r := newIdleRig(t)
	teamThread(t, r.db, "c1", "general", "channel", "2026-01-01", `{"role":"user","parts":[{"type":"text","text":"hi"}]}`, `{}`, `{"role":"assistant","parts":[{"type":"text","text":"ok"}]}`)
	c := r.dial(t)
	first := read(t, c)
	if frameType(t, first) != "team_members_changed" || !strings.Contains(first, `"team":true`) || !strings.Contains(first, `"m1"`) {
		t.Fatalf("members: %s", first)
	}
	if hello := read(t, c); frameType(t, hello) != "team_hello" || !strings.Contains(hello, `"teamName":"Org"`) {
		t.Fatalf("hello: %s", hello)
	}

	r.rt.ThreadEvent([]byte(`{"type":"thread_generating","data":{"threadId":"zz","isGenerating":true}}`))           // not a team channel
	r.rt.ThreadEvent([]byte(`{"type":"thread_title","data":{"threadId":"c1"}}`))                                    // not forwarded
	r.rt.ThreadEvent([]byte(`{"type":"thread_generating","data":{"id":"c1","isGenerating":true},"timestamp":"t"}`)) // id fallback
	if got := read(t, c); frameType(t, got) != "thread_generating" || !strings.Contains(got, `"isGenerating":true`) || !strings.Contains(got, `"team":true`) {
		t.Fatalf("generating: %s", got)
	}

	// busy and submit-added stay in Go.
	ctx := context.Background()
	b := jsonx.NewObject()
	b.Set("op", "busy")
	b.Set("ids", []any{"c1", "c2"})
	out, err := r.rt.call(ctx, b)
	if err != nil || jsonx.MarshalString(out.Val("busy")) != `[false,true]` {
		t.Fatalf("busy: %v %v", out, err)
	}
	b = jsonx.NewObject()
	b.Set("op", "submit-added")
	b.Set("threadId", "c1")
	b.Set("messageId", "c1-u")
	b.Set("userPart", true)
	if out, err := r.rt.call(ctx, b); err != nil || out.Val("ok") != true {
		t.Fatalf("submit-added: %v %v", out, err)
	}
	r.mu.Lock()
	added := strings.Join(r.added, ",")
	r.mu.Unlock()
	if added != "c1/c1-u/user" {
		t.Fatalf("added: %s", added)
	}

	// A deleted channel thread leaves the team (its audit row too).
	r.rt.ThreadEvent([]byte(`{"type":"thread_deleted","data":{"id":"c1"}}`))
	if got := read(t, c); frameType(t, got) != "team_channels_changed" || !strings.Contains(got, `"channels":null`) && !strings.Contains(got, `"channels":[]`) {
		t.Fatalf("deleted: %s", got)
	}
	var n int
	if err := r.db.QueryRow(`SELECT COUNT(*) FROM team_channels`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("channels left: %d %v", n, err)
	}
	var action string
	if err := r.db.QueryRow(`SELECT action FROM team_audit`).Scan(&action); err != nil || action != "channel.remove" {
		t.Fatalf("audit: %q %v", action, err)
	}

	r.noWake(t)
	if calls := r.nodeCalls(); len(calls) != 0 {
		t.Fatalf("Node was called: %v", calls)
	}
}

// TestG283AdoptAndPark: what only Node answers wakes it; its start on the
// same port adopts the listener with the member still connected; a
// parked child's stop hands it back to Go, a real stop closes it.
func TestG283AdoptAndPark(t *testing.T) {
	r := newIdleRig(t)
	c := r.dial(t)
	_ = read(t, c) // members
	_ = read(t, c) // hello

	backend := strings.TrimPrefix(r.f.backend.URL, "http://")
	go func() {
		if <-r.wakes != "team host view" {
			return
		}
		r.idle.Store(false)
		_ = r.rt.Start(0, backend) // Node's startHost, same port
	}()
	b := jsonx.NewObject()
	b.Set("op", "view")
	b.Set("what", "name")
	out, err := r.rt.call(context.Background(), b)
	if err != nil || out.Val("teamName") != "<Crew & Co>" {
		t.Fatalf("view after wake: %v %v", out, err)
	}
	if r.rt.Idle() {
		t.Fatal("still idle after adoption")
	}
	// The adopted listener reports who is here to Node.
	deadline := time.Now().Add(5 * time.Second)
	for {
		r.f.mu.Lock()
		n := len(r.f.presence)
		r.f.mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no presence report to Node")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Node fans its own events out now.
	r.rt.ThreadEvent([]byte(`{"type":"thread_generating","data":{"id":"c1"}}`))
	r.rt.listener().broadcast([]byte(`from-node`), nil)
	if got := read(t, c); got != "from-node" {
		t.Fatalf("socket after adoption: %s", got)
	}

	do := func(body string) {
		w := httptest.NewRecorder()
		r.rt.ServeNode(w, httptest.NewRequest("POST", NodeBridgePath, strings.NewReader(body)))
	}
	r.parked.Store(true)
	r.idle.Store(true)
	do(`{"op":"stop"}`)
	if !r.rt.Idle() || r.rt.Addr() == "" {
		t.Fatal("park did not hand the listener back")
	}
	r.rt.listener().broadcast([]byte(`still-here`), nil)
	if got := read(t, c); got != "still-here" {
		t.Fatalf("socket after park: %s", got)
	}

	r.parked.Store(false)
	do(`{"op":"stop"}`)
	if code, _ := closeCode(t, c); code != 1001 {
		t.Fatalf("stop close: %d", code)
	}
	if r.rt.Addr() != "" {
		t.Fatal("still listening")
	}
}

// TestG283AwaitTimeout: a proxied request with no Node in time is a 502,
// and a ThreadEvent while Node is waking is left to Node.
func TestG283AwaitTimeout(t *testing.T) {
	old := adoptWait
	adoptWait = 50 * time.Millisecond
	t.Cleanup(func() { adoptWait = old })
	r := newIdleRig(t)
	resp, err := http.Get("http://" + r.rt.Addr() + "/api/team/unknown-route")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status %d", resp.StatusCode)
	}
	select {
	case w := <-r.wakes:
		if !strings.HasPrefix(w, "team host request GET ") {
			t.Fatalf("wake reason %q", w)
		}
	default:
		t.Fatal("no wake")
	}
	b := jsonx.NewObject()
	b.Set("op", "view")
	if _, err := r.rt.call(context.Background(), b); !errors.Is(err, errNoNode) {
		t.Fatalf("call: %v", err)
	}

	teamThread(t, r.db, "c1", "general", "channel", "2026-01-01", `{"role":"user","parts":[]}`, `{}`, `{"role":"assistant","parts":[]}`)
	r.idle.Store(false)
	r.rt.ThreadEvent([]byte(`{"type":"thread_deleted","data":{"id":"c1"}}`))
	r.rt.flushEvents(context.Background())
	var n int
	if err := r.db.QueryRow(`SELECT COUNT(*) FROM team_channels`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("a waking Node's channel was unregistered by Go: %d %v", n, err)
	}
}
