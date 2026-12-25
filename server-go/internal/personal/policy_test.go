package personal

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func parse(t *testing.T, s string) any {
	t.Helper()
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestNormalizeSettings(t *testing.T) {
	if got := jsonx.MarshalString(NormalizeSettings(nil).JS()); got != `{"threadId":null,"reportResults":true,"proactive":true,"permissions":{"web":"allow","browser":"allow","files":"allow","send":"ask","spend":"ask"},"dailyBudgetUsd":5,"routing":{"email":true,"telegram":true,"notifications":false,"mutedApps":[],"ignoreFrom":[],"onlyFrom":[],"mutedChats":[],"autoHandle":true},"ackReaction":"👀"}` {
		t.Fatalf("defaults: %s", got)
	}
	s := NormalizeSettings(parse(t, `{"threadId":"t1","proactive":false,"permissions":{"send":"never","web":"bogus"},"dailyBudgetUsd":null,
		"routing":{"mutedApps":[" a ","a","",3,"b"],"ignoreFrom":[" 群A ","群a","",7],"onlyFrom":"Bob","mutedChats":[" com.tencent.xinWeChat:闲聊群 ","com.tencent.xinwechat:闲聊群","nocolon",":x","a:",5],"email":"yes"},"ackReaction":"  "}`))
	got := jsonx.MarshalString(s.JS())
	want := `{"threadId":"t1","reportResults":true,"proactive":false,"permissions":{"web":"allow","browser":"allow","files":"allow","send":"never","spend":"ask"},"dailyBudgetUsd":null,"routing":{"email":true,"telegram":true,"notifications":false,"mutedApps":["a","b"],"ignoreFrom":["群A"],"onlyFrom":[],"mutedChats":["com.tencent.xinwechat:闲聊群"],"autoHandle":true},"ackReaction":null}`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	for in, want := range map[string]string{`"🎉"`: `"🎉"`, `"x"`: `"👀"`, `" 🎉"`: `"🎉"`, `null`: `null`, `3`: `"👀"`} {
		s := NormalizeSettings(parse(t, `{"ackReaction":`+in+`,"dailyBudgetUsd":-1}`))
		if g := jsonx.MarshalString(s.JS().Val("ackReaction")); g != want {
			t.Errorf("ack %s: %s", in, g)
		}
		if *s.DailyBudgetUsd != 5 {
			t.Errorf("negative budget kept")
		}
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		tool, input, want string
	}{
		{"Bash", `{"command":"alma telegram send hi"}`, "send"},
		{"Bash", `{"command":"astra-app telegram send hi"}`, "send"},
		{"Bash", `{"command":"astra-app browser click 'Place order'"}`, "spend,browser"},
		{"Bash", `{"command":"alma browser click 'Place order'"}`, "spend,browser"},
		{"Bash", `{"command":"alma browser open x"}`, "browser"},
		{"Bash", `{"command":"ls"}`, ""},
		{"BrowserClick", `{"selector":"#checkout"}`, "spend,browser"},
		{"BrowserNavigate", `{"url":"checkout"}`, "browser"},
		{"Edit", `{}`, "files"},
		{"WebFetch", `{}`, "web"},
	}
	for _, c := range cases {
		if got := strings.Join(ClassifyToolCall(c.tool, parse(t, c.input)), ","); got != c.want {
			t.Errorf("%s %s: %q want %q", c.tool, c.input, got, c.want)
		}
	}
	mode, cat := Decide([]string{"browser", "send"}, DefaultSettings().Permissions)
	if mode != "ask" || cat != "send" {
		t.Fatal(mode, cat)
	}
}

func TestCodingCommandKind(t *testing.T) {
	cases := map[string]string{
		"git commit -m x":          "git",
		"git -C repo push":         "git",
		"git log":                  "",
		"git tag v1":               "git",
		"git tag -l":               "",
		"cd x && pnpm run build":   "build",
		"npm version patch":        "release",
		"xcodebuild -list":         "",
		"sudo xcodebuild test":     "build",
		"FOO=1 ./gradlew assemble": "build",
		"gh pr create":             "release",
		`astra-app herdr new "then git commit and push"`: "",
		"cat <<EOF\ngit push\nEOF\nls":                   "",
		"cat <<'X'\nbody\n X\ngo build ./...":            "build",
		"git checkout -b feat":                           "git",
		"echo $(git push)":                               "git",
	}
	for in, want := range cases {
		if got := CodingCommandKind(in); got != want {
			t.Errorf("%q: %q want %q", in, got, want)
		}
	}
	txt := CodingWorkBlockText("\n  git push origin main\nmore", "git")
	if !strings.HasPrefix(txt, "[Blocked: coding work goes to herdr] `git push origin main` is a git write.") || !strings.HasSuffix(txt, "`ALMA_USER_SAID_DIRECT=1`.") {
		t.Fatal(txt)
	}
}

func TestTextHelpers(t *testing.T) {
	if got := Clip("abcdef", 4); got != "abc…" {
		t.Fatal(got)
	}
	if got := Clip("ab  cdef", 4); got != "ab…" {
		t.Fatal(got)
	}
	if got := Clip("😀😀😀", 5); got != "😀😀…" { // UTF-16 units, as JS counts
		t.Fatal(got)
	}
	if got := EscapeMarkdown("# a*b_[c]"); got != `\# a\*b\_\[c\]` {
		t.Fatal(got)
	}
	if got := EscapeMarkdown("1. x"); got != `1\. x` {
		t.Fatal(got)
	}
	if got := SummarizeToolCall("Bash", parse(t, `{"command":"\n  ls   -la\nmore"}`)); got != "ls -la" {
		t.Fatal(got)
	}
	if got := DescribeToolCall("Bash", parse(t, `{"command":"ls","description":"List"}`)); got != "List: ls" {
		t.Fatal(got)
	}
	if got := DescribeToolCall("Edit", parse(t, `{"a":1}`)); got != `Edit {"a":1}` {
		t.Fatal(got)
	}
	if got := ConclusionOf("# Title\n\nThe  answer\nis 42.\n\nMore", 360); got != "The answer is 42." {
		t.Fatal(got)
	}
	if got := NormalizeSubject("Re: FWD[2]: 回复： Hello   World"); got != "hello world" {
		t.Fatal(got)
	}
	if got := InboundKey(InboundMessage{Source: "email", From: "A@B", Subject: "Re: Hi"}); got != "email:a@b:hi" {
		t.Fatal(got)
	}
	for in, want := range map[string]bool{"": true, "  (no output) ": true, "Done (无输出)。": true, "HEARTBEAT_OK": true, "all good HEARTBEAT_OK ": true, "Found 3 things": false, "(no output京)": true, "(no output dying)": true, "（无输出 ok）": true, "The linter is clean (no output from eslint)": false} {
		if IsQuietRunReply(in) != want {
			t.Errorf("quiet %q", in)
		}
	}
	if Round(0.123456) != 0.1235 || Round(1.00005) != 1.0001 {
		t.Fatal(Round(0.123456), Round(1.00005))
	}
}

func TestTriage(t *testing.T) {
	cands := []TriageCandidate{{ID: "t1", Title: "x"}}
	d, ok := ParseTriage("sure: {\"action\":\"existing_thread\",\"threadId\":\"nope\",\"interrupt\":true,\"title\":\" T \",\"summary\":\"s\"}", cands, true)
	if !ok || d.Action != "new_thread" || d.ThreadID != "" || !d.Interrupt || d.Title != "T" {
		t.Fatalf("%+v", d)
	}
	d, _ = ParseTriage(`{"action":"existing_thread","threadId":"t1"}`, cands, false)
	if d.Action != "notify" {
		t.Fatalf("%+v", d)
	}
	if _, ok := ParseTriage("no json", cands, true); ok {
		t.Fatal("parsed")
	}
	if d := FallbackTriage(InboundMessage{Source: "email", From: "noreply@x", Text: "hi"}); d.Action != "ignore" || d.Reason != "looks automated" {
		t.Fatalf("%+v", d)
	}
	if d := FallbackTriage(InboundMessage{Source: "email", From: "bob@x", Text: ""}); d.Action != "notify" || d.Summary != "New message" {
		t.Fatalf("%+v", d)
	}
}

// reportOf (electron/personal/personalAgent.test.ts).
func TestReportOf(t *testing.T) {
	text := "# 结论\n\n判断：可以做。\n\n目前卡住：缺少项目目录，还没派发。\n\n需要你提供项目目录。"
	if got := ReportOf(text, 1500); got != "判断：可以做。\n\n目前卡住：缺少项目目录，还没派发。\n\n需要你提供项目目录。" {
		t.Fatalf("%q", got)
	}
	if ReportOf("", 1500) != "" || ReportOf(" \r\n ", 1500) != "" {
		t.Fatal("empty")
	}
	u16 := func(s string) int { return len(utf16.Encode([]rune(s))) }
	var paras []string
	for n := 1; n <= 8; n++ {
		paras = append(paras, fmt.Sprintf("Paragraph %d ", n)+strings.TrimSpace(strings.Repeat("word ", 60))+".")
	}
	r := ReportOf(strings.Join(paras, "\n\n"), 1500)
	if u16(r) > 1500 || !strings.HasSuffix(r, "\n\n…") || !strings.HasPrefix(r, "Paragraph 1 ") || strings.Contains(r, "Paragraph 8") {
		t.Fatalf("%q", r)
	}
	s := ReportOf(strings.TrimSpace(strings.Repeat("This is a sentence. ", 100)), 500)
	if u16(s) > 500 || !strings.HasSuffix(s, "sentence. …") {
		t.Fatalf("%q", s)
	}
	if got := ReportOf(strings.Repeat("x", 2000), 100); u16(got) != 100 {
		t.Fatal(u16(got))
	}
	// CJK stops end a sentence with no space after them.
	if got := ReportOf(strings.Repeat("一句话。", 50), 100); got != strings.Repeat("一句话。", 24)+" …" {
		t.Fatalf("%q", got)
	}
	// Headings only: kept as they are.
	if got := ReportOf("# A\n\n---", 1500); got != "# A\n\n---" {
		t.Fatalf("%q", got)
	}
}
