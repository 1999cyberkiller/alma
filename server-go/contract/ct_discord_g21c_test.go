//go:build contract

package contract

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// G21c: the Discord /model picker — the command's provider menu, then its
// buttons and selects as INTERACTION_CREATE (a provider with models, one
// without, an unknown one, a model picked, back, an expired and a bad
// selection, a NaN index, an unknown button). Recorded: the menu sent, each
// interaction callback's body and the Discord default model after each.
// Compared with testdata/discord-g21c-picker.golden.txt, recorded from
// Node. In go mode the picker is Go's: no model-menu or component call
// reaches Node (ALMA_NODE_DC_PICKER=1 brings them back). Nothing reaches
// discord.com: REST is the auth mock, the gateway a loopback socket.
func TestCtDiscordG21cPicker(t *testing.T) {
	c := newClient(t)
	m := ctAuthServer(t)
	home := ctSandboxHome(t, c)
	gw := ctDiscordGateway(t)
	llm := ctLLM(t)

	people := filepath.Join(home, ".config", "astra-app", "people")
	if err := os.MkdirAll(people, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(people, "Owner.md"), []byte("---\ndiscord_id: \"901\"\ndiscord_username: \"owner\"\n---\nDiscord user. First seen in Discord chat."), 0o644)
	os.WriteFile(filepath.Join(people, "Owner.avatar.discord.jpg"), []byte("jpg"), 0o644)

	long := "g21c-" + strings.Repeat("long-model-name-", 8) // 133 characters: a cut label
	provider := func(prefix, name string, models []string) string {
		id := uniq(prefix)
		c.post("/api/providers", map[string]any{
			"id": id, "name": name, "type": "custom", "apiKey": "ct-key", "baseURL": llm.URL + "/v1",
			"enabled": true, "models": models, "apiFormat": "openai-chat",
		}).Want(201)
		t.Cleanup(func() { c.del("/api/providers/" + esc(id)) })
		return id
	}
	empty := provider("ct-g21c-b", "CT Picker Empty", []string{})
	time.Sleep(1100 * time.Millisecond) // created_at orders the menu
	pa := provider("ct-g21c-a", "CT Picker", []string{"mock-g21c", long})
	norm := strings.NewReplacer(pa, "<pa>", empty, "<pb>")

	const api = "/discord.com/api/v10"
	const token = "ct-discord-g21c-token"
	m.json("GET", api+"/gateway/bot", 200, map[string]any{
		"url": gw.url, "shards": 1,
		"session_start_limit": map[string]any{"total": 1000, "remaining": 999, "reset_after": 14400000, "max_concurrency": 1},
	})
	m.on("POST", api+"/channels/700/messages", func(w http.ResponseWriter, _ *http.Request, _ string) {
		ctAuthWrite(w, 200, ctDiscordMessage("399", ctDiscordBot, "menu"))
	})
	m.on("POST", api+"/channels/700/typing", func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(204) })

	var lines []string
	record := func(label string) {
		for _, q := range m.take() {
			if strings.HasSuffix(q.Path, "/typing") {
				continue
			}
			lines = append(lines, label+" > "+norm.Replace(ctDiscordBrainNorm(q.String())))
		}
	}
	model := func(label string) {
		s := c.get("/api/settings").Want(200).Obj()
		lines = append(lines, fmt.Sprintf("%s defaultModel %s", label, norm.Replace(fmt.Sprint(tgGet(s, "discord", "defaultModel")))))
	}
	ops := func() map[string]int { return g20Ops(t, "discord-rt") }
	opsBefore := ops()

	ctPatchSettingsUndo(t, c, map[string]any{"discord": map[string]any{"enabled": true, "botToken": token, "defaultModel": pa + ":mock-g21c"}})
	gw.waitFor(t, `"op":3,`)
	time.Sleep(300 * time.Millisecond)
	m.take()

	gw.dispatch("MESSAGE_CREATE", ctDiscordMessage("121", ctDiscordOwner, "/model"))
	deadline := time.Now().Add(30 * time.Second)
	for m.hitCount("POST", api+"/channels/700/messages") < 1 {
		if time.Now().After(deadline) {
			t.Fatalf("no /model menu: %v", m.take())
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)
	record("model")

	n := 0
	press := func(label, customID string, values ...string) {
		t.Helper()
		n++
		id := fmt.Sprintf("13%017d", n)
		tok := fmt.Sprintf("ct-tok-%d", n)
		path := api + "/interactions/" + id + "/" + tok + "/callback"
		m.on("POST", path, func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(204) })
		data := map[string]any{"custom_id": customID, "component_type": 2}
		if values != nil {
			data["component_type"] = 3
			data["values"] = values
		}
		gw.dispatch("INTERACTION_CREATE", map[string]any{
			"id": id, "application_id": "600", "type": 3, "token": tok, "version": 1,
			"channel": map[string]any{"id": "700", "type": 0}, "channel_id": "700", "guild_id": "800",
			"member": map[string]any{
				"user": ctDiscordOwner, "roles": []any{}, "joined_at": "2026-01-01T00:00:00.000000+00:00",
				"nick": nil, "deaf": false, "mute": false, "flags": 0, "permissions": "0",
			},
			"data":            data,
			"message":         ctDiscordMessage("399", ctDiscordBot, "menu"),
			"app_permissions": "0", "locale": "en-US", "guild_locale": "en-US", "entitlements": []any{},
			"authorizing_integration_owners": map[string]any{}, "context": 0,
		})
		deadline := time.Now().Add(30 * time.Second)
		for m.hitCount("POST", path) < 1 {
			if time.Now().After(deadline) {
				t.Fatalf("%s: no callback: %v", label, m.take())
			}
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(200 * time.Millisecond)
		record(label)
		model(label)
	}
	press("provider", "model_provider_select", "mp:"+pa)
	press("provider-empty", "model_provider_select", "mp:"+empty)
	press("provider-gone", "model_provider_select", "mp:ct-g21c-gone")
	press("pick-long", "model_select", "ms:"+pa+":1")
	press("back", "model_back")
	press("pick", "model_select", "ms:"+pa+":0")
	press("expired-index", "model_select", "ms:"+pa+":9")
	press("expired-provider", "model_select", "ms:ct-g21c-gone:0")
	press("invalid", "model_select", "ms:nocolon")
	press("nan", "model_select", "ms:"+pa+":x")
	press("unknown", "ct_other_button")

	if os.Getenv("ALMA_GO_BRIDGE_TRACE") == "1" && strings.HasPrefix(os.Getenv("ALMA_CT_SERVER"), "go") {
		after := ops()
		d := map[string]int{}
		for _, k := range []string{"model-menu", "component"} {
			if v := after[k] - opsBefore[k]; v > 0 {
				d[k] = v
			}
		}
		t.Logf("picker bridge calls to Node %v", d)
		// The picker is Go's with Go's own bot (G21b) and no switch back.
		owned := true
		for _, e := range []string{"ALMA_NODE_DISCORD", "ALMA_NODE_CHANNEL_DISCORD", "ALMA_NODE_GEN_OWNER", "ALMA_NODE_GEN_REGISTRY", "ALMA_NODE_DC_GATEWAY", "ALMA_NODE_DC_THREADS", "ALMA_NODE_DC_LOG", "ALMA_NODE_DC_SIGNALS", "ALMA_NODE_DC_MEDIA", "ALMA_NODE_DC_LEDGER", "ALMA_NODE_DC_SEND", "ALMA_NODE_DC_INPUT"} {
			if os.Getenv(e) == "1" {
				owned = false
			}
		}
		switch {
		case !owned:
		case os.Getenv("ALMA_NODE_DC_PICKER") == "1":
			if d["model-menu"] == 0 || d["component"] == 0 {
				t.Errorf("ALMA_NODE_DC_PICKER=1: the picker never went to Node: %v", d)
			}
		case len(d) > 0:
			t.Errorf("the picker called Node: %v", d)
		}
	}

	c.put("/api/settings", map[string]any{"discord": map[string]any{"enabled": false, "botToken": token}}).Want(200)
	gw.waitFor(t, "gw 1 closed")
	time.Sleep(500 * time.Millisecond)
	m.take()

	got := strings.Join(lines, "\n") + "\n"
	golden := filepath.Join("testdata", "discord-g21c-picker.golden.txt")
	if os.Getenv("CT_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("golden:\n%s", got)
		return
	}
	want, _ := os.ReadFile(golden)
	if got == string(want) {
		return
	}
	wl := strings.Split(string(want), "\n")
	gl := strings.Split(got, "\n")
	for i := 0; i < len(gl) || i < len(wl); i++ {
		var g, w string
		if i < len(gl) {
			g = gl[i]
		}
		if i < len(wl) {
			w = wl[i]
		}
		if g != w {
			t.Errorf("line %d:\n got %.3000s\nwant %.3000s", i+1, g, w)
			break
		}
	}
	t.Fatalf("differs from %s; got:\n%s", golden, got)
}
