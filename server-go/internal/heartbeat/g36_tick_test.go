package heartbeat

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const g36Schema = `CREATE TABLE workspaces (id TEXT PRIMARY KEY, path TEXT NOT NULL, name TEXT NOT NULL,
	is_temporary INTEGER NOT NULL DEFAULT 0, show_in_list INTEGER NOT NULL DEFAULT 1,
	is_session INTEGER NOT NULL DEFAULT 0, is_worktree INTEGER NOT NULL DEFAULT 0,
	auto_worktree INTEGER NOT NULL DEFAULT 0, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE chat_threads (id TEXT PRIMARY KEY NOT NULL, title TEXT NOT NULL, model TEXT, tools TEXT, tools_compact_view INTEGER,
	prompt_app_id TEXT, workspace_id TEXT, artifact_workspace_id TEXT, is_generating INTEGER, is_favorited INTEGER,
	is_favorite_pinned INTEGER, favorite_pinned_order INTEGER, sidebar_pin_slot INTEGER, is_incognito INTEGER,
	enable_artifacts INTEGER, parent_thread_id TEXT, reasoning_effort TEXT, fast_mode INTEGER, skill_ids TEXT,
	metadata TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
CREATE TABLE chat_messages (id TEXT PRIMARY KEY NOT NULL, thread_id TEXT NOT NULL, parent_id TEXT, slot_id TEXT,
	depth INTEGER NOT NULL DEFAULT 0, parent_tool_call_id TEXT, message TEXT NOT NULL, timestamp TEXT NOT NULL,
	metadata TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
INSERT INTO workspaces (id, path, name, created_at, updated_at) VALUES ('ws1', '/w', 'Default', 'x', 'x');`

func g36DB(t *testing.T) *sql.DB { return routetest.DB(t, g36Schema) }

// g36Env is a Service whose ticks Go runs, with fakes for the hooks.
type g36Env struct {
	s       *Service
	fs      *fakeSettings
	db      *sql.DB
	home    string
	mu      sync.Mutex
	frames  []string
	cleared []any
	tg      []string
	sent    bool // StartTurn's answer
	busy    bool
}

func newG36(t *testing.T, settings string, now time.Time) *g36Env {
	t.Helper()
	e := &g36Env{fs: &fakeSettings{st: parse(t, settings)}, db: g36DB(t), home: t.TempDir(), sent: true}
	e.s = &Service{Settings: e.fs, config: defaultConfig()}
	e.s.Go = &GoTick{
		DB:   func() *sql.DB { return e.db },
		Home: e.home,
		StartTurn: func(_ string, frame []byte) (bool, bool) {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.sent {
				e.frames = append(e.frames, string(frame))
			}
			return e.sent, e.busy
		},
		GroupStatus:  func() []any { return []any{} },
		ClearSkipped: func(id any) { e.mu.Lock(); e.cleared = append(e.cleared, id); e.mu.Unlock() },
		Tasks:        func() (string, bool) { return "[]", true },
		ToolModel:    func() (any, error) { return "tool:m", nil },
		Telegram: func(_ context.Context, u string, body []byte) error {
			e.mu.Lock()
			e.tg = append(e.tg, u+" "+string(body))
			e.mu.Unlock()
			return nil
		},
		Now:   func() time.Time { return now },
		Local: time.UTC,
	}
	return e
}

func (e *g36Env) file(t *testing.T, rel, body string) {
	t.Helper()
	p := filepath.Join(e.home, ".config", "astra-app", rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e *g36Env) thread(t *testing.T, id, ws, model string) {
	t.Helper()
	var m any
	if model != "" {
		m = model
	}
	if _, err := e.db.Exec(`INSERT INTO chat_threads (id, title, model, workspace_id, created_at, updated_at) VALUES (?, 'h', ?, ?, 'x', 'x')`, id, m, ws); err != nil {
		t.Fatal(err)
	}
}

func g36Get(o *jsonx.Object, k string) any { return o.Val(k) }

func g36Ms(v any) float64 { f, _ := v.(float64); return f }

// TestG36Golden: for each tick of testdata/g36_tick.json
// (electron/services/heartbeat-tick.golden.test.ts), Go sends Node's frame
// and leaves Node's state.
func TestG36Golden(t *testing.T) {
	b, err := os.ReadFile("testdata/g36_tick.json")
	if err != nil {
		t.Fatal(err)
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	cases := g36Get(v.(*jsonx.Object), "cases").([]any)
	if len(cases) < 6 {
		t.Fatalf("%d cases", len(cases))
	}
	for _, cv := range cases {
		c := cv.(*jsonx.Object)
		name := c.Val("name").(string)
		t.Run(name, func(t *testing.T) {
			now, err := time.Parse(time.RFC3339Nano, c.Val("now").(string))
			if err != nil {
				t.Fatal(err)
			}
			settings := jsonx.NewObject()
			chat := jsonx.NewObject()
			if m := c.Val("defaultModel"); m != nil {
				chat.Set("defaultModel", m)
			}
			settings.Set("chat", chat)
			settings.Set("general", parse(t, `{"defaultWorkspaceId":"ws1"}`))
			settings.Set("heartbeat", parse(t, `{"threadId":"hb"}`))
			e := newG36(t, jsonx.MarshalString(settings), now)
			tm, _ := c.Val("threadModel").(string)
			e.thread(t, "hb", "ws1", tm)
			spread(e.s.config, c.Val("config"))
			files := c.Val("files").(*jsonx.Object)
			for _, k := range files.Keys() {
				e.file(t, k, files.Val(k).(string))
			}
			groups := c.Val("groups").([]any)
			e.s.Go.GroupStatus = func() []any {
				out := make([]any, len(groups))
				for i, g := range groups {
					out[i], _ = jsonx.Parse(jsonx.Marshal(g))
				}
				return out
			}
			tasks := jsonx.MarshalString(c.Val("tasks"))
			e.s.Go.Tasks = func() (string, bool) { return tasks, true }
			tool := c.Val("toolModel")
			e.s.Go.ToolModel = func() (any, error) { return tool, nil }
			st := c.Val("state").(*jsonx.Object)
			e.s.g.patrol, e.s.g.hints = map[string]float64{}, map[string][]float64{}
			for _, p := range st.Val("patrol").([]any) {
				row := p.([]any)
				k, _ := chatKey(row[0])
				e.s.g.patrol[k] = g36Ms(row[1])
			}
			e.s.g.lastEmotion = g36Ms(st.Val("emotion"))
			for _, h := range st.Val("hints").([]any) {
				row := h.([]any)
				var ts []float64
				for _, x := range row[1].([]any) {
					ts = append(ts, g36Ms(x))
				}
				e.s.g.hints[row[0].(string)] = ts
			}

			if !e.s.goTick() {
				t.Fatal("the tick went to Node")
			}
			want := c.Val("want").(*jsonx.Object)
			wantFrame, _ := want.Val("frame").(string)
			gotFrame := ""
			if len(e.frames) > 0 {
				gotFrame = e.frames[0]
			}
			if len(e.frames) != int(g36Ms(want.Val("sends"))) || gotFrame != wantFrame {
				t.Errorf("frame:\n got %s\nwant %s", gotFrame, wantFrame)
			}
			if g, w := jsonx.MarshalString(e.cleared), jsonx.MarshalString(orEmpty(want.Val("cleared"))); g != w {
				t.Errorf("cleared %s, want %s", g, w)
			}
			wantPatrol := map[string]float64{}
			for _, p := range want.Val("patrol").([]any) {
				row := p.([]any)
				k, _ := chatKey(row[0])
				wantPatrol[k] = g36Ms(row[1])
			}
			if g, w := g36Map(e.s.g.patrol), g36Map(wantPatrol); g != w {
				t.Errorf("patrol %s, want %s", g, w)
			}
			if g, w := e.s.g.lastEmotion, g36Ms(want.Val("emotion")); g != w {
				t.Errorf("emotion %v, want %v", g, w)
			}
			wantHints := map[string][]float64{}
			for _, h := range want.Val("hints").([]any) {
				row := h.([]any)
				ts := []float64{}
				for _, x := range row[1].([]any) {
					ts = append(ts, g36Ms(x))
				}
				wantHints[row[0].(string)] = ts
			}
			if g, w := g36Map(e.s.g.hints), g36Map(wantHints); g != w {
				t.Errorf("hints %s, want %s", g, w)
			}
			if e.s.lastGoTick() != float64(now.UnixMilli()) {
				t.Errorf("lastHeartbeat %v", e.s.lastGoTick())
			}
		})
	}
}

func orEmpty(v any) any {
	if v == nil {
		return []any{}
	}
	return v
}

func g36Map[V any](m map[string]V) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	o := jsonx.NewObject()
	for _, k := range keys {
		o.Set(k, m[k])
	}
	return jsonx.MarshalString(o)
}

var g36Now = time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)

// TestG36ThreadCreated: no heartbeat thread yet: Go makes "💓 Heartbeat" in
// the default workspace on the default model and stores its id; a stored
// thread in another workspace is moved to the default one.
func TestG36ThreadCreated(t *testing.T) {
	e := newG36(t, `{"chat":{"defaultModel":"def:m"},"general":{"defaultWorkspaceId":"ws1"},"heartbeat":{"enabled":true}}`, g36Now)
	e.file(t, "HEARTBEAT.md", "- ping\n")
	if !e.s.goTick() || len(e.frames) != 1 {
		t.Fatalf("frames %v", e.frames)
	}
	st, _ := e.fs.Stored(context.Background())
	id, _ := dig(st, "heartbeat", "threadId").(string)
	if id == "" || dig(st, "heartbeat", "enabled") != true {
		t.Fatalf("settings %s", jsonx.MarshalString(st))
	}
	var title, ws, model string
	if err := e.db.QueryRow(`SELECT title, workspace_id, model FROM chat_threads WHERE id = ?`, id).Scan(&title, &ws, &model); err != nil {
		t.Fatal(err)
	}
	if title != "💓 Heartbeat" || ws != "ws1" || model != "def:m" {
		t.Fatalf("%q %q %q", title, ws, model)
	}
	if !strings.Contains(e.frames[0], `"threadId":"`+id+`"`) || !strings.Contains(e.frames[0], `"model":"tool:m"`) || !strings.Contains(e.frames[0], `"source":"heartbeat"`) {
		t.Fatalf("frame %s", e.frames[0])
	}

	m := newG36(t, `{"general":{"defaultWorkspaceId":"ws1"},"heartbeat":{"threadId":"old"}}`, g36Now)
	m.thread(t, "old", "tmp", "")
	m.file(t, "HEARTBEAT.md", "- ping\n")
	if !m.s.goTick() || len(m.frames) != 1 {
		t.Fatalf("frames %v", m.frames)
	}
	var moved string
	if err := m.db.QueryRow(`SELECT workspace_id FROM chat_threads WHERE id = 'old'`).Scan(&moved); err != nil || moved != "ws1" {
		t.Fatalf("workspace %q %v", moved, err)
	}
}

// TestG36Defers: what the port does not hold goes to Node, before any state
// changed.
func TestG36Defers(t *testing.T) {
	base := `{"general":{"defaultWorkspaceId":"ws1"},"heartbeat":{"threadId":"hb"}}`
	for _, c := range []struct {
		name string
		set  func(e *g36Env)
		st   string
	}{
		{"unknown timezone", func(e *g36Env) { e.s.config.Set("timezone", "Mars/Base") }, base},
		{"timezone not a string", func(e *g36Env) { e.s.config.Set("timezone", 8.0) }, base},
		{"prompt not a string", func(e *g36Env) { e.s.config.Set("prompt", 1.0) }, base},
		{"tool model is Node's", func(e *g36Env) { e.s.Go.ToolModel = func() (any, error) { return nil, httpx.ErrDefer } }, base},
		{"tasks are Node's", func(e *g36Env) { e.s.Go.Tasks = func() (string, bool) { return "", false } }, base},
		{"threadId not a string", nil, `{"general":{"defaultWorkspaceId":"ws1"},"heartbeat":{"threadId":5}}`},
		{"kill switch", func(e *g36Env) { e.s.Go.On = func() bool { return false } }, base},
		{"a group of an unknown shape", func(e *g36Env) {
			e.s.Go.GroupStatus = func() []any { return []any{"x"} }
		}, base},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newG36(t, c.st, g36Now)
			e.thread(t, "hb", "ws1", "")
			e.file(t, "HEARTBEAT.md", "- ping\n")
			if c.set != nil {
				c.set(e)
			}
			if e.s.goTick() {
				t.Fatal("Go ran the tick")
			}
			if len(e.frames) != 0 || e.s.g.lastEmotion != 0 || e.s.g.lastTick != 0 || len(e.cleared) != 0 {
				t.Fatalf("state changed: %v %v %v", e.frames, e.s.g.lastEmotion, e.cleared)
			}
		})
	}
}

// TestG36Pending: a tick while the last reply is out skips; one an hour
// later ticks again.
func TestG36Pending(t *testing.T) {
	now := g36Now
	e := newG36(t, `{"general":{"defaultWorkspaceId":"ws1"},"heartbeat":{"threadId":"hb"}}`, now)
	e.s.Go.Now = func() time.Time { return now }
	e.thread(t, "hb", "ws1", "")
	e.file(t, "HEARTBEAT.md", "- ping\n")
	if !e.s.goTick() || len(e.frames) != 1 || e.s.g.active != "hb" {
		t.Fatalf("first: %v %q", e.frames, e.s.g.active)
	}
	now = now.Add(15 * time.Minute)
	if !e.s.goTick() || len(e.frames) != 1 {
		t.Fatalf("pending: %v", e.frames)
	}
	now = now.Add(6 * time.Minute)
	if !e.s.goTick() || len(e.frames) != 2 {
		t.Fatalf("stale: %v", e.frames)
	}
	// The end of another thread's turn changes nothing; this one's frees it.
	e.s.Observe([]byte(`{"type":"generation_error","data":{"threadId":"x"}}`))
	if e.s.g.active != "hb" {
		t.Fatal("cleared by another thread")
	}
	e.s.Observe([]byte(`{"type":"generation_stopped","data":{"threadId":"hb"}}`))
	if e.s.g.active != "" {
		t.Fatal("not cleared")
	}
	// A busy thread: patrol and emotion are spent, nothing is pending.
	e.busy, e.sent = true, false
	now = now.Add(4 * time.Hour)
	if !e.s.goTick() || e.s.g.active != "" || e.s.g.lastEmotion != float64(now.UnixMilli()) {
		t.Fatalf("busy: %q %v", e.s.g.active, e.s.g.lastEmotion)
	}
}

// TestG36PendingReleased: a heartbeat whose thread was deleted, or one left
// pending when Heartbeat was turned off, no longer skips every later tick
// (Discord: lantian_x).
func TestG36PendingReleased(t *testing.T) {
	now := g36Now
	e := newG36(t, `{"general":{"defaultWorkspaceId":"ws1"},"heartbeat":{"threadId":"hb"}}`, now)
	e.s.Go.Now = func() time.Time { return now }
	e.thread(t, "hb", "ws1", "")
	e.file(t, "HEARTBEAT.md", "- ping\n")
	if !e.s.goTick() || e.s.g.active != "hb" {
		t.Fatalf("first: %q", e.s.g.active)
	}
	e.s.Stop()
	if e.s.g.active != "" {
		t.Fatalf("Stop left %q pending", e.s.g.active)
	}
	e.s.config = defaultConfig()
	if !e.s.goTick() || e.s.g.active != "hb" {
		t.Fatalf("after Stop: %q", e.s.g.active)
	}
	if _, err := e.db.Exec(`DELETE FROM chat_threads WHERE id = 'hb'`); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	n := len(e.frames)
	e.s.goTick()
	if len(e.frames) == n {
		t.Fatalf("a deleted thread's heartbeat still pending: %q", e.s.g.active)
	}
}

func (e *g36Env) reply(t *testing.T, id, text string) {
	t.Helper()
	part := jsonx.NewObject()
	part.Set("type", "text")
	part.Set("text", text)
	msg := jsonx.NewObject()
	msg.Set("id", id)
	msg.Set("role", "assistant")
	msg.Set("parts", []any{part})
	if _, err := e.db.Exec(`INSERT INTO chat_messages (id, thread_id, message, timestamp, created_at, updated_at) VALUES (?, 'hb', ?, ?, 'x', 'x')`,
		id, jsonx.MarshalString(msg), "2026-12-06T09:00:0"+id+".000Z"); err != nil {
		t.Fatal(err)
	}
}

// TestG36Response: all-clear is quiet; an alert goes to Telegram (cut at
// 4000), and from its third repeat it is held back; a tool model's failure
// is retried on the main model.
func TestG36Response(t *testing.T) {
	e := newG36(t, `{"chat":{"defaultModel":"def:m"},"telegram":{"botToken":"T0"},"general":{"defaultWorkspaceId":"ws1"},"heartbeat":{"threadId":"hb"}}`, g36Now)
	e.thread(t, "hb", "ws1", "")
	e.s.config.Set("targetChatId", "42")

	e.reply(t, "1", "  all fine\n\nHEARTBEAT_OK ")
	e.s.handleResponse("hb", false, "m")
	if len(e.tg) != 0 {
		t.Fatalf("quiet: %v", e.tg)
	}
	long := strings.Repeat("磁盘", 2100)
	e.reply(t, "2", long)
	for i := 0; i < 3; i++ {
		e.s.handleResponse("hb", false, "m")
	}
	if len(e.tg) != 2 {
		t.Fatalf("sends %d", len(e.tg))
	}
	wantText := "💓 Heartbeat Alert:\n\n" + long
	wantText = string([]rune(wantText)[:4000-1]) + "\n\n... (truncated)" // the emoji is two UTF-16 units
	wantBody := jsonx.NewObject()
	wantBody.Set("chat_id", "42")
	wantBody.Set("text", wantText)
	if e.tg[0] != "https://api.telegram.org/botT0/sendMessage "+jsonx.MarshalString(wantBody) {
		t.Fatalf("telegram %.200s", e.tg[0])
	}

	// The tool model gave up: the same message goes out on the main model.
	e.reply(t, "3", "Error: no tool")
	e.s.handleResponse("hb", true, "the tick")
	if len(e.frames) != 1 || !strings.Contains(e.frames[0], `"model":"def:m"`) || !strings.Contains(e.frames[0], `"text":"the tick"`) {
		t.Fatalf("retry %v", e.frames)
	}
	if e.s.g.active != "hb" || e.s.g.usedToolModel {
		t.Fatalf("retry state %q %v", e.s.g.active, e.s.g.usedToolModel)
	}
	if len(e.tg) != 2 {
		t.Fatal("a retried reply was delivered")
	}
	// Its reply ends it, and is read: on the main model, the error is an
	// alert.
	e.s.Observe([]byte(`{"type":"generation_completed","data":{"threadId":"hb"}}`))
	e.s.gmu.Lock()
	active := e.s.g.active
	e.s.gmu.Unlock()
	if active != "" {
		t.Fatal("still pending")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		e.mu.Lock()
		n := len(e.tg)
		e.mu.Unlock()
		if n == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the reply was not read: %d sends", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(e.tg[2], `Error: no tool`) {
		t.Fatalf("alert %s", e.tg[2])
	}
}

// TestG36RetryBusy: a retry waits for the finished turn's thread, then
// gives up into the alert.
func TestG36RetryBusy(t *testing.T) {
	retryBusy, retryEvery = 30*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { retryBusy, retryEvery = 30*time.Second, time.Second })
	e := newG36(t, `{"chat":{"defaultModel":"def:m"},"general":{"defaultWorkspaceId":"ws1"},"heartbeat":{"threadId":"hb"}}`, g36Now)
	e.thread(t, "hb", "ws1", "")
	e.sent, e.busy = false, true
	e.reply(t, "1", "I cannot do that")
	e.s.handleResponse("hb", true, "m")
	if e.s.g.active != "" || len(e.frames) != 0 {
		t.Fatalf("%q %v", e.s.g.active, e.frames)
	}
	if e.s.g.lastAlert == nil || *e.s.g.lastAlert != "I cannot do that" {
		t.Fatal("no alert after the retry gave up")
	}
}

func TestG36HeartbeatMd(t *testing.T) {
	g := &GoTick{Home: t.TempDir()}
	g.ensureHeartbeatMd()
	b, err := os.ReadFile(filepath.Join(g.Home, ".config", "astra-app", "HEARTBEAT.md"))
	if err != nil || string(b) != defaultHeartbeatMd {
		t.Fatalf("%q %v", b, err)
	}
	if err := os.WriteFile(filepath.Join(g.Home, ".config", "astra-app", "HEARTBEAT.md"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	g.ensureHeartbeatMd()
	if b, _ := os.ReadFile(filepath.Join(g.Home, ".config", "astra-app", "HEARTBEAT.md")); string(b) != "mine" {
		t.Fatal("overwritten")
	}
}

func TestG36DateMs(t *testing.T) {
	for _, c := range []struct {
		v    any
		want float64
		err  bool
	}{
		{"2026-12-06T14:10:00.000Z", 1796566200000, false},
		{"2026-12-06T22:10:00+08:00", 1796566200000, false},
		{"2026-12-06", 1796515200000, false},
		{nil, 0, false},
		{1.5, 1, false},
		{"Dec 6 2026", 0, true},
	} {
		got, err := dateMs(c.v, true)
		if (err != nil) != c.err || (!c.err && got != c.want) {
			t.Errorf("%v: %v %v", c.v, got, err)
		}
	}
	if v, err := dateMs(nil, false); err != nil || v == v {
		t.Errorf("absent: %v %v", v, err)
	}
}
