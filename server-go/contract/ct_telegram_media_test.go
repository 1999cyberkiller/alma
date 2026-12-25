//go:build contract

package contract

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// Slice 5 of "Telegram handleUpdate in Go" (server-go/PLAN.md): the
// private chat logs, then media download and hand-off.

// tgOKJSON answers a Bot API call with {ok:true, result}.
func tgOKJSON(result any) func(http.ResponseWriter, *http.Request, string) {
	return func(w http.ResponseWriter, _ *http.Request, _ string) {
		ctAuthWrite(w, 200, map[string]any{"ok": true, "result": result})
	}
}

// sends delivers batch and records the requests whose path ends in one of
// suffixes (sorted), once want of them came and nothing more for a moment.
func (h *tgUpdates) sends(label string, want int, quietFor time.Duration, suffixes []string, batch ...any) {
	h.t.Helper()
	h.batches <- batch
	var got []string
	deadline := time.Now().Add(30 * time.Second)
	quiet := time.Now()
	for {
		for _, q := range h.m.take() {
			for _, s := range suffixes {
				if strings.HasSuffix(q.Path, s) {
					got = append(got, h.norm(q.String()))
					quiet = time.Now()
					break
				}
			}
		}
		if len(got) >= want && time.Since(quiet) > quietFor {
			break
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("%s: %d of %d requests: %v", label, len(got), want, got)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(got) != want {
		h.t.Errorf("%s: %d requests, want %d", label, len(got), want)
	}
	sort.Strings(got) // one batch's updates are handled concurrently
	for _, g := range got {
		h.record(label + " > " + g)
	}
	if len(got) == 0 {
		h.record(label + " > (nothing)")
	}
}

var tgClockRe = regexp.MustCompile(`^\[\d\d:\d\d:\d\d\]`)

// logFiles records each <dir>/<prefix>_<date>.log line, clocks and dates masked.
func (h *tgUpdates) logFiles(label, dir, prefix string, mask func(string) string) {
	h.t.Helper()
	names, _ := filepath.Glob(filepath.Join(dir, prefix+"_*.log"))
	sort.Strings(names)
	if len(names) == 0 {
		h.record(label + " (no file)")
	}
	for _, n := range names {
		data, err := os.ReadFile(n)
		if err != nil {
			h.t.Fatal(err)
		}
		base := regexp.MustCompile(`_\d{4}-\d\d-\d\d\.log$`).ReplaceAllString(filepath.Base(n), "_<date>.log")
		for _, l := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
			l = tgClockRe.ReplaceAllString(l, "[hh:mm:ss]")
			if mask != nil {
				l = mask(l)
			}
			h.record(label + " " + base + " " + l)
		}
	}
}

// Slice 5a, the private chat logs: a private text and the bot's reply are
// appended to chats/<chat>_<date>.log (in Go mode by Go, the file's only
// writer); a group message and its reply go to the group's log, not there.
func TestCtTelegramUpdatesChatLog(t *testing.T) {
	const (
		private = 9301
		group   = -100931
		member  = 9302
	)
	pre := newClient(t)
	home := ctSandboxHome(t, pre)
	cfg := filepath.Join(home, ".config", "astra-app")
	chats := filepath.Join(cfg, "chats")
	groups := filepath.Join(cfg, "groups")
	time.Sleep(2500 * time.Millisecond)
	clean := func() {
		for _, g := range []string{filepath.Join(chats, fmt.Sprintf("%d_*.log", private)), filepath.Join(chats, fmt.Sprintf("%d_*.log", group)), filepath.Join(groups, fmt.Sprintf("%d_*.log", group))} {
			names, _ := filepath.Glob(g)
			for _, n := range names {
				_ = os.Remove(n)
			}
		}
	}
	clean()
	t.Cleanup(clean)

	llm := ctLLM(t)
	has := func(s string) func(*mockllm.Request) bool {
		return func(r *mockllm.Request) bool { return strings.Contains(string(r.Body), s) }
	}
	llm.On(has(`Answer ONLY \"YES\" or \"NO\"`), mockllm.Reply{Text: "NO"})
	llm.On(has(`Reply with ONLY \"YES\" or \"NO\"`), mockllm.Reply{Text: "NO"})
	llm.On(has("single emoji reaction"), mockllm.Reply{Text: "none"})
	llm.On(has("SINGLE emoji"), mockllm.Reply{Text: "none"})
	llm.On(has("chat conversation sentiment"), mockllm.Reply{Text: "neutral | 5 | ok"})
	llm.On(tfStream("ct-chatlog-dm"), mockllm.Reply{Text: "ct-chatlog dm reply\nline two"})
	llm.On(tfStream("ct-chatlog-group"), mockllm.Reply{Text: "ct-chatlog group reply"})

	_, model := ctProvider(t, pre, llm, "custom")
	h := newTGUpdates(t, "658:ct-upd-chatlog", 995, []any{fmt.Sprint(private)}, map[string]any{"defaultModel": model})
	h.m.on("POST", h.api+"/getUserProfilePhotos", tgOKJSON(map[string]any{"total_count": 0, "photos": []any{}}))
	h.m.on("POST", h.api+"/getChatMember", tgOKJSON(map[string]any{"status": "member", "user": map[string]any{"id": member, "is_bot": false, "first_name": "Member"}}))
	h.m.on("POST", h.api+"/getChat", tgOKJSON(map[string]any{"id": group, "type": "group", "title": "CT ChatLog"}))

	h.sends("dm", 1, 3*time.Second, []string{"/sendMessage"}, h.update("message", map[string]any{
		"message_id": 31, "date": 1, "text": "ct-chatlog-dm hello\nsecond line",
		"chat": map[string]any{"id": private, "type": "private"},
		"from": map[string]any{"id": private, "is_bot": false, "first_name": "Dee", "username": "ct_dee"},
	}))
	h.sends("group", 1, 3*time.Second, []string{"/sendMessage"}, h.update("message", map[string]any{
		"message_id": 32, "date": 1, "text": "alma ct-chatlog-group what now",
		"chat": map[string]any{"id": group, "type": "group", "title": "CT ChatLog"},
		"from": map[string]any{"id": member, "is_bot": false, "first_name": "Member", "username": "ct_member"},
	}))
	time.Sleep(time.Second)
	h.logFiles("chats", chats, fmt.Sprint(private), nil)
	h.logFiles("chats", chats, fmt.Sprint(group), nil)
	h.logFiles("groups", groups, fmt.Sprint(group), nil)
	h.golden("telegram-updates-chatlog.golden.txt")

	n := tgLogCount(t, regexp.MustCompile(fmt.Sprintf(`\[TelegramBrain\] chat log written in Go: %d_`, private)))
	want := 0
	if tgSliceInGo("ALMA_NODE_TG_CHATLOG") {
		want = 1
	}
	if n >= 0 && n != want {
		t.Errorf("%d chat log files written in Go, want %d", n, want)
	}
}

// tgLastUser is a generation request's last user message: its text parts
// and, for each data: URL in it, the media type and the decoded bytes.
func tgLastUser(r mockllm.Request) (text string, files []string) {
	msgs, _ := r.JSON["messages"].([]any)
	for i := len(msgs) - 1; i >= 0; i-- {
		m, _ := msgs[i].(map[string]any)
		if m["role"] != "user" {
			continue
		}
		var walk func(v any)
		walk = func(v any) {
			switch x := v.(type) {
			case string:
				if rest, ok := strings.CutPrefix(x, "data:"); ok {
					mt, b64, _ := strings.Cut(rest, ";base64,")
					raw, err := base64.StdEncoding.DecodeString(b64)
					if err != nil {
						raw = []byte("(not base64)")
					}
					files = append(files, mt+" "+string(raw))
				}
			case []any:
				for _, e := range x {
					walk(e)
				}
			case map[string]any:
				for _, e := range x {
					walk(e)
				}
			}
		}
		walk(m["content"])
		sort.Strings(files)
		return r.LastUserText(), files
	}
	return "", nil
}

var (
	tgSentAtRe   = regexp.MustCompile(`(?s)^.*\[Message sent-at: [^\n]*\]\n`)
	tgAttachHash = regexp.MustCompile(`attachments/[0-9a-f]{16}/`)
	tgAttachedRe = regexp.MustCompile("^(.*Attached image files saved at: )(`[^`]*`(?:, `[^`]*`)*)(.*)$")
	tgBacktickRe = regexp.MustCompile("`[^`]*`")
)

// tgMessagePart is a turn's user text after its context and sent-at
// stamp, the attachment hashes masked and the album's paths sorted (a
// batch's photos are downloaded concurrently).
func tgMessagePart(text string) string {
	text = tgSentAtRe.ReplaceAllString(text, "")
	text = tgAttachHash.ReplaceAllString(text, "attachments/<hash>/")
	lines := strings.Split(text, "\n")
	var att []int
	for i, l := range lines {
		if m := tgAttachedRe.FindStringSubmatch(l); m != nil {
			items := tgBacktickRe.FindAllString(m[2], -1)
			sort.Strings(items)
			lines[i] = m[1] + strings.Join(items, ", ") + m[3]
		}
		if strings.HasPrefix(l, "[Attachment saved:") {
			att = append(att, i)
		}
	}
	sorted := make([]string, len(att))
	for j, i := range att {
		sorted[j] = lines[i]
	}
	sort.Strings(sorted)
	for j, i := range att {
		lines[i] = sorted[j]
	}
	return strings.Join(lines, "\n")
}

// Slice 5b, private media: Go downloads (getFile, then the file from the
// Bot API's file host) under Node's names, builds the text, writes the chat
// log and hands the message to the brain. A single photo, a two-photo
// album, a video, an image document and a text document, a sticker, and a
// voice message replying to a photo (its text is the reply context, so no
// transcription).
func TestCtTelegramUpdatesMedia(t *testing.T) {
	const (
		private = 9311
		token   = "659:ct-upd-media"
	)
	pre := newClient(t)
	home := ctSandboxHome(t, pre)
	cfg := filepath.Join(home, ".config", "astra-app")
	chats := filepath.Join(cfg, "chats")
	media := filepath.Join(chats, "media")
	time.Sleep(2500 * time.Millisecond)
	before := map[string]bool{}
	if names, err := os.ReadDir(media); err == nil {
		for _, n := range names {
			before[n.Name()] = true
		}
	}
	clean := func() {
		names, _ := filepath.Glob(filepath.Join(chats, fmt.Sprintf("%d_*.log", private)))
		for _, n := range names {
			_ = os.Remove(n)
		}
	}
	clean()
	t.Cleanup(clean)

	llm := ctLLM(t)
	has := func(s string) func(*mockllm.Request) bool {
		return func(r *mockllm.Request) bool { return strings.Contains(string(r.Body), s) }
	}
	llm.On(has(`Answer ONLY \"YES\" or \"NO\"`), mockllm.Reply{Text: "NO"})
	llm.On(has(`Reply with ONLY \"YES\" or \"NO\"`), mockllm.Reply{Text: "NO"})
	llm.On(has("single emoji reaction"), mockllm.Reply{Text: "none"})
	llm.On(has("SINGLE emoji"), mockllm.Reply{Text: "none"})
	llm.On(has("chat conversation sentiment"), mockllm.Reply{Text: "neutral | 5 | ok"})
	// A reply each (MessageBridge drops a repeated text to the same chat).
	for i := 1; i <= 7; i++ {
		llm.Once(func(r *mockllm.Request) bool { return r.IsGeneration() && r.Stream }, mockllm.Reply{Text: fmt.Sprintf("ct-media seen %d", i)})
	}

	_, model := ctProvider(t, pre, llm, "custom")
	h := newTGUpdates(t, token, 996, []any{fmt.Sprint(private)}, map[string]any{"defaultModel": model})
	h.m.on("POST", h.api+"/getUserProfilePhotos", tgOKJSON(map[string]any{"total_count": 0, "photos": []any{}}))
	h.m.on("POST", h.api+"/getStickerSet", tgOKJSON(map[string]any{"name": "ct_media_set", "title": "CT", "stickers": []any{}}))
	files := map[string]string{
		"ph-1": "photos/file_1.jpg", "ph-2": "photos/file_2.png", "ph-3": "photos/file_3.jpg",
		"vid-1": "videos/file_4.mov", "doc-1": "documents/file_5.PNG", "doc-2": "documents/file_6.txt",
		"st-1": "stickers/file_7.webp", "reply-big": "photos/file_8.jpg",
	}
	h.m.on("POST", h.api+"/getFile", func(w http.ResponseWriter, _ *http.Request, body string) {
		var b struct {
			FileID string `json:"file_id"`
		}
		_ = json.Unmarshal([]byte(body), &b)
		p, ok := files[b.FileID]
		if !ok {
			ctAuthWrite(w, 200, map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: invalid file_id"})
			return
		}
		ctAuthWrite(w, 200, map[string]any{"ok": true, "result": map[string]any{"file_id": b.FileID, "file_unique_id": "u" + b.FileID, "file_size": 9, "file_path": p}})
	})
	fileHost := "/api.telegram.org/file/bot" + token + "/"
	var exts []string
	for _, p := range files {
		p := p
		h.m.on("GET", fileHost+p, func(w http.ResponseWriter, _ *http.Request, _ string) {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("bytes of " + p))
		})
		exts = append(exts, p)
	}
	suffixes := append([]string{"/getFile", "/sendMessage"}, exts...)

	from := map[string]any{"id": private, "is_bot": false, "first_name": "Mia", "username": "ct_mia"}
	chat := map[string]any{"id": private, "type": "private"}
	msg := func(id int, extra map[string]any) map[string]any {
		m := map[string]any{"message_id": id, "date": 1, "chat": chat, "from": from}
		for k, v := range extra {
			m[k] = v
		}
		return h.update("message", m)
	}
	photo := func(id string) []any {
		return []any{map[string]any{"file_id": id + "-small", "width": 90, "height": 90}, map[string]any{"file_id": id, "width": 800, "height": 800}}
	}

	h.sends("photo", 3, 3*time.Second, suffixes, msg(41, map[string]any{"photo": photo("ph-1"), "caption": "  ct-media-photo look  "}))
	h.sends("album", 5, 3*time.Second, suffixes,
		msg(42, map[string]any{"photo": photo("ph-2"), "media_group_id": "ct-album-1", "caption": "ct-media-album pair"}),
		msg(43, map[string]any{"photo": photo("ph-3"), "media_group_id": "ct-album-1"}))
	h.sends("video", 3, 3*time.Second, suffixes, msg(44, map[string]any{
		"video":   map[string]any{"file_id": "vid-1", "file_unique_id": "uv", "width": 1, "height": 1, "duration": 2, "mime_type": "video/quicktime"},
		"caption": "ct-media-video clip"}))
	h.sends("doc-image", 3, 3*time.Second, suffixes, msg(45, map[string]any{
		"document": map[string]any{"file_id": "doc-1", "file_unique_id": "ud1", "file_name": "pic.PNG", "mime_type": "image/png"}}))
	h.sends("doc-text", 3, 3*time.Second, suffixes, msg(46, map[string]any{
		"document": map[string]any{"file_id": "doc-2", "file_unique_id": "ud2", "file_name": "notes.txt", "mime_type": "text/plain"},
		"caption":  "ct-media-doc read this"}))
	h.sends("sticker", 3, 3*time.Second, suffixes, msg(47, map[string]any{
		"sticker": map[string]any{"file_id": "st-1", "file_unique_id": "us", "type": "regular", "width": 512, "height": 512,
			"is_animated": false, "is_video": false, "emoji": "😀", "set_name": "ct_media_set"}}))
	h.sends("voice", 3, 3*time.Second, suffixes, msg(48, map[string]any{
		"voice": map[string]any{"file_id": "voice-1", "file_unique_id": "uvo", "duration": 3, "mime_type": "audio/ogg"},
		"reply_to_message": map[string]any{"message_id": 40, "date": 1, "chat": chat, "from": from,
			"photo": photo("reply-big"), "caption": "ct-media earlier shot"}}))
	time.Sleep(time.Second)

	msRe := regexp.MustCompile(`\d{13}`)
	mask := func(s string) string { return msRe.ReplaceAllString(strings.ReplaceAll(s, home, "~"), "<ms>") }
	n := 0
	for _, r := range llm.Requests() {
		if !r.IsGeneration() || !r.Stream {
			continue
		}
		n++
		text, fs := tgLastUser(r)
		h.record(fmt.Sprintf("turn %d text %q", n, tgMessagePart(mask(text))))
		for _, f := range fs {
			h.record(fmt.Sprintf("turn %d file %s", n, mask(f)))
		}
	}
	// The album is filed under the photo downloaded first (Node handles a
	// batch's updates concurrently).
	albumRe := regexp.MustCompile(`\[msg:4[23]\](.*\[album: )`)
	h.logFiles("chats", chats, fmt.Sprint(private), func(l string) string { return albumRe.ReplaceAllString(mask(l), "[msg:42|43]$1") })
	var saved []string
	if names, err := os.ReadDir(media); err == nil {
		for _, e := range names {
			if before[e.Name()] {
				continue
			}
			data, _ := os.ReadFile(filepath.Join(media, e.Name()))
			saved = append(saved, mask(e.Name())+" "+string(data))
		}
	}
	sort.Strings(saved)
	for _, s := range saved {
		h.record("saved " + s)
	}
	h.golden("telegram-updates-media.golden.txt")

	got := tgLogCount(t, regexp.MustCompile(`\[TelegramBrain\] media taken in Go: message 4[1-8]\b`))
	want := 0
	if tgSliceInGo("ALMA_NODE_TG_MEDIA") {
		want = 8
	}
	if got >= 0 && got != want {
		t.Errorf("%d media messages taken in Go, want %d", got, want)
	}
}

// Slice 5c, group media: the history text of a group photo, document,
// video, voice message and sticker (Go downloads under Node's
// <chat>_<kind>_<ms> names in groups/media; the voice transcription stays
// Node's and is off here), then a photo the detection queue answers YES
// for, replying to the first photo: emitDetected's photo branch (the reply
// photo and the photo downloaded, the sender prefix and reply context).
func TestCtTelegramUpdatesGroupMedia(t *testing.T) {
	const (
		group  = -100941
		member = 9402
		token  = "660:ct-upd-gmedia"
	)
	pre := newClient(t)
	home := ctSandboxHome(t, pre)
	cfg := filepath.Join(home, ".config", "astra-app")
	groups := filepath.Join(cfg, "groups")
	statePath := filepath.Join(groups, "state.json")
	dirs := []string{filepath.Join(groups, "media"), filepath.Join(cfg, "chats", "media")}
	time.Sleep(2500 * time.Millisecond)
	gsPath := filepath.Join(cfg, "group-settings.json")
	oldState, stateErr := os.ReadFile(statePath)
	oldGS, gsErr := os.ReadFile(gsPath)
	before := map[string]bool{}
	for _, d := range dirs {
		names, _ := os.ReadDir(d)
		for _, n := range names {
			before[filepath.Join(d, n.Name())] = true
		}
	}
	clean := func() {
		names, _ := filepath.Glob(filepath.Join(groups, fmt.Sprintf("%d_*.log", group)))
		for _, n := range names {
			_ = os.Remove(n)
		}
	}
	clean()
	t.Cleanup(func() {
		clean()
		time.Sleep(2500 * time.Millisecond)
		for _, f := range []struct {
			path string
			data []byte
			err  error
		}{{statePath, oldState, stateErr}, {gsPath, oldGS, gsErr}} {
			if f.err == nil {
				_ = os.WriteFile(f.path, f.data, 0o644)
			} else {
				_ = os.Remove(f.path)
			}
		}
	})
	// No random participation boost: the classifier alone decides.
	if err := os.WriteFile(gsPath, []byte(`{"defaults":{"randomBoostRate":0}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ctPatchSettingsUndo(t, pre, map[string]any{"whisper": map[string]any{"enabled": false}})

	llm := ctLLM(t)
	has := func(s string) func(*mockllm.Request) bool {
		return func(r *mockllm.Request) bool { return strings.Contains(string(r.Body), s) }
	}
	detect := has(`Answer ONLY \"YES\" or \"NO\"`)
	ask := has("ct-gmedia-ask")
	llm.On(func(r *mockllm.Request) bool { return detect(r) && ask(r) }, mockllm.Reply{Text: "YES"})
	llm.On(detect, mockllm.Reply{Text: "NO"})
	llm.On(has(`Reply with ONLY \"YES\" or \"NO\"`), mockllm.Reply{Text: "NO"})
	llm.On(has("single emoji reaction"), mockllm.Reply{Text: "none"})
	llm.On(has("SINGLE emoji"), mockllm.Reply{Text: "none"})
	llm.On(has("chat conversation sentiment"), mockllm.Reply{Text: "neutral | 5 | ok"})
	llm.On(func(r *mockllm.Request) bool { return r.IsGeneration() && r.Stream }, mockllm.Reply{Text: "ct-gmedia seen it"})

	_, model := ctProvider(t, pre, llm, "custom")
	mcToolModel(t, pre, model)
	h := newTGUpdates(t, token, 997, []any{"1"}, map[string]any{"defaultModel": model})
	h.m.on("POST", h.api+"/getUserProfilePhotos", tgOKJSON(map[string]any{"total_count": 0, "photos": []any{}}))
	h.m.on("POST", h.api+"/getStickerSet", tgOKJSON(map[string]any{"name": "ct_gm_set", "title": "CT", "stickers": []any{}}))
	h.m.on("POST", h.api+"/getChatMember", tgOKJSON(map[string]any{"status": "member", "user": map[string]any{"id": member, "is_bot": false, "first_name": "Gus"}}))
	h.m.on("POST", h.api+"/getChat", tgOKJSON(map[string]any{"id": group, "type": "group", "title": "CT GMedia"}))
	files := map[string]string{
		"gp-1": "photos/g1.jpg", "gp-2": "photos/g2.png", "gd-1": "documents/g3.txt",
		"gv-1": "videos/g4.mp4", "gvo-1": "voice/g5.oga", "gs-1": "stickers/g6.webp",
	}
	h.m.on("POST", h.api+"/getFile", func(w http.ResponseWriter, _ *http.Request, body string) {
		var b struct {
			FileID string `json:"file_id"`
		}
		_ = json.Unmarshal([]byte(body), &b)
		p, ok := files[b.FileID]
		if !ok {
			ctAuthWrite(w, 200, map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: invalid file_id"})
			return
		}
		ctAuthWrite(w, 200, map[string]any{"ok": true, "result": map[string]any{"file_id": b.FileID, "file_unique_id": "u" + b.FileID, "file_size": 9, "file_path": p}})
	})
	fileHost := "/api.telegram.org/file/bot" + token + "/"
	for _, p := range files {
		p := p
		h.m.on("GET", fileHost+p, func(w http.ResponseWriter, _ *http.Request, _ string) {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte("bytes of " + p))
		})
	}
	suffixes := []string{"/sendMessage"}

	from := map[string]any{"id": member, "is_bot": false, "first_name": "Gus", "username": "ct_gus"}
	chat := map[string]any{"id": group, "type": "group", "title": "CT GMedia"}
	msg := func(id int, extra map[string]any) map[string]any {
		m := map[string]any{"message_id": id, "date": 1, "chat": chat, "from": from}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	photo := func(id string) []any {
		return []any{map[string]any{"file_id": id + "-small", "width": 90, "height": 90}, map[string]any{"file_id": id, "width": 800, "height": 800}}
	}
	first := msg(51, map[string]any{"photo": photo("gp-1"), "caption": "ct-gmedia-hist sunset"})
	h.sends("hist-photo", 0, 2500*time.Millisecond, suffixes, h.update("message", first))
	h.sends("hist-doc", 0, 2500*time.Millisecond, suffixes, h.update("message", msg(52, map[string]any{
		"document": map[string]any{"file_id": "gd-1", "file_unique_id": "ugd", "file_name": "notes.txt", "mime_type": "text/plain"}})))
	h.sends("hist-video", 0, 2500*time.Millisecond, suffixes, h.update("message", msg(53, map[string]any{
		"video": map[string]any{"file_id": "gv-1", "file_unique_id": "ugv", "width": 1, "height": 1, "duration": 2, "mime_type": "video/mp4"}})))
	h.sends("hist-voice", 0, 2500*time.Millisecond, suffixes, h.update("message", msg(54, map[string]any{
		"voice": map[string]any{"file_id": "gvo-1", "file_unique_id": "ugvo", "duration": 3, "mime_type": "audio/ogg"}})))
	h.sends("hist-sticker", 0, 2500*time.Millisecond, suffixes, h.update("message", msg(55, map[string]any{
		"sticker": map[string]any{"file_id": "gs-1", "file_unique_id": "ugs", "type": "regular", "width": 512, "height": 512,
			"is_animated": false, "is_video": false, "emoji": "🌅", "set_name": "ct_gm_set"}})))
	h.sends("ask-photo", 1, 3*time.Second, suffixes, h.update("message", msg(56, map[string]any{
		"photo": photo("gp-2"), "caption": "ct-gmedia-ask what is this", "reply_to_message": first})))
	time.Sleep(time.Second)

	msRe := regexp.MustCompile(`\d{13}`)
	clock := regexp.MustCompile(`\[\d\d:\d\d\] `)
	mask := func(s string) string { return msRe.ReplaceAllString(strings.ReplaceAll(s, home, "~"), "<ms>") }
	n := 0
	for _, r := range llm.Requests() {
		if !r.IsGeneration() || !r.Stream {
			continue
		}
		n++
		if s, ok := tgBetween(r, "⚠️ RECENT GROUP CHAT HISTORY (READ", "---END HISTORY---"); ok {
			lines := strings.Split(s, "\n")
			for _, l := range lines[min(2, len(lines)):] {
				// The history cuts a long line by length, which the home
				// path changes: the hint is in the group log line.
				l, _, _ = strings.Cut(l, " [System hint")
				h.record(fmt.Sprintf("turn %d history %s", n, mask(clock.ReplaceAllString(l, "[hh:mm] "))))
			}
		}
		text, fs := tgLastUser(r)
		h.record(fmt.Sprintf("turn %d text %q", n, tgMessagePart(mask(text))))
		for _, f := range fs {
			h.record(fmt.Sprintf("turn %d file %s", n, mask(f)))
		}
	}
	h.logFiles("groups", groups, fmt.Sprint(group), mask)
	var saved []string
	for _, d := range dirs {
		names, _ := os.ReadDir(d)
		for _, e := range names {
			p := filepath.Join(d, e.Name())
			if before[p] {
				continue
			}
			data, _ := os.ReadFile(p)
			saved = append(saved, mask(p)+" "+string(data))
		}
	}
	sort.Strings(saved)
	for _, s := range saved {
		h.record("saved " + s)
	}
	h.golden("telegram-updates-groupmedia.golden.txt")

	inGo := tgSliceInGo("ALMA_NODE_TG_GROUPMEDIA") && tgSliceInGo("ALMA_NODE_TG_MEDIA")
	for _, c := range []struct {
		re   string
		want int
	}{{`\[TelegramBrain\] group media taken in Go: message 5[1-6]\b`, 6}, {`\[TelegramBrain\] detected media taken in Go: message 56\b`, 1}} {
		got := tgLogCount(t, regexp.MustCompile(c.re))
		want := 0
		if inGo {
			want = c.want
		}
		if got >= 0 && got != want {
			t.Errorf("%d lines %s, want %d", got, c.re, want)
		}
	}
}
