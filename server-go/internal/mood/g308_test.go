package mood

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// G308: on Windows a turn's emotions come from USERPROFILE (os.homedir())
// and its fatigue from HOME, as Node reads them. Temp dirs only.
func TestG308WinHomes(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows homes")
	}
	b, _, now := setup(t)
	b.Home = nil
	prof, home := t.TempDir(), t.TempDir()
	t.Setenv("USERPROFILE", prof)
	t.Setenv("HOME", home)
	t.Setenv("ALMA_NODE_WIN_MOOD", "")
	put(t, filepath.Join(prof, ".config", "astra-app", "emotions", "base.md"), "---\nmood: sad\nenergy: 2\nvalence: 3\n---\nrainy day\n")
	put(t, filepath.Join(home, ".config", "astra-app", "fatigue.json"), `{"fatigue":80,"lastMessageTime":`+jsNum(float64(now.UnixMilli()-10*60000))+`}`)
	c, err := b.Load("p")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.EmotionPrompt, "- Base mood: sad (energy: 2/10, valence: 3/10) — rainy day") {
		t.Fatalf("emotion %q", c.EmotionPrompt[:200])
	}
	if c.FatiguePrompt != strings.Replace(fatigueSleepyText, "${fatigue}", "72", 1) {
		t.Fatalf("fatigue %q", c.FatiguePrompt[:100])
	}
	t.Setenv("USERPROFILE", "")
	if _, err := b.Load("p"); err != errNode {
		t.Fatalf("no USERPROFILE: %v", err)
	}
	t.Setenv("USERPROFILE", prof)
	t.Setenv("ALMA_NODE_WIN_MOOD", "1")
	if _, err := b.Load("p"); err != errNode {
		t.Fatalf("kill switch: %v", err)
	}
}
