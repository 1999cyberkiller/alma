package app

import (
	"encoding/json"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// TestN1SendFileReDerives: `astra-app send file` adds metadata.endResources to a
// reply already drawn, its parts unchanged; the card shows (Discord: sukkk).
func TestN1SendFileReDerives(t *testing.T) {
	a := &App{}
	m := api.Message{ID: "a1", Message: api.UIMessage{ID: "a1", Role: "assistant", Parts: []api.Part{{Type: "text", Text: "Done.", State: "done"}}}}
	if d := a.msgDerive(&m, false); len(d.resources) != 0 {
		t.Fatalf("resources before delivery: %+v", d.resources)
	}
	m.Message.Metadata, _ = json.Marshal(map[string]any{"endResources": []map[string]any{{"type": "file", "path": `C:\Users\u\report.pdf`, "title": "report.pdf"}}})
	d := a.msgDerive(&m, false)
	if len(d.resources) != 1 || d.resources[0].path != `C:\Users\u\report.pdf` {
		t.Fatalf("delivered file not derived: %+v", d.resources)
	}
	m.Message.Metadata, _ = json.Marshal(map[string]any{"endResources": []map[string]any{
		{"type": "file", "path": `C:\Users\u\report.pdf`, "title": "report.pdf"},
		{"type": "file", "path": `C:\Users\u\data.csv`, "title": "data.csv"},
	}})
	if d := a.msgDerive(&m, false); len(d.resources) != 2 {
		t.Fatalf("second delivery not derived: %+v", d.resources)
	}
	// A delivery with no reply to join: a message of its own, no parts.
	e := api.Message{ID: "a2", Message: api.UIMessage{ID: "a2", Role: "assistant"}}
	e.Message.Metadata, _ = json.Marshal(map[string]any{"endResources": []map[string]any{{"type": "file", "path": "/tmp/x.txt"}}})
	if d := a.msgDerive(&e, false); len(d.resources) != 1 {
		t.Fatalf("standalone delivery not derived: %+v", d.resources)
	}
}
