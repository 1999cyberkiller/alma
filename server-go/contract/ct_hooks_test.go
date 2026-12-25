//go:build contract

package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ctHooksRestore puts the hooks config back when the test ends.
func ctHooksRestore(t *testing.T, c *ctClient) (map[string]any, string) {
	t.Helper()
	b := c.get("/api/hooks").Want(200).Obj()
	orig, _ := b["config"].(map[string]any)
	if orig == nil || orig["hooks"] == nil {
		orig = map[string]any{"hooks": map[string]any{}}
	}
	t.Cleanup(func() { c.put("/api/hooks", map[string]any{"config": orig}) })
	return orig, str(b["configPath"])
}

func ctQuitHook(cmd string, extra map[string]any) map[string]any {
	h := map[string]any{"type": "command", "command": cmd}
	for k, v := range extra {
		h[k] = v
	}
	return map[string]any{"hooks": map[string]any{"app.willQuit": []any{map[string]any{"hooks": []any{h}}}}}
}

func TestCtHooksConfig(t *testing.T) {
	c := newClient(t)
	_, cfgPath := ctHooksRestore(t, c)

	// route: GET /api/hooks
	b := c.get("/api/hooks").Want(200).Obj()
	assertShape(t, "hooks", b, obj{"config": obj{"hooks": "object"}, "configPath": "string"})
	if !strings.HasSuffix(filepath.ToSlash(cfgPath), ".config/astra-app/hooks.json") {
		t.Fatalf("configPath = %q", cfgPath)
	}
	// route: GET /api/hooks/path
	p := c.get("/api/hooks/path").Want(200).Obj()
	assertShape(t, "hooks path", p, obj{"path": cfgPath})

	// route: PUT /api/hooks
	cfg := map[string]any{"hooks": map[string]any{
		"tool.willExecute": []any{map[string]any{"matcher": "^Bash$", "hooks": []any{map[string]any{"type": "command", "command": "true", "timeout": 1000}}}},
	}}
	u := c.put("/api/hooks", map[string]any{"config": cfg}).Want(200).Obj()
	assertShape(t, "saved", u, obj{"config": obj{"hooks": obj{"tool.willExecute": arr{obj{"matcher": "^Bash$", "hooks": arr{obj{"type": "command", "command": "true", "timeout": "number"}}}}}}})
	if len(u) != 1 {
		t.Fatalf("PUT answered extra keys: %v", u)
	}
	// Written to disk as 2-space JSON.
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := json.MarshalIndent(cfg, "", "  ")
	var got, wantV any
	json.Unmarshal(raw, &got)
	json.Unmarshal(want, &wantV)
	if gb, _ := json.Marshal(got); string(gb) != string(mustJSON(wantV)) || !strings.Contains(string(raw), "\n  \"hooks\": {") {
		t.Fatalf("hooks.json = %s", raw)
	}
	if g := c.get("/api/hooks").Want(200).Obj(); dig(g, "config", "hooks", "tool.willExecute", 0, "matcher") != "^Bash$" {
		t.Fatalf("GET after PUT: %v", g)
	}

	// A PUT without a config object is a 400 and changes nothing.
	for _, body := range []any{map[string]any{}, map[string]any{"config": []any{}}, map[string]any{"config": "x"}, nil} {
		wantErr(t, c.put("/api/hooks", body), 400, "config (object) is required")
	}
	if g := c.get("/api/hooks").Want(200).Obj(); dig(g, "config", "hooks", "tool.willExecute", 0, "matcher") != "^Bash$" {
		t.Fatalf("a failed PUT changed the config: %v", g)
	}
}

func TestCtHooksReload(t *testing.T) {
	c := newClient(t)
	_, cfgPath := ctHooksRestore(t, c)
	c.put("/api/hooks", map[string]any{"config": map[string]any{"hooks": map[string]any{}}}).Want(200)

	// route: POST /api/hooks/reload
	cfg := map[string]any{"hooks": map[string]any{"session.start": []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "true"}}}}}}
	if err := os.WriteFile(cfgPath, mustJSON(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	b := c.post("/api/hooks/reload", nil).Want(200).Obj()
	assertShape(t, "reloaded", b, obj{"config": obj{"hooks": obj{"session.start": "array"}}})
	if g := c.get("/api/hooks").Want(200).Obj(); dig(g, "config", "hooks", "session.start", 0, "hooks", 0, "command") != "true" {
		t.Fatalf("GET after reload: %v", g)
	}

	// A file without "hooks" gets an empty map.
	if err := os.WriteFile(cfgPath, []byte(`{"other":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	b = c.post("/api/hooks/reload", nil).Want(200).Obj()
	assertShape(t, "no hooks key", b, obj{"config": obj{"hooks": "object", "other": "number"}})
	if h := dig(b, "config", "hooks").(map[string]any); len(h) != 0 {
		t.Fatalf("hooks = %v, want {}", h)
	}

	// Invalid JSON and a missing file reload as an empty config.
	if err := os.WriteFile(cfgPath, []byte(`{not json`), 0o644); err != nil {
		t.Fatal(err)
	}
	b = c.post("/api/hooks/reload", nil).Want(200).Obj()
	if len(b) != 1 || len(dig(b, "config").(map[string]any)) != 1 || len(dig(b, "config", "hooks").(map[string]any)) != 0 {
		t.Fatalf("invalid JSON reload: %v", b)
	}
	os.Remove(cfgPath)
	b = c.post("/api/hooks/reload", nil).Want(200).Obj()
	if len(dig(b, "config", "hooks").(map[string]any)) != 0 {
		t.Fatalf("missing file reload: %v", b)
	}
	// The file watcher also reloads on its own after an external edit.
	if err := os.WriteFile(cfgPath, mustJSON(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "watcher reload", func() bool {
		return dig(c.get("/api/hooks").Want(200).Obj(), "config", "hooks", "session.start") != nil
	})
}

func TestCtHooksAppWillQuit(t *testing.T) {
	c := newClient(t)
	ctHooksRestore(t, c)
	c.put("/api/hooks", map[string]any{"config": map[string]any{"hooks": map[string]any{}}}).Want(200)

	// route: POST /api/hooks/app-will-quit
	b := c.post("/api/hooks/app-will-quit", nil).Want(200).Obj()
	assertShape(t, "no hooks", b, obj{"hooks": "number", "cancel": false})
	base := b["hooks"].(float64)

	out := filepath.Join(t.TempDir(), "stdin.json")
	quit := func(cfg map[string]any) map[string]any {
		t.Helper()
		c.put("/api/hooks", map[string]any{"config": cfg}).Want(200)
		return c.post("/api/hooks/app-will-quit", nil).Want(200).Obj()
	}

	// Exit 2 blocks the quit; the command gets {hook, input, matcher} on stdin.
	b = quit(ctQuitHook("cat > '"+out+"'; exit 2", nil))
	assertShape(t, "blocked", b, obj{"hooks": "number", "cancel": true})
	if b["hooks"] != base+1 {
		t.Fatalf("hooks = %v, want %v", b["hooks"], base+1)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var stdin map[string]any
	if err := json.Unmarshal(raw, &stdin); err != nil {
		t.Fatalf("hook stdin %q: %v", raw, err)
	}
	assertShape(t, "hook stdin", stdin, obj{"hook": "app.willQuit", "input": "object", "matcher": ""})

	// Exit 0 allows it; a {"decision":"block"} line on stdout blocks it.
	if b = quit(ctQuitHook("exit 0", nil)); b["cancel"] != false {
		t.Fatalf("exit 0: %v", b)
	}
	if b = quit(ctQuitHook(`echo noise; echo '{"decision":"block","reason":"ct"}'`, nil)); b["cancel"] != true {
		t.Fatalf("decision block: %v", b)
	}
	if b = quit(ctQuitHook("exit 1", nil)); b["cancel"] != false {
		t.Fatalf("exit 1: %v", b)
	}
	// A disabled command is not registered.
	if b = quit(ctQuitHook("exit 2", map[string]any{"enabled": false})); b["hooks"] != base || b["cancel"] != false {
		t.Fatalf("disabled: %v", b)
	}
	// A command that times out does not block.
	if b = quit(ctQuitHook("sleep 5; exit 2", map[string]any{"timeout": 200})); b["cancel"] != false {
		t.Fatalf("timed out: %v", b)
	}
	// The endpoint answers within its 3s bound even when hooks run longer.
	start := time.Now()
	b = quit(ctQuitHook("sleep 6; exit 2", map[string]any{"timeout": 8000}))
	if d := time.Since(start); d > 5*time.Second || d < 2500*time.Millisecond {
		t.Fatalf("slow hook answered after %s, want ~3s", d)
	}
	if b["cancel"] != false {
		t.Fatalf("slow hook: %v", b)
	}
	// Removing the hook takes effect at once.
	c.put("/api/hooks", map[string]any{"config": map[string]any{"hooks": map[string]any{}}}).Want(200)
	if b = c.post("/api/hooks/app-will-quit", nil).Want(200).Obj(); b["hooks"] != base {
		t.Fatalf("after clearing: %v", b)
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
