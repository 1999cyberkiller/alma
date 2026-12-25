package turnprep

import (
	"encoding/json"
	"testing"

	"github.com/yetone/alma/server-go/internal/nodebridge"
)

func TestPresendCheckBytes(t *testing.T) {
	win := 200000.0
	rows := []any{parseObj(t, `{"id":"r1","uiId":"u1","role":"user","metadata":{}}`),
		parseObj(t, `{"id":"r2","uiId":"a1","role":"assistant","metadata":{"isCompacted":null,"usage":{"inputTokens":3}}}`)}
	q := &Request{ThreadID: "t1", Head: &Head{SystemPrompt: "abcdefgh"},
		Compact: &Compact{Settings: parseObj(t, `{"enabled":true,"threshold":0,"keepRecentMessages":6}`), Window: &win},
		Presend: &PresendInputs{Rows: rows, Model: "p1:m1", ArchiveRoot: "/h/.config/astra-app/compaction-archive", ArchiveEnabled: true, StoredWireRatio: 1.1}}
	node := `{"decide":{"threadId":"t1","rows":[{"id":"r1","uiId":"u1","role":"user","metadata":{}},{"id":"r2","uiId":"a1","role":"assistant","metadata":{"isCompacted":null,"usage":{"inputTokens":3}}}],` +
		`"systemPrompt":"abcdefgh","toolDefinitionTokens":10,"fixedOverheadTokens":12,"contextWindow":200000,"threshold":80,"configuredKeepRecentMessages":6,"wireRatio":1.1,"thrash":null},` +
		`"summary":{"providerId":"p1","modelId":"m1"},"archive":{"root":"/h/.config/astra-app/compaction-archive","enabled":true},"model":"p1:m1"}`
	p := &nodebridge.TurnPrepareResponse{PresendInGo: json.RawMessage(node)}
	if o := checkPresend(q, p); !o.Agrees {
		t.Fatalf("%+v", o)
	}
	if string(p.PresendInGo) != node {
		t.Fatalf("adopted bytes differ:\n%s\n%s", p.PresendInGo, node)
	}
	q.Head.SystemPrompt = "abcdefghi" // one more unit: the overhead moves with the prompt
	p.PresendInGo = json.RawMessage(node)
	if o := checkPresend(q, p); o.Agrees || o.Diff == "" {
		t.Fatalf("a different prompt agreed: %+v", o)
	}
}
