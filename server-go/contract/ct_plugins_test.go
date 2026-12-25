//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var ctPluginShape = obj{
	"id":          "string",
	"name":        "string",
	"version":     "string",
	"description": "string",
	"author":      "string|object",
	"icon?":       "string",
	"type":        "string|array",
	"source":      "string",
	"sourcePath":  "string",
	"installUrl?": "string",
	"manifest":    "object",
	"status":      "string",
	"enabled":     "bool",
	"permissions": "array",
	"settings":    "object",
	"installedAt": "string",
	"updatedAt":   "string",
	"error?":      "string",
}

// route: GET /api/plugins-path
func TestCtPluginsPath(t *testing.T) {
	c := newClient(t)
	b := c.get("/api/plugins-path").Want(200).Obj()
	assertShape(t, "plugins-path", b, obj{"globalPath": "string"})
	p := str(b["globalPath"])
	if !filepath.IsAbs(p) || !strings.HasSuffix(filepath.ToSlash(p), ".config/astra-app/plugins") {
		t.Fatalf("globalPath = %q, want an absolute .../.config/astra-app/plugins", p)
	}
}

func TestCtPluginsInstallValidation(t *testing.T) {
	c := newClient(t)
	// route: POST /api/plugins
	b := c.post("/api/plugins", map[string]any{}).Want(400).Obj()
	if b["error"] != "sourcePath is required" {
		t.Fatalf("missing sourcePath: %v", b)
	}
	missing := filepath.Join(t.TempDir(), "nope")
	b = c.post("/api/plugins", map[string]any{"sourcePath": missing}).Want(400).Obj()
	if b["error"] != "No manifest.json found at "+missing {
		t.Fatalf("no manifest: %v", b)
	}
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, "manifest.json"), []byte(`{"id":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	b = c.post("/api/plugins", map[string]any{"sourcePath": bad}).Want(400).Obj()
	if b["error"] != "Invalid manifest.json at "+bad {
		t.Fatalf("invalid manifest: %v", b)
	}
	id := ctPluginID("ct-local")
	dir := ctPluginFixture(t, id, nil, "")
	b = c.post("/api/plugins", map[string]any{"sourcePath": dir, "source": "local"}).Want(400).Obj()
	if b["error"] != "Local plugin installation requires workspace path" {
		t.Fatalf("local source: %v", b)
	}
	c.get("/api/plugins/" + esc(id)).Want(404)
}

func TestCtPluginsLifecycle(t *testing.T) {
	c := newClient(t)
	// The plugin sync broadcasts go to /ws/settings ({type, data}).
	ws := wsDial(t, "/ws/settings")
	mark := ws.mark()

	id := ctPluginID("ct-life")
	// route: POST /api/plugins
	p := ctInstallPlugin(t, c, id, nil, "")
	assertShape(t, "installed plugin", p, ctPluginShape)
	if p["id"] != id || p["status"] != "enabled" || p["enabled"] != true || p["source"] != "global" || p["version"] != "1.0.0" {
		t.Fatalf("installed plugin: %v", p)
	}
	global := str(c.get("/api/plugins-path").Want(200).Obj()["globalPath"])
	if p["sourcePath"] != filepath.Join(global, id) {
		t.Fatalf("sourcePath = %v, want %s", p["sourcePath"], filepath.Join(global, id))
	}
	if _, err := os.Stat(filepath.Join(global, id, "manifest.json")); err != nil {
		t.Fatalf("plugin not copied into the plugins dir: %v", err)
	}
	ws.waitFor(mark, 5*time.Second, "plugin_installed", isTypeData("plugin_installed", "id", id))

	// route: GET /api/plugins
	found := false
	for _, x := range c.get("/api/plugins").Want(200).Arr() {
		m, _ := x.(map[string]any)
		if m["id"] == id {
			found = true
			assertShape(t, "listed plugin", m, ctPluginShape)
		}
	}
	if !found {
		t.Fatalf("GET /api/plugins lacks %s", id)
	}
	// route: GET /api/plugins/:id
	g := c.get("/api/plugins/" + esc(id)).Want(200).Obj()
	assertShape(t, "plugin", g, ctPluginShape)
	if g["installedAt"] != p["installedAt"] {
		t.Fatalf("GET plugin installedAt %v != %v", g["installedAt"], p["installedAt"])
	}
	if b := c.get("/api/plugins/ct-no-such-plugin").Want(404).Obj(); b["error"] != "Plugin not found" {
		t.Fatalf("unknown plugin: %v", b)
	}

	// Installing the same id again answers the existing plugin.
	again := c.post("/api/plugins", map[string]any{"sourcePath": ctPluginFixture(t, id, map[string]any{"version": "2.0.0"}, "")}).Want(201).Obj()
	if again["version"] != "1.0.0" || again["installedAt"] != p["installedAt"] {
		t.Fatalf("reinstall replaced the plugin: %v", again)
	}

	// route: POST /api/plugins/:id/disable
	mark = ws.mark()
	d := c.post("/api/plugins/"+esc(id)+"/disable", nil).Want(200).Obj()
	assertShape(t, "disabled plugin", d, ctPluginShape)
	if d["status"] != "disabled" || d["enabled"] != false {
		t.Fatalf("disabled plugin: %v", d)
	}
	ws.waitFor(mark, 5*time.Second, "plugin_disabled", isTypeData("plugin_disabled", "id", id))
	if ctStatusText(c, id) != "" {
		t.Fatalf("a disabled plugin's status bar item is still shown")
	}
	if ctHasCommand(c, id+".echo") {
		t.Fatalf("a disabled plugin's commands are still registered")
	}
	if g := c.get("/api/plugins/" + esc(id)).Want(200).Obj(); g["enabled"] != false {
		t.Fatalf("disable did not stick: %v", g)
	}
	if b := c.post("/api/plugins/ct-no-such-plugin/disable", nil).Want(404).Obj(); b["error"] != "Plugin not found" {
		t.Fatalf("disable unknown: %v", b)
	}

	// route: POST /api/plugins/:id/enable
	mark = ws.mark()
	e := c.post("/api/plugins/"+esc(id)+"/enable", nil).Want(200).Obj()
	if e["status"] != "enabled" || e["enabled"] != true {
		t.Fatalf("enabled plugin: %v", e)
	}
	ws.waitFor(mark, 5*time.Second, "plugin_enabled", isTypeData("plugin_enabled", "id", id))
	if ctStatusText(c, id) != "ready" || !ctHasCommand(c, id+".echo") {
		t.Fatalf("enable did not activate the plugin")
	}
	if b := c.post("/api/plugins/ct-no-such-plugin/enable", nil).Want(404).Obj(); b["error"] != "Plugin not found or failed to enable" {
		t.Fatalf("enable unknown: %v", b)
	}

	// route: DELETE /api/plugins/:id
	mark = ws.mark()
	r := c.del("/api/plugins/" + esc(id)).Want(204)
	if len(r.Body) != 0 {
		t.Fatalf("204 with a body: %s", r.Body)
	}
	ws.waitFor(mark, 5*time.Second, "plugin_uninstalled", isTypeData("plugin_uninstalled", "id", id))
	ws.waitFor(mark, 5*time.Second, "plugin_updates_available", isType("plugin_updates_available"))
	c.get("/api/plugins/" + esc(id)).Want(404)
	if _, err := os.Stat(filepath.Join(global, id)); !os.IsNotExist(err) {
		t.Fatalf("uninstall left the plugin dir: %v", err)
	}
	if ctStatusText(c, id) != "" || ctHasCommand(c, id+".echo") {
		t.Fatalf("uninstall left the plugin's status bar item or commands")
	}
	if b := c.del("/api/plugins/" + esc(id)).Want(404).Obj(); b["error"] != "Plugin not found" {
		t.Fatalf("second delete: %v", b)
	}
}

func TestCtPluginsActivationError(t *testing.T) {
	c := newClient(t)
	id := ctPluginID("ct-broken")
	// route: POST /api/plugins
	p := ctInstallPlugin(t, c, id, nil, "export async function activate() { throw new Error('ct activate failed'); }\n")
	if p["status"] != "error" || p["error"] != "ct activate failed" {
		t.Fatalf("broken plugin: %v", p)
	}
	// route: POST /api/plugins/:id/enable
	if b := c.post("/api/plugins/"+esc(id)+"/enable", nil).Want(404).Obj(); b["error"] != "Plugin not found or failed to enable" {
		t.Fatalf("enable broken: %v", b)
	}
	// route: POST /api/plugins/:id/disable
	// Disabling a plugin that failed to activate clears the activation error.
	d := c.post("/api/plugins/"+esc(id)+"/disable", nil).Want(200).Obj()
	if _, hasErr := d["error"]; d["enabled"] != false || d["status"] != "disabled" || hasErr {
		t.Fatalf("disable broken: %v", d)
	}
	// route: GET /api/plugins/:id
	if g := c.get("/api/plugins/" + esc(id)).Want(200).Obj(); g["status"] != "disabled" || g["error"] != nil {
		t.Fatalf("broken plugin after disable: %v", g)
	}
}

func TestCtPluginsSettings(t *testing.T) {
	c := newClient(t)
	ws := wsDial(t, "/ws/settings")
	id := ctPluginID("ct-set")
	ctInstallPlugin(t, c, id, nil, "")

	// route: GET /api/plugins/:id/settings
	s := c.get("/api/plugins/" + esc(id) + "/settings").Want(200).Obj()
	if len(s) != 0 {
		t.Fatalf("fresh plugin settings = %v, want {}", s)
	}
	// route: PUT /api/plugins/:id/settings
	mark := ws.mark()
	s = c.put("/api/plugins/"+esc(id)+"/settings", map[string]any{"a": 1, "nested": map[string]any{"x": true}}).Want(200).Obj()
	assertShape(t, "settings", s, obj{"a": "number", "nested": obj{"x": "bool"}})
	m := ws.waitFor(mark, 5*time.Second, "plugin_settings_updated", isTypeData("plugin_settings_updated", "id", id))
	assertShape(t, "plugin_settings_updated", m["data"], obj{"id": id, "settings": obj{"a": "number", "nested": "object"}})

	// A second PUT merges shallowly.
	s = c.put("/api/plugins/"+esc(id)+"/settings", map[string]any{"b": "two", "nested": map[string]any{"y": 1}}).Want(200).Obj()
	assertShape(t, "merged settings", s, obj{"a": "number", "b": "two", "nested": obj{"y": "number"}})
	if _, ok := dig(s, "nested", "x").(bool); ok {
		t.Fatalf("nested object was deep-merged: %v", s)
	}
	// Persisted: a reload from disk + DB keeps it.
	c.post("/api/plugins/refresh", nil).Want(200)
	g := c.get("/api/plugins/" + esc(id) + "/settings").Want(200).Obj()
	if g["b"] != "two" || g["a"] != float64(1) {
		t.Fatalf("settings after refresh: %v", g)
	}
	if p := c.get("/api/plugins/" + esc(id)).Want(200).Obj(); dig(p, "settings", "b") != "two" {
		t.Fatalf("plugin.settings: %v", p["settings"])
	}

	if b := c.get("/api/plugins/ct-no-such-plugin/settings").Want(404).Obj(); b["error"] != "Plugin not found" {
		t.Fatalf("get unknown: %v", b)
	}
	if b := c.put("/api/plugins/ct-no-such-plugin/settings", map[string]any{"a": 1}).Want(404).Obj(); b["error"] != "Plugin not found" {
		t.Fatalf("put unknown: %v", b)
	}
}

func ctPermStatus(perms []any, name string) (string, map[string]any) {
	for _, x := range perms {
		m, _ := x.(map[string]any)
		if m["permission"] == name {
			return str(m["status"]), m
		}
	}
	return "", nil
}

func TestCtPluginsPermissions(t *testing.T) {
	c := newClient(t)
	ws := wsDial(t, "/ws/settings")
	id := ctPluginID("ct-perm")
	ctInstallPlugin(t, c, id, nil, "")
	permShape := obj{"pluginId": id, "permission": "string", "status": "string", "grantedAt?": "string"}

	// Manifest permissions are granted on install.
	// route: GET /api/plugins/:id/permissions
	perms := c.get("/api/plugins/" + esc(id) + "/permissions").Want(200).Arr()
	st, m := ctPermStatus(perms, "notifications")
	if st != "granted" {
		t.Fatalf("notifications permission: %v", perms)
	}
	assertShape(t, "permission", m, permShape)

	// route: PUT /api/plugins/:id/permissions
	for _, body := range []map[string]any{{}, {"permission": "notifications"}, {"status": "granted"}} {
		if b := c.put("/api/plugins/"+esc(id)+"/permissions", body).Want(400).Obj(); b["error"] != "permission and status are required" {
			t.Fatalf("PUT %v: %v", body, b)
		}
	}
	if b := c.put("/api/plugins/"+esc(id)+"/permissions", map[string]any{"permission": "notifications", "status": "maybe"}).Want(400).Obj(); b["error"] != `Invalid status. Must be "granted" or "denied"` {
		t.Fatalf("bad status: %v", b)
	}
	if b := c.put("/api/plugins/ct-no-such-plugin/permissions", map[string]any{"permission": "notifications", "status": "granted"}).Want(404).Obj(); b["error"] != "Plugin not found" {
		t.Fatalf("unknown plugin: %v", b)
	}
	if b := c.get("/api/plugins/ct-no-such-plugin/permissions").Want(404).Obj(); b["error"] != "Plugin not found" {
		t.Fatalf("get unknown: %v", b)
	}

	mark := ws.mark()
	perms = c.put("/api/plugins/"+esc(id)+"/permissions", map[string]any{"permission": "notifications", "status": "denied"}).Want(200).Arr()
	st, m = ctPermStatus(perms, "notifications")
	if st != "denied" {
		t.Fatalf("after deny: %v", perms)
	}
	if _, ok := m["grantedAt"]; ok {
		t.Fatalf("a denied permission keeps grantedAt: %v", m)
	}
	ev := ws.waitFor(mark, 5*time.Second, "plugin_permissions_updated", isTypeData("plugin_permissions_updated", "id", id))
	assertShape(t, "plugin_permissions_updated", ev["data"], obj{"id": id, "permissions": "array"})

	// A permission the manifest does not list is added.
	perms = c.put("/api/plugins/"+esc(id)+"/permissions", map[string]any{"permission": "network", "status": "granted"}).Want(200).Arr()
	if st, m := ctPermStatus(perms, "network"); st != "granted" || str(m["grantedAt"]) == "" {
		t.Fatalf("added permission: %v", perms)
	}

	// A denial survives a reload (the DB record wins over the manifest grant).
	c.post("/api/plugins/refresh", nil).Want(200)
	perms = c.get("/api/plugins/" + esc(id) + "/permissions").Want(200).Arr()
	if st, _ := ctPermStatus(perms, "notifications"); st != "denied" {
		t.Fatalf("denial lost after refresh: %v", perms)
	}
	if st, _ := ctPermStatus(perms, "network"); st != "granted" {
		t.Fatalf("grant lost after refresh: %v", perms)
	}
}

func TestCtPluginsRefresh(t *testing.T) {
	c := newClient(t)
	ws := wsDial(t, "/ws/settings")
	id := ctPluginID("ct-refresh")
	ctInstallPlugin(t, c, id, nil, "")

	mark := ws.mark()
	// route: POST /api/plugins/refresh
	b := c.post("/api/plugins/refresh", nil).Want(200).Obj()
	assertShape(t, "refresh", b, obj{"plugins": "array"})
	found := false
	for _, x := range b["plugins"].([]any) {
		m, _ := x.(map[string]any)
		if m["id"] == id {
			found = true
			assertShape(t, "refreshed plugin", m, ctPluginShape)
			if m["status"] != "enabled" {
				t.Fatalf("refreshed plugin status: %v", m)
			}
		}
	}
	if !found {
		t.Fatalf("refresh lacks %s", id)
	}
	ev := ws.waitFor(mark, 5*time.Second, "plugins_refreshed", isType("plugins_refreshed"))
	if _, ok := ev["data"].([]any); !ok {
		t.Fatalf("plugins_refreshed data: %v", ev)
	}
	// Reactivated: the status bar item and commands are back.
	if ctStatusText(c, id) != "ready" || !ctHasCommand(c, id+".echo") {
		t.Fatalf("refresh did not reactivate %s", id)
	}

	// A plugin dropped into the plugins dir by hand is picked up.
	global := str(c.get("/api/plugins-path").Want(200).Obj()["globalPath"])
	id2 := ctPluginID("ct-dropped")
	src := ctPluginFixture(t, id2, nil, "")
	dst := filepath.Join(global, id2)
	if err := os.CopyFS(dst, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.del("/api/plugins/" + esc(id2))
		os.RemoveAll(dst)
	})
	c.post("/api/plugins/refresh", nil).Want(200)
	p := c.get("/api/plugins/" + esc(id2)).Want(200).Obj()
	if p["sourcePath"] != dst || p["status"] != "enabled" {
		t.Fatalf("dropped plugin: %v", p)
	}
}

func ctHasCommand(c *ctClient, id string) bool {
	for _, x := range c.get("/api/plugins/commands").Want(200).Arr() {
		if m, _ := x.(map[string]any); m["id"] == id {
			return true
		}
	}
	return false
}

func TestCtPluginsCommands(t *testing.T) {
	c := newClient(t)
	id := ctPluginID("ct-cmd")
	ctInstallPlugin(t, c, id, nil, "")

	// route: GET /api/plugins/commands
	var echo map[string]any
	for _, x := range c.get("/api/plugins/commands").Want(200).Arr() {
		m, _ := x.(map[string]any)
		assertShape(t, "command", m, obj{"id": "string", "pluginId": "string", "title?": "string", "description?": "string"})
		if m["id"] == id+".echo" {
			echo = m
		}
	}
	assertShape(t, "echo command", echo, obj{"id": id + ".echo", "pluginId": id, "title": "Echo", "description": "Echo args"})

	// route: POST /api/plugins/execute-command
	for _, body := range []any{map[string]any{}, map[string]any{"commandId": ""}, map[string]any{"commandId": 3}} {
		if b := c.post("/api/plugins/execute-command", body).Want(400).Obj(); b["error"] != "commandId is required" {
			t.Fatalf("execute %v: %v", body, b)
		}
	}
	if b := c.post("/api/plugins/execute-command", map[string]any{"commandId": "ct.none"}).Want(404).Obj(); b["error"] != "Command not found: ct.none" {
		t.Fatalf("unknown command: %v", b)
	}
	b := c.post("/api/plugins/execute-command", map[string]any{"commandId": id + ".echo", "args": []any{1, "a", map[string]any{"k": true}}}).Want(200).Obj()
	assertShape(t, "echo result", b, obj{"success": true, "result": obj{"args": "array"}})
	if a := dig(b, "result", "args").([]any); len(a) != 3 || a[0] != float64(1) || a[1] != "a" || dig(a[2], "k") != true {
		t.Fatalf("echo args: %v", a)
	}
	// args that are not an array are ignored.
	b = c.post("/api/plugins/execute-command", map[string]any{"commandId": id + ".echo", "args": "x"}).Want(200).Obj()
	if a, _ := dig(b, "result", "args").([]any); len(a) != 0 {
		t.Fatalf("non-array args: %v", b)
	}
	if b := c.post("/api/plugins/execute-command", map[string]any{"commandId": id + ".fail"}).Want(500).Obj(); b["error"] != "ct boom" {
		t.Fatalf("throwing command: %v", b)
	}
	// detach answers at once; the result shows up on the status bar.
	b = c.post("/api/plugins/execute-command", map[string]any{"commandId": id + ".mark", "detach": true}).Want(200).Obj()
	if len(b) != 1 || b["success"] != true {
		t.Fatalf("detached: %v", b)
	}
	ctWaitStatus(t, c, id, "clicked")
	// A detached command that throws still answers success.
	b = c.post("/api/plugins/execute-command", map[string]any{"commandId": id + ".fail", "detach": true}).Want(200).Obj()
	if b["success"] != true {
		t.Fatalf("detached failing command: %v", b)
	}
}

func TestCtPluginsUIHost(t *testing.T) {
	c := newClient(t)
	id := ctPluginID("ct-ui")
	ctInstallPlugin(t, c, id, nil, "")

	// route: GET /api/plugins/ui-host
	h := c.get("/api/plugins/ui-host").Want(200).Obj()
	assertShape(t, "ui-host", h, obj{"version": "number", "socket": "/ws/plugins", "statusBar": obj{"items": "array"}})
	if h["version"] != float64(2) {
		t.Fatalf("ui-host version: %v", h["version"])
	}
	var item map[string]any
	for _, x := range dig(h, "statusBar", "items").([]any) {
		if m, _ := x.(map[string]any); m["id"] == id+":st" {
			item = m
		}
	}
	assertShape(t, "status bar item", item, obj{
		"id": id + ":st", "pluginId": id, "text": "ready", "tooltip?": "string", "command": id + ".mark",
		"alignment": "left", "priority": "number", "visible": true,
	})

	// route: WS /ws/plugins
	ws := wsDial(t, "/ws/plugins")
	hello := ws.waitFor(0, 5*time.Second, "plugin_ui_hello", isType("plugin_ui_hello"))
	assertShape(t, "hello", hello, obj{"type": "plugin_ui_hello", "data": obj{"version": "number"}})
	if first := ws.since(0)[0]; first["type"] != "plugin_ui_hello" {
		t.Fatalf("first frame is %v, want plugin_ui_hello", first["type"])
	}
	sb := ws.waitFor(0, 5*time.Second, "plugin_statusbar_update", isType("plugin_statusbar_update"))
	if !ctItemsHave(sb, id+":st", "ready") {
		t.Fatalf("hello status bar lacks the item: %v", sb)
	}

	// route: POST /api/plugins/statusbar/execute
	for _, body := range []map[string]any{{}, {"pluginId": id}, {"pluginId": id, "command": ""}} {
		if b := c.post("/api/plugins/statusbar/execute", body).Want(400).Obj(); b["error"] != "command is required" {
			t.Fatalf("statusbar execute %v: %v", body, b)
		}
	}
	mark := ws.mark()
	b := c.post("/api/plugins/statusbar/execute", map[string]any{"pluginId": id, "command": id + ".mark"}).Want(200).Obj()
	if len(b) != 1 || b["success"] != true {
		t.Fatalf("statusbar execute: %v", b)
	}
	ws.waitFor(mark, 10*time.Second, "status bar update to clicked", func(m map[string]any) bool {
		return m["type"] == "plugin_statusbar_update" && ctItemsHave(m, id+":st", "clicked")
	})
	ctWaitStatus(t, c, id, "clicked")
	// An unknown command still answers success (errors are only logged).
	if b := c.post("/api/plugins/statusbar/execute", map[string]any{"pluginId": id, "command": "ct.none"}).Want(200).Obj(); b["success"] != true {
		t.Fatalf("unknown statusbar command: %v", b)
	}

	// Disabling the plugin removes its item from the host.
	mark = ws.mark()
	c.post("/api/plugins/"+esc(id)+"/disable", nil).Want(200)
	ws.waitFor(mark, 5*time.Second, "status bar update without the item", func(m map[string]any) bool {
		return m["type"] == "plugin_statusbar_update" && !ctItemsHave(m, id+":st", "")
	})
}

// ctItemsHave reports whether a plugin_statusbar_update frame has item id
// (with text, unless text is "").
func ctItemsHave(m map[string]any, id, text string) bool {
	items, _ := dig(m, "data", "items").([]any)
	for _, x := range items {
		if it, _ := x.(map[string]any); it["id"] == id && (text == "" || it["text"] == text) {
			return true
		}
	}
	return false
}

func TestCtPluginsInputBox(t *testing.T) {
	c := newClient(t)
	id := ctPluginID("ct-ask")
	ctInstallPlugin(t, c, id, nil, "")
	// route: WS /ws/plugins
	ws := wsDial(t, "/ws/plugins")
	ws.waitFor(0, 5*time.Second, "hello", isType("plugin_ui_hello"))

	// route: POST /api/plugins/respond
	for _, body := range []map[string]any{{}, {"requestId": ""}, {"value": "x"}} {
		if b := c.post("/api/plugins/respond", body).Want(400).Obj(); b["error"] != "requestId is required" {
			t.Fatalf("respond %v: %v", body, b)
		}
	}
	if b := c.post("/api/plugins/respond", map[string]any{"requestId": "ct-none", "value": "x"}).Want(200).Obj(); b["success"] != false {
		t.Fatalf("respond unknown: %v", b)
	}

	ask := func() string {
		t.Helper()
		mark := ws.mark()
		c.post("/api/plugins/execute-command", map[string]any{"commandId": id + ".ask", "detach": true}).Want(200)
		m := ws.waitFor(mark, 10*time.Second, "plugin_input_box_show", func(m map[string]any) bool {
			return m["type"] == "plugin_input_box_show" && dig(m, "data", "title") == "CT ask"
		})
		assertShape(t, "input box", m["data"], obj{
			"requestId": "string", "title": "CT ask", "prompt": "p", "placeholder": "ph", "value?": "string", "password?": "bool",
		})
		return str(dig(m, "data", "requestId"))
	}

	// Answer over HTTP.
	rid := ask()
	// A client that connects while the request waits gets it after hello.
	late := wsDial(t, "/ws/plugins")
	late.waitFor(0, 5*time.Second, "pending input box replayed", isTypeData("plugin_input_box_show", "requestId", rid))
	mark := ws.mark()
	if b := c.post("/api/plugins/respond", map[string]any{"requestId": rid, "value": "hi"}).Want(200).Obj(); b["success"] != true {
		t.Fatalf("respond: %v", b)
	}
	ws.waitFor(mark, 5*time.Second, "plugin_ui_dismiss", isTypeData("plugin_ui_dismiss", "requestId", rid))
	ctWaitStatus(t, c, id, "ask:hi")
	if b := c.post("/api/plugins/respond", map[string]any{"requestId": rid, "value": "again"}).Want(200).Obj(); b["success"] != false {
		t.Fatalf("second respond: %v", b)
	}

	// Cancel over the socket (value null).
	rid = ask()
	mark = ws.mark()
	ws.send(map[string]any{"type": "plugin_ui_respond", "data": map[string]any{"requestId": rid, "value": nil}})
	ws.waitFor(mark, 5*time.Second, "plugin_ui_dismiss", isTypeData("plugin_ui_dismiss", "requestId", rid))
	ctWaitStatus(t, c, id, "ask:cancelled")

	// A non-string value is stringified for an input box.
	rid = ask()
	c.post("/api/plugins/respond", map[string]any{"requestId": rid, "value": 42}).Want(200)
	ctWaitStatus(t, c, id, "ask:42")
}

func TestCtPluginsInputBoxWithoutHost(t *testing.T) {
	c := newClient(t)
	id := ctPluginID("ct-nohost")
	ctInstallPlugin(t, c, id, nil, "")
	// With no /ws/plugins client (and no window), the input box resolves
	// undefined at once.
	b := c.post("/api/plugins/execute-command", map[string]any{"commandId": id + ".ask"}).Want(200).Obj()
	if len(b) != 2 || b["success"] != true || b["result"] != nil {
		t.Fatalf("ask without a host: %v", b)
	}
	ctWaitStatus(t, c, id, "ask:cancelled")
}

func TestCtPluginsProgress(t *testing.T) {
	c := newClient(t)
	id := ctPluginID("ct-prog")
	ctInstallPlugin(t, c, id, nil, "")
	// route: WS /ws/plugins
	ws := wsDial(t, "/ws/plugins")
	ws.waitFor(0, 5*time.Second, "hello", isType("plugin_ui_hello"))

	// route: POST /api/plugins/progress/cancel
	for _, body := range []map[string]any{{}, {"progressId": ""}, {"progressId": 1}} {
		if b := c.post("/api/plugins/progress/cancel", body).Want(400).Obj(); b["error"] != "progressId is required" {
			t.Fatalf("cancel %v: %v", body, b)
		}
	}
	if b := c.post("/api/plugins/progress/cancel", map[string]any{"progressId": "ct-none"}).Want(200).Obj(); b["success"] != false {
		t.Fatalf("cancel unknown: %v", b)
	}

	start := func() string {
		t.Helper()
		mark := ws.mark()
		c.post("/api/plugins/execute-command", map[string]any{"commandId": id + ".progress", "detach": true}).Want(200)
		m := ws.waitFor(mark, 10*time.Second, "plugin_progress_show", isTypeData("plugin_progress_show", "pluginId", id))
		assertShape(t, "progress", m["data"], obj{
			"progressId": "string", "pluginId": id, "title": "CT progress", "cancellable": true, "message?": "string", "percent?": "number",
		})
		return str(dig(m, "data", "progressId"))
	}

	pid := start()
	late := wsDial(t, "/ws/plugins")
	late.waitFor(0, 5*time.Second, "running progress replayed", isTypeData("plugin_progress_show", "progressId", pid))
	mark := ws.mark()
	if b := c.post("/api/plugins/progress/cancel", map[string]any{"progressId": pid}).Want(200).Obj(); b["success"] != true {
		t.Fatalf("cancel: %v", b)
	}
	ws.waitFor(mark, 10*time.Second, "plugin_progress_end", isTypeData("plugin_progress_end", "progressId", pid))
	ctWaitStatus(t, c, id, "progress:cancelled")
	if b := c.post("/api/plugins/progress/cancel", map[string]any{"progressId": pid}).Want(200).Obj(); b["success"] != false {
		t.Fatalf("cancel after end: %v", b)
	}

	// Cancel over the socket.
	c.post("/api/plugins/execute-command", map[string]any{"commandId": id + ".mark"}).Want(200)
	ctWaitStatus(t, c, id, "clicked")
	pid = start()
	mark = ws.mark()
	ws.send(map[string]any{"type": "plugin_progress_cancel", "data": map[string]any{"progressId": pid}})
	ws.waitFor(mark, 10*time.Second, "plugin_progress_end", isTypeData("plugin_progress_end", "progressId", pid))
	ctWaitStatus(t, c, id, "progress:cancelled")
}

func TestCtPluginsUpdates(t *testing.T) {
	c := newClient(t)
	id := ctPluginID("ct-upd")
	ctInstallPlugin(t, c, id, nil, "")

	// route: GET /api/plugins/updates/known
	k := c.get("/api/plugins/updates/known").Want(200).Obj()
	assertShape(t, "known updates", k, obj{"updates": "array"})

	// route: POST /api/plugins/:id/update
	// An unknown id fails before any network.
	if b := c.post("/api/plugins/ct-no-such-plugin/update", nil).Want(500).Obj(); b["error"] != "Plugin not found: ct-no-such-plugin" {
		t.Fatalf("update unknown: %v", b)
	}

	// The update check always fetches the public registry. Route it into a
	// dead proxy so the fetch fails offline; the registry is then empty.
	ctDeadProxy(t, c)
	ws := wsDial(t, "/ws/settings")
	mark := ws.mark()
	// route: GET /api/plugins/updates
	u := c.get("/api/plugins/updates").Want(200).Obj()
	assertShape(t, "updates", u, obj{"updates": "array"})
	for _, x := range u["updates"].([]any) {
		if m, _ := x.(map[string]any); m["pluginId"] == id {
			t.Fatalf("a local fixture has an update: %v", m)
		}
	}
	ev := ws.waitFor(mark, 5*time.Second, "plugin_updates_available", isType("plugin_updates_available"))
	if _, ok := ev["data"].([]any); !ok {
		t.Fatalf("plugin_updates_available data: %v", ev)
	}
	// A local plugin has no update source.
	if b := c.post("/api/plugins/"+esc(id)+"/update", nil).Want(500).Obj(); b["error"] != "No update source available for plugin: "+id {
		t.Fatalf("update local plugin: %v", b)
	}
	if p := c.get("/api/plugins/" + esc(id)).Want(200).Obj(); p["status"] != "enabled" {
		t.Fatalf("failed update changed the plugin: %v", p)
	}
}

// ctDeadProxy points the network proxy at a closed local port with no
// retries, so any outbound (non-loopback) fetch fails fast, and restores the
// previous network settings when the test ends.
func ctDeadProxy(t *testing.T, c *ctClient) {
	t.Helper()
	before := c.get("/api/settings").Want(200).Obj()
	prev, had := before["network"].(map[string]any)
	t.Cleanup(func() {
		if had {
			c.put("/api/settings", map[string]any{"network": prev})
		} else {
			c.put("/api/settings", map[string]any{"network": map[string]any{
				"proxy":         map[string]any{"enabled": false, "type": "http", "host": "", "port": 8080},
				"retryAttempts": 3,
			}})
		}
	})
	net := map[string]any{}
	for k, v := range prev {
		net[k] = v
	}
	net["proxy"] = map[string]any{"enabled": true, "type": "http", "host": "127.0.0.1", "port": 9}
	net["retryAttempts"] = 0
	c.put("/api/settings", map[string]any{"network": net}).Want(200)
}
