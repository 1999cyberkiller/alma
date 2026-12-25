package app

// A board card's chat and its board, both ways: the chat knows the card it
// works on (GET /api/boards/by-pane/<pane>), so its title leads back to the
// board, and the context Alma adds to a card's message — the board, its
// columns, the `astra-app board` commands — folds away under the message, which
// shows only the card's task.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// bdContextMarker opens the context Alma adds after a card's task (and
// after a send-back note): electron's board service writes it.
const bdContextMarker = "\n\n---\n[Board context]"

// bdSplitContext splits a card's message into the person's part and the
// context Alma added ("" when it has none). ctx starts at "[Board context]".
func bdSplitContext(text string) (task, ctx string) {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	if i := strings.Index(norm, bdContextMarker); i >= 0 {
		return strings.TrimRight(norm[:i], " \t\n"), strings.TrimSpace(norm[i+len("\n\n---\n"):])
	}
	if t := strings.TrimLeft(norm, " \t\n"); strings.HasPrefix(t, bdContextMarker[2:]) {
		return "", strings.TrimSpace(t[len("---\n"):])
	}
	return text, ""
}

// hdcUserText is what a sent message shows (and copies, and find searches):
// its text without pasted-content tags or the board's context.
func hdcUserText(text string) string {
	task, _ := bdSplitContext(hdcDisplayQueued(text))
	return task
}

// ---- the card a chat works on ----

type bdByPane struct {
	Card  *bdCard  `json:"card"`
	Board *bdBoard `json:"board"`
}

// hdcBoardSt is the card the pane's chat works on, and its board; nil for
// a chat no card started.
type hdcBoardSt struct {
	dep   string
	card  *bdCard
	board *bdBoard
}

// bdByPanePoll is how often a chat asks again which card it is: a card
// moves, a board is renamed; an older Alma (no route) is asked rarely.
const (
	bdByPanePoll  = 20 * time.Second
	bdByPaneRetry = 2 * time.Minute
)

func bdByPaneDecode(raw []byte) (bdByPane, bool) {
	var out bdByPane
	if err := json.Unmarshal(raw, &out); err != nil {
		return bdByPane{}, false
	}
	if out.Card == nil || out.Board == nil {
		return bdByPane{}, true
	}
	return out, true
}

// bdBackendFor is where host's boards are, without making them the ones
// the board page shows.
func (a *App) bdBackendFor(host string) *herdr.Backend {
	if host == "" {
		host = herdr.LocalHostID
	}
	if st := a.bd.by[host]; st != nil {
		return a.bdBackend(st)
	}
	return a.bdBackend(&bdState{host: host})
}

// hdcBoardEffect keeps ps.board the card the pane's chat works on.
func (a *App) hdcBoardEffect(ps *hdcPaneSt) {
	sel := ps.sel
	dep := ""
	if sel != nil && sel.Pane.ID != "" {
		dep = sel.HostID + "\x00" + sel.Pane.ID
	}
	if ps.board.dep != dep {
		ps.board = hdcBoardSt{dep: dep}
	}
	if e := ps.effects["board"]; e != nil && e.dep == dep {
		return
	}
	var be *herdr.Backend
	if dep != "" {
		be = a.bdBackendFor(sel.HostID) // on the UI thread: it may build the tunnel's backend
	}
	pane := ""
	if sel != nil {
		pane = sel.Pane.ID
	}
	ps.effect("board", dep, func(ctx context.Context) {
		if dep == "" || be == nil {
			return
		}
		for ctx.Err() == nil {
			r, err := be.Request(ctx, http.MethodGet, bdPath("by-pane", pane), nil, nil)
			if ctx.Err() != nil {
				return
			}
			wait := bdByPanePoll
			got, ok := bdByPane{}, false
			if err == nil && r.OK {
				got, ok = bdByPaneDecode(r.Raw)
			}
			if !ok {
				wait = bdByPaneRetry // an older Alma, or the computer away: what was known stays
			} else {
				a.update(func() {
					if ps.board.dep == dep {
						ps.board.card, ps.board.board = got.Card, got.Board
					}
				})
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	})
}

// bdOpenBoardOf shows board id on host's board page.
func (a *App) bdOpenBoardOf(host, id string) {
	st := a.bdUse(host)
	if st.boardID != id {
		st.boardID = id
		st.cards, st.cardsFor = nil, ""
		artPrefSet(st.lastKey(), id)
	}
	st.detail, st.adding = "", false
	if a.bdBackend(st) != nil && st.probed && a.cvRoute() == bdRoute {
		a.bdFetchBoardOf(st)
	}
	a.navigate(bdRoute) // the page, entered, refetches the list and the board
}

// hdcBoardCrumb is the chat title's way back to its card's board: the
// board's name, before the title.
func (a *App) hdcBoardCrumb(c *ui.Context, p *theme.Palette, sel *hdcSel, ps *hdcPaneSt) ui.Element {
	bd := ps.board.board
	if bd == nil || bd.Name == "" {
		return ui.Element{}
	}
	row := ui.Row(c.Key("hdc-board-crumb")).Shrink(0).AlignItems(ui.Center).Gap(1.625).Margin(0, -3.25, 0, 0)
	row.Children(func() {
		b := ui.ButtonBase(c.Key("hdc-board")).Shrink(0).Margin(0, 0, 0, -4.875).Padding(3.25, 4.875).Radius(radiusMd).
			Gap(4.875).AlignItems(ui.Center).Label(i18n.T("board.openBoard", "Open board {{name}}", "name", bd.Name))
		fg := p.MutedForeground
		if b.Hovered() {
			b.Background(rowHover(p))
			fg = p.Foreground
		}
		b.Transition(colorFade(hoverDuration))
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		b.Children(func() {
			ui.Icon(c, bdIKanban).Size(12, 12).TextColor(fg).Shrink(0)
			ui.Text(c, bd.Name).FontSize(13).LineHeight(16.25 / 13).TextColor(fg).SingleLine().MaxWidth(180).Ellipsis("…")
		})
		if b.Clicked() {
			a.bdOpenBoardOf(sel.HostID, bd.ID)
		}
		ui.Text(c, "/").FontSize(12).TextColor(p.MutedForeground.Alpha(.5)).Shrink(0)
	})
	return row
}

// hdcBoardContext is a card message's folded context: a quiet board mark
// under the bubble that unfolds what Alma told the agent.
func (a *App) hdcBoardContext(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, it *herdr.ChatItem, ctx string) {
	id := "bdctx:" + it.ID
	open := ps.open[id]
	b := ui.ButtonBase(c.Key("bd-ctx")).Shrink(0).Height(20).Gap(3.25).Padding(0, 4.875).Margin(0, -4.875, 0, 0).Radius(6).
		AlignItems(ui.Center).Label(i18n.T("board.context", "Board context")).Role(ui.RoleDisclosure).Expanded(open)
	fg := p.MutedForeground.Alpha(.7)
	if b.Hovered() || open {
		fg = p.MutedForeground
	}
	if b.Hovered() {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	fg = fadeColor(b, fgKey{}, fg, hoverDuration)
	b.Children(func() {
		ui.Icon(c, bdIKanban).Size(11, 11).TextColor(fg).Shrink(0)
		hdcChevron(c, "chev", open, 9, fg)
	})
	if b.Clicked() {
		hdcToggle(ps, id)
	}
	if !open {
		return
	}
	ui.Column(c.Key("bd-ctx-body")).MaxWidthPercent(100).Shrink(1).Radius(10).Border(1, p.Border).Padding(8, 11).Selectable().
		Transition(ui.ElementTransition{Duration: 180 * time.Millisecond, Ease: bdEaseOut, Enter: &ui.Motion{Opacity: 0, Y: -3}}).
		Children(func() {
			ui.Text(c, ctx).FontSize(12).LineHeight(1.55).TextColor(p.MutedForeground).TextAlign(ui.Start)
		})
}
