package app

// Team names: a right-click on a member in the Team page renames
// yourself (your name on the team, PUT /api/team/me) or gives someone
// else a nickname (starryard). A nickname is this computer's note, kept
// in native-team-nicknames.json beside the server's data; it is shown in
// place of their name in the members list and on their messages.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/sidecar"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var (
	teamNicks       map[string]string
	teamNicksLoaded bool
	teamNicksPath   = func() string {
		dir := sidecar.DataDir()
		if dir == "" {
			d, err := os.UserConfigDir()
			if err != nil {
				return ""
			}
			dir = filepath.Join(d, "astra-app")
		}
		return filepath.Join(dir, "native-team-nicknames.json")
	}
)

func teamNicksLoad() {
	if teamNicksLoaded {
		return
	}
	teamNicksLoaded = true
	teamNicks = map[string]string{}
	if p := teamNicksPath(); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &teamNicks)
		}
	}
}

// teamNick is the nickname given to member id here, or "".
func teamNick(id string) string {
	if id == "" {
		return ""
	}
	teamNicksLoad()
	return teamNicks[id]
}

// teamShownName is how member id is shown: their nickname, else name.
func teamShownName(id, name string) string {
	if n := teamNick(id); n != "" {
		return n
	}
	return name
}

func teamSetNick(id, nick string) {
	teamNicksLoad()
	if nick = strings.TrimSpace(nick); nick == "" {
		delete(teamNicks, id)
	} else {
		teamNicks[id] = nick
	}
	p := teamNicksPath()
	if p == "" {
		return
	}
	b, _ := json.MarshalIndent(teamNicks, "", "  ")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, b, 0o644)
}

// cvTeamMemberMenu opens a member row's menu on a right-click: Rename
// for yourself, Nickname (and Clear) for anyone else.
func (a *App) cvTeamMemberMenu(c *ui.Context, st *cvTeamState, e ui.Element, id, name string, me bool) {
	if !e.RightClicked() {
		return
	}
	bb := e.Bounds()
	x, y, _ := e.PointerPosition()
	edit := func(text string) func() {
		return func() { st.memEdit, st.memEditText, st.memEditFocus = id, text, false }
	}
	var items []bzMenuItem
	if me {
		items = append(items, bzMenuItem{icon: luPencil, label: i18n.T("team.members.rename", "Rename"), run: edit(name)})
	} else {
		items = append(items, bzMenuItem{icon: luPencil, label: i18n.T("team.members.nickname", "Set Nickname"), run: edit(teamNick(id))})
		if teamNick(id) != "" {
			items = append(items, bzMenuItem{icon: luX, label: i18n.T("team.members.clearNickname", "Clear Nickname"), run: func() {
				teamSetNick(id, "")
			}})
		}
	}
	st.memMenu.show(bzMenuGuest, bb.X+x, bb.Y+y, ui.Rect{}, items)
}

// cvTeamMemberEdit is the inline input in place of a member's name.
// Enter or blur saves, Escape cancels.
func (a *App) cvTeamMemberEdit(c *ui.Context, p *theme.Palette, st *cvTeamState, id, name string, me bool) {
	ph := name
	if me {
		ph = ""
	}
	in := ui.TextInputBase(c.Key("tm-mem-edit"), &st.memEditText).PlainSelection().AutoFocus().Grow(1).Shrink(1).MinWidth(0).
		Placeholder(ph).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm)
	focused := in.Focused()
	switch {
	case in.Submitted(), st.memEditFocus && !focused:
		st.memEdit, st.memEditFocus = "", false
		a.cvTeamCommitName(st, id, name, me)
	case in.Dismissed():
		st.memEdit, st.memEditFocus = "", false
	default:
		st.memEditFocus = focused
	}
}

func (a *App) cvTeamCommitName(st *cvTeamState, id, name string, me bool) {
	s := strings.TrimSpace(st.memEditText)
	if !me {
		if s == name {
			s = ""
		}
		teamSetNick(id, s)
		return
	}
	if s == "" || s == name || a.client == nil {
		return
	}
	client := a.client
	go func() {
		err := client.TeamRenameMe(a.ctx, s)
		if err != nil {
			a.update(func() { a.showToast(teamErr(err)) })
			return
		}
		a.update(func() { a.cvTeamFetchTeam(st) })
	}()
}
