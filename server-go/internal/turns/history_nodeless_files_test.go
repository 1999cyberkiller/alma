package turns

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// A Node-less turn has no Node turn for history-node: a file Go does not
// process (a PDF, a file not in the gallery cache) makes the turn Node's
// before it starts, and a record Go cannot make no longer sends it to
// history-node's "unknown turn" (Discord: 光明, 0.4.2654).
func TestHistoryNodeLessFiles(t *testing.T) {
	gallery, att := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(gallery, "upload-pic"), g247PNG(t), 0o644); err != nil {
		t.Fatal(err)
	}
	g, _ := json.Marshal(gallery)
	a, _ := json.Marshal(att)
	const base = "http://localhost:24001/api/gallery/cache/"
	body := func(part string) json.RawMessage {
		return json.RawMessage(`{"messages":[{"id":"u","role":"user","parts":[{"type":"text","text":"look"},` + part + `]}],` +
			`"readTools":[],"visionInput":true,"galleryCacheDir":` + string(g) + `,"imageOffloadAt":100,"attachmentsDir":` + string(a) +
			`,"files":true,"recordAttachments":true}`)
	}
	pic := `{"type":"file","mediaType":"image/png","filename":"pic.png","url":"` + base + `upload-pic"}`
	if why := HistoryNodeWhy(body(pic)); why != "" {
		t.Errorf("a cached image: %q", why)
	}
	for name, part := range map[string]string{
		"pdf":     `{"type":"file","mediaType":"application/pdf","filename":"a.pdf","url":"` + base + `upload-pic"}`,
		"missing": `{"type":"file","mediaType":"image/png","filename":"b.png","url":"` + base + `upload-gone"}`,
	} {
		if why := HistoryNodeWhy(body(part)); why == "" {
			t.Errorf("%s: no reason", name)
		}
	}

	b := &fakeFilesBridge{fakeHistoryNodeBridge: fakeHistoryNodeBridge{out: json.RawMessage(`[]`)}, record: false}
	p := nodebridge.TurnPrepareResponse{TurnID: "t", ThreadID: "th", HistoryInGo: body(pic), NodeLess: true}
	if err := applyHistoryInGo(context.Background(), b, &p); err != nil {
		t.Fatal(err)
	}
	if b.calls != 0 || len(p.ModelMessages) == 0 {
		t.Fatalf("node-less: node calls=%d messages=%s", b.calls, p.ModelMessages)
	}
	b = &fakeFilesBridge{fakeHistoryNodeBridge: fakeHistoryNodeBridge{out: json.RawMessage(`[]`)}, record: false}
	p = nodebridge.TurnPrepareResponse{TurnID: "t", ThreadID: "th", HistoryInGo: body(pic)}
	if err := applyHistoryInGo(context.Background(), b, &p); err != nil {
		t.Fatal(err)
	}
	if b.calls != 1 {
		t.Fatalf("a Node turn: node calls=%d", b.calls)
	}
}
