package app

// The leads of another computer. leadHub.all is GET /api/lead/all of this
// computer's Alma: the leads started here, those on another computer (with
// --computer) included. A lead started on that computer itself — `astra-app lead
// spawn` in one of its own herdr chats — is only in its own leads.json, so
// a Mac viewing a Mac mini listed the lead and its threads as rows side by
// side, where the Mac mini nests them (bot@telestargate). As with swarms
// (hds_swarms.go), the selected computer is asked for its own: every 20
// seconds, and two seconds after its tabs change (a spawn opens a tab).
// It goes by the tunnel's whole-API prefix (bdRemoteBase, as the boards
// do): the herdr prefix forwards herdr's own routes only, and refuses
// /api/lead/all.

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// hdsLeadHost is what is known of one other computer's leads.
type hdsLeadHost struct {
	all  map[string]api.LeadSummary // by ref, as that computer has it
	at   time.Time                  // last asked
	tabs string                     // its tabs when last asked
	busy bool
	off  bool // its Alma has no leads
	be   *herdr.Backend
	// seen/seenKey: hdsSwarmHost.tabsOf's memo.
	tabMemo hdsSwarmHost
}

const hdsLeadEvery = 20 * time.Second

// hdsPollLeads asks the selected computer, when it is not this one, for its
// leads. Called each frame.
func (a *App) hdsPollLeads(sel hdsSel) {
	if sel.Host == nil || sel.Host.ID == herdr.LocalHostID || !sel.State.Connected || !sel.State.HerdrOnline {
		return
	}
	s := &a.hds
	if s.leadHosts == nil {
		s.leadHosts = map[string]*hdsLeadHost{}
	}
	h := s.leadHosts[sel.Host.ID]
	if h == nil {
		h = &hdsLeadHost{}
		s.leadHosts[sel.Host.ID] = h
	}
	if h.busy || h.off {
		return
	}
	tabs := h.tabMemo.tabsOf(sel.State.Snapshot)
	wait := hdsLeadEvery
	if tabs != h.tabs {
		wait = 0
		if !h.at.IsZero() {
			wait = hdsSwarmSoon
		}
	}
	if time.Since(h.at) < wait {
		return
	}
	if h.be == nil {
		base := bdRemoteBase(sel.Host.ID)
		if base == "" {
			return
		}
		h.be = &herdr.Backend{HostID: sel.Host.ID, Base: base, HTTP: &http.Client{Timeout: 30 * time.Second}}
	}
	h.busy, h.tabs = true, tabs
	be, parent := h.be, a.ctx
	if parent == nil {
		parent = context.Background()
	}
	soon := wait == hdsSwarmSoon
	go func() {
		if soon {
			time.Sleep(hdsSwarmSoon)
		}
		ctx, cancel := context.WithTimeout(parent, 20*time.Second)
		defer cancel()
		r, err := be.Get(ctx, "/api/lead/all")
		a.update(func() {
			h.busy, h.at = false, time.Now()
			switch {
			case err != nil:
			case r.Status == 404:
				h.off = true // an Alma without leads
			case r.OK:
				if all, ok := hdsParseLeadAll(r.Raw); ok {
					h.all = all
				}
			}
		})
		time.AfterFunc(hdsLeadEvery+time.Second, func() { a.update(func() {}) })
	}()
}

// hdsParseLeadAll reads GET /api/lead/all: {leads: [LeadSummary]}, by ref.
func hdsParseLeadAll(raw []byte) (map[string]api.LeadSummary, bool) {
	var out struct {
		Leads []api.LeadSummary `json:"leads"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, false
	}
	all := make(map[string]api.LeadSummary, len(out.Leads))
	for _, l := range out.Leads {
		if l.Ref != "" {
			all[l.Ref] = l
		}
	}
	return all, true
}

// hdsRemoteLeadTeams is hostID's own leads (from that computer's GET
// /api/lead/all) as teams of panes there. Its refs name its own chats
// herdr:<pane>, which here are hostID's; a ref naming another computer
// (herdr:<id>/<pane>) is not a chat of hostID's and is left out.
func hdsRemoteLeadTeams(all map[string]api.LeadSummary, hostID string) []hdsSwarmTeam {
	if len(all) == 0 || hostID == "" || hostID == herdr.LocalHostID {
		return nil
	}
	return hdsLeadTeams(all, herdr.LocalHostID)
}

// hdsRemoteLeadTeamsOf is the teams of the selected computer's own leads,
// when it is another computer and they have been read.
func (a *App) hdsRemoteLeadTeamsOf(sel hdsSel) []hdsSwarmTeam {
	if sel.Host == nil || a.hds.leadHosts == nil {
		return nil
	}
	h := a.hds.leadHosts[sel.Host.ID]
	if h == nil {
		return nil
	}
	return hdsRemoteLeadTeams(h.all, sel.Host.ID)
}
