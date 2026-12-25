package telegrambridge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/providers"
)

// Media in private chats and in group messages aimed at the bot:
// TelegramBot.handleUpdate's voice, photo (and album), video, document and
// sticker branches (telegram-bot.ts), from the reply photo's download to
// onMessage. Node's handleUpdate runs up to them (the ledger, owner
// learning, the allow list, the group branch) and computes buildReplyContext
// and getForwardPrefix, then posts
//
//	{op:'group-history', call:'media', id, msg, isGroup, replyContext, fwdPrefix, token}
//
// directly (not through the ledger chain: a download must not hold up the
// ledger). Go downloads the files (getFile and the file itself through
// networkFetch's transport, NetForward, named as Node names them), builds
// the text, writes the chat log (chatlog.go), keeps the albums
// (mediaGroupBuffer, 800 ms after the album's last photo) and hands the
// message to the brain's handleMessage, as the `message` op does. Voice
// transcription stays Node's: the brain asks for it (the `transcribe`
// call) as for a voice message Node hands over.
//
// The answer is true when Go took the message. Before any effect Go
// checks the message's shape (each field Node reads is what Telegram
// sends: a string, an array of objects), and the downloads run before the
// answer; anything else, or a transport Go does not port, answers false
// and Node runs its own branch (fall back, never diverge).
//
// ALMA_NODE_TG_MEDIA=1 (Go's env) keeps the branches in Node; so does
// any earlier slice's switch (the sticker branch indexes the set, which is
// sentiment.go's, and the log is chatlog.go's).

// EnvNodeMedia keeps private and directed media in Node.
const EnvNodeMedia = "ALMA_NODE_TG_MEDIA"

var mediaGroupDebounce = 800 * time.Millisecond

func (s *Service) mediaInGo() bool {
	return s.sentimentInGo() && chatLogInGo() && !nodeKeeps(EnvNodeMedia)
}

// errMediaNode: Node runs the branch itself.
var errMediaNode = errors.New("media: Node's")

type failedFileDownload struct {
	name   string
	reason string
}

type album struct {
	chatID, userID  int64
	username        string
	messageID       int64
	caption         string // msg.caption?.trim() (undefined: "")
	fwdPrefix       string
	replyContext    string
	replyPhotoPath  string
	imagePaths      []string
	filePaths       []fileAttachment
	failedFiles     []failedFileDownload
	isDocumentGroup bool
	isGroup         bool
	topicID         int64
	timer           *time.Timer
}

func isJSSpaceRune(r rune) bool {
	if r == ' ' || (r >= '\t' && r <= '\r') {
		return true
	}
	if r < 0x80 {
		return false
	}
	return jsonx.TrimJS(string(r)) == ""
}

// sanitizeFileName strips control chars, replaces path separators and
// Windows-illegal chars, collapses consecutive dots, trims leading/trailing
// dots and whitespace, and falls back when empty — matching Node's
// sanitizeTelegramFileName.
func sanitizeFileName(raw, fallback string) string {
	if raw == "" {
		return fallback
	}
	var b strings.Builder
	b.Grow(len(raw))
	prevDot := false
	for _, r := range raw {
		if r <= 0x1f || r == 0x7f {
			continue
		}
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			r = '_'
		}
		if r == '.' {
			if prevDot {
				continue
			}
			prevDot = true
		} else {
			prevDot = false
		}
		b.WriteRune(r)
	}
	cleaned := strings.TrimFunc(b.String(), func(r rune) bool {
		return r == '.' || isJSSpaceRune(r)
	})
	if cleaned == "" {
		return fallback
	}
	return cleaned
}

func formatTelegramDownloadError(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if strings.Contains(strings.ToLower(trimmed), "file is too big") {
		return "file exceeds Telegram Bot API 20 MB download limit"
	}
	if trimmed == "" {
		return "unknown download error"
	}
	return trimmed
}

func downloadErrorReason(err error) string {
	if err == nil {
		return formatTelegramDownloadError("")
	}
	return formatTelegramDownloadError(err.Error())
}

type mediaState struct {
	mu     sync.Mutex
	albums map[string]*album
}

// stopMediaLocked drops the albums not flushed yet (b.mu held; the
// albums have their own lock).
func (b *Bot) stopMediaLocked() {
	b.media.mu.Lock()
	defer b.media.mu.Unlock()
	for _, a := range b.media.albums {
		a.timer.Stop()
	}
	b.media.albums = nil
}

// optStr is a field Node reads as a string: absent (ok, ""), a string, or
// not (bad).
func optStr(o any, key string) (string, bool) {
	v, present := getP(o, key)
	if !present {
		return "", true
	}
	s, ok := v.(string)
	return s, ok
}

// fileURL resolves a Telegram file_id via getFile, preserving any Bot API
// error description so callers can surface concrete reasons to the user.
func (b *Bot) fileURL(ctx context.Context, token, fileID string) (string, error) {
	u := "https://api.telegram.org/bot" + token + "/getFile"
	res, err := providers.NetRequest(ctx, b.s.cfg.DB, b.s.cfg.ResolveSystemProxy, "POST", authbase.URL(u),
		[]providers.Header{{Name: "content-type", Value: "application/json"}}, jsonx.Marshal(obj("file_id", fileID)))
	if err != nil {
		return "", err
	}
	v, ok := res.JSON()
	if !ok || v == nil {
		return "", errors.New("getFile: not JSON or null") // Node's resp.json() / null.ok throws
	}
	if !jsTruthy(get(v, "ok")) {
		desc := jsonx.TrimJS(str(get(v, "description")))
		if desc == "" {
			desc = "Telegram getFile failed"
		}
		return "", errors.New(desc)
	}
	p := get(v, "result", "file_path")
	if !jsTruthy(p) {
		return "", errors.New("Telegram getFile failed")
	}
	return "https://api.telegram.org/file/bot" + token + "/" + jsonx.ToString(p), nil
}

// fetchTo downloads fileURL to path, rejecting non-2xx HTTP responses before
// touching disk so error pages are never saved as user files.
func (b *Bot) fetchTo(ctx context.Context, fileURL, path string) error {
	res, err := providers.NetRequest(ctx, b.s.cfg.DB, b.s.cfg.ResolveSystemProxy, "GET", authbase.URL(fileURL), nil, nil)
	if err != nil {
		return err
	}
	if !res.OK() {
		return fmt.Errorf("HTTP %d", res.Status)
	}
	return os.WriteFile(path, res.Body, 0o666)
}

// grab is getFileUrl + the download to name(fileUrl): the path, "" when
// getFile gave no file. errMediaNode stops the job (Node redoes it).
func (b *Bot) grab(ctx context.Context, token, fileID string, name func(fileURL string) string) (string, error) {
	u, err := b.fileURL(ctx, token, fileID)
	if errors.Is(err, providers.ErrUnportedFetch) {
		return "", errMediaNode
	}
	if err != nil || u == "" {
		return "", err
	}
	p := name(u)
	err = b.fetchTo(ctx, u, p)
	if errors.Is(err, providers.ErrUnportedFetch) {
		return "", errMediaNode
	}
	if err != nil {
		return "", err
	}
	return p, nil
}

func photoExt(fileURL string) string {
	if strings.Contains(fileURL, ".png") {
		return ".png"
	}
	return ".jpg"
}

func msNow() string { return jsonx.FormatNumber(float64(time.Now().UnixMilli())) }

// largestPhotoID is photo[photo.length - 1].file_id when photo is a
// non-empty array whose last element has a string file_id; present is
// photo?.length > 0.
func largestPhotoID(o any) (id string, present, ok bool) {
	v, has := getP(o, "photo")
	if !has || v == nil {
		return "", false, true
	}
	a, isArr := v.([]any)
	if !isArr {
		return "", false, false
	}
	if len(a) == 0 {
		return "", false, true
	}
	id, isStr := get(a[len(a)-1], "file_id").(string)
	return id, true, isStr
}

// isImageName is /\.(jpg|jpeg|png|gif|webp|bmp)$/i (ASCII case folding:
// no u flag).
func isImageName(name string) bool {
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return false
	}
	switch strings.ToLower(name[i+1:]) {
	case "jpg", "jpeg", "png", "gif", "webp", "bmp":
		return asciiOnly(name[i+1:])
	}
	return false
}

func asciiOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// replyPhoto is downloadReplyPhoto: always under chats/media; "" for no
// photo or a failed download, errMediaNode for an unported transport.
func (b *Bot) replyPhoto(ctx context.Context, token, home, id string, has bool) (string, error) {
	if !has {
		return "", nil
	}
	replyDir := filepath.Join(home, ".config", "astra-app", "chats", "media")
	_ = os.MkdirAll(replyDir, 0o755)
	p, err := b.grab(ctx, token, id, func(u string) string {
		return filepath.Join(replyDir, "alma-telegram-reply-photo-"+msNow()+photoExt(u))
	})
	if errors.Is(err, errMediaNode) {
		return "", err
	}
	if err != nil {
		b.logf("Failed to download reply photo: %v", err)
	}
	return p, nil
}

// takeMedia answers the media call: whether Go took the message.
func (b *Bot) takeMedia(body *jsonx.Object) bool {
	err := b.mediaJob(body)
	if errors.Is(err, errMediaNode) {
		b.logf("media handed back to Node")
		return false
	}
	if err == nil {
		b.logf("media taken in Go: message %s", jsonx.ToString(get(body.Val("msg"), "message_id")))
	}
	return err == nil
}

func (b *Bot) mediaJob(body *jsonx.Object) error {
	msg := body.Val("msg")
	token := str(body.Val("token"))
	isGroup, _ := body.Val("isGroup").(bool)
	replyContext, rcOK := optStrNull(body, "replyContext")
	fwdPrefix, fpOK := optStrNull(body, "fwdPrefix")
	from := get(msg, "from")
	userID, uOK := get(from, "id").(float64)
	chatID, cOK := get(msg, "chat", "id").(float64)
	if token == "" || !rcOK || !fpOK || !uOK || !cOK || userID != float64(int64(userID)) || chatID != float64(int64(chatID)) {
		return errMediaNode
	}
	username, ok1 := optStr(from, "username")
	firstName, ok2 := optStr(from, "first_name")
	caption, ok3 := optStr(msg, "caption")
	if !ok1 || !ok2 || !ok3 {
		return errMediaNode
	}
	messageID, mOK := numField(msg, "message_id")
	topicID, tOK := numField(msg, "message_thread_id")
	if !mOK || !tOK {
		return errMediaNode
	}
	replyPhoto, hasReplyPhoto, ok4 := largestPhotoID(get(msg, "reply_to_message"))
	photo, hasPhoto, ok5 := largestPhotoID(msg)
	if !ok4 || !ok5 {
		return errMediaNode
	}
	voiceID, voiceOK := voiceFileID(msg)
	if !voiceOK {
		return errMediaNode
	}
	vid := get(msg, "video")
	if !jsTruthy(vid) {
		vid = get(msg, "video_note")
	}
	var vidID, mime string
	if jsTruthy(vid) {
		var ok bool
		if vidID, ok = get(vid, "file_id").(string); !ok {
			return errMediaNode
		}
		if mime, ok = optStr(get(msg, "video"), "mime_type"); !ok {
			return errMediaNode
		}
	}
	doc := get(msg, "document")
	var docID, docName, docMime string
	if jsTruthy(doc) {
		var ok1, ok2, ok3 bool
		docID, ok1 = get(doc, "file_id").(string)
		docName, ok2 = optStr(doc, "file_name")
		docMime, ok3 = optStr(doc, "mime_type")
		if !ok1 || !ok2 || !ok3 {
			return errMediaNode
		}
	}
	st := get(msg, "sticker")
	var stID, stEmoji, stSet string
	if jsTruthy(st) {
		var ok, okE, okS bool
		stID, ok = get(st, "file_id").(string)
		stEmoji, okE = optStr(st, "emoji")
		stSet, okS = optStr(st, "set_name")
		if !ok || !okE || !okS {
			return errMediaNode
		}
	}
	mediaGroup, mgOK := optStr(msg, "media_group_id")
	if !mgOK {
		return errMediaNode
	}
	if voiceID == "" && !hasPhoto && vidID == "" && docID == "" && stID == "" {
		return errMediaNode // not a media message: Node's text branch
	}
	if vidID == "" && jsTruthy(vid) || docID == "" && jsTruthy(doc) {
		return errMediaNode
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return errMediaNode
	}
	kind := "chats"
	if isGroup {
		kind = "groups"
	}
	mediaDir := filepath.Join(home, ".config", "astra-app", kind, "media")
	_ = os.MkdirAll(mediaDir, 0o755)
	ctx, cancel := context.WithTimeout(b.ctx, 5*time.Minute)
	defer cancel()

	m := inboundMessage{chatID: int64(chatID), userID: int64(userID), username: username, messageID: messageID, topicID: topicID}
	sn := firstName
	if sn == "" {
		sn = username
	}
	if sn == "" {
		sn = jsonx.FormatNumber(userID)
	}
	trimmed := jsonx.TrimJS(caption)
	logLine := func(text string) {
		if isGroup {
			return
		}
		b.s.chatLog(obj("chatId", chatID, "from", sn, "text", text, "isBot", false, "timestamp", float64(nowMS()),
			"messageId", optF(messageID), "userId", userID, "username", nilIfEmpty(username)))
	}
	prefixed := func(t string) string {
		if fwdPrefix != "" {
			t = fwdPrefix + " " + t
		}
		if replyContext != "" {
			t = replyContext + " " + t
		}
		return t
	}

	replyPhotoPath, err := b.replyPhoto(ctx, token, home, replyPhoto, hasReplyPhoto)
	if err != nil {
		return err
	}
	var all []string
	if replyPhotoPath != "" {
		all = append(all, replyPhotoPath)
	}

	switch {
	case voiceID != "":
		logLine("[voice]")
		m.voiceFileID = voiceID
		if len(all) > 0 {
			m.text = or2(replyContext, "User sent a voice message replying to a photo")
			m.imagePaths = all
		} else {
			m.text = replyContext
		}
		b.deliver(m)

	case hasPhoto:
		path, err := b.grab(ctx, token, photo, func(u string) string {
			return mediaDir + "/alma-telegram-photo-" + msNow() + "-" + jsonx.FormatNumber(float64(messageID)) + photoExt(u)
		})
		if errors.Is(err, errMediaNode) {
			return err
		}
		if err != nil {
			b.logf("Failed to download photo: %v", err)
		}
		if mediaGroup != "" && path != "" {
			b.bufferAlbumItem(mediaGroup, m, trimmed, fwdPrefix, replyContext, replyPhotoPath, isGroup, albumItem{imagePath: path})
			return nil
		}
		if path != "" {
			all = append(all, path)
		}
		if all == nil {
			all = []string{}
		}
		if path != "" {
			logLine(jsonx.TrimJS("[photo: " + path + "] " + caption))
		}
		m.text = prefixed(or2(trimmed, "User sent a photo"))
		m.imagePaths = all
		b.deliver(m)

	case vidID != "":
		ext := "mp4"
		if parts := strings.Split(mime, "/"); len(parts) > 1 && parts[1] != "" {
			ext = parts[1]
		}
		path, err := b.grab(ctx, token, vidID, func(string) string {
			return mediaDir + "/alma-telegram-video-" + msNow() + "." + ext
		})
		if errors.Is(err, errMediaNode) {
			return err
		}
		if err != nil {
			b.logf("Failed to download video: %v", err)
		}
		if path == "" {
			reason := downloadErrorReason(err)
			if trimmed != "" {
				m.text = prefixed(trimmed + "\n\n[Failed to download video: " + reason + "]")
				if len(all) > 0 {
					m.imagePaths = all
				}
				b.deliver(m)
			} else {
				b.notifyDownloadError(m.chatID, m.messageID, m.topicID, "❌ Failed to download video: "+reason)
			}
			return nil
		}
		m.text = prefixed(or2(trimmed, "User sent a video")) + "\n\n[Video saved at: " + path + "]\n[System hint: To analyze this video, use `alma video analyze \"" + path + "\" \"your prompt here\"` — this uses Gemini native video understanding. Do NOT use ffmpeg frame extraction.]"
		logLine(jsonx.TrimJS("[video: " + path + "] " + caption))
		b.deliver(m)

	case docID != "":
		name := sanitizeFileName(docName, "file")
		isImage := isImageName(name)
		path, err := b.grab(ctx, token, docID, func(string) string {
			return mediaDir + "/alma-telegram-" + msNow() + "-" + name
		})
		if errors.Is(err, errMediaNode) {
			return err
		}
		if err != nil {
			b.logf("Failed to download document: %v", err)
		}
		if mediaGroup != "" {
			var item albumItem
			item.isDocument = true
			if path != "" {
				if isImage {
					item.imagePath = path
				} else {
					item.file = &fileAttachment{path: path, name: name, mimeType: docMime}
				}
			} else {
				item.failedFile = &failedFileDownload{name: name, reason: downloadErrorReason(err)}
			}
			b.bufferAlbumItem(mediaGroup, m, trimmed, fwdPrefix, replyContext, replyPhotoPath, isGroup, item)
			return nil
		}
		if path == "" {
			reason := downloadErrorReason(err)
			if trimmed != "" {
				m.text = prefixed(trimmed + "\n\n[Failed to download file " + name + ": " + reason + "]")
				if len(all) > 0 {
					m.imagePaths = all
				}
				b.deliver(m)
			} else {
				b.notifyDownloadError(m.chatID, m.messageID, m.topicID, `❌ Failed to download file "`+name+`": `+reason)
			}
			return nil
		}
		logLine(jsonx.TrimJS("[file: " + path + "] " + trimmed))
		if isImage {
			m.text = prefixed(or2(trimmed, "User sent an image file"))
			m.imagePaths = append(all, path)
		} else {
			t := "[User sent a file: " + name + ", saved to: " + path + "]"
			if trimmed != "" {
				t = trimmed + "\n\n" + t
			}
			m.text = prefixed(t)
			if len(all) > 0 {
				m.imagePaths = all
			}
			m.filePaths = []fileAttachment{{path: path, name: name, mimeType: docMime}}
		}
		b.deliver(m)

	default: // sticker
		ext := "webp"
		if jsTruthy(get(st, "is_video")) {
			ext = "webm"
		} else if jsTruthy(get(st, "is_animated")) {
			ext = "tgs"
		}
		path, err := b.grab(ctx, token, stID, func(string) string {
			return mediaDir + "/alma-telegram-sticker-" + msNow() + "." + ext
		})
		if errors.Is(err, errMediaNode) {
			return err
		}
		emoji, set := or2(stEmoji, "?"), or2(stSet, "unknown")
		info := "User sent a sticker: " + emoji + " (set: " + set + ", file_id: " + stID + ")"
		logText := "[sticker: " + emoji + "]"
		if path != "" {
			info = "User sent a sticker: " + emoji + " (set: " + set + ", file: " + path + ", file_id: " + stID + ")"
			logText = "[sticker: " + emoji + " file:" + path + "]"
		}
		if fwdPrefix != "" {
			info = fwdPrefix + " " + info
		}
		logLine(logText)
		if stSet != "" {
			go b.indexSticker(stSet)
		}
		m.text = info
		if path != "" && ext == "webp" {
			m.imagePaths = []string{path}
		}
		b.deliver(m)
	}
	return nil
}

func (b *Bot) notifyDownloadError(chatID, replyTo, topicID int64, text string) {
	if b.s.cfg.Send == nil && b.s.cfg.RT == nil {
		b.logf("download error notice (no transport): %s", text)
		return
	}
	if _, err := b.sendMessage(chatID, text, replyTo, topicID); err != nil {
		b.logf("Failed to send download error reply: %v", err)
	}
}

type albumItem struct {
	imagePath  string
	file       *fileAttachment
	failedFile *failedFileDownload
	isDocument bool
}

// bufferAlbumItem buffers a photo or document into a media_group_id album.
func (b *Bot) bufferAlbumItem(id string, m inboundMessage, caption, fwdPrefix, replyContext, replyPhotoPath string, isGroup bool, item albumItem) {
	b.media.mu.Lock()
	defer b.media.mu.Unlock()
	if b.media.albums == nil {
		b.media.albums = map[string]*album{}
	}
	a := b.media.albums[id]
	if a != nil {
		if item.imagePath != "" {
			a.imagePaths = append(a.imagePaths, item.imagePath)
		}
		if item.file != nil {
			a.filePaths = append(a.filePaths, *item.file)
		}
		if item.failedFile != nil {
			a.failedFiles = append(a.failedFiles, *item.failedFile)
		}
		if item.isDocument {
			a.isDocumentGroup = true
		}
		if caption != "" && a.caption == "" {
			a.caption = caption
		}
		if fwdPrefix != "" && a.fwdPrefix == "" {
			a.fwdPrefix = fwdPrefix
		}
		if replyContext != "" && a.replyContext == "" {
			a.replyContext = replyContext
		}
		if replyPhotoPath != "" && a.replyPhotoPath == "" {
			a.replyPhotoPath = replyPhotoPath
		}
		a.timer.Stop()
	} else {
		a = &album{
			chatID: m.chatID, userID: m.userID, username: m.username, messageID: m.messageID,
			caption: caption, fwdPrefix: fwdPrefix, replyContext: replyContext, replyPhotoPath: replyPhotoPath,
			isDocumentGroup: item.isDocument, isGroup: isGroup, topicID: m.topicID,
		}
		if item.imagePath != "" {
			a.imagePaths = []string{item.imagePath}
		}
		if item.file != nil {
			a.filePaths = []fileAttachment{*item.file}
		}
		if item.failedFile != nil {
			a.failedFiles = []failedFileDownload{*item.failedFile}
		}
		b.media.albums[id] = a
	}
	a.timer = time.AfterFunc(mediaGroupDebounce, func() { b.flushAlbum(id, a) })
	if a.isDocumentGroup {
		b.logf("Buffered document for media_group %s, files=%d, images=%d", id, len(a.filePaths), len(a.imagePaths))
	} else {
		b.logf("Buffered photo for media_group %s, count=%d", id, len(a.imagePaths))
	}
}

// flushAlbum is flushMediaGroup.
func (b *Bot) flushAlbum(id string, a *album) {
	b.media.mu.Lock()
	if b.media.albums[id] != a {
		b.media.mu.Unlock()
		return
	}
	delete(b.media.albums, id)
	paths := append([]string(nil), a.imagePaths...)
	files := append([]fileAttachment(nil), a.filePaths...)
	failed := append([]failedFileDownload(nil), a.failedFiles...)
	isDocGroup := a.isDocumentGroup
	rawCaption := a.caption
	fwdPrefix := a.fwdPrefix
	replyContext := a.replyContext
	replyPhotoPath := a.replyPhotoPath
	b.media.mu.Unlock()

	var all []string
	if replyPhotoPath != "" {
		all = append(all, replyPhotoPath)
	}
	all = append(all, paths...)

	if !isDocGroup {
		n := jsonx.FormatNumber(float64(len(paths)))
		caption := or2(rawCaption, "User sent "+n+" photos")
		if fwdPrefix != "" {
			caption = fwdPrefix + " " + caption
		}
		if replyContext != "" {
			caption = replyContext + " " + caption
		}
		if !a.isGroup {
			from := a.username
			if from == "" {
				from = jsonx.FormatNumber(float64(a.userID))
			}
			b.s.chatLog(obj("chatId", float64(a.chatID), "from", from, "text", jsonx.TrimJS("[album: "+n+" photos] "+rawCaption),
				"isBot", false, "timestamp", float64(nowMS()), "messageId", optF(a.messageID), "userId", float64(a.userID), "username", nilIfEmpty(a.username)))
		}
		b.logf("Flushing media_group %s: %d images", id, len(all))
		b.deliver(inboundMessage{chatID: a.chatID, userID: a.userID, text: caption, username: a.username, messageID: a.messageID, imagePaths: all, topicID: a.topicID})
		return
	}

	if len(paths) == 0 && len(files) == 0 {
		if rawCaption != "" {
			failNotes := make([]string, len(failed))
			for i, ff := range failed {
				failNotes[i] = "[Failed to download file " + ff.name + ": " + ff.reason + "]"
			}
			text := rawCaption + "\n\n" + strings.Join(failNotes, "\n")
			if fwdPrefix != "" {
				text = fwdPrefix + " " + text
			}
			if replyContext != "" {
				text = replyContext + " " + text
			}
			b.deliver(inboundMessage{chatID: a.chatID, userID: a.userID, text: text, username: a.username, messageID: a.messageID, imagePaths: all, topicID: a.topicID})
		} else if len(failed) == 1 {
			b.notifyDownloadError(a.chatID, a.messageID, a.topicID, `❌ Failed to download file "`+failed[0].name+`": `+failed[0].reason)
		} else if len(failed) > 1 {
			lines := make([]string, len(failed))
			for i, ff := range failed {
				lines[i] = "- " + ff.name + ": " + ff.reason
			}
			b.notifyDownloadError(a.chatID, a.messageID, a.topicID, "❌ Failed to download "+jsonx.FormatNumber(float64(len(failed)))+" files:\n"+strings.Join(lines, "\n"))
		}
		return
	}

	var notes []string
	for _, f := range files {
		notes = append(notes, "[User sent a file: "+f.name+", saved to: "+f.path+"]")
	}
	for _, ff := range failed {
		notes = append(notes, "[Failed to download file "+ff.name+": "+ff.reason+"]")
	}
	var text string
	if len(notes) > 0 {
		if rawCaption != "" {
			text = rawCaption + "\n\n" + strings.Join(notes, "\n")
		} else {
			text = strings.Join(notes, "\n")
		}
	} else {
		n := jsonx.FormatNumber(float64(len(paths)))
		text = or2(rawCaption, "User sent "+n+" image files")
	}
	if fwdPrefix != "" {
		text = fwdPrefix + " " + text
	}
	if replyContext != "" {
		text = replyContext + " " + text
	}
	if !a.isGroup {
		from := a.username
		if from == "" {
			from = jsonx.FormatNumber(float64(a.userID))
		}
		total := jsonx.FormatNumber(float64(len(paths) + len(files)))
		b.s.chatLog(obj("chatId", float64(a.chatID), "from", from, "text", jsonx.TrimJS("[album: "+total+" files] "+rawCaption),
			"isBot", false, "timestamp", float64(nowMS()), "messageId", optF(a.messageID), "userId", float64(a.userID), "username", nilIfEmpty(a.username)))
	}
	b.logf("Flushing media_group %s: %d images, %d files", id, len(all), len(files))
	b.deliver(inboundMessage{
		chatID: a.chatID, userID: a.userID, text: text, username: a.username, messageID: a.messageID,
		imagePaths: all, filePaths: files, topicID: a.topicID,
	})
}

// deliver is onMessage: the `message` op's handler, on its own.
func (b *Bot) deliver(m inboundMessage) {
	if b.deliverHook != nil {
		b.deliverHook(m)
		return
	}
	go func() {
		defer func() {
			if p := recover(); p != nil {
				b.logf("message handler panic: %v", p)
			}
		}()
		b.handleMessage(m)
	}()
}

// voiceFileID is msg.voice?.file_id || msg.audio?.file_id; ok is false
// for a truthy one that is not a string.
func voiceFileID(msg any) (string, bool) {
	for _, k := range []string{"voice", "audio"} {
		v := get(msg, k, "file_id")
		if !jsTruthy(v) {
			continue
		}
		s, ok := v.(string)
		return s, ok
	}
	return "", true
}

// optStrNull is a string-or-null argument ("" for null or absent).
func optStrNull(o *jsonx.Object, key string) (string, bool) {
	v := o.Val(key)
	if v == nil {
		return "", true
	}
	s, ok := v.(string)
	return s, ok
}

// numField is an optional integer field (0 absent).
func numField(o any, key string) (int64, bool) {
	v, present := getP(o, key)
	if !present || v == nil {
		return 0, true
	}
	f, ok := v.(float64)
	if !ok || f != float64(int64(f)) {
		return 0, false
	}
	return int64(f), true
}

func or2(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// optF is opt as a JS number (0: undefined).
func optF(n int64) any {
	if n == 0 {
		return nil
	}
	return float64(n)
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
