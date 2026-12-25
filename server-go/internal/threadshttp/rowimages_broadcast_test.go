package threadshttp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TestTurnRowForBroadcastImages: a row with images Go stored is broadcast
// as enrichMessageForBroadcast(extractAndPersistImages(row)) sends it — an
// image file part on the gallery cache URL is left alone, a tool image
// output whose gallery row has a file becomes {...rest, image_url}, one
// without stays; rows extractAndPersistImages would rewrite, and a gallery
// cache of another schema, are Node's (nil).
func TestTurnRowForBroadcastImages(t *testing.T) {
	db, _, svc := setupB26(t)
	svc.PublicPort = 24001
	ctx := context.Background()
	exec(t, db, `DROP TABLE gallery_images`)
	exec(t, db, `CREATE TABLE gallery_images (id TEXT PRIMARY KEY, message_id TEXT, file_path TEXT)`)
	exec(t, db, `CREATE TABLE gallery_cache_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
	exec(t, db, `INSERT INTO gallery_cache_meta VALUES ('schema_version', '2')`)
	dir := t.TempDir()
	shot := filepath.Join(dir, "inline-y.png")
	if err := os.WriteFile(shot, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	thread(t, db, "t", "T", `{}`)
	set := func(id, msg string) {
		message(t, db, id, "t", id, ts, ts)
		exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = ?`, msg, id)
	}
	cache := `http://localhost:24001/api/gallery/cache/inline-x.png`
	set("t--a", `{"id":"a","role":"assistant","parts":[{"type":"text","text":"hi"},{"type":"file","mediaType":"image/png","url":"`+cache+`"},`+
		`{"type":"tool-shot","toolCallId":"c1","state":"output-available","output":{"a":1,"image_cache_file":"inline-y.png","mime_type":"image/png"}},`+
		`{"type":"tool-other","toolCallId":"c2","output":{"image_cache_file":"z.png"}}]}`)
	exec(t, db, `INSERT INTO gallery_images VALUES ('t--a-0', 't--a', NULL), ('t--a-1', 't--a', ?)`, shot)
	row := svc.TurnAssistantForBroadcast(ctx, "t--a")
	if row == nil {
		t.Fatal("image row not broadcast")
	}
	got := string(jsonx.Marshal(row.Val("message")))
	want := `{"id":"a","role":"assistant","parts":[{"type":"text","text":"hi"},{"type":"file","mediaType":"image/png","url":"` + cache + `"},` +
		`{"type":"tool-shot","toolCallId":"c1","state":"output-available","output":{"a":1,"mime_type":"image/png","image_url":"http://localhost:24001/api/gallery/cache/inline-y.png"}},` +
		`{"type":"tool-other","toolCallId":"c2","output":{"image_cache_file":"z.png"}}]}`
	if got != want {
		t.Errorf("message:\n%s\nwant\n%s", got, want)
	}
	if m := string(jsonx.Marshal(row.Val("metadata"))); !strings.Contains(m, `"versionIndex":0,"versionCount":1`) {
		t.Errorf("metadata: %s", m)
	}

	// Node's: a data: image, a tool output still carrying base64, an image
	// on another URL whose gallery row has a file, a data: attachment.
	for id, parts := range map[string]string{
		"t--d": `{"type":"file","mediaType":"image/png","url":"data:image/png;base64,AAAA"}`,
		"t--b": `{"type":"tool-shot","output":{"image_base64":"AAAAAAAAAAAAAAAAAAAA"}}`,
		"t--e": `{"type":"file","mediaType":"image/png","url":"https://example.invalid/p.png"}`,
		"t--p": `{"type":"file","mediaType":"application/pdf","url":"data:application/pdf;base64,AAAA"}`,
	} {
		set(id, `{"id":"x","role":"assistant","parts":[`+parts+`]}`)
		if id == "t--e" {
			exec(t, db, `INSERT INTO gallery_images VALUES ('t--e-0', 't--e', ?)`, shot)
		}
		if svc.TurnAssistantForBroadcast(ctx, id) != nil {
			t.Errorf("%s broadcast in Go", id)
		}
	}
	// An external image without a gallery file is left as it is.
	set("t--f", `{"id":"f","role":"assistant","parts":[{"type":"file","mediaType":"image/png","url":"https://example.invalid/p.png"}]}`)
	if svc.TurnAssistantForBroadcast(ctx, "t--f") == nil {
		t.Error("external image not broadcast")
	}
	// A gallery cache Node would rebuild first.
	exec(t, db, `UPDATE gallery_cache_meta SET value = '1'`)
	if svc.TurnAssistantForBroadcast(ctx, "t--a") != nil {
		t.Error("broadcast over a stale gallery cache")
	}
}
