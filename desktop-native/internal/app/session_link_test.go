package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestSessionLinkParse(t *testing.T) {
	cases := []struct {
		in, id, slot string
		ok           bool
	}{
		{"alma://thread/abc", "abc", "", true},
		{"astra-app://thread/abc", "abc", "", true},
		{"  alma://thread/abc/\n", "abc", "", true},
		{"ALMA://thread/a%20b%2Fc", "a b/c", "", true},
		{"alma://thread/abc/message/s1", "abc", "s1", true},
		{"alma://thread/", "", "", false},
		{"alma://thread/abc/message/", "", "", false},
		{"alma://thread/abc/other/s1", "", "", false},
		{"alma://file/abc", "", "", false},
		{"alma://new?prompt=x", "", "", false},
		{"https://thread/abc", "", "", false},
		{"see alma://thread/abc", "", "", false},
		{"@[T](alma://thread/abc)", "", "", false},
	}
	for _, c := range cases {
		id, slot, ok := sessionLinkParse(c.in)
		if id != c.id || slot != c.slot || ok != c.ok {
			t.Errorf("%q: %q %q %v, want %q %q %v", c.in, id, slot, ok, c.id, c.slot, c.ok)
		}
	}
	if id, _, ok := sessionLinkParse(sessionLink("a b(c)")); !ok || id != "a b(c)" {
		t.Fatalf("round trip: %q %v", id, ok)
	}
}

// Opened from outside, the link brings the conversation up; a message's
// link scrolls to the message.
func TestSessionLinkOpen(t *testing.T) {
	a := New()
	a.threads = []api.Thread{{ID: "t1", Title: "One"}, {ID: "t2", Title: "Two"}}
	a.menusDeliverLink("alma://thread/t1")
	if a.current != "t1" {
		t.Fatalf("current = %q, want t1", a.current)
	}
	a.menusDeliverLink("alma://thread/t2/message/m9")
	if a.current != "t2" {
		t.Fatalf("current = %q, want t2", a.current)
	}
	if j := a.srcS().jump; j == nil || j.thread != "t2" || j.msg != "m9" {
		t.Fatalf("jump = %+v", j)
	}
	a.menusDeliverLink("alma://chat/new")
	if a.current != "" {
		t.Fatalf("other links still route: current = %q", a.current)
	}
}

// Pasted on its own into a composer, a conversation's link goes in as the
// conversation's reference; anything else is text as before.
func TestSessionLinkPaste(t *testing.T) {
	a := New()
	a.threads = []api.Thread{{ID: "t1", Title: "Plan the trip"}}
	a.cmp.caret = -1
	a.draft["k"] = "look at "
	if !a.sessionLinkPaste("k", sessionLink("t1")) { // what Copy Link put on the clipboard
		t.Fatal("the link stayed text")
	}
	if got := a.draft["k"]; got != "look at @Plan the trip " {
		t.Fatalf("draft = %q", got)
	}
	if m := a.cmpRefMaterialize("k", a.draft["k"]); m != "look at @[Plan the trip](alma://thread/t1) " {
		t.Fatalf("sent as %q", m)
	}
	a.draft["m"] = ""
	if !a.sessionLinkPaste("m", "alma://thread/t1/message/s1") {
		t.Fatal("a message's link stayed text")
	}
	if m := a.cmpRefMaterialize("m", a.draft["m"]); m != "@[Plan the trip](alma://thread/t1/message/s1) " {
		t.Fatalf("message link sent as %q", m)
	}
	for _, s := range []string{"alma://thread/unknown", "hello", "alma://thread/t1 and more"} {
		if a.sessionLinkPaste("x", s) {
			t.Errorf("%q became a reference", s)
		}
	}
}
