//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdr"
)

// TestCtHerdrSkillsBoot (herdr P1): the boot's astra-app-send-file and
// astra-app-swarm installs (registerHerdrRoutes). In node mode it records what
// Node writes into the seeded agents' folders against Go's texts; a fresh
// lazy go server writes the same with Node left down. Run alone:
//
//	CT_G23_BOOT=skills CT_RUN='^TestCtHerdrSkillsBoot$' sh server-go/scripts/contract.sh node
//	CT_G23_BOOT=skills ALMA_GO_LAZY_NODE=1 ALMA_CT_LAZY_FRESH=1 CT_RUN='^TestCtHerdrSkillsBoot$' sh server-go/scripts/contract.sh go
func TestCtHerdrSkillsBoot(t *testing.T) {
	if os.Getenv("CT_G23_BOOT") != "skills" {
		t.Skip("needs contract.sh's CT_G23_BOOT=skills seed")
	}
	// The servers' HOME is the sandbox, ALMA_CT_DATA's parent.
	home := filepath.Dir(os.Getenv("ALMA_CT_DATA"))
	if os.Getenv("ALMA_CT_DATA") == "" {
		t.Skip("no ALMA_CT_DATA")
	}
	c := newClient(t)
	c.get("/api/health").Want(200)
	want := map[string]string{}
	for _, d := range []string{".claude", ".agents", ".pi/agent", ".omp/agent"} {
		want[filepath.Join(home, d, "skills", herdr.SendSkillName, "SKILL.md")] = herdr.SendSkill
		if d != ".agents" { // agy's own /swarm reads ~/.agents (herdr.SkillStaysOut)
			want[filepath.Join(home, d, "skills", herdr.SwarmSkillName, "SKILL.md")] = herdr.SwarmSkill
		}
	}
	// The user's own copy (no marker) stays as it is.
	want[filepath.Join(home, ".pi/agent/skills", herdr.SwarmSkillName, "SKILL.md")] = "my swarm\n"
	eventually(t, 20*time.Second, "the boot's skills", func() bool {
		for f, text := range want {
			b, err := os.ReadFile(f)
			if err != nil || string(b) != text {
				return false
			}
		}
		return true
	})
	if _, err := os.Stat(filepath.Join(home, ".codex")); err == nil {
		t.Fatal("~/.codex made for an agent that isn't installed")
	}
	if os.Getenv("ALMA_CT_SERVER") == "go" && os.Getenv("ALMA_GO_LAZY_NODE") == "1" && os.Getenv("ALMA_CT_LAZY_FRESH") == "1" {
		logPath := os.Getenv("ALMA_CT_SERVER_LOG")
		g21NoNode(t, logPath, "herdr skills")
		b, _ := os.ReadFile(logPath)
		if n := strings.Count(string(b), "[GoLazy] herdr skill written: "); n != 7 {
			t.Fatalf("Go wrote %d skill files, want 7", n)
		}
	}
}

// TestCtHerdrSkillsSetting (herdr P1 drift, Node 0.4.1255): Settings →
// General → "Install Alma's skills for coding agents" (general.
// installAgentSkills) is off in the stored row. The boot installs nothing;
// turning it on installs both skills (the old managed copy replaced, the
// user's own kept); turning it off again removes Alma's copies and their
// emptied folders, and keeps the user's own. In node mode it records
// Node's registerHerdrRoutes and restartSettingsDependents; a fresh lazy go
// server does the same with Node left down. Run alone:
//
//	CT_G23_BOOT=skills-off CT_RUN='^TestCtHerdrSkillsSetting$' sh server-go/scripts/contract.sh node
//	CT_G23_BOOT=skills-off ALMA_GO_LAZY_NODE=1 ALMA_CT_LAZY_FRESH=1 CT_RUN='^TestCtHerdrSkillsSetting$' sh server-go/scripts/contract.sh go
func TestCtHerdrSkillsSetting(t *testing.T) {
	if os.Getenv("CT_G23_BOOT") != "skills-off" {
		t.Skip("needs contract.sh's CT_G23_BOOT=skills-off seed")
	}
	if os.Getenv("ALMA_CT_DATA") == "" {
		t.Skip("no ALMA_CT_DATA")
	}
	home := filepath.Dir(os.Getenv("ALMA_CT_DATA"))
	c := newClient(t)
	c.get("/api/health").Want(200)
	own := filepath.Join(home, ".pi/agent/skills", herdr.SwarmSkillName, "SKILL.md")
	old := filepath.Join(home, ".omp/agent/skills", herdr.SendSkillName, "SKILL.md")
	oldText := "old\n" + herdr.Marker + "\n"
	managed := map[string]string{}
	for _, d := range []string{".claude", ".agents", ".pi/agent", ".omp/agent"} {
		managed[filepath.Join(home, d, "skills", herdr.SendSkillName, "SKILL.md")] = herdr.SendSkill
		if d != ".agents" { // agy's own /swarm reads ~/.agents (herdr.SkillStaysOut)
			managed[filepath.Join(home, d, "skills", herdr.SwarmSkillName, "SKILL.md")] = herdr.SwarmSkill
		}
	}
	delete(managed, own)
	read := func(f string) (string, bool) {
		b, err := os.ReadFile(f)
		return string(b), err == nil
	}

	// The boot (Node's runs at a setTimeout 0, before /api/health answers;
	// a little longer for slack): nothing written.
	time.Sleep(2 * time.Second)
	for f := range managed {
		got, ok := read(f)
		if f == old {
			if got != oldText {
				t.Fatalf("setting off: the boot changed the old copy: %q", got)
			}
		} else if ok {
			t.Fatalf("setting off: the boot wrote %s", f)
		}
	}
	if got, _ := read(own); got != "my swarm\n" {
		t.Fatalf("the user's own copy: %q", got)
	}

	c.put("/api/settings", map[string]any{"general": map[string]any{"installAgentSkills": true}}).Want(200)
	eventually(t, 20*time.Second, "on: the skills", func() bool {
		for f, text := range managed {
			if got, _ := read(f); got != text {
				return false
			}
		}
		got, _ := read(own)
		return got == "my swarm\n"
	})

	c.put("/api/settings", map[string]any{"general": map[string]any{"installAgentSkills": false}}).Want(200)
	eventually(t, 20*time.Second, "off: Alma's copies gone", func() bool {
		for f := range managed {
			if _, err := os.Stat(filepath.Dir(f)); err == nil {
				return false
			}
		}
		return true
	})
	if got, _ := read(own); got != "my swarm\n" {
		t.Fatalf("off removed the user's own copy: %q", got)
	}
	for _, d := range []string{".claude", ".agents", ".pi/agent", ".omp/agent"} {
		if _, err := os.Stat(filepath.Join(home, d, "skills")); err != nil {
			t.Fatalf("%s/skills removed", d)
		}
	}
	if os.Getenv("ALMA_CT_SERVER") == "go" && os.Getenv("ALMA_GO_LAZY_NODE") == "1" && os.Getenv("ALMA_CT_LAZY_FRESH") == "1" {
		logPath := os.Getenv("ALMA_CT_SERVER_LOG")
		g21NoNode(t, logPath, "agent skills setting")
		b, _ := os.ReadFile(logPath)
		if n := strings.Count(string(b), "[GoLazy] herdr skill written: "); n != 7 {
			t.Fatalf("Go wrote %d skill files, want 7", n)
		}
		if n := strings.Count(string(b), "[GoLazy] herdr skill removed: "); n != 7 {
			t.Fatalf("Go removed %d skill files, want 7", n)
		}
	}
}
