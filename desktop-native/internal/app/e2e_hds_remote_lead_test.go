//go:build e2e

package app

// bot@telestargate: a Mac viewing a Mac mini listed a lead the Mac mini
// started (`astra-app lead spawn` in one of its own herdr chats) and every
// thread it spawned as rows side by side; on the Mac mini they sit under
// the lead. The Mac mini's leads are only in its own leads.json, so the
// viewer asks it (GET /api/lead/all through the tunnel's whole-API
// prefix) and nests them, even when its herdr has no parent_pane_id.

import (
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const hdsRemoteLeadHost = "0123456789abcdef"

type hdsRemoteLeadFake struct{ base string }

func (f *hdsRemoteLeadFake) Info() (string, bool, []herdr.RemoteHost, error) {
	return "tok", true, []herdr.RemoteHost{{ID: hdsRemoteLeadHost, Label: "Mac mini"}}, nil
}
func (f *hdsRemoteLeadFake) Status(string) (herdr.TunnelStatus, error) {
	return herdr.TunnelStatus{State: "connected", Route: "relay"}, nil
}
func (f *hdsRemoteLeadFake) Connect(string) error   { return nil }
func (f *hdsRemoteLeadFake) Reconnect(string) error { return nil }
func (f *hdsRemoteLeadFake) Base() string           { return f.base }

func hdsRemoteLeadFixture() map[string]any {
	pane := func(id, tab, status, title string) map[string]any {
		return map[string]any{"pane_id": id, "tab_id": tab, "workspace_id": "w1", "cwd": "/Users/mini/code/site", "agent": "codex",
			"agent_status": status, "terminal_title_stripped": title, "turn_title": "",
			"agent_session": map[string]any{"agent": "codex", "kind": "session", "value": "s-" + id}}
	}
	tab := func(id string, n int) map[string]any {
		return map[string]any{"tab_id": id, "workspace_id": "w1", "number": n, "label": ""}
	}
	return map[string]any{
		"version":    "1",
		"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "site", "tab_count": 5}},
		"tabs":       []any{tab("t1", 1), tab("t2", 2), tab("t3", 3), tab("t4", 4), tab("t5", 5)},
		"panes": []any{
			pane("hc:p1", "t1", "working", "Lead the launch"),
			pane("hc:p2", "t2", "working", "Write the landing page"),
			pane("hc:p3", "t3", "working", "Fix the checkout"),
			pane("hc:p4", "t4", "working", "Draft the changelog"),
			pane("hc:p5", "t5", "idle", "Unrelated chat"),
		},
	}
}

// hdsRemoteLeadServer is the tunnel's loopback proxy: the Mac mini's herdr
// under the herdr prefix, its whole Alma API under the chat prefix.
func hdsRemoteLeadServer(t *testing.T, leadAsks *atomic.Int32) string {
	t.Helper()
	js := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	hp := herdr.RemotePrefix + "tok/" + hdsRemoteLeadHost
	cp := herdr.ChatPrefix + "tok/" + hdsRemoteLeadHost
	mux := http.NewServeMux()
	mux.HandleFunc(hp+"/api/herdr/", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			js(w, map[string]any{"online": true})
		case strings.HasSuffix(r.URL.Path, "/swarms"):
			js(w, map[string]any{"swarms": []any{}})
		case strings.HasSuffix(r.URL.Path, "/mutes"):
			js(w, map[string]any{"workspaces": []any{}, "tabs": []any{}})
		default:
			js(w, map[string]any{})
		}
	})
	mux.HandleFunc(hp+"/api/lead/all", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not a herdr route", http.StatusForbidden) // as the real proxy refuses it
	})
	mux.HandleFunc(cp+"/api/lead/all", func(w http.ResponseWriter, r *http.Request) {
		leadAsks.Add(1)
		js(w, map[string]any{"leads": []any{map[string]any{
			"ref": "herdr:hc:p1", "active": true,
			"children": []any{"herdr:hc:p2", "herdr:hc:p3", "herdr:hc:p4"},
		}}})
	})
	mux.HandleFunc(hp+"/ws/herdr", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		ctx := r.Context()
		for _, v := range []any{map[string]any{"type": "herdr", "online": true}, map[string]any{"type": "snapshot", "snapshot": hdsRemoteLeadFixture()}} {
			b, _ := json.Marshal(v)
			_ = c.Write(ctx, websocket.MessageText, b)
		}
		for {
			if _, _, err := c.Read(ctx); err != nil {
				return
			}
		}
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

func TestE2EHdsRemoteLeadNests(t *testing.T) {
	var asks atomic.Int32
	base := hdsRemoteLeadServer(t, &asks)
	oldBase := bdRemoteBase
	bdRemoteBase = func(host string) string { return base + herdr.ChatPrefix + "tok/" + host }
	t.Cleanup(func() { bdRemoteBase = oldBase })

	a, p, tt := hdtE2E(t, 280, 520, func(a *App, c *ui.Context, pal *theme.Palette) {
		if a.hds.reg == nil {
			return
		}
		sel := a.hdsSelected()
		ui.Column(c).Width(280).FillHeight().Background(pal.Sidebar).Children(func() {
			a.hdsHeader(c, pal, sel)
			a.hdsNav(c, pal, sel)
		})
	})
	a.post = func(fn func()) { p.post(func() { fn(); tt.Frame() }) }
	a.update(func() {
		reg := herdr.NewRegistry(base, &hdsRemoteLeadFake{base: base}, nil)
		reg.Refresh()
		reg.Select(hdsRemoteLeadHost)
		a.hds.reg = reg
		a.hds.watched = map[string]bool{}
	})
	for end := time.Now().Add(15 * time.Second); ; {
		hdtSettle(p, tt, 100*time.Millisecond)
		if a.hds.reg != nil {
			sel := a.hdsSelected()
			if h := a.hds.leadHosts[hostIDOf(sel)]; sel.State.Live && sel.State.Snapshot.FindPane("hc:p4") != nil && h != nil && len(h.all) > 0 {
				break
			}
		}
		if time.Now().After(end) {
			t.Fatalf("no snapshot or leads from the Mac mini (asked %d times): %q", asks.Load(), tt.Texts())
		}
	}
	hdtSettle(p, tt, 1200*time.Millisecond)
	tt.Move(270, 510)
	hdtSettle(p, tt, 300*time.Millisecond)

	count := func(s string) int {
		n := 0
		for _, x := range tt.Texts() {
			if x == s {
				n++
			}
		}
		return n
	}
	kids := []string{"Write the landing page", "Fix the checkout", "Draft the changelog"}
	nested := func() bool {
		lead, ok := tt.Find("Lead the launch")
		if !ok {
			t.Fatalf("no lead row: %q", tt.Texts())
		}
		once := count("Unrelated chat")
		for _, kid := range kids {
			r, ok := tt.Find(kid)
			if !ok || count(kid) != once {
				t.Fatalf("%q listed %d times, a row %d: %q", kid, count(kid), once, tt.Texts())
			}
			if r.Y <= lead.Y || r.X < lead.X+hdsKidIndent-1 {
				return false
			}
		}
		return true
	}
	if !nested() {
		t.Fatalf("the Mac mini's lead threads are not under its row: %q", tt.Texts())
	}
	shot(t, tt, "hds-remote-lead-nested")

	// Without the Mac mini's leads (what 0.4.2950 had): rows side by side.
	a.hds.leadHosts[hdsRemoteLeadHost].all = nil
	a.hds.leadHosts[hdsRemoteLeadHost].off = true
	a.hds.convs = hdsConvMemo{}
	tt.Frame()
	hdtSettle(p, tt, 400*time.Millisecond)
	if nested() {
		t.Fatal("still nested without the Mac mini's leads: the fixture proves nothing")
	}
	shot(t, tt, "hds-remote-lead-flat-before")
}
