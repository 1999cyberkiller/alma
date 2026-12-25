package telegrambridge

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"mime/multipart"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/weixinbot"
)

// G40: the sends the routes and `astra-app send` make through MessageBridge
// (sendGroupMessage, sendGroupPhoto / Document / Video / Voice, pinMessage,
// unpinMessage, leaveGroup) for the bot Go owns outright: /api/groups/:chatId/*
// (GroupRoute) and go-chat-send-bridge's Telegram branch (ChatSend). The
// uploads are TelegramBot's FormData posts (chat_id, the file, caption,
// supports_streaming for a video, message_thread_id); the history line and
// the chat log's "[sent photo]" are MessageBridge's. Node's headless bridge
// still answers when Go's bot is not the settings' one yet (a token being
// changed), when a slice they write is Node's, or when Go cannot make the
// request.

// SendForm is Config.SendForm's shape.
type SendForm = func(ctx context.Context, brain, method, contentType string, body []byte) (any, error)

// ownedSender is the owned bot for a send: inactive when the settings have
// no bot (Node's messageBridge is null then); ok=false leaves it to Node.
func (s *Service) ownedSender(ctx context.Context) (b *Bot, inactive, ok bool) {
	if !s.cfg.BotInGo || s.cfg.Send == nil || s.cfg.SendForm == nil || s.cfg.Settings == nil || !sendsInGo() || !chatLogInGo() {
		return nil, false, false
	}
	st, err := s.cfg.Settings(ctx)
	if err != nil {
		return nil, false, false
	}
	tg := get(st, "telegram")
	token, _ := get(tg, "botToken").(string)
	if !jsTruthy(get(tg, "enabled")) || token == "" {
		if jsTruthy(get(tg, "enabled")) && jsTruthy(get(tg, "botToken")) {
			return nil, false, false // a token that is not a string: Node's
		}
		return nil, true, true
	}
	b = s.owned()
	if b == nil || b.own.token != token || b.groups == nil || s.ledger() == nil {
		return nil, false, false
	}
	return b, false, true
}

// nodeExt is path.extname.
func nodeExt(p string) string {
	base := filepath.Base(p)
	i := strings.LastIndex(base, ".")
	if i <= 0 || base == ".." {
		return ""
	}
	return base[i:]
}

// errDeferred: Go has no poll for the bot or cannot make the request.
var errDeferred = errors.New("telegram send: Node's")

// sendFile is TelegramBot.sendPhoto / sendDocument / sendVideo / sendVoice
// (kind photo, document, video, voice; data is the voice's bytes): the
// message id, nil when Telegram did not take it.
func (b *Bot) sendFile(chat float64, kind, path string, data []byte, caption string, topic any) (any, error) {
	// `messageThreadId || this.activeTopicId.get(chatId)`
	tid := topic
	if !jsTruthy(tid) {
		tid = nil
		if chat < 0 {
			if b.groups == nil {
				return nil, errDeferred
			}
			tid = b.groups.topic(int64(chat))
		}
	}
	if _, handled, _ := b.goBotCall("sendChatAction", []any{chat, "upload_" + kind, topic}); !handled {
		return nil, errDeferred
	}
	if kind != "voice" {
		d, err := weixinbot.ReadFile(path)
		if err != nil {
			return nil, err
		}
		data = d
	}
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("chat_id", jsonx.ToString(chat))
	name, mime := filepath.Base(path), "application/octet-stream"
	switch kind {
	case "photo":
		ext := strings.ToLower(nodeExt(path))
		name, mime = "photo"+ext, "image/jpeg"
		if ext == ".png" {
			mime = "image/png"
		}
	case "voice":
		name, mime = "voice.ogg", "audio/ogg"
	}
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="`+kind+`"; filename="`+escapeQuotes(name)+`"`)
	h.Set("Content-Type", mime)
	part, err := w.CreatePart(h)
	if err != nil {
		return nil, err
	}
	_, _ = part.Write(data)
	if caption != "" {
		_ = w.WriteField("caption", caption)
	}
	if kind == "video" {
		_ = w.WriteField("supports_streaming", "true")
	}
	if jsTruthy(tid) {
		_ = w.WriteField("message_thread_id", jsonx.ToString(tid))
	}
	_ = w.Close()
	ctx, cancel := context.WithTimeout(b.ctx, 5*time.Minute)
	defer cancel()
	method := "send" + strings.ToUpper(kind[:1]) + kind[1:]
	v, err := b.s.cfg.SendForm(ctx, b.id, method, w.FormDataContentType(), buf.Bytes())
	if errors.Is(err, ErrSendDefer) {
		return nil, errDeferred
	}
	if err != nil {
		return nil, err
	}
	if jsTruthy(get(v, "ok")) && jsTruthy(get(v, "result")) {
		return get(v, "result", "message_id"), nil
	}
	return nil, nil
}

// sendGroupFile is MessageBridge.sendGroupPhoto and the others: the send,
// its history line and, with an id, the chat log's "[sent <kind>]".
func (b *Bot) sendGroupFile(chat float64, kind, path string, data []byte, caption string, topic any) (any, error) {
	mid, err := b.sendFile(chat, kind, path, data, caption, topic)
	if err != nil {
		return nil, err
	}
	tag := ""
	if jsTruthy(mid) {
		tag = " [msg:" + jsonx.ToString(mid) + "]"
	}
	text := caption
	if text == "" {
		text = "[" + kind + "]"
	}
	b.addHistory(int64(chat), "Alma", tag+" "+text, true, nil, nil, nil, nil)
	if jsTruthy(mid) {
		b.s.chatLog(obj("chatId", chat, "from", "Alma", "text", "[sent "+kind+"]", "isBot", true, "timestamp", float64(nowMS()), "messageId", mid))
	}
	return mid, nil
}

// sendGroupText is MessageBridge.sendGroupMessage (TelegramBot.sendMessage).
func (b *Bot) sendGroupText(chat float64, text string) (any, error) {
	mid, handled, err := b.goBotCall("sendMessage", []any{chat, text})
	if !handled {
		return nil, errDeferred
	}
	return mid, err
}

// apiOK is `!!result?.ok` of one apiCall.
func (b *Bot) apiOK(method string, body *jsonx.Object) (bool, error) {
	v, deferred, err := b.sendGo(method, body)
	if deferred {
		return false, errDeferred
	}
	if err != nil {
		return false, err
	}
	return jsTruthy(get(v, "ok")), nil
}

// leaveGroup is TelegramBot.leaveGroup: the history and the group's
// metadata are kept, marked as left.
func (b *Bot) leaveGroup(chat float64) (bool, error) {
	ok, err := b.apiOK("leaveChat", obj("chat_id", chat))
	if err != nil || !ok {
		return false, err
	}
	b.addHistory(int64(chat), "Alma", "[LEFT GROUP]", true, nil, nil, nil, nil)
	b.groups.op(obj("call", "meta-left", "chatId", chat))
	b.s.cfg.Logf("[TelegramBot] Left group %s (history preserved)", jsonx.ToString(chat))
	return true, nil
}

// captionArg is a request's caption: "" when absent; ok=false for one that
// is not a string.
func captionArg(body *jsonx.Object) (string, bool) {
	v := body.Val("caption")
	if c, isStr := v.(string); isStr {
		return c, true
	}
	return "", !jsTruthy(v)
}

// GroupRoute answers POST /api/groups/:chatId/<route> after its 400 checks
// (groups.Register): the status and body; ok=false leaves it to Node.
func (s *Service) GroupRoute(ctx context.Context, route string, chat float64, body *jsonx.Object) (int, *jsonx.Object, bool) {
	b, inactive, ok := s.ownedSender(ctx)
	if !ok {
		return 0, nil, false
	}
	if inactive {
		return 400, obj("error", "Telegram bot not active"), true
	}
	var out *jsonx.Object
	var err error
	switch route {
	case "pin":
		var done bool
		done, err = b.apiOK("pinChatMessage", obj("chat_id", chat, "message_id", body.Val("messageId"), "disable_notification", body.Val("silent") != false))
		out = obj("success", done)
	case "unpin":
		req := obj("chat_id", chat)
		method := "unpinAllChatMessages"
		if m := body.Val("messageId"); jsTruthy(m) {
			req.Set("message_id", m)
			method = "unpinChatMessage"
		}
		var done bool
		done, err = b.apiOK(method, req)
		out = obj("success", done)
	case "leave":
		var done bool
		done, err = b.leaveGroup(chat)
		out = obj("success", done)
	case "send":
		text, isStr := body.Val("message").(string)
		if !isStr {
			return 0, nil, false
		}
		var mid any
		mid, err = b.sendGroupText(chat, text)
		out = obj("ok", true, "messageId", mid)
	case "send-photo", "send-document", "send-video":
		path, isStr := body.Val("filePath").(string)
		caption, capOK := captionArg(body)
		if !isStr || !capOK {
			return 0, nil, false
		}
		var mid any
		mid, err = b.sendGroupFile(chat, strings.TrimPrefix(route, "send-"), path, nil, caption, nil)
		out = obj("ok", true, "messageId", mid)
	default:
		return 0, nil, false
	}
	if errors.Is(err, errDeferred) {
		return 0, nil, false
	}
	if err != nil {
		return 500, obj("error", err.Error()), true
	}
	return 200, out, true
}

// ChatSend is go-chat-send-bridge's Telegram branch with the bot here
// (chatsend.Service.Telegram): ok=false leaves the send to Node.
func (s *Service) ChatSend(ctx context.Context, req *jsonx.Object) (*jsonx.Object, bool) {
	b, inactive, ok := s.ownedSender(ctx)
	if !ok {
		return nil, false
	}
	if inactive {
		return obj("inactive", true), true
	}
	chat, isNum := req.Val("chatId").(float64)
	if !isNum {
		return nil, false
	}
	path, _ := req.Val("filePath").(string)
	var mid any
	var err error
	switch req.Val("kind") {
	case "text":
		text, isStr := req.Val("text").(string)
		if !isStr {
			return nil, false
		}
		mid, err = b.sendGroupText(chat, text)
		if err == nil && mid == nil {
			err = errors.New("Telegram did not take the message (check the chat id and the bot's access)")
		}
	case "photo", "document", "video":
		caption, capOK := captionArg(req)
		if path == "" || !capOK {
			return nil, false
		}
		mid, err = b.sendGroupFile(chat, jsonx.ToString(req.Val("kind")), path, nil, caption, nil)
	case "voice", "audio":
		if path == "" {
			return nil, false
		}
		var data []byte
		data, err = weixinbot.ReadFile(path)
		if err == nil && req.Val("kind") == "audio" {
			// OGG/Opus first; the raw file when that fails.
			if opus, cerr := convertToOpus(b.ctx, data); cerr == nil {
				data = opus
			}
		}
		if err == nil {
			mid, err = b.sendGroupFile(chat, "voice", "", data, "", nil)
		}
	default:
		return nil, false
	}
	if errors.Is(err, errDeferred) {
		return nil, false
	}
	if err != nil {
		return obj("failed", true, "message", err.Error()), true
	}
	return obj("sent", true, "messageId", mid), true
}

// ffmpegRun runs ffmpeg (tests replace it).
var ffmpegRun = func(ctx context.Context, args []string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "ffmpeg", args...).Run()
}

// convertToOpus is tts-utils convertToOpus: ffmpeg, 15 s, both temp files
// removed.
func convertToOpus(ctx context.Context, in []byte) ([]byte, error) {
	id := randID8()
	src := "/tmp/alma-tts-in-" + id + ".mp3"
	dst := "/tmp/alma-tts-out-" + id + ".ogg"
	if err := os.WriteFile(src, in, 0o666); err != nil {
		return nil, err
	}
	defer os.Remove(src)
	defer os.Remove(dst)
	if err := ffmpegRun(ctx, []string{"-y", "-i", src, "-c:a", "libopus", "-b:a", "64k", "-ar", "48000", "-ac", "1", dst}); err != nil {
		return nil, err
	}
	return os.ReadFile(dst)
}

// randID8 is Math.random().toString(36).slice(2, 10).
func randID8() string {
	const digits = "0123456789abcdefghijklmnopqrstuvwxyz"
	id := make([]byte, 8)
	for i := range id {
		id[i] = digits[rand.IntN(len(digits))]
	}
	return string(id)
}
