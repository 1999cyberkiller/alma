package vitals

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// G308: Node's two homes on Windows, from a fake environment (pure string
// work, so every OS runs it).
func TestG308Homes(t *testing.T) {
	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i+1 < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	for _, c := range []struct {
		env      func(string) string
		emo, fat string
		ok       bool
	}{
		{env("USERPROFILE", `C:\Users\t`), `C:\Users\t`, `C:\Users\t`, true},
		{env("USERPROFILE", `C:\Users\t`, "HOME", `D:/h`), `C:\Users\t`, `D:/h`, true},
		{env("USERPROFILE", `\\srv\share\t`), `\\srv\share\t`, `\\srv\share\t`, true},
		{env("HOME", `C:\h`), "", `C:\h`, false},
		{env("USERPROFILE", `C:\Users\t`, "HOME", `/c/Users/t`), `C:\Users\t`, `/c/Users/t`, false},
		{env("USERPROFILE", `Users\t`), `Users\t`, `Users\t`, false},
		{env("USERPROFILE", `C:t`), `C:t`, `C:t`, false},
		{env("USERPROFILE", `C:\Users\t`, "ALMA_NODE_WIN_MOOD", "1"), "", "", false},
	} {
		emo, fat, ok := winHomes(c.env)
		if emo != c.emo || fat != c.fat || ok != c.ok {
			t.Errorf("got %q %q %v, want %q %q %v", emo, fat, ok, c.emo, c.fat, c.ok)
		}
	}
	long := `C:\`
	for len(long) <= 160 {
		long += `x\`
	}
	if WinRooted(long) {
		t.Error("long home")
	}

	if runtime.GOOS != "windows" {
		return
	}
	// The route reads the emotions under USERPROFILE and fatigue.json
	// under HOME.
	prof, home := t.TempDir(), t.TempDir()
	t.Setenv("USERPROFILE", prof)
	t.Setenv("HOME", home)
	t.Setenv("ALMA_NODE_WIN_MOOD", "")
	now := time.Date(2026, 11, 10, 10, 0, 0, 0, time.Local)
	put := func(root, rel, s string) {
		p := filepath.Join(root, ".config", "astra-app", rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(prof, "emotions/base.md", "---\nmood: calm\nenergy: 8\n---\nbody")
	put(home, "fatigue.json", `{"fatigue":80,"lastMessageTime":`+jsNumT(now.Add(-10*time.Minute))+`}`)
	put(prof, "fatigue.json", `{"fatigue":0,"lastMessageTime":`+jsNumT(now)+`}`)
	reg := router.New("")
	(&Service{Now: func() time.Time { return now }}).Register(reg)
	w, err := routetest.Do(t, reg, "GET", "/api/alma/vitals", "")
	if err != nil || w.Body.String() != `{"fatigue":72,"level":"sleepy","isNight":false,"mood":"calm","energy":8,"valence":7,"updated":null}` {
		t.Fatalf("%v %s", err, w.Body)
	}
	t.Setenv("HOME", "")
	if w, _ = routetest.Do(t, reg, "GET", "/api/alma/vitals", ""); w.Body.String() != `{"fatigue":0,"level":"awake","isNight":false,"mood":"calm","energy":8,"valence":7,"updated":null}` {
		t.Fatalf("no HOME: %s", w.Body)
	}
	t.Setenv("ALMA_NODE_WIN_MOOD", "1")
	if _, err := routetest.Do(t, reg, "GET", "/api/alma/vitals", ""); err == nil {
		t.Fatal("kill switch")
	}
}

func jsNumT(t time.Time) string { return jsonx.FormatNumber(float64(t.UnixMilli())) }
