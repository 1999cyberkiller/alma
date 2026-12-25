package server

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// G149: with herdr on Go, Go writes Alma's skills and pi's astra-app-live.ts at
// boot (Node's registerHerdrRoutes returns before it), and the lazy boot
// and the setting write pi's extension too.
func TestG149HerdrSkills(t *testing.T) {
	home := t.TempDir()
	for _, d := range []string{".claude", filepath.Join(".pi", "agent"), filepath.Join(".omp", "agent")} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	k := "HOME"
	if runtime.GOOS == "windows" {
		k = "USERPROFILE"
	}
	t.Setenv(herdrSkillsKill, "")
	s := &Server{nodeEnv: []string{k + "=" + home}}
	ctx := context.Background()
	send := filepath.Join(home, ".claude", "skills", "astra-app-send-file", "SKILL.md")
	piSend := filepath.Join(home, ".pi", "agent", "skills", "astra-app-send-file", "SKILL.md")
	ext := filepath.Join(home, ".pi", "agent", "extensions", "astra-app-live.ts")
	ompExt := filepath.Join(home, ".omp", "agent", "extensions", "astra-app-live.ts")
	exists := func(f string) bool { _, err := os.Stat(f); return err == nil }

	// No database (a test's server): nothing.
	s.herdrGoSkills(ctx)
	if exists(send) || exists(ext) || exists(ompExt) {
		t.Fatal("wrote without settings")
	}
	db := g23DB(t)
	mustExec(t, db, `CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL)`)
	s.db = db
	row := func(v string) {
		mustExec(t, db, `INSERT OR REPLACE INTO app_settings (id, settings_data) VALUES ('default', ?)`, v)
	}
	row(`{"general":{"installAgentSkills":false}}`)
	s.herdrGoSkills(ctx)
	if exists(send) || exists(ext) || exists(ompExt) {
		t.Fatal("wrote with the setting off")
	}
	row(`{"general":{}}`)
	s.herdrGoSkills(ctx)
	if !exists(send) || !exists(piSend) || !exists(ext) || !exists(ompExt) {
		t.Fatal("boot with herdr on Go wrote no skills")
	}
	if b, _ := os.ReadFile(ext); string(b) != herdrtranscript.PiLiveExtension {
		t.Fatal("not Alma's extension")
	}
	if b, _ := os.ReadFile(ompExt); string(b) != herdrtranscript.PiLiveExtension {
		t.Fatal("not Alma's omp extension")
	}
	if got := herdrSyncSkills(true, nil, home, s.nodeGetenv); len(got) != 0 {
		t.Fatal("current, written again:", got)
	}

	// The setting turned off and on while Node is idle: the extension too.
	obj := func(v string) *jsonx.Object {
		p, _ := jsonx.Parse([]byte(v))
		o, _ := jsonx.AsObject(p)
		return o
	}
	s.herdrSkillsWritten(obj(`{}`), obj(`{"general":{"installAgentSkills":false}}`))
	if exists(send) || exists(ext) || exists(ompExt) {
		t.Fatal("off left Alma's copies")
	}
	s.installHerdrSkills(ctx, db) // the lazy boot
	if !exists(send) || !exists(ext) || !exists(ompExt) {
		t.Fatal("lazy boot wrote no extension")
	}
	// The user's own copy stays.
	if err := os.WriteFile(ext, []byte("// mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.herdrSkillsWritten(obj(`{}`), obj(`{"general":{"installAgentSkills":false}}`))
	if b, _ := os.ReadFile(ext); string(b) != "// mine\n" {
		t.Fatal("removed the user's extension")
	}
}

// index.ts: the gate returns before the boot sync; syncAgentSkills writes
// pi's extension.
func TestG149HerdrSkillsNodeSource(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "herdr", "index.ts"))
	if err != nil {
		t.Skip(err)
	}
	s := string(src)
	gate := strings.Index(s, "if (process.env.ALMA_GO_HERDR === '1') {\n        goHerdrOptions = options;\n        return;\n    }")
	sync := strings.Index(s, "if (on) syncAgentSkills(true, undefined, off);")
	if gate < 0 || sync < 0 || gate > sync {
		t.Fatal("index.ts: the gate and the boot sync moved", gate, sync)
	}
	for _, want := range []string{
		"const pi = dirs ? [] : syncPiLiveExtensions(on);",
		"on = options.agentSkills?.() ?? true;",
		"off = options.agentSkillsOff?.() ?? [];",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("index.ts lost %q", want)
		}
	}
}
