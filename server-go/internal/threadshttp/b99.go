package threadshttp

// B99: POST /api/threads/:threadId/send-voice — `astra-app send voice` into a
// GUI thread (server.ts sendThreadVoice): an audio file stored as a voice
// capsule (attachments.StoreVoiceNote), on a message of its own.
//
// Go checks every input and answers every refusal; with ALMA_GO_TURNS=1
// (BeginWrite set) it writes the capsule's row as send-document does.
// What stays Node's:
//   - `text` read out with the user's voice: the on-device TTS engines
//     run in Node (textToSpeech);
//   - a send while the thread generates: the capsule goes on Node's
//     in-flight reply (inflightAssistantMessages).

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/attachments"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// GroupB99 is the send-voice route's kill-switch name.
const GroupB99 = "threads-b99"

func registerB99(r *router.Registry, s *Service) {
	r.Handle(http.MethodPost, "/api/threads/:threadId/send-voice", GroupB99, true, s.sendVoice)
}

// jsSlice is s.slice(0, n) in UTF-16 units (a split pair keeps its lone half,
// which Go cannot hold: ok=false).
func jsSlice(s string, n int) (string, bool) {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s, true
	}
	if utf16.IsSurrogate(rune(u[n-1])) && n < len(u) && utf16.IsSurrogate(rune(u[n])) {
		return "", false
	}
	return string(utf16.Decode(u[:n])), true
}

func (s *Service) sendVoice(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	ctx := r.Context()
	if s.DataDir == "" {
		return httpx.ErrDefer
	}
	threadID := router.Param(r, "threadId")
	in, ok := jsonBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	str := func(k string) string {
		v, _ := in.Val(k).(string)
		return v
	}
	words := jsonx.TrimJS(str("text"))
	caption, ok := jsSlice(jsonx.TrimJS(str("caption")), 2000)
	if !ok {
		return httpx.ErrDefer
	}
	requested := ""
	if m := str("messageId"); jsonx.TrimJS(m) != "" {
		requested = m
	}
	found, err := s.threadFound(ctx, threadID)
	if err != nil {
		return httpx.ErrDefer
	}
	if !found {
		httpx.Error(w, r, http.StatusNotFound, "Thread not found")
		return nil
	}
	if words != "" {
		if jsLen(words) > 4000 {
			httpx.Error(w, r, http.StatusBadRequest, "text must be at most 4000 characters")
			return nil
		}
		return httpx.DeferBecause("send-voice: tts in Node") // read out by Node's on-device voice
	}
	filePath := str("filePath")
	if filePath == "" || strings.ContainsRune(filePath, 0) {
		httpx.Error(w, r, http.StatusBadRequest, "filePath or text required")
		return nil
	}
	if !filepath.IsAbs(filePath) {
		return httpx.ErrDefer // relative to Node's cwd
	}
	st, err := os.Stat(filePath)
	if err != nil {
		httpx.Error(w, r, http.StatusNotFound, "File not found: "+filePath)
		return nil
	}
	if !st.Mode().IsRegular() {
		httpx.Error(w, r, http.StatusBadRequest, "Not a file: "+filePath)
		return nil
	}
	if st.Size() > attachments.VoiceLimit {
		httpx.Error(w, r, http.StatusBadRequest, "Voice files are limited to 25 MB")
		return nil
	}
	// If Node owns the active turn, defer before converting/storing the audio
	// so Node does not repeat StoreVoiceNote; a Node-less Go turn stays here.
	if gen, err := s.generating(ctx, threadID); err != nil {
		return httpx.ErrDefer
	} else if gen && !s.ownsLiveDelivery(threadID) {
		if requested != "" && s.AwaitLiveRow != nil {
			s.AwaitLiveRow(ctx, threadID, requested)
		}
		return httpx.DeferBecause("send-voice: live turn not Go's")
	}
	b, err := os.ReadFile(filePath)
	if err != nil {
		return httpx.ErrDefer
	}
	base, ok := jsBasename(filePath)
	if !ok {
		return httpx.ErrDefer
	}
	stored, err := (&attachments.Service{DataDir: s.DataDir}).StoreVoiceNote(ctx, b, base)
	if err != nil {
		return httpx.ErrDefer
	}
	voice := stored.Normalize()
	if voice == nil {
		httpx.Error(w, r, http.StatusBadRequest, "Not an audio file")
		return nil
	}
	if found, err := s.threadFound(ctx, threadID); err != nil {
		return httpx.ErrDefer
	} else if !found {
		httpx.Error(w, r, http.StatusNotFound, "Thread not found")
		return nil
	}
	// Re-read generation ownership after StoreVoiceNote (matching Node).
	if gen, err := s.generating(ctx, threadID); err != nil {
		return httpx.ErrDefer
	} else if gen {
		targetID, handled, err := s.resolveLiveDelivery(w, r, threadID, requested, "send-voice")
		if err != nil || !handled {
			return err
		}
		if targetID == "" {
			return nil // 409 already written
		}
		return s.attachLiveMetadata(w, r, threadID, targetID, "Voice delivery message is unavailable", "send-voice", func(meta *jsonx.Object) error {
			meta.Set("voice", voice.Object())
			return nil
		})
	}
	if requested != "" {
		httpx.Error(w, r, http.StatusConflict, "File delivery turn is no longer active")
		return nil
	}
	if s.BeginWrite == nil || s.Node == nil {
		return httpx.ErrDefer
	}
	end, ok := s.BeginWrite(threadID)
	if !ok {
		return httpx.ErrDefer
	}
	defer end()
	parts := []any{}
	if caption != "" {
		p := jsonx.NewObject()
		p.Set("type", "text")
		p.Set("text", caption)
		parts = append(parts, p)
	}
	meta := jsonx.NewObject()
	meta.Set("voice", voice.Object())
	id, done := s.appendRow(ctx, threadID, parts, meta, "send-voice")
	if !done {
		return httpx.ErrDefer
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("messageId", id)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// jsBasename is Node's path.basename; ok=false on Windows, whose
// path.win32 rules this does not follow.
func jsBasename(p string) (string, bool) {
	if os.PathSeparator == '\\' {
		return "", false
	}
	end := len(p)
	for end > 0 && p[end-1] == '/' {
		end--
	}
	start := strings.LastIndexByte(p[:end], '/') + 1
	return p[start:end], true
}
