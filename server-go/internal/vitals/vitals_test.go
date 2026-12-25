package vitals

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

type fixture struct {
	reg  *router.Registry
	home string
	now  time.Time
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{home: t.TempDir(), now: time.Date(2026, 11, 10, 10, 0, 0, 0, time.Local)}
	f.reg = router.New("")
	(&Service{Home: func() string { return f.home }, Now: func() time.Time { return f.now }}).Register(f.reg)
	return f
}

func (f *fixture) write(t *testing.T, rel, s string) {
	t.Helper()
	p := filepath.Join(f.home, ".config", "astra-app", rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) get(t *testing.T) string {
	t.Helper()
	return string(jsonx.Marshal(routetest.Want(t, f.reg, "GET", "/api/alma/vitals", "", 200)))
}

func (f *fixture) deferred(t *testing.T) {
	t.Helper()
	w, err := routetest.Do(t, f.reg, "GET", "/api/alma/vitals", "")
	if !errors.Is(err, httpx.ErrDefer) || w.Body.Len() != 0 {
		t.Fatalf("want defer, got %v %d %s", err, w.Code, w.Body)
	}
}

func TestVitals(t *testing.T) {
	f := setup(t)
	if got := f.get(t); got != `{"fatigue":0,"level":"awake","isNight":false,"mood":null,"energy":7,"valence":7,"updated":null}` {
		t.Fatal(got)
	}
	nowMs := float64(f.now.UnixMilli())
	f.write(t, "fatigue.json", `{"fatigue":80,"lastMessageTime":`+jsonx.FormatNumber(nowMs-10*60000)+`,"manualSleep":false}`)
	if got := f.get(t); got != `{"fatigue":72,"level":"sleepy","isNight":false,"mood":null,"energy":7,"valence":7,"updated":null}` {
		t.Fatal(got)
	}
	f.now = time.Date(2026, 11, 10, 13, 0, 0, 0, time.Local) // post-lunch +8, 3h of recovery
	if got := f.get(t); got != `{"fatigue":8,"level":"awake","isNight":false,"mood":null,"energy":7,"valence":7,"updated":null}` {
		t.Fatal(got)
	}
	f.now = time.Date(2026, 11, 10, 3, 0, 0, 0, time.Local)
	f.write(t, "fatigue.json", `{"fatigue":0,"lastMessageTime":0,"manualWake":true}`)
	if got := f.get(t); got != `{"fatigue":30,"level":"tired","isNight":true,"mood":null,"energy":7,"valence":7,"updated":null}` {
		t.Fatal(got) // manualWake does not hold in deep night
	}
	f.now = time.Date(2026, 11, 10, 7, 0, 0, 0, time.Local)
	if got := f.get(t); got != `{"fatigue":15,"level":"awake","isNight":true,"mood":null,"energy":7,"valence":7,"updated":null}` {
		t.Fatal(got)
	}
	f.write(t, "fatigue.json", `{"fatigue":0,"lastMessageTime":0,"manualSleep":1}`)
	if got := f.get(t); got != `{"fatigue":15,"level":"sleeping","isNight":true,"mood":null,"energy":7,"valence":7,"updated":null}` {
		t.Fatal(got) // 07:00: no auto-wake
	}
	f.now = time.Date(2026, 11, 10, 9, 0, 0, 0, time.Local)
	f.deferred(t) // auto-wake rewrites the file
	f.write(t, "fatigue.json", `{"fatigue":0,"lastMessageTime":0,"manualSleep":true,"lastRestTime":`+jsonx.FormatNumber(float64(f.now.UnixMilli())-60000)+`}`)
	if got := f.get(t); got != `{"fatigue":0,"level":"sleeping","isNight":false,"mood":null,"energy":7,"valence":7,"updated":null}` {
		t.Fatal(got)
	}
	f.write(t, "fatigue.json", `not json`)
	if got := f.get(t); got != `{"fatigue":0,"level":"awake","isNight":false,"mood":null,"energy":7,"valence":7,"updated":null}` {
		t.Fatal(got)
	}
	for _, bad := range []string{`[]`, `null`, `{"fatigue":"1","lastMessageTime":0}`, `{"fatigue":1}`, `{"fatigue":1,"lastMessageTime":0,"x":"\u0041"}`, "\xff"} {
		f.write(t, "fatigue.json", bad)
		f.deferred(t)
	}
	f.write(t, "fatigue.json", `{"fatigue":0,"lastMessageTime":`+jsonx.FormatNumber(float64(f.now.UnixMilli()))+`}`)

	upd := f.now.Add(-time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	f.write(t, "emotions/base.md", "---\nmood:  calm \nenergy: 0x8\nvalence: abc\n: x\nupdated: "+upd+"\n---\nbody")
	if got := f.get(t); got != `{"fatigue":0,"level":"awake","isNight":false,"mood":"calm","energy":8,"valence":0,"updated":"`+upd+`"}` {
		t.Fatal(got)
	}
	old := f.now.Add(-7 * time.Hour).Format("2006-01-02T15:04")
	f.write(t, "emotions/base.md", "---\nmood: calm\nupdated: "+old+"\n---\n")
	if got := f.get(t); got != `{"fatigue":0,"level":"awake","isNight":false,"mood":null,"energy":7,"valence":7,"updated":null}` {
		t.Fatal(got)
	}
	f.write(t, "emotions/base.md", "---\nmood:\nenergy:\n---")
	if got := f.get(t); got != `{"fatigue":0,"level":"awake","isNight":false,"mood":null,"energy":0,"valence":7,"updated":null}` {
		t.Fatal(got)
	}
	f.write(t, "emotions/base.md", "--- \nmood: x\n---")
	if got := f.get(t); got != `{"fatigue":0,"level":"awake","isNight":false,"mood":null,"energy":7,"valence":7,"updated":null}` {
		t.Fatal(got)
	}
	f.write(t, "emotions/base.md", "---\nupdated: Nov 10 2026\n---")
	f.deferred(t)
	f.home = ""
	f.deferred(t)
}

func TestParseISO(t *testing.T) {
	utc := func(s string) float64 { tm, _ := time.Parse(time.RFC3339Nano, s); return float64(tm.UnixMilli()) }
	for in, want := range map[string]float64{
		"2026-11-10":                utc("2026-11-10T00:00:00Z"),
		"2026-11-10T01:02:03.456Z":  utc("2026-11-10T01:02:03.456Z"),
		"2026-11-10T01:02+08:00":    utc("2026-11-09T17:02:00Z"),
		"2026-11-10T24:00:00Z":      utc("2026-11-11T00:00:00Z"),
		"2024-02-29T00:00:00-01:30": utc("2024-02-29T01:30:00Z"),
	} {
		if got, ok := parseISO(in, time.UTC); !ok || got != want {
			t.Fatal(in, got, ok)
		}
	}
	for _, in := range []string{"2026-02-30", "2026-11-10T25:00Z", "2026-11-10 01:02", "2026-11-10T01:02:03.4Z", "+002026-01-01", "2026-11-10T01:02z"} {
		if _, ok := parseISO(in, time.UTC); ok {
			t.Fatal(in)
		}
	}
}
