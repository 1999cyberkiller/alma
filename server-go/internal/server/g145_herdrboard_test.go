package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// g145Board is what serveHerdrBoard answers Node for body.
func g145Board(t *testing.T, s *Server, body string) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	s.serveHerdrBoard(w, httptest.NewRequest(http.MethodPost, herdrBoardPath, strings.NewReader(body)))
	if w.Header().Get("Content-Type") != "application/json" {
		t.Fatal(w.Header())
	}
	return w.Code, w.Body.String()
}

// G145: with herdr on Go, Node's boards, swarms and leads (boardHerdrHost)
// start, call and read herdr chats through Go's runtime.
func TestG145HerdrBoard(t *testing.T) {
	s := &Server{}
	if code, got := g145Board(t, s, `{"op":"ensureOnline"}`); code != 200 || got != `{"error":{"rpc":true,"code":"herdr_unavailable","message":"herdr is not running"}}` {
		t.Fatal(code, got)
	}
	for _, bad := range []string{``, `[]`, `null`, `{`} {
		if code, _ := g145Board(t, s, bad); code != 400 {
			t.Fatalf("%q: %d", bad, code)
		}
	}

	home, data := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(data, "herdr"), 0o755)
	snap, _ := jsonx.Parse([]byte(`{"workspaces":[{"workspace_id":"w1","label":"Alma"}],"panes":[
		{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":null,"cwd":"/w1"},
		{"pane_id":"w1:p2","tab_id":"w1:t2","workspace_id":"w1","agent":"claude","agent_status":"working","cwd":"/w1"}]}`))
	old := &g136Old{snap: snap.(*jsonx.Object)}
	t.Setenv(herdrGoKey, "1")
	s.herdrSvc = &herdr.Service{DataDir: data}
	rt := s.herdrGoRuntime(herdr.RuntimeOptions{
		DataDir:         filepath.Join(data, "herdr"),
		Old:             old,
		NoCore:          true,
		Hub:             herdr.HerdrHubOptions{Present: func(p string) bool { return p == "/x/herdr.sock" }},
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            func(...string) string { return "" },
		ClaudeProcesses: func(context.Context) []string { return nil },
		ClaudeDirs:      func() []string { return nil },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o herdr.SessionNamersOptions) herdr.SessionNamersOptions { return o },
	})
	if rt == nil {
		t.Fatal("no runtime")
	}
	rt.Calls.Pause = func(int) {}
	rt.Calls.Ps = func() string { return "" }
	rt.Calls.Kill = func(float64, string) {}
	s.herdrRT = rt
	s.herdrGoStart(context.Background()) // no database: no core start
	t.Cleanup(rt.Stop)
	for d := time.Now().Add(5 * time.Second); !rt.Hub.Online() && time.Now().Before(d); {
		time.Sleep(10 * time.Millisecond)
	}
	if !rt.Hub.Online() {
		t.Fatal("hub not online")
	}

	for _, c := range []struct{ body, want string }{
		{`{"op":"ensureOnline"}`, `{"value":true}`},
		// A herdr call, its answer or its HerdrRpcError.
		{`{"op":"call","method":"pane.read","params":{"pane_id":"w1:p1","source":"recent","lines":5},"timeoutMs":5000}`, `{"value":{"read":{"text":"$ hi"}}}`},
		{`{"op":"call","method":"pane.read","params":{"pane_id":"w1:p9"}}`, `{"error":{"rpc":true,"code":"pane_not_found","message":"no such pane"}}`},
		// A task in a chat that can't take it: start throws as Node's did.
		{`{"op":"start","body":{"text":"fix it","pane":"w1:p1"},"followTask":"fix it"}`, `{"error":{"rpc":true,"code":"no_agent","message":"` + jsonEsc(t, "w1:p1 is a shell with no agent in it; type a command into it with `astra-app herdr run --pane w1:p1 \"<command>\"`, or open a new chat in Alma") + `"}}`},
		{`{"op":"start","body":{"text":"fix it","pane":"w1:p2","args":["--yolo"]}}`, `{"error":{"rpc":true,"code":"busy","message":"` + jsonEsc(t, "w1:p2 is in the middle of a turn, so it can't take a task now. To only show the user where it is, run `astra-app herdr card --pane w1:p2` (its card, nothing sent); to hand work over, wait until it is free, pick a free chat or open a new one") + `"}}`},
		{`{"op":"start","body":{"text":"  ","pane":"w1:p2"}}`, `{"error":{"rpc":true,"code":"bad_request","message":"the task is empty"}}`},
		// No transcript to read: null.
		{`{"op":"lastReply","pane":"w1:p1"}`, `{"value":null}`},
		{`{"op":"messages","pane":"w1:p1","limit":5}`, `{"value":null}`},
		{`{"op":"sessionFile","pane":"w1:p1"}`, `{"value":null}`},
		{`{"op":"nope"}`, `{"error":{"rpc":true,"code":"bad_request","message":"unknown op"}}`},
	} {
		if code, got := g145Board(t, s, c.body); code != 200 || got != c.want {
			t.Errorf("%s:\n got %d %s\nwant %s", c.body, code, got, c.want)
		}
	}
	if got := old.calls(); strings.Contains(got, "send_text") || !strings.Contains(got, `pane.read {"pane_id":"w1:p1","source":"recent","lines":5}`) {
		t.Fatal(got)
	}
}

func jsonEsc(t *testing.T, s string) string {
	t.Helper()
	q := jsonx.MarshalString(s)
	return q[1 : len(q)-1]
}

// index.ts's board host over Go, as wired.
func TestG145HerdrBoardNodeSource(t *testing.T) {
	for file, wants := range map[string][]string{
		"server.ts": {"ask: body => goBridgePost(GO_PLUGIN_SET_URL, '" + herdrBoardPath + "', body),",
			"connect: () => new WebSocket(GO_PLUGIN_SET_URL.replace(/^http/, 'ws') + '/ws/herdr?client=desktop'),"},
		"herdr/index.ts": {"if (!svc) return goBoard?.host ?? null;", "        goHerdrOptions = options;\n        return;",
			"throw r.error.rpc ? new HerdrRpcError(String(r.error.code), message) : new Error(message);"},
	} {
		src, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", file))
		if err != nil {
			t.Skip(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(src), want) {
				t.Fatalf("%s lost %q", file, want)
			}
		}
	}
}
