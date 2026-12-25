package app

import (
	"image/png"
	"math"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The creating page's log sits centred under the bar: as wide as its
// widest line, not a fixed width its short lines lean left in, and it
// stays centred when a longer line comes.
func TestHdsWtLogCentred(t *testing.T) {
	a := New()
	p := theme.Dark()
	cr := &hdsCreating{busy: true}
	const W, H = 900, 520
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(W).Height(H).Background(p.Background).Children(func() {
			a.hdsCreatingPage(c, p, hdsSel{}, cr)
		})
	}, W, H)
	tt.SetScale(2)
	add := func(step, detail string) {
		cr.log = append(cr.log, hdsWtLine{WorktreeStep: herdr.WorktreeStep{Step: step, Detail: detail}})
		tt.Frame()
		tt.Advance(600 * time.Millisecond)
		tt.Frame()
	}
	// The block's centre: halfway from the left of its lines to the right
	// of its widest.
	centre := func(steps ...herdr.WorktreeStep) float32 {
		t.Helper()
		l, r := float32(math.MaxFloat32), float32(0)
		for _, st := range steps {
			b, ok := tt.Find(hdsWtStepText(st))
			if !ok {
				t.Fatalf("no line %q: %q", hdsWtStepText(st), tt.Texts())
			}
			l, r = min(l, b.X-11-6.5), max(r, b.X+b.W)
		}
		return (l + r) / 2
	}
	add("repo", "magpie")
	add("fetch", "origin")
	add("base", "origin/main")
	short := []herdr.WorktreeStep{{Step: "repo", Detail: "magpie"}, {Step: "fetch", Detail: "origin"}, {Step: "base", Detail: "origin/main"}}
	if c := centre(short...); math.Abs(float64(c-W/2)) > 1.5 {
		t.Errorf("short lines: block centre %.1f, page centre %d", c, W/2)
	}
	hdsWtShot(t, tt, "short")
	add("dir", "~/astra-app/worktrees/magpie/modest-starfish")
	add("branch", "modest-starfish")
	all := append(short, herdr.WorktreeStep{Step: "dir", Detail: "~/astra-app/worktrees/magpie/modest-starfish"}, herdr.WorktreeStep{Step: "branch", Detail: "modest-starfish"})
	if c := centre(all...); math.Abs(float64(c-W/2)) > 1.5 {
		t.Errorf("long line: block centre %.1f, page centre %d", c, W/2)
	}
	hdsWtShot(t, tt, "long")
}

func hdsWtShot(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("ALMA_HDS_SHOTS")
	if dir == "" {
		return
	}
	f, err := os.Create(dir + "/hds-wt-log-" + name + ".png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	png.Encode(f, tt.Image())
}
