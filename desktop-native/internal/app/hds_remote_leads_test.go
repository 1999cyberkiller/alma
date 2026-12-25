package app

import (
	"reflect"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// bot@telestargate: a lead started on a Mac mini (`astra-app lead spawn` in one
// of its own herdr chats) is only in the Mac mini's leads.json. Its refs
// there are herdr:<pane>; a Mac viewing the Mac mini reads them from the
// Mac mini's GET /api/lead/all and nests them under the lead's row, as
// the Mac mini itself does.
func TestHdsRemoteLeadTeams(t *testing.T) {
	all, ok := hdsParseLeadAll([]byte(`{"leads":[
		{"ref":"herdr:hc:t3","children":["herdr:hc:t4","herdr:hc:t5","herdr:0123456789abcdef/hc:t9","alma:th1"]},
		{"ref":"herdr:0123456789abcdef/hc:t1","children":["herdr:0123456789abcdef/hc:t2"]},
		{"ref":"alma:lead1","children":["herdr:hc:t6"]}
	]}`))
	if !ok {
		t.Fatal("parse")
	}
	teams := hdsRemoteLeadTeams(all, "macmini")
	want := []hdsSwarmTeam{{Lead: "hc:t3", Panes: []string{"hc:t4", "hc:t5"}}}
	if !reflect.DeepEqual(teams, want) {
		t.Fatalf("teams = %+v, want %+v", teams, want)
	}
	if got := hdsRemoteLeadTeams(all, herdr.LocalHostID); got != nil {
		t.Fatalf("this computer's own leads come from leadHub, got %+v", got)
	}
	// The teams nest the panes: their tabs go under the lead's tab.
	snap := herdr.Snapshot{Panes: []herdr.Pane{{ID: "hc:t3", TabID: "tab-lead"}, {ID: "hc:t4", TabID: "tab-a"}, {ID: "hc:t5", TabID: "tab-b"}}}
	under := hdsSwarmUnder(snap, teams)
	if under["tab-a"] != "tab-lead" || under["tab-b"] != "tab-lead" {
		t.Fatalf("under = %v", under)
	}
}

func TestHdsParseLeadAllRejectsJunk(t *testing.T) {
	if _, ok := hdsParseLeadAll([]byte(`<html>`)); ok {
		t.Fatal("parsed junk")
	}
}
