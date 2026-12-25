package server

import (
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
)

// G142: a herdr task's files with herdr on Go. Stored paths that all exist
// are Go's answer; anything to save is Node's recordTurnAttachments.
func TestG142HerdrTurnAttachments(t *testing.T) {
	db := routetest.DB(t, crystalReadsSchema)
	dir := t.TempDir()
	png := filepath.Join(dir, "a1", "shot.png")
	txt := filepath.Join(dir, "b2", "notes.txt")
	for _, p := range []string{png, txt} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Node's side: what it was asked, and its answer.
	var mu sync.Mutex
	var asked []string
	answer := `{"attachments":[{"path":"/node/saved.png","mediaType":"image/png","size":1}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		asked = append(asked, r.URL.Path+" "+string(body))
		a := answer
		mu.Unlock()
		io.WriteString(w, a)
	}))
	defer srv.Close()
	s := &Server{db: db, Bridge: nodebridge.New(func() string { return strings.TrimPrefix(srv.URL, "http://") }, "s")}
	lastAsked := func() string {
		mu.Lock()
		defer mu.Unlock()
		if len(asked) == 0 {
			return ""
		}
		return asked[len(asked)-1]
	}
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(asked)
	}

	file := func(url string) string {
		return `{"type":"file","url":"` + url + `","mediaType":"image/png","filename":"shot.png"}`
	}
	// t-0 an older turn's file, t-1 the reply to it, t-2 this turn's two files
	// (an empty url is no file), t-3 a follow-up, t-4 the reply in progress.
	crThread(t, db, "t", true,
		`{"role":"user","parts":[`+file("data:image/png;base64,AA==")+`]}`,
		`{"role":"assistant","parts":[{"type":"text","text":"ok"}]}`,
		`{"role":"user","parts":[{"type":"text","text":"look"},`+file("http://localhost:24001/api/gallery/cache/u.png")+`,`+file("data:text/plain,hi")+`,{"type":"file","url":""},null,"x"]}`,
		`{"role":"user","parts":[{"type":"text","text":"and fix it"}]}`,
		`{"role":"assistant","parts":[]}`)
	a1 := `{"path":` + jsonx.MarshalString(png) + `,"mediaType":"image/png","size":1,"width":3,"height":4,"filename":"shot.png"}`
	a2 := `{"path":` + jsonx.MarshalString(txt) + `,"mediaType":"text/plain","size":1}`
	setMeta := func(id, attachments string) {
		t.Helper()
		mustExec(t, db, `UPDATE chat_messages SET metadata = ? WHERE id = ?`, `{"other":1,"attachments":`+attachments+`}`, id)
	}
	setMeta("t-0", `[{"path":"/old/turn.png","mediaType":"image/png","size":1}]`)
	setMeta("t-2", `[`+a1+`,`+a2+`,{"path":5,"mediaType":"x"},null]`)
	call := func(message *string) string {
		t.Helper()
		got, err := s.herdrTurnAttachments("t", message)
		if err != nil {
			t.Fatal(err)
		}
		return jsonx.MarshalString(got)
	}
	str := func(v string) *string { return &v }

	// This turn's files, as stored, for any message of it; Node not asked.
	for _, m := range []*string{str("t-4"), str("t-3"), str("t-2")} {
		if got := call(m); got != `[`+a1+`,`+a2+`]` {
			t.Fatal(*m, got)
		}
	}
	// No message (or one not on the path): the turn after the last reply, none.
	for _, m := range []*string{nil, str(""), str("nope")} {
		if got := call(m); got != `[]` {
			t.Fatal(got)
		}
	}
	// A message named by its suffix (an id "<prefix>--<message>").
	mustExec(t, db, `UPDATE chat_messages SET id = 'run--r4' WHERE id = 't-4'`)
	mustExec(t, db, `UPDATE chat_threads SET metadata = replace(metadata, '"t-4"', '"run--r4"') WHERE id = 't'`)
	if got := call(str("r4")); got != `[`+a1+`,`+a2+`]` {
		t.Fatal(got)
	}
	// From t-1 back to the start, and on to the end (slice(start)): t-0's
	// file is among them, gone from disk, so Node saves it.
	if got := call(str("t-1")); got != `[{"path":"/node/saved.png","mediaType":"image/png","size":1}]` ||
		lastAsked() != `/__alma_go/turn-attachments {"thread":"t","message":"t-1"}` {
		t.Fatal(got, lastAsked())
	}
	if count() != 1 {
		t.Fatal(count())
	}
	// No thread: nothing, and Node not asked.
	if got, err := s.herdrTurnAttachments("gone", nil); err != nil || jsonx.MarshalString(got) != `[]` {
		t.Fatal(got, err)
	}

	// Node's: a stored file gone, fewer stored than parts, a relative path,
	// parts Node iterates its own way.
	for _, c := range []struct{ name, set, sql string }{
		{"gone file", `[` + a1 + `,{"path":"` + filepath.Join(dir, "missing") + `","mediaType":"x","size":1}]`, ""},
		{"fewer", `[` + a1 + `]`, ""},
		{"relative", `[` + a1 + `,{"path":"rel/x.txt","mediaType":"x","size":1}]`, ""},
		{"string parts", `[` + a1 + `,` + a2 + `]`, `UPDATE chat_messages SET message = '{"role":"user","parts":"file"}' WHERE id = 't-3'`},
	} {
		setMeta("t-2", c.set)
		if c.sql != "" {
			mustExec(t, db, c.sql)
		}
		n := count()
		got := call(str("run--r4"))
		if got != `[{"path":"/node/saved.png","mediaType":"image/png","size":1}]` || count() != n+1 ||
			lastAsked() != `/__alma_go/turn-attachments {"thread":"t","message":"run--r4"}` {
			t.Fatal(c.name, got, lastAsked())
		}
	}
	// Node's failure is the answer's error.
	mu.Lock()
	answer = `{"error":"disk full"}`
	mu.Unlock()
	if _, err := s.herdrTurnAttachments("t", str("run--r4")); err == nil || err.Error() != "disk full" {
		t.Fatal(err)
	}
}

// Node's recordTurnAttachments and the bridge route, as ported.
func TestG142HerdrTurnAttachmentsNodeSource(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "services", "turnAttachments.ts"))
	if err != nil {
		t.Skip(err)
	}
	for _, want := range []string{
		"const at = messageId ? messages.findIndex(m => m.id === messageId || m.id.endsWith(`--${messageId}`)) : -1;",
		"for (let i = (at >= 0 ? at : messages.length) - 1; i >= 0; i--) {",
		"if (part?.type !== 'file' || typeof part.url !== 'string' || !part.url) continue;",
		"!!a && typeof a === 'object' && typeof (a as SavedAttachment).path === 'string' && typeof (a as SavedAttachment).mediaType === 'string'",
		"if (stored.length >= parts.length && stored.every(a => fs.existsSync(a.path))) {",
	} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("turnAttachments.ts lost %q", want)
		}
	}
	srv, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "server.ts"))
	if err != nil {
		t.Skip(err)
	}
	for _, want := range []string{
		"turnAttachments: (threadId, messageId) => this.recordTurnAttachments(threadId, messageId),",
		"registerTurnAttachmentsGoBridge(this.app, authorized, (threadId, messageId) => this.recordTurnAttachments(threadId, messageId));",
		"messages: () => databaseService.getActivePathMessages(threadId),",
	} {
		if !strings.Contains(string(srv), want) {
			t.Fatalf("server.ts lost %q", want)
		}
	}
}
