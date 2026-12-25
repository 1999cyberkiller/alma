//go:build e2e

package app

// A board card and its chat, both ways: the card's chat icon opens the
// chat; the chat shows the card's task with Alma's board context folded
// under it, and its title's board crumb opens the board again.

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

const bdLinkCtx = "[Board context] Added by Alma; the person sees only the task above.\n" +
	"- Board: Alma 0.5 (b_1) · this card: c_2, In progress\n" +
	"- Also In progress: “Raise the upload limit to 50 MB”; To do: “Write the 0.5 release notes”\n" +
	"- When you're done: astra-app board move c_2 review · more work: astra-app board add \"<title>\" · this card: astra-app board card c_2"

func bdLinkFake(t *testing.T, fb *bdFake) string {
	t.Helper()
	js := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	idleWS := func(w http.ResponseWriter, r *http.Request, msgs ...map[string]any) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		for _, m := range msgs {
			b, _ := json.Marshal(m)
			if c.Write(ctx, websocket.MessageText, b) != nil {
				return
			}
		}
		for {
			if _, _, err := c.Read(ctx); err != nil {
				return
			}
		}
	}
	snapshot := hdsFixture("done")
	for _, p := range snapshot["panes"].([]any) {
		p.(map[string]any)["agent_session"].(map[string]any)["kind"] = "id"
	}
	now := time.Now().UTC()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			js(w, map[string]any{"online": true})
		case strings.HasSuffix(r.URL.Path, "/mutes"):
			js(w, map[string]any{"workspaces": []any{}, "tabs": []any{}})
		case strings.HasSuffix(r.URL.Path, "/commands"):
			js(w, map[string]any{"commands": []any{}})
		case strings.HasSuffix(r.URL.Path, "/chat"):
			id := r.URL.Query().Get("pane")
			text := "Can you refactor the hosts list?"
			if id == "p3" {
				text = "Refactor the hosts list\n\nSort by last seen; pinned hosts stay on top." + bdContextMarker + bdLinkCtx[len("[Board context]"):]
			}
			items := []any{
				map[string]any{"id": "u-" + id, "kind": "user", "text": text, "images": []any{}, "queued": false,
					"time": now.Add(-3 * time.Minute).Format(time.RFC3339Nano)},
				map[string]any{"id": "a-" + id, "kind": "assistant", "text": "Done: the hosts list now sorts by last seen (" + id + ").", "images": []any{}, "queued": false,
					"time": now.Add(-2 * time.Minute).Format(time.RFC3339Nano)},
			}
			js(w, map[string]any{"page": map[string]any{"start": 0, "end": len(items), "items": items}})
		case strings.HasSuffix(r.URL.Path, "/rpc"):
			js(w, map[string]any{"result": map[string]any{}})
		default:
			js(w, map[string]any{})
		}
	})
	mux.HandleFunc("/ws/herdr", func(w http.ResponseWriter, r *http.Request) {
		idleWS(w, r, map[string]any{"type": "herdr", "online": true}, map[string]any{"type": "snapshot", "snapshot": snapshot})
	})
	mux.HandleFunc("/ws/herdr/chat", func(w http.ResponseWriter, r *http.Request) { idleWS(w, r) })
	mux.HandleFunc("/ws/herdr/screen", func(w http.ResponseWriter, r *http.Request) { idleWS(w, r) })
	byPane := func(w http.ResponseWriter, r *http.Request) {
		pane := strings.TrimPrefix(r.URL.Path, "/api/boards/by-pane/")
		fb.mu.Lock()
		defer fb.mu.Unlock()
		for _, c := range fb.cards {
			if c.Chat != nil && c.Chat.PaneID == pane {
				js(w, map[string]any{"card": c, "board": fb.board(c.BoardID)})
				return
			}
		}
		js(w, map[string]any{"card": nil, "board": nil})
	}
	mux.HandleFunc("/api/boards", fb.serve)
	mux.HandleFunc("/api/boards/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/boards/by-pane/") {
			byPane(w, r)
			return
		}
		fb.serve(w, r)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "http://" + ln.Addr().String()
}

func TestE2EBdChatLink(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	if err := api.NewClient(base).UpdateSettings(context.Background(), map[string]any{
		"onboarding": map[string]any{"dismissed": true, "permissionsDismissed": true},
	}); err != nil {
		t.Fatal(err)
	}
	fb := &bdFake{}
	b := &bdBoard{ID: "b_1", Name: "Alma 0.5"}
	fb.boards = append(fb.boards, b)
	fb.cards = append(fb.cards,
		&bdCard{ID: "c_2", BoardID: "b_1", Title: "Refactor the hosts list", Column: "doing",
			Chat: &bdChat{PaneID: "p3", WorkspaceID: "w1", Workspace: "alma", Agent: "claude", Status: "working", Title: "Refactor the hosts list"}},
		&bdCard{ID: "c_3", BoardID: "b_1", Title: "Write the 0.5 release notes", Column: "todo"},
		&bdCard{ID: "c_4", BoardID: "b_1", Title: "Bump Electron to 30", Column: "done",
			Chat: &bdChat{PaneID: "p5", Workspace: "alma", Agent: "claude", Status: "gone"}},
	)
	fake := bdLinkFake(t, fb)

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	a.hds.foldedRead, a.hds.byWorkspace = true, true
	tt := ui.NewTester(a.View, 1280, 820)
	tt.SetScale(2)
	a.hdsConnect(fake)
	a.Connect(base)
	t.Cleanup(a.Close)
	e := &artE2E{a: a, tt: tt, p: p, base: base}
	e.settle(t, "connect", func() bool { return a.connected && a.threadsReady && a.hds.reg != nil })
	e.wait(t, "herdr live", func() bool {
		sel := a.hdsSelected()
		return sel.Store != nil && sel.State.Live && len(sel.State.Snapshot.Panes) == 5
	})
	away := func() { tt.Move(1270, 810) }
	click := func(s string) {
		t.Helper()
		if err := tt.Click(s); err != nil {
			t.Fatalf("%v; texts: %s", err, strings.Join(tt.Texts(), " | "))
		}
		e.idle(350 * time.Millisecond)
	}

	click("Herdr")
	e.wait(t, "boards probed", func() bool { return a.bdSt().probed && a.bdSt().avail })
	e.idle(300 * time.Millisecond)
	click("Boards")
	e.wait(t, "board", func() bool { return a.bdSt().cardsFor == "b_1" && len(a.bdSt().cards) == 3 })
	away()
	e.idle(500 * time.Millisecond)
	shot(t, tt, "bdlink-1-board")
	// Only the card whose chat is open has the icon: "Chat closed" has none.
	if n := len(tt.FindAll("Open chat")); n != 1 {
		t.Fatalf("%d Open chat buttons on the board, want 1", n)
	}

	// The card's chat icon opens its chat, not the details.
	click("Open chat")
	e.wait(t, "p3's chat", func() bool {
		return a.cvRoute() == herdr.PaneRoute(herdr.LocalHostID, "p3") && tt.HasText("sorts by last seen (p3)")
	})
	if a.bdSt().detail != "" {
		t.Fatal("the card's details opened too")
	}
	e.wait(t, "the board crumb", func() bool { return tt.HasText("Alma 0.5") })
	away()
	e.idle(800 * time.Millisecond)
	shot(t, tt, "bdlink-2-chat")
	if !tt.HasText("Sort by last seen; pinned hosts stay on top.") {
		t.Fatal("the card's task is not shown")
	}
	for _, s := range tt.Texts() {
		if strings.Contains(strings.ReplaceAll(s, "alma ", "astra-app "), "astra-app board") || strings.Contains(s, "[Board context]") {
			t.Fatalf("the board context shows folded: %q", s)
		}
	}

	// It unfolds under the message.
	click("Board context")
	away()
	e.idle(500 * time.Millisecond)
	if !tt.HasText("astra-app board move c_2 review") {
		t.Fatalf("the board context did not unfold; texts: %s", strings.Join(tt.Texts(), " | "))
	}
	shot(t, tt, "bdlink-3-context")
	tt.SetDark(true)
	a.themeSetting = "dark"
	e.idle(600 * time.Millisecond)
	shot(t, tt, "bdlink-3-context-dark")
	tt.SetDark(false)
	a.themeSetting = "light"
	e.idle(300 * time.Millisecond)

	// The crumb opens the board, that board selected.
	click("Open board Alma 0.5")
	e.wait(t, "back on the board", func() bool { return a.cvRoute() == bdRoute && a.bdSt().boardID == "b_1" && a.bdSt().cardsFor == "b_1" })
	away()
	e.idle(500 * time.Millisecond)
	shot(t, tt, "bdlink-4-back")
	if !tt.HasText("Refactor the hosts list") {
		t.Fatal("the board's cards are not shown")
	}
}
