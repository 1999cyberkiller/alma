package turns

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A 1x1 PNG.
var riPNG, _ = base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")

func TestPrepareImageRow(t *testing.T) {
	r := &Runner{DataDir: t.TempDir(), PublicPort: 24001}
	b64 := base64.StdEncoding.EncodeToString(riPNG)
	const name = "inline-6b7fa434f92a8b80.png" // sha256(riPNG)[:16]
	in := `{"id":"m","role":"assistant","parts":[` +
		`{"type":"file","mediaType":"image/png","filename":"a.png","url":"data:image/png;base64,` + b64 + `"},` +
		`{"type":"tool-Read","toolCallId":"c","state":"output-available","input":{"file_path":"/x/shot.png"},"output":{"is_image":true,"image_base64":"` + b64 + `","mime_type":"image/png","content":"Image"}},` +
		`{"type":"text","text":"hi"}]}`
	row := r.prepareImageRow([]byte(in))
	if row == nil {
		t.Fatal("row left to Node")
	}
	want := `{"id":"m","role":"assistant","parts":[` +
		`{"type":"file","mediaType":"image/png","filename":"a.png","url":"http://localhost:24001/api/gallery/cache/` + name + `"},` +
		`{"type":"tool-Read","toolCallId":"c","state":"output-available","input":{"file_path":"/x/shot.png"},"output":{"is_image":true,"mime_type":"image/png","content":"Image","image_cache_file":"` + name + `"}},` +
		`{"type":"text","text":"hi"}]}`
	if string(row.stored) != want {
		t.Fatalf("stored\n%s\nwant\n%s", row.stored, want)
	}
	if b, err := os.ReadFile(filepath.Join(r.DataDir, "gallery_cache", name)); err != nil || !bytes.Equal(b, riPNG) {
		t.Fatalf("cache file: %v", err)
	}
	if len(row.items) != 2 || *row.items[0].filename != "a.png" || *row.items[1].filename != "shot.png" ||
		*row.items[1].url != "http://localhost/api/gallery/cache/"+name || row.items[1].mediaType != "image/png" {
		t.Fatalf("gallery items %+v", row.items)
	}
	m, err := row.metadata(row.items[1], priorGalleryRow{})
	if err != nil || m.width.Int64 != 1 || m.height.Int64 != 1 || m.aspect.Float64 != 1 || m.filePath.String != filepath.Join(r.DataDir, "gallery_cache", name) {
		t.Fatalf("metadata %+v %v", m, err)
	}

	for _, c := range []struct{ name, in string }{
		{"pdf data url", `{"role":"assistant","parts":[{"type":"file","mediaType":"application/pdf","url":"data:application/pdf;base64,AAAA"}]}`},
		{"webp tool image", `{"role":"assistant","parts":[{"type":"tool-Read","output":{"image_base64":"` + b64 + `","mime_type":"image/webp"}}]}`},
		{"lenient base64", `{"role":"assistant","parts":[{"type":"tool-Read","output":{"image_base64":"` + b64[:21] + `","mime_type":"image/png"}}]}`},
		{"lone surrogate", `{"role":"assistant","parts":[{"type":"text","text":"\ud800"},{"type":"tool-Read","output":{"image_base64":"` + b64 + `"}}]}`},
	} {
		if r.prepareImageRow([]byte(c.in)) != nil {
			t.Errorf("%s: written in Go, want Node", c.name)
		}
	}
	t.Setenv("ALMA_NODE_ROW_IMAGES", "1")
	if rowImagesInGo() {
		t.Fatal("kill switch ignored")
	}
}

// A Read of a Windows path (the image the user attached, saved under
// attachments\) is written in Go like any other: leaving it to Node put
// every later write of a Node-less turn, the finalize too, on a Node it
// does not have, so the stored row stopped at the thinking before the Read
// and the answer gave way to it within a second (email feedback, Windows,
// 2026-12-12).
func TestPrepareImageRowWindowsReadPath(t *testing.T) {
	r := &Runner{DataDir: t.TempDir(), PublicPort: 24001}
	b64 := base64.StdEncoding.EncodeToString(riPNG)
	fp := `C:\\Users\\u\\AppData\\Roaming\\astra-app\\attachments\\2026-12-12\\pic.png`
	in := `{"id":"m","role":"assistant","parts":[` +
		`{"type":"reasoning","text":"look","state":"done"},` +
		`{"type":"tool-Read","toolCallId":"c","state":"output-available","input":{"file_path":"` + fp + `"},"output":{"is_image":true,"image_base64":"` + b64 + `","mime_type":"image/png","content":"Image"}},` +
		`{"type":"text","text":"red"}]}`
	row := r.prepareImageRow([]byte(in))
	if row == nil {
		t.Fatal("row left to Node")
	}
	want := "pic.png"
	if runtime.GOOS != "windows" {
		want = `C:\Users\u\AppData\Roaming\astra-app\attachments\2026-12-12\pic.png` // path.posix.basename
	}
	if len(row.items) != 1 || *row.items[0].filename != want {
		t.Fatalf("gallery items %+v", row.items)
	}
	if !bytes.Contains(row.stored, []byte(`{"type":"text","text":"red"}`)) {
		t.Fatalf("stored %s", row.stored)
	}
}

// Node-less turns have no Node side: webp, pdf, text-like/docx inline parts,
// lenient base64, lone surrogates, non-base64 data URLs, and un-sizeable
// gallery files must all persist/degrade in Go rather than returning nil.
func TestPrepareImageRowNodeLess(t *testing.T) {
	r := &Runner{DataDir: t.TempDir(), PublicPort: 24001}
	b64 := base64.StdEncoding.EncodeToString(riPNG)
	// Lenient base64: embedded newline (JSON-escaped \n) and stripped '=' padding.
	lenient := strings.TrimRight(b64[:12]+`\n`+b64[12:], "=")
	in := `{"id":"m","role":"assistant","parts":[` +
		`{"type":"file","mediaType":"application/pdf","filename":"doc.pdf","url":"data:application/pdf;base64,AAAA"},` +
		`{"type":"file","mediaType":"text/plain","filename":"note.txt","url":"data:text/plain;base64,aGk="},` +
		`{"type":"file","mediaType":"image/svg+xml","filename":"v.svg","url":"data:image/svg+xml,<svg/>"},` +
		`{"type":"tool-Read","toolCallId":"c1","state":"output-available","input":{"file_path":"/x/a.webp"},"output":{"is_image":true,"image_base64":"` + lenient + `","mime_type":"image/webp"}},` +
		`{"type":"text","text":"ok \ud800 tail"}]}`
	row := r.prepareImageRowFor([]byte(in), true)
	if row == nil {
		t.Fatal("Node-less image row declined")
	}
	s := string(row.stored)
	if !strings.Contains(s, `/api/gallery/cache/inline-`) || !strings.Contains(s, `.pdf"`) {
		t.Errorf("pdf not cached: %s", s)
	}
	if !strings.Contains(s, `"url":"data:text/plain;base64,aGk="`) {
		t.Errorf("text/plain data URL must stay inline: %s", s)
	}
	if !strings.Contains(s, `"url":"data:image/svg+xml,<svg/>"`) {
		t.Errorf("non-base64 svg data URL must stay intact: %s", s)
	}
	if !strings.Contains(s, `"image_cache_file":"inline-`) || !strings.Contains(s, `.webp"`) {
		t.Errorf("webp lenient base64 tool image not externalized: %s", s)
	}
	if !strings.Contains(s, "tail") {
		t.Errorf("trailing text lost: %s", s)
	}
	// Un-sizeable bytes (e.g. corrupt/unsupported format) must degrade to null
	// dimensions instead of returning errGalleryToNode and rolling back the row.
	badFile := filepath.Join(row.cacheDir, "inline-deadbeef.webp")
	if err := os.WriteFile(badFile, []byte("not-a-valid-image"), 0o644); err != nil {
		t.Fatal(err)
	}
	badURL := "http://localhost:24001/api/gallery/cache/inline-deadbeef.webp"
	meta, err := row.metadata(galleryItem{mediaType: "image/webp", url: &badURL}, priorGalleryRow{})
	if err != nil {
		t.Fatalf("Node-less metadata failed on un-sizeable file: %v", err)
	}
	if !meta.filePath.Valid || meta.filePath.String != badFile || meta.width.Valid || meta.height.Valid {
		t.Fatalf("unexpected degraded metadata: %+v", meta)
	}
}
