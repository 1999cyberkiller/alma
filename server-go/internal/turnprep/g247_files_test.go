package turnprep

import (
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

func g247File(url, mediaType string) *jsonx.Object {
	p := historyPart("file")
	p.Set("url", url)
	p.Set("mediaType", mediaType)
	return p
}

// TestG247ComposeFiles: gallery-cache file parts go to Go's runner with
// files and recordAttachments, as turnHistoryForGo hands them over, only
// for a seeing model, with G247's flag on and no remote workspace.
func TestG247ComposeFiles(t *testing.T) {
	env := map[string]string{"ALMA_GO_BRIDGE_SECRET": "s", "ALMA_GO_TURN_HISTORY_IN_RUNNER": "1",
		"ALMA_GO_TURN_PROVIDER_OPTIONS_IN_RUNNER": "1", "ALMA_GO_TURN_CONTEXTS": "1", "ALMA_GO_TURN_PROMPT_CACHE": "1",
		"ALMA_GO_TURN_HISTORY_IMAGES": "1", "ALMA_GO_TURN_HISTORY_FILES": "1"}
	user := historyMsg(historyPart("text"), g247File("http://localhost:24001/api/gallery/cache/upload-1", "image/jpeg"))
	user.Set("role", "user")
	asst := historyMsg(g247File("http://localhost:24001/api/gallery/cache/inline-2", "image/png"))
	at := 16
	q := &Request{Native: &NativeInputs{Getenv: func(k string) string { return env[k] }}, Tail: &nodebridge.TurnSystemTail{},
		Messages: []any{asst, user}, Tools: []string{"Read"}, GalleryDir: "/d/gallery_cache", ImageOffloadAt: &at, AttachmentsDir: "/d/attachments"}
	vision := true
	var host *string
	run := func() *Composed {
		c := newComposed("tools", "providerOptionsInGo", "turnContexts", "promptCacheInGo", "turnVisionInput")
		c.P.PromptCacheInGo, c.P.TurnVisionInput, c.P.WorkspaceHostID = true, &vision, host
		composeHistory(q, c)
		return c
	}
	wire := func(record bool) string {
		w := jsonx.NewObject()
		w.Set("messages", q.Messages)
		w.Set("readTools", []any{})
		w.Set("visionInput", true)
		w.Set("galleryCacheDir", "/d/gallery_cache")
		w.Set("imageOffloadAt", 16.0)
		w.Set("attachmentsDir", "/d/attachments")
		w.Set("files", true)
		w.Set("recordAttachments", record)
		return string(jsonx.Marshal(w))
	}
	if c := run(); !c.Owned["historyInGo"] || string(c.P.HistoryInGo) != wire(true) {
		t.Fatalf("files wire: %q\n got %s\nwant %s", c.Not["historyInGo"], c.P.HistoryInGo, wire(true))
	}
	if c := run(); !c.historyFiles {
		t.Fatal("historyFiles not set")
	}
	// The user's files are an earlier turn's: nothing to record.
	q.Messages = []any{user, asst}
	if c := run(); string(c.P.HistoryInGo) != wire(false) {
		t.Fatalf("no record: %s", c.P.HistoryInGo)
	}
	notComposed := func(name string) {
		t.Helper()
		if c := run(); c.Owned["historyInGo"] || c.Not["historyInGo"] == "" {
			t.Fatalf("%s: composed %s", name, c.P.HistoryInGo)
		}
	}
	h := "host-1"
	host = &h
	notComposed("a remote workspace")
	host = nil
	vision = false
	notComposed("no vision")
	vision = true
	env["ALMA_GO_TURN_HISTORY_FILES"] = ""
	notComposed("G247 off")
	env["ALMA_GO_TURN_HISTORY_FILES"] = "1"
	for _, bad := range []*jsonx.Object{
		g247File("http://localhost:24001/api/gallery/cache/x", "application/pdf"),
		g247File("http://localhost:24001/api/gallery/cache/x", ""),
		g247File("data:image/png;base64,aGk=", "image/png"),
		g247File("http://example.invalid/api/gallery/cache/x", "image/png"),
		g247File("http://localhost:24001/api/gallery/cache/..", "image/png"),
		historyPart("reasoning-file"),
	} {
		q.Messages = []any{historyMsg(bad)}
		notComposed("a part Go does not process")
	}
	ref := g247File("http://localhost:24001/api/gallery/cache/x", "image/png")
	ref.Set("providerReference", "r")
	q.Messages = []any{historyMsg(ref)}
	notComposed("a provider reference")
}
