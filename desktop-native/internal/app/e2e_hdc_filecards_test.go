//go:build e2e

package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// TestE2EHdcFileCards: a reply that hands over a file shows it as a card
// under the reply.
func TestE2EHdcFileCards(t *testing.T) {
	dir := t.TempDir()
	pdf := filepath.Join(dir, "sponsor-deck", "Magpie 赞助合作方案 2026（11 月版）.pdf")
	os.MkdirAll(filepath.Dir(pdf), 0o755)
	os.WriteFile(pdf, []byte("%PDF-1.4"), 0o644)
	hdcE2EFixture = func(fx *hdcFixture) {
		ts := time.Now().UTC().Format(time.RFC3339)
		items := []any{
			map[string]any{"id": "u1", "kind": "user", "text": "把你更新后的PDF发过来。", "time": ts},
			map[string]any{"id": "a1", "kind": "assistant", "time": ts,
				"text": "更新后的 PDF 已经导出，并在 Finder 里选中了：\n\n`" + pdf + "`\n\n以后发给赞助方就用这一份。"},
		}
		var chat map[string]any
		json.Unmarshal(fx.Chats["p2"], &chat)
		chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
		fx.Chats["p2"], _ = json.Marshal(chat)
	}
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	e.until(t, "the reply", func() bool { return tt.HasText("以后发给赞助方就用这一份。") })
	e.until(t, "the file card", func() bool { return tt.HasText("Document · PDF") })
	shot(t, tt, "hdc-filecard")
}

// TestE2EHdcSentFile: a file the agent sent with `astra-app send file` shows as
// a card under its steps, and the reply naming it adds no second one.
func TestE2EHdcSentFile(t *testing.T) {
	dir := t.TempDir()
	pdf := filepath.Join(dir, "Magpie 赞助合作方案 2026（11 月版）.pdf")
	os.WriteFile(pdf, []byte("%PDF-1.4"), 0o644)
	hdcE2EFixture = func(fx *hdcFixture) {
		ts := time.Now().UTC().Format(time.RFC3339)
		items := []any{
			map[string]any{"id": "u1", "kind": "user", "text": "把你更新后的PDF发过来。", "time": ts},
			map[string]any{"id": "t1", "kind": "tool", "time": ts, "tool": map[string]any{
				"id": "t1", "name": "Bash", "summary": "astra-app send file", "done": true,
				"result": "✅ Sent it", "input": map[string]any{"command": `astra-app send file "` + pdf + `" "更新后的版本"`}}},
			map[string]any{"id": "a1", "kind": "assistant", "time": ts, "text": "发过去了：`" + pdf + "`"},
		}
		var chat map[string]any
		json.Unmarshal(fx.Chats["p2"], &chat)
		chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
		fx.Chats["p2"], _ = json.Marshal(chat)
	}
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	e.until(t, "the reply", func() bool { return tt.HasText("发过去了：") })
	e.until(t, "the file card", func() bool { return tt.HasText("Document · PDF") })
	if n := len(tt.FindAll("Document · PDF")); n != 1 {
		t.Fatalf("%d cards, want 1", n)
	}
	shot(t, tt, "hdc-sentfile")
}

// TestE2EHdcSentWidget: a page the agent sent with `astra-app send widget` is
// drawn in the chat under its steps, titled, as a widgetRenderer call is
// in Alma's own chat, not shown as a file card.
func TestE2EHdcSentWidget(t *testing.T) {
	dir := t.TempDir()
	page := filepath.Join(dir, "downloads.html")
	os.WriteFile(page, []byte(`<style>.n{font:600 28px var(--font-sans);color:var(--foreground)}</style><div class="n" id="n">0</div><button onclick="n.textContent=+n.textContent+1">Add one</button>`), 0o644)
	hdcE2EFixture = func(fx *hdcFixture) {
		ts := time.Now().UTC().Format(time.RFC3339)
		items := []any{
			map[string]any{"id": "u1", "kind": "user", "text": "画个计数器给我看看。", "time": ts},
			map[string]any{"id": "t1", "kind": "tool", "time": ts, "tool": map[string]any{
				"id": "t1", "name": "Bash", "summary": "astra-app send widget", "done": true,
				"result": "✅ Sent it", "input": map[string]any{"command": `astra-app send widget "` + page + `" "Counter"`}}},
			map[string]any{"id": "a1", "kind": "assistant", "time": ts, "text": "计数器在上面，点按钮加一。"},
		}
		var chat map[string]any
		json.Unmarshal(fx.Chats["p2"], &chat)
		chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
		fx.Chats["p2"], _ = json.Marshal(chat)
	}
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	e.until(t, "the reply", func() bool { return tt.HasText("计数器在上面，点按钮加一。") })
	e.until(t, "the widget's title", func() bool { return tt.HasText("Counter") })
	if tt.HasText("downloads.html") {
		t.Fatal("the widget shows as a file card")
	}
	var w *bpgWidget
	for k, x := range e.a.bpg().widgets {
		if strings.HasPrefix(k, "hdc-widget:") {
			w = x
		}
	}
	if w == nil || !strings.HasPrefix(w.thread, "hdc:") || w.prompt == nil || !strings.Contains(w.html, "Add one") {
		t.Fatalf("the widget: %+v", w)
	}
	shot(t, tt, "hdc-sentwidget")
}

// hdcE2EWidgetCalls are `astra-app send widget` calls for each path, titled.
func hdcE2EWidgetCalls(fx *hdcFixture, reply string, pages [][2]string) {
	ts := time.Now().UTC().Format(time.RFC3339)
	items := []any{map[string]any{"id": "u1", "kind": "user", "text": "做几个页面给我看看。", "time": ts}}
	for i, pg := range pages {
		id := "t" + string(rune('1'+i))
		items = append(items, map[string]any{"id": id, "kind": "tool", "time": ts, "tool": map[string]any{
			"id": id, "name": "Bash", "summary": "astra-app send widget", "done": true,
			"result": "✅ Sent " + pg[0] + " to the user: their Alma chat draws it as a live widget.",
			"input":  map[string]any{"command": `astra-app send widget "` + pg[0] + `" "` + pg[1] + `"`}}})
	}
	items = append(items, map[string]any{"id": "a1", "kind": "assistant", "time": ts, "text": reply})
	var chat map[string]any
	json.Unmarshal(fx.Chats["p2"], &chat)
	chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
	fx.Chats["p2"], _ = json.Marshal(chat)
}

// TestE2EHdcSentWidgetRemote: a page an agent on another computer sent
// comes from that computer's server and is drawn here; one deleted there,
// or over 1 MB, leaves a quiet note in its place, never nothing (email: a
// MacBook driving a Mac mini's herdr saw no widget, placeholder or error).
func TestE2EHdcSentWidgetRemote(t *testing.T) {
	hdcWidgetFilesMu.Lock()
	hdcWidgetFiles = map[string]*hdcWidgetFile{}
	hdcWidgetFilesMu.Unlock()
	const dir = "/Users/mini-user/pages/"
	demo, gone, big := dir+"demo.html", dir+"gone.html", dir+"big.html"
	for _, p := range []string{demo, gone, big} {
		if _, err := os.Stat(p); err == nil {
			t.Skipf("%s is on this computer", p)
		}
	}
	var asked atomic.Int32
	hdcE2EMux = func(m *http.ServeMux) {
		m.HandleFunc("/api/herdr/sent", func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			asked.Add(1)
			switch {
			case q.Get("pane") != "p2":
				http.Error(w, `{"error":"not a file this pane's agent sent"}`, 404)
			case q.Get("path") == demo:
				w.Write([]byte(`<style>.n{font:600 28px var(--font-sans);color:var(--foreground)}</style><div class="n">Demo from the mini</div>`))
			case q.Get("path") == big:
				w.Write([]byte(strings.Repeat("x", 3<<19)))
			default:
				http.Error(w, `{"error":"not found"}`, 404)
			}
		})
	}
	hdcE2ESel = func(s *hdcSel) {
		s.HostID, s.HostName, s.Remote = "mini", "Mac mini", true
		s.Backend = herdr.NewChatBackend("mini", s.Backend.Base)
	}
	hdcE2EFixture = func(fx *hdcFixture) {
		hdcE2EWidgetCalls(fx, "三个页面都发了。", [][2]string{{demo, "Demo"}, {gone, "Gone"}, {big, "Big"}})
	}
	t.Cleanup(func() { hdcE2EFixture, hdcE2EMux, hdcE2ESel = nil, nil, nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	e.until(t, "the reply", func() bool { return tt.HasText("三个页面都发了。") })
	e.until(t, "the remote page", func() bool {
		for k, w := range e.a.bpg().widgets {
			if strings.HasPrefix(k, "hdc-widget:mini:p2:") && strings.Contains(w.html, "Demo from the mini") {
				return true
			}
		}
		return false
	})
	e.until(t, "the deleted page's note", func() bool { return tt.HasText("gone.html is no longer on Mac mini") })
	e.until(t, "the big page's note", func() bool { return tt.HasText("big.html is over 1 MB, too big to show here") })
	for _, s := range []string{"Demo", "Gone", "Big"} {
		if !tt.HasText(s) {
			t.Errorf("no title %q", s)
		}
	}
	if n := asked.Load(); n < 3 {
		t.Fatalf("asked the other computer %d times, want one per page", n)
	}
	shot(t, tt, "hdc-sentwidget-remote")
}

// TestE2EHdcSentWidgetLocalNotes: this computer's page, deleted or over
// 1 MB, leaves the same note.
func TestE2EHdcSentWidgetLocalNotes(t *testing.T) {
	hdcWidgetFilesMu.Lock()
	hdcWidgetFiles = map[string]*hdcWidgetFile{}
	hdcWidgetFilesMu.Unlock()
	dir := t.TempDir()
	gone, big := filepath.Join(dir, "gone.html"), filepath.Join(dir, "big.html")
	os.WriteFile(big, make([]byte, hdcWidgetLimit+1), 0o644)
	hdcE2EFixture = func(fx *hdcFixture) {
		hdcE2EWidgetCalls(fx, "两个页面都发了。", [][2]string{{gone, "Gone"}, {big, "Big"}})
	}
	t.Cleanup(func() { hdcE2EFixture = nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	e.cur = "p2"
	tt.Frame()
	e.until(t, "the reply", func() bool { return tt.HasText("两个页面都发了。") })
	e.until(t, "the deleted page's note", func() bool { return tt.HasText("gone.html is no longer on this computer") })
	e.until(t, "the big page's note", func() bool { return tt.HasText("big.html is over 1 MB, too big to show here") })
	for k := range e.a.bpg().widgets {
		if strings.HasPrefix(k, "hdc-widget:") {
			t.Fatalf("a widget drawn for %s", k)
		}
	}
	shot(t, tt, "hdc-sentwidget-local-notes")
}
