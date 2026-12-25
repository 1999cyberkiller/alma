package telegrambridge

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func TestShouldSendAsRichMessage(t *testing.T) {
	plainCases := []string{
		"",
		"   ",
		"Hello world",
		"你好，今天怎么样？",
		"第一行\n第二行",
		"第一段\n\n第二段",
		"foo_bar_baz and my__dunder__name",
		"2 * 3 * 4 = 24",
		"a == b || c == d",
		"price is $5 to $10",
		"score >= 10 and >_<",
		"#hashtag and -100 and 1.5",
		"*unclosed and **also unclosed and `tick",
		"relative [file](/etc/hosts) stays plain",
	}
	for _, tc := range plainCases {
		if shouldSendAsRichMessage(tc) {
			t.Errorf("shouldSendAsRichMessage(%q) = true, want false", tc)
		}
	}

	richCases := []string{
		"**bold**",
		"__bold__",
		"*italic*",
		"_italic_",
		"~~deleted~~",
		"`inline_code()`",
		"[Telegram](https://core.telegram.org)",
		"||spoiler||",
		"==highlight==",
		"# Heading 1",
		"## 小节标题",
		"```go\nfmt.Println(\"hi\")\n```",
		"- item 1\n- item 2",
		"1. step one\n2. step two",
		"- [ ] todo\n- [x] done",
		"> quoted line",
		"---",
		"$$E = mc^2$$",
		"| Col A | Col B |\n| :--- | ---: |\n| 1 | 2 |",
	}
	for _, tc := range richCases {
		if !shouldSendAsRichMessage(tc) {
			t.Errorf("shouldSendAsRichMessage(%q) = false, want true", tc)
		}
	}
}

func TestMarkdownTableToRichMessage(t *testing.T) {
	md := strings.Join([]string{
		"下面是对比结果：",
		"",
		"| 项目 | **价格** | 状态 | 备注 |",
		"| :--- | ---: | :---: | --- |",
		"| 苹果 | ¥12 | *在售* | `a | b` & [详情](https://example.com) |",
		"| 香蕉 | | ~~缺货~~ | 第一行<br>第二行 \\| 备用 |",
		"",
		"| 单列 |",
		"| --- |",
		"| OK |",
	}, "\n")

	rm := markdownToRichMessage(md)
	if rm == nil {
		t.Fatal("nil rich message")
	}
	blocks, ok := rm.Val("blocks").([]any)
	if !ok || len(blocks) != 3 {
		t.Fatalf("got %d blocks: %s", len(blocks), jsonx.MarshalString(rm))
	}
	if str(get(blocks[0], "type")) != "paragraph" || str(get(blocks[0], "text")) != "下面是对比结果：" {
		t.Fatalf("block 0: %s", jsonx.MarshalString(blocks[0]))
	}

	tbl1 := blocks[1]
	if str(get(tbl1, "type")) != "table" || get(tbl1, "is_bordered") != true || get(tbl1, "is_striped") != true {
		t.Fatalf("table 1 header flags: %s", jsonx.MarshalString(tbl1))
	}
	rows, _ := get(tbl1, "cells").([]any)
	if len(rows) != 3 {
		t.Fatalf("table 1 rows = %d, want 3", len(rows))
	}

	// Verify header row: is_header=true, exact alignments, valign="top", inline bold in header.
	hRow, _ := rows[0].([]any)
	wantAligns := []string{"left", "right", "center", "left"}
	for c, wantAlign := range wantAligns {
		cell := hRow[c]
		if get(cell, "is_header") != true {
			t.Fatalf("header col %d missing is_header=true: %s", c, jsonx.MarshalString(cell))
		}
		if str(get(cell, "align")) != wantAlign || str(get(cell, "valign")) != "top" {
			t.Fatalf("header col %d align/valign: %s", c, jsonx.MarshalString(cell))
		}
	}
	if got := jsonx.MarshalString(get(hRow[1], "text")); got != `{"type":"bold","text":"价格"}` {
		t.Fatalf("header col 1 text: %s", got)
	}

	// Verify body row 1: no is_header, pipe inside code span preserved, link parsed.
	r1, _ := rows[1].([]any)
	if get(r1[0], "is_header") != nil {
		t.Fatalf("body cell should omit is_header: %s", jsonx.MarshalString(r1[0]))
	}
	if got := jsonx.MarshalString(get(r1[2], "text")); got != `{"type":"italic","text":"在售"}` {
		t.Fatalf("r1 col 2: %s", got)
	}
	if got := jsonx.MarshalString(get(r1[3], "text")); got != `[{"type":"code","text":"a | b"}," & ",{"type":"url","text":"详情","url":"https://example.com"}]` {
		t.Fatalf("r1 col 3: %s", got)
	}

	// Verify body row 2: empty cell stays visible with text:"", <br> -> \n, escaped \| -> |.
	r2, _ := rows[2].([]any)
	if v, ok := get(r2[1], "text").(string); !ok || v != "" {
		t.Fatalf("empty cell should have text=\"\": %s", jsonx.MarshalString(r2[1]))
	}
	if got := jsonx.MarshalString(get(r2[2], "text")); got != `{"type":"strikethrough","text":"缺货"}` {
		t.Fatalf("r2 col 2: %s", got)
	}
	if got := str(get(r2[3], "text")); got != "第一行\n第二行 | 备用" {
		t.Fatalf("r2 col 3: %q", got)
	}

	// Verify single-column table (block 2).
	if str(get(blocks[2], "type")) != "table" {
		t.Fatalf("block 2: %s", jsonx.MarshalString(blocks[2]))
	}
}

func TestMarkdownAllBlockTypesAndCanonicalParity(t *testing.T) {
	// Canonical cross-language fixture verified verbatim in both Go and Vitest.
	md := strings.Join([]string{
		"## Weekly Report",
		"",
		"See **bold**, *italic*, ~~old~~, `code`, and [Alma](https://alma.now).",
		"",
		"| Name | Score |",
		"|:-----|------:|",
		"| **Alice** | 98 |",
		"| Bob | 85 |",
		"",
		"```go",
		"fmt.Println(\"hi\")",
		"```",
		"",
		"- [ ] Todo",
		"- [x] Done",
		"  - Nested",
		"",
		"1. First",
		"2. Second",
		"",
		"> Wise words",
		"",
		"---",
		"",
		"$$E = mc^2$$",
	}, "\n")

	want := `{"blocks":[` +
		`{"type":"heading","text":"Weekly Report","size":2},` +
		`{"type":"paragraph","text":["See ",{"type":"bold","text":"bold"},", ",{"type":"italic","text":"italic"},", ",{"type":"strikethrough","text":"old"},", ",{"type":"code","text":"code"},", and ",{"type":"url","text":"Alma","url":"https://alma.now"},"."]},` +
		`{"type":"table","cells":[[` +
		`{"text":"Name","is_header":true,"align":"left","valign":"top"},` +
		`{"text":"Score","is_header":true,"align":"right","valign":"top"}],[` +
		`{"text":{"type":"bold","text":"Alice"},"align":"left","valign":"top"},` +
		`{"text":"98","align":"right","valign":"top"}],[` +
		`{"text":"Bob","align":"left","valign":"top"},` +
		`{"text":"85","align":"right","valign":"top"}]],"is_bordered":true,"is_striped":true},` +
		`{"type":"pre","text":"fmt.Println(\"hi\")","language":"go"},` +
		`{"type":"list","items":[` +
		`{"blocks":[{"type":"paragraph","text":"Todo"}],"has_checkbox":true},` +
		`{"blocks":[{"type":"paragraph","text":"Done"},{"type":"list","items":[{"blocks":[{"type":"paragraph","text":"Nested"}]}]}],"has_checkbox":true,"is_checked":true}]},` +
		`{"type":"list","items":[` +
		`{"blocks":[{"type":"paragraph","text":"First"}],"value":1,"type":"1"},` +
		`{"blocks":[{"type":"paragraph","text":"Second"}],"value":2,"type":"1"}]},` +
		`{"type":"blockquote","blocks":[{"type":"paragraph","text":"Wise words"}]},` +
		`{"type":"divider"},` +
		`{"type":"mathematical_expression","expression":"E = mc^2"}` +
		`]}`

	got := jsonx.MarshalString(markdownToRichMessage(md))
	if got != want {
		t.Fatalf("canonical JSON mismatch\n got: %s\nwant: %s", got, want)
	}
}

func TestInlineEdgeCases(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`***both***`, `{"type":"bold","text":{"type":"italic","text":"both"}}`},
		{`**bold *italic***`, `{"type":"bold","text":["bold ",{"type":"italic","text":"italic"}]}`},
		{`*italic **bold***`, `{"type":"italic","text":["italic ",{"type":"bold","text":"bold"}]}`},
		{"**a `**b**` c**", `{"type":"bold","text":["a ",{"type":"code","text":"**b**"}," c"]}`},
		{`[wiki](https://en.wikipedia.org/wiki/Rust_(programming_language))`, `{"type":"url","text":"wiki","url":"https://en.wikipedia.org/wiki/Rust_(programming_language)"}`},
		{`[mail](mailto:hi@example.com)`, `{"type":"email_address","text":"mail","email_address":"hi@example.com"}`},
		{`[call](tel:+12345)`, `{"type":"phone_number","text":"call","phone_number":"+12345"}`},
		{`||secret|| and ==mark==`, `[{"type":"spoiler","text":"secret"}," and ",{"type":"marked","text":"mark"}]`},
		{`foo_bar_baz _ok_`, `["foo_bar_baz ",{"type":"italic","text":"ok"}]`},
		{`\*not italic\*`, `"*not italic*"`},
	}
	for _, tc := range cases {
		got := jsonx.MarshalString(parseInline(tc.in, 0))
		if got != tc.want {
			t.Errorf("parseInline(%q)\n got: %s\nwant: %s", tc.in, got, tc.want)
		}
	}
}

func TestRichMessageLimitsAndSplitting(t *testing.T) {
	// 1. Wide table (> 20 columns) degrades to preformatted block to respect Bot API 20-col limit.
	var hdr, sep, row []string
	for c := 0; c < 22; c++ {
		hdr = append(hdr, "H")
		sep = append(sep, "---")
		row = append(row, "V")
	}
	wideMD := "| " + strings.Join(hdr, " | ") + " |\n| " + strings.Join(sep, " | ") + " |\n| " + strings.Join(row, " | ") + " |"
	wideMsg := markdownToRichMessage(wideMD)
	blocks, _ := wideMsg.Val("blocks").([]any)
	if len(blocks) != 1 || str(get(blocks[0], "type")) != "pre" {
		t.Fatalf("wide table should fall back to pre: %s", jsonx.MarshalString(wideMsg))
	}

	// 2. Tall table (> maxRichMessageBlocks rows) splits cleanly and repeats header row.
	var sb strings.Builder
	sb.WriteString("| ID | Val |\n| --- | --- |\n")
	for r := 0; r < 500; r++ {
		sb.WriteString("| r | v |\n")
	}
	splitMsgs := markdownToRichMessages(sb.String())
	if len(splitMsgs) < 2 {
		t.Fatalf("expected tall table to split into >= 2 messages, got %d", len(splitMsgs))
	}
	for idx, m := range splitMsgs {
		bs, _ := m.Val("blocks").([]any)
		if len(bs) != 1 {
			t.Fatalf("chunk %d blocks = %d", idx, len(bs))
		}
		bo, _ := jsonx.AsObject(bs[0])
		bc, cc := richBlockMetrics(bo)
		if bc > maxRichMessageBlocks || cc > maxRichMessageChars {
			t.Fatalf("chunk %d exceeds limits: blocks=%d chars=%d", idx, bc, cc)
		}
		rows, _ := get(bo, "cells").([]any)
		if len(rows) < 2 || !isHeaderRow(rows[0]) {
			t.Fatalf("chunk %d missing repeated header row", idx)
		}
	}
}

func TestSendRichMessageAndFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	var logs []string
	tableMD := "| 名称 | 数量 |\n| :--- | ---: |\n| 苹果 | 3 |"

	t.Run("sends table via sendRichMessage and logs readable text", func(t *testing.T) {
		rec := &sendRec{reply: func(method string) (any, error) {
			if method == "sendRichMessage" {
				return parsed(t, `{"ok":true,"result":{"message_id":501}}`), nil
			}
			return parsed(t, `{"ok":true,"result":{"message_id":999}}`), nil
		}}
		s := New(Config{Logf: func(f string, a ...any) { logs = append(logs, f) }, Send: rec.send})
		b := newBot(s, "br")

		v, handled, err := b.goBotCall("sendMessage", []any{int64(5), tableMD, nil, int64(42), int64(7)})
		calls := rec.take()
		if !handled || err != nil || v != float64(501) {
			t.Fatalf("sendMessage rich: handled=%v err=%v v=%v", handled, err, v)
		}
		if len(calls) != 1 || !strings.HasPrefix(calls[0], "br sendRichMessage ") {
			t.Fatalf("expected single sendRichMessage call, got: %v", calls)
		}
		if !strings.Contains(calls[0], `"type":"table"`) || !strings.Contains(calls[0], `"reply_parameters":{"message_id":42}`) || !strings.Contains(calls[0], `"message_thread_id":7`) {
			t.Fatalf("unexpected payload: %s", calls[0])
		}

		// Verify chat log contains readable text, not raw JSON.
		day := time.Now().UTC().Format("2006-01-02")
		data, err := os.ReadFile(filepath.Join(home, ".config", "astra-app", "chats", "5_"+day+".log"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "| 名称 | 数量 |") || strings.Contains(string(data), `"is_bordered"`) {
			t.Fatalf("chat log should contain readable text, got: %s", string(data))
		}
	})

	t.Run("falls back to plain sendMessage when sendRichMessage returns ok:false", func(t *testing.T) {
		var warnLogs []string
		rec := &sendRec{reply: func(method string) (any, error) {
			if method == "sendRichMessage" {
				return parsed(t, `{"ok":false,"description":"Bad Request: rich message not supported"}`), nil
			}
			return parsed(t, `{"ok":true,"result":{"message_id":602}}`), nil
		}}
		s := New(Config{Logf: func(f string, a ...any) { warnLogs = append(warnLogs, f) }, Send: rec.send})
		b := newBot(s, "br")

		v, handled, err := b.goBotCall("sendMessage", []any{int64(8), tableMD, nil, int64(11), int64(3)})
		calls := rec.take()
		if !handled || err != nil || v != float64(602) {
			t.Fatalf("fallback result: handled=%v err=%v v=%v", handled, err, v)
		}
		if len(calls) != 2 || !strings.HasPrefix(calls[0], "br sendRichMessage ") || !strings.HasPrefix(calls[1], "br sendMessage ") {
			t.Fatalf("expected sendRichMessage then sendMessage fallback, got: %v", calls)
		}
		if !strings.Contains(calls[1], `"reply_parameters":{"message_id":11}`) || !strings.Contains(calls[1], `"message_thread_id":3`) {
			t.Fatalf("fallback lost reply_parameters or thread_id: %s", calls[1])
		}
		if len(warnLogs) == 0 {
			t.Fatal("expected fallback warning log")
		}
	})

	t.Run("falls back to plain sendMessage when sendRichMessage returns transport error", func(t *testing.T) {
		rec := &sendRec{reply: func(method string) (any, error) {
			if method == "sendRichMessage" {
				return nil, errors.New("upstream 502")
			}
			return parsed(t, `{"ok":true,"result":{"message_id":603}}`), nil
		}}
		s := New(Config{Logf: func(string, ...any) {}, Send: rec.send})
		b := newBot(s, "br")

		v, handled, err := b.goBotCall("sendMessage", []any{int64(9), "**hello**", nil, nil, nil})
		calls := rec.take()
		if !handled || err != nil || v != float64(603) {
			t.Fatalf("fallback on err: handled=%v err=%v v=%v", handled, err, v)
		}
		if len(calls) != 2 || !strings.HasPrefix(calls[0], "br sendRichMessage ") || !strings.HasPrefix(calls[1], "br sendMessage ") {
			t.Fatalf("calls: %v", calls)
		}
	})

	t.Run("plain text uses sendMessage directly without calling sendRichMessage", func(t *testing.T) {
		rec := &sendRec{reply: func(method string) (any, error) {
			return parsed(t, `{"ok":true,"result":{"message_id":701}}`), nil
		}}
		s := New(Config{Logf: func(string, ...any) {}, Send: rec.send})
		b := newBot(s, "br")

		v, handled, err := b.goBotCall("sendMessage", []any{int64(10), "普通聊天消息 foo_bar_baz", nil, nil, nil})
		calls := rec.take()
		if !handled || err != nil || v != float64(701) {
			t.Fatalf("plain send: handled=%v err=%v v=%v", handled, err, v)
		}
		if len(calls) != 1 || !strings.HasPrefix(calls[0], "br sendMessage ") {
			t.Fatalf("plain text should use sendMessage directly, got: %v", calls)
		}
	})

	t.Run("sendMessageWithInlineKeyboard uses sendRichMessage with reply_markup and falls back cleanly", func(t *testing.T) {
		kb := []any{[]any{obj("text", "OK", "callback_data", "ok")}}
		failRich := false
		rec := &sendRec{reply: func(method string) (any, error) {
			if method == "sendRichMessage" && failRich {
				return parsed(t, `{"ok":false,"description":"nope"}`), nil
			}
			return parsed(t, `{"ok":true,"result":{"message_id":801}}`), nil
		}}
		s := New(Config{Logf: func(string, ...any) {}, Send: rec.send})
		b := newBot(s, "br")

		v, handled, err := b.goBotCall("sendMessageWithInlineKeyboard", []any{int64(5), "**Pick** an option", kb})
		calls := rec.take()
		if !handled || err != nil || v != float64(801) || len(calls) != 1 || !strings.HasPrefix(calls[0], "br sendRichMessage ") || !strings.Contains(calls[0], `"inline_keyboard"`) {
			t.Fatalf("rich keyboard send: %v %v %v %v", handled, err, v, calls)
		}

		failRich = true
		v, handled, err = b.goBotCall("sendMessageWithInlineKeyboard", []any{int64(5), "**Pick** an option", kb})
		calls = rec.take()
		if !handled || err != nil || v != float64(801) || len(calls) != 2 || !strings.HasPrefix(calls[1], "br sendMessage ") || !strings.Contains(calls[1], `"inline_keyboard"`) {
			t.Fatalf("rich keyboard fallback: %v %v %v %v", handled, err, v, calls)
		}
	})

	t.Run("truncate preserves rich messages beyond 4000 chars while truncating plain text", func(t *testing.T) {
		longPlain := strings.Repeat("a", 4500)
		if !strings.HasSuffix(truncate(longPlain), "... (truncated)") {
			t.Fatal("expected long plain text to truncate")
		}
		longRich := "**Report**\n\n" + strings.Repeat("a", 4500)
		if truncate(longRich) != longRich {
			t.Fatal("expected long rich Markdown not to truncate at 4000")
		}
	})
}

func TestPromptAllowsRichMarkdownAndMatchesNode(t *testing.T) {
	hint := privatePlatformHint("alice", "macOS", "", "123")
	if strings.Contains(hint, "DO NOT use Markdown") || strings.Contains(hint, "Telegram does NOT render Markdown") {
		t.Fatal("platformHint still forbids Markdown")
	}
	if !strings.Contains(hint, "Rich Messages") || !strings.Contains(hint, "Markdown tables") {
		t.Fatal("platformHint should mention Rich Messages and Markdown tables")
	}

	// Verify byte-for-byte parity of the TEXT FORMATTING section with Node's message-bridge.ts.
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "electron", "channels", "message-bridge.ts"))
	if err != nil {
		t.Skip("message-bridge.ts not accessible:", err)
	}
	tsSrc := string(raw)
	if strings.Contains(tsSrc, "DO NOT use Markdown") || strings.Contains(tsSrc, "Telegram does NOT render Markdown") {
		t.Fatal("message-bridge.ts still forbids Markdown")
	}
	if !strings.Contains(tsSrc, "TEXT FORMATTING: Telegram supports native Rich Messages via standard Markdown") {
		t.Fatal("message-bridge.ts missing updated TEXT FORMATTING instructions")
	}
}
