//go:build e2e

package app

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The sample plugin (br-sample, installed by the runner before the server
// starts) puts "BR ready" on the status bar; its command br-sample.greet
// asks for a name (input box), a colour (quick pick) and a confirmation,
// writing each answer it receives back onto the status bar item, then
// shows a success notification.

func brPlE2EStatus() string {
	for _, it := range qwPlItems {
		if it.PluginID == "br-sample" {
			return it.Text
		}
	}
	return ""
}

func brPlE2EClick(t *testing.T, tt *ui.Tester, s string) {
	t.Helper()
	if err := tt.Click(s); err != nil {
		t.Fatalf("click %q: %v (texts %v)", s, err, tt.Texts())
	}
}

// brPlE2EReset clears the package-level modal and status bar state.
func brPlE2EReset(t *testing.T) {
	reset := func() {
		qwPlInput, qwPlPick, qwPlConfirm = qwPlInputState{}, qwPlPickState{}, qwPlConfirmState{}
		qwPlItems = nil
	}
	reset()
	t.Cleanup(reset)
}

// TestE2EBrPlChannel: the status bar item arrives over /ws/plugins;
// clicking it runs the command, whose input box, quick pick and confirm
// show natively and whose answers reach the plugin; light, then in dark
// the REST execute-command path with a cancelled input box.
func TestE2EBrPlChannel(t *testing.T) {
	base := qwE2ESeed(t)
	brPlE2EReset(t)
	c := api.NewClient(base)
	ctx := context.Background()
	host, err := c.BrPlUIHost(ctx)
	if err != nil {
		t.Skipf("ui-host probe: %v (server-patches/plugins-channel.patch)", err)
	}
	if host.Version < 1 || host.Socket != "/ws/plugins" {
		t.Fatalf("ui-host: %+v", host)
	}
	// The fixture (testdata/plugins/br-sample, copied into the sandbox's
	// ~/.config/astra-app/plugins by the runner) activates after the server is
	// up: wait for its command.
	var cmds []api.BrPlCommand
	found := false
	for deadline := time.Now().Add(15 * time.Second); !found && time.Now().Before(deadline); {
		if cmds, err = c.BrPlCommands(ctx); err != nil {
			t.Fatal(err)
		}
		for _, cmd := range cmds {
			found = found || (cmd.ID == "br-sample.greet" && cmd.PluginID == "br-sample")
		}
		if !found {
			time.Sleep(200 * time.Millisecond)
		}
	}
	if !found {
		t.Fatalf("br-sample.greet not in /api/plugins/commands: %+v", cmds)
	}

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.View, 1280, 800)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool { return a.connected && len(a.models) > 0 && a.defaultModel != "" })
	a.send("Say hi") // the status bar sits in a thread's composer
	qwE2EWaitReply(t, a, p, tt)

	p.until(t, "status bar item", 10*time.Second, tt, func() bool { return brPlE2EStatus() == "BR ready" && tt.HasText("BR ready") })
	tt.Advance(300 * time.Millisecond)
	shot(t, tt, "light-br-pl-statusbar")

	// Click → POST /api/plugins/statusbar/execute → input box.
	brPlE2EClick(t, tt, "BR ready")
	p.until(t, "input box", 10*time.Second, tt, func() bool { return qwPlInput.req != nil && tt.HasText("Who should BR greet?") })
	tt.Advance(400 * time.Millisecond)
	shot(t, tt, "light-br-pl-input")
	tt.Type("Ada")
	tt.Frame()
	shot(t, tt, "light-br-pl-input-typed")
	tt.Key(0, ui.KeyEnter)

	// The plugin got "Ada" (it writes it on the item), then asks a colour.
	p.until(t, "plugin received the name", 10*time.Second, tt, func() bool { return brPlE2EStatus() == "Hello Ada" })
	p.until(t, "quick pick", 10*time.Second, tt, func() bool { return qwPlPick.req != nil && tt.HasText("Green") })
	tt.Advance(400 * time.Millisecond)
	if r, ok := tt.Find("Green"); ok {
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Advance(200 * time.Millisecond)
	}
	shot(t, tt, "light-br-pl-pick")
	brPlE2EClick(t, tt, "Green")

	p.until(t, "plugin received the pick", 10*time.Second, tt, func() bool { return brPlE2EStatus() == "Hello Ada · green" })
	p.until(t, "confirm", 10*time.Second, tt, func() bool { return qwPlConfirm.req != nil && tt.HasText("Greet Ada in green?") })
	tt.Advance(400 * time.Millisecond)
	shot(t, tt, "light-br-pl-confirm")
	brPlE2EClick(t, tt, "Greet")

	p.until(t, "plugin received the confirm", 10*time.Second, tt, func() bool { return brPlE2EStatus() == "Hello Ada · green · yes" })
	p.until(t, "notification", 10*time.Second, tt, func() bool { return tt.HasText("Greeted Ada") })
	tt.Advance(600 * time.Millisecond)
	shot(t, tt, "light-br-pl-done")
	if !tt.HasText("Hello Ada · green · yes") {
		t.Errorf("status bar text not rendered: %v", tt.Texts())
	}

	// Dark: POST /api/plugins/execute-command (waits for the result), and
	// Escape cancels the input box: the plugin gets undefined.
	tt.SetDark(true)
	tt.Advance(600 * time.Millisecond)
	shot(t, tt, "dark-br-pl-statusbar")
	type res struct {
		v   any
		err error
	}
	done := make(chan res, 1)
	go func() {
		v, err := c.BrPlExecuteCommand(ctx, "br-sample.greet", nil, false)
		done <- res{v, err}
	}()
	p.until(t, "input box (dark)", 10*time.Second, tt, func() bool { return qwPlInput.req != nil && tt.HasText("Who should BR greet?") })
	tt.Advance(400 * time.Millisecond)
	tt.Type("Grace")
	tt.Frame()
	shot(t, tt, "dark-br-pl-input")
	tt.Key(0, ui.KeyEscape)
	p.until(t, "plugin received the cancel", 10*time.Second, tt, func() bool { return brPlE2EStatus() == "BR cancelled" })
	select {
	case r := <-done:
		if r.err != nil || r.v != "cancelled" {
			t.Errorf("execute-command result = %v, %v; want cancelled", r.v, r.err)
		}
	case <-time.After(10 * time.Second):
		t.Error("execute-command did not return")
	}
	tt.Advance(600 * time.Millisecond)
	shot(t, tt, "dark-br-pl-cancelled")

	// Dark pick and confirm, through the detached REST path.
	if _, err := c.BrPlExecuteCommand(ctx, "br-sample.greet", nil, true); err != nil {
		t.Fatal(err)
	}
	p.until(t, "input box (dark 2)", 10*time.Second, tt, func() bool { return qwPlInput.req != nil })
	tt.Advance(400 * time.Millisecond)
	tt.Type("Lin")
	tt.Key(0, ui.KeyEnter)
	p.until(t, "quick pick (dark)", 10*time.Second, tt, func() bool { return qwPlPick.req != nil && tt.HasText("Blue") })
	tt.Advance(400 * time.Millisecond)
	shot(t, tt, "dark-br-pl-pick")
	brPlE2EClick(t, tt, "Blue")
	p.until(t, "confirm (dark)", 10*time.Second, tt, func() bool { return qwPlConfirm.req != nil && tt.HasText("Greet Lin in blue?") })
	tt.Advance(400 * time.Millisecond)
	shot(t, tt, "dark-br-pl-confirm")
	brPlE2EClick(t, tt, "Skip")
	p.until(t, "plugin received the skip", 10*time.Second, tt, func() bool { return brPlE2EStatus() == "Hello Lin · blue · no" })
	tt.Advance(600 * time.Millisecond)
	shot(t, tt, "dark-br-pl-done")
}

// TestE2EBrPlUnknownCommand: execute-command answers 404 for a command
// nobody registered, and respond reports a settled/unknown request.
func TestE2EBrPlUnknownCommand(t *testing.T) {
	base := qwE2ESeed(t)
	c := api.NewClient(base)
	ctx := context.Background()
	if _, err := c.BrPlUIHost(ctx); err != nil {
		t.Skipf("ui-host probe: %v (server-patches/plugins-channel.patch)", err)
	}
	_, err := c.BrPlExecuteCommand(ctx, "nobody.nothing", nil, false)
	if e, ok := err.(*api.Error); !ok || e.Status != 404 {
		t.Errorf("unknown command: %v", err)
	}
	ok, err := c.BrPlRespond(ctx, "no-such-request", "x")
	if err != nil || ok {
		t.Errorf("respond unknown = %v, %v", ok, err)
	}
}
