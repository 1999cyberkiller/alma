package threadshttp

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// TestG228GetThreadImages: a thread with image parts is read in Go when
// extractAndPersistImages would leave every row as it is; tool image
// outputs come back slimmed to image_url, as slimMessageForRenderer sends
// them, and the stored rows are not touched. A row Node would rewrite, and
// the kill switch, stay Node's.
func TestG228GetThreadImages(t *testing.T) {
	db := routetest.DB(t, schema)
	var synced []string
	reg := router.New("")
	svc := &Service{DB: func() *sql.DB { return db }, PublicPort: 24001, ThreadSync: func(_ context.Context, typ string, _ any) error {
		synced = append(synced, typ)
		return nil
	}}
	Register(reg, svc)
	settled(t, db)
	exec(t, db, `DROP TABLE gallery_images`)
	exec(t, db, `CREATE TABLE gallery_images (id TEXT PRIMARY KEY, message_id TEXT, file_path TEXT)`)
	exec(t, db, `CREATE TABLE gallery_cache_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
	exec(t, db, `INSERT INTO gallery_cache_meta VALUES ('schema_version', '2')`)
	shot := filepath.Join(t.TempDir(), "inline-y.png")
	if err := os.WriteFile(shot, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	cache := `http://localhost:24001/api/gallery/cache/inline-x.png`
	userImg := `{"id":"u","role":"user","parts":[{"type":"text","text":"look"},{"type":"file","mediaType":"image/png","url":"` + cache + `"}]}`
	asstImg := `{"id":"a","role":"assistant","parts":[{"type":"tool-shot","toolCallId":"c1","state":"output-available","output":{"a":1,"image_cache_file":"inline-y.png"}},` +
		`{"type":"tool-other","toolCallId":"c2","output":{"image_cache_file":"z.png"}},{"type":"text","text":"done"}]}`
	exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'u'`, userImg)
	exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'a'`, asstImg)
	exec(t, db, `INSERT INTO gallery_images VALUES ('a-0', 'a', ?)`, shot)

	want := `{"id":"a","role":"assistant","parts":[{"type":"tool-shot","toolCallId":"c1","state":"output-available","output":{"a":1,"image_url":"http://localhost:24001/api/gallery/cache/inline-y.png"}},` +
		`{"type":"tool-other","toolCallId":"c2","output":{"image_cache_file":"z.png"}},{"type":"text","text":"done"}]}`
	check := func() {
		t.Helper()
		got := routetest.Obj(t, reg, "GET", "/api/threads/t", "", 200)
		msgs := got.Val("messages").([]any)
		if len(msgs) != 2 {
			t.Fatalf("messages = %d", len(msgs))
		}
		if m := js(msgs[0].(*jsonx.Object).Val("message")); m != userImg {
			t.Errorf("user row:\n%s\nwant\n%s", m, userImg)
		}
		if m := js(msgs[1].(*jsonx.Object).Val("message")); m != want {
			t.Errorf("assistant row:\n%s\nwant\n%s", m, want)
		}
		var stored string
		if err := db.QueryRow(`SELECT message FROM chat_messages WHERE id = 'a'`).Scan(&stored); err != nil || stored != asstImg {
			t.Fatalf("stored row changed: %s %v", stored, err)
		}
	}
	check()
	if len(synced) != 0 {
		t.Fatalf("a read broadcast: %v", synced)
	}

	// The chronology refresh still writes in Go with images on the thread.
	exec(t, db, `UPDATE chat_threads SET metadata = '{"activePath":["u","a"],"_activePathRebuilt":true}'`)
	check()
	if strings.Join(synced, ",") != "thread_updated" {
		t.Fatalf("refresh broadcasts: %v", synced)
	}

	// Kill switch: Node's, as before.
	t.Setenv("ALMA_NODE_GET_THREAD_IMAGES", "1")
	isDefer(t, reg, "GET", "/api/threads/t", "")
	t.Setenv("ALMA_NODE_GET_THREAD_IMAGES", "")

	// Rows extractAndPersistImages would rewrite are Node's.
	for name, msg := range map[string]string{
		"data url":     `{"id":"u","role":"user","parts":[{"type":"file","mediaType":"image/png","url":"data:image/png;base64,AAAA"}]}`,
		"base64 tool":  `{"id":"u","role":"user","parts":[{"type":"tool-shot","output":{"image_base64":"AAAAAAAAAAAAAAAAAAAA"}}]}`,
		"data pdf":     `{"id":"u","role":"user","parts":[{"type":"file","mediaType":"application/pdf","url":"data:application/pdf;base64,AAAA"}]}`,
		"parts object": `{"id":"u","role":"user","parts":{"0":{"type":"file"}}}`,
	} {
		exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'u'`, msg)
		if _, err := routetest.Do(t, reg, "GET", "/api/threads/t", ""); err == nil {
			t.Errorf("%s: read in Go", name)
		}
	}
	// Another gallery cache schema: rebuilt by Node first.
	exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'u'`, userImg)
	exec(t, db, `UPDATE gallery_cache_meta SET value = '1'`)
	isDefer(t, reg, "GET", "/api/threads/t", "")
}
