package threadshttp

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// TestG453SendPhotoInject: `astra-app send photo` inside a Node-less Go turn
// splices the photo (and its caption) after the tool call into the message
// the turn streams; a Node turn, an odd tool call id and the rest of the
// deferrals name their rule.
func TestG453SendPhotoInject(t *testing.T) {
	db, reg, svc := setupB26(t)
	settled(t, db)
	node := &b29Node{resp: func(*jsonx.Object) *jsonx.Object { return statusBody(200, map[string]any{"ok": true}) }}
	svc.Node = node.call
	busy := map[string]bool{"t": true}
	svc.Busy = func(id string) bool { return busy[id] }
	gate := &b30Gate{}
	svc.BeginWrite = gate.begin
	svc.DataDir = t.TempDir()
	svc.PublicPort = 24001
	dir := t.TempDir()
	png := filepath.Join(dir, "Shot.PNG")
	data := []byte("\x89PNG g453")
	if err := os.WriteFile(png, data, 0o644); err != nil {
		t.Fatal(err)
	}
	why := func(body, want string) {
		t.Helper()
		_, err := routetest.Do(t, reg, "POST", "/api/threads/t/send-photo", body)
		if got := httpx.DeferWhy(err); got != want {
			t.Errorf("%s: why %q, want %q (%v)", body, got, want, err)
		}
	}
	photo := `"filePath":"` + esc(png) + `"`

	// no Go turn hooks: Node's inflight map may hold the message
	why(`{`+photo+`,"messageId":"m1"}`, "send-photo: live turn not Go's")
	storage, goTurn := "m1", false
	var thread, msg string
	var raw []byte
	take := true
	svc.NodeLessTurn = func(id string) (string, bool) { return storage, goTurn }
	svc.InjectParts = func(th, m string, r []byte) bool {
		thread, msg, raw = th, m, r
		return take
	}
	why(`{`+photo+`,"messageId":"m1"}`, "send-photo: live turn not Go's")
	goTurn = true
	why(`{`+photo+`,"messageId":"m1","toolCallId":7}`, "send-photo: tool call id not a string")
	why(`{"filePath":"rel.png","messageId":"m1"}`, "send-photo: path unresolved")
	why(`{"filePath":7}`, "send-photo: path not a string")
	why(`{`+photo+`,"caption":{}}`, "send-photo: caption not a string")
	if raw != nil {
		t.Fatal("a deferred request injected")
	}

	// Node's errors on the inject path
	if got := routetest.Obj(t, reg, "POST", "/api/threads/t/send-photo", `{"filePath":"`+esc(dir)+`/gone.png","messageId":"m1"}`, 404).Val("error"); got != "File not found: "+filepath.Join(dir, "gone.png") {
		t.Errorf("missing file: %v", got)
	}
	if got := routetest.Obj(t, reg, "POST", "/api/threads/t/send-photo", `{"filePath":"`+esc(dir)+`","messageId":"m1"}`, 404).Val("error"); got != "File not found: "+dir {
		t.Errorf("a dir: %v", got)
	}

	got := routetest.Obj(t, reg, "POST", "/api/threads/t/send-photo", `{`+photo+`,"caption":"  look  ","messageId":"m1","toolCallId":"call-1"}`, 200)
	if got.Val("ok") != true || got.Val("messageId") != "m1" || got.Val("injected") != true {
		t.Fatalf("answer %s", jsonx.MarshalString(got))
	}
	sum := sha256.Sum256(data)
	name := "inline-" + hex.EncodeToString(sum[:])[:16] + ".png"
	want := `[{"afterToolCallId":"call-1","part":{"type":"file","filename":"Shot.PNG","mediaType":"image/png","url":"http://localhost:24001/api/gallery/cache/` + name + `"}},{"afterToolCallId":"call-1","part":{"type":"text","text":"look"}}]`
	if thread != "t" || msg != "m1" || string(raw) != want {
		t.Fatalf("injected %s %s %s\nwant %s", thread, msg, raw, want)
	}
	if b, err := os.ReadFile(filepath.Join(svc.DataDir, "gallery_cache", name)); err != nil || string(b) != string(data) {
		t.Fatalf("cache file: %v", err)
	}
	// no tool call, blank caption: one part at the tail
	raw = nil
	routetest.Obj(t, reg, "POST", "/api/threads/t/send-photo", `{`+photo+`,"caption":"  ","messageId":"m1"}`, 200)
	if string(raw) != `[{"afterToolCallId":null,"part":{"type":"file","filename":"Shot.PNG","mediaType":"image/png","url":"http://localhost:24001/api/gallery/cache/`+name+`"}}]` {
		t.Fatalf("no anchor: %s", raw)
	}
	if node.count() != 0 {
		t.Fatal("Node called for an injection")
	}

	// another message id, or a turn that ended first: a message of its
	// own, which waits for the thread (the gate holds it busy here)
	gate.busy = true
	raw = nil
	why(`{`+photo+`,"messageId":"other"}`, "send-photo: thread busy")
	if raw != nil {
		t.Fatal("another message took it")
	}
	take = false
	why(`{`+photo+`,"messageId":"m1"}`, "send-photo: thread busy")
	gate.busy = false
	if got := routetest.Obj(t, reg, "POST", "/api/threads/t/send-photo", `{`+photo+`,"messageId":"m1"}`, 200).Val("injected"); got != nil {
		t.Fatalf("a standalone message answered injected=%v", got)
	}
}
