package app

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Put idle agents to sleep: when the computer quits the agent of a herdr
// chat nobody has used for a while, keeping its tab (electron/herdr/
// sleep.ts). It lives on the computer, in the archive's settings
// (GET /api/herdr/archive, PUT /api/herdr/archive/settings), not in
// settings.json. Off stops both kinds of quitting: idle chats' and the
// sooner one of chats opened for a task (X: @Orz_C). A row of General's
// Advanced fold.

// hslChoices are the minutes Settings offers; 0 is Off.
var hslChoices = []int{0, 15, 30, 60, 120, 240}

// hslTasksOnly is the value of a stored state that sleeps no idle chat
// but still quits task chats (set from the API, not offered here).
const hslTasksOnly = "tasks"

// hslState is the row's copy of the computer's settings.
type hslState struct {
	client *api.Client // the computer they were read from
	asked  time.Time   // read again after a minute: a phone may change them
	loaded bool
	cur    api.HerdrSleep
}

var hsl hslState

// hslValue is the stored state as an option's value.
func hslValue(s api.HerdrSleep) string {
	switch {
	case s.SleepEnabled:
		return strconv.Itoa(s.SleepMinutes)
	case s.ReapEnabled:
		return hslTasksOnly
	}
	return "0"
}

// hslLabel names a number of minutes: Off, "15 min", "2 h".
func hslLabel(m int) string {
	T := i18n.T
	switch {
	case m <= 0:
		return T("settings.general.agentSleep.off", "Off")
	case m%60 == 0:
		return T("settings.general.agentSleep.hours", "{{n}} h", "n", m/60)
	}
	return T("settings.general.agentSleep.minutes", "{{n}} min", "n", m)
}

// hslOpts is the select's options for the stored state: Off and the
// offered times, with a stored time Settings doesn't offer in its place,
// and "Task chats only" after Off when that is what is stored.
func hslOpts(s api.HerdrSleep) []selOpt {
	mins := slices.Clone(hslChoices)
	if s.SleepEnabled && !slices.Contains(mins, s.SleepMinutes) {
		mins = append(mins, s.SleepMinutes)
		slices.Sort(mins)
	}
	opts := make([]selOpt, 0, len(mins)+1)
	for _, m := range mins {
		opts = append(opts, selOpt{strconv.Itoa(m), hslLabel(m)})
		if m == 0 && !s.SleepEnabled && s.ReapEnabled {
			opts = append(opts, selOpt{hslTasksOnly, i18n.T("settings.general.agentSleep.tasksOnly", "Task chats only")})
		}
	}
	return opts
}

// hslChange is the PUT body for a chosen value: Off stops idle chats'
// sleep and task chats' quitting both; a time turns both on, and task
// chats (opened by astra-app herdr new) wait it too. They kept their own 10
// minutes before, so a task chat waiting hours on a script still slept
// after 10 whatever time was picked here (Discord: ylorn).
func hslChange(v string) map[string]any {
	m, _ := strconv.Atoi(v)
	if m <= 0 {
		return map[string]any{"sleep_enabled": false, "reap_enabled": false}
	}
	return map[string]any{"sleep_enabled": true, "sleep_minutes": m, "reap_enabled": true, "reap_minutes": m}
}

// hslLoad reads the computer's settings, again a minute later while
// Settings stays open.
func (a *App) hslLoad() {
	client := a.client
	if client == nil || (hsl.client == client && time.Since(hsl.asked) < time.Minute) {
		return
	}
	if hsl.client != client {
		hsl = hslState{client: client}
	}
	hsl.asked = time.Now()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		defer cancel()
		s, err := client.HerdrSleepSettings(ctx)
		a.update(func() {
			if hsl.client != client {
				return
			}
			if err != nil {
				return // a reread that failed keeps what was read
			}
			// An Alma from before sleeping (no sleep_minutes) has nothing to set.
			hsl.loaded = s.SleepMinutes > 0
			hsl.cur = s
		})
	}()
}

// hslSet sends a chosen value; the row shows it at once and then what the
// computer kept (or, when it refused, what it had).
func (a *App) hslSet(v string) {
	client := hsl.client
	if client == nil {
		return
	}
	prev := hsl.cur
	change := hslChange(v)
	next := prev
	next.SleepEnabled, next.ReapEnabled = change["sleep_enabled"].(bool), change["reap_enabled"].(bool)
	if m, ok := change["sleep_minutes"].(int); ok {
		next.SleepMinutes = m
	}
	hsl.cur = next
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		defer cancel()
		s, err := client.SetHerdrSleepSettings(ctx, change)
		a.update(func() {
			if hsl.client != client {
				return
			}
			if err != nil || s.SleepMinutes <= 0 {
				hsl.cur = prev
				return
			}
			hsl.cur = s
		})
	}()
}

// hslRow is the row, while herdr is in use and the computer answered.
func (a *App) hslRow(c *ui.Context, p *theme.Palette) {
	if !a.sw.on("general.herdrEnabled") {
		return
	}
	a.hslLoad()
	if !hsl.loaded {
		return
	}
	s := &a.sw
	cur := hslValue(hsl.cur)
	a2Mark(c, p, "settings-general-agent-sleep", sRowOf(c.Key("agent-sleep"), p, sRowSpec{
		title: i18n.T("settings.general.agentSleep.title", "Put idle agents to sleep"),
		control: func() {
			if v, ok := s.rowSelect(c, p, "agent-sleep", cur, hslOpts(hsl.cur)); ok && v != cur && v != hslTasksOnly {
				a.hslSet(v)
			}
		}}))
}
