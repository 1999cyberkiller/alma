package threadshttp

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// TestG375bImageWhys: a row the GET image pass leaves to Node says which
// case (a fixed phrase for the wake reason).
func TestG375bImageWhys(t *testing.T) {
	db := routetest.DB(t, `CREATE TABLE gallery_images (id TEXT PRIMARY KEY, message_id TEXT, file_path TEXT);
CREATE TABLE gallery_cache_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
INSERT INTO gallery_cache_meta VALUES ('schema_version', '2');`)
	f := filepath.Join(t.TempDir(), "m-0.png")
	if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO gallery_images VALUES ('stale-0', 'stale', ?)`, f); err != nil {
		t.Fatal(err)
	}
	s := &Service{PublicPort: 24001}
	row := func(id, parts string) *jsonx.Object {
		v, err := jsonx.Parse([]byte(`{"id":"` + id + `","message":{"role":"assistant","parts":[` + parts + `]}}`))
		if err != nil {
			t.Fatal(err)
		}
		return v.(*jsonx.Object)
	}
	img := func(url string) string { return `{"type":"file","mediaType":"image/png","url":"` + url + `"}` }
	for _, c := range []struct{ id, parts, why string }{
		{"m", img("http://localhost:24001/api/gallery/cache/a.png"), ""},
		{"m", img("https://example.invalid/a.png"), ""},
		{"m", img("data:image/png;base64,aGk="), "image data URL"},
		{"stale", img("http://localhost:9/api/gallery/cache/m-0.png"), "stale gallery URL"},
		{"m", `{"type":"file","mediaType":"application/pdf","url":"data:application/pdf;base64,aGk="}`, "inline file part"},
		{"m", `{"type":"tool-x","state":"output-available","output":{"image_base64":"aGVsbG8gd29ybGQgaGVsbG8="}}`, "tool image base64"},
		{"m", `5`, "part not an object"},
	} {
		if got := s.imageRowWhy(db, row(c.id, c.parts)); got != c.why {
			t.Errorf("%s: why %q, want %q", c.parts, got, c.why)
		}
	}
	if got := (&Service{}).imageRowWhy(db, row("m", img("x"))); got != "no public port" {
		t.Errorf("no port: %q", got)
	}
}
