package worktreedir

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	_ "github.com/ncruces/go-sqlite3/driver"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

func abs(t *testing.T, parts ...string) string {
	t.Helper()
	root := "/"
	if runtime.GOOS == "windows" {
		root = `D:\`
	}
	return filepath.Join(append([]string{root}, parts...)...)
}

func TestSetting(t *testing.T) {
	for raw, want := range map[string]string{
		`{}`:                                  "",
		`{"general":{}}`:                      "",
		`{"general":{"worktreesDir":1}}`:      "",
		`{"general":{"worktreesDir":"  "}}`:   "",
		`{"general":{"worktreesDir":" /x "}}`: "/x",
	} {
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		if got := Setting(o); got != want {
			t.Errorf("Setting(%s) = %q, want %q", raw, got, want)
		}
	}
	if Setting(nil) != "" {
		t.Error("nil settings")
	}
}

func TestExpand(t *testing.T) {
	home := abs(t, "home", "u")
	cases := map[string]string{
		"":                      "",
		"  ":                    "",
		"~":                     home,
		"~/wt":                  filepath.Join(home, "wt"),
		"relative/wt":           "",
		abs(t, "wt") + "/":      abs(t, "wt"),
		abs(t, "a", "..", "wt"): abs(t, "wt"),
	}
	if runtime.GOOS == "windows" {
		cases[`~\wt`] = filepath.Join(home, "wt")
		cases[`E:\worktrees`] = `E:\worktrees`
		cases[`E:/worktrees`] = `E:\worktrees`
	}
	for in, want := range cases {
		if got := Expand(in, home); got != want {
			t.Errorf("Expand(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Expand("~/wt", ""); got != "" {
		t.Errorf("~ without a home: %q", got)
	}
}

func TestResolve(t *testing.T) {
	home := abs(t, "home", "u")
	def := filepath.Join(home, "astra-app", "worktrees")
	var made []string
	ok := func(d string) error { made = append(made, d); return nil }
	bad := func(d string) error { return errors.New("read-only") }

	// Nothing set: the default, not made here.
	if d, s := Resolve("", "", home, ok); d != def || s != FromDefault || len(made) != 0 {
		t.Errorf("default: %q %q %v", d, s, made)
	}
	// The setting, ~ expanded, made.
	if d, s := Resolve("~/big/wt", "", home, ok); d != filepath.Join(home, "big", "wt") || s != FromSetting || len(made) != 1 || made[0] != d {
		t.Errorf("setting: %q %q %v", d, s, made)
	}
	// The environment's when there's no setting.
	if d, s := Resolve("", abs(t, "env", "wt"), home, ok); d != abs(t, "env", "wt") || s != FromEnv {
		t.Errorf("env: %q %q", d, s)
	}
	// The setting beats the environment.
	if d, s := Resolve(abs(t, "set"), abs(t, "env"), home, ok); d != abs(t, "set") || s != FromSetting {
		t.Errorf("setting over env: %q %q", d, s)
	}
	// A relative setting falls to the environment, then the default.
	if d, s := Resolve("wt", abs(t, "env"), home, ok); d != abs(t, "env") || s != FromEnv {
		t.Errorf("relative setting: %q %q", d, s)
	}
	// One that can't be made falls back to the default.
	if d, s := Resolve(abs(t, "ro"), "", home, bad); d != def || s != FromDefault {
		t.Errorf("unusable: %q %q", d, s)
	}
}

func TestResolveMakesTheFolder(t *testing.T) {
	root := t.TempDir()
	want := filepath.Join(root, "deep", "worktrees")
	if d, s := Resolve(want, "", root, nil); d != want || s != FromSetting {
		t.Fatalf("%q %q", d, s)
	}
	if fi, err := os.Stat(want); err != nil || !fi.IsDir() {
		t.Fatalf("not made: %v", err)
	}
	// A file in the way: the default.
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if d, s := Resolve(filepath.Join(file, "wt"), "", root, nil); d != Default(root) || s != FromDefault {
		t.Errorf("file in the way: %q %q", d, s)
	}
}

func TestOverrideAndEnv(t *testing.T) {
	root := t.TempDir()
	t.Setenv(EnvKey, "")
	if got := Override(""); got != "" {
		t.Errorf("nothing set: %q", got)
	}
	env := filepath.Join(root, "env")
	t.Setenv(EnvKey, env)
	if got := Override(""); got != env {
		t.Errorf("env: %q", got)
	}
	set := filepath.Join(root, "set")
	if got := Override(set); got != set {
		t.Errorf("setting: %q", got)
	}
}

func TestStored(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	if got := Stored(ctx, db); got != "" {
		t.Errorf("no table: %q", got)
	}
	if _, err := db.Exec(`CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if got := Stored(ctx, db); got != "" {
		t.Errorf("no row: %q", got)
	}
	if _, err := db.Exec(`INSERT INTO app_settings (id, settings_data) VALUES ('default', ?)`, `{"general":{"worktreesDir":"~/wt"}}`); err != nil {
		t.Fatal(err)
	}
	if got := Stored(ctx, db); got != "~/wt" {
		t.Errorf("row: %q", got)
	}
	if got := Stored(ctx, nil); got != "" {
		t.Errorf("nil db: %q", got)
	}
}

func TestManagedDirs(t *testing.T) {
	t.Cleanup(func() { SetSettingSource(nil) })
	home := abs(t, "home", "u")
	t0 := time.Unix(1000, 0)
	SetSettingSource(nil)
	if got := managedDirs(home, "", t0); len(got) != 0 {
		t.Errorf("nothing set: %q", got)
	}
	if got := managedDirs(home, "~/envwt", t0); len(got) != 1 || got[0] != filepath.Join(home, "envwt") {
		t.Errorf("env: %q", got)
	}
	setting, reads := "~/big/wt", 0
	SetSettingSource(func() string { reads++; return setting })
	if got := managedDirs(home, "", t0); len(got) != 1 || got[0] != filepath.Join(home, "big", "wt") {
		t.Errorf("setting: %q", got)
	}
	// Read again only after 5s; the folder it was before still counts.
	setting = abs(t, "d", "wt")
	managedDirs(home, "", t0.Add(time.Second))
	if reads != 1 {
		t.Errorf("%d reads within 5s", reads)
	}
	got := managedDirs(home, "relative", t0.Add(6*time.Second))
	if reads != 2 || len(got) != 2 || got[0] != filepath.Join(home, "big", "wt") || got[1] != abs(t, "d", "wt") {
		t.Errorf("after a change: %q (%d reads)", got, reads)
	}
	// Set again: forgets.
	SetSettingSource(func() string { return "" })
	if got := managedDirs(home, "", t0); len(got) != 0 {
		t.Errorf("after SetSettingSource: %q", got)
	}
}
