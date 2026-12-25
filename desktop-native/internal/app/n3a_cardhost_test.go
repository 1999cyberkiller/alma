package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// A pane id repeats across computers: the card's chat is the one whose
// workspace carries the name the turn printed.
func TestN3aHoldsChat(t *testing.T) {
	snap := herdr.Snapshot{
		Workspaces: []herdr.Workspace{{ID: "w2", Label: "alma"}, {ID: "w3", Label: "Novel Console"}},
		Panes:      []herdr.Pane{{ID: "w2:p31", WorkspaceID: "w2"}, {ID: "w3:p1", WorkspaceID: "w3"}},
	}
	cases := []struct {
		ch   n3aHerdrChat
		want bool
	}{
		{n3aHerdrChat{paneID: "w3:p1", workspace: "Novel Console"}, true},
		{n3aHerdrChat{paneID: "w2:p31", workspace: "Novel Console"}, false},
		{n3aHerdrChat{paneID: "w9:p9", workspace: "alma"}, false},
		{n3aHerdrChat{paneID: "w2:p31", workspace: ""}, true},
	}
	for _, tc := range cases {
		if got := n3aHoldsChat(snap, tc.ch); got != tc.want {
			t.Errorf("n3aHoldsChat(%+v) = %v, want %v", tc.ch, got, tc.want)
		}
	}
}

// A card in a remote chat (the Alma side on the mbp, the Herdr side on
// This computer) looks on the mbp first: its Alma ran the turn, so its
// herdr holds the chat (Discord: pseudoyu, again after 0.4.546).
func TestN3aCardHostOrder(t *testing.T) {
	hs := herdr.HostsState{
		Ready:    true,
		Selected: herdr.LocalHostID,
		Hosts: []herdr.Host{
			{ID: herdr.LocalHostID},
			{ID: "mbp", Remote: true},
			{ID: "nas", Remote: true},
		},
	}
	running := func(id string) bool { return id == "nas" }
	got := n3aCardHostOrder("mbp", hs, running)
	want := []string{"mbp", herdr.LocalHostID, "nas"}
	if len(got) != len(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
	hs.Selected = "nas"
	got = n3aCardHostOrder(herdr.LocalHostID, hs, running)
	want = []string{herdr.LocalHostID, "nas"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

// A remote chat has no herdr registry of its own: its card falls back to
// the computer the chat is on, never This computer.
func TestN3aCardHostRemoteChatWithoutRegistry(t *testing.T) {
	root := New()
	kid := New()
	kid.rc.parent = root
	kid.rc.host = "mbp"
	host, st := kid.n3aCardHost(n3aHerdrChat{paneID: "w3:p1", workspace: "Novel Console"})
	if host != "mbp" || st != nil {
		t.Fatalf("n3aCardHost = %q, %v; want mbp, nil", host, st)
	}
}

// A chat whose pane a live herdr no longer lists is closed, even when that
// herdr lists no panes at all: `astra-app herdr close` shut the workspace the
// turn had opened with its last chat, and the card still said "New herdr
// chat" and opened an empty Agents side (Discord: Lifesign).
func TestN3aChatGone(t *testing.T) {
	pane := &herdr.Pane{ID: "w1:p1"}
	cases := []struct {
		name string
		st   *herdr.State
		pane *herdr.Pane
		want bool
	}{
		{"no state yet", nil, nil, false},
		{"listed", &herdr.State{Live: true, HerdrOnline: true, Snapshot: herdr.Snapshot{Panes: []herdr.Pane{*pane}}}, pane, false},
		{"others listed", &herdr.State{Live: true, HerdrOnline: true, Snapshot: herdr.Snapshot{Panes: []herdr.Pane{{ID: "w2:p1"}}}}, nil, true},
		{"herdr empty", &herdr.State{Live: true, HerdrOnline: true}, nil, true},
		{"not live yet", &herdr.State{HerdrOnline: true}, nil, false},
		{"herdr offline", &herdr.State{Live: true}, nil, false},
	}
	for _, tc := range cases {
		if got := n3aChatGone(tc.st, tc.pane); got != tc.want {
			t.Errorf("%s: n3aChatGone = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// An alert's click says the chat closed only on a herdr that is up and
// doesn't list the pane; before the computer has answered it opens as ever.
func TestHdsAlertGoneWaitsForHerdr(t *testing.T) {
	a := &App{}
	path := herdr.PaneRoute(herdr.LocalHostID, "w1:p1")
	if a.hdsAlertGone(path) {
		t.Fatal("no registry: gone")
	}
	a.hds.reg = herdr.NewRegistry("http://127.0.0.1:1", hdmRemote(), hdsPrefs{})
	if a.hdsAlertGone(path) {
		t.Fatal("herdr not answered yet: gone")
	}
	if a.hdsAlertGone("/agents") {
		t.Fatal("no pane in the path: gone")
	}
}
