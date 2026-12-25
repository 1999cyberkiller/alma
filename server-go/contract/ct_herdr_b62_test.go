//go:build contract

package contract

import (
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// b62Seed writes rel under home, creating (and later removing) the folders
// that were not there.
func b62Seed(t *testing.T, home, rel, body string) {
	t.Helper()
	p := filepath.Join(home, filepath.FromSlash(rel))
	dir := filepath.Dir(p)
	top := dir
	for {
		parent := filepath.Dir(top)
		if _, err := os.Stat(parent); err == nil || parent == top {
			break
		}
		top = parent
	}
	if _, err := os.Stat(top); err != nil {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(top) })
	}
	ctTempFile(t, p, []byte(body))
}

// TestCtHerdrCommandsB62 covers GET /api/herdr/commands (B62) over the
// sandbox HOME's own commands, skills and prompts, and the pane-folder
// routes for a pane the hub does not know. Node, Go, go-proxy and TURNS
// share one golden.
func TestCtHerdrCommandsB62(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	for _, d := range []string{".claude", ".codex", ".pi"} {
		if _, err := os.Stat(filepath.Join(home, d)); err == nil {
			t.Skipf("the sandbox HOME already has %s", d)
		}
	}
	b62Seed(t, home, ".claude/commands/review.md", "# Review\n\nReview the staged diff.\n")
	b62Seed(t, home, ".claude/commands/fe/lint.MD", "---\r\ndescription: 'Lint the front end'\r\nargument-hint: <path>\r\n---\r\nbody")
	b62Seed(t, home, ".claude/commands/fe/deep/deeper/deepest/x.md", "too deep")
	b62Seed(t, home, ".claude/commands/fe/deep/two.md", "<!-- note -->\n  Two levels  ")
	b62Seed(t, home, ".claude/commands/.hidden.md", "hidden")
	b62Seed(t, home, ".claude/commands/notes.txt", "not a command")
	b62Seed(t, home, ".claude/commands/block.md", "---\ndescription: |\n  folded\nname: ignored\n---\nFirst body line")
	b62Seed(t, home, ".claude/commands/long.md", strings.Repeat("é", 230))
	b62Seed(t, home, ".claude/skills/web/SKILL.md", "---\nname: web-search\ndescription: \"Search the web\"\n---\n")
	b62Seed(t, home, ".claude/skills/odd/SKILL.md", "---\nname: odd name\n---\nOdd skill")
	b62Seed(t, home, ".claude/skills/none/README.md", "no SKILL.md")
	b62Seed(t, home, ".codex/prompts/fix.md", "Fix the failing test")
	b62Seed(t, home, ".codex/prompts/sub/nested.md", "not read")
	b62Seed(t, home, ".pi/agent/prompts/plan.md", "---\ndescription:\n---\n\nPlan it")
	b62Seed(t, home, ".pi/agent/skills/brave/SKILL.md", "---\nname: brave-search\n---\nBrave")
	// Node writes its astra-app-send-file skill into the agents' skills folders
	// that exist when its herdr routes register, which is before or after
	// the seeding above depending on when Node started. A copy of the
	// user's own (no alma-managed marker) is one Node leaves alone, so the
	// list is the same either way.
	for _, d := range []string{".claude/skills", ".pi/agent/skills"} {
		b62Seed(t, home, d+"/astra-app-send-file/SKILL.md", "---\nname: astra-app-send-file\ndescription: My own copy\n---\n")
	}

	var lines []string
	add := func(name string, r *ctResp) {
		lines = append(lines, name+": "+strconv.Itoa(r.Status)+" "+strings.TrimSpace(string(r.Body)))
	}
	pane := url.QueryEscape(uniq("pane"))
	for _, a := range []string{"claude", "codex", "pi", "gemini", ""} {
		add("commands "+a, c.get("/api/herdr/commands?agent="+a))
		add("commands "+a+" pane", c.get("/api/herdr/commands?agent="+a+"&pane="+pane))
	}
	add("commands twice", c.get("/api/herdr/commands?agent=claude&agent=pi"))
	for _, p := range []string{"/api/herdr/files", "/api/herdr/files/content", "/api/herdr/files/binary"} {
		add(p, c.get(p+"?pane="+pane+"&path=a.txt&showHiddenFiles=true&maxBytes=3"))
		add(p+" no pane", c.get(p))
	}
	goldenCompare(t, "herdr_commands_b62.golden", lines)
}
