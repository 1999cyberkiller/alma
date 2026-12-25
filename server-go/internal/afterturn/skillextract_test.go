package afterturn

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func parseMsgs(t *testing.T, src ...string) []*jsonx.Object {
	t.Helper()
	var out []*jsonx.Object
	for _, s := range src {
		v, err := jsonx.Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		out = append(out, o)
	}
	return out
}

func TestBuildConversationSummary(t *testing.T) {
	msgs := []string{`{"role":"user","parts":[{"type":"text","text":"first"}]}`}
	for i := 0; i < 8; i++ {
		msgs = append(msgs, `{"role":"assistant","parts":[{"type":"text","text":""},{"type":"tool-Bash"},{"type":"dynamic-tool","toolName":"mcp"},`+
			`{"type":"tool-invocation","toolInvocation":{"toolName":"Grep"}},{"type":"tool-invocation","toolInvocation":"x"},{"type":"step-start"},"tool-y",3,{"type":"text","text":"ok"}]}`)
	}
	msgs = append(msgs, `{"role":"user"}`)
	got, ok := buildConversationSummary(parseMsgs(t, msgs...))
	if !ok {
		t.Fatal("not ok")
	}
	recent := "**Tool:** Bash\n\n**Tool:** mcp\n\n**Tool:** Grep\n\n**Assistant:** ok"
	want := "## Earlier Context (2 messages, condensed)\n\nUser: first\n[Tool: Bash]\n[Tool: mcp]\n[Tool: Grep]\nAssistant: ok" +
		"\n\n---\n\n## Recent Conversation (8 messages)\n\n" + strings.Repeat(recent+"\n\n", 6) + recent
	if got != want {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}

	// Cuts count UTF-16 units; a cut through a pair is Node's.
	long := strings.Repeat("a", 2999) + "😀"
	if _, ok := buildConversationSummary(parseMsgs(t, `{"role":"user","parts":[{"type":"text","text":"`+long+`"}]}`)); ok {
		t.Fatal("split pair: want not ok")
	}
	got, ok = buildConversationSummary(parseMsgs(t, `{"role":"user","parts":[{"type":"text","text":"`+strings.Repeat("é", 3001)+`"}]}`))
	if !ok || got != "## Recent Conversation (1 messages)\n\n**User:** "+strings.Repeat("é", 3000)+"..." {
		t.Fatalf("cut: %q", got)
	}
	got, _ = buildConversationSummary(nil)
	if got != "" {
		t.Fatalf("empty: %q", got)
	}
	// Total cap.
	var many []string
	for i := 0; i < 8; i++ {
		many = append(many, `{"role":"user","parts":[{"type":"text","text":"`+strings.Repeat("b", 3000)+`"}]}`)
	}
	got, ok = buildConversationSummary(parseMsgs(t, many...))
	if !ok || len(got) != 18000+len("\n\n...(truncated)") || !strings.HasSuffix(got, "\n\n...(truncated)") {
		t.Fatalf("cap: %d", len(got))
	}
	// What Node would throw on or stringify is Node's.
	for _, bad := range []string{
		`{"role":"user","parts":[null]}`,
		`{"role":"user","parts":{"a":1}}`,
		`{"role":"user","parts":[{"type":"text","text":5}]}`,
		`{"role":"user","parts":[{"type":"dynamic-tool","toolName":5}]}`,
	} {
		if _, ok := buildConversationSummary(parseMsgs(t, bad)); ok {
			t.Errorf("%s: want not ok", bad)
		}
	}
}

func TestSkillExtractHelpers(t *testing.T) {
	for _, c := range []struct{ in, out string }{
		{"x {\"a\":1} y {\"b\":2} z", "{\"a\":1} y {\"b\":2}"},
		{"none", ""},
		{"} {", ""},
	} {
		got, ok := braceSpan(c.in)
		if got != c.out || ok != (c.out != "") {
			t.Errorf("braceSpan(%q) = %q, %v", c.in, got, ok)
		}
	}
	if got := jsReplaceFirst("a {x} b {x}", "{x}", "$$-$&-$`-$'-$1"); got != "a $-{x}-a - b {x}-$1 b {x}" {
		t.Errorf("jsReplaceFirst: %q", got)
	}
	dir := filepath.FromSlash("/h/.config/astra-app/skills")
	for _, c := range []struct{ name, want string }{
		{"pdf", dir + string(filepath.Separator) + "pdf"},
		{"pdf/", dir + string(filepath.Separator) + "pdf" + string(filepath.Separator)},
		{"", dir},
		{"../x", filepath.FromSlash("/h/.config/astra-app/x")},
	} {
		if got := nodeJoin(dir, c.name); got != c.want {
			t.Errorf("nodeJoin(%q) = %q, want %q", c.name, got, c.want)
		}
	}
	o := jsonx.NewObject()
	o.Set("a", nil)
	o.Set("b", true)
	if got := tmpl(o, "a") + "," + tmpl(o, "b") + "," + tmpl(o, "c"); got != "null,true,undefined" {
		t.Errorf("tmpl: %q", got)
	}
	if !SkillsInGo() {
		t.Error("SkillsInGo off without a kill switch")
	}
	t.Setenv("ALMA_NODE_GEN_SKILLS", "1")
	if SkillsInGo() {
		t.Error("ALMA_NODE_GEN_SKILLS=1 keeps it in Go")
	}
}

func TestSkillProgressJSON(t *testing.T) {
	data := jsonx.NewObject()
	data.Set("threadId", "t")
	data.Set("messageId", "m")
	data.Set("stage", "done")
	data.Set("message", "New skill created: x")
	ex := jsonx.NewObject()
	ex.Set("id", "i")
	ex.Set("name", "x")
	ex.Set("description", "d")
	ex.Set("path", "/p")
	ex.Set("action", "created")
	data.Set("extractedSkill", ex)
	b := jsonx.Marshal(data)
	want := `{"threadId":"t","messageId":"m","stage":"done","message":"New skill created: x","extractedSkill":{"id":"i","name":"x","description":"d","path":"/p","action":"created"}}`
	if string(b) != want {
		t.Fatalf("got %s", b)
	}
}
