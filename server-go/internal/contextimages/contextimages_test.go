package contextimages

import (
	"reflect"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The fixture of electron/contextImages.test.ts.
const fixture = `[
 {"id":"u1","role":"user","parts":[
  {"type":"text","text":"look"},
  {"type":"file","mediaType":"image/png","url":"http://localhost:24001/api/gallery/cache/inline-aaaa.png"},
  {"type":"file","mediaType":"application/pdf","url":"http://localhost:24001/api/gallery/cache/doc.pdf"}]},
 {"id":"a1","role":"assistant","parts":[
  {"type":"tool-Screenshot","state":"output-available","output":{"success":true,"image_cache_file":"inline-bbbb.jpg","width":800,"height":600,"full_image_path":"/tmp/s.png"}},
  {"type":"tool-Read","state":"output-available","output":{"is_image":true,"content":"Image: a.png","image_base64":"iVBORw0KGgoAAAANSUhEUg","mime_type":"image/png"}},
  {"type":"tool-Bash","state":"output-available","output":{"stdout":"ok"}},
  {"type":"tool-Screenshot","state":"input-available","input":{}}]},
 {"id":"u2","role":"user","parts":[{"type":"file","mediaType":"image/jpeg","url":"data:image/jpeg;base64,/9j/AAAA"}]}
]`

func load(t *testing.T) []any {
	t.Helper()
	v, err := jsonx.Parse([]byte(fixture))
	if err != nil {
		t.Fatal(err)
	}
	return v.([]any)
}

func asMessages(msgs []any) []Message {
	var out []Message
	for _, v := range msgs {
		o := v.(*jsonx.Object)
		parts, _ := o.Val("parts").([]any)
		role, _ := o.Val("role").(string)
		out = append(out, Message{ID: o.Val("id"), Role: role, Parts: parts})
	}
	return out
}

func part(m any, i int) *jsonx.Object {
	return m.(*jsonx.Object).Val("parts").([]any)[i].(*jsonx.Object)
}

func TestG184List(t *testing.T) {
	msgs := load(t)
	images := List(asMessages(msgs))
	type row struct{ key, source, tool, url string }
	var got []row
	for _, i := range images {
		got = append(got, row{i.Key, i.Source, i.ToolName, i.URL})
	}
	// The hash keys are Node's: sha256 hex, 16 characters.
	want := []row{
		{"inline-aaaa.png", "attachment", "", "/api/gallery/cache/inline-aaaa.png"},
		{"inline-bbbb.jpg", "tool", "Screenshot", "/api/gallery/cache/inline-bbbb.jpg"},
		{"h:25dbf046ba2cd1b5", "tool", "Read", ""},
		{"h:a811ebbb490f7f19", "attachment", "", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("list = %+v", got)
	}
	if images[2].MediaType != "image/png" || images[0].MessageID != "u1" || images[1].Role != "assistant" {
		t.Fatalf("fields: %+v", images)
	}
	if s := string(jsonx.Marshal(images[0].Object(true))); s != `{"key":"inline-aaaa.png","messageId":"u1","role":"user","source":"attachment","url":"/api/gallery/cache/inline-aaaa.png","mediaType":"image/png","excluded":true}` {
		t.Fatalf("object = %s", s)
	}
}

func TestG184Without(t *testing.T) {
	msgs := load(t)
	images := List(asMessages(msgs))
	out := Without(msgs, map[string]bool{images[0].Key: true, images[1].Key: true, images[2].Key: true})
	if s := string(jsonx.Marshal(part(out[0], 1))); s != `{"type":"text","text":"`+RemovedNote+`"}` {
		t.Fatalf("attachment = %s", s)
	}
	if part(out[0], 2) != part(msgs[0], 2) {
		t.Fatal("the pdf part changed")
	}
	if o := part(out[1], 0).Val("output"); o != "Saved at: /tmp/s.png\n"+RemovedNote {
		t.Fatalf("screenshot output = %#v", o)
	}
	if o := part(out[1], 1).Val("output"); o != "Image: a.png\n"+RemovedNote {
		t.Fatalf("read output = %#v", o)
	}
	// The output stays where it was among the part's keys.
	if k := part(out[1], 0).Keys(); !reflect.DeepEqual(k, []string{"type", "state", "output"}) {
		t.Fatalf("keys = %v", k)
	}
	if part(out[1], 2) != part(msgs[1], 2) || out[2] != msgs[2] {
		t.Fatal("untouched parts or messages were copied")
	}
	// The input is never changed.
	if part(msgs[0], 1).Val("type") != "file" || part(msgs[1], 0).Val("output") == nil {
		t.Fatal("input mutated")
	}
	if _, ok := part(msgs[1], 0).Val("output").(*jsonx.Object); !ok {
		t.Fatal("input output mutated")
	}
	if n := len(List(asMessages(out))); n != 1 {
		t.Fatalf("left %d", n)
	}
	// Nothing excluded (or nothing that matches): the same slice.
	for _, ex := range []map[string]bool{nil, {"inline-zzzz.png": true}} {
		if got := Without(msgs, ex); &got[0] != &msgs[0] {
			t.Fatalf("copied for %v", ex)
		}
	}
}

func TestG184RemovedText(t *testing.T) {
	out := jsonx.NewObject()
	out.Set("content", "\ufeff  page \n")
	out.Set("title", "Docs")
	out.Set("url", "https://example.invalid/x")
	out.Set("image_base64", strings.Repeat("A", 16))
	if s := removedToolImageText(out); s != "page\nDocs (https://example.invalid/x)\n"+RemovedNote {
		t.Fatalf("text = %q", s)
	}
}

func TestG184Exclusions(t *testing.T) {
	meta, _ := jsonx.Parse([]byte(`{"contextImageExclusions":["a",3,"b"]}`))
	if got := Exclusions(meta); !reflect.DeepEqual(got, map[string]bool{"a": true, "b": true}) {
		t.Fatalf("exclusions = %v", got)
	}
	if got := Exclusions(jsonx.Raw(`{"contextImageExclusions":["c"]}`)); !got["c"] || len(got) != 1 {
		t.Fatalf("raw = %v", got)
	}
	if len(Exclusions(nil)) != 0 {
		t.Fatal("nil")
	}
	in, _ := jsonx.Parse([]byte(`["a","a","",7,"` + strings.Repeat("x", 300) + `","b"]`))
	if got, ok := Sanitize(in); !ok || !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("sanitize = %v %v", got, ok)
	}
	if _, ok := Sanitize("a"); ok {
		t.Fatal("a string is not a list")
	}
	var many []any
	for i := 0; i < MaxExclusions+5; i++ {
		many = append(many, strings.Repeat("k", 1+i%150)+string(rune('a'+i/150)))
	}
	if got, _ := Sanitize(many); len(got) != MaxExclusions {
		t.Fatalf("bounded to %d", len(got))
	}
}

func TestG184Latest(t *testing.T) {
	in := []Image{{Key: "a", MessageID: "1"}, {Key: "b", MessageID: "1"}, {Key: "a", MessageID: "2"}}
	got := Latest(in)
	if len(got) != 2 || got[0].Key != "b" || got[1].Key != "a" || got[1].MessageID != "2" {
		t.Fatalf("latest = %+v", got)
	}
}

func TestUsageBaselineAndDelta(t *testing.T) {
	meta, _ := jsonx.Parse([]byte(`{"contextImageExclusions":["k1",42,"k2","k1"],"contextImageExclusionsBaseline":{"messageId":"m2","excluded":["k1",99]}}`))
	if got := ExclusionsSlice(meta); !reflect.DeepEqual(got, []string{"k1", "k2"}) {
		t.Fatalf("ExclusionsSlice = %v", got)
	}
	id, ex, ok := UsageBaseline(meta)
	if !ok || id != "m2" || !reflect.DeepEqual(ex, map[string]bool{"k1": true}) {
		t.Fatalf("UsageBaseline = (%q, %v, %v)", id, ex, ok)
	}
	if _, _, ok := UsageBaseline(jsonx.Raw(`{"contextImageExclusionsBaseline":{"messageId":"","excluded":[]}}`)); ok {
		t.Fatal("empty messageId must not match baseline")
	}
	raw, _ := jsonx.Parse([]byte(`[
		{"id":"u","role":"user","parts":[
			{"type":"file","mediaType":"image/png","url":"http://127.0.0.1/api/gallery/cache/a.png"},
			{"type":"file","mediaType":"image/png","url":"http://127.0.0.1/api/gallery/cache/b.png"}
		]},
		{"id":"a","role":"assistant","parts":[
			{"type":"tool-Read","toolCallId":"c1","state":"output-available","output":{"image_cache_file":"c.png","content":"Image"}}
		]}
	]`))
	msgs := asMessages(raw.([]any))
	if got := Delta(msgs, nil, map[string]bool{"a.png": true, "b.png": true, "c.png": true}); got != -3 {
		t.Fatalf("exclude 3: got %d, want -3", got)
	}
	if got := Delta(msgs, map[string]bool{"a.png": true, "b.png": true}, map[string]bool{"a.png": true}); got != 1 {
		t.Fatalf("restore 1: got %d, want 1", got)
	}
	if got := Delta(msgs, map[string]bool{"a.png": true}, map[string]bool{"a.png": true}); got != 0 {
		t.Fatalf("unchanged: got %d, want 0", got)
	}
}
