package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// mpReq is a request the fake server saw.
type mpReq struct {
	method, path string
	body         map[string]any
}

// mpServer is a server for Turn into project: make-project answers with
// status (200 lists the workspace as a project), GET /api/workspaces/:id
// is the hidden session workspace, and every request is recorded.
type mpServer struct {
	mu     sync.Mutex
	reqs   []mpReq
	status int
	listed bool
}

func (m *mpServer) seen(method, path string) []mpReq {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []mpReq
	for _, r := range m.reqs {
		if r.method == method && r.path == path {
			out = append(out, r)
		}
	}
	return out
}

func mpStart(t *testing.T, a *App, status int) *mpServer {
	t.Helper()
	m := &mpServer{status: status}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		m.mu.Lock()
		m.reqs = append(m.reqs, mpReq{r.Method, r.URL.Path, body})
		status, listed := m.status, m.listed
		m.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/make-project"):
			switch status {
			case 200:
				m.mu.Lock()
				m.listed = true
				m.mu.Unlock()
				name, _ := body["name"].(string)
				_, _ = w.Write([]byte(`{"workspace":{"id":"sess","name":"` + name + `","showInList":true},"moved":3,"left":[]}`))
			case 404:
				w.WriteHeader(404)
				_, _ = w.Write([]byte("Cannot POST " + r.URL.Path))
			default:
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":"This chat already has a project.","code":"not_chat_folder"}`))
			}
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces":
			list := []api.Workspace{{ID: "p", Name: "Proj", ShowInList: true}}
			if listed {
				list = append(list, api.Workspace{ID: "sess", Name: "Hello", ShowInList: true})
			}
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces/sess":
			_, _ = w.Write([]byte(`{"id":"sess","name":"pixel-garden","path":"/Users/x/Documents/Astra/2026-12-02/pixel-garden","isSession":true,"isTemporary":false,"showInList":false}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/workspaces/sess":
			m.mu.Lock()
			m.listed = true
			m.mu.Unlock()
			_, _ = w.Write([]byte(`{"id":"sess"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	a.client = api.NewClient(srv.URL)
	return m
}

// mpApp is a live app whose thread t1 ("Hello") is in Uncategorized, in its
// own hidden session workspace "sess"; UI updates queue on a pump.
func mpApp(t *testing.T) (*App, chan func()) {
	t.Helper()
	a, _ := liveApp()
	ch := make(chan func(), 256)
	a.post = func(fn func()) { ch <- fn }
	sess := "sess"
	a.threads[0].WorkspaceID = &sess
	a.sb.workspaces = []api.Workspace{{ID: "p", Name: "Proj", ShowInList: true}}
	return a, ch
}

func mpUntil(t *testing.T, ch chan func(), what string, cond func() bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for !cond() {
		select {
		case fn := <-ch:
			fn()
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// TestUx41TurnSessionWorkspace: Turn into project on a new chat, whose
// folder is a hidden per-chat session workspace (isSession, not
// isTemporary), makes that workspace a project (Discord: jym — the old
// check turned it away as "already has a project").
func TestUx41TurnSessionWorkspace(t *testing.T) {
	a, ch := mpApp(t)
	m := mpStart(t, a, 200)
	th := a.threadByID("t1")
	if !a.ux41Offer(th) {
		t.Fatal("Turn into project not offered for a chat in its session folder")
	}
	keepInPlace(t)
	a.ux41Turn(th)
	mpUntil(t, ch, "the project listed", func() bool { return a.sbWorkspace("sess") != nil })
	got := m.seen(http.MethodPost, "/api/workspaces/sess/make-project")
	if len(got) != 1 || got[0].body["name"] != "Hello" || got[0].body["path"] != nil {
		t.Fatalf("make-project %+v", got)
	}
	if a.ux41Offer(a.threadByID("t1")) {
		t.Fatal("still offered once it is a project")
	}
}

// TestUx41TurnOlderServer: a server without make-project gets the generic
// update, the session flag cleared with the others.
func TestUx41TurnOlderServer(t *testing.T) {
	a, ch := mpApp(t)
	m := mpStart(t, a, 404)
	keepInPlace(t)
	a.ux41Turn(a.threadByID("t1"))
	mpUntil(t, ch, "the project listed", func() bool { return a.sbWorkspace("sess") != nil })
	puts := m.seen(http.MethodPut, "/api/workspaces/sess")
	if len(puts) != 1 {
		t.Fatalf("PUTs %+v", puts)
	}
	b := puts[0].body
	if b["isSession"] != false || b["isTemporary"] != false || b["showInList"] != true || b["name"] != "Hello" {
		t.Fatalf("PUT body %v", b)
	}
}

// pickAt stubs Turn into project's folder picker with choose(from).
func pickAt(t *testing.T, choose func(from string) string) *string {
	t.Helper()
	prev := ux41Pick
	t.Cleanup(func() { ux41Pick = prev })
	var opened string
	ux41Pick = func(a *App, from string, done func(string), cancel func()) {
		opened = from
		if p := choose(from); p != "" {
			done(p)
		} else {
			cancel()
		}
	}
	return &opened
}

// keepInPlace picks the folder the picker opens on.
func keepInPlace(t *testing.T) { pickAt(t, func(from string) string { return from }) }

// TestUx41TurnPicksFolder: Turn into project asks where the project lives,
// opening on the chat's own folder; another folder moves the files there
// (Discord: Lifesign), and Cancel changes nothing.
func TestUx41TurnPicksFolder(t *testing.T) {
	a, ch := mpApp(t)
	m := mpStart(t, a, 200)
	opened := pickAt(t, func(string) string { return "/work/Kiln" })
	a.ux41Turn(a.threadByID("t1"))
	mpUntil(t, ch, "the project listed", func() bool { return a.sbWorkspace("sess") != nil && !ux41Busy["sess"] })
	if *opened != "/Users/x/Documents/Astra/2026-12-02/pixel-garden" {
		t.Fatalf("picker opened on %q", *opened)
	}
	got := m.seen(http.MethodPost, "/api/workspaces/sess/make-project")
	if len(got) != 1 || got[0].body["path"] != "/work/Kiln" || got[0].body["name"] != "Kiln" {
		t.Fatalf("make-project %+v", got)
	}

	b, ch2 := mpApp(t)
	m2 := mpStart(t, b, 200)
	pickAt(t, func(string) string { return "" })
	b.ux41Turn(b.threadByID("t1"))
	mpUntil(t, ch2, "busy cleared", func() bool { return !ux41Busy["sess"] })
	if got := m2.seen(http.MethodPost, "/api/workspaces/sess/make-project"); len(got) != 0 {
		t.Fatalf("cancelled, yet make-project %+v", got)
	}
}

func TestUx41MakeAlreadyProject(t *testing.T) {
	a, _ := mpApp(t)
	mpStart(t, a, 409)
	_, err := ux41Make(context.Background(), a.client, "sess", "Hello", "")
	if err == nil || err.Error() != "This chat already has a project." {
		t.Fatalf("err %v", err)
	}
}

// TestMoveToNewProjectAdoptsOwnFolder: New project… for a chat in its own
// folder makes that folder the project at the folder picked, its files
// moved there by the server (Discord: Lifesign — they stayed in the day
// folder); no thread is refiled.
func TestMoveToNewProjectAdoptsOwnFolder(t *testing.T) {
	a, ch := mpApp(t)
	m := mpStart(t, a, 200)
	if own := a.mvOwnFolder([]string{"t1"}); own != "sess" {
		t.Fatalf("own folder %q", own)
	}
	if !a.mvAdopt("sess", "/work/Kiln") {
		t.Fatal("not adopted")
	}
	mpUntil(t, ch, "the project listed", func() bool { return a.sbWorkspace("sess") != nil })
	got := m.seen(http.MethodPost, "/api/workspaces/sess/make-project")
	if len(got) != 1 || got[0].body["path"] != "/work/Kiln" || got[0].body["name"] != "Kiln" {
		t.Fatalf("make-project %+v", got)
	}
	for _, r := range m.reqs {
		if strings.HasPrefix(r.path, "/api/threads/") {
			t.Fatalf("a thread was refiled: %+v", r)
		}
	}
}

// TestMoveToNewProjectFallsBack: a folder that is a project already (409)
// or an older server leaves New project… to create-and-move; a chat that
// shares its folder, or one in a listed project, is not adopted.
func TestMoveToNewProjectFallsBack(t *testing.T) {
	a, _ := mpApp(t)
	mpStart(t, a, 409)
	if a.mvAdopt("sess", "/work/Kiln") {
		t.Fatal("adopted on a 409")
	}
	sess := "sess"
	a.threads = append(a.threads, api.Thread{ID: "t2", Title: "Fork", WorkspaceID: &sess})
	if own := a.mvOwnFolder([]string{"t1"}); own != "" {
		t.Fatalf("a shared folder adopted: %q", own)
	}
	if own := a.mvOwnFolder([]string{"t1", "t2"}); own != "" {
		t.Fatalf("a selection adopted: %q", own)
	}
	p := "p"
	a.threads = a.threads[:1]
	a.threads[0].WorkspaceID = &p
	if own := a.mvOwnFolder([]string{"t1"}); own != "" {
		t.Fatalf("a project adopted: %q", own)
	}
}
