package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

// G146: a herdr task's files not yet saved are saved by Go, where it reads
// every part as Node would: data: URLs and gallery-cache files, copied to
// attachments/<hash>/<name> with their pixel size and recorded in the
// message's metadata without a broadcast. Anything else is still Node's.
func TestG146TurnAttachmentsSaved(t *testing.T) {
	db := routetest.DB(t, crystalReadsSchema)
	data := t.TempDir()
	var mu sync.Mutex
	var asked, broadcasts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		asked = append(asked, string(body))
		mu.Unlock()
		io.WriteString(w, `{"attachments":[{"path":"/node/saved.webp","mediaType":"image/webp","size":1}]}`)
	}))
	defer srv.Close()
	s := &Server{db: db, cfg: Config{DataDir: data}, Bridge: nodebridge.New(func() string { return strings.TrimPrefix(srv.URL, "http://") }, "s")}
	s.trash = &threadshttp.Service{DB: s.DB, ThreadSync: func(_ context.Context, typ string, _ any) error {
		mu.Lock()
		broadcasts = append(broadcasts, typ)
		mu.Unlock()
		return nil
	}}
	nodeAsked := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(asked)
	}

	png, _ := hex.DecodeString("89504e470d0a1a0a0000000d4948445200000280000001e0080600000000000000")
	// A JPEG turned a quarter by its EXIF orientation (6): 400x300 stored, 300x400 seen.
	jpeg, _ := hex.DecodeString("ffd8ffe100224578696600004d4d002a00000008000101120003000000010006000000000000ffc0001108012c019003012200021101031101")
	os.MkdirAll(filepath.Join(data, "gallery_cache"), 0o755)
	os.WriteFile(filepath.Join(data, "gallery_cache", "upload-1.jpg"), jpeg, 0o644)
	part := func(url, mediaType, filename string) string {
		o := jsonx.NewObject()
		o.Set("type", "file")
		o.Set("url", url)
		if mediaType != "" {
			o.Set("mediaType", mediaType)
		}
		if filename != "" {
			o.Set("filename", filename)
		}
		return o.String()
	}
	crThread(t, db, "t", true,
		`{"role":"user","parts":[{"type":"text","text":"see"},`+
			part("data:image/png;base64,"+base64.StdEncoding.EncodeToString(png), "image/png", "shot.png")+`,`+
			part("http://localhost:24001/api/gallery/cache/upload-1.jpg", "image/png", "")+`,`+
			part("data:text/plain,", "text/plain", "empty.txt")+`,`+
			part("data:,a%20b", "", "")+`]}`,
		`{"role":"assistant","parts":[]}`)
	mustExec(t, db, `UPDATE chat_messages SET metadata = '{"other":1}' WHERE id = 't-0'`)

	pngAt := filepath.Join(data, "attachments", hashOf(png), "shot.png")
	want := `[` +
		`{"filename":"shot.png","path":` + jsonx.MarshalString(pngAt) + `,"mediaType":"image/png","size":33,"width":640,"height":480},` +
		`{"path":` + jsonx.MarshalString(filepath.Join(data, "attachments", hashOf(jpeg), "attachment.png")) + `,"mediaType":"image/png","size":57,"width":300,"height":400},` +
		`{"path":` + jsonx.MarshalString(filepath.Join(data, "attachments", hashOf([]byte("a b")), "attachment.octetstr")) + `,"mediaType":"application/octet-stream","size":3}]`
	// The quiet metadata write the save makes (no broadcast).
	pre := jsonx.NewObject()
	pre.Set("other", float64(1))
	if ok, err := s.trash.UpdateMessageMetadataQuiet(context.Background(), "t-0", pre); !ok || err != nil {
		t.Fatal("metadata write:", ok, err)
	}
	msg := "t-1"
	got, err := s.herdrTurnAttachments("t", &msg)
	if err != nil || jsonx.MarshalString(got) != want {
		t.Fatal(jsonx.MarshalString(got), err)
	}
	if b, err := os.ReadFile(pngAt); err != nil || string(b) != string(png) {
		t.Fatal(err)
	}
	var meta string
	if err := db.QueryRow(`SELECT metadata FROM chat_messages WHERE id = 't-0'`).Scan(&meta); err != nil || meta != `{"other":1,"attachments":`+want+`}` {
		t.Fatal(meta, err)
	}
	mu.Lock()
	if len(asked) != 0 || len(broadcasts) != 0 {
		t.Fatal(asked, broadcasts)
	}
	mu.Unlock()
	// Asked again: the empty part was never saved, so (as in Node) all are
	// saved again, into the files already there.
	if got, _ := s.herdrTurnAttachments("t", &msg); jsonx.MarshalString(got) != want || nodeAsked() != 0 {
		t.Fatal(jsonx.MarshalString(got))
	}
	// Every part saved: read back from the metadata, the gallery file gone.
	empty := part("data:text/plain,", "text/plain", "empty.txt") + ","
	mustExec(t, db, `UPDATE chat_messages SET message = replace(message, ?, '') WHERE id = 't-0'`, empty)
	os.Remove(filepath.Join(data, "gallery_cache", "upload-1.jpg"))
	if got, _ := s.herdrTurnAttachments("t", &msg); jsonx.MarshalString(got) != want || nodeAsked() != 0 {
		t.Fatal(jsonx.MarshalString(got))
	}
	// A saved file gone: saved again, here the gallery's loopback: Node's.
	os.Remove(pngAt)
	if got, _ := s.herdrTurnAttachments("t", &msg); jsonx.MarshalString(got) != `[{"path":"/node/saved.webp","mediaType":"image/webp","size":1}]` || nodeAsked() != 1 {
		t.Fatal(jsonx.MarshalString(got))
	}

	// A second turn: a WebP (sized by image-size alone) is Node's, and so
	// is a remote URL; nothing is written for them here.
	for _, p := range []string{
		part("data:image/webp;base64,UklGRh4AAABXRUJQVlA4WAoAAAAAAAAADwAAFwAA", "image/webp", "a.webp"),
		part("https://example.invalid/x.png", "image/png", "x.png"),
	} {
		mustExec(t, db, `DELETE FROM chat_messages WHERE thread_id = 't2'`)
		mustExec(t, db, `DELETE FROM chat_threads WHERE id = 't2'`)
		crThread(t, db, "t2", true, `{"role":"user","parts":[`+part("data:,first", "", "")+`,`+p+`]}`)
		n := nodeAsked()
		got, err := s.herdrTurnAttachments("t2", nil)
		if err != nil || jsonx.MarshalString(got) != `[{"path":"/node/saved.webp","mediaType":"image/webp","size":1}]` || nodeAsked() != n+1 {
			t.Fatal(p, jsonx.MarshalString(got), err)
		}
		if _, err := os.Stat(filepath.Join(data, "attachments", hashOf([]byte("first")))); err == nil {
			t.Fatal("saved part of a turn Node saves")
		}
	}

	// Nothing with bytes: nothing saved, the metadata left alone.
	crThread(t, db, "t3", true, `{"role":"user","parts":[`+part("data:text/plain,", "", "")+`,`+part("data:text/plain,%E0%A4%A", "", "")+`]}`)
	if got, err := s.herdrTurnAttachments("t3", nil); err != nil || jsonx.MarshalString(got) != `[]` {
		t.Fatal(jsonx.MarshalString(got), err)
	}
	if err := db.QueryRow(`SELECT metadata FROM chat_messages WHERE id = 't3-0'`).Scan(&meta); err != nil || meta != "{}" {
		t.Fatal(meta, err)
	}

	// No data dir (or no threads service): Node's, as before.
	s.cfg.DataDir = ""
	n := nodeAsked()
	if _, err := s.herdrTurnAttachments("t3", nil); err != nil || nodeAsked() != n+1 {
		t.Fatal(err, nodeAsked())
	}
}

// hashOf is materializeAttachment's folder: sha256 hex, first 16.
func hashOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])[:16]
}

// The Node code Go saves as, as ported.
func TestG146TurnAttachmentsNodeSource(t *testing.T) {
	for file, wants := range map[string][]string{
		"electron/services/turnAttachments.ts": {
			"if (mediaType && !mediaType.startsWith('image/')) return undefined;",
			"const rotated = typeof d.orientation === 'number' && d.orientation >= 5;",
			"const type = mediaType || 'application/octet-stream';",
			"...(filename ? { filename } : {}),\n        path: filePath,\n        mediaType: type,\n        size: bytes.length,\n        ...(imageDimensions(bytes, type) ?? {}),",
			"if (stored.length >= parts.length && stored.every(a => fs.existsSync(a.path))) {",
			"if (!bytes?.length) {",
			"saved.push(await saveAttachment(deps.attachmentsDir, bytes, p.filename, p.mediaType));",
			"if (saved.length) {\n            try {\n                deps.updateMetadata(row.id, saved);",
		},
		"electron/services/attachmentFiles.ts": {
			".basename(filename || '')\n        .replace(/[/\\\\:*?\"<>|]/g, '_')\n        .replace(/\\p{Cc}/gu, '_')\n        .replace(/^\\.+/, '')\n        .trim()\n        .slice(0, 180);",
			"?.replace(/[^a-z0-9]/gi, '')\n        .slice(0, 8);\n    return `attachment.${sub || 'bin'}`;",
			"const hash = crypto.createHash('sha256').update(bytes).digest('hex').slice(0, 16);",
			"if (st.size === bytes.length) return filePath;",
		},
		"electron/server.ts": {
			"this.attachmentsDir = path.join(userDataPath, 'attachments');",
			"return /;base64/i.test(header) ? Buffer.from(d.slice(comma + 1), 'base64') : Buffer.from(decodeURIComponent(d.slice(comma + 1)), 'utf-8');",
			"if (url.startsWith('file://')) {\n            try {\n                return await fs.promises.readFile(fileURLToPath(url));\n            } catch {\n                return undefined;",
			"const cacheName = fileUrl.split('/api/gallery/cache/')[1]?.split(/[?#]/)[0];",
			"const cachePath = path.join(this.galleryCacheDir, decodeURIComponent(cacheName));\n                    if (fs.existsSync(cachePath)) {\n                        const buf = await fs.promises.readFile(cachePath);",
			"updateMetadata: (id, attachments) => {\n                    databaseService.updateMessageMetadata(id, { attachments });",
		},
		"package.json": {`"image-size": "1.1.1",`},
	} {
		src, err := os.ReadFile(filepath.Join("..", "..", "..", file))
		if err != nil {
			t.Skip(err)
		}
		for _, w := range wants {
			if !strings.Contains(string(src), w) {
				t.Fatalf("%s lost %q", file, w)
			}
		}
	}
}
