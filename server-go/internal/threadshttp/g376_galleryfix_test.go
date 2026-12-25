package threadshttp

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// TestG376GalleryURLFix: an image part whose gallery file is on disk but
// whose url is another port's (or a data: URL already cached) is rewritten
// to this server's gallery URL and persisted in Go, as getThread's
// extractAndPersistImages does: the row and updatedAt, the gallery rows
// (an assistant's re-synced with its sizes kept, a user's dropped), the FTS
// row after commit. The response keeps the old updatedAt. A second read
// writes nothing; the kill switch and a missing DataDir stay Node's.
func TestG376GalleryURLFix(t *testing.T) {
	db := routetest.DB(t, schema)
	dataDir := t.TempDir()
	var reindexed []string
	reg := router.New("")
	svc := &Service{DB: func() *sql.DB { return db }, PublicPort: 24001, DataDir: dataDir,
		ThreadSync: func(context.Context, string, any) error { return nil },
		Reindex: func(_ context.Context, _ *sql.DB, id string) (bool, error) {
			reindexed = append(reindexed, id)
			return true, nil
		}}
	Register(reg, svc)
	settled(t, db)
	exec(t, db, `DROP TABLE gallery_images`)
	exec(t, db, `CREATE TABLE gallery_images (id TEXT PRIMARY KEY, message_id TEXT, thread_id TEXT, thread_title TEXT, part_index INTEGER,
		media_type TEXT, filename TEXT, width INTEGER, height INTEGER, aspect_ratio REAL, file_path TEXT, created_at TEXT)`)
	exec(t, db, `CREATE TABLE gallery_hidden (id TEXT PRIMARY KEY)`)
	exec(t, db, `CREATE TABLE gallery_cache_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
	exec(t, db, `INSERT INTO gallery_cache_meta VALUES ('schema_version', '2')`)
	cache := filepath.Join(dataDir, "gallery_cache")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a-0.png", "u-0.png"} {
		if err := os.WriteFile(filepath.Join(cache, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	aPath, uPath := filepath.Join(cache, "a-0.png"), filepath.Join(cache, "u-0.png")
	staleA := `{"id":"a","role":"assistant","parts":[{"type":"file","mediaType":"image/png","url":"http://localhost:9/api/gallery/cache/a-0.png","filename":"a.png"},{"type":"text","text":"hi"}]}`
	staleU := `{"id":"u","role":"user","parts":[{"type":"text","text":"look"},{"type":"file","mediaType":"image/png","url":"data:image/png;base64,AAAA"}]}`
	setStale := func() {
		exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'a'`, staleA)
		exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'u'`, staleU)
		exec(t, db, `DELETE FROM gallery_images`)
		exec(t, db, `INSERT INTO gallery_images VALUES ('a-0', 'a', 't', 'old', 0, 'image/png', 'a.png', 2, 3, 0.5, ?, ?)`, aPath, t1)
		exec(t, db, `INSERT INTO gallery_images (id, message_id, file_path) VALUES ('u-0', 'u', ?)`, uPath)
	}
	setStale()

	fixedA := strings.Replace(staleA, "localhost:9", "localhost:24001", 1)
	fixedU := strings.Replace(staleU, "data:image/png;base64,AAAA", "http://localhost:24001/api/gallery/cache/u-0.png", 1)
	got := routetest.Obj(t, reg, "GET", "/api/threads/t", "", 200)
	msgs := got.Val("messages").([]any)
	if len(msgs) != 2 {
		t.Fatalf("messages = %d", len(msgs))
	}
	for i, want := range []string{fixedU, fixedA} {
		m := msgs[i].(*jsonx.Object)
		if g := js(m.Val("message")); g != want {
			t.Errorf("response row %d:\n%s\nwant\n%s", i, g, want)
		}
		if old := []string{t0, t1}[i]; m.Val("updatedAt") != old {
			t.Errorf("response row %d updatedAt %v, want the old %s", i, m.Val("updatedAt"), old)
		}
	}
	stored := func(id string) (msg, updated string) {
		t.Helper()
		if err := db.QueryRow(`SELECT message, updated_at FROM chat_messages WHERE id = ?`, id).Scan(&msg, &updated); err != nil {
			t.Fatal(err)
		}
		return
	}
	am, aAt := stored("a")
	um, uAt := stored("u")
	if am != fixedA || um != fixedU {
		t.Fatalf("stored:\n%s\n%s", am, um)
	}
	if aAt == t1 || uAt == t0 {
		t.Errorf("updatedAt not bumped: %s %s", aAt, uAt)
	}
	var gid, title, fp string
	var w, h int
	if err := db.QueryRow(`SELECT id, thread_title, width, height, file_path FROM gallery_images`).Scan(&gid, &title, &w, &h, &fp); err != nil {
		t.Fatal(err)
	}
	if gid != "a-0" || title != "T" || w != 2 || h != 3 || fp != aPath {
		t.Errorf("gallery row: %s %q %dx%d %s", gid, title, w, h, fp)
	}
	var n int
	db.QueryRow(`SELECT count(*) FROM gallery_images`).Scan(&n)
	if n != 1 {
		t.Errorf("gallery rows = %d, want the user's dropped", n)
	}
	sort.Strings(reindexed)
	if strings.Join(reindexed, ",") != "a,u" {
		t.Errorf("reindexed %v", reindexed)
	}

	// Nothing left to rewrite: no write.
	reindexed = nil
	routetest.Obj(t, reg, "GET", "/api/threads/t", "", 200)
	if _, at := stored("a"); at != aAt || len(reindexed) != 0 {
		t.Errorf("second read wrote: %s %v", at, reindexed)
	}

	// Kill switch, and no DataDir: Node's.
	setStale()
	t.Setenv("ALMA_NODE_GALLERY_URL_FIX", "1")
	isDefer(t, reg, "GET", "/api/threads/t", "")
	t.Setenv("ALMA_NODE_GALLERY_URL_FIX", "")
	svc.DataDir = ""
	isDefer(t, reg, "GET", "/api/threads/t", "")
	if m, _ := stored("a"); m != staleA {
		t.Errorf("a deferred read wrote: %s", m)
	}
}
