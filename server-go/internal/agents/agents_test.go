package agents

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestUTF16Prefix(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
		ok   bool
	}{
		{"abc", 2, "ab", true},
		{"abc", 5, "abc", true},
		{"a😀b", 1, "a", true},
		{"a😀b", 2, "", false}, // splits the pair
		{"a😀b", 3, "a😀", true},
		{"", 0, "", true},
	} {
		got, ok := utf16Prefix(c.s, c.n)
		if got != c.want || ok != c.ok {
			t.Errorf("utf16Prefix(%q,%d) = %q,%v want %q,%v", c.s, c.n, got, ok, c.want, c.ok)
		}
	}
}

func TestDateMs(t *testing.T) {
	o := jsonx.NewObject()
	o.Set("iso", "2026-01-02T03:04:05.678Z")
	o.Set("isoNoMs", "2026-01-02T03:04:05Z")
	o.Set("null", nil)
	o.Set("t", true)
	o.Set("num", 12.9)
	o.Set("big", 9e15)
	o.Set("loose", "Jan 2 2026")
	o.Set("obj", jsonx.NewObject())
	ms, ok := dateMs(o, "iso")
	if !ok || ms != float64(time.Date(2026, 1, 2, 3, 4, 5, 678e6, time.UTC).UnixMilli()) {
		t.Fatalf("iso: %v %v", ms, ok)
	}
	if _, ok := dateMs(o, "isoNoMs"); !ok {
		t.Fatal("isoNoMs")
	}
	if ms, ok := dateMs(o, "missing"); !ok || !math.IsNaN(ms) {
		t.Fatal("missing is NaN")
	}
	if ms, _ := dateMs(o, "null"); ms != 0 {
		t.Fatal("null is 0")
	}
	if ms, _ := dateMs(o, "t"); ms != 1 {
		t.Fatal("true is 1")
	}
	if ms, _ := dateMs(o, "num"); ms != 12 {
		t.Fatal("num truncates")
	}
	if ms, _ := dateMs(o, "big"); !math.IsNaN(ms) {
		t.Fatal("big is NaN")
	}
	if _, ok := dateMs(o, "loose"); ok {
		t.Fatal("loose date must defer")
	}
	if _, ok := dateMs(o, "obj"); ok {
		t.Fatal("object must defer")
	}
}

func TestJSRound(t *testing.T) {
	if jsRound(-0.4) != 0.0 || math.Signbit(jsRound(-0.4).(float64)) {
		t.Fatal("-0")
	}
	if jsRound(2.5) != 3.0 || jsRound(-2.5) != -2.0 {
		t.Fatal("half")
	}
	if jsRound(math.NaN()) != nil {
		t.Fatal("NaN is null")
	}
}

func TestLoneEscape(t *testing.T) {
	if !loneEscape.MatchString(`"\ud800"`) || !loneEscape.MatchString(`"\\\uDC00"`) {
		t.Fatal("lone escape not found")
	}
	if loneEscape.MatchString(`"\\ud800"`) {
		t.Fatal("an escaped backslash is not an escape")
	}
}

type fakeTasks struct {
	list string
	get  map[string]string
}

func serve(t *testing.T, s *Service, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	reg := router.New("")
	s.Register(reg)
	w, err := routetest.Do(t, reg, method, path, "")
	if err != nil {
		if errors.Is(err, httpx.ErrDefer) {
			w.Code = -1
			return w
		}
		t.Fatal(err)
	}
	return w
}

func newService(t *testing.T, f fakeTasks) *Service {
	home := t.TempDir()
	db := routetest.DB(t, `CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, parent_id TEXT, slot_id TEXT, depth INTEGER, parent_tool_call_id TEXT, message TEXT NOT NULL, timestamp INTEGER, metadata TEXT, created_at TEXT, updated_at TEXT)`)
	return &Service{
		DB:    func() *sql.DB { return db },
		Tasks: func(context.Context) (string, error) { return f.list, nil },
		Task: func(_ context.Context, id string) (string, bool, error) {
			v, ok := f.get[id]
			return v, ok, nil
		},
		Home: func() (string, error) { return home, nil },
		Now:  func() time.Time { return time.UnixMilli(1_800_000_000_000) },
		Probe: func(_ context.Context, name string, args []string, _ time.Duration) ([]byte, bool, bool) {
			if name == "which" && args[0] == "codex" {
				return []byte(" /opt/codex\r\n/other\n"), true, true
			}
			if name == "/opt/codex" {
				return []byte("codex 1.0\n"), true, true
			}
			return nil, false, true
		},
	}
}

func TestListShapes(t *testing.T) {
	s := newService(t, fakeTasks{list: `[
		{"id":"a","status":"running","createdAt":"2027-01-15T07:59:00.000Z","subagentType":"x"},
		{"id":"b","status":"completed","updatedAt":"2026-01-01T00:00:00.000Z","result":{"success":true,"completedAt":"c"}},
		{"id":"c","status":"failed","updatedAt":"2026-02-01T00:00:00.000Z","result":"oops"},
		{"id":"d","status":"completed","updatedAt":"2026-01-01T00:00:00.000Z"}
	]`})
	codex := "/opt/codex"
	if runtime.GOOS == "windows" { // G305: where, then what libuv would start
		dir := t.TempDir()
		codex = filepath.Join(dir, "codex")
		if err := os.WriteFile(codex+".exe", nil, 0o644); err != nil { // never run
			t.Fatal(err)
		}
		s.Probe = func(_ context.Context, name string, args []string, _ time.Duration) ([]byte, bool, bool) {
			if name == "where" && args[0] == "codex" {
				return []byte(codex + "\r\n" + codex + ".cmd\r\n"), true, true
			}
			if name == codex+".exe" {
				return []byte("codex 1.0\r\n"), true, true
			}
			return nil, false, true
		}
	}
	w := serve(t, s, "GET", "/api/agents")
	if w.Code != 200 {
		t.Fatalf("code %d", w.Code)
	}
	var got struct {
		Discovered []map[string]any
		Running    []map[string]any
		Recent     []map[string]any
		Stats      map[string]float64
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Discovered[2]["path"] != codex || got.Discovered[2]["version"] != "codex 1.0" || got.Discovered[0]["installed"] != false {
		t.Fatalf("discovered %v", got.Discovered)
	}
	if got.Running[0]["runMinutes"] != float64(1) || got.Running[0]["type"] != "x" {
		t.Fatalf("running %v", got.Running)
	}
	var order []string
	for _, r := range got.Recent {
		order = append(order, r["id"].(string))
	}
	if strings.Join(order, ",") != "c,b,d" {
		t.Fatalf("recent order %v", order)
	}
	if _, has := got.Recent[0]["success"]; has {
		t.Fatal("a string result has no success")
	}
	if got.Stats["totalDiscovered"] != 1 || got.Stats["totalRunning"] != 1 || got.Stats["totalCompleted"] != 2 || got.Stats["totalFailed"] != 1 {
		t.Fatalf("stats %v", got.Stats)
	}

	// A NaN sort key defers.
	s = newService(t, fakeTasks{list: `[{"id":"b","status":"completed"},{"id":"c","status":"failed","updatedAt":"2026-02-01T00:00:00.000Z"}]`})
	if w := serve(t, s, "GET", "/api/agents"); w.Code != -1 {
		t.Fatalf("NaN sort key: code %d", w.Code)
	}
}

func TestDetailAndResume(t *testing.T) {
	s := newService(t, fakeTasks{get: map[string]string{
		"mem":  `{"id":"mem","status":"completed","prompt":"p","messages":[{"role":"user","content":"hi","timestamp":"t"},{"role":"x"},5]}`,
		"disk": `{"id":"disk","status":"running","messages":[{"role":"user","content":"mem"}]}`,
		"db":   `{"id":"db","status":"failed"}`,
		"bad":  `{"id":"bad","status":"failed","messages":[null]}`,
		"ctx":  `{"id":"ctx","status":"failed","parentThreadId":"t","parentMessageId":"m"}`,
	}})
	home, _ := s.Home()
	logs := filepath.Join(home, ".config", "astra-app", "tasks", "logs")
	os.MkdirAll(logs, 0o755)
	os.WriteFile(filepath.Join(logs, "disk.jsonl"), []byte(`{"role":"assistant","content":null,"timestamp":1}`+"\n\n"), 0o644)
	os.WriteFile(filepath.Join(logs, "mem.jsonl"), []byte("{broken\n"), 0o644)
	db := s.DB()
	db.Exec(`INSERT INTO chat_messages (id, thread_id, parent_tool_call_id, message, timestamp, created_at) VALUES ('m1','db','tc','{"role":"assistant","parts":[{"type":"text","text":"a"},{"type":"tool"},{"type":"text","text":"b"}]}',1,'2026'), ('m2','db',NULL,'{}',2,'x')`)

	check := func(path, want string) {
		t.Helper()
		w := serve(t, s, "GET", path)
		if w.Code != 200 {
			t.Fatalf("%s: code %d", path, w.Code)
		}
		var v struct{ Messages json.RawMessage }
		json.Unmarshal(w.Body.Bytes(), &v)
		if string(v.Messages) != want {
			t.Fatalf("%s: messages %s want %s", path, v.Messages, want)
		}
	}
	check("/api/agents/tasks/mem", `[{"role":"user","content":"hi","createdAt":"t"},{"role":"x","content":""},{"content":""}]`)
	check("/api/agents/tasks/disk", `[{"role":"assistant","content":"","createdAt":1}]`)
	check("/api/agents/tasks/db", `[{"role":"assistant","content":"a\nb","createdAt":"2026"}]`)
	if w := serve(t, s, "GET", "/api/agents/tasks/bad"); w.Code != -1 {
		t.Fatalf("null message: code %d", w.Code)
	}
	if w := serve(t, s, "GET", "/api/agents/tasks/none"); w.Code != 404 {
		t.Fatalf("missing: code %d", w.Code)
	}
	if w := serve(t, s, "POST", "/api/agents/tasks/disk/resume"); w.Code != http.StatusConflict {
		t.Fatalf("resume running: code %d", w.Code)
	}
	if w := serve(t, s, "POST", "/api/agents/tasks/db/resume"); w.Code != http.StatusConflict {
		t.Fatalf("resume without context: code %d", w.Code)
	}
	if w := serve(t, s, "POST", "/api/agents/tasks/ctx/resume"); w.Code != -1 {
		t.Fatalf("resume with context: code %d", w.Code)
	}
}

// G305: the file execFile starts on Windows, per libuv's search_path and
// Node's batch-file refusal (empty stand-ins, never run).
func TestG305WinSpawnTarget(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"a.exe", "b", "b.com", "b.exe", "c.cmd", "d.v1", "e."} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "f.exe"), 0o755); err != nil {
		t.Fatal(err)
	}
	j := func(n string) string { return filepath.Join(dir, n) }
	for in, want := range map[string]string{
		"a":     j("a.exe"),
		"a.exe": j("a.exe"),
		"b":     j("b.com"), // the bare file is never tried
		"d.v1":  j("d.v1"),
		"c.cmd": "",
		"C.CMD": "",
		"e.":    "", // a trailing dot is no extension
		"f":     "", // a directory
		"g":     "",
	} {
		got, ok := winSpawnTarget(j(in))
		if ok != (want != "") || got != want {
			t.Errorf("%s: %q %v, want %q", in, got, ok, want)
		}
	}
}
