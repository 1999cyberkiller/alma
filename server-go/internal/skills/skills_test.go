package skills

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const schema = `CREATE TABLE skills (id TEXT PRIMARY KEY, path TEXT NOT NULL, enabled INTEGER NOT NULL DEFAULT 1, sort_order INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL);
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL);
CREATE TABLE workspaces (id TEXT PRIMARY KEY, path TEXT NOT NULL, remote_host_id TEXT)`

type fakeBridge struct {
	bundled string
	envErr  error
	envN    int
	remote  map[string][]any
	effects []*jsonx.Object
}

func (f *fakeBridge) SkillsEnv(context.Context) (string, error) {
	f.envN++
	return f.bundled, f.envErr
}

func (f *fakeBridge) SkillsRemoteScan(_ context.Context, host, ws string) ([]any, error) {
	l, ok := f.remote[host+"|"+ws]
	if !ok {
		return nil, errors.New("no host")
	}
	return l, nil
}

func (f *fakeBridge) SkillsEffect(_ context.Context, e *jsonx.Object) error {
	f.effects = append(f.effects, e)
	return nil
}

func (f *fakeBridge) last(t *testing.T) string {
	t.Helper()
	if len(f.effects) == 0 {
		t.Fatal("no effect")
	}
	return string(jsonx.Marshal(f.effects[len(f.effects)-1]))
}

type env struct {
	home, bundled string
	db            *sql.DB
	br            *fakeBridge
	svc           *Service
	reg           *router.Registry
}

func setup(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	e := &env{home: filepath.Join(root, "home"), bundled: filepath.Join(root, "app", "bundled-skills")}
	os.MkdirAll(e.home, 0o755)
	e.db = routetest.DB(t, schema)
	e.br = &fakeBridge{bundled: e.bundled}
	e.svc = &Service{DB: func() *sql.DB { return e.db }, Bridge: e.br, Home: func() (string, error) { return e.home, nil }}
	e.reg = router.New("")
	e.svc.Register(e.reg)
	return e
}

func md(name, desc, extra, body string) string {
	return "---\nname: " + name + "\ndescription: " + desc + "\n" + extra + "---\n" + body
}

func write(t *testing.T, root, dir, content string) string {
	t.Helper()
	p := filepath.Join(root, dir)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func (e *env) personal() string { return filepath.Join(e.home, ".config", "astra-app", "skills") }

func names(t *testing.T, v any) []string {
	t.Helper()
	var out []string
	for _, x := range v.([]any) {
		o := x.(*jsonx.Object)
		out = append(out, o.Val("name").(string)+":"+o.Val("source").(string))
	}
	return out
}

func list(t *testing.T, e *env, target string) []any {
	t.Helper()
	return routetest.Obj(t, e.reg, "GET", target, "", 200).Val("skills").([]any)
}

func refresh(t *testing.T, e *env, body string) []any {
	t.Helper()
	return routetest.Obj(t, e.reg, "POST", "/api/skills/refresh", body, 200).Val("skills").([]any)
}

func TestParseSkillMd(t *testing.T) {
	meta, body, ok := parseSkillMd("---\r\nname: a\r\ndescription: d\r\nlicense: 3\r\nallowed-tools:\r\n  - Bash\r\nalways-inject: true\r\nmetadata:\r\n  k: v\r\n  n: ~\r\n  q: \"true\"\r\n  h: 0x1F\r\n  o: 0o17\r\n  f: .5\r\n  y: yes\r\n---\r\n\r\n  # Body\r\n\r\n")
	if !ok {
		t.Fatal("not parsed")
	}
	if body != "# Body" {
		t.Fatalf("body %q", body)
	}
	if s := string(jsonx.Marshal(meta)); s != `{"name":"a","description":"d","license":3,"allowed-tools":["Bash"],"always-inject":true,"metadata":{"k":"v","n":null,"q":"true","h":31,"o":15,"f":0.5,"y":"yes"}}` {
		t.Fatalf("meta %s", s)
	}
	for _, bad := range []string{
		"no frontmatter",
		"---\nname: a\n---\nx",                         // no description
		"---\nname: a\ndescription: \"\"\n---\nx",      // empty description
		"---\nname: 1\ndescription: d\n---\nx",         // name is a number
		"---\nname: a\nname: b\ndescription: d\n---\n", // duplicate key
		"\ufeff---\nname: a\ndescription: d\n---\n",    // BOM
		"---\n- a\n---\n",                              // not a mapping
		"---\nname: [a\ndescription: d\n---\n",         // syntax error
	} {
		if _, _, ok := parseSkillMd(bad); ok {
			t.Fatalf("parsed %q", bad)
		}
	}
	// "\n---" ends the frontmatter even without a newline after it.
	if _, b, ok := parseSkillMd("---\nname: a\ndescription: d\n---"); !ok || b != "" {
		t.Fatalf("no body: %v %q", ok, b)
	}
}

func TestResolvePlain(t *testing.T) {
	for in, want := range map[string]any{
		"": nil, "~": nil, "Null": nil, "NULL": nil, "nUll": "nUll",
		"true": true, "False": false, "TRUE": true, "yes": "yes", "on": "on",
		"12": 12.0, "+12": 12.0, "-3": -3.0, "0o17": 15.0, "0x1f": 31.0, "017": 17.0,
		"1.5": 1.5, "1.": 1.0, ".5": 0.5, "1e3": 1000.0, "1_000": "1_000", "0b1": "0b1",
	} {
		got, _ := resolvePlain(in)
		if got != want {
			t.Fatalf("%q: %#v, want %#v", in, got, want)
		}
	}
	if v, _ := resolvePlain(".nan"); !math.IsNaN(v.(float64)) {
		t.Fatal(".nan")
	}
	if v, _ := resolvePlain("-.inf"); !math.IsInf(v.(float64), -1) {
		t.Fatal("-.inf")
	}
	// Aliases resolve; << is a plain key (no merge in YAML 1.2).
	v, err := parseYAML("a: &x {k: 1}\nb: *x\n<<: *x\n")
	if err != nil {
		t.Fatal(err)
	}
	if s := string(jsonx.Marshal(v)); s != `{"a":{"k":1},"b":{"k":1},"<<":{"k":1}}` {
		t.Fatal(s)
	}
	// Integer-like keys come first, as in a JS object; null is "".
	v, _ = parseYAML("b: 1\n2: x\n~: n\n")
	if s := string(jsonx.Marshal(v)); s != `{"2":"x","b":1,"":"n"}` {
		t.Fatal(s)
	}
	if _, err := parseYAML("a: 1\n---\nb: 2\n"); err == nil {
		t.Fatal("two documents parsed")
	}
}

func TestMergePriority(t *testing.T) {
	e := setup(t)
	write(t, e.bundled, "web", md("web", "bundled web", "", "b"))
	write(t, e.bundled, "herdr", md("herdr", "bundled herdr", "", "b"))
	write(t, e.bundled, "deploy", md("Deploy", "bundled deploy", "", "b"))
	write(t, e.personal(), "web", md("web", "personal web", "", "p"))                                 // cannot shadow bundled
	write(t, e.personal(), "mine", md("mine", "personal", "", "p"))                                   // personal
	write(t, filepath.Join(e.home, ".claude", "skills"), "mine", md("Mine", "claude", "", "c"))       // personal wins
	write(t, filepath.Join(e.home, ".codex", "skills"), "deploy", md("deploy", "codex", "", "x"))     // codex overrides bundled
	write(t, filepath.Join(e.home, ".codex", "skills"), "herdr", md("herdr", "codex herdr", "", "x")) // pinned
	write(t, filepath.Join(e.home, ".agents", "skills"), "ag", md("ag", "agents", "", "a"))
	os.WriteFile(filepath.Join(e.home, ".agents", "skills", "file"), []byte("x"), 0o644) // not a dir
	plug := filepath.Join(e.home, "plug")
	write(t, filepath.Join(plug, "skills"), "mk", md("mk", "market", "", "m"))
	os.MkdirAll(filepath.Join(e.home, ".claude", "plugins"), 0o755)
	os.WriteFile(filepath.Join(e.home, ".claude", "plugins", "installed_plugins.json"), []byte(`{"plugins":{"p@m":[{"installPath":`+string(jsonx.Marshal(plug))+`}]}}`), 0o644)
	ws := filepath.Join(e.home, "proj")
	write(t, filepath.Join(ws, ".claude", "skills"), "pj", md("pj", "from claude", "", "c"))
	almaPJ := write(t, filepath.Join(ws, ".alma", "skills"), "pj", md("pj", "from alma", "", "a"))
	write(t, filepath.Join(ws, ".alma", "skills"), "herdr", md("herdr", "project herdr", "", "a")) // pinned

	got := refresh(t, e, `{"workspacePath":`+string(jsonx.Marshal(ws))+`}`)
	// Merge order: project, marketplace, agents, codex, claude-code (replaced
	// in place by personal), then bundled fills the names left.
	if g := strings.Join(names(t, got), " "); g != "pj:project mk:marketplace ag:agents deploy:codex mine:personal herdr:bundled web:bundled" {
		t.Fatalf("merge: %s", g)
	}
	for _, x := range got {
		o := x.(*jsonx.Object)
		if o.Val("name") == "pj" && o.Val("path") != almaPJ {
			t.Fatalf("project: .alma wins: %v", o.Val("path"))
		}
		if o.Has("content") || o.Has("fullContent") {
			t.Fatal("list carries content")
		}
		if o.Val("sortOrder") == nil || o.Val("enabled") != true {
			t.Fatalf("state: %s", jsonx.Marshal(o))
		}
	}
	// Key order of a skill.
	full := routetest.Obj(t, e.reg, "GET", "/api/skills/"+skillID(almaPJ), "", 200)
	if k := strings.Join(full.Keys(), ","); k != "id,name,description,content,fullContent,path,source,enabled,sortOrder,updatedAt" {
		t.Fatalf("keys %s", k)
	}
	if e.br.envN != 1 {
		t.Fatalf("env asked %d times", e.br.envN)
	}
	if s := e.br.last(t); !strings.HasPrefix(s, `{"refresh":{"workspacePath":`) || !strings.Contains(s, `"broadcast":{"type":"skills_refreshed","data":[`) {
		t.Fatalf("effect %s", s)
	}

	// Disabled folders drop their skills.
	e.db.Exec(`INSERT INTO app_settings VALUES ('default', '{"skillFolders":{"codex":false,"claudePlugins":false,"agents":true}}')`)
	got = refresh(t, e, `{}`)
	if g := strings.Join(names(t, got), " "); g != "ag:agents mine:personal Deploy:bundled herdr:bundled web:bundled" {
		t.Fatalf("disabled: %s", g)
	}
}

func TestCacheWindowAndSort(t *testing.T) {
	e := setup(t)
	a := write(t, e.personal(), "a", md("a", "A", "", "x"))
	write(t, e.personal(), "b", md("b", "B", "", "x"))
	if g := names(t, list(t, e, "/api/skills")); len(g) != 2 {
		t.Fatalf("%v", g)
	}
	c := write(t, e.personal(), "c", md("c", "C", "", "x"))
	// NODE-BUG kept: the 30s cache hides a skill written after a load.
	if g := names(t, list(t, e, "/api/skills")); len(g) != 2 {
		t.Fatalf("cache window: %v", g)
	}
	routetest.Want(t, e.reg, "GET", "/api/skills/"+skillID(c), "", 404)
	// Another workspace key is a miss: "" and no workspacePath differ.
	if g := names(t, list(t, e, "/api/skills?workspacePath=")); len(g) != 3 {
		t.Fatalf("workspace key: %v", g)
	}
	routetest.Want(t, e.reg, "GET", "/api/skills/"+skillID(c), "", 200)
	// GET sorts by sortOrder; refresh answers in merge order.
	routetest.Want(t, e.reg, "PUT", "/api/skills/"+skillID(a), `{"sortOrder":10}`, 200)
	if g := strings.Join(names(t, list(t, e, "/api/skills?workspacePath=")), " "); g != "b:personal c:personal a:personal" {
		t.Fatalf("sorted: %s", g)
	}
	if g := strings.Join(names(t, refresh(t, e, `{}`)), " "); g != "a:personal b:personal c:personal" {
		t.Fatalf("refresh order: %s", g)
	}
}

func TestUpdate(t *testing.T) {
	e := setup(t)
	dir := write(t, e.personal(), "a", md("a", "A", "", "body"))
	id := skillID(dir)
	// The first PUT loads (Node loaded at startup).
	u := routetest.Obj(t, e.reg, "PUT", "/api/skills/"+id, `{"enabled":false}`, 200)
	if u.Val("enabled") != false || u.Val("content") != "body" {
		t.Fatalf("%s", jsonx.Marshal(u))
	}
	var en, so int
	var path string
	if err := e.db.QueryRow(`SELECT enabled, sort_order, path FROM skills WHERE id = ?`, id).Scan(&en, &so, &path); err != nil || en != 0 || so != 0 || path != dir {
		t.Fatalf("row: %v %d %d %s", err, en, so, path)
	}
	s := e.br.last(t)
	if !strings.HasPrefix(s, `{"patch":{"id":"`+id+`","enabled":false,"sortOrder":0,"updatedAt":"`) || !strings.Contains(s, `"invalidate":true,"broadcast":{"type":"skill_updated","data":{"id":"`+id) {
		t.Fatalf("effect %s", s)
	}
	u = routetest.Obj(t, e.reg, "PUT", "/api/skills/"+id, `{"sortOrder":7}`, 200)
	if u.Val("enabled") != false || u.Val("sortOrder") != 7.0 {
		t.Fatalf("%s", jsonx.Marshal(u))
	}
	if strings.Contains(e.br.last(t), "invalidate") {
		t.Fatal("sortOrder-only invalidated")
	}
	routetest.Want(t, e.reg, "PUT", "/api/skills/"+id, `{"enabled":true,"sortOrder":3}`, 200)
	e.db.QueryRow(`SELECT enabled, sort_order FROM skills WHERE id = ?`, id).Scan(&en, &so)
	if en != 1 || so != 3 {
		t.Fatalf("row %d %d", en, so)
	}
	// The state survives a rescan.
	got := refresh(t, e, `{}`)[0].(*jsonx.Object)
	if got.Val("enabled") != true || got.Val("sortOrder") != 3.0 {
		t.Fatalf("%s", jsonx.Marshal(got))
	}

	for _, body := range []string{"", "{}", `{"other":1}`} {
		if e := routetest.Obj(t, e.reg, "PUT", "/api/skills/"+id, body, 400); e.Val("error") != "enabled or sortOrder is required" {
			t.Fatalf("%q: %v", body, e)
		}
	}
	if e := routetest.Obj(t, e.reg, "PUT", "/api/skills/nope", `{"enabled":true}`, 404); e.Val("error") != "Skill not found" {
		t.Fatal(e)
	}
	for _, body := range []string{`{"enabled":"yes"}`, `{"enabled":null}`, `{"sortOrder":"1"}`, `[1]`, `{bad`} {
		if _, err := routetest.Do(t, e.reg, "PUT", "/api/skills/"+id, body); !errors.Is(err, httpx.ErrDefer) {
			t.Fatalf("%s: %v, want defer", body, err)
		}
	}
}

func TestDelete(t *testing.T) {
	e := setup(t)
	dir := write(t, e.personal(), "a", md("a", "A", "", "x"))
	cc := write(t, filepath.Join(e.home, ".claude", "skills"), "c", md("c", "C", "", "x"))
	id := skillID(dir)
	w, err := routetest.Do(t, e.reg, "DELETE", "/api/skills/"+id, "")
	if err != nil || w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("%v %d %s", err, w.Code, w.Body)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("dir left: %v", err)
	}
	if s := e.br.last(t); s != `{"remove":"`+id+`","invalidate":true,"unindex":"a","broadcast":{"type":"skill_deleted","data":{"id":"`+id+`"}}}` {
		t.Fatalf("effect %s", s)
	}
	routetest.Want(t, e.reg, "GET", "/api/skills/"+id, "", 404)
	for _, x := range []string{id, skillID(cc), "nope"} {
		if e := routetest.Obj(t, e.reg, "DELETE", "/api/skills/"+x, "", 404); e.Val("error") != "Skill not found or cannot be deleted" {
			t.Fatal(e)
		}
	}
	if _, err := os.Stat(cc); err != nil {
		t.Fatal(err)
	}
}

func TestRefreshInputs(t *testing.T) {
	e := setup(t)
	write(t, e.personal(), "a", md("a", "A", "", "x"))
	for _, body := range []string{"", "[]", `{"workspacePath":1}`, `{"workspacePath":"rel/dir"}`} {
		if _, err := routetest.Do(t, e.reg, "POST", "/api/skills/refresh", body); !errors.Is(err, httpx.ErrDefer) {
			t.Fatalf("%q: %v, want defer", body, err)
		}
	}
	if n := len(refresh(t, e, `{"workspacePath":null}`)); n != 1 {
		t.Fatal(n)
	}
	if s := e.br.last(t); !strings.HasPrefix(s, `{"refresh":{"workspacePath":null},`) {
		t.Fatal(s)
	}
	for _, q := range []string{"?workspacePath=a&workspacePath=b", "?workspacePath=rel", "?workspacePath=%zz"} {
		if _, err := routetest.Do(t, e.reg, "GET", "/api/skills"+q, ""); !errors.Is(err, httpx.ErrDefer) {
			t.Fatalf("%s: %v, want defer", q, err)
		}
	}
	// No DB, or Node cannot say where bundled skills are: Node's turn.
	e2 := setup(t)
	e2.br.envErr = errors.New("down")
	if _, err := routetest.Do(t, e2.reg, "GET", "/api/skills", ""); !errors.Is(err, httpx.ErrDefer) {
		t.Fatal(err)
	}
	e2.svc.DB = func() *sql.DB { return nil }
	if _, err := routetest.Do(t, e2.reg, "PUT", "/api/skills/x", `{"enabled":true}`); !errors.Is(err, httpx.ErrDefer) {
		t.Fatal(err)
	}
}

func TestRemoteWorkspace(t *testing.T) {
	e := setup(t)
	e.db.Exec(`INSERT INTO workspaces VALUES ('w', '/srv/proj', 'h1')`)
	sk := jsonx.NewObject()
	sk.Set("id", "rid")
	sk.Set("name", "remote")
	sk.Set("description", "R")
	sk.Set("content", "c")
	sk.Set("fullContent", "f")
	sk.Set("path", "/srv/proj/.alma/skills/remote")
	sk.Set("source", "project")
	e.br.remote = map[string][]any{"h1|/srv/proj": {sk}}
	if g := names(t, list(t, e, "/api/skills?workspacePath=/srv/proj")); len(g) != 1 || g[0] != "remote:project" {
		t.Fatalf("%v", g)
	}
	delete(e.br.remote, "h1|/srv/proj")
	if _, err := routetest.Do(t, e.reg, "POST", "/api/skills/refresh", `{"workspacePath":"/srv/proj"}`); !errors.Is(err, httpx.ErrDefer) {
		t.Fatalf("bridge down: %v", err)
	}
}

func TestBundledStateByDir(t *testing.T) {
	e := setup(t)
	dir := write(t, e.bundled, "web", md("web", "W", "", "x"))
	// Saved under an older mount path of the bundled dir.
	e.db.Exec(`INSERT INTO skills VALUES ('old1', '/tmp/.mount_A/resources/bundled-skills/web', 0, 5, '2026-01-01T00:00:00.000Z'),
		('old2', '/tmp/.mount_B/resources/bundled-skills/web', 1, 6, '2026-02-01T00:00:00.000Z'),
		('other', '/x/personal/web', 0, 1, '2026-03-01T00:00:00.000Z')`)
	got := refresh(t, e, `{}`)[0].(*jsonx.Object)
	if got.Val("id") != skillID(dir) || got.Val("enabled") != true || got.Val("sortOrder") != 6.0 || got.Val("updatedAt") != "2026-02-01T00:00:00.000Z" {
		t.Fatalf("%s", jsonx.Marshal(got))
	}
	// newestBundledState: an older state under the current id loses to a
	// newer toggle saved under another mount; a newer one wins.
	e.db.Exec(`INSERT INTO skills VALUES (?, ?, 0, 9, '2026-01-15T00:00:00.000Z')`, skillID(dir), dir)
	if got := refresh(t, e, `{}`)[0].(*jsonx.Object); got.Val("enabled") != true || got.Val("sortOrder") != 6.0 {
		t.Fatalf("older own: %s", jsonx.Marshal(got))
	}
	e.db.Exec(`UPDATE skills SET updated_at = '2026-03-15T00:00:00.000Z' WHERE id = ?`, skillID(dir))
	if got := refresh(t, e, `{}`)[0].(*jsonx.Object); got.Val("enabled") != false || got.Val("sortOrder") != 9.0 {
		t.Fatalf("newer own: %s", jsonx.Marshal(got))
	}
}

// G9: with Broadcast set, the event leaves the Node effect and goes out
// from Go, after Node applied the rest of the write.
func TestDeleteGoBroadcast(t *testing.T) {
	e := setup(t)
	var got []string
	e.svc.Broadcast = func(typ string, data any) {
		got = append(got, typ+" "+string(jsonx.Marshal(data))+" after "+itoa(len(e.br.effects)))
	}
	dir := write(t, e.personal(), "a", md("a", "A", "", "x"))
	id := skillID(dir)
	routetest.Want(t, e.reg, "DELETE", "/api/skills/"+id, "", 204)
	if s := e.br.last(t); s != `{"remove":"`+id+`","invalidate":true,"unindex":"a"}` {
		t.Fatalf("effect %s", s)
	}
	if len(got) != 1 || got[0] != `skill_deleted {"id":"`+id+`"} after 1` {
		t.Fatalf("broadcast %q", got)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestScanDirGroups(t *testing.T) {
	root := t.TempDir()
	write := func(rel, name string) {
		d := filepath.Join(root, rel, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + name + "\ndescription: " + name + " skill\n---\nbody\n"
		if err := os.WriteFile(filepath.Join(d, "SKILL.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("", "top")
	write("pstack", "grouped-one")
	write("pstack/deeper", "grouped-two")
	write(".hidden", "hidden-one")
	write("top/examples", "inside-a-skill")
	write("a/b/c/d", "too-deep")
	var got []string
	for _, o := range scanDir(root, "agents") {
		got = append(got, o.Val("name").(string))
	}
	want := []string{"grouped-two", "grouped-one", "top"} // pstack/deeper sorts before pstack/grouped-one
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("scanDir = %v, want %v", got, want)
	}
}

// Magpie's skill router (one skill, magpie-skills, its skills in .skills,
// linked) lists as the skills it routes to, each under its own name, so
// /acpx finds acpx and not /skills:magpie-skills (Discord: Blues).
func TestScanDirSkillRouter(t *testing.T) {
	root, lib := t.TempDir(), t.TempDir()
	write(t, root, "magpie-skills", md("magpie-skills", "The user's skills", "", "router"))
	write(t, root, "plain", md("plain", "plain", "", "x"))
	acpx := write(t, lib, "acpx", md("acpx", "headless ACP", "", "acpx body"))
	write(t, filepath.Join(root, "magpie-skills", ".skills"), "weather", md("weather", "w", "", "w"))
	if err := os.Symlink(acpx, filepath.Join(root, "magpie-skills", ".skills", "acpx")); err != nil {
		t.Skip("no symlinks:", err)
	}
	var got []string
	for _, o := range scanDir(root, "codex") {
		got = append(got, o.Val("name").(string)+"@"+filepath.Base(o.Val("path").(string)))
	}
	if want := "acpx@acpx,weather@weather,plain@plain"; strings.Join(got, ",") != want {
		t.Fatalf("scanDir = %v, want %s", got, want)
	}
	// A skill whose .skills folder holds none stays itself.
	os.RemoveAll(filepath.Join(root, "magpie-skills", ".skills"))
	os.MkdirAll(filepath.Join(root, "magpie-skills", ".skills"), 0o755)
	got = got[:0]
	for _, o := range scanDir(root, "codex") {
		got = append(got, o.Val("name").(string))
	}
	if want := "magpie-skills,plain"; strings.Join(got, ",") != want {
		t.Fatalf("empty router: %v", got)
	}
}

// G23: while Node is idle the effect's index half is done here and taken
// out of what reaches Node; not idle, it all goes to Node.
func TestIdleIndex(t *testing.T) {
	e := setup(t)
	idle := true
	var got []string
	e.svc.Idle = func() bool { return idle }
	e.svc.IndexSkillBody = func(_ context.Context, name, body string) { got = append(got, name+"="+body) }
	write(t, e.personal(), "b", md("b", "B", "", "bee"))
	a := write(t, e.personal(), "a", md("a", "A", "", "ay"))
	refresh(t, e, `{}`)
	if s := e.br.last(t); s != `{"broadcast":{"type":"skills_refreshed","data":`+string(jsonx.Marshal(metaList(e.svc.sorted())))+`}}` {
		t.Fatalf("refresh effect %s", s)
	}
	sort.Strings(got) // getAllSkills' order
	if strings.Join(got, ",") != "a=ay,b=bee" {
		t.Fatalf("indexed %v", got)
	}
	got = nil
	routetest.Want(t, e.reg, "DELETE", "/api/skills/"+skillID(a), "", 204)
	if s := e.br.last(t); s != `{"remove":"`+skillID(a)+`","invalidate":true,"broadcast":{"type":"skill_deleted","data":{"id":"`+skillID(a)+`"}}}` || strings.Join(got, ",") != "a=" {
		t.Fatalf("delete effect %s, indexed %v", s, got)
	}
	idle, got = false, nil
	refresh(t, e, `{}`)
	if s := e.br.last(t); !strings.HasPrefix(s, `{"refresh":{},`) || got != nil {
		t.Fatalf("not idle: %s, indexed %v", s, got)
	}
}
