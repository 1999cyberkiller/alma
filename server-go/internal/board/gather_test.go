package board

import (
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func (r *rig) gather(board string) (*jsonx.Object, []string) {
	r.t.Helper()
	res, err := r.svc.Gather(board, From{})
	if err != nil {
		r.t.Fatal(err)
	}
	r.svc.Wait()
	var ids []string
	for _, x := range res.Val("cards").([]any) {
		ids = append(ids, x.(string))
	}
	return res, ids
}

func (f *fakeHerdr) push(p *Pane) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.panes = append(f.panes, p)
}

// board.test.ts: gathers the agent chats: one card each, in the column of
// its state, and once.
func TestGather(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board()
	own, _ := r.add(b, "title", "Own", "column", "doing")
	ownID := str(own, "id")
	ownPane := str(r.card(ownID).Val("chat").(*jsonx.Object), "paneId")
	r.herdr.push(&Pane{PaneID: "w2:p9", Agent: "codex", AgentStatus: "idle", TurnTitle: "Fix login"})
	r.herdr.push(&Pane{PaneID: "w2:p3", Agent: "claude", AgentStatus: "working", TurnTitle: "Port the server"})
	r.herdr.push(&Pane{PaneID: "w2:p5", Agent: "claude", AgentStatus: "blocked"})
	r.herdr.push(&Pane{PaneID: "w2:p7", AgentStatus: "unknown"})
	first, ids := r.gather("Alma")
	eq(t, first.Val("added"), any(3))
	eq(t, first.Val("error"), nil)
	var got []string
	var mine []string
	for _, c := range r.cards(b) {
		if str(c, "id") == ownID {
			continue
		}
		ch := c.Val("chat").(*jsonx.Object)
		got = append(got, str(ch, "paneId")+" "+str(c, "column")+" "+str(c, "title"))
		mine = append(mine, str(c, "id"))
		eq(t, c.Val("tracked"), any(true))
	}
	eqList(t, got, "w2:p3 doing Port the server", "w2:p5 doing claude in herdr", "w2:p9 review Fix login")
	eqList(t, ids, mine...)
	sent := r.herdr.last()
	eq(t, str(sent, "title"), "Sync “Alma” from agents")
	eq(t, str(sent, "workspace"), "alma")
	text := str(sent, "text")
	for i, c := range []string{"w2:p3", "w2:p5", "w2:p9"} {
		if !strings.Contains(text, mine[i]+"  chat "+c) {
			t.Fatal(text)
		}
	}
	if strings.Contains(text, ownID) || !strings.Contains(strings.ReplaceAll(text, "alma ", "astra-app "), "astra-app board edit") {
		t.Fatal(text)
	}
	gatherPane := str(first, "paneId")
	if gatherPane == "" || gatherPane == ownPane {
		t.Fatal(gatherPane, ownPane)
	}

	// Again while it works: nothing new, nothing sent.
	before := len(r.herdr.starts())
	again, _ := r.gather(b)
	eq(t, again.Val("added"), any(0))
	eq(t, str(again, "paneId"), gatherPane)
	eq(t, len(r.herdr.starts()), before)
	eq(t, len(r.cards(b)), 4)

	// Its chat done and a new agent chat opened: one more card, and the same
	// chat is sent the board again.
	r.herdr.status(gatherPane, "idle")
	r.herdr.push(&Pane{PaneID: "w3:p1", Agent: "gemini", AgentStatus: "working"})
	third, _ := r.gather(b)
	eq(t, third.Val("added"), any(1))
	eq(t, str(r.herdr.last(), "pane"), gatherPane)
	eq(t, len(r.cards(b)), 5)
	for _, c := range r.cards(b) {
		if str(c.Val("chat").(*jsonx.Object), "paneId") == gatherPane {
			t.Fatal("the gather chat became a card")
		}
	}

	// Another board finds every chat already on a card.
	other := r.board("name", "Other")
	res, _ := r.gather(other)
	eq(t, res.Val("added"), any(0))
}

// board.test.ts: gathers with nowhere to run: the cards still come, with
// why no chat was sent.
func TestGatherNowhere(t *testing.T) {
	r := newRig(t, Options{})
	b, err := r.svc.CreateBoard(in("name", "Loose", "parallel", 0))
	if err != nil {
		t.Fatal(err)
	}
	r.herdr.push(&Pane{PaneID: "w2:p1", Agent: "claude", AgentStatus: "working"})
	res, _ := r.gather(str(b, "id"))
	eq(t, res.Val("added"), any(1))
	if e, _ := res.Val("error").(string); !strings.Contains(e, "where it runs") {
		t.Fatal(e)
	}
	eq(t, len(r.herdr.starts()), 0)
	again, _ := r.gather(str(b, "id"))
	eq(t, again.Val("added"), any(0))
}

// board.test.ts: never archives a gathered chat: the board did not start it.
func TestGatherNoArchive(t *testing.T) {
	r := newRig(t, Options{})
	b := r.board("archiveDone", true)
	r.herdr.push(&Pane{PaneID: "w2:p1", Agent: "claude", AgentStatus: "idle"})
	_, ids := r.gather(b)
	r.update(ids[0], "column", "done")
	eq(t, len(r.herdr.archived), 0)
}

// A gathered card and the gather chat survive boards.json.
func TestGatherKept(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, Options{File: dir + "/boards.json"})
	b := r.board()
	r.herdr.push(&Pane{PaneID: "w2:p1", Agent: "claude", AgentStatus: "working"})
	res, ids := r.gather(b)
	again := New(Options{File: dir + "/boards.json", Host: func() Host { return r.herdr }})
	g, err := again.Get(b)
	if err != nil {
		t.Fatal(err)
	}
	bv := g.Val("board").(*jsonx.Object)
	eq(t, str(bv.Val("gather").(*jsonx.Object), "paneId"), str(res, "paneId"))
	c := g.Val("cards").([]any)[0].(*jsonx.Object)
	eq(t, str(c, "id"), ids[0])
	eq(t, c.Val("tracked"), any(true))
}
