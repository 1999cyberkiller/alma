package threadshttp

import (
	"context"
	"database/sql"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// TestG374InlineTextParts: a pasted text file (a data: URL part whose type
// or name is text-like) and a DOCX stay inline in Node's
// extractAndPersistImages, so a thread with one is read in Go, the row
// untouched; a PDF is still persisted by Node.
func TestG374InlineTextParts(t *testing.T) {
	db := routetest.DB(t, schema)
	reg := router.New("")
	Register(reg, &Service{DB: func() *sql.DB { return db }, PublicPort: 24001, ThreadSync: func(context.Context, string, any) error { return nil }})
	settled(t, db)
	exec(t, db, `DROP TABLE gallery_images`)
	exec(t, db, `CREATE TABLE gallery_images (id TEXT PRIMARY KEY, message_id TEXT, file_path TEXT)`)
	exec(t, db, `CREATE TABLE gallery_cache_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
	exec(t, db, `INSERT INTO gallery_cache_meta VALUES ('schema_version', '2')`)

	part := func(mt, name string) string {
		p := `{"type":"file","mediaType":"` + mt + `","url":"data:` + mt + `;base64,aGk="`
		if name != "" {
			p += `,"filename":"` + name + `"`
		}
		return `{"id":"u","role":"user","parts":[{"type":"text","text":"see"},` + p + `}]}`
	}
	read := []string{
		part("text/markdown; charset=utf-8", "notes.md"),
		part("text/x-diff; charset=utf-8", ""),
		part("application/json", "a.json"),
		part("application/octet-stream", "main.go"),
		part("application/vnd.openxmlformats-officedocument.wordprocessingml.document", "a.docx"),
	}
	for _, msg := range read {
		exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'u'`, msg)
		got := routetest.Obj(t, reg, "GET", "/api/threads/t", "", 200)
		if m := js(got.Val("messages").([]any)[0].(*jsonx.Object).Val("message")); m != msg {
			t.Errorf("row:\n%s\nwant\n%s", m, msg)
		}
		var stored string
		if err := db.QueryRow(`SELECT message FROM chat_messages WHERE id = 'u'`).Scan(&stored); err != nil || stored != msg {
			t.Fatalf("stored row changed: %s %v", stored, err)
		}
	}
	for _, msg := range []string{
		part("application/pdf", "a.pdf"),
		part("application/octet-stream", "a.bin"),
		`{"id":"u","role":"user","parts":[{"type":"file","mediaType":"text/plain","url":"data:text/plain;base64,aGk=","filename":5}]}`,
	} {
		exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'u'`, msg)
		isDefer(t, reg, "GET", "/api/threads/t", "")
	}

	// Kill switch: Node's, as before.
	exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'u'`, read[0])
	t.Setenv("ALMA_NODE_INLINE_TEXT_PARTS", "1")
	isDefer(t, reg, "GET", "/api/threads/t", "")
}
