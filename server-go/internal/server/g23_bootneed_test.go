package server

import (
	"context"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/store"
)

func g23DB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		`CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT NOT NULL, is_generating BOOLEAN DEFAULT FALSE, prompt_app_id TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL)`,
		`CREATE TABLE chat_messages (id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, message TEXT NOT NULL, timestamp TEXT NOT NULL)`,
		`CREATE TABLE migrations (name TEXT PRIMARY KEY, executed_at TEXT)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func TestHerdrBootNeed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("herdr is never ruled out on Windows")
	}
	// A short HOME: a socket path past sun_path's 104 bytes fails otherwise.
	home, err := os.MkdirTemp("/tmp", "g23h")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	vars := map[string]string{"HOME": home, "PATH": filepath.Join(home, "nobin")}
	env := func(k string) string { return vars[k] }
	need := func() string { return herdrBootNeed(env, vars["HOME"]) }
	if got := need(); got != "" {
		t.Fatalf("no herdr: %q", got)
	}
	// herdr P1b: herdr on the machine is watched by Go, not a boot wake.
	_ = os.MkdirAll(filepath.Join(home, ".local", "state", "herdr-core"), 0o700)
	vars["ALMA_HERDR_SESSION"] = "s"
	if got := need(); got != "" {
		t.Fatalf("inside a herdr session: %q", got)
	}
	delete(vars, "ALMA_HERDR_SESSION")
	if got := need(); got != "" {
		t.Fatalf("herdr-core state: %q", got)
	}
	// An installed Herdr Core is started at boot by Go (herdr P1c), or by
	// Node with herdrCoreKill.
	bin := filepath.Join(home, ".local", "bin", "herdr-core")
	_ = os.MkdirAll(filepath.Dir(bin), 0o755)
	_ = os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755)
	if got := need(); got != "" {
		t.Fatalf("core installed: %q", got)
	}
	t.Setenv(herdrCoreKill, "1")
	if got := need(); got != "herdr core autostart" {
		t.Fatalf("core installed, kill switch: %q", got)
	}
	vars["ALMA_HERDR_AUTOSTART"] = "0"
	if got := need(); got != "" {
		t.Fatalf("autostart off: %q", got)
	}
	delete(vars, "ALMA_HERDR_AUTOSTART")
	vars["ALMA_HERDR_SESSION"] = "s"
	if got := need(); got != "" {
		t.Fatalf("a named session has no setup: %q", got)
	}
	delete(vars, "ALMA_HERDR_SESSION")
	t.Setenv(herdrCoreKill, "")
	os.Remove(bin)
	// The kill switch: anything of herdr wakes Node, as before.
	t.Setenv(herdrBootKill, "1")
	if got := need(); got != "herdr present" {
		t.Fatalf("kill switch, herdr-core state: %q", got)
	}
	os.RemoveAll(filepath.Join(home, ".local"))
	if got := need(); got != "" {
		t.Fatalf("kill switch, no herdr: %q", got)
	}
	vars["HOME"] = ""
	if got := need(); got == "" {
		t.Fatal("no HOME: herdr can't be ruled out")
	}
}

func TestInterruptedToolNeed(t *testing.T) {
	ctx := context.Background()
	db := g23DB(t)
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	iso := func(d time.Duration) string { return now.Add(-d).Format("2006-01-02T15:04:05.000Z") }
	thread := func(id, updated, app string) {
		t.Helper()
		var a any
		if app != "" {
			a = app
		}
		if _, err := db.Exec(`INSERT INTO chat_threads (id, title, prompt_app_id, created_at, updated_at) VALUES (?, 't', ?, ?, ?)`, id, a, updated, updated); err != nil {
			t.Fatal(err)
		}
	}
	msg := func(id, thread, ts, body string) {
		t.Helper()
		if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, message, timestamp) VALUES (?, ?, ?, ?)`, id, thread, body, ts); err != nil {
			t.Fatal(err)
		}
	}
	const pending = `{"role":"assistant","parts":[{"type":"text","text":"x"},{"type":"tool-bash","state":"input-available"}]}`
	if got := interruptedToolNeed(ctx, db, now); got != "" {
		t.Fatalf("no threads: %q", got)
	}
	thread("old", iso(31*time.Minute), "")
	msg("o1", "old", iso(31*time.Minute), pending)
	thread("app", iso(time.Minute), "pa")
	msg("a1", "app", iso(time.Minute), pending)
	thread("done", iso(time.Minute), "")
	msg("d1", "done", iso(2*time.Minute), pending)
	msg("d2", "done", iso(time.Minute), `{"role":"assistant","parts":[{"type":"tool-bash","state":"output-available"}]}`)
	thread("user", iso(time.Minute), "")
	msg("u1", "user", iso(time.Minute), `{"role":"user","parts":[{"type":"tool-bash","state":"input-available"}]}`)
	if got := interruptedToolNeed(ctx, db, now); got != "" {
		t.Fatalf("stale, prompt-app, finished and user rows: %q", got)
	}
	thread("live", iso(10*time.Minute), "")
	msg("l1", "live", iso(10*time.Minute), `{"role":"assistant","parts":[{"type":"dynamic-tool","state":"output-error","errorText":"Interrupted (app restarted)"}]}`)
	if got := interruptedToolNeed(ctx, db, now); got != "interrupted tool calls to resume" {
		t.Fatalf("an interrupted call in the window: %q", got)
	}
	if _, err := db.Exec(`DELETE FROM chat_threads WHERE id = 'live'`); err != nil {
		t.Fatal(err)
	}
	// An unparseable updated_at is NaN in Node: never skipped. The message
	// stored as a JSON string is parsed twice.
	thread("nan", "garbage", "")
	inner := jsonx.Marshal(pending)
	msg("n1", "nan", iso(0), string(inner))
	if got := interruptedToolNeed(ctx, db, now); got != "interrupted tool calls to resume" {
		t.Fatalf("NaN date, string message: %q", got)
	}
}

func TestLastInterrupted(t *testing.T) {
	for body, want := range map[string]bool{
		`{"role":"assistant","parts":[{"type":"tool-x","state":"input-streaming"}]}`:                 true,
		`{"role":"assistant","parts":[{"type":"tool-x","state":"output-error","errorText":"boom"}]}`: false,
		`{"role":"assistant","parts":[{"type":"text","state":"input-available"}]}`:                   false,
		`{"role":"assistant"}`:                      false,
		`not json`:                                  false,
		`{"role":"assistant","parts":"no"}`:         false,
		`{"role":"assistant","parts":[1,null,"x"]}`: false,
	} {
		if got := lastInterrupted(body); got != want {
			t.Errorf("%s: %v, want %v", body, got, want)
		}
	}
}

func TestPlainSecretsNeed(t *testing.T) {
	t.Setenv("ALMA_NODE_SECRET_VALUES", "1") // Node seals them (G332 off)
	ctx := context.Background()
	db := g23DB(t)
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if got := plainSecretsNeed(ctx, db, key); got != "" {
		t.Fatalf("no secrets table: %q", got)
	}
	if _, err := db.Exec(`CREATE TABLE secrets (name TEXT PRIMARY KEY, encrypted_value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	_, _ = db.Exec(`INSERT INTO secrets VALUES ('sealed', 'v1:abc'), ('empty', 'plain:')`)
	if got := plainSecretsNeed(ctx, db, key); got != "" {
		t.Fatalf("sealed and empty plain rows: %q", got)
	}
	_, _ = db.Exec(`INSERT INTO secrets VALUES ('p', 'plain:aGk=')`)
	if got := plainSecretsNeed(ctx, db, key); got != "secrets to seal" {
		t.Fatalf("a plain row with the key: %q", got)
	}
	for _, k := range []string{"", "short", base64.StdEncoding.EncodeToString(make([]byte, 16))} {
		if got := plainSecretsNeed(ctx, db, k); got != "" {
			t.Errorf("key %q: no keychain, nothing sealed: %q", k, got)
		}
	}
}

func TestHooksHas(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hooks.json")
	if hooksHas(p, "app.ready") {
		t.Fatal("no file")
	}
	for body, want := range map[string]bool{
		`{"hooks":{"app.ready":[{"hooks":[]}]}}`: true,
		`{"hooks":{"app.willQuit":[]}}`:          false,
		`{"hooks":null}`:                         false,
		`{}`:                                     false,
		`{broken`:                                true,
		`[]`:                                     true,
		`{"hooks":[]}`:                           true,
	} {
		_ = os.WriteFile(p, []byte(body), 0o600)
		if got := hooksHas(p, "app.ready"); got != want {
			t.Errorf("%s: %v, want %v", body, got, want)
		}
	}
	_ = os.WriteFile(p, []byte(`{"hooks":{"app.willQuit":[]}}`), 0o600)
	if !hooksWillQuit(p) {
		t.Fatal("hooksWillQuit reads the same file")
	}
}

func TestLegacyImageRows(t *testing.T) {
	ctx := context.Background()
	db := g23DB(t)
	if got := legacyImageRows(ctx, db); got != 0 {
		t.Fatalf("empty: %d", got)
	}
	_, _ = db.Exec(`INSERT INTO chat_messages VALUES ('a', 't', '{"parts":[{"type":"file","url":"https://x/y.png"}]}', 't')`)
	if got := legacyImageRows(ctx, db); got != 0 {
		t.Fatalf("a URL image: %d", got)
	}
	_, _ = db.Exec(`INSERT INTO chat_messages VALUES ('b', 't', '{"parts":[{"url":"data:image/png;base64,AAAA"}]}', 't')`)
	if got := legacyImageRows(ctx, db); got != 1 {
		t.Fatalf("a data URL: %d", got)
	}
	_, _ = db.Exec(`DELETE FROM chat_messages WHERE id = 'b'`)
	_, _ = db.Exec(`INSERT INTO chat_messages VALUES ('c', 't', '{"image_base64":"AAAA"}', 't')`)
	if got := legacyImageRows(ctx, db); got != 1 {
		t.Fatalf("image_base64: %d", got)
	}
}

func TestLegacyImageProbeMarks(t *testing.T) {
	ctx := context.Background()
	db := g23DB(t)
	s := &Server{} // not lazy: nodeIdle is false, so the probe stops after the wait
	s.legacyImageProbe(ctx, db, 0)
	var n int
	_ = db.QueryRow(`SELECT COUNT(*) FROM migrations`).Scan(&n)
	if n != 0 {
		t.Fatal("a Node that is up sweeps for itself")
	}
	_, _ = db.Exec(`INSERT INTO migrations VALUES (?, 'x')`, legacyImageSweepDone)
	done := make(chan struct{})
	go func() { s.legacyImageProbe(ctx, db, time.Hour); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a marked sweep does not wait")
	}
}

func TestComputerUseScript(t *testing.T) {
	root := t.TempDir()
	res := filepath.Join(root, "Resources")
	dirname := filepath.Join(root, "srv", "a", "b")
	_ = os.MkdirAll(dirname, 0o755)
	if got := computerUseScript(res, dirname, ""); got != "" {
		t.Fatalf("none there: %q", got)
	}
	up := filepath.Join(root, "srv", "bin", computerUseScriptName)
	_ = os.MkdirAll(filepath.Dir(up), 0o755)
	_ = os.WriteFile(up, nil, 0o644)
	if got := computerUseScript(res, dirname, ""); got != up {
		t.Fatalf("two levels up: %q", got)
	}
	cli := filepath.Join(res, "cli", computerUseScriptName)
	_ = os.MkdirAll(filepath.Dir(cli), 0o755)
	_ = os.WriteFile(cli, nil, 0o644)
	if got := computerUseScript(res, dirname, ""); got != cli {
		t.Fatalf("resources/cli comes first: %q", got)
	}
}

func TestComputerUseEntry(t *testing.T) {
	p := filepath.Join(t.TempDir(), "alma", "mcp.json")
	read := func() *jsonx.Object {
		t.Helper()
		c, err := mcpclient.ReadConfig(p)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	entry := func() string {
		s, _ := jsonx.AsObject(read().Val("mcpServers"))
		e, _ := jsonx.AsObject(s.Val("computer-use"))
		if e == nil {
			return ""
		}
		return jsonx.MarshalString(e)
	}
	computerUseEntry(p, "/n/node", "/r/cli/alma-computer-use-mcp.mjs")
	if got := entry(); got != `{"command":"/n/node","args":["/r/cli/alma-computer-use-mcp.mjs"]}` {
		t.Fatalf("new file: %s", got)
	}
	past := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	_ = os.Chtimes(p, past, past)
	computerUseEntry(p, "/n/node", "/r/cli/alma-computer-use-mcp.mjs")
	if st, _ := os.Stat(p); !st.ModTime().Equal(past) {
		t.Fatal("the same entry is not written again")
	}
	// An old Alma path is ours: replaced.
	computerUseEntry(p, "/n2/node", "/r2/cli/alma-computer-use-mcp.mjs")
	if got := entry(); !strings.Contains(got, "/n2/node") {
		t.Fatalf("our old entry replaced: %s", got)
	}
	// The user's own computer-use server stays, and other servers too.
	_ = os.WriteFile(p, []byte(`{"mcpServers":{"computer-use":{"command":"npx","args":["their-cu"]},"x":{"command":"y"}}}`), 0o600)
	computerUseEntry(p, "/n/node", "/r/cli/alma-computer-use-mcp.mjs")
	if got := entry(); got != `{"command":"npx","args":["their-cu"]}` {
		t.Fatalf("the user's entry: %s", got)
	}
	_ = os.WriteFile(p, []byte(`{"mcpServers":{"x":{"command":"y"}}}`), 0o600)
	computerUseEntry(p, "/n/node", "/r/cli/alma-computer-use-mcp.mjs")
	s, _ := jsonx.AsObject(read().Val("mcpServers"))
	if !s.Has("x") || !s.Has("computer-use") {
		t.Fatalf("added beside the others: %s", jsonx.MarshalString(s))
	}
}

func TestSafeStorageKey(t *testing.T) {
	k := make([]byte, 32)
	k[0] = 0xfb
	for v, want := range map[string]bool{
		base64.StdEncoding.EncodeToString(k):    true,
		base64.RawURLEncoding.EncodeToString(k): true,
		"":                                      false,
		"!!!":                                   false,
		" " + base64.StdEncoding.EncodeToString(k) + "\n": true,
		base64.StdEncoding.EncodeToString(k[:31]):         false,
	} {
		if got := safeStorageKey(v); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
}

func TestLazyOffReason(t *testing.T) {
	for _, c := range []struct {
		env  map[string]string
		inGo bool
		want string
	}{
		{nil, true, ""},
		{map[string]string{"ALMA_GO_LAZY_NODE": "1"}, true, ""},
		{map[string]string{"ALMA_GO_LAZY_NODE": ""}, true, ""},
		{map[string]string{"ALMA_GO_LAZY_NODE": "0"}, true, "kill switch ALMA_GO_LAZY_NODE=0"},
		{map[string]string{"ALMA_NODE_GEN_LAZY": "1"}, true, "kill switch ALMA_NODE_GEN_LAZY=1"},
		{nil, false, "boot steps left to Node (a G18d kill switch)"},
	} {
		if got := lazyOffReason(func(k string) string { return c.env[k] }, c.inGo); got != c.want {
			t.Errorf("%v %v: %q, want %q", c.env, c.inGo, got, c.want)
		}
	}
}

// herdr P1: a lazy boot installs the skills Node's boot would; with the
// kill switch it leaves them to a woken Node instead.
func TestHerdrSkillsBoot(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	k := "HOME"
	if runtime.GOOS == "windows" {
		k = "USERPROFILE"
	}
	s := &Server{nodeEnv: []string{k + "=" + home}}
	t.Setenv(herdrSkillsKill, "1")
	if got := s.herdrSkillsNeed(context.Background(), nil); got != "herdr skills to install" {
		t.Fatalf("kill switch: %q", got)
	}
	s.installHerdrSkills(context.Background(), nil)
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills")); err == nil {
		t.Fatal("kill switch: Go wrote the skills")
	}
	t.Setenv(herdrSkillsKill, "")
	if got := s.herdrSkillsNeed(context.Background(), nil); got != "" {
		t.Fatalf("no kill switch: %q", got)
	}
	s.installHerdrSkills(context.Background(), nil)
	for _, name := range []string{"astra-app-send-file", "astra-app-swarm", "astra-app-lead"} {
		if _, err := os.Stat(filepath.Join(home, ".claude", "skills", name, "SKILL.md")); err != nil {
			t.Fatalf("%s not installed: %v", name, err)
		}
	}
	t.Setenv(herdrSkillsKill, "1")
	if got := s.herdrSkillsNeed(context.Background(), nil); got != "" {
		t.Fatalf("kill switch, skills current: %q", got)
	}
}

// herdr P1 drift (Node 0.4.1255): Settings → General → "Install Alma's
// skills for coding agents". Off, a lazy boot installs nothing (and its kill
// switch wakes nothing); turning it off while Node is idle removes Alma's
// copies, turning it back on installs them.
func TestHerdrSkillsSetting(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	k := "HOME"
	if runtime.GOOS == "windows" {
		k = "USERPROFILE"
	}
	s := &Server{nodeEnv: []string{k + "=" + home}}
	ctx := context.Background()
	db := g23DB(t)
	if _, err := db.Exec(`CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	row := func(v string) {
		t.Helper()
		if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings (id, settings_data) VALUES ('default', ?)`, v); err != nil {
			t.Fatal(err)
		}
	}
	send := filepath.Join(home, ".claude", "skills", "astra-app-send-file", "SKILL.md")
	swarm := filepath.Join(home, ".claude", "skills", "astra-app-swarm", "SKILL.md")
	exists := func(f string) bool { _, err := os.Stat(f); return err == nil }

	// The stored row: no row, an unreadable one and an odd one are on (Node's catch).
	for v, want := range map[string]bool{
		`{"general":{"installAgentSkills":false}}`: false,
		`{"general":{"installAgentSkills":true}}`:  true,
		`{"general":{}}`: true,
		`not json`:       true,
		`[1]`:            true,
		`null`:           true,
	} {
		row(v)
		if got := agentSkillsStored(ctx, db); got != want {
			t.Errorf("stored %s: %v, want %v", v, got, want)
		}
	}
	if _, err := db.Exec(`DELETE FROM app_settings`); err != nil {
		t.Fatal(err)
	}
	if !agentSkillsStored(ctx, db) {
		t.Error("no row: off")
	}

	// off at boot: nothing installed, nothing for Node to do.
	row(`{"general":{"installAgentSkills":false}}`)
	t.Setenv(herdrSkillsKill, "1")
	if got := s.herdrSkillsNeed(ctx, db); got != "" {
		t.Fatalf("kill switch, setting off: %q", got)
	}
	t.Setenv(herdrSkillsKill, "")
	s.installHerdrSkills(ctx, db)
	if exists(send) || exists(swarm) {
		t.Fatal("setting off: the boot installed the skills")
	}

	// on at boot: installed.
	row(`{"general":{"installAgentSkills":true}}`)
	s.installHerdrSkills(ctx, db)
	if !exists(send) || !exists(swarm) {
		t.Fatal("setting on: the boot did not install the skills")
	}

	obj := func(v string) *jsonx.Object {
		t.Helper()
		p, err := jsonx.Parse([]byte(v))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(p)
		return o
	}
	on, off := obj(`{"general":{"installAgentSkills":true}}`), obj(`{"general":{"installAgentSkills":false}}`)
	// A write that leaves the setting as it was does nothing (the user's
	// removal by hand stays).
	if err := os.RemoveAll(filepath.Dir(swarm)); err != nil {
		t.Fatal(err)
	}
	s.herdrSkillsWritten(nil, on)
	if exists(swarm) {
		t.Fatal("an unchanged setting synced")
	}
	// on → off: Alma's copies and their empty folders go.
	s.herdrSkillsWritten(on, off)
	if exists(send) || exists(filepath.Dir(send)) || exists(filepath.Dir(swarm)) {
		t.Fatal("on → off left Alma's copies")
	}
	if !exists(filepath.Join(home, ".claude", "skills")) {
		t.Fatal("the agent's skills folder was removed")
	}
	// off → on (no general, so on): installed again.
	s.herdrSkillsWritten(off, obj(`{}`))
	if !exists(send) || !exists(swarm) {
		t.Fatal("off → on did not install the skills")
	}
	// The kill switch with no lazy child: Go removes nothing.
	t.Setenv(herdrSkillsKill, "1")
	s.herdrSkillsWritten(on, off)
	if !exists(send) {
		t.Fatal("kill switch: Go removed the skills")
	}
}
