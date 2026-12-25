package telegrambridge

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

type formPart struct{ name, file, ctype, data string }

type formRec struct {
	mu    sync.Mutex
	calls []string
	forms [][]formPart
	reply func(method string) (any, error)
}

func (r *formRec) send(_ context.Context, brain, method, contentType string, body []byte) (any, error) {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, err
	}
	mr := multipart.NewReader(strings.NewReader(string(body)), params["boundary"])
	var parts []formPart
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		data, _ := io.ReadAll(p)
		parts = append(parts, formPart{p.FormName(), p.FileName(), p.Header.Get("Content-Type"), string(data)})
	}
	r.mu.Lock()
	r.calls = append(r.calls, brain+" "+method)
	r.forms = append(r.forms, parts)
	r.mu.Unlock()
	return r.reply(method)
}

func (r *formRec) take() ([]string, [][]formPart) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, f := r.calls, r.forms
	r.calls, r.forms = nil, nil
	return c, f
}

// G40: the group routes' and `astra-app send`'s sends with the bot Go owns.
func TestG40GroupSends(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	ctx := context.Background()
	rec := &sendRec{reply: func(method string) (any, error) {
		switch method {
		case "sendMessage":
			return parsed(t, `{"ok":true,"result":{"message_id":77}}`), nil
		case "unpinAllChatMessages":
			return parsed(t, `{"ok":false}`), nil
		}
		return parsed(t, `{"ok":true,"result":true}`), nil
	}}
	form := &formRec{reply: func(string) (any, error) { return parsed(t, `{"ok":true,"result":{"message_id":88}}`), nil }}
	rig := &ownedRig{settings: `{"telegram":{"enabled":true,"botToken":"tok1"}}`}
	cfg := rig.cfg(t, &rtLog{}, rec)
	cfg.SendForm = form.send
	var logMu sync.Mutex
	var logs []string
	cfg.Logf = func(f string, a ...any) {
		logMu.Lock()
		logs = append(logs, f)
		logMu.Unlock()
	}
	s := New(cfg)
	defer s.Close()
	s.Boot()
	b := s.owned()
	if b == nil || b.groups == nil {
		t.Fatal("no owned bot")
	}
	rec.take()
	form.take()
	b.groups.mu.Lock()
	b.groups.topics[-100] = float64(7)
	b.groups.mu.Unlock()

	dir := t.TempDir()
	png := filepath.Join(dir, "shot.PNG")
	clip := filepath.Join(dir, "clip.mp4")
	_ = os.WriteFile(png, []byte("PNGDATA"), 0o644)
	_ = os.WriteFile(clip, []byte("MP4DATA"), 0o644)
	body := func(s string) *jsonx.Object {
		o, _ := jsonx.AsObject(parsed(t, s))
		return o
	}
	route := func(name string, chat float64, b string) (int, string) {
		t.Helper()
		st, out, ok := s.GroupRoute(ctx, name, chat, body(b))
		if !ok {
			t.Fatalf("%s: left to Node", name)
		}
		return st, jsonx.MarshalString(out)
	}
	history := func() []string {
		var out []string
		for _, o := range s.ledger().recent(-100, 20) {
			out = append(out, jsonx.ToString(o.Val("text")))
		}
		return out
	}
	last := func() string { h := history(); return h[len(h)-1] }

	// A photo: the chat action, then the upload into the group's topic.
	if st, out := route("send-photo", -100, `{"filePath":`+jsonx.MarshalString(png)+`,"caption":"hi"}`); st != 200 || out != `{"ok":true,"messageId":88}` {
		t.Fatalf("send-photo %d %s", st, out)
	}
	if c := rec.take(); len(c) != 1 || c[0] != `go-telegram sendChatAction {"chat_id":-100,"action":"upload_photo","message_thread_id":7}` {
		t.Fatalf("chat action %q", c)
	}
	calls, forms := form.take()
	want := []formPart{{"chat_id", "", "", "-100"}, {"photo", "photo.png", "image/png", "PNGDATA"}, {"caption", "", "", "hi"}, {"message_thread_id", "", "", "7"}}
	if len(calls) != 1 || calls[0] != "go-telegram sendPhoto" || !samePartsG40(forms[0], want) {
		t.Fatalf("upload %q %+v", calls, forms)
	}
	if l := last(); l != " [msg:88] hi" {
		t.Fatalf("history %q", history())
	}
	logs0, _ := filepath.Glob(filepath.Join(home, ".config", "astra-app", "chats", "-100_*.log"))
	if len(logs0) != 1 {
		t.Fatalf("chat logs %v", logs0)
	}
	if data, _ := os.ReadFile(logs0[0]); !strings.Contains(string(data), "[msg:88] [Alma]: [sent photo]") {
		t.Fatalf("chat log %q", data)
	}

	// A video: its own name, streaming; no caption.
	if st, out := route("send-video", -100, `{"filePath":`+jsonx.MarshalString(clip)+`}`); st != 200 || out != `{"ok":true,"messageId":88}` {
		t.Fatalf("send-video %d %s", st, out)
	}
	rec.take()
	_, forms = form.take()
	want = []formPart{{"chat_id", "", "", "-100"}, {"video", "clip.mp4", "application/octet-stream", "MP4DATA"}, {"supports_streaming", "", "", "true"}, {"message_thread_id", "", "", "7"}}
	if !samePartsG40(forms[0], want) {
		t.Fatalf("video form %+v", forms)
	}
	if l := last(); l != " [msg:88] [video]" {
		t.Fatalf("history %q", history())
	}

	// A file that is not there: Node's error text, nothing uploaded.
	missing := filepath.Join(dir, "nope.pdf")
	if st, out := route("send-document", -100, `{"filePath":`+jsonx.MarshalString(missing)+`}`); st != 500 || out != `{"error":`+jsonx.MarshalString("ENOENT: no such file or directory, open '"+missing+"'")+`}` {
		t.Fatalf("send-document %d %s", st, out)
	}
	if c, _ := form.take(); len(c) != 0 {
		t.Fatalf("uploaded %q", c)
	}
	rec.take()

	// Text, pin, unpin, leave.
	if st, out := route("send", -100, `{"message":"yo"}`); st != 200 || out != `{"ok":true,"messageId":77}` {
		t.Fatalf("send %d %s", st, out)
	}
	if c := rec.take(); len(c) != 1 || c[0] != `go-telegram sendMessage {"chat_id":-100,"text":"yo","message_thread_id":7}` {
		t.Fatalf("send %q", c)
	}
	if st, out := route("pin", -100, `{"messageId":5}`); st != 200 || out != `{"success":true}` {
		t.Fatalf("pin %d %s", st, out)
	}
	route("pin", -100, `{"messageId":"6","silent":false}`)
	if st, out := route("unpin", -100, `{}`); st != 200 || out != `{"success":false}` {
		t.Fatalf("unpin all %d %s", st, out)
	}
	route("unpin", -100, `{"messageId":5}`)
	if c := rec.take(); len(c) != 4 ||
		c[0] != `go-telegram pinChatMessage {"chat_id":-100,"message_id":5,"disable_notification":true}` ||
		c[1] != `go-telegram pinChatMessage {"chat_id":-100,"message_id":"6","disable_notification":false}` ||
		c[2] != `go-telegram unpinAllChatMessages {"chat_id":-100}` ||
		c[3] != `go-telegram unpinChatMessage {"chat_id":-100,"message_id":5}` {
		t.Fatalf("pins %q", c)
	}
	if st, out := route("leave", -100, `{}`); st != 200 || out != `{"success":true}` {
		t.Fatalf("leave %d %s", st, out)
	}
	if l := last(); l != "[LEFT GROUP]" {
		t.Fatalf("history %q", history())
	}
	rec.take()

	// A non-string caption, or an upload Go cannot make: Node's.
	if _, _, ok := s.GroupRoute(ctx, "send-photo", -100, body(`{"filePath":"/a","caption":5}`)); ok {
		t.Fatal("a numeric caption was sent here")
	}
	form.reply = func(string) (any, error) { return nil, ErrSendDefer }
	if _, _, ok := s.GroupRoute(ctx, "send-photo", -100, body(`{"filePath":`+jsonx.MarshalString(png)+`}`)); ok {
		t.Fatal("a deferred upload was answered here")
	}
	form.reply = func(string) (any, error) { return parsed(t, `{"ok":true,"result":{"message_id":88}}`), nil }
	rec.take()
	form.take()

	// `astra-app send`: text, audio as an OGG/Opus voice (raw when ffmpeg fails), a DM's photo.
	out, ok := s.ChatSend(ctx, body(`{"platform":"telegram","kind":"text","chatId":-100,"text":"hey"}`))
	if !ok || jsonx.MarshalString(out) != `{"sent":true,"messageId":77}` {
		t.Fatalf("text %v %s", ok, jsonx.MarshalString(out))
	}
	mp3 := filepath.Join(dir, "a.mp3")
	_ = os.WriteFile(mp3, []byte("MP3"), 0o644)
	orig := ffmpegRun
	defer func() { ffmpegRun = orig }()
	ffmpegRun = func(_ context.Context, args []string) error {
		return os.WriteFile(args[len(args)-1], []byte("OPUS"), 0o644)
	}
	out, ok = s.ChatSend(ctx, body(`{"platform":"telegram","kind":"audio","chatId":-100,"filePath":`+jsonx.MarshalString(mp3)+`}`))
	if !ok || jsonx.MarshalString(out) != `{"sent":true,"messageId":88}` {
		t.Fatalf("audio %v %s", ok, jsonx.MarshalString(out))
	}
	ffmpegRun = func(context.Context, []string) error { return errors.New("no ffmpeg") }
	s.ChatSend(ctx, body(`{"platform":"telegram","kind":"audio","chatId":-100,"filePath":`+jsonx.MarshalString(mp3)+`}`))
	calls, forms = form.take()
	if len(calls) != 2 || calls[0] != "go-telegram sendVoice" ||
		!samePartsG40(forms[0], []formPart{{"chat_id", "", "", "-100"}, {"voice", "voice.ogg", "audio/ogg", "OPUS"}, {"message_thread_id", "", "", "7"}}) ||
		forms[1][1].data != "MP3" {
		t.Fatalf("voice %q %+v", calls, forms)
	}
	if l := last(); l != " [msg:88] [voice]" {
		t.Fatalf("history %q", history())
	}
	if c := rec.take(); len(c) != 3 || !strings.Contains(c[1], `"action":"upload_voice"`) {
		t.Fatalf("calls %q", c)
	}
	out, ok = s.ChatSend(ctx, body(`{"platform":"telegram","kind":"photo","chatId":42,"filePath":`+jsonx.MarshalString(png)+`}`))
	_, forms = form.take()
	if !ok || jsonx.MarshalString(out) != `{"sent":true,"messageId":88}` || len(forms[0]) != 2 {
		t.Fatalf("dm photo %v %s %+v", ok, jsonx.MarshalString(out), forms)
	}
	out, _ = s.ChatSend(ctx, body(`{"platform":"telegram","kind":"voice","chatId":42,"filePath":`+jsonx.MarshalString(missing)+`}`))
	if out.Val("failed") != true || !strings.HasPrefix(jsonx.ToString(out.Val("message")), "ENOENT") {
		t.Fatalf("missing voice %s", jsonx.MarshalString(out))
	}
	rec.reply = func(string) (any, error) { return parsed(t, `{"ok":false}`), nil }
	out, _ = s.ChatSend(ctx, body(`{"platform":"telegram","kind":"text","chatId":-100,"text":"x"}`))
	if jsonx.MarshalString(out) != `{"failed":true,"message":"Telegram did not take the message (check the chat id and the bot's access)"}` {
		t.Fatalf("refused text %s", jsonx.MarshalString(out))
	}

	// No bot in the settings: inactive; another token than Go's bot: Node's.
	rig.mu.Lock()
	rig.settings = `{"telegram":{"enabled":true,"botToken":"tok2"}}`
	rig.mu.Unlock()
	if _, _, ok := s.GroupRoute(ctx, "send", -100, body(`{"message":"x"}`)); ok {
		t.Fatal("another token's send was answered here")
	}
	rig.mu.Lock()
	rig.settings = `{"telegram":{"enabled":false,"botToken":"tok1"}}`
	rig.mu.Unlock()
	if st, out, ok := s.GroupRoute(ctx, "send", -100, body(`{"message":"x"}`)); !ok || st != 400 || jsonx.MarshalString(out) != `{"error":"Telegram bot not active"}` {
		t.Fatalf("inactive %v %d", ok, st)
	}
	if out, ok := s.ChatSend(ctx, body(`{"platform":"telegram","kind":"text","chatId":-100,"text":"x"}`)); !ok || out.Val("inactive") != true {
		t.Fatal("chat send not inactive")
	}
	logMu.Lock()
	defer logMu.Unlock()
	found := false
	for _, l := range logs {
		found = found || strings.HasPrefix(l, "[TelegramBot] Left group")
	}
	if !found {
		t.Fatalf("logs %q", logs)
	}
}

func samePartsG40(got, want []formPart) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
