package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// G175: a dispatch's task names the turn's saved files, read in Go.
func TestG175AttachTask(t *testing.T) {
	db := routetest.DB(t, crystalReadsSchema)
	png := filepath.Join(t.TempDir(), "a1", "shot.png")
	if err := os.MkdirAll(filepath.Dir(png), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(png, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Server{db: db}
	ctx := context.Background()

	file := `{"type":"file","url":"http://localhost:24001/api/gallery/cache/u.png","mediaType":"image/png","filename":"shot.png"}`
	crThread(t, db, "t", false,
		`{"role":"user","parts":[{"type":"text","text":"look"},`+file+`]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"ok"}]}`,
		`{"role":"user","parts":[{"type":"text","text":"nothing here"}]}`)
	mustExec(t, db, `UPDATE chat_messages SET metadata = ? WHERE id = 't-0'`,
		`{"attachments":[{"path":`+jsonx.MarshalString(png)+`,"mediaType":"image/png","size":1,"width":3,"height":4,"filename":"shot.png"}]}`)

	call := func(task, thread, msg string) string {
		t.Helper()
		got, ok := s.attachTaskGo(ctx, task, thread, msg)
		if !ok {
			t.Fatalf("%q %q %q: left to Node", task, thread, msg)
		}
		return got
	}
	if got := call("do it", "", "t-0"); got != "do it" {
		t.Fatal(got)
	}
	got := call("do it  ", "t", "t-0")
	if !strings.HasPrefix(got, "do it\n\n[Files the user sent with this request") || !strings.Contains(got, "- Image: "+png+" (") ||
		!strings.Contains(got, ", originally shot.png)") || !strings.HasSuffix(got, ")]") {
		t.Fatal(got)
	}
	if got := call("看看这张图", "t", "t-0"); !strings.Contains(got, "- 附图："+png+"（") || !strings.Contains(got, "，原名 shot.png）") {
		t.Fatal(got)
	}
	// A path the task gives already is not repeated.
	if got := call("open "+png, "t", "t-0"); got != "open "+png {
		t.Fatal(got)
	}
	// The latest turn carries no file; a thread that is gone, none either.
	for _, c := range [][2]string{{"t", ""}, {"t", "t-2"}, {"gone", ""}} {
		if got := call("do it", c[0], c[1]); got != "do it" {
			t.Fatal(c, got)
		}
	}
	// No database: Node's.
	if _, ok := (&Server{}).attachTaskGo(ctx, "do it", "t", ""); ok {
		t.Fatal("no db")
	}
}
