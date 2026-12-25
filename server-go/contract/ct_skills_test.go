//go:build contract

package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var ctSkillMetaShape = obj{
	"id":            "string",
	"name":          "string",
	"description":   "string",
	"license?":      "string",
	"allowedTools?": "array",
	"alwaysInject?": "bool",
	"metadata?":     "object",
	"path":          "string",
	"source":        "string",
	"enabled":       "bool",
	"sortOrder":     "number",
	"updatedAt":     "string",
}

// ctSkillID is how Node derives a skill id: sha256 of its directory, 16 hex.
func ctSkillID(dir string) string {
	h := sha256.Sum256([]byte(dir))
	return hex.EncodeToString(h[:])[:16]
}

// ctWriteSkill writes <root>/<dir>/SKILL.md and removes the dir at the end.
func ctWriteSkill(t *testing.T, root, dir, md string) string {
	t.Helper()
	p := filepath.Join(root, dir)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(p) })
	return p
}

func ctSkillMD(name, desc, extra, body string) string {
	return "---\nname: " + name + "\ndescription: " + desc + "\n" + extra + "---\n" + body
}

func ctPersonalSkillsPath(t *testing.T, c *ctClient) string {
	t.Helper()
	return str(c.get("/api/skills-path").Want(200).Obj()["personalPath"])
}

func ctFindSkill(list any, id string) map[string]any {
	a, _ := list.([]any)
	for _, x := range a {
		if m, _ := x.(map[string]any); m["id"] == id {
			return m
		}
	}
	return nil
}

// ctSkillsCleanup refreshes after the test's skill dirs are gone, so the
// server's cache does not keep them.
func ctSkillsCleanup(t *testing.T, c *ctClient) {
	t.Cleanup(func() { c.post("/api/skills/refresh", map[string]any{}) })
}

// route: GET /api/skills-path
func TestCtSkillsPath(t *testing.T) {
	c := newClient(t)
	b := c.get("/api/skills-path").Want(200).Obj()
	assertShape(t, "skills-path", b, obj{"personalPath": "string"})
	p := str(b["personalPath"])
	if !filepath.IsAbs(p) || !strings.HasSuffix(filepath.ToSlash(p), ".config/astra-app/skills") {
		t.Fatalf("personalPath = %q", p)
	}
	// The directory exists once the path is asked for.
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		t.Fatalf("personal skills dir: %v", err)
	}
}

func TestCtSkillsPersonal(t *testing.T) {
	c := newClient(t)
	ctSkillsCleanup(t, c)
	// route: WS /ws/skills
	ws := wsDial(t, "/ws/skills")
	root := ctPersonalSkillsPath(t, c)
	name := uniq("ct-skill")
	dir := ctWriteSkill(t, root, name, ctSkillMD(name, "A contract skill", "license: MIT\nallowed-tools:\n  - Bash\nalways-inject: true\nmetadata:\n  k: v\n", "\n# Body\n\nDo things.\n"))
	id := ctSkillID(dir)

	// route: POST /api/skills/refresh
	mark := ws.mark()
	b := c.post("/api/skills/refresh", map[string]any{}).Want(200).Obj()
	assertShape(t, "refresh", b, obj{"skills": arr{ctSkillMetaShape}})
	s := ctFindSkill(b["skills"], id)
	assertShape(t, "refreshed skill", s, obj{
		"id": id, "name": name, "description": "A contract skill", "license": "MIT", "allowedTools": arr{"string"},
		"alwaysInject": true, "metadata": obj{"k": "v"}, "path": dir, "source": "personal", "enabled": true,
		"sortOrder": "number", "updatedAt": "string",
	})
	if _, ok := s["content"]; ok {
		t.Fatalf("refresh list carries content")
	}
	ev := ws.waitFor(mark, 5*time.Second, "skills_refreshed", isType("skills_refreshed"))
	assertShape(t, "skills_refreshed", ev, obj{"type": "skills_refreshed", "data": "array", "timestamp": "string"})
	if ctFindSkill(ev["data"], id) == nil {
		t.Fatalf("skills_refreshed lacks the skill")
	}
	for _, x := range ev["data"].([]any) {
		if _, ok := x.(map[string]any)["fullContent"]; ok {
			t.Fatalf("skills_refreshed carries fullContent")
		}
	}

	// route: GET /api/skills
	l := c.get("/api/skills").Want(200).Obj()
	assertShape(t, "skills", l, obj{"skills": arr{ctSkillMetaShape}})
	if ctFindSkill(l["skills"], id) == nil {
		t.Fatalf("GET /api/skills lacks %s", id)
	}

	// route: GET /api/skills/:id
	full := c.get("/api/skills/" + esc(id)).Want(200).Obj()
	assertShape(t, "skill", full, ctSkillMetaShape)
	assertShape(t, "skill content", full, obj{"content": "# Body\n\nDo things.", "fullContent": "string"})
	if !strings.HasPrefix(str(full["fullContent"]), "---\nname: "+name) {
		t.Fatalf("fullContent: %q", full["fullContent"])
	}
	if e := c.get("/api/skills/ct-none").Want(404).Obj(); e["error"] != "Skill not found" {
		t.Fatalf("unknown skill: %v", e)
	}

	// route: PUT /api/skills/:id
	mark = ws.mark()
	u := c.put("/api/skills/"+esc(id), map[string]any{"enabled": false}).Want(200).Obj()
	assertShape(t, "updated", u, obj{"id": id, "enabled": false, "content": "string"})
	ev = ws.waitFor(mark, 5*time.Second, "skill_updated", isTypeData("skill_updated", "id", id))
	assertShape(t, "skill_updated", ev, obj{"type": "skill_updated", "data": obj{"id": id, "enabled": false}, "timestamp": "string"})
	u = c.put("/api/skills/"+esc(id), map[string]any{"sortOrder": 9999}).Want(200).Obj()
	if u["sortOrder"] != float64(9999) || u["enabled"] != false {
		t.Fatalf("sortOrder update: %v", u)
	}
	u = c.put("/api/skills/"+esc(id), map[string]any{"enabled": true, "sortOrder": 9998}).Want(200).Obj()
	if u["sortOrder"] != float64(9998) || u["enabled"] != true {
		t.Fatalf("both fields: %v", u)
	}
	c.put("/api/skills/"+esc(id), map[string]any{"enabled": false}).Want(200)
	// Persisted (DB state keyed by id): a rescan keeps it.
	s = ctFindSkill(c.post("/api/skills/refresh", map[string]any{}).Want(200).Obj()["skills"], id)
	if s["enabled"] != false || s["sortOrder"] != float64(9998) {
		t.Fatalf("state after refresh: %v", s)
	}
	if e := c.put("/api/skills/ct-none", map[string]any{"enabled": true}).Want(404).Obj(); e["error"] != "Skill not found" {
		t.Fatalf("put unknown: %v", e)
	}
	// A PUT with neither enabled nor sortOrder is a 400.
	for _, body := range []any{map[string]any{}, nil} {
		wantErr(t, c.put("/api/skills/"+esc(id), body), 400, "enabled or sortOrder is required")
	}

	// route: DELETE /api/skills/:id
	mark = ws.mark()
	r := c.del("/api/skills/" + esc(id)).Want(204)
	if len(r.Body) != 0 {
		t.Fatalf("204 with a body: %s", r.Body)
	}
	ev = ws.waitFor(mark, 5*time.Second, "skill_deleted", isTypeData("skill_deleted", "id", id))
	assertShape(t, "skill_deleted", ev, obj{"type": "skill_deleted", "data": obj{"id": id}, "timestamp": "string"})
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("delete left the skill dir: %v", err)
	}
	c.get("/api/skills/" + esc(id)).Want(404)
	if ctFindSkill(c.get("/api/skills").Want(200).Obj()["skills"], id) != nil {
		t.Fatalf("deleted skill still listed")
	}
	if e := c.del("/api/skills/" + esc(id)).Want(404).Obj(); e["error"] != "Skill not found or cannot be deleted" {
		t.Fatalf("second delete: %v", e)
	}
}

func TestCtSkillsProject(t *testing.T) {
	c := newClient(t)
	ctSkillsCleanup(t, c)
	ws := t.TempDir()
	if real, err := filepath.EvalSymlinks(ws); err == nil {
		ws = real
	}
	name := uniq("ct-proj")
	// .alma/skills wins over .claude/skills for the same name.
	ctWriteSkill(t, filepath.Join(ws, ".claude", "skills"), name, ctSkillMD(name, "from claude", "", "c"))
	almaDir := ctWriteSkill(t, filepath.Join(ws, ".alma", "skills"), name, ctSkillMD(name, "from alma", "", "a"))
	agentsName := uniq("ct-proj-agents")
	agentsDir := ctWriteSkill(t, filepath.Join(ws, ".agents", "skills"), agentsName, ctSkillMD(agentsName, "from agents", "", "g"))
	// Not a skill: no frontmatter / no description / no SKILL.md.
	ctWriteSkill(t, filepath.Join(ws, ".alma", "skills"), "ct-bad1", "no frontmatter\n")
	ctWriteSkill(t, filepath.Join(ws, ".alma", "skills"), "ct-bad2", "---\nname: ct-bad2\n---\nx")
	os.MkdirAll(filepath.Join(ws, ".alma", "skills", "ct-empty"), 0o755)

	// route: GET /api/skills
	l := c.get("/api/skills?workspacePath=" + esc(ws)).Want(200).Obj()
	s := ctFindSkill(l["skills"], ctSkillID(almaDir))
	assertShape(t, "project skill", s, obj{"name": name, "description": "from alma", "source": "project", "path": almaDir})
	if g := ctFindSkill(l["skills"], ctSkillID(agentsDir)); g == nil || g["source"] != "project" {
		t.Fatalf(".agents/skills skill: %v", g)
	}
	n := 0
	for _, x := range l["skills"].([]any) {
		m := x.(map[string]any)
		if m["name"] == name {
			n++
		}
		if m["name"] == "ct-bad2" || strings.Contains(str(m["path"]), "ct-bad1") || strings.Contains(str(m["path"]), "ct-empty") {
			t.Fatalf("invalid skill listed: %v", m)
		}
	}
	if n != 1 {
		t.Fatalf("%d skills named %s, want 1", n, name)
	}
	// Only personal skills can be deleted.
	// route: DELETE /api/skills/:id
	if e := c.del("/api/skills/" + esc(ctSkillID(almaDir))).Want(404).Obj(); e["error"] != "Skill not found or cannot be deleted" {
		t.Fatalf("delete project skill: %v", e)
	}
	if _, err := os.Stat(almaDir); err != nil {
		t.Fatalf("project skill dir removed: %v", err)
	}

	// route: POST /api/skills/refresh
	b := c.post("/api/skills/refresh", map[string]any{"workspacePath": ws}).Want(200).Obj()
	if ctFindSkill(b["skills"], ctSkillID(almaDir)) == nil {
		t.Fatalf("refresh with workspacePath lacks the project skill")
	}
	// Without the workspace the project skills are gone.
	b = c.post("/api/skills/refresh", map[string]any{}).Want(200).Obj()
	if ctFindSkill(b["skills"], ctSkillID(almaDir)) != nil {
		t.Fatalf("refresh without workspacePath still has the project skill")
	}
}

func TestCtSkillsCache(t *testing.T) {
	c := newClient(t)
	ctSkillsCleanup(t, c)
	root := ctPersonalSkillsPath(t, c)
	c.post("/api/skills/refresh", map[string]any{}).Want(200)
	name := uniq("ct-cached")
	dir := ctWriteSkill(t, root, name, ctSkillMD(name, "late", "", "x"))
	id := ctSkillID(dir)
	// route: GET /api/skills
	// NODE-BUG: getSkills says "Always reload skills fresh from disk" but
	// loadSkills serves a 30s cache, so a skill written on disk right after a
	// load is missing from GET /api/skills until a refresh (or 30s pass).
	if ctFindSkill(c.get("/api/skills").Want(200).Obj()["skills"], id) != nil {
		t.Fatalf("GET /api/skills rescanned within the cache window (Node serves its 30s cache)")
	}
	c.get("/api/skills/" + esc(id)).Want(404)
	// route: POST /api/skills/refresh
	c.post("/api/skills/refresh", map[string]any{}).Want(200)
	if ctFindSkill(c.get("/api/skills").Want(200).Obj()["skills"], id) == nil {
		t.Fatalf("refresh did not pick up the new skill")
	}
	c.get("/api/skills/" + esc(id)).Want(200)
	// A skill with a bundled skill's name does not shadow it.
	var bundled string
	for _, x := range c.get("/api/skills").Want(200).Obj()["skills"].([]any) {
		if m := x.(map[string]any); m["source"] == "bundled" {
			bundled = str(m["name"])
			break
		}
	}
	if bundled == "" {
		t.Skip("no bundled skills in this build")
	}
	shadow := ctWriteSkill(t, root, uniq("ct-shadow"), ctSkillMD(bundled, "shadow", "", "x"))
	b := c.post("/api/skills/refresh", map[string]any{}).Want(200).Obj()
	if ctFindSkill(b["skills"], ctSkillID(shadow)) != nil {
		t.Fatalf("a personal skill shadowed bundled %q", bundled)
	}
}
