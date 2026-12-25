package attachments

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// G146: fileUrlBytes for the URLs Go reads (nil bytes: Node's undefined,
// the part skipped; !ok: Node's).
func TestG146TurnFileBytes(t *testing.T) {
	data := t.TempDir()
	cache := filepath.Join(data, "gallery_cache")
	os.MkdirAll(filepath.Join(cache, "sub"), 0o755)
	os.WriteFile(filepath.Join(cache, "up-load.png"), []byte("gallery"), 0o644)
	other := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(other, []byte("file bytes"), 0o644)
	png, _ := hex.DecodeString("89504e470d0a1a0a")
	b64 := base64.StdEncoding.EncodeToString(png)

	type want struct {
		b  string
		ok bool
	}
	cases := map[string]want{
		"data:image/png;base64," + b64:        {string(png), true},
		"data:image/png;BASE64," + b64:        {string(png), true},
		"data:;base64,aGk":                    {"hi", true},
		"data:;base64,aGk=\n":                 {"hi", true},
		"data:x;base64,a":                     {"", false},
		"data:x;base64,!!!!":                  {"", false},
		"data:x;base64,aGl=":                  {"", false}, // non-zero pad bits: Buffer.from forgives
		"data:text/plain,hi%20there%E2%82%AC": {"hi there€", true},
		"data:text/plain,a%E0%A4%A":           {"", true}, // decodeURIComponent throws
		"data:text/plain,":                    {"", true},
		"data:no-comma":                       {"", true},
		"http://localhost:24001/api/gallery/cache/up%2Dload.png?x=1#y":             {"gallery", true},
		"http://localhost:24001/api/gallery/cache/up-load.png/api/gallery/cache/z": {"gallery", true},
		"http://localhost:24001/api/gallery/cache/missing.png":                     {"", false},
		"http://localhost:24001/api/gallery/cache/%E0.png":                         {"", true},
		"http://localhost:24001/api/gallery/cache/sub":                             {"", true}, // EISDIR
		"http://localhost:24001/api/gallery/cache/a%2Fb":                           {"", false},
		"http://localhost:24001/api/gallery/cache/..":                              {"", false},
		"http://localhost:24001/api/gallery/cache/?x":                              {"", false},
		"http://localhost:24001/api/attachments/x.png":                             {"", false},
		"https://example.invalid/x.png":                                            {"", false},
		"FILE:///x":                                                                {"", false},
	}
	if runtime.GOOS != "windows" {
		cases["file://"+other] = want{"file bytes", true}
		cases["file://"+other+".gone"] = want{"", true}
		cases["file://localhost"+other] = want{"", false}
		cases["file:///a%20b"] = want{"", false}
		cases["file:///a b"] = want{"", false}
		cases["file:///a/../b"] = want{"", false}
		cases["file:///a?q"] = want{"", false}
	}
	for u, w := range cases {
		b, ok := TurnFileBytes(data, u)
		if ok != w.ok || string(b) != w.b {
			t.Errorf("%q: %q %v, want %q %v", u, b, ok, w.b, w.ok)
		}
	}
	if _, ok := TurnFileBytes("", "http://localhost:24001/api/gallery/cache/up-load.png"); ok {
		t.Error("read the gallery without a data dir")
	}
}

// G146: saveAttachment's description and materializeAttachment's write.
func TestG146PrepareTurnFile(t *testing.T) {
	root := filepath.Join(t.TempDir(), "attachments")
	png, _ := hex.DecodeString("89504e470d0a1a0a0000000d4948445200000280000001e0080600000000000000")
	f, ok := PrepareTurnFile(root, png, "shot.png", "image/png")
	if !ok {
		t.Fatal("not prepared")
	}
	p := filepath.Join(root, hash16(png), "shot.png")
	if got := f.Desc.String(); got != descJSON("filename", "shot.png", "path", p, "mediaType", "image/png", "size", float64(len(png)), "width", float64(640), "height", float64(480)) {
		t.Fatal(got)
	}
	if _, err := os.Stat(p); err == nil {
		t.Fatal("written before Write")
	}
	if err := f.Write(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); !bytes.Equal(b, png) {
		t.Fatal(b)
	}
	// A file there with the same size is kept; another size is replaced.
	same := bytes.Repeat([]byte("s"), len(png))
	os.WriteFile(p, same, 0o644)
	f.Write()
	if b, _ := os.ReadFile(p); !bytes.Equal(b, same) {
		t.Fatal("rewrote a same-size file")
	}
	os.WriteFile(p, []byte("short"), 0o644)
	f.Write()
	if b, _ := os.ReadFile(p); !bytes.Equal(b, png) {
		t.Fatal("kept a different file")
	}

	// No type, no name: application/octet-stream, attachment.octetstr.
	g, ok := PrepareTurnFile(root, []byte("x"), "", "")
	if !ok || g.Desc.String() != descJSON("path", filepath.Join(root, hash16([]byte("x")), "attachment.octetstr"), "mediaType", "application/octet-stream", "size", float64(1)) {
		t.Fatal(g.Desc)
	}
	// An image image-size can't size: no width/height, still Go's.
	if g, ok := PrepareTurnFile(root, []byte("GIF89a"), "a.gif", "image/gif"); !ok || g.Desc.Has("width") {
		t.Fatal(ok, g)
	}
	// A WebP is sized by image-size alone: Node's. As a document, Go's.
	webp, _ := hex.DecodeString("524946461e00000057454250565038580a000000000000000f0000170000")
	if _, ok := PrepareTurnFile(root, webp, "a.webp", "image/webp"); ok {
		t.Fatal("sized a WebP")
	}
	if g, ok := PrepareTurnFile(root, webp, "a.webp", "application/octet-stream"); !ok || g.Desc.Has("width") {
		t.Fatal(ok, g)
	}
	// A name cut inside a surrogate pair: Node's.
	long := string(bytes.Repeat([]byte("x"), 179)) + "😀"
	if _, ok := PrepareTurnFile(root, []byte("x"), long, "text/plain"); ok {
		t.Fatal("cut a pair")
	}
}

// descJSON is the object of the key/value pairs, as JSON.
func descJSON(kv ...any) string {
	o := jsonx.NewObject()
	for i := 0; i < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o.String()
}

// Materialize is materializeAttachment: the content-addressed path, kept
// when a file of that size is there.
func TestMaterialize(t *testing.T) {
	root := t.TempDir()
	b := []byte("image bytes")
	p, ok, err := Materialize(root, b, "", "image/png")
	if err != nil || !ok || filepath.Dir(filepath.Dir(p)) != root || filepath.Base(filepath.Dir(p)) != hash16(b) {
		t.Fatalf("path %s ok=%t err=%v", p, ok, err)
	}
	if got, _ := os.ReadFile(p); !bytes.Equal(got, b) {
		t.Fatalf("bytes %q", got)
	}
	if q, _, err := Materialize(root, b, "", "image/png"); q != p || err != nil {
		t.Fatalf("again: %s %v", q, err)
	}
}
