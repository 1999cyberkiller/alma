package threadshttp

import (
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// TestG184ContextImages: GET/PUT /api/threads/:threadId/context-images, as
// server.ts answers them.
func TestG184ContextImages(t *testing.T) {
	t.Setenv("TZ", "UTC")
	db, reg, _ := setupB26(t)
	const p = "/api/threads/t/context-images"
	call := func(method, target, body string, status int) string {
		t.Helper()
		return string(jsonx.Marshal(routetest.Obj(t, reg, method, target, body, status)))
	}
	if got := call("GET", "/api/threads/none/context-images", "", 404); got != `{"error":"Thread not found"}` {
		t.Fatal(got)
	}
	if got := call("PUT", "/api/threads/none/context-images", `{"keepRecent":1}`, 404); got != `{"error":"Thread not found"}` {
		t.Fatal(got)
	}
	settled(t, db)
	if got := call("GET", p, "", 200); got != `{"threadId":"t","images":[],"excludedCount":0}` {
		t.Fatal(got)
	}
	// The same cache file in both messages is one row, at its latest place.
	exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'u'`,
		`{"id":"u","role":"user","parts":[{"type":"text","text":"look"},{"type":"file","mediaType":"image/png","url":"http://localhost:24001/api/gallery/cache/inline-aaaa.png"},{"type":"file","mediaType":"image/png","url":"https://example.invalid/b.png"}]}`)
	exec(t, db, `UPDATE chat_messages SET message = ? WHERE id = 'a'`,
		`{"id":"a","role":"assistant","parts":[{"type":"tool-Screenshot","state":"output-available","output":{"image_cache_file":"inline-aaaa.png"}},{"type":"text","text":"hi"}]}`)
	got := routetest.Obj(t, reg, "GET", p, "", 200)
	imgs := got.Val("images").([]any)
	if len(imgs) != 2 || got.Val("excludedCount") != 0.0 {
		t.Fatalf("list: %s", jsonx.Marshal(got))
	}
	second := string(jsonx.Marshal(imgs[1]))
	if second != `{"key":"inline-aaaa.png","messageId":"a","role":"assistant","source":"tool","toolName":"Screenshot","url":"/api/gallery/cache/inline-aaaa.png","excluded":false}` {
		t.Fatal(second)
	}
	firstKey := imgs[0].(*jsonx.Object).Val("key").(string)

	readMeta := func() (ex, path, updated string) {
		t.Helper()
		if err := db.QueryRow(`SELECT coalesce(json_extract(metadata, '$.contextImageExclusions'), ''), json_extract(metadata, '$.activePath'), updated_at FROM chat_threads WHERE id = 't'`).Scan(&ex, &path, &updated); err != nil {
			t.Fatal(err)
		}
		return
	}
	_, _, before := readMeta()

	// keepRecent: the newest N kept, the rest taken out; metadata merged,
	// updatedAt left alone.
	got = routetest.Obj(t, reg, "PUT", p, `{"keepRecent":1}`, 200)
	if got.Val("excludedCount") != 1.0 || !jsonx.Truthy(got.Val("images").([]any)[0].(*jsonx.Object).Val("excluded")) {
		t.Fatalf("keepRecent 1: %s", jsonx.Marshal(got))
	}
	if ex, path, after := readMeta(); ex != `["`+firstKey+`"]` || path != `["u","a"]` || after != before {
		t.Fatalf("stored: %s %s %s->%s", ex, path, before, after)
	}
	if got := routetest.Obj(t, reg, "GET", p, "", 200); got.Val("excludedCount") != 1.0 {
		t.Fatalf("GET after PUT: %s", jsonx.Marshal(got))
	}
	// Number(body.keepRecent): null and [] are 0, "2" is 2.
	for body, n := range map[string]float64{`{"keepRecent":null}`: 2, `{"keepRecent":[]}`: 2, `{"keepRecent":"2"}`: 0, `{"keepRecent":99}`: 0} {
		if got := routetest.Obj(t, reg, "PUT", p, body, 200); got.Val("excludedCount") != n {
			t.Fatalf("%s: %s", body, jsonx.Marshal(got))
		}
	}
	for _, body := range []string{`{"keepRecent":-1}`, `{"keepRecent":1.5}`, `{"keepRecent":"x"}`, `{"keepRecent":{}}`} {
		if got := call("PUT", p, body, 400); got != `{"error":"keepRecent must be a whole number"}` {
			t.Fatalf("%s: %s", body, got)
		}
	}
	for _, body := range []string{`{}`, `{"excluded":"inline-aaaa.png"}`} {
		if got := call("PUT", p, body, 400); got != `{"error":"excluded must be a list of image keys"}` {
			t.Fatalf("%s: %s", body, got)
		}
	}
	// excluded: the whole set, cleaned; keys of no image are kept.
	got = routetest.Obj(t, reg, "PUT", p, `{"excluded":["inline-aaaa.png","inline-aaaa.png",3,"gone.png"]}`, 200)
	if got.Val("excludedCount") != 1.0 {
		t.Fatalf("excluded: %s", jsonx.Marshal(got))
	}
	if ex, _, _ := readMeta(); ex != `["inline-aaaa.png","gone.png"]` {
		t.Fatalf("stored %s", ex)
	}
}
