package server

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/threads"
)

func testHomeEnv(home string) []string {
	k := "HOME"
	if runtime.GOOS == "windows" {
		k = "USERPROFILE"
	}
	return []string{k + "=" + home, "PATH=" + os.Getenv("PATH")}
}

func writeTestHooksJSON(t *testing.T, home, body string) string {
	t.Helper()
	p := filepath.Join(home, ".config", "astra-app", "hooks.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func waitForFileContent(t *testing.T, path string, want func(string) bool) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(path)
		if err == nil && want(string(b)) {
			return string(b)
		}
		time.Sleep(15 * time.Millisecond)
	}
	b, _ := os.ReadFile(path)
	t.Fatalf("timed out waiting for %s; last content=%q", path, string(b))
	return ""
}

func newIdleThreadsService(idle *bool) *threads.Service {
	th := threads.New(func() string { return "ws://127.0.0.1:0/ws/threads" }, "", nil, nil, nil)
	th.EnableControls(&threads.Controls{
		Gen: &genreg.Registry{},
		DB:  func() *sql.DB { return nil },
	})
	th.LocalHub = func() bool { return *idle }
	return th
}

func TestIdleThreadHooksRunWhenIdleAndSkipWhenAwake(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test command")
	}
	home := t.TempDir()
	outCreated := filepath.Join(home, "created.log")
	outDeleted := filepath.Join(home, "deleted.log")
	hooksBody := `{
  "hooks": {
    "thread.created": [{"hooks": [{"command": "cat >> \"` + outCreated + `\"; echo >> \"` + outCreated + `\""}]}],
    "thread.deleted": [{"hooks": [{"command": "cat >> \"` + outDeleted + `\"; echo >> \"` + outDeleted + `\""}]}]
  }
}`
	writeTestHooksJSON(t, home, hooksBody)

	idle := true
	th := newIdleThreadsService(&idle)
	s := &Server{
		Threads: th,
		nodeEnv: testHomeEnv(home),
	}
	th.OnBroadcast = s.idleThreadHookEvent

	// 1. Node is idle (LocalOpen == true): thread_created fires the hook once.
	row := jsonx.NewObject()
	row.Set("id", "th-1")
	row.Set("title", "First Chat")
	row.Set("model", "openai:gpt-5")
	th.IdleSync("thread_created", row)

	gotCreated := waitForFileContent(t, outCreated, func(s string) bool {
		return strings.Contains(s, `"threadId":"th-1"`) && strings.HasSuffix(s, "\n")
	})
	wantCreated := `{"hook":"thread.created","input":{"threadId":"th-1","title":"First Chat","model":"openai:gpt-5"},"matcher":""}` + "\n"
	if gotCreated != wantCreated {
		t.Fatalf("thread.created stdin = %q, want %q", gotCreated, wantCreated)
	}

	// 2. Node is idle: thread_deleted fires the hook once.
	del := jsonx.NewObject()
	del.Set("id", "th-1")
	th.IdleSync("thread_deleted", del)

	gotDeleted := waitForFileContent(t, outDeleted, func(s string) bool {
		return strings.Contains(s, `"threadId":"th-1"`) && strings.HasSuffix(s, "\n")
	})
	wantDeleted := `{"hook":"thread.deleted","input":{"threadId":"th-1"},"matcher":""}` + "\n"
	if gotDeleted != wantDeleted {
		t.Fatalf("thread.deleted stdin = %q, want %q", gotDeleted, wantDeleted)
	}

	// 3. Node is awake (LocalOpen == false): OnBroadcast from Node must NOT double-fire.
	idle = false
	if th.LocalOpen() {
		t.Fatal("expected LocalOpen() == false when Node is awake")
	}
	s.idleThreadHookEvent([]byte(`{"type":"thread_created","data":{"id":"th-2","title":"Awake Chat","model":"openai:gpt-5"}}`))
	s.idleThreadHookEvent([]byte(`{"type":"thread_deleted","data":{"id":"th-2"}}`))
	time.Sleep(150 * time.Millisecond)

	bCreated, _ := os.ReadFile(outCreated)
	if string(bCreated) != wantCreated {
		t.Fatalf("double-fired thread.created while Node awake: %q", string(bCreated))
	}
	bDeleted, _ := os.ReadFile(outDeleted)
	if string(bDeleted) != wantDeleted {
		t.Fatalf("double-fired thread.deleted while Node awake: %q", string(bDeleted))
	}
}

func TestIdleThreadHookDataFallbackWhenLocalHubOff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test command")
	}
	home := t.TempDir()
	out := filepath.Join(home, "fallback.log")
	writeTestHooksJSON(t, home, `{"hooks":{"thread.created":[{"hooks":[{"command":"cat > \"`+out+`\""}]}]}}`)

	s := &Server{nodeEnv: testHomeEnv(home)}
	row := jsonx.NewObject()
	row.Set("id", "th-fallback")
	row.Set("title", "No Hub")
	s.idleThreadHookData("thread_created", row)

	got := waitForFileContent(t, out, func(v string) bool { return strings.HasSuffix(v, "}") })
	want := `{"hook":"thread.created","input":{"threadId":"th-fallback","title":"No Hub"},"matcher":""}`
	if got != want {
		t.Fatalf("fallback stdin = %q, want %q", got, want)
	}
}

func TestIdleThreadHooksBootNeed(t *testing.T) {
	ctx := context.Background()
	db := g23DB(t)
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)

	// Plannable thread.created/thread.deleted rules do NOT wake Node at boot.
	home := t.TempDir()
	writeTestHooksJSON(t, home, `{"hooks":{"thread.created":[{"hooks":[{"command":"echo hi"}]}],"thread.deleted":[{"matcher":"^$","hooks":[{"command":"echo bye"}]}]}}`)
	s := &Server{herdrRT: &herdr.Runtime{}, nodeEnv: testHomeEnv(home)}
	if got := s.bootNeedMore(ctx, db, now); got != "" {
		t.Fatalf("plannable thread hooks should keep Node idle, got %q", got)
	}

	// Kill switch ALMA_NODE_IDLE_HOOKS=1 wakes Node at boot.
	t.Setenv(idleThreadHooksKill, "1")
	if got := s.bootNeedMore(ctx, db, now); got != "hooks.json thread.created" {
		t.Fatalf("kill switch: got %q, want hooks.json thread.created", got)
	}
	t.Setenv(idleThreadHooksKill, "")

	// Unplannable JS-only regex matcher wakes Node at boot.
	homeBad := t.TempDir()
	writeTestHooksJSON(t, homeBad, `{"hooks":{"thread.created":[{"matcher":"[a-z]","hooks":[{"command":"echo hi"}]}]}}`)
	sBad := &Server{herdrRT: &herdr.Runtime{}, nodeEnv: testHomeEnv(homeBad)}
	if got := sBad.bootNeedMore(ctx, db, now); !strings.HasPrefix(got, "hooks.json thread.created (") {
		t.Fatalf("unplannable matcher: got %q", got)
	}
}

func TestHooksHasAnyForTurnAndActivateHooks(t *testing.T) {
	home := t.TempDir()
	s := &Server{nodeEnv: testHomeEnv(home)}
	if s.hooksHasAny("thread.activated") {
		t.Fatal("missing hooks.json should not match")
	}
	writeTestHooksJSON(t, home, `{"hooks":{"thread.activated":[{"hooks":[{"command":"echo act"}]}],"tool.willExecute":[{"hooks":[{"command":"echo tool"}]}]}}`)
	if !s.hooksHasAny("thread.activated") {
		t.Fatal("expected thread.activated to match")
	}
	if !s.hooksHasAny(toolHookNames...) {
		t.Fatal("expected toolHookNames to match")
	}
	if !s.hooksHasAny(turnHookNames...) {
		t.Fatal("expected turnHookNames to match")
	}
	if s.hooksHasAny("chat.message.didReceive") {
		t.Fatal("unexpected match for chat.message.didReceive")
	}
}
