package threads

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// G7 4.3 step 1: every fallback the claim reads off a frame, and the one
// send Go may enter.
func TestEntryFallback(t *testing.T) {
	no, yes := false, true
	rows := map[string]string{"p": "openai", "a": "acp"}
	provider := func(id string) (string, bool, error) {
		if id == "bad" {
			return "", false, errors.New("locked")
		}
		typ, ok := rows[id]
		return typ, ok, nil
	}
	base := entryInputs{decision: genreg.DecisionTurn, plugins: &no, provider: provider}
	const send = `{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"}`
	for _, c := range []struct {
		name, msg string
		in        func(entryInputs) entryInputs
		want      string
	}{
		{"go", send + `}}`, nil, ""},
		{"auto tools", send + `,"tools":["__auto__"]}}`, nil, ""},
		{"stop", `{"type":"stop_generation","data":{"threadId":"t"}}`, nil, "not a generate_response"},
		{"retry", send + `,"retryOfMessageId":"a1"}}`, nil, "retry fold"},
		{"edit", send + `,"replaceMessageId":"u0"}}`, nil, ""}, // G217
		{"edit with a retry", send + `,"replaceMessageId":"u0","retryOfMessageId":"a1"}}`, nil, "retry fold"},
		{"edit, id not a string", send + `,"replaceMessageId":5}}`, nil, "retry fold"},
		{"cron edit", send + `,"source":"cron","replaceMessageId":"u0"}}`, nil, "source"},
		{"regenerate", send + `,"regenerate":true}}`, nil, "retry fold"},
		{"fold", send + `}}`, func(i entryInputs) entryInputs { i.decision = genreg.DecisionFold; return i }, "steer"},
		{"resume", `{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":null}}`, nil, "no user message"},
		{"channel", send + `,"source":"telegram"}}`, nil, "source"},
		// G213: an automated source's plain send with Node up.
		{"cron", send + `,"source":"cron","userMessageMetadata":{"sentAtTimeZone":"UTC","cronRunId":"r","cronAttemptId":"a"}}}`, nil, ""},
		{"loop", send + `,"source":"loop","userMessageMetadata":{"almaLoopTurn":true}}}`, nil, ""},
		{"cron retry", send + `,"source":"cron","retryOfMessageId":"a1"}}`, nil, "retry fold"},
		{"team", send + `,"source":"team"}}`, nil, "source"},
		{"thread send", send + `,"source":"thread-send","userMessageMetadata":{"automated":true},"ephemeralContext":"x"}}`, nil, "ephemeral turn"},
		{"quick chat", send + `,"fromQuickChat":true}}`, nil, "QuickChat"},
		{"hand tools", send + `,"tools":["Bash"]}}`, nil, ""}, // gateChosenTools is Go's (turnprep applyChosen)
		{"ephemeral", send + `,"ephemeralModel":true}}`, nil, "ephemeral turn"},
		{"no model", `{"type":"generate_response","data":{"threadId":"t","userMessage":{"id":"u"}}}`, nil, "no model"},
		{"no gate", send + `}}`, func(i entryInputs) entryInputs { i.plugins = nil; return i }, "no plugin gate"},
		{"plugins", send + `}}`, func(i entryInputs) entryInputs { i.plugins = &yes; return i }, "plugins may take part"},
		{"held", send + `}}`, func(i entryInputs) entryInputs { i.held = true; return i }, "Node-held thread"},
		{"live", send + `}}`, func(i entryInputs) entryInputs { i.live = true; return i }, "Go turn still live"},
		{"reply dropped", send + `,"userMessageMetadata":{"sentAtTimeZone":"UTC","replyTo":{"id":"m"}}}}`, nil, ""},
		{"reply", send + `,"userMessageMetadata":{"replyTo":{"messageId":"m1","threadId":"t","role":"assistant","excerpt":"Sure, here it is…"},"cite":{"text":"x","start":1}}}}`, nil, ""},
		{"reply excerpt", send + `,"userMessageMetadata":{"replyTo":{"messageId":"m1","excerpt":"a\ufffd"}}}}`, nil, "message metadata: replyTo excerpt"},
		{"voice dropped", send + `,"userMessageMetadata":{"voice":{}}}}`, nil, ""},
		{"voice", send + `,"userMessageMetadata":{"voice":{"url":"/api/gallery/cache/v.m4a","mediaType":"audio/mp4","durationMs":1200,"waveform":[0.5]}}}}`, nil, ""},
		{"voice not ASCII", send + `,"userMessageMetadata":{"voice":{"url":"/api/gallery/cache/é.m4a"}}}}`, nil, "message metadata: voice url not ASCII"},
		{"slash skills", send + `,"userMessageMetadata":{"slashSelectedSkills":[{"id":"s1","name":"pdf"}]}}}`, nil, ""},
		{"other key", send + `,"userMessageMetadata":{"personalDispatch":"r"}}}`, nil, "message metadata: personalDispatch"},
		{"composer metadata", send + `,"userMessageMetadata":{"sentAtTimeZone":"Asia/Shanghai","optimisticId":"o1"}}}`, nil, ""},
		{"empty object", send + `,"userMessageMetadata":{}}}`, nil, ""},
		{"zone not a string", send + `,"userMessageMetadata":{"sentAtTimeZone":5}}}`, nil, ""},
		{"renamed zone", send + `,"userMessageMetadata":{"sentAtTimeZone":"US/Pacific"}}}`, nil, "message metadata: time zone Intl renames or rejects"},
		{"number id", send + `,"userMessageMetadata":{"optimisticId":7}}}`, nil, "message metadata: optimisticId not a string"},
		{"array", send + `,"userMessageMetadata":["x"]}}`, nil, "message metadata: not an object"},
		{"surrogate", send + `,"userMessageMetadata":{"optimisticId":"\ud800"}}}`, nil, "message metadata: an escaped surrogate"},
		{"empty metadata", send + `,"userMessageMetadata":null}}`, nil, ""},
		{"bare model", `{"type":"generate_response","data":{"threadId":"t","model":"m","userMessage":{"id":"u"}}}`, nil, "no provider in model"},
		{"no row", `{"type":"generate_response","data":{"threadId":"t","model":"x:m","userMessage":{"id":"u"}}}`, nil, "no provider row"},
		{"row unread", `{"type":"generate_response","data":{"threadId":"t","model":"bad:m","userMessage":{"id":"u"}}}`, nil, "provider row unread"},
		{"acp", `{"type":"generate_response","data":{"threadId":"t","model":"a:m","userMessage":{"id":"u"}}}`, nil, ""},
	} {
		in := base
		if c.in != nil {
			in = c.in(in)
		}
		if got := entryFallback([]byte(c.msg), in); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	t.Setenv("ALMA_NODE_ACP_PREPARE", "1")
	if got := entryFallback([]byte(`{"type":"generate_response","data":{"threadId":"t","model":"a:m","userMessage":{"id":"u"}}}`), base); got != "ACP provider" {
		t.Errorf("ALMA_NODE_ACP_PREPARE=1: %q", got)
	}
	t.Setenv("ALMA_NODE_GEN_SOURCED_ENTRY", "1")
	if got := entryFallback([]byte(send+`,"source":"cron"}}`), base); got != "source" {
		t.Errorf("kill switch: %q", got)
	}
	t.Setenv("ALMA_NODE_GEN_EDIT_ENTRY", "1")
	if got := entryFallback([]byte(send+`,"replaceMessageId":"u0"}}`), base); got != "retry fold" {
		t.Errorf("edit kill switch: %q", got)
	}
}

func TestEntryClaimOnByDefault(t *testing.T) {
	for _, k := range []string{"ALMA_NODE_GEN_TURN_ENTRY", "ALMA_NODE_GEN_OWNER", "ALMA_NODE_GEN_REGISTRY"} {
		t.Setenv(k, "")
	}
	t.Setenv("ALMA_GO_TURN_ENTRY_CLAIM", "")
	if !EntryClaimEnabled() {
		t.Fatal("the claim is off with no switch")
	}
	t.Setenv("ALMA_GO_TURN_ENTRY_CLAIM", "0")
	if EntryClaimEnabled() {
		t.Fatal("ALMA_GO_TURN_ENTRY_CLAIM=0 does not turn the claim off")
	}
	t.Setenv("ALMA_GO_TURN_ENTRY_CLAIM", "1")
	for _, k := range []string{"ALMA_NODE_GEN_TURN_ENTRY", "ALMA_NODE_GEN_OWNER", "ALMA_NODE_GEN_REGISTRY"} {
		t.Setenv(k, "1")
		if EntryClaimEnabled() {
			t.Fatalf("%s=1 does not turn the claim off", k)
		}
		t.Setenv(k, "")
	}
}

// G7 4.3 step 2: the user_save frame Go's entry hands S4a is the one
// prepareTurn's goUserSave sends for the same send.
func TestEntryUserSave(t *testing.T) {
	cl := claimRef{ID: "c1", ThreadID: "t"}
	for _, c := range []struct{ name, msg, want, why string }{
		{"send", `{"type":"generate_response","data":{"threadId":"t","userMessage":{"id":"x","role":"user","parts":[{"type":"text","text":"hi","n":1.50}]}}}`,
			`{"type":"__alma_go","op":"user_save","reqId":"ec1","threadId":"t","message":"{\"id\":\"user-42\",\"role\":\"user\",\"parts\":[{\"type\":\"text\",\"text\":\"hi\",\"n\":1.5}]}","metadata":"{\"source\":\"app\",\"sentAtTimeZone\":\"unknown\"}","userParticipation":true}`, ""},
		{"cron text", `{"type":"generate_response","data":{"userMessage":{"role":"user","parts":[{"type":"file"},{"type":"text","text":"[System Event - CronJob \"x\""}]}}}`,
			`{"type":"__alma_go","op":"user_save","reqId":"ec1","threadId":"t","message":"{\"id\":\"user-42\",\"role\":\"user\",\"parts\":[{\"type\":\"file\"},{\"type\":\"text\",\"text\":\"[System Event - CronJob \\\"x\\\"\"}]}","metadata":"{\"source\":\"app\",\"sentAtTimeZone\":\"unknown\"}","userParticipation":false}`, ""},
		{"composer metadata", `{"type":"generate_response","data":{"userMessage":{"role":"user","parts":[]},"userMessageMetadata":{"sentAtTimeZone":"Asia/Shanghai","optimisticId":"o1"}}}`,
			`{"type":"__alma_go","op":"user_save","reqId":"ec1","threadId":"t","message":"{\"id\":\"user-42\",\"role\":\"user\",\"parts\":[]}","metadata":"{\"sentAtTimeZone\":\"Asia/Shanghai\",\"optimisticId\":\"o1\",\"source\":\"app\"}","userParticipation":true}`, ""},
		{"dropped zone", `{"type":"generate_response","data":{"userMessage":{"role":"user","parts":[]},"userMessageMetadata":{"optimisticId":"o1","sentAtTimeZone":null}}}`,
			`{"type":"__alma_go","op":"user_save","reqId":"ec1","threadId":"t","message":"{\"id\":\"user-42\",\"role\":\"user\",\"parts\":[]}","metadata":"{\"optimisticId\":\"o1\",\"sentAtTimeZone\":\"unknown\",\"source\":\"app\"}","userParticipation":true}`, ""},
		{"reply dropped", `{"type":"generate_response","data":{"userMessage":{"role":"user","parts":[]},"userMessageMetadata":{"replyTo":{},"optimisticId":"o1"}}}`,
			`{"type":"__alma_go","op":"user_save","reqId":"ec1","threadId":"t","message":"{\"id\":\"user-42\",\"role\":\"user\",\"parts\":[]}","metadata":"{\"optimisticId\":\"o1\",\"source\":\"app\",\"sentAtTimeZone\":\"unknown\"}","userParticipation":true}`, ""},
		// withNormalizedReplyTo puts the normalized replyTo last; cite as sent.
		{"reply", `{"type":"generate_response","data":{"userMessage":{"role":"user","parts":[]},"userMessageMetadata":{"replyTo":{"messageId":" m1 ","threadId":"t","role":"tool","excerpt":"ok","x":1},"sentAtTimeZone":"UTC","cite":{"text":"x","start":1.0}}}}`,
			`{"type":"__alma_go","op":"user_save","reqId":"ec1","threadId":"t","message":"{\"id\":\"user-42\",\"role\":\"user\",\"parts\":[]}","metadata":"{\"sentAtTimeZone\":\"UTC\",\"cite\":{\"text\":\"x\",\"start\":1},\"replyTo\":{\"messageId\":\"m1\",\"threadId\":\"t\",\"role\":\"assistant\",\"excerpt\":\"ok\"},\"source\":\"app\"}","userParticipation":true}`, ""},
		// withNormalizedVoice after withNormalizedReplyTo: the note last.
		{"voice", `{"type":"generate_response","data":{"userMessage":{"role":"user","parts":[]},"userMessageMetadata":{"voice":{"url":"http://localhost:24001/api/gallery/cache/v.m4a?x=1","mediaType":"Audio/MP4; codecs=aac","durationMs":1234.5,"waveform":[0.12345,2,-1,"x"]},"replyTo":{"messageId":"m1"},"slashSelectedSkills":[{"id":"s1","name":"pdf"}]}}}`,
			`{"type":"__alma_go","op":"user_save","reqId":"ec1","threadId":"t","message":"{\"id\":\"user-42\",\"role\":\"user\",\"parts\":[]}","metadata":"{\"slashSelectedSkills\":[{\"id\":\"s1\",\"name\":\"pdf\"}],\"replyTo\":{\"messageId\":\"m1\",\"threadId\":\"\",\"role\":\"assistant\",\"excerpt\":\"\"},\"voice\":{\"url\":\"/api/gallery/cache/v.m4a\",\"mediaType\":\"audio/mp4\",\"durationMs\":1235,\"waveform\":[0.123,1,0,0]},\"source\":\"app\",\"sentAtTimeZone\":\"unknown\"}","userParticipation":true}`, ""},
		{"voice dropped", `{"type":"generate_response","data":{"userMessage":{"role":"user","parts":[]},"userMessageMetadata":{"voice":{"url":"/api/gallery/cache/../x","mediaType":"audio/mp4"}}}}`,
			`{"type":"__alma_go","op":"user_save","reqId":"ec1","threadId":"t","message":"{\"id\":\"user-42\",\"role\":\"user\",\"parts\":[]}","metadata":"{\"source\":\"app\",\"sentAtTimeZone\":\"unknown\"}","userParticipation":true}`, ""},
		{"other metadata", `{"type":"generate_response","data":{"userMessage":{"role":"user","parts":[]},"userMessageMetadata":{"steering":true}}}`, "", "metadata"},
		{"assistant", `{"type":"generate_response","data":{"userMessage":{"role":"assistant","parts":[]}}}`, "", "role"},
		{"no parts", `{"type":"generate_response","data":{"userMessage":{"role":"user"}}}`, "", "parts"},
		{"no message", `{"type":"generate_response","data":{}}`, "", "frame"},
	} {
		in, why := entryUserSave([]byte(c.msg), cl, 42)
		if why != c.why {
			t.Errorf("%s: why %q, want %q", c.name, why, c.why)
			continue
		}
		if in == nil {
			continue
		}
		if got := string(jsonx.Marshal(in)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

// TestEntryHoldNotOnReadLoop (the claim-mode TestCtGenB28Stop flake): the
// test hold of a row Go's entry wrote is not slept on the client's read
// goroutine, where it held the client's stop behind the send (the stop then
// reached Node after the send and raced its prepare to the generation's
// create); it goes to Node's prepare as the entered row's holdMs.
func TestEntryHoldNotOnReadLoop(t *testing.T) {
	t.Setenv("ALMA_GO_TURN_BEGIN", "0") // the envelope without the turn clock (TestEntryTurnClock has it)
	saved := ctRowHold
	ctRowHold = 3 * time.Second
	defer func() { ctRowHold = saved }()
	s := &Service{UserSave: func(ctx context.Context, in *jsonx.Object, push func(context.Context, string, any) error, committed func(string, string, string)) *jsonx.Object {
		msg, _ := in.Val("message").(string)
		committed("t", "t--user-1", msg)
		out := jsonx.NewObject()
		out.Set("ok", true)
		out.Set("id", "t--user-1")
		out.Set("broadcast", false)
		return out
	}}
	cl := claimRef{ID: "c1", ThreadID: "t"}
	for _, c := range []struct {
		text string
		hold int64
	}{{"hi " + ctHoldMarker, 3000}, {"hi", 0}} {
		msg := `{"type":"generate_response","data":{"threadId":"t","userMessage":{"role":"user","parts":[{"type":"text","text":"` + c.text + `"}]}}}`
		start := time.Now()
		row, why := s.entryUserRow([]byte(msg), cl)
		if row == nil {
			t.Fatalf("%q: no row (%s)", c.text, why)
		}
		if d := time.Since(start); d > time.Second {
			t.Fatalf("%q: the entry slept %v on the read path", c.text, d)
		}
		if row.HoldMs != c.hold {
			t.Fatalf("%q: holdMs %d, want %d", c.text, row.HoldMs, c.hold)
		}
		b, _ := json.Marshal(row)
		if c.hold == 0 && string(b) != `{"id":"t--user-1","broadcast":false}` {
			t.Fatalf("no hold: envelope %s", b)
		}
	}
}

// G7 part 6: with ALMA_GO_TURN_BEGIN=1 the entry stamps the turn clock on
// the save's frame and the envelope (the same value); the kill switch and
// OWNER/REGISTRY leave it Node's.
func TestEntryTurnClock(t *testing.T) {
	var seen any
	s := &Service{UserSave: func(ctx context.Context, in *jsonx.Object, push func(context.Context, string, any) error, committed func(string, string, string)) *jsonx.Object {
		seen = in.Val("turnStartedAtMs")
		out := jsonx.NewObject()
		out.Set("ok", true)
		out.Set("id", "t--user-1")
		return out
	}}
	msg := []byte(`{"type":"generate_response","data":{"threadId":"t","userMessage":{"role":"user","parts":[{"type":"text","text":"hi"}]}}}`)
	cl := claimRef{ID: "c1", ThreadID: "t"}
	t.Setenv("ALMA_GO_TURN_BEGIN", "1")
	before := time.Now().UnixMilli()
	row, why := s.entryUserRow(msg, cl)
	if row == nil || row.TurnStartedAtMs < before || row.TurnStartedAtMs > time.Now().UnixMilli() || seen != row.TurnStartedAtMs {
		t.Fatalf("stamped: row %+v (%s), frame %v", row, why, seen)
	}
	if b, _ := json.Marshal(row); !strings.Contains(string(b), `"turnStartedAtMs":`) {
		t.Fatalf("envelope %s", b)
	}
	for _, k := range []string{"ALMA_NODE_GEN_TURN_BEGIN", "ALMA_NODE_GEN_OWNER", "ALMA_NODE_GEN_REGISTRY"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, "1")
			seen = nil
			if row, _ := s.entryUserRow(msg, cl); row == nil || row.TurnStartedAtMs != 0 || seen != nil {
				t.Fatalf("%s: row %+v, frame %v", k, row, seen)
			}
		})
	}
	t.Setenv("ALMA_GO_TURN_BEGIN", "0")
	if row, _ := s.entryUserRow(msg, cl); row == nil || row.TurnStartedAtMs != 0 {
		t.Fatalf("off with ALMA_GO_TURN_BEGIN=0: %+v", row)
	}
}

// G26: the sends the idle driver enters besides a plain one.
func TestG26SendBranch(t *testing.T) {
	r := func(s string) json.RawMessage {
		if s == "" {
			return nil
		}
		return json.RawMessage(s)
	}
	for _, c := range []struct{ user, retry, replace, regen, want string }{
		{`{"role":"user"}`, ``, ``, ``, "plain"},
		{`{"role":"user"}`, `null`, `null`, `false`, "plain"},
		{`{"role":"user"}`, ``, `"u0"`, ``, "edit"},
		{`{"role":"user"}`, ``, `"u0"`, `true`, "edit"},
		{`{"role":"user"}`, `"a1"`, ``, ``, ""},
		{`{"role":"user"}`, ``, `7`, ``, ""},
		{`null`, `"a1"`, ``, ``, "retry"},
		{``, `"a1"`, ``, `true`, "retry"},
		{``, `"a1"`, `"u0"`, ``, ""},
		{``, ``, ``, `true`, "regenerate"},
		{``, ``, ``, ``, "followup"}, // G27 slice 3
		{`null`, `null`, `null`, `false`, "followup"},
		{``, `7`, ``, ``, ""},
		{``, ``, `"u0"`, `true`, ""},
	} {
		if got := sendBranch(r(c.user), r(c.retry), r(c.replace), r(c.regen)); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
	no := false
	provider := func(string) (string, bool, error) { return "openai", true, nil }
	in := entryInputs{decision: genreg.DecisionTurn, plugins: &no, provider: provider, branches: true}
	for _, c := range []struct{ msg, want string }{
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","retryOfMessageId":"a1"}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","regenerate":true}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"replaceMessageId":"u0"}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"retryOfMessageId":"a1"}}`, "retry fold"},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m"}}`, "no user message"},
		// G27 slice 3: the steering follow-up Go starts, and no other.
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":null,"source":"steering-followup","goSettle":true}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":null,"source":"cron"}}`, "no user message"},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":null,"source":"goal"}}`, "no user message"},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","retryOfMessageId":"a1","source":"telegram"}}`, "source"},
		// G27: a cron run's plain send, its ids in the metadata.
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"cron","userMessageMetadata":{"sentAtTimeZone":"UTC","cronRunId":"r","cronAttemptId":"a"}}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","retryOfMessageId":"a1","source":"cron"}}`, "source"},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"team"}}`, "source"},
		// G36: the heartbeat tick's turn.
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"role":"user","parts":[{"type":"text","text":"x"}]},"source":"heartbeat"}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":["cron"]}}`, "source"},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"cron","userMessageMetadata":{"automated":1}}}`, "message metadata: automated not true"},
		// G27 slice 5: alma thread send's turn, its note and marks.
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"thread-send","userMessageMetadata":{"automated":true,"fromThreadId":"f"},"ephemeralContext":"<system-notice>x</system-notice>"}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"thread-send","userMessageMetadata":{"automated":true,"fromThreadId":7}}}`, "message metadata: fromThreadId not a string"},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"thread-send","ephemeralContext":{"a":1}}}`, "ephemeral turn"},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"role":"user","parts":[{"type":"text","text":"x"}]},"source":"background-resume","userMessageMetadata":{"source":"background-resume","automated":true}}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"background-resume","userMessageMetadata":{"source":"cron"}}}`, "message metadata: source not background-resume or recovery"},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"thread-send","ephemeralModel":"p:x"}}`, "ephemeral turn"},
		// G49: a scheduled send's turn.
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"role":"user","parts":[{"type":"text","text":"继续"}]},"source":"scheduled-send","userMessageMetadata":{"almaScheduledSend":true}}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"scheduled-send","userMessageMetadata":{"almaScheduledSend":"yes"}}}`, "message metadata: almaScheduledSend not true"},
		// G50: a loop's turn.
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"role":"user","parts":[{"type":"text","text":"check"}]},"source":"loop","userMessageMetadata":{"almaLoopTurn":true}}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"loop","userMessageMetadata":{"almaLoopTurn":1}}}`, "message metadata: almaLoopTurn not true"},
		// G51: startup recovery's turn.
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"role":"user","parts":[{"type":"text","text":"[System: x]"}]},"source":"recovery","userMessageMetadata":{"source":"recovery","automated":true,"isRecoveryInjected":true}}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"recovery","userMessageMetadata":{"isRecoveryInjected":"yes"}}}`, "message metadata: isRecoveryInjected not true"},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"recovery","userMessageMetadata":{"source":"cron"}}}`, "message metadata: source not background-resume or recovery"},
		// G179: the personal agent's turns.
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"role":"user","parts":[{"type":"text","text":"x"}]},"source":"dispatch","userMessageMetadata":{"personalRunId":"r1"}}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"role":"user","parts":[{"type":"text","text":"x"}]},"source":"routed","userMessageMetadata":{"personalRunId":"r1"}}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"role":"user","parts":[{"type":"text","text":"x"}]},"source":"dispatch","userMessageMetadata":{"personalApprovalId":"a1"}}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"role":"user","parts":[{"type":"text","text":"x"}]},"source":"webhook","userMessageMetadata":{"webhook":"gh","webhookDelivery":"d1"}}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"role":"user","parts":[{"type":"text","text":"x"}]},"source":"personal-followup","userMessageMetadata":{"personalNudge":true}}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"dispatch","userMessageMetadata":{"personalRunId":7}}}`, "message metadata: personalRunId not a string"},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"personal-followup","userMessageMetadata":{"personalNudge":"yes"}}}`, "message metadata: personalNudge not true"},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","retryOfMessageId":"a1","source":"routed"}}`, "source"},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"notification"}}`, "source"},
		// G180: a lead's report turn (with the thread's tool settings).
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"role":"user","parts":[{"type":"text","text":"<lead-report> x </lead-report>"}]},"source":"lead-report","userMessageMetadata":{"automated":true,"leadReport":true},"tools":["Bash"],"enabledMCPServerIds":["s1"],"reasoningEffort":"high"}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"lead-report","userMessageMetadata":{"leadReport":1}}}`, "message metadata: leadReport not true"},
		// G27 slice 4: a QuickChat send (the idle driver renders its context).
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"fromQuickChat":true,"hummingbirdContext":{"frontApp":{"appName":"A"}}}}`, ""},
		{`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"fromQuickChat":true,"noTools":true}}`, "ephemeral turn"},
	} {
		if got := entryFallback([]byte(c.msg), in); got != c.want {
			t.Errorf("%s: %q, want %q", c.msg, got, c.want)
		}
	}
	// Forwarded sends: unchanged.
	in.branches = false
	if got := entryFallback([]byte(`{"type":"generate_response","data":{"threadId":"t","model":"p:m","retryOfMessageId":"a1"}}`), in); got != "retry fold" {
		t.Errorf("forwarded retry: %q", got)
	}
	// G213: a plain cron send is entered with Node up too.
	if got := entryFallback([]byte(`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"source":"cron"}}`), in); got != "" {
		t.Errorf("forwarded cron send: %q", got)
	}
	if got := entryFallback([]byte(`{"type":"generate_response","data":{"threadId":"t","model":"p:m","source":"steering-followup"}}`), in); got != "no user message" {
		t.Errorf("forwarded follow-up: %q", got)
	}
	if got := entryFallback([]byte(`{"type":"generate_response","data":{"threadId":"t","model":"p:m","userMessage":{"id":"u"},"ephemeralContext":"x"}}`), in); got != "ephemeral turn" {
		t.Errorf("forwarded ephemeral send: %q", got)
	}
}
