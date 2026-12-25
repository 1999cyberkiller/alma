package app

import (
	"encoding/json"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func hbFuncName(f func([]hbNode) string) string {
	if f == nil {
		return "<nil>"
	}
	return runtime.FuncForPC(reflect.ValueOf(f).Pointer()).Name()
}

func hbReset() {
	hbQc.mu.Lock()
	defer hbQc.mu.Unlock()
	hbQc.front, hbQc.trav, hbQc.icon = nil, nil, nil
	hbQc.excluded, hbQc.needsAx, hbQc.axDenied, hbQc.opening, hbQc.pollActive = false, false, false, false, false
}

func TestHbParseFront(t *testing.T) {
	out := []byte("warning: noise\n" + `{"ok":true,"pid":42,"appName":" Safari ","bundleId":"com.apple.Safari","appPath":"/Applications/Safari.app","windowTitle":"","focusedValue":"","selectedText":"  hi there "}` + "\n")
	f := hbParseFront(out)
	if f == nil || f.Pid == nil || *f.Pid != 42 {
		t.Fatalf("front: %+v", f)
	}
	if hbDeref(f.AppName) != "Safari" || f.WindowTitle != nil {
		t.Errorf("trim/null: %q %v", hbDeref(f.AppName), f.WindowTitle)
	}
	if f.FocusedElement == nil || f.FocusedElement.Value != nil || hbDeref(f.FocusedElement.TextSelection) != "hi there" {
		t.Errorf("focused: %+v", f.FocusedElement)
	}
	if g := hbParseFront([]byte(`{"ok":true,"pid":1,"appName":"X","focusedValue":"","selectedText":""}`)); g.FocusedElement != nil {
		t.Error("focusedElement without value or selection")
	}
	if hbParseFront([]byte(`{"ok":false,"reason":"no_frontmost"}`)) != nil || hbParseFront([]byte("garbage")) != nil {
		t.Error("not-ok parsed")
	}
	// The JSON shape the server reads (FrontAppContext).
	b, _ := json.Marshal(f)
	for _, k := range []string{`"pid":42`, `"appName":"Safari"`, `"windowTitle":null`, `"url":null`, `"permissionDenied":false`, `"focusedElement":{"value":null,"textSelection":"hi there"}`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("json missing %s: %s", k, b)
		}
	}
}

func TestHbParseTraverse(t *testing.T) {
	tr := hbParseTraverse([]byte(`{"ok":true,"windowTitle":"Doc","text":"  hello\nworld  ","truncated":false}`), 7, 5000)
	if tr.Content != "hello\nworld" || tr.Source != "ax" || hbDeref(tr.WindowTitle) != "Doc" || tr.Pid != 7 {
		t.Errorf("flat: %+v", tr)
	}
	long := strings.Repeat("a", 30)
	tr = hbParseTraverse([]byte(`{"ok":true,"windowTitle":"","text":"`+long+`","truncated":false}`), 7, 10)
	if tr.Content != strings.Repeat("a", 10)+"\n…[truncated]" || !tr.Truncated {
		t.Errorf("head truncation: %q", tr.Content)
	}
	if tr = hbParseTraverse([]byte(`{"ok":false}`), 7, 10); tr.Source != "empty" || tr.Content != "" {
		t.Errorf("not ok: %+v", tr)
	}
	tree := `{"ok":true,"windowTitle":"zsh","nodes":[{"role":"AXStaticText","depth":1,"text":"$ ls"},{"role":"AXStaticText","depth":1,"text":"$ ls"},{"role":"AXButton","depth":1,"text":"Close"},{"role":"AXTextArea","depth":2,"text":"x"},{"role":"AXTextArea","depth":2,"text":"0123456789"}],"truncated":false}`
	tr = hbParseTree([]byte(tree), 9, 8, hbParseTerminal)
	if tr == nil || tr.Content != "23456789" || !tr.Truncated || tr.Source != "ax" {
		t.Errorf("tree tail truncation: %+v", tr)
	}
	if hbParseTree([]byte(`{"ok":false}`), 9, 8, hbParseTerminal) != nil {
		t.Error("failed tree should fall back to flat")
	}
}

func TestHbParsers(t *testing.T) {
	n := func(role, text string) hbNode { return hbNode{Role: role, Text: text} }
	if got := hbParseTerminal([]hbNode{n("AXStaticText", "a"), n("AXStaticText", "ab"), n("AXStaticText", "ab"), n("AXTextField", "cd"), n("AXGroup", "zz")}); got != "ab\ncd" {
		t.Errorf("terminal: %q", got)
	}
	web := []hbNode{n("AXStaticText", "New chat"), n("AXStaticText", "You said"), n("AXStaticText", "chatgpt.com"),
		n("AXStaticText", "What is a monad?"), n("AXStaticText", "What is a monad?"), n("AXButton", "Copy link"),
		n("AXStaticText", "short"), n("AXTextArea", "A monoid in the category of endofunctors."), n("AXStaticText", "Regenerate")}
	if got := hbParseWebChat(web); got != "What is a monad?\n\nA monoid in the category of endofunctors." {
		t.Errorf("webchat: %q", got)
	}
	chat := []hbNode{n("AXStaticText", "Delivered"), n("AXStaticText", "9:41 AM"), n("AXStaticText", "hey"), n("AXTextArea", "draft"), n("AXStaticText", "hey")}
	if got := hbParseChatApp(chat); got != "— 9:41 AM —\nhey" {
		t.Errorf("chat app: %q", got)
	}
}

func TestHbPickParser(t *testing.T) {
	is := func(f func([]hbNode) string, g func([]hbNode) string) bool {
		return (f == nil) == (g == nil) && (f == nil || hbFuncName(f) == hbFuncName(g))
	}
	cases := []struct {
		bundle, url string
		want        func([]hbNode) string
	}{
		{"com.mitchellh.ghostty", "", hbParseTerminal},
		{"com.openai.chat", "", hbParseWebChat},
		{"com.openai.codex", "", hbParseWebChat},
		{"com.tencent.xinWeChat", "", hbParseChatApp},
		{"com.bytedance.lark", "", hbParseChatApp},
		{"org.alacritty", "", hbParseTerminal},
		{"com.raycast.macos.terminal", "", nil},
		{"com.tinyspeck.slackmacgap", "", hbParseChatApp},
		{"com.google.Chrome", "https://chatgpt.com/c/1", hbParseWebChat},
		{"com.apple.Safari", "https://claude.ai/new", hbParseWebChat},
		{"com.google.Chrome", "https://claude.ai", nil}, // no trailing slash: origin's patterns need one
		{"com.google.Chrome", "https://example.com/", nil},
		{"com.example.App", "https://chatgpt.com/", nil},
		{"", "", nil},
	}
	for _, c := range cases {
		if got := hbPickParser(c.bundle, c.url); !is(got, c.want) {
			t.Errorf("%s %s: got %v", c.bundle, c.url, hbFuncName(got))
		}
	}
}

func TestHbBrowserURL(t *testing.T) {
	if hbBrowserURLScript("com.example") != "" || !strings.Contains(hbBrowserURLScript("com.brave.Browser"), `tell application id "com.brave.Browser"`) ||
		!strings.Contains(hbBrowserURLScript("com.apple.Safari"), "current tab") {
		t.Error("scripts")
	}
	// Inside a tell block `tab` is the browser's tab class: the script must
	// join URL and title with a real tab character (#475).
	tabWord := regexp.MustCompile(`&\s*tab\s*&`)
	for id := range hbBrowsers {
		s := hbBrowserURLScript(id)
		if tabWord.MatchString(s) || !strings.Contains(s, "(character id 9)") || !strings.Contains(s, `tell application id "`+id+`"`) {
			t.Errorf("%s script:\n%s", id, s)
		}
	}
	if hbBrowserURLScript("company.thebrowser.dia") == "" || hbBrowserURLScript("com.thebrowser.dia") != "" {
		t.Error("Dia's bundle id is company.thebrowser.dia")
	}
	if u := hbParseBrowserURL("https://a.com/x\tTitle\nmore"); hbDeref(u) != "https://a.com/x" {
		t.Errorf("url: %v", u)
	}
	if hbParseBrowserURL("file:///etc\tx") != nil || hbParseBrowserURL("") != nil {
		t.Error("non-http accepted")
	}
}

func TestHbIsOwnApp(t *testing.T) {
	s := func(v string) *string { return &v }
	pid := 99
	if hbIsOwnApp(nil, 1) {
		t.Error("null is not own")
	}
	for _, f := range []*hbFrontApp{{BundleID: s("me.cyberkiller1999.astra.desk")}, {AppName: s("ASTRA")}, {Pid: &pid}} {
		if !hbIsOwnApp(f, 99) {
			t.Errorf("own: %+v", f)
		}
	}
	if hbIsOwnApp(&hbFrontApp{AppName: s("Almanac"), BundleID: s("com.other")}, 1) {
		t.Error("loose match")
	}
}

func TestHbRender(t *testing.T) {
	s := func(v string) *string { return &v }
	f := &hbFrontApp{AppName: s(`A "B" & <C>`), BundleID: s("x.y"), WindowTitle: s("W"), URL: s("https://h/"),
		FocusedElement: &hbFocused{TextSelection: s("a<b>&" + strings.Repeat("z", 1600))}}
	tr := &hbTraversal{Content: "body", Source: "ax"}
	got := hbRender(f, tr)
	lines := strings.SplitN(got, "\n", 2)
	if lines[0] != `<front-app name="A &quot;B&quot; &amp; &lt;C&gt;" bundle-id="x.y" window="W" url="https://h/"/>` {
		t.Errorf("front-app: %s", lines[0])
	}
	if !strings.Contains(got, "<text-selection>a&lt;b&gt;&amp;"+strings.Repeat("z", 1495)+"…</text-selection>") {
		t.Errorf("selection: %.200s", got)
	}
	if !strings.HasSuffix(got, "\n<context>\nbody\n</context>") {
		t.Errorf("context: %s", got[len(got)-40:])
	}
	if hbRender(nil, nil) != "" || hbRender(&hbFrontApp{}, &hbTraversal{Source: "empty"}) != "" {
		t.Error("empty render")
	}
	// The server's AX ping: nothing rendered + denied.
	if !hbNeedsAx(&hbFrontApp{PermissionDenied: true}, nil) || hbNeedsAx(f, nil) || hbNeedsAx(nil, nil) {
		t.Error("needsAx")
	}
}

func TestHbChipText(t *testing.T) {
	s := func(v string) *string { return &v }
	if got := hbChipSubtitle(&hbFrontApp{URL: s("https://github.com:8443/a"), WindowTitle: s("W")}); got != "github.com:8443" {
		t.Errorf("host: %q", got)
	}
	if got := hbChipSubtitle(&hbFrontApp{WindowTitle: s(strings.Repeat("w", 61))}); got != strings.Repeat("w", 60)+"…" {
		t.Errorf("title: %q", got)
	}
	if got := hbChipSelection(&hbFrontApp{FocusedElement: &hbFocused{TextSelection: s(" " + strings.Repeat("s", 81))}}); got != "“"+strings.Repeat("s", 80)+"…”" {
		t.Errorf("selection: %q", got)
	}
}

func TestHbPayload(t *testing.T) {
	defer hbReset()
	saveAX, saveAuto := hbAXGranted, hbAutoModal
	defer func() { hbAXGranted, hbAutoModal = saveAX, saveAuto }()
	hbAutoModal = true
	granted := true
	hbAXGranted = func() bool { return granted }
	s := func(v string) *string { return &v }
	pid := 5

	a := New()
	main := map[string]any{}
	a.hbPayload("generate_response", main)
	if _, ok := main["hummingbirdContext"]; ok {
		t.Error("main window sends hummingbirdContext")
	}
	a.qw.quick = true

	hbReset()
	hbQc.front = &hbFrontApp{Pid: &pid, AppName: s("Notes")}
	hbQc.trav = &hbTraversal{Pid: 5, Content: "x", Source: "ax"}
	m := map[string]any{}
	a.hbPayload("steer_generation", m)
	if len(m) != 0 {
		t.Error("steer carries context")
	}
	a.hbPayload("generate_response", m)
	b, _ := json.Marshal(m["hummingbirdContext"])
	if !strings.Contains(string(b), `"frontApp":{"pid":5,"appName":"Notes"`) || !strings.Contains(string(b), `"traversal":{"pid":5`) {
		t.Errorf("context: %s", b)
	}
	if hbQc.needsAx {
		t.Error("modal with captured context")
	}

	hbToggleIncluded()
	m = map[string]any{}
	a.hbPayload("generate_response", m)
	if _, ok := m["hummingbirdContext"]; ok {
		t.Error("excluded context sent")
	}

	// Nothing captured and no AX trust: the modal opens.
	hbReset()
	granted = false
	hbQc.front = &hbFrontApp{PermissionDenied: true}
	hbQc.pollActive = true // no poller goroutine in a unit test
	a.hbPayload("generate_response", map[string]any{})
	if !hbQc.needsAx || !hbQc.axDenied {
		t.Errorf("modal: needs=%v denied=%v", hbQc.needsAx, hbQc.axDenied)
	}
	// The placeholder follows the included front app.
	hbReset()
	hbQc.front = &hbFrontApp{AppName: s("Xcode")}
	a.models = nil // QuickChat.tsx: no models wins over the front app
	if got := a.hbPlaceholder("Type a message..."); got != "No models available. Please configure providers first." {
		t.Errorf("placeholder without models: %q", got)
	}
}
