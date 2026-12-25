package linuxnotify

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/yetone/alma/server-go/internal/macnotify"
)

func notifyMsg(appName string, replacesID uint32, icon, summary, body string, hints map[string]dbus.Variant) *dbus.Message {
	if hints == nil {
		hints = map[string]dbus.Variant{}
	}
	return &dbus.Message{
		Type: dbus.TypeMethodCall,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath:        dbus.MakeVariant(dbus.ObjectPath("/org/freedesktop/Notifications")),
			dbus.FieldInterface:   dbus.MakeVariant("org.freedesktop.Notifications"),
			dbus.FieldMember:      dbus.MakeVariant("Notify"),
			dbus.FieldDestination: dbus.MakeVariant("org.freedesktop.Notifications"),
			dbus.FieldSender:      dbus.MakeVariant(":1.42"),
		},
		Body: []any{appName, replacesID, icon, summary, body, []string{}, hints, int32(-1)},
	}
}

func TestDecodeMessageFreedesktopAndGTK(t *testing.T) {
	msg := notifyMsg("Slack", 7, "slack", "Amy", "<b>Lunch?</b>", map[string]dbus.Variant{
		"desktop-entry":                   dbus.MakeVariant("com.slack.Slack.desktop"),
		"category":                        dbus.MakeVariant("im.received"),
		"transient":                       dbus.MakeVariant(false),
		"x-canonical-private-synchronous": dbus.MakeVariant("slack-chat"),
		"value":                           dbus.MakeVariant(int32(50)),
	})
	raw, ok := DecodeMessage(msg)
	if !ok {
		t.Fatal("expected DecodeMessage ok")
	}
	if raw.AppName != "Slack" || raw.DesktopEntry != "com.slack.Slack" || raw.ReplacesID != 7 ||
		raw.Summary != "Amy" || raw.Body != "<b>Lunch?</b>" || raw.Category != "im.received" ||
		raw.SyncTag != "slack-chat" || !raw.HasValue || raw.Sender != ":1.42" {
		t.Fatalf("unexpected raw: %+v", raw)
	}

	// Interface header omitted (valid per D-Bus spec); path matches.
	noIface := notifyMsg("Discord", 0, "", "Bob", "Ping", nil)
	delete(noIface.Headers, dbus.FieldInterface)
	delete(noIface.Headers, dbus.FieldDestination)
	if r, ok := DecodeMessage(noIface); !ok || r.AppName != "Discord" || r.Body != "Ping" {
		t.Fatalf("no-interface Notify failed: ok=%v %+v", ok, r)
	}

	// Non-method-call or unrelated member ignored.
	reply := notifyMsg("Slack", 0, "", "a", "b", nil)
	reply.Type = dbus.TypeMethodReply
	if _, ok := DecodeMessage(reply); ok {
		t.Fatal("method reply should be ignored")
	}
	other := notifyMsg("Slack", 0, "", "a", "b", nil)
	other.Headers[dbus.FieldMember] = dbus.MakeVariant("CloseNotification")
	if _, ok := DecodeMessage(other); ok {
		t.Fatal("CloseNotification should be ignored")
	}

	// GTK org.gtk.Notifications.AddNotification.
	gtkMsg := &dbus.Message{
		Type: dbus.TypeMethodCall,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldPath:      dbus.MakeVariant(dbus.ObjectPath("/org/gtk/Notifications")),
			dbus.FieldInterface: dbus.MakeVariant("org.gtk.Notifications"),
			dbus.FieldMember:    dbus.MakeVariant("AddNotification"),
			dbus.FieldSender:    dbus.MakeVariant(":1.99"),
		},
		Body: []any{
			"org.gnome.Geary.desktop",
			"mail-123",
			map[string]dbus.Variant{
				"title":    dbus.MakeVariant("Alice"),
				"body":     dbus.MakeVariant("Invoice attached"),
				"category": dbus.MakeVariant("email.arrived"),
			},
		},
	}
	gtkRaw, ok := DecodeMessage(gtkMsg)
	if !ok {
		t.Fatal("expected GTK AddNotification ok")
	}
	if gtkRaw.DesktopEntry != "org.gnome.Geary" || gtkRaw.NotifID != "mail-123" ||
		gtkRaw.Summary != "Alice" || gtkRaw.Body != "Invoice attached" || gtkRaw.Category != "email.arrived" {
		t.Fatalf("unexpected gtkRaw: %+v", gtkRaw)
	}
}

func TestStripMarkup(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"<b>Alice</b>: <i>hello</i> &amp; welcome", "Alice: hello & welcome"},
		{"Line 1<br/>Line 2<p>Line 3</p>", "Line 1\nLine 2Line 3"},
		{`Check <a href="https://example.com">PR #42</a>`, "Check PR #42"},
		{`Status: <img src="ok.png" alt="[ok]"/> ready`, "Status: [ok] ready"},
		{"a < b && c > d", "a < b && c > d"},
		{"  hello&nbsp;world  \r\n\r\n\r\nnext ", "hello world  \n\nnext"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := StripMarkup(tc.in); got != tc.want {
			t.Errorf("StripMarkup(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestIsOwnAppAndSystemFiltering(t *testing.T) {
	own := []RawNotification{
		{AppName: "Astra"},
		{AppName: "astra-app"},
		{AppName: "Alma"},
		{AppName: "alma"},
		{AppName: "Alma Desktop"},
		{AppName: "alma-server"},
		{DesktopEntry: "alma.desktop"},
		{DesktopEntry: "me.cyberkiller1999.astra.desk"},
		{DesktopEntry: "me.yetone.alma.desktop"},
		{AppIcon: "/usr/share/icons/hicolor/256x256/apps/alma.png"},
		{DesktopEntry: "com.github.electron"},
	}
	for _, r := range own {
		if !IsOwnApp(r) || !IsSystemNotification(r) {
			t.Errorf("expected own app filtered: %+v", r)
		}
	}

	sys := []RawNotification{
		{AppName: "NetworkManager", Summary: "Connected"},
		{AppName: "nm-applet", Summary: "Wi-Fi"},
		{AppName: "blueman", Summary: "Bluetooth connected"},
		{AppName: "udiskie", Summary: "Mounted USB"},
		{AppName: "power-profiles-daemon", Summary: "Balanced"},
		{DesktopEntry: "org.freedesktop.UPower", Summary: "Battery"},
		{AppName: "swayosd", Summary: "Volume 50%"},
		{AppName: "flameshot", Summary: "Screenshot saved"},
		{AppName: "fcitx5", Summary: "Input method"},
		{AppName: "notify-send", SyncTag: "volume", Summary: "Volume 80%"},
		{AppName: "notify-send", SyncTag: "brightness-osd", Summary: "Brightness 60%"},
		{AppName: "notify-send", SyncTag: "custom-slider", HasValue: true, Summary: "50%"},
		{AppName: "notify-send", Transient: true, HasValue: true, Summary: "50%"},
		{AppName: "SomeApp", Category: "device.added", Summary: "USB"},
		{AppName: "SomeApp", Category: "network.connected", Summary: "eth0"},
	}
	for _, r := range sys {
		if !IsSystemNotification(r) {
			t.Errorf("expected system notification filtered: %+v", r)
		}
	}

	keep := []RawNotification{
		{AppName: "Almanac", Summary: "Meeting"},
		{AppName: "Slack", DesktopEntry: "slack", Summary: "Amy", Body: "Deploy red"},
		{AppName: "Discord", DesktopEntry: "com.discordapp.Discord", Summary: "Bob", Body: "@you"},
		{AppName: "Telegram Desktop", DesktopEntry: "org.telegram.desktop", Summary: "Mom", Body: "Call me"},
		{AppName: "WeChat", Summary: "Boss", Body: "Urgent"},
		{AppName: "Thunderbird", DesktopEntry: "org.mozilla.thunderbird", Summary: "New mail"},
		{AppName: "Firefox", DesktopEntry: "firefox", Summary: "GitHub"},
		{AppName: "notify-send", Summary: "CI", Body: "Build failed on main"},
		// Non-OSD synchronous tag without value hint stays eligible.
		{AppName: "ChatApp", SyncTag: "chat-room-1", Summary: "Alice", Body: "Ping"},
	}
	for _, r := range keep {
		if IsOwnApp(r) || IsSystemNotification(r) {
			t.Errorf("expected user notification kept: %+v", r)
		}
	}
}

func TestAppIDAppNameAndNormalize(t *testing.T) {
	cases := []struct {
		raw      RawNotification
		wantID   string
		wantName string
	}{
		{RawNotification{AppName: "Telegram Desktop", DesktopEntry: "org.telegram.desktop"}, "org.telegram.desktop", "Telegram"},
		{RawNotification{AppName: "Telegram Desktop", DesktopEntry: "org.telegram.desktop.desktop"}, "org.telegram.desktop", "Telegram"},
		{RawNotification{AppName: "Bitwarden", DesktopEntry: "com.bitwarden.desktop"}, "com.bitwarden.desktop", "Bitwarden"},
		{RawNotification{AppName: "Discord", DesktopEntry: "com.discordapp.Discord"}, "com.discordapp.discord", "Discord"},
		{RawNotification{AppName: "Google Chrome", DesktopEntry: "google-chrome"}, "google-chrome", "Chrome"},
		{RawNotification{AppName: "vesktop"}, "vesktop", "Vesktop"},
		{RawNotification{AppName: "WeChat"}, "wechat", "WeChat"},
		{RawNotification{AppName: "mytool"}, "mytool", "Mytool"},
		{RawNotification{AppIcon: "/usr/share/icons/thunderbird.png"}, "thunderbird", "Thunderbird"},
		{RawNotification{AppIcon: "dialog-information"}, "unknown", "Unknown"},
	}
	for _, tc := range cases {
		id := AppID(tc.raw)
		name := AppName(tc.raw, id)
		if id != tc.wantID || name != tc.wantName {
			t.Errorf("%+v: got (%q, %q), want (%q, %q)", tc.raw, id, name, tc.wantID, tc.wantName)
		}
	}

	// Empty summary promotes body to title; duplicate body cleared; empty rejected.
	n, ok := Normalize(RawNotification{AppName: "Slack", Summary: "", Body: "<b>Only body</b>"}, 1)
	if !ok || n.Title != "Only body" || n.Body != "" {
		t.Fatalf("body promotion: ok=%v %+v", ok, n)
	}
	n, ok = Normalize(RawNotification{AppName: "Slack", Summary: "Same", Body: "Same"}, 2)
	if !ok || n.Title != "Same" || n.Body != "" {
		t.Fatalf("duplicate body: ok=%v %+v", ok, n)
	}
	if _, ok := Normalize(RawNotification{AppName: "Slack", Summary: "  ", Body: "<b></b>"}, 3); ok {
		t.Fatal("empty after markup strip should be rejected")
	}
}

func TestSetupMonitorBecomeMonitorAndFallback(t *testing.T) {
	// BecomeMonitor succeeds (Arch/Omarchy dbus-broker path).
	var calls []string
	var gotRules []string
	var gotFlags uint32
	err := setupMonitor(func(method string, args ...any) error {
		calls = append(calls, method)
		if method == "org.freedesktop.DBus.Monitoring.BecomeMonitor" {
			gotRules = args[0].([]string)
			gotFlags = args[1].(uint32)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("BecomeMonitor failed: %v", err)
	}
	if !reflect.DeepEqual(calls, []string{"org.freedesktop.DBus.Monitoring.BecomeMonitor"}) || gotFlags != 0 || !reflect.DeepEqual(gotRules, monitorRules) {
		t.Fatalf("unexpected BecomeMonitor call: calls=%v rules=%v flags=%d", calls, gotRules, gotFlags)
	}

	// BecomeMonitor rejected -> falls back to AddMatch eavesdrop='true'.
	calls = nil
	var matchRules []string
	err = setupMonitor(func(method string, args ...any) error {
		calls = append(calls, method)
		if method == "org.freedesktop.DBus.Monitoring.BecomeMonitor" {
			return errors.New("UnknownInterface")
		}
		matchRules = append(matchRules, args[0].(string))
		return nil
	})
	if err != nil {
		t.Fatalf("AddMatch fallback failed: %v", err)
	}
	if len(matchRules) != len(monitorRules) {
		t.Fatalf("expected %d AddMatch rules, got %v", len(monitorRules), matchRules)
	}
	for i, r := range matchRules {
		if r != "eavesdrop='true',"+monitorRules[i] {
			t.Errorf("rule[%d] = %q", i, r)
		}
	}

	// Both fail -> surfaces combined error.
	err = setupMonitor(func(method string, _ ...any) error {
		return errors.New("denied:" + method)
	})
	if err == nil || !strings.Contains(err.Error(), "BecomeMonitor failed") || !strings.Contains(err.Error(), "AddMatch fallback failed") {
		t.Fatalf("unexpected combined error: %v", err)
	}
}

func TestSessionBusAddress(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/tmp/custom-bus")
	if addr, err := SessionBusAddress(); err != nil || addr != "unix:path=/tmp/custom-bus" {
		t.Fatalf("env addr: %q %v", addr, err)
	}

	// autolaunch: ignored; falls back to $XDG_RUNTIME_DIR/bus.
	rt := t.TempDir()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "autolaunch:")
	t.Setenv("XDG_RUNTIME_DIR", rt)
	busPath := filepath.Join(rt, "bus")
	if err := os.WriteFile(busPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if addr, err := SessionBusAddress(); err != nil || addr != "unix:path="+dbus.EscapeBusAddressValue(busPath) {
		t.Fatalf("xdg bus: %q %v", addr, err)
	}

	// dbus-session file fallback.
	_ = os.Remove(busPath)
	if err := os.WriteFile(filepath.Join(rt, "dbus-session"), []byte("DBUS_SESSION_BUS_ADDRESS='unix:abstract=/tmp/dbus-abc'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if addr, err := SessionBusAddress(); err != nil || addr != "unix:abstract=/tmp/dbus-abc" {
		t.Fatalf("dbus-session: %q %v", addr, err)
	}
}

type fakeMonitorConn struct {
	ch        chan RawNotification
	mu        sync.Mutex
	err       error
	closed    bool
	closeOnce sync.Once
}

func newFakeMonitorConn() *fakeMonitorConn {
	return &fakeMonitorConn{ch: make(chan RawNotification, 32)}
}

func (f *fakeMonitorConn) Messages() <-chan RawNotification { return f.ch }
func (f *fakeMonitorConn) Err() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.err
}
func (f *fakeMonitorConn) Close() error {
	f.closeOnce.Do(func() {
		f.mu.Lock()
		f.closed = true
		f.mu.Unlock()
		close(f.ch)
	})
	return nil
}
func (f *fakeMonitorConn) drop(err error) {
	f.mu.Lock()
	f.err = err
	f.mu.Unlock()
	_ = f.Close()
}
func (f *fakeMonitorConn) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func TestWatcherBatchingDedupeReplacesAndMute(t *testing.T) {
	mc := newFakeMonitorConn()
	var (
		mu      sync.Mutex
		batches []macnotify.Batch
		muted   = []string{"com.discordapp.discord"}
		seenCh  = make(chan struct{}, 16)
		batchCh = make(chan macnotify.Batch, 16)
	)
	w := &Watcher{
		Enabled:      func() bool { return true },
		Muted:        func() []string { return muted },
		OnBatch:      func(b macnotify.Batch) { mu.Lock(); batches = append(batches, b); mu.Unlock(); batchCh <- b },
		OnSeen:       func() { select { case seenCh <- struct{}{}: default: } },
		Connect:      func(context.Context) (MonitorConn, error) { return mc, nil },
		GOOS:         "linux",
		BatchWindow:  40 * time.Millisecond,
		DedupeWindow: 5 * time.Second,
		PollInterval: 50 * time.Millisecond,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()

	// Wait until connected.
	deadline := time.Now().Add(2 * time.Second)
	for w.Status() != StatusOK && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if w.Status() != StatusOK {
		t.Fatalf("status = %q", w.Status())
	}

	// Send a mix of notifications in one batch window:
	// 1. Two Slack messages -> batched into one Slack batch
	// 2. Rapid exact duplicate of Slack msg 1 -> deduped
	// 3. Telegram message with replaces_id=9 updated in-place -> coalesced to final text
	// 4. Alma own banner -> dropped completely (not in SeenApps)
	// 5. Volume OSD -> dropped completely (not in SeenApps)
	// 6. Muted Discord message -> recorded in SeenApps, NOT batched
	mc.ch <- RawNotification{AppName: "Slack", DesktopEntry: "slack", Summary: "Amy", Body: "<b>Lunch?</b>"}
	mc.ch <- RawNotification{AppName: "Slack", DesktopEntry: "slack", Summary: "Amy", Body: "Lunch?"} // duplicate
	mc.ch <- RawNotification{AppName: "Slack", DesktopEntry: "slack", Summary: "Bob", Body: "CI red"}
	mc.ch <- RawNotification{AppName: "Telegram Desktop", DesktopEntry: "org.telegram.desktop", ReplacesID: 9, Sender: ":1.10", Summary: "Mom", Body: "Typing..."}
	mc.ch <- RawNotification{AppName: "Telegram Desktop", DesktopEntry: "org.telegram.desktop", ReplacesID: 9, Sender: ":1.10", Summary: "Mom", Body: "Call me tonight"}
	mc.ch <- RawNotification{AppName: "Alma", Summary: "Alma", Body: "Self banner"}
	mc.ch <- RawNotification{AppName: "notify-send", SyncTag: "volume", Summary: "Volume 40%"}
	mc.ch <- RawNotification{AppName: "Discord", DesktopEntry: "com.discordapp.Discord", Summary: "General", Body: "Muted chatter"}

	var got []macnotify.Batch
	for len(got) < 2 {
		select {
		case b := <-batchCh:
			got = append(got, b)
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for batches, got %+v", got)
		}
	}
	// Ensure no unexpected 3rd batch (Discord was muted).
	select {
	case extra := <-batchCh:
		t.Fatalf("unexpected extra batch: %+v", extra)
	case <-time.After(80 * time.Millisecond):
	}

	byID := map[string]macnotify.Batch{}
	for _, b := range got {
		byID[b.BundleID] = b
	}
	sb, ok := byID["slack"]
	if !ok || sb.App != "Slack" || len(sb.Items) != 2 {
		t.Fatalf("slack batch: %+v", sb)
	}
	subj, txt, key := macnotify.BatchText(sb)
	if subj != "2 notifications" || txt != "- Amy: Lunch?\n- Bob: CI red" || key != "slack" {
		t.Fatalf("slack BatchText: %q %q %q", subj, txt, key)
	}

	tb, ok := byID["org.telegram.desktop"]
	if !ok || tb.App != "Telegram" || len(tb.Items) != 1 || tb.Items[0].Body != "Call me tonight" {
		t.Fatalf("telegram coalesced batch: %+v", tb)
	}

	// SeenApps should have slack (2), org.telegram.desktop (2 received), com.discordapp.discord (1),
	// and MUST NOT have Alma or volume OSD.
	apps := w.SeenApps(30)
	seenIDs := map[string]macnotify.SeenApp{}
	for _, a := range apps {
		seenIDs[a.BundleID] = a
	}
	if len(seenIDs) != 3 {
		t.Fatalf("seenApps = %+v", apps)
	}
	if seenIDs["slack"].Count != 2 || seenIDs["com.discordapp.discord"].Count != 1 || seenIDs["com.discordapp.discord"].App != "Discord" {
		t.Fatalf("unexpected counts: %+v", seenIDs)
	}
	if _, hasAlma := seenIDs["alma"]; hasAlma {
		t.Fatal("Alma leaked into SeenApps")
	}

	cancel()
	<-done
	if !mc.isClosed() {
		t.Fatal("MonitorConn not closed on ctx cancel")
	}
}

func TestWatcherEnableDisableReconnectAndBusUnavailable(t *testing.T) {
	var (
		enabled  atomic.Bool
		attempts atomic.Int32
		mu       sync.Mutex
		conns    []*fakeMonitorConn
		statuses []string
		failWith atomic.Value // stores error or nil
	)
	failWith.Store(struct{ err error }{err: ErrBusUnavailable})

	w := &Watcher{
		Enabled: func() bool { return enabled.Load() },
		OnStatus: func(s string) {
			mu.Lock()
			statuses = append(statuses, s)
			mu.Unlock()
		},
		Connect: func(context.Context) (MonitorConn, error) {
			attempts.Add(1)
			if e := failWith.Load().(struct{ err error }).err; e != nil {
				return nil, e
			}
			mc := newFakeMonitorConn()
			mu.Lock()
			conns = append(conns, mc)
			mu.Unlock()
			return mc, nil
		},
		GOOS:         "linux",
		BatchWindow:  20 * time.Millisecond,
		PollInterval: 5 * time.Second, // long on purpose: Poke/Poll must wake immediately!
		ReconnectMin: 20 * time.Millisecond,
		ReconnectMax: 80 * time.Millisecond,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()

	// Wait for Run to enter started state.
	time.Sleep(25 * time.Millisecond)
	if w.Status() != StatusOff {
		t.Fatalf("initial status = %q", w.Status())
	}

	// Turn on while D-Bus is unavailable -> Poll() wakes immediately and reports dbus_unavailable.
	enabled.Store(true)
	w.Poll()
	if w.Status() != StatusDBusUnavailable {
		t.Fatalf("expected dbus_unavailable, got %q (err=%q)", w.Status(), w.Err())
	}
	info := w.Info()
	if info.Val("platform") != "linux" || info.Val("status") != StatusDBusUnavailable || info.Val("error") == "" {
		t.Fatalf("info = %v", info)
	}

	// Bus becomes available -> Poll() retries immediately -> StatusOK.
	failWith.Store(struct{ err error }{err: nil})
	w.Poll()
	if w.Status() != StatusOK {
		t.Fatalf("expected ok after retry, got %q", w.Status())
	}

	// Unexpected disconnect (e.g. dbus-broker restart) -> reconnects automatically!
	mu.Lock()
	firstConn := conns[0]
	mu.Unlock()
	firstConn.drop(io.EOF)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(conns)
		mu.Unlock()
		if n >= 2 && w.Status() == StatusOK {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	nConns := len(conns)
	secondConn := conns[nConns-1]
	mu.Unlock()
	if nConns < 2 || w.Status() != StatusOK {
		t.Fatalf("did not reconnect: nConns=%d status=%q", nConns, w.Status())
	}

	// Disable while connected -> Poll() closes connection and returns StatusOff immediately.
	enabled.Store(false)
	w.Poll()
	if w.Status() != StatusOff {
		t.Fatalf("expected off after disable, got %q", w.Status())
	}
	if !secondConn.isClosed() {
		t.Fatal("active MonitorConn was not closed on disable")
	}

	cancel()
	<-done
}

func TestWatcherUnsupportedGOOS(t *testing.T) {
	w := &Watcher{
		Enabled: func() bool { return true },
		GOOS:    "windows",
	}
	w.Poll()
	if w.Status() != StatusUnsupported {
		t.Fatalf("status = %q, want unsupported", w.Status())
	}
}

// A restart keeps the apps and chats seen before (Discord: tangcuyu: after
// an update the routing settings listed no app at all).
func TestWatcherSeenSurvivesRestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "personal", "notification-apps.json")
	run := func(send []RawNotification) *Watcher {
		mc := newFakeMonitorConn()
		w := &Watcher{
			Enabled:      func() bool { return true },
			OnBatch:      func(macnotify.Batch) {},
			Connect:      func(context.Context) (MonitorConn, error) { return mc, nil },
			GOOS:         "linux",
			BatchWindow:  20 * time.Millisecond,
			PollInterval: 20 * time.Millisecond,
			SeenFile:     file,
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { w.Run(ctx); close(done) }()
		for i := 0; w.Status() != StatusOK && i < 400; i++ {
			time.Sleep(5 * time.Millisecond)
		}
		for _, n := range send {
			mc.ch <- n
		}
		for i := 0; len(w.SeenApps(0)) < len(send) && i < 400; i++ {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
		<-done
		return w
	}
	run([]RawNotification{{AppName: "Slack", DesktopEntry: "slack", Summary: "Amy", Body: "Lunch?"}})
	w := run(nil)
	apps := w.SeenApps(30)
	if len(apps) != 1 || apps[0].BundleID != "slack" || apps[0].App != "Slack" || apps[0].Count != 1 ||
		len(apps[0].Chats) != 1 || apps[0].Chats[0].Name != "Amy" {
		t.Fatalf("after restart: %+v", apps)
	}
	info := w.Info()
	if list, _ := info.Val("apps").([]any); len(list) != 1 {
		t.Fatalf("Info apps = %v", info.Val("apps"))
	}
}
