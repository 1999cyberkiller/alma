//go:build e2e

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// gb1E2EClient points the analytics client at a fake PostHog: a fresh
// client (it is a process global), a sandboxed identity, and the main App.
func gb1E2EClient(t *testing.T, main *App) *gb1Fake {
	t.Helper()
	gb1Sandbox(t)
	f := gb1NewFake(t)
	t.Setenv("ALMA_POSTHOG_KEY", "phc_gb1e2e")
	t.Setenv("ALMA_POSTHOG_HOST", f.srv.URL)
	reset := func() {
		gb1ClientMu.Lock()
		gb1Client = nil
		gb1ClientMu.Unlock()
		gb1MainApp.Store(nil)
	}
	reset()
	t.Cleanup(reset)
	Gb1Start(main)
	if gb1PHGet() == nil {
		t.Fatal("no client with ALMA_POSTHOG_KEY set")
	}
	return f
}

// gb1E2EFind flushes and pumps until an event named ev with props
// matching ok has reached the fake.
func gb1E2EFind(t *testing.T, p *pump, tt *ui.Tester, f *gb1Fake, ev string, ok func(map[string]any) bool) map[string]any {
	t.Helper()
	var got map[string]any
	last := time.Time{}
	p.until(t, "event "+ev, 30*time.Second, tt, func() bool {
		for _, e := range f.events() {
			if e.Event == ev && (ok == nil || ok(e.Properties)) {
				got = e.Properties
				return true
			}
		}
		if time.Since(last) > 200*time.Millisecond {
			last = time.Now()
			go gb1PHGet().flush(2 * time.Second)
		}
		return false
	})
	return got
}

func gb1E2EPostProvider(t *testing.T, base string, body map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	resp, err := http.Post(base+"/api/providers", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		t.Fatalf("POST /api/providers: %d", resp.StatusCode)
	}
}

// TestE2EGb1PostHog: the main window, quick chat, Settings (memory,
// providers) and a prompt-app runner send origin's events to /batch/.
func TestE2EGb1PostHog(t *testing.T) {
	base := qwE2ESeed(t)
	gb1E2EPostProvider(t, base, map[string]any{
		"id": "gb1oa", "name": "OpenAI", "type": "openai", "apiKey": "x", "enabled": false, "models": []string{},
	})
	p := &pump{ch: make(chan func(), 4096)}
	main := New()
	main.post = p.post
	f := gb1E2EClient(t, main)
	tt := ui.NewTester(main.View, 1280, 800)
	tt.SetScale(2)
	main.Connect(base)
	defer main.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool {
		return main.connected && main.settingsTree != nil && len(main.models) > 0 && main.defaultModel != ""
	})

	// Consent, then the router's first $pageview.
	gb1E2EFind(t, p, tt, f, "$opt_in", nil)
	gb1E2EFind(t, p, tt, f, "$pageview", func(m map[string]any) bool { return m["$current_url"] == "/" })

	// Send a message from the main window.
	if !main.cmpSubmit("", "Say hi") {
		t.Fatal("cmpSubmit refused")
	}
	id := qwE2EWaitReply(t, main, p, tt)
	tc := gb1E2EFind(t, p, tt, f, "thread_created", func(m map[string]any) bool { return m["thread_id"] == id })
	if tc["has_model"] != true {
		t.Errorf("thread_created %v", tc)
	}
	ms := gb1E2EFind(t, p, tt, f, "message_sent", func(m map[string]any) bool { return m["thread_id"] == id })
	if ms["from_quickchat"] != false || ms["provider_name"] != "fake" || ms["model_name"] != "fake-1" ||
		ms["text_length"] != float64(6) || ms["has_attachments"] != false {
		t.Errorf("message_sent %v", ms)
	}
	gc := gb1E2EFind(t, p, tt, f, "generation_completed", func(m map[string]any) bool { return m["thread_id"] == id })
	if gc["provider_name"] != "fake" || gc["model_name"] != "fake-1" {
		t.Errorf("generation_completed %v", gc)
	}
	if _, ok := gc["duration_ms"]; !ok {
		t.Errorf("generation_completed without duration_ms: %v", gc)
	}
	gb1E2EFind(t, p, tt, f, "$pageview", func(m map[string]any) bool { return m["$current_url"] == "/chat/"+id })

	// Quick chat.
	child := New()
	child.post = p.post
	child.qw.quick = true
	child.qw.parent = main
	child.sidebarShown = false
	main.qw.qc = &qwQc{app: child}
	qt := ui.NewTester(child.qwQcView, 600, 400)
	qt.SetScale(2)
	child.Connect(base)
	defer child.Close()
	p.until(t, "quick chat connect", 20*time.Second, tt, func() bool {
		return child.connected && len(child.models) > 0 && child.defaultModel != ""
	})
	main.gb1QcOpened(child)
	gb1E2EFind(t, p, tt, f, "quick_chat_opened", func(m map[string]any) bool { return m["$current_url"] == "/quick-chat" })
	if !child.cmpSubmit("", "Say hi") {
		t.Fatal("quick chat cmpSubmit refused")
	}
	qid := qwE2EWaitReply(t, child, p, qt)
	qs := gb1E2EFind(t, p, tt, f, "message_sent", func(m map[string]any) bool { return m["thread_id"] == qid })
	if qs["from_quickchat"] != true {
		t.Errorf("quick chat message_sent %v", qs)
	}
	gb1E2EFind(t, p, tt, f, "thread_created", func(m map[string]any) bool { return m["thread_id"] == qid })

	// Settings: Memory, then Providers.
	st := ui.NewTester(main.SettingsView, 980, 740)
	st.SetScale(2)
	main.sw.tab = "memory"
	for i := 0; i < 5; i++ {
		st.Frame()
		st.Advance(16 * time.Millisecond)
	}
	mv := gb1E2EFind(t, p, st, f, "memory_settings_viewed", nil)
	if mv["$current_url"] != "/settings" {
		t.Errorf("memory_settings_viewed %v", mv)
	}
	main.sw.tab = "providers"
	ps := pageState[provState](&main.sw, "providers")
	p.until(t, "providers loaded", 20*time.Second, st, func() bool { return ps.byID("gb1oa") != nil })
	main.provPatch(ps, "gb1oa", map[string]any{"enabled": true}, func(c *api.ProvConfig) { c.Enabled = true }, nil)
	pa := gb1E2EFind(t, p, st, f, "provider_builtin_activated", nil)
	if pa["provider_id"] != "gb1oa" || pa["provider_type"] != "openai" {
		t.Errorf("provider_builtin_activated %v", pa)
	}
	ps.custom.name, ps.custom.baseURL, ps.custom.apiKey, ps.custom.apiFormat = "  Gb1 Custom ", "http://127.0.0.1:9/v1", "x", "openai-chat"
	main.provCreateCustom(ps)
	ca := gb1E2EFind(t, p, st, f, "provider_custom_added", nil)
	if ca["provider_name"] != "Gb1 Custom" {
		t.Errorf("provider_custom_added %v", ca)
	}

	// A prompt app's runner window.
	app, err := api.NewClient(base).QwPaCreate(context.Background(), map[string]any{
		"name": "Gb1 App", "icon": "📅", "promptTemplate": "Say hi", "model": "fake:fake-1", "enabled": true,
		"placeholders": []map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	rc := New()
	rc.post = p.post
	r := &qwPaRunner{main: main, child: rc, id: app.ID, app: app, pics: map[string]*qwPaPic{}}
	rt := ui.NewTester(r.view, qwPaRunW, qwPaRunH)
	rt.SetScale(2)
	rc.Connect(base)
	defer rc.Close()
	p.until(t, "runner connect", 20*time.Second, rt, func() bool { return rc.connected && r.inited })
	isApp := func(m map[string]any) bool { return m["promptAppId"] == app.ID && m["promptAppName"] == "Gb1 App" }
	gb1E2EFind(t, p, rt, f, "prompt_app_runner_opened", isApp)
	gb1E2EFind(t, p, rt, f, "$pageview", func(m map[string]any) bool { return m["$current_url"] == "/prompt-app-runner" })
	r.generate()
	gb1E2EFind(t, p, rt, f, "prompt_app_generate_clicked", isApp)
	p.until(t, "runner done", 30*time.Second, rt, func() bool { return r.threadID != "" && !r.busy })

	// One identity and one session across windows; identified_only.
	evs := f.events()
	d0, s0 := evs[0].Properties["distinct_id"], evs[0].Properties["$session_id"]
	names := map[string]bool{}
	for _, e := range evs {
		pr := e.Properties
		names[e.Event] = true
		if pr["distinct_id"] != d0 || pr["$session_id"] != s0 || pr["token"] != "phc_gb1e2e" ||
			pr["$process_person_profile"] != false || pr["$lib"] != "astra-app-native" || pr["$device_type"] != "Desktop" {
			t.Errorf("%s: %v", e.Event, pr)
		}
		if e.UUID == "" || e.Timestamp == "" {
			t.Errorf("%s: uuid %q timestamp %q", e.Event, e.UUID, e.Timestamp)
		}
	}
	for _, k := range f.keys {
		if k != "phc_gb1e2e" {
			t.Errorf("api_key %q", k)
		}
	}
	t.Logf("%d events: %v", len(evs), names)
	if s, _ := d0.(string); !strings.Contains(s, "-") {
		t.Errorf("distinct_id %v", d0)
	}
}

// TestE2EGb1OptOut: general.analyticsEnabled=false sends nothing at all.
func TestE2EGb1OptOut(t *testing.T) {
	base := qwE2ESeed(t)
	if err := api.NewClient(base).UpdateSettings(context.Background(), map[string]any{
		"general": map[string]any{"analyticsEnabled": false},
	}); err != nil {
		t.Fatal(err)
	}
	p := &pump{ch: make(chan func(), 4096)}
	main := New()
	main.post = p.post
	f := gb1E2EClient(t, main)
	tt := ui.NewTester(main.View, 1280, 800)
	tt.SetScale(2)
	main.Connect(base)
	defer main.Close()
	p.until(t, "connect", 20*time.Second, tt, func() bool {
		return main.connected && main.settingsTree != nil && len(main.models) > 0 && main.defaultModel != ""
	})
	main.send("Say hi")
	qwE2EWaitReply(t, main, p, tt)
	gb1PHGet().flush(2 * time.Second)
	if n := f.count(); n != 0 {
		t.Fatalf("%d requests with analytics off: %v", n, f.events())
	}
}
