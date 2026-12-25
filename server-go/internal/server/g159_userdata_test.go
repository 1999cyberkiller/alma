package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The stores are in <userData> as Node had them (Discord: Harry: on
// Windows %APPDATA%\alma\leads, not %USERPROFILE%\.config\astra-app\leads).
func TestUserDataStoresWhereNodeKeptThem(t *testing.T) {
	t.Setenv("ALMA_USER_DATA_DIR", "")
	data := filepath.Join(t.TempDir(), "alma")
	s := &Server{}
	s.cfg.DataDir = data
	if got, want := s.leadsFile(), filepath.Join(data, "leads", "leads.json"); got != want {
		t.Fatalf("leads %q, want %q", got, want)
	}
	if got, want := s.legionFile(), filepath.Join(data, "legion", "legion.json"); got != want {
		t.Fatalf("legion %q, want %q", got, want)
	}
	t.Setenv("ALMA_DATA_DIR", data)
	if got, want := filepath.Join(userDataDir("", "leads"), "leads.json"), s.leadsFile(); got != want {
		t.Fatalf("leadThread reads %q, the service %q", got, want)
	}
}

func TestAdoptConfigStoreMovesAndMerges(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "config", "leads.json")
	want := filepath.Join(dir, "data", "leads", "leads.json")
	write := func(f, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Only the config store: it is moved as it is.
	write(old, `{"version":2,"leads":{"herdr:a":{"ref":"herdr:a","updatedAt":5}},"handoffs":[]}`)
	adoptStore(old, want, mergeLeads)
	b, err := os.ReadFile(want)
	if err != nil || !strings.Contains(string(b), `"herdr:a"`) {
		t.Fatalf("moved: %s %v", b, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old store still there: it would be merged again")
	}
	if _, err := os.Stat(old + ".moved"); err != nil {
		t.Fatal("old store not kept aside")
	}

	// Both: the user-data leads stay, new ones come in, a later update wins.
	write(want, `{"version":2,"leads":{"herdr:a":{"ref":"herdr:a","title":"old","updatedAt":5},"herdr:b":{"ref":"herdr:b","updatedAt":1}},"handoffs":[{"from":"x","to":"y"}]}`)
	write(old, `{"version":2,"leads":{"herdr:a":{"ref":"herdr:a","title":"new","updatedAt":9},"herdr:c":{"ref":"herdr:c","updatedAt":2}},"handoffs":[{"from":"x","to":"y"},{"from":"y","to":"z"}]}`)
	adoptStore(old, want, mergeLeads)
	b, _ = os.ReadFile(want)
	got := string(b)
	for _, s := range []string{`"herdr:b"`, `"herdr:c"`, `"new"`, `"z"`} {
		if !strings.Contains(got, s) {
			t.Fatalf("merged store lacks %s: %s", s, got)
		}
	}
	if strings.Contains(got, `"old"`) || strings.Count(got, `"from"`) != 2 {
		t.Fatalf("merge: %s", got)
	}

	// Legion: squads by id.
	lw := filepath.Join(dir, "data", "legion", "legion.json")
	lo := filepath.Join(dir, "config", "legion.json")
	write(lw, `{"version":1,"units":[],"squads":[{"id":"s1"}],"ops":[]}`)
	write(lo, `{"version":1,"units":[{"id":"u1"}],"squads":[{"id":"s1"},{"id":"s2"}],"ops":[]}`)
	adoptStore(lo, lw, mergeLegion)
	b, _ = os.ReadFile(lw)
	if got := string(b); strings.Count(got, `"s1"`) != 1 || !strings.Contains(got, `"s2"`) || !strings.Contains(got, `"u1"`) {
		t.Fatalf("legion merge: %s", got)
	}

	// The same file: nothing happens.
	adoptStore(lw, lw, mergeLegion)
	if _, err := os.Stat(lw); err != nil {
		t.Fatal("same-file adopt moved it away")
	}
}
