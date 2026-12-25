package app

import "testing"

// Discord (tangcuyu): a chat in ~/Documents/Astra/<day>/<slug> wrote a .md
// into another chat's outputs folder; the Write tool answered with
// file_path "../../../../Documents/Astra/…", and the dock opened that as a
// workspace file: "alma api 403: Access denied".
func TestC1ArtDockPathClimbsOut(t *testing.T) {
	ws := "/Users/t/Documents/Astra/2026-11-26/notes"
	out := "../../../../Documents/Astra/2026-11-04/alma-chat/outputs/plan/plan-20261126.md"
	want := "/Users/t/Documents/Astra/2026-11-04/alma-chat/outputs/plan/plan-20261126.md"

	cases := []struct{ raw, ws, want string }{
		{out, ws, want},
		{"./" + out, ws, want},
		// Out and back in: a workspace file again.
		{"../notes/outputs/a.md", ws, "outputs/a.md"},
		{"outputs/../work/a.md", ws, "work/a.md"},
		{"outputs/a.md", ws, "outputs/a.md"},
		{"./outputs/a.md", ws, "outputs/a.md"},
		// Absolute paths: inside by their relative path, else as they are.
		{ws + "/outputs/a.md", ws, "outputs/a.md"},
		{ws + "/../other/a.md", ws, "/Users/t/Documents/Astra/2026-11-26/other/a.md"},
		{"/etc/hosts", ws, "/etc/hosts"},
		// No workspace to join to: left for the server to refuse.
		{out, "", "../../../../Documents/Astra/2026-11-04/alma-chat/outputs/plan/plan-20261126.md"},
		// Windows: the tool's path.relative uses backslashes.
		{`..\..\other\a.md`, `C:\Users\t\proj\sub`, "C:/Users/t/other/a.md"},
		{`..\sub\a.md`, `C:\Users\t\proj\sub`, "a.md"},
		{"", ws, ""},
	}
	for _, c := range cases {
		if got := c1ArtDockPath(c.raw, c.ws); got != c.want {
			t.Errorf("c1ArtDockPath(%q, %q) = %q, want %q", c.raw, c.ws, got, c.want)
		}
	}
}

// The end-resource card joined the relative path to the workspace without
// folding "..", so it looked inside the workspace and opened as "../../…".
func TestC1ArtEndCardOutsideWorkspace(t *testing.T) {
	ws := "/Users/t/Documents/Astra/2026-11-26/notes"
	abs := w5ResAbs("../../../../Documents/Astra/2026-11-04/alma-chat/outputs/x.md", ws)
	if abs != "/Users/t/Documents/Astra/2026-11-04/alma-chat/outputs/x.md" {
		t.Fatalf("w5ResAbs = %q", abs)
	}
	if rel, ok := c1ArtRelPath(abs, ws); ok {
		t.Fatalf("c1ArtRelPath(%q) = %q, inside; want outside", abs, rel)
	}
	if got := srcAbsPath("../x.md", ws); got != "/Users/t/Documents/Astra/2026-11-26/x.md" {
		t.Fatalf("srcAbsPath = %q", got)
	}
	if got := w5ResAbs("outputs/x.md", ws); got != ws+"/outputs/x.md" {
		t.Fatalf("w5ResAbs inside = %q", got)
	}
}

func TestC1ArtRelPathDotDot(t *testing.T) {
	ws := "/w/proj"
	for _, p := range []string{"/w/proj/../x.md", "/w/proj/a/../../x.md"} {
		if rel, ok := c1ArtRelPath(p, ws); ok {
			t.Errorf("c1ArtRelPath(%q) = %q, want outside", p, rel)
		}
		if rel, ok := x1WorkspaceRel(p, ws); ok {
			t.Errorf("x1WorkspaceRel(%q) = %q, want outside", p, rel)
		}
	}
	if rel, ok := c1ArtRelPath("/w/proj/a/../b.md", ws); !ok || rel != "b.md" {
		t.Errorf("c1ArtRelPath inside = %q, %v", rel, ok)
	}
	if got := c1ArtCleanAbs(`\\srv\share\a\..\b.md`); got != "//srv/share/b.md" {
		t.Errorf("c1ArtCleanAbs UNC = %q", got)
	}
}

func TestC1ArtTildePath(t *testing.T) {
	home := "/Users/t"
	cases := map[string]string{
		"/Users/t/Documents/Astra/x.md": "~/Documents/Astra/x.md",
		"/Users/tt/x.md":                "/Users/tt/x.md",
		"/etc/hosts":                    "/etc/hosts",
		"/Users/t":                      "/Users/t",
	}
	for p, want := range cases {
		if got := c1ArtTildePath(p, home); got != want {
			t.Errorf("c1ArtTildePath(%q) = %q, want %q", p, got, want)
		}
	}
	if got := c1ArtShowPath("outputs/a.md"); got != "outputs/a.md" {
		t.Errorf("c1ArtShowPath(rel) = %q", got)
	}
}
