package app

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Alma's persona and her main conversation, from Settings → Personal agent
// and the sidebar card's menu (Lifesign): the files she is made of
// (SOUL.md, USER.md, MEMORY.md and the daily notes in ~/.config/astra-app,
// persona.go on the server), a new main conversation, and the ones that
// were main before (GET /api/personal/past).

// d6PersonaDir is ~/.config/astra-app, where the server reads the persona
// (server-go/internal/persona). A var: tests point it elsewhere.
var d6PersonaDir = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "astra-app")
}

// d6PersonaOpen opens a persona file or folder with the system; a file
// type nothing opens is shown in its folder instead. A var for tests.
var d6PersonaOpen = func(p string) error {
	if err := mygo.Shell.OpenPath(p); err != nil {
		mygo.Shell.ShowItemInFolder(p)
	}
	return nil
}

// d6PersonaItem is one row of the Persona & memory card.
type d6PersonaItem struct {
	key, en, name string
	dir           bool
}

var d6PersonaItems = []d6PersonaItem{
	{"soul", "Personality", "SOUL.md", false},
	{"user", "About you", "USER.md", false},
	{"memory", "Long-term memory", "MEMORY.md", false},
	{"dailyNotes", "Daily notes", "memory", true},
}

// d6OpenPersona opens it, made empty first when it isn't there yet: the
// server reads an empty file as none, so nothing changes until the user
// writes in it.
func (a *App) d6OpenPersona(it d6PersonaItem) {
	root := d6PersonaDir()
	if root == "" {
		return
	}
	p := filepath.Join(root, it.name)
	if it.dir {
		if err := os.MkdirAll(p, 0o755); err != nil {
			a.showError(err.Error())
			return
		}
	} else if _, err := os.Stat(p); os.IsNotExist(err) {
		if err := os.MkdirAll(root, 0o755); err != nil {
			a.showError(err.Error())
			return
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil && !os.IsExist(err) {
			a.showError(err.Error())
			return
		}
		if f != nil {
			f.Close()
		}
	}
	if err := d6PersonaOpen(p); err != nil {
		a.showError(err.Error())
	}
}

// d6PersonaCard is the Persona & memory card: one row per file, each
// with Open, then whether SOUL.md grows by itself. A remote server's files
// are not here to open; its growing is still its own setting.
func (a *App) d6PersonaCard(c *ui.Context, p *theme.Palette, st *d6State, mounted bool) {
	a.d6GrowthFetch(st, mounted)
	files := len(d6PersonaItems)
	if a.rcRemote() {
		files = 0
	}
	n := files
	if st.growth != nil {
		n++
	}
	if n == 0 {
		return
	}
	T := i18n.T
	sCard(c.Key("d6-persona"), p, func() {
		d6H3(c, p, T("settings.personal.persona", "Persona & memory"))
		d6Divided(c, p, n, func(i int, first bool) {
			if i == files {
				a.d6GrowthRow(c, p, st, first)
				return
			}
			it := d6PersonaItems[i]
			row := ui.Row(c.Key("d6-persona-"+it.key)).AlignItems(ui.Center).Gap(sgRowGapX).Padding(sgFieldY, 0)
			if !first {
				row.BorderWidth(1, 0, 0, 0).BorderColor(p.Border)
			}
			row.Children(func() {
				ui.Row(c).Grow(1).Basis(0).MinWidth(0).AlignItems(ui.Center).Gap(sgInlineX).Children(func() {
					d6Sm(c, p, T("settings.personal."+it.key, it.en)).Shrink(0)
					name := it.name
					if it.dir {
						name += "/"
					}
					d6Xs(c, p, name).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
				})
				if d6SmButton(c.Key("open"), p, btnOutline, T("settings.personal.openMain", "Open"), false).Shrink(0).Clicked() {
					a.d6OpenPersona(it)
				}
			})
		})
	})
}

// persPastFetch reads the past main conversations: once, again after the
// personal agent's state changed, and on a Settings mount past the dedupe.
func (a *App) persPastFetch(mounted bool) {
	s := &a.sb.pers
	client := a.client
	if client == nil || s.pastIn {
		return
	}
	if s.pastAt.IsZero() || s.pastStale || mounted && time.Since(s.pastAt) >= d6Dedupe {
		s.pastIn, s.pastAt, s.pastStale = true, time.Now(), false
		go func() {
			list, err := client.PersonalPast(a.ctx)
			a.update(func() {
				a.sb.pers.pastIn = false
				if err == nil {
					a.sb.pers.past = list
				}
			})
		}()
	}
}

// persMakeMain is PUT /api/personal/main: id becomes Alma's conversation.
// The card follows at once; the server's personal_state_changed refreshes
// the rest.
func (a *App) persMakeMain(id string) {
	client := a.client
	if client == nil || id == "" || a.sb.pers.busy {
		return
	}
	a.sb.pers.busy = true
	go func() {
		_, err := client.SetPersonalMainThread(a.ctx, id)
		a.update(func() {
			a.persMainSet(id, err)
		})
	}()
}

// persMakeMainOffer is whether a sidebar row's More offers to make it
// Alma's main conversation, without the trip to Settings → Personal agent
// (Discord: ACAne0320): a server with the personal agent, and a chat that
// is not hers already, a routine's or archived.
func (a *App) persMakeMainOffer(t *api.Thread) bool {
	s := &a.sb.pers
	return a.client != nil && t != nil && t.ID != "" && t.ID != s.id && (s.id != "" || s.none) &&
		!a.selectMode && !sbIsCron(t) && !ux38Archived(t)
}

// persMainSet takes a new main thread into the card and the lists.
func (a *App) persMainSet(id string, err error) {
	s := &a.sb.pers
	s.busy = false
	if err != nil {
		a.showError(err.Error())
		return
	}
	s.pastStale, s.stale = true, true
	if st, ok := a.sw.pages["personal"].(*d6State); ok {
		st.ovStale = true
	}
	if id != "" {
		s.none = false
	}
	if s.id != id {
		s.id = id
		a.sbTouch()
	}
}

// persNewMain starts a new main conversation: a new thread, made main,
// opened. The old one stays a chat of its own and is listed under Past
// conversations. From Settings, the window closes first, as Open does.
func (a *App) persNewMain(fromSettings bool) {
	client := a.client
	if client == nil || a.sb.pers.busy {
		return
	}
	old := a.sb.pers.id
	if a.persMainUnused(old) {
		// Hers is still a New Chat with nothing in it: that is the new
		// conversation; another would only leave an empty "New Chat" in
		// Past conversations and the sidebar (Discord: Lifesign).
		if fromSettings {
			a.closeSettings()
		}
		if a.current != old {
			a.navigate(old)
		}
		if fromSettings {
			a.menusShowWindow()
		}
		return
	}
	a.sb.pers.busy = true
	model := a.pickModelFor(old)
	ts0 := a.states[old]
	probe := old != "" && (ts0 == nil || ts0.data == nil) // not loaded here yet: asked below
	go func() {
		if probe {
			if t, err := client.Thread(a.ctx, old); err == nil && t != nil && len(t.Messages) == 0 &&
				t.Title == api.NewThreadTitle && !t.IsFavorited {
				a.update(func() {
					a.sb.pers.busy = false
					if fromSettings {
						a.closeSettings()
					}
					a.navigate(old)
					if fromSettings {
						a.menusShowWindow()
					}
				})
				return
			}
		}
		body := map[string]any{"title": api.NewThreadTitle}
		if model != "" {
			body["model"] = model
		}
		t, err := client.CreateThread(a.ctx, body)
		if err == nil {
			_, err = client.SetPersonalMainThread(a.ctx, t.ID)
		}
		a.update(func() {
			if err != nil {
				a.persMainSet("", err)
				return
			}
			a.mergeThreadMeta(*t)
			a.persMainSet(t.ID, nil)
			ts := a.state(t.ID)
			if ts.data == nil {
				ts.data = &api.ThreadWithMessages{Thread: *t}
			}
			if fromSettings {
				a.closeSettings()
			}
			a.pushNav(t.ID)
			a.current = t.ID
			ts.entryFence = nowMs()
			if fromSettings {
				a.menusShowWindow()
			}
		})
	}()
}

// persMainUnused is whether Alma's conversation id is a New Chat that was
// never used: loaded, no messages, nothing typed or in flight, title and
// star untouched.
func (a *App) persMainUnused(id string) bool {
	if id == "" {
		return false
	}
	ts := a.states[id]
	if ts == nil || ts.data == nil || len(ts.data.Messages) > 0 || ts.fetching > 0 {
		return false
	}
	if a.generating[id] || a.sbHasDraft(id) || strings.TrimSpace(a.draft[id]) != "" {
		return false
	}
	if len(a.cmp.atts[id]) > 0 || len(a.cmp.queue[id]) > 0 || a.cmp.held[id] != "" {
		return false
	}
	t := a.threadByID(id)
	return t != nil && !t.IsFavorited && t.Title == api.NewThreadTitle
}

// d6PastList is the Past conversations rows under the main one: the
// title, when it stopped being main, Open and Make main.
func (a *App) d6PastList(c *ui.Context, p *theme.Palette) {
	past := a.sb.pers.past
	if len(past) == 0 {
		return
	}
	T := i18n.T
	ui.Column(c.Key("d6-past")).Gap(sgTextY).Children(func() {
		d6Xs(c, p, T("settings.personal.past", "Past chats"))
		d6Divided(c, p, len(past), func(i int, first bool) {
			pt := past[i]
			row := ui.Row(c.Key("d6-past-"+pt.ThreadID)).AlignItems(ui.Center).Gap(sgInlineX).Padding(sgFieldY, 0)
			if !first {
				row.BorderWidth(1, 0, 0, 0).BorderColor(p.Border)
			}
			row.Children(func() {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
					title := pt.Title
					if title == "" {
						title = api.NewThreadTitle
					}
					d6Sm(c, p, title).MaxLines(1).Ellipsis("…")
					d6Xs(c, p, d6When(pt.Until))
				})
				if d6SmButton(c.Key("open"), p, btnOutline, T("settings.personal.openMain", "Open"), false).Shrink(0).Clicked() {
					a.d6OpenThread(pt.ThreadID)
				}
				busy := a.sb.pers.busy
				if d6SmButton(c.Key("make"), p, btnOutline, T("settings.personal.makeMain", "Make main"), busy).Shrink(0).Clicked() && !busy {
					a.persMakeMain(pt.ThreadID)
				}
			})
		})
	})
}

// persMenuItems are the card's own items at the top of its context menu:
// New conversation and Past conversations.
func (a *App) persMenuItems(c *ui.Context, p *theme.Palette, t *api.Thread, item func(string, *ui.SVG, ui.Color, string, ui.Color) bool, sub func(string, *ui.SVG, string), close func()) {
	if t.ID == "" || t.ID != a.sb.pers.id || a.selectMode {
		return
	}
	a.persPastFetch(false)
	if item("pnew", luSquarePen, p.Foreground, i18n.T("settings.personal.newMain", "New chat"), p.Foreground) {
		a.persNewMain(false)
		close()
	}
	if len(a.sb.pers.past) > 0 {
		sub("ppast", artGIHistory, i18n.T("settings.personal.past", "Past chats"))
	}
	if a.botDMFor(t.ID) != nil { // bots_dm_view.go
		if view, icon := a.botDMViewLabel(); item("pview", icon, p.Foreground, view, p.Foreground) {
			a.botDMSetChatView(!a.botDMChatView())
			close()
		}
	}
	// What her row among the bots offers; it isn't drawn under her card
	// (sbBotsListed).
	if bot := a.botDefault(); bot != nil {
		if item("pedit", luPencil, p.Foreground, i18n.T("settings.bots.editBotMenu", "Edit Bot…"), p.Foreground) {
			a.botsOpenEditor(bot.ID)
			close()
		}
		if item("proom", luHash, p.Foreground, i18n.T("bots.sidebar.newRoomWith", "New room with @{{slug}}", "slug", bot.Slug), p.Foreground) {
			a.botsNewRoomOpen("bots", bot.ID)
			close()
		}
	}
	menuSeparator(c, p)
}

// persPastSub is the Past conversations submenu: a pick opens it.
func (a *App) persPastSub(c *ui.Context, p *theme.Palette, fs func(ui.Element) ui.Element, close func()) {
	for _, pt := range a.sb.pers.past {
		title := pt.Title
		if title == "" {
			title = api.NewThreadTitle
		}
		b := ui.ButtonBase(c.Key("past-"+pt.ThreadID)).MinHeight(26).Radius(radiusSm).Padding(sgStep4, sgStep6).Gap(sgStep6).AlignItems(ui.Center).Label(title).Margin(0, 0, sgStep2, 0).FocusRing(false)
		fs(b)
		if b.Hovered() || b.FocusVisible() {
			b.Background(p.Muted)
		}
		b.Children(func() {
			ui.Icon(c, luMessageSquare).Size(14, 14).TextColor(p.MutedForeground).Shrink(0)
			ui.Text(c, title).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
		})
		if b.Clicked() {
			a.ux21OpenRow(pt.ThreadID)
			close()
		}
	}
}
