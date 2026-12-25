package herdr

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

func closeSnap() any {
	v, _ := jsonx.Parse([]byte(`{"workspaces":[{"workspace_id":"w1","label":"Alma"},{"workspace_id":"w2"}],
		"tabs":[{"tab_id":"t1","label":"Main"},{"tab_id":"t2"},{"tab_id":"t3"}],
		"panes":[{"pane_id":"p1","tab_id":"t1","workspace_id":"w1"},{"pane_id":"p2","tab_id":"t1","workspace_id":"w1"},
		{"pane_id":"p3","tab_id":"t2","workspace_id":"w2"},{"pane_id":"p4","tab_id":"t3","workspace_id":"w2"}]}`))
	return v
}

func TestCloseChat(t *testing.T) {
	f := newHub()
	reg, s := hubReg(f)
	s.DataDir = t.TempDir()
	ok := func(*jsonx.Object) (any, *jsonx.Object) { return map[string]any{"ok": true}, nil }
	f.calls["workspace.close"], f.calls["tab.close"] = ok, ok

	for _, body := range []string{"", "{}", `{"pane":"  "}`, `{"pane":3}`} {
		wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/close", body, 400), `{"error":{"code":"bad_request","message":"expected {pane}"}}`)
	}
	f.online, f.why = false, "socket gone"
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/close", `{"pane":"p1"}`, 502), `{"error":{"code":"herdr_unavailable","message":"socket gone"}}`)
	f.online, f.snap = true, closeSnap()
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/close", `{"pane":"p9"}`, 200), "{\"error\":{\"code\":\"not_found\",\"message\":\"no herdr chat p9; run `astra-app herdr chats`\"}}")

	// Not opened by `astra-app herdr new`: the tab closes, the workspace stays.
	f.log, f.args = nil, nil
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/close", `{"pane":" p1 "}`, 200),
		`{"ok":true,"pane_id":"p1","workspace_id":"w1","workspace":"Alma","closed_workspace":false,"kept":"not_opened_by_new"}`)
	if got := f.ops(); got != "state,call tab.close,kick" {
		t.Fatalf("ops %s", got)
	}
	if a := f.argsOf("call tab.close"); js(a.Val("params")) != `{"tab_id":"t1"}` {
		t.Fatalf("tab.close %s", js(a))
	}

	// Opened by new, another tab still there: the tab only.
	s.markOpened("w2")
	s.markOpened("w0")
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/close", `{"pane":"p3"}`, 200),
		`{"ok":true,"pane_id":"p3","workspace_id":"w2","workspace":"w2","closed_workspace":false,"kept":"other_chats"}`)

	// Its last chat (two panes, one tab in w1 once marked): the workspace.
	s.markOpened("w1")
	f.log, f.args = nil, nil
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/close", `{"pane":"p2"}`, 200),
		`{"ok":true,"pane_id":"p2","workspace_id":"w1","workspace":"Alma","closed_workspace":true,"kept":null}`)
	if got := f.ops(); got != "state,call workspace.close,kick" {
		t.Fatalf("ops %s", got)
	}
	if got := strings.Join(s.readOpened(), ","); got != "w2,w0" {
		t.Fatalf("opened %s", got)
	}
	b, _ := os.ReadFile(filepath.Join(s.DataDir, "herdr", "opened-workspaces.json"))
	if string(b) != `["w2","w0"]` {
		t.Fatalf("file %s", b)
	}

	// The hub call's errors: an RPC error answers 200, herdr_unavailable 502.
	f.calls["tab.close"] = func(*jsonx.Object) (any, *jsonx.Object) { return nil, rpcE("tab_not_found", "no tab t1") }
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/close", `{"pane":"p1"}`, 200), `{"error":{"code":"tab_not_found","message":"no tab t1"}}`)
	f.calls["tab.close"] = func(*jsonx.Object) (any, *jsonx.Object) { return nil, rpcE("herdr_unavailable", "gone") }
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/close", `{"pane":"p1"}`, 502), `{"error":{"code":"herdr_unavailable","message":"gone"}}`)

	// Defers: a snapshot task.ts reads differently, a bridge that failed
	// before the write, a body with a lone surrogate.
	f.snap = map[string]any{"panes": "nope"}
	wantDefer(t, reg, "POST", "/api/herdr/close", `{"pane":"p1"}`)
	f.snap = closeSnap()
	f.fail["state"] = dialErr
	wantDefer(t, reg, "POST", "/api/herdr/close", `{"pane":"p1"}`)
	delete(f.fail, "state")
	f.fail["call tab.close"] = dialErr
	wantDefer(t, reg, "POST", "/api/herdr/close", `{"pane":"p1"}`)
	wantDefer(t, reg, "POST", "/api/herdr/close", `{"pane":"\ud800"}`)
}

func TestCloseChatIdle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("named pipes: herdr may be there")
	}
	f := newHub()
	reg, s := hubReg(f)
	// A short HOME: a socket path past sun_path's 104 bytes fails otherwise.
	home, err := os.MkdirTemp("/tmp", "g23c")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	env := map[string]string{"PATH": filepath.Join(home, "bin")}
	idle := true
	s.Idle = func(context.Context) (IdleEnv, bool) {
		return IdleEnv{Env: func(k string) string { return env[k] }, Home: home, Host: "h"}, idle
	}
	reason, _, ok := idleOffline(IdleEnv{Env: func(k string) string { return env[k] }, Home: home}, runtime.GOOS)
	if !ok || reason == "" {
		t.Fatalf("idleOffline %q %v", reason, ok)
	}
	got := routetest.Obj(t, reg, "POST", "/api/herdr/close", `{"pane":"p1"}`, 502)
	wantJSON(t, got, js(map[string]any{"error": map[string]any{"code": "herdr_unavailable", "message": reason}}))
	if f.ops() != "" {
		t.Fatalf("idle close reached the hub: %s", f.ops())
	}
	// The pane check still comes first.
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/close", `{}`, 400), `{"error":{"code":"bad_request","message":"expected {pane}"}}`)
	// A socket on disk, or Node up: the hub answers.
	idle = false
	f.online, f.why = false, "hub says"
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/close", `{"pane":"p1"}`, 502), `{"error":{"code":"herdr_unavailable","message":"hub says"}}`)
}
