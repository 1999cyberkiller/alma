package app

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Each unit picks its own model from its agent's list and its own thinking
// effort, as a board card does (Discord: jym): the list and the efforts are
// GET /api/herdr/models on this computer.

// lgAlmaEfforts are the efforts an Alma unit's chat takes (astra-app lead spawn --effort).
var lgAlmaEfforts = []string{"off", "low", "medium", "high", "xhigh", "max"}

// lgLaunch is what agent starts on, asked of the Legion's own computer
// (lgClient: a remembered computer's server, not this one's); ok is false
// until it comes. An answer with no models (a listing still running, or a
// tunnel not up yet) or a failed ask is asked again after lgLaunchRetry, so
// the model and effort pickers come once the computer can answer (Discord:
// jym — none on a remote computer, and omp's never came).
func (a *App) lgLaunch(x *lgxState, agent string) (herdr.AgentLaunch, bool) {
	l, have := x.launches[agent]
	if have && !lgLaunchStale(l) {
		return l, true
	}
	cl := a.lgClient()
	if cl == nil || x.launchAsked[agent] || time.Now().Before(x.launchRetry[agent]) {
		return l, have
	}
	if x.launchAsked == nil {
		x.launchAsked = map[string]bool{}
	}
	x.launchAsked[agent] = true
	go func() {
		raw, err := cl.HerdrAgentModels(a.ctx, agent)
		a.update(func() {
			x.launchAsked[agent] = false
			if x.launchRetry == nil {
				x.launchRetry = map[string]time.Time{}
			}
			if err != nil {
				x.launchRetry[agent] = time.Now().Add(lgLaunchRetry)
				return
			}
			l := herdr.ParseAgentLaunch(raw)
			if x.launches == nil {
				x.launches = map[string]herdr.AgentLaunch{}
			}
			x.launches[agent] = l
			if lgLaunchStale(l) {
				x.launchRetry[agent] = time.Now().Add(lgLaunchRetry)
			}
		})
	}()
	return l, have
}

// lgLaunchRetry is how long an empty or failed models answer stands.
const lgLaunchRetry = 15 * time.Second

// lgLaunchStale is whether a models answer is worth asking for again.
func lgLaunchStale(l herdr.AgentLaunch) bool { return len(l.Models) == 0 || l.Loading }

// lgModelPicker is a CLI agent's model as a searchable list that also takes
// a name as typed; false while the agent has no list, for a text field instead.
func (a *App) lgModelPicker(c *ui.Context, p *theme.Palette, x *lgxState, key, agent, value string, choose func(string)) bool {
	l, ok := a.lgLaunch(x, agent)
	if !ok || len(l.Models) == 0 {
		return false
	}
	if x.modelPick == nil {
		x.modelPick = map[string]*chModelPick{}
	}
	pk := x.modelPick[key]
	if pk == nil {
		pk = &chModelPick{}
		x.modelPick[key] = pk
	}
	a.agentModelSelect(c, p, key, pk, agent, value, bdModelOpts(l.Models), choose)
	return true
}

// lgEfforts are the efforts agent takes on model, "" (its default) first,
// plus value when it is none of them; nil when there is nothing to pick.
func (a *App) lgEfforts(x *lgxState, agent, model, value string) []string {
	var levels []string
	if agent == "alma" {
		levels = lgAlmaEfforts
	} else if l, ok := a.lgLaunch(x, agent); ok {
		levels = l.EffortsFor(model)
	}
	if len(levels) == 0 && value == "" {
		return nil
	}
	opts := append([]string{""}, levels...)
	if value != "" && !slices.Contains(opts, value) {
		opts = append(opts, value)
	}
	return opts
}

// lgEffortOK is whether effort still fits agent on model; unknown counts as fitting.
func (a *App) lgEffortOK(x *lgxState, agent, model, effort string) bool {
	if effort == "" {
		return true
	}
	if agent == "alma" {
		return slices.Contains(lgAlmaEfforts, effort)
	}
	l, ok := x.launches[agent]
	return !ok || slices.Contains(l.EffortsFor(model), effort)
}

// lgEffortRow is the effort chips for a unit, nothing when its agent has none.
func (a *App) lgEffortRow(c *ui.Context, p *theme.Palette, x *lgxState, agent, model, value string, choose func(string)) bool {
	opts := a.lgEfforts(x, agent, model, value)
	if opts == nil {
		return false
	}
	effortChips(c, p, opts, value, choose)
	return true
}
