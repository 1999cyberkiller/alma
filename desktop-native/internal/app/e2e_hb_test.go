//go:build e2e

package app

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The other Quick Chat e2e tests send without a capture on a machine with
// no Accessibility trust, where the server would ping for the permission
// modal on every send; keep it out of their shots. TestE2EHbChip turns it
// back on.
func init() { hbAutoModal = false }

// TestE2EHbChip: the Hummingbird capture flow with a fake probe (front app,
// traversal, icon), the chip included and excluded, the placeholder, the
// payload, and the Accessibility modal (idle, opening, dismissed, closed on
// grant); light and dark.
func TestE2EHbChip(t *testing.T) {
	base := qwE2ESeed(t)
	p := &pump{ch: make(chan func(), 4096)}
	main := New()
	main.post = p.post
	main.Connect(base)
	defer main.Close()

	child := New()
	child.post = p.post
	child.qw.quick = true
	child.qw.parent = main
	child.sidebarShown = false
	main.qw.qc = &qwQc{app: child}
	tt := ui.NewTester(child.qwQcView, 600, 400)
	tt.SetScale(2)
	child.Connect(base)
	defer child.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool {
		return child.connected && main.connected && len(child.models) > 0 && child.settingsTree != nil
	})
	settle := func(d time.Duration) {
		end := time.Now().Add(d)
		for virt := time.Duration(0); time.Now().Before(end) || virt < d; virt += 8 * time.Millisecond {
			select {
			case fn := <-p.ch:
				fn()
			default:
			}
			tt.Advance(8 * time.Millisecond)
			tt.Frame()
		}
	}
	child.qwQcNewChat()
	settle(300 * time.Millisecond)

	saved := []any{hbFrontFn, hbTraverseFn, hbIconFn, hbAXGranted, hbRequestAX, hbPollEvery, hbAutoModal}
	defer func() {
		hbFrontFn = saved[0].(func(int) *hbFrontApp)
		hbTraverseFn = saved[1].(func(int, string, string) *hbTraversal)
		hbIconFn = saved[2].(func(string) ui.ImageSource)
		hbAXGranted = saved[3].(func() bool)
		hbRequestAX = saved[4].(func())
		hbPollEvery = saved[5].(time.Duration)
		hbAutoModal = saved[6].(bool)
		hbReset()
	}()
	s := func(v string) *string { return &v }
	pid := 4242
	hbFrontFn = func(int) *hbFrontApp {
		return &hbFrontApp{Pid: &pid, AppName: s("Safari"), BundleID: s("com.apple.Safari"), AppPath: s("/Applications/Safari.app"),
			WindowTitle: s("SwiftUI | Apple Developer Documentation"), URL: s("https://developer.apple.com/documentation/swiftui"),
			FocusedElement: &hbFocused{TextSelection: s("struct ContentView: View { var body: some View { Text(\"Hello\") } }")}}
	}
	travCalls := atomic.Int32{}
	hbTraverseFn = func(gotPid int, bundle, u string) *hbTraversal {
		travCalls.Add(1)
		if gotPid != pid || bundle != "com.apple.Safari" || u == "" {
			t.Errorf("traverse(%d, %q, %q)", gotPid, bundle, u)
		}
		return &hbTraversal{Pid: pid, Content: "SwiftUI\nDeclare the user interface and behavior for your app.", Source: "ax"}
	}
	hbIconFn = func(path string) ui.ImageSource {
		// The real NSWorkspace icon when this machine has one.
		if img := hbAppIconOS(path); img != nil {
			return img
		}
		return theme.AlmaIcon()
	}
	hbReset()

	// Capture, then show.
	shown := atomic.Bool{}
	main.hbCaptureThen(func() { shown.Store(true) })
	p.until(t, "capture", 10*time.Second, tt, func() bool {
		f, tr, icon, _ := hbSnapshot()
		return shown.Load() && f != nil && tr != nil && icon != nil
	})
	settle(300 * time.Millisecond)
	if travCalls.Load() != 1 {
		t.Errorf("traverse calls: %d", travCalls.Load())
	}
	for _, want := range []string{"Safari", "· developer.apple.com", "·✓", "“struct ContentView: View { var body: some View { Text(\"Hello\") } }”"} {
		if !tt.HasText(want) {
			t.Errorf("chip missing %q: %v", want, tt.Texts())
		}
	}
	if got := child.hbPlaceholder("x"); got != "Chat with Safari…" {
		t.Errorf("placeholder: %q", got)
	}
	m := map[string]any{}
	child.hbPayload("generate_response", m)
	if hc, ok := m["hummingbirdContext"].(map[string]any); !ok || hc["frontApp"] == nil || hc["traversal"] == nil {
		t.Errorf("payload: %v", m)
	}

	for _, scheme := range []string{"light", "dark"} {
		tt.SetDark(scheme == "dark")
		tt.Move(300, 100)
		settle(300 * time.Millisecond)
		shot(t, tt, scheme+"-hb-chip")
		if err := tt.Click("Exclude app context"); err != nil {
			t.Fatal(err)
		}
		tt.Move(300, 100)
		settle(300 * time.Millisecond)
		if _, _, _, inc := hbSnapshot(); inc {
			t.Error("still included")
		}
		if got := child.hbPlaceholder("x"); got != "x" {
			t.Errorf("excluded placeholder: %q", got)
		}
		shot(t, tt, scheme+"-hb-chip-excluded")
		if err := tt.Click("Include app context"); err != nil {
			t.Fatal(err)
		}
		settle(200 * time.Millisecond)
	}

	// Own app frontmost: no chip.
	hbFrontFn = func(int) *hbFrontApp {
		return &hbFrontApp{AppName: s("Alma"), BundleID: s("me.cyberkiller1999.astra.desk")}
	}
	shown.Store(false)
	main.hbCaptureThen(func() { shown.Store(true) })
	p.until(t, "own-app capture", 5*time.Second, tt, func() bool { f, _, _, _ := hbSnapshot(); return shown.Load() && f == nil })
	settle(200 * time.Millisecond)
	if tt.HasText("Safari") {
		t.Error("chip shown for Alma itself")
	}

	// Nothing captured, no Accessibility trust: the modal.
	granted := atomic.Bool{}
	hbAXGranted = granted.Load
	requested := atomic.Int32{}
	hbRequestAX = func() { requested.Add(1) }
	hbPollEvery = time.Hour
	hbAutoModal = true
	hbReset()
	hbQc.front = &hbFrontApp{PermissionDenied: true}
	child.hbPayload("generate_response", map[string]any{})
	for _, scheme := range []string{"light", "dark"} {
		tt.SetDark(scheme == "dark")
		tt.Move(1, 1)
		settle(300 * time.Millisecond)
		if !tt.HasText("Enable QuickChat Live Context") || !tt.HasText("Allow") {
			t.Fatalf("modal not shown: %v", tt.Texts())
		}
		shot(t, tt, scheme+"-hb-modal")
	}
	if err := tt.Click("Allow"); err != nil {
		t.Fatal(err)
	}
	settle(300 * time.Millisecond)
	if requested.Load() != 1 || !tt.HasText("Opening…") {
		t.Errorf("allow: requested=%d texts=%v", requested.Load(), tt.Texts())
	}
	shot(t, tt, "dark-hb-modal-opening")
	tt.SetDark(false)
	settle(200 * time.Millisecond)
	shot(t, tt, "light-hb-modal-opening")
	if err := tt.Click("Maybe later"); err != nil {
		t.Fatal(err)
	}
	settle(200 * time.Millisecond)
	if tt.HasText("Enable QuickChat Live Context") {
		t.Error("Maybe later did not close the modal")
	}

	// Granted while open: the status poll closes it.
	hbPollEvery = 50 * time.Millisecond
	hbReset()
	child.hbShowAxModal()
	settle(200 * time.Millisecond)
	if !tt.HasText("Enable QuickChat Live Context") {
		t.Fatal("modal did not reopen")
	}
	granted.Store(true)
	p.until(t, "grant closes", 5*time.Second, tt, func() bool { return !tt.HasText("Enable QuickChat Live Context") })
}
