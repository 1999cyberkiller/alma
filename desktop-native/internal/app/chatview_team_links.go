package app

import (
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ---- "Reply to this" (useRowSelection in TeamMessages.tsx) ----

const (
	cvTeamMinQuote = 3    // MIN_QUOTE_CHARS
	cvTeamMaxQuote = 2000 // MAX_QUOTE_CHARS
)

// cvTeamSel is a text selection inside one message row: the anchor for a
// quoted reply. Each row's body is its own Selectable container, so a
// selection never spans rows.
type cvTeamSel struct {
	row          string // the row the selection is in
	lastRow      string
	lastX, lastY float32
	x0, y0       float32
	x1, y1       float32
	msg          *api.CVTeamMessage
	text         string
	left, top    float32
	scrollY      float32
	cleared      map[string]bool // rows whose selection a reply dropped
	toolbarW     float32
}

// keyOf names a row's body; flipping it drops its selection, as
// removeAllRanges() does.
func (s *cvTeamSel) keyOf(r *cvTeamRow) string {
	if s.cleared[r.id] {
		return "sel-b"
	}
	return "sel"
}

// cvTeamSelWatch reads the selection in the row under the pointer when
// the pointer moves (a press on the text belongs to the paragraph, not to
// the row, so the row cannot see the press itself). The selection's first
// sighting is its anchor; the toolbar sits over it as the TSX places it
// over the range's rect. Nothing is read, or allocated, while the pointer
// rests or is over no row.
func (a *App) cvTeamSelWatch(c *ui.Context, st *cvTeamState, r *cvTeamRow, body ui.Element) {
	s := &st.sel
	px, py, over := body.PointerPosition()
	if !over || (s.lastRow == r.id && px == s.lastX && py == s.lastY) {
		return
	}
	s.lastRow, s.lastX, s.lastY = r.id, px, py
	parts := body.SelectedTexts()
	if len(parts) == 0 {
		if s.row == r.id {
			s.row, s.msg = "", nil
		}
		return
	}
	if s.row != r.id {
		s.row, s.x0, s.y0 = r.id, px, py
	}
	s.x1, s.y1 = px, py
	var b strings.Builder
	for i, pt := range parts {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(cvTeamRunes(pt.Text, pt.Start, pt.End))
	}
	text := strings.TrimSpace(b.String())
	n := utf8.RuneCountInString(text)
	if n < cvTeamMinQuote || n > cvTeamMaxQuote {
		s.msg = nil
		return
	}
	bb := body.Bounds()
	ww, _ := c.Size()
	mid := bb.X + (s.x0+s.x1)/2
	top := bb.Y + min(s.y0, s.y1) - 9.75
	s.msg, s.text = r.msg, text
	s.left = min(max(48.75, mid), ww-48.75)
	s.top = max(6.5, top-29.25)
	s.scrollY = st.scroll.Y
	c.Invalidate()
}

func cvTeamRunes(s string, from, to int) string {
	i, start, end := 0, len(s), len(s)
	for at := range s {
		if i == from {
			start = at
		}
		if i == to {
			end = at
			break
		}
		i++
	}
	if start > end {
		return ""
	}
	return s[start:end]
}

// cvTeamSelToolbar is the role="toolbar" over the selection: one
// "Reply to this" button. A scroll, or a press anywhere else, drops it.
func (a *App) cvTeamSelToolbar(c *ui.Context, p *theme.Palette, st *cvTeamState) {
	s := &st.sel
	if s.msg == nil {
		return
	}
	if st.scroll.Y != s.scrollY || st.searchOn {
		s.msg = nil
		return
	}
	ui.Overlay(c, func() {
		bar := tipShadow(ui.Row(c.Key("tm-sel-bar")).Absolute().Left(s.left-s.toolbarW/2).Top(s.top).
			Radius(radiusMd).Border(1, p.Border).Background(p.Popover), p)
		s.toolbarW = bar.LayoutBounds().W
		if bar.PressedOutside() {
			s.msg = nil
		}
		bar.Children(func() {
			label := i18n.T("team.messages.replyToThis", "")
			b := ui.ButtonBase(c.Key("tm-sel-reply")).Label(label).Padding(3.25, 6.5).Gap(4.875).Radius(radiusMd).AlignItems(ui.Center)
			if b.Hovered() {
				b.Background(p.Muted)
			}
			b.Transition(colorFade(hoverDuration))
			b.Children(func() {
				ui.Icon(c, cvtiCornerUpLeft).Size(9.75, 9.75).TextColor(p.PopoverForeground)
				ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.PopoverForeground)
			})
			if b.Clicked() {
				m, text := s.msg, s.text
				for i := range st.rows {
					if st.rows[i].msg == m {
						if s.cleared == nil {
							s.cleared = map[string]bool{}
						}
						id := st.rows[i].id
						s.cleared[id] = !s.cleared[id]
					}
				}
				s.msg, s.row = nil, ""
				st.replyTo, st.replyQuote, st.replyAsk = m, &text, nil
				st.focusNext = true
			}
		})
	})
}

// ---- deep links (TeamNavHost in App.tsx) and the jump route state ----

// CVTeamOpenURL handles an alma:// URL the OS opens the app with:
// alma://team/join?link=<invite> lands on the Team page with the invite
// filled in; alma://team opens the page. It reports whether the URL was
// one of these. Any goroutine.
func (a *App) CVTeamOpenURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !ownLinkScheme(u.Scheme) {
		return false
	}
	route := strings.TrimRight(u.Host+u.Path, "/")
	switch route {
	case "team/join":
		link := u.Query().Get("link")
		a.update(func() {
			a.updRestoreMarkExplicit()
			a.cvTeamOpen(link, "", "")
		})
		return true
	case "team":
		a.update(func() {
			a.updRestoreMarkExplicit()
			a.cvTeamOpen("", "", "")
		})
		return true
	}
	return false
}

// cvTeamOpen navigates to /team with TeamPage's route state: joinLink (an
// invite to fill in, or a toast when already on a team) and jump (a
// channel and the slot to scroll to and flash).
func (a *App) cvTeamOpen(joinLink, jumpThread, jumpSlot string) {
	st := a.cvTeam()
	a.navigate("/team")
	if joinLink != "" {
		st.joinLink = joinLink
		a.cvTeamApplyJoin(st)
	}
	if jumpThread != "" {
		st.selected = jumpThread
		st.highlight = jumpSlot
		st.searchOn = false
	}
}

// cvTeamApplyJoin runs once the status is known.
func (a *App) cvTeamApplyJoin(st *cvTeamState) {
	if st.joinLink == "" || st.status == nil {
		return
	}
	if cvTeamIn(st.status) {
		a.showToast("You are already on a team — leave it in Settings → Team before joining another.")
	} else {
		st.link, st.tab = st.joinLink, "join"
		fa5TeamDeep[st] = true // fa5_team.go
	}
	st.joinLink = ""
}
