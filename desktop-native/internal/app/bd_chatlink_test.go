package app

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// A card's message shows its task; what Alma added after the marker folds
// away. A message without the marker is left as it is.
func TestBdSplitContext(t *testing.T) {
	ctxBlock := "[Board context] Added by Alma; the person sees only the task above.\n- Board: Alma 0.5 (b_1)\n- Card: c_2 “Fix login timeout”, In progress\n- Commands: astra-app board card c_2 · astra-app board move c_2 review"
	cases := []struct {
		name, in, task, ctx string
	}{
		{"first message", "Fix login timeout\n\nIt drops after 10s." + "\n\n---\n" + ctxBlock, "Fix login timeout\n\nIt drops after 10s.", ctxBlock},
		{"send-back note", "Also cover the SSO path.\n\n---\n[Board context] Card c_2 is back In progress: the person sent it back with the note above.", "Also cover the SSO path.", "[Board context] Card c_2 is back In progress: the person sent it back with the note above."},
		{"CRLF", "Title\r\n\r\n---\r\n[Board context] x", "Title", "[Board context] x"},
		{"context only", "---\n[Board context] x", "", "[Board context] x"},
		{"no marker", "Just a message\n\n---\nwith a rule", "Just a message\n\n---\nwith a rule", ""},
		{"marker words, no rule", "What is [Board context]?", "What is [Board context]?", ""},
	}
	for _, tc := range cases {
		task, ctx := bdSplitContext(tc.in)
		if task != tc.task || ctx != tc.ctx {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", tc.name, task, ctx, tc.task, tc.ctx)
		}
	}
	// What the bubble copies and find searches is the task, without
	// pasted-content tags either.
	if got := hdcUserText("Ship it\n\n---\n[Board context] y"); got != "Ship it" {
		t.Errorf("hdcUserText = %q", got)
	}
}

func TestBdByPaneDecode(t *testing.T) {
	got, ok := bdByPaneDecode([]byte(`{"card":null,"board":null}`))
	if !ok || got.Card != nil || got.Board != nil {
		t.Fatalf("no card: %+v ok=%v", got, ok)
	}
	got, ok = bdByPaneDecode([]byte(`{"card":{"id":"c_2","boardId":"b_1","title":"Fix login timeout","column":"doing",
		"chat":{"paneId":"w1:p2","status":"working"},"history":[{"at":"2026-11-25T08:00:00.000Z","column":"doing"}]},
		"board":{"id":"b_1","name":"Alma 0.5","counts":{"todo":1,"doing":1,"review":0,"done":0,"needsYou":0}}}`))
	if !ok || got.Card == nil || got.Board == nil || got.Card.ID != "c_2" || got.Board.Name != "Alma 0.5" || got.Card.Chat.PaneID != "w1:p2" {
		t.Fatalf("card+board: %+v %+v ok=%v", got.Card, got.Board, ok)
	}
	// Half an answer is no answer: the crumb needs the board.
	if got, ok = bdByPaneDecode([]byte(`{"card":{"id":"c_2"},"board":null}`)); !ok || got.Card != nil {
		t.Fatalf("card without board: %+v ok=%v", got, ok)
	}
	if _, ok = bdByPaneDecode([]byte(`<html>`)); ok {
		t.Fatal("HTML decoded")
	}
}

// The chat of a card on a remembered computer asks that computer's Alma
// which card it is, and its crumb opens that board on that computer.
func TestBdChatKnowsItsBoard(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.EscapedPath())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/remote/h1/api/boards/by-pane/w1:p2":
			_, _ = w.Write([]byte(`{"card":{"id":"c_2","boardId":"b_r","title":"Port the relay","column":"doing"},"board":{"id":"b_r","name":"On the mini"}}`))
		case "/remote/h1/api/boards/by-pane/w1:p9":
			_, _ = w.Write([]byte(`{"card":null,"board":null}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	old := bdRemoteBase
	bdRemoteBase = func(host string) string { return srv.URL + "/remote/" + host }
	defer func() { bdRemoteBase = old }()

	ch := make(chan func(), 64)
	a := New()
	defer a.cancel()
	a.post = func(fn func()) { ch <- fn }
	until := func(what string, cond func() bool) {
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

	ps := &hdcPaneSt{open: map[string]bool{}, effects: map[string]*hdcEffect{}}
	ps.sel = &hdcSel{HostID: "h1", Remote: true, Pane: herdr.ChatPane{ID: "w1:p2"}}
	a.hdcBoardEffect(ps)
	defer ps.stopEffects()
	until("the card", func() bool { return ps.board.board != nil })
	if ps.board.board.Name != "On the mini" || ps.board.card.ID != "c_2" {
		t.Fatalf("board = %+v card = %+v", ps.board.board, ps.board.card)
	}
	if a.bd.cur != nil && a.bd.cur.host == "h1" {
		t.Fatal("asking a chat's card switched the boards shown")
	}

	// Another pane, no card: what the last one knew is not carried over.
	ps.sel = &hdcSel{HostID: "h1", Remote: true, Pane: herdr.ChatPane{ID: "w1:p9"}}
	a.hdcBoardEffect(ps)
	if ps.board.board != nil {
		t.Fatal("the last pane's board stayed for a new pane")
	}
	until("asked for p9", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(paths) > 0 && strings.HasSuffix(paths[len(paths)-1], "/w1:p9")
	})
	time.Sleep(50 * time.Millisecond)
	for len(ch) > 0 {
		(<-ch)()
	}
	if ps.board.board != nil {
		t.Fatalf("a card-less chat has board %+v", ps.board.board)
	}

	// The crumb: the board page, on that computer, with that board.
	a.bdOpenBoardOf("h1", "b_r")
	if a.cvRoute() != bdRoute {
		t.Fatalf("route = %q", a.cvRoute())
	}
	if st := a.bdSt(); st.host != "h1" || st.boardID != "b_r" {
		t.Fatalf("board page shows %q on %q", st.boardID, st.host)
	}
}
