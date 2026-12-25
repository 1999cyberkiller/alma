package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSkill(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveBundledDirOrder(t *testing.T) {
	root := t.TempDir()
	p := NodePaths{Dirname: filepath.Join(root, "app", "bin"), AppPath: filepath.Join(root, "cwd")}
	if got := ResolveBundledDir(p); got != "" {
		t.Fatalf("nothing there: got %q", got)
	}
	// The app path's candidate, then __dirname's, then resources' win.
	app := filepath.Join(root, "cwd", "electron", "skills", "bundled")
	os.MkdirAll(app, 0o755)
	if got := ResolveBundledDir(p); got != app {
		t.Fatalf("got %q, want %q", got, app)
	}
	dn := filepath.Join(root, "app", "skills", "bundled")
	os.MkdirAll(dn, 0o755)
	if got := ResolveBundledDir(p); got != dn {
		t.Fatalf("got %q, want %q", got, dn)
	}
	p.ResourcesPath = filepath.Join(root, "res")
	rs := filepath.Join(root, "res", "bundled-skills")
	os.MkdirAll(rs, 0o755)
	if got := ResolveBundledDir(p); got != rs {
		t.Fatalf("got %q, want %q", got, rs)
	}
	// An unset resourcesPath is path.join('', 'bundled-skills'): relative.
	if c := BundledCandidates(NodePaths{})[0]; c != "bundled-skills" {
		t.Fatalf("relative candidate %q", c)
	}
}

func TestCleanupLegacyBundled(t *testing.T) {
	home := t.TempDir()
	bundled := filepath.Join(t.TempDir(), "bundled")
	personal := filepath.Join(home, ".config", "astra-app", "skills")
	md := "---\nname: Pdf\ndescription: d\n---\nbody\n"
	writeSkill(t, bundled, "pdf", md)
	writeSkill(t, bundled, "docx", "---\nname: docx\ndescription: d\n---\nx\n")
	writeSkill(t, bundled, "xlsx", "---\nname: xlsx\ndescription: d\n---\ny\n")
	writeSkill(t, personal, "PDF", "\n"+md+"  \n")                                                    // identical after trim
	writeSkill(t, personal, "docx", "---\nname: docx\nalways-inject: true\ndescription: d\n---\nx\n") // only the legacy line
	writeSkill(t, personal, "xlsx", "---\nname: xlsx\ndescription: mine\n---\ny\n")                   // customized
	writeSkill(t, personal, "other", md)                                                              // not bundled
	svc := &Service{Home: func() (string, error) { return home, nil }}

	// No bundled skills: nothing removed, no marker.
	svc.CleanupLegacyBundled("")
	if _, err := os.Stat(filepath.Join(personal, migrationMarker)); err == nil {
		t.Fatal("marker written with no bundled skills")
	}
	svc.CleanupLegacyBundled(bundled)
	for name, want := range map[string]bool{"PDF": false, "docx": false, "xlsx": true, "other": true} {
		_, err := os.Stat(filepath.Join(personal, name))
		if (err == nil) != want {
			t.Errorf("%s: present %v, want %v", name, err == nil, want)
		}
	}
	m, err := os.ReadFile(filepath.Join(personal, migrationMarker))
	if err != nil || !strings.HasPrefix(string(m), "Migration completed at ") || !strings.HasSuffix(string(m), "\nRemoved 2 legacy copies.\n") {
		t.Fatalf("marker %q (%v)", m, err)
	}
	// Once: a copy that appears later stays.
	writeSkill(t, personal, "pdf", md)
	svc.CleanupLegacyBundled(bundled)
	if _, err := os.Stat(filepath.Join(personal, "pdf")); err != nil {
		t.Fatal("the second run removed a copy")
	}
}
