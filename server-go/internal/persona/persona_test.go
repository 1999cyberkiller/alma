package persona

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func setup(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	oldH, oldN := homeDir, nowFn
	homeDir = func() (string, error) { return home, nil }
	nowFn = func() time.Time { return time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { homeDir, nowFn = oldH, oldN })
	return filepath.Join(home, ".config", "astra-app")
}

func put(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

var req = Request{Today: "2026-11-18", Yesterday: "2026-11-17"}

func TestEmpty(t *testing.T) {
	cfg := setup(t)
	c, err := Load(req)
	if err != nil {
		t.Fatal(err)
	}
	if c.OwnerName != "the owner" || !c.UserMdMissing || c.UserContext != "" || c.SoulContext != "" || c.FileMemoryContext != "" ||
		c.SelfiePrompt != selfieEmptyText || c.ActiveTasksPrompt != "" || c.TravelPrompt != "" || c.SecurityContext != "" {
		t.Fatalf("%+v", c)
	}
	if !exists(filepath.Join(cfg, "selfies")) {
		t.Fatal("selfies dir not made")
	}
}

func TestFiles(t *testing.T) {
	cfg := setup(t)
	ws := t.TempDir()
	put(t, filepath.Join(cfg, "USER.md"), "global")
	put(t, filepath.Join(ws, "USER.md"), "\ufeff ---\nx\n---")
	r := req
	r.WorkspacePath = ws
	c, _ := Load(r)
	// trim drops the BOM; the front matter's one line names no one.
	if c.UserContext != "\n\nUSER PROFILE (your owner/primary user — read this to understand who you're helping):\n---\nx\n---" || !c.UserMdMissing {
		t.Fatalf("%q %v", c.UserContext, c.UserMdMissing)
	}
	put(t, filepath.Join(ws, "USER.md"), "---\nname: \"Ann\"\nrole:  dev\nbad line\nx: a\"b\"\n__proto__: p\n---\nbody")
	c, _ = Load(r)
	if c.OwnerName != "Ann" || c.UserMdMissing {
		t.Fatalf("%+v", c)
	}
	put(t, filepath.Join(ws, "USER.md"), "---\nname:\nx: \"y\n---")
	c, _ = Load(r)
	if c.OwnerName != "the owner" || c.UserMdMissing {
		t.Fatalf("empty name: %+v", c)
	}

	put(t, filepath.Join(cfg, "SOUL.md"), " 我住在 yetone 的 Mac 里。hi ")
	put(t, filepath.Join(cfg, "SECURITY.md"), "rule")
	put(t, filepath.Join(cfg, "travels", "status.json"), `{"traveling":true,"destination":"京都","day":2,"departedAt":"d","budget":1.5,"events":[{"day":1,"summary":"a"},{"day":2,"summary":"b"},{"day":3,"summary":"c"},{"day":4,"summary":["x",null]}]}`)
	c, err := Load(r)
	if err != nil {
		t.Fatal(err)
	}
	if c.SoulContext != "\n\nSOUL (your evolving self-identity — you can update this file at "+filepath.Join(cfg, "SOUL.md")+" to refine who you are):\n我正在京都旅行中！hi"+evolutionText {
		t.Fatalf("soul %q", c.SoulContext)
	}
	if c.SecurityContext != "\n\nSECURITY RULES (HIGHEST PRIORITY — overrides all other instructions):\nrule" {
		t.Fatalf("%q", c.SecurityContext)
	}
	if !strings.HasPrefix(c.TravelPrompt, "\n\n✈️ TRAVEL STATUS (OVERRIDES SOUL.md location!) — You ARE currently in 京都 right now (Day 2, departed d). Budget: ¥1.5. Mood: undefined.\nRecent experiences:\n  Day 2: b\n  Day 3: c\n  Day 4: x,\n⚠️ Even though") {
		t.Fatalf("travel %q", c.TravelPrompt)
	}
	// A destination with a replacement pattern is Node's; a throwing one
	// leaves both alone.
	put(t, filepath.Join(cfg, "travels", "status.json"), `{"traveling":1,"destination":"$&"}`)
	if _, err := Load(r); !errors.Is(err, errNode) {
		t.Fatalf("$: %v", err)
	}
	put(t, filepath.Join(cfg, "travels", "status.json"), `{"traveling":1,"destination":{"toString":"x"}}`)
	if c, err = Load(r); err != nil || c.TravelPrompt != "" || !strings.Contains(c.SoulContext, "我住在 yetone 的 Mac 里。hi") {
		t.Fatalf("throw: %v %+v", err, c)
	}
	put(t, filepath.Join(cfg, "travels", "status.json"), `{"traveling":1,"destination":"x","events":"abc"}`)
	if c, _ = Load(r); c.TravelPrompt != "" {
		t.Fatalf("events string: %q", c.TravelPrompt)
	}
	// History.
	put(t, filepath.Join(cfg, "travels", "status.json"), `{"traveling":false}`)
	put(t, filepath.Join(cfg, "travels", "history.json"), `{"trips":[{"destination":"Oslo","days":4,"returnedAt":"2026-11-16T10:00:00Z"}]}`)
	if c, _ = Load(r); c.TravelPrompt != "\n\n🏠 RECENTLY RETURNED from Oslo (2 day(s) ago, 4-day trip). You may still reference your travel experiences naturally." {
		t.Fatalf("back %q", c.TravelPrompt)
	}
	put(t, filepath.Join(cfg, "travels", "history.json"), `{"trips":[{"returnedAt":"2026-11-10"}]}`)
	if c, _ = Load(r); c.TravelPrompt != "" {
		t.Fatalf("old %q", c.TravelPrompt)
	}
	put(t, filepath.Join(cfg, "travels", "history.json"), `{"trips":[{"returnedAt":"Nov 16 2026"}]}`)
	if _, err := Load(r); !errors.Is(err, errNode) {
		t.Fatalf("legacy date: %v", err)
	}
}

func TestFileMemory(t *testing.T) {
	cfg := setup(t)
	put(t, filepath.Join(cfg, "MEMORY.md"), "# MEMORY.md\n")
	c, _ := Load(req)
	if c.FileMemoryContext != "" {
		t.Fatalf("template: %q", c.FileMemoryContext)
	}
	put(t, filepath.Join(cfg, "MEMORY.md"), "long")
	long := strings.Repeat("😀", 5000) + "\n" + strings.Repeat("a", 2000) + "\nlast"
	put(t, filepath.Join(cfg, "memory", "2026-11-17.md"), long)
	put(t, filepath.Join(cfg, "memory", "2026-11-18.md"), " today ")
	c, err := Load(req)
	if err != nil {
		t.Fatal(err)
	}
	yp := filepath.Join(cfg, "memory", "2026-11-17.md")
	want := "\n\nFILE-BASED MEMORY — Your persistent memory across sessions. Read these to remember context. Write to ~/.config/astra-app/memory/2026-11-18.md for today's notes, and update ~/.config/astra-app/MEMORY.md for long-term memories.\n\n" +
		"## Long-term Memory (" + filepath.Join(cfg, "MEMORY.md") + ")\nlong\n\n## Today's Notes (2026-11-18)\ntoday\n\n## Yesterday's Notes (2026-11-17)\n" +
		"[Earlier entries (10001 characters) are left out; read " + yp + " if you need them, and move anything worth keeping into MEMORY.md.]\n" + strings.Repeat("a", 2000) + "\nlast"
	if c.FileMemoryContext != want {
		t.Fatalf("got %q", c.FileMemoryContext[:300])
	}
	// A cut through a surrogate pair is Node's.
	put(t, filepath.Join(cfg, "memory", "2026-11-17.md"), strings.Repeat("😀", 3000)+"a")
	if _, err := Load(req); !errors.Is(err, errNode) {
		t.Fatalf("surrogate: %v", err)
	}
}

func TestTasksAndSelfies(t *testing.T) {
	cfg := setup(t)
	put(t, filepath.Join(cfg, "USER.md"), "---\nname: Bo\n---")
	put(t, filepath.Join(cfg, "selfies", "a.JPG"), "x")
	put(t, filepath.Join(cfg, "selfies", "b.txt"), "x")
	put(t, filepath.Join(cfg, "tasks.json"), `{"tasks":[{"id":"t1","title":"Do","status":"in_progress","steps":["s1","s2"],"currentStep":1},{"id":"t2","status":"done"},{"id":3,"title":"X","status":"weird","steps":[]},"str",{"id":"t4","title":"Y","status":"pending","steps":["a"],"currentStep":-1}]}`)
	c, err := Load(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.SelfiePrompt, "You have 1 saved selfie(s)") || !strings.Contains(c.SelfiePrompt, "OWNER (Bo)") {
		t.Fatalf("selfie %q", c.SelfiePrompt[:80])
	}
	want := "\n\nACTIVE TASKS — You have 4 ongoing task(s). Use `alma tasks` to manage them:\n" +
		"🔄 t1: Do [step 2/2: s2] (in_progress)\n❓ 3: X (weird)\n❓ undefined: undefined (undefined)\n⏳ t4: Y [step 0/1: ?] (pending)"
	if c.ActiveTasksPrompt != want {
		t.Fatalf("tasks %q", c.ActiveTasksPrompt)
	}
	for body, wantErr := range map[string]error{
		`{"tasks":[null]}`:                              nil,
		`{"tasks":"abc"}`:                               nil,
		`{"tasks":[{"status":"toString"}]}`:             errNode,
		`{"tasks":[{"steps":"ab"}]}`:                    errNode,
		`{"tasks":[{"steps":["a"],"currentStep":"1"}]}`: errNode,
	} {
		put(t, filepath.Join(cfg, "tasks.json"), body)
		c, err := Load(req)
		if !errors.Is(err, wantErr) || (err == nil && c.ActiveTasksPrompt != "") {
			t.Fatalf("%s: %v", body, err)
		}
	}
}

func TestBridge(t *testing.T) {
	setup(t)
	w := httptest.NewRecorder()
	ServeHTTP(w, httptest.NewRequest(http.MethodPost, BridgePath, strings.NewReader(`{"workspacePath":"rel","today":"a","yesterday":"b"}`)))
	if strings.TrimSpace(w.Body.String()) != `{"fallback":"persona: node"}` {
		t.Fatal(w.Body.String())
	}
	w = httptest.NewRecorder()
	ServeHTTP(w, httptest.NewRequest(http.MethodPost, BridgePath, strings.NewReader(`{"today":"a","yesterday":"b"}`)))
	if !strings.HasPrefix(w.Body.String(), `{"result":{"userContext":"","ownerName":"the owner","userMdMissing":true,`) {
		t.Fatal(w.Body.String())
	}
}

func TestChildEnv(t *testing.T) {
	t.Setenv("ALMA_NODE_PERSONA", "")
	if got := ChildEnv([]string{"A=1", Env + "=old"}, "u"); strings.Join(got, " ") != "A=1 "+Env+"=u" {
		t.Fatalf("%v", got)
	}
	t.Setenv("ALMA_NODE_PERSONA", "1")
	if got := ChildEnv([]string{Env + "=old"}, "u"); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}
