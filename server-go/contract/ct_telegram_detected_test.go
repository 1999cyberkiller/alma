//go:build contract

package contract

import (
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

// emitDetected's voice and text branches (server-go/PLAN.md "Telegram
// emitDetected's text and voice branches"): after a group photo the
// classifier answers NO for, a text message and a voice message replying
// to it are answered YES. The text turn carries the reply photo and the
// chat's recent photos (collectRecentGroupImages: seeded files test the
// window, the extensions, the sort and the last five); the voice turn's
// text is the reply context (whisper is off, so no transcription).
func TestCtTelegramUpdatesDetectedText(t *testing.T) {
	const (
		group  = -100951
		member = 9502
		token  = "661:ct-upd-dtext"
	)
	pre := newClient(t)
	home := ctSandboxHome(t, pre)
	cfg := filepath.Join(home, ".config", "astra-app")
	groups := filepath.Join(cfg, "groups")
	gmedia := filepath.Join(groups, "media")
	statePath := filepath.Join(groups, "state.json")
	dirs := []string{gmedia, filepath.Join(cfg, "chats", "media")}
	time.Sleep(2500 * time.Millisecond)
	gsPath := filepath.Join(cfg, "group-settings.json")
	oldState, stateErr := os.ReadFile(statePath)
	oldGS, gsErr := os.ReadFile(gsPath)

	// The chat's earlier photos: six recent ones (the newest five are
	// kept, beside the new photo), one too old, a .gif, a name without a
	// timestamp and another chat's.
	if err := os.MkdirAll(gmedia, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	var seeds []string
	seed := func(name, data string) {
		p := filepath.Join(gmedia, name)
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		seeds = append(seeds, p)
	}
	for i := 0; i < 6; i++ {
		ext := []string{"jpg", "jpeg", "PNG"}[i%3]
		seed(fmt.Sprintf("%d_photo_%d.s%d.%s", group, now-30_000+int64(i)*1000, i, ext), fmt.Sprintf("seed %d", i))
	}
	seed(fmt.Sprintf("%d_photo_%d.old.jpg", group, now-200_000), "seed old")
	seed(fmt.Sprintf("%d_photo_%d.gif", group, now-20_000), "seed gif")
	seed(fmt.Sprintf("%d_photo_none.jpg", group), "seed none")
	seed(fmt.Sprintf("%d_photo_%d.jpg", group-1, now-20_000), "seed other chat")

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
		for _, p := range seeds {
			_ = os.Remove(p)
		}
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
	if err := os.WriteFile(gsPath, []byte(`{"defaults":{"randomBoostRate":0}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ctPatchSettingsUndo(t, pre, map[string]any{"whisper": map[string]any{"enabled": false}})

	llm := ctLLM(t)
	has := func(s string) func(*mockllm.Request) bool {
		return func(r *mockllm.Request) bool { return strings.Contains(string(r.Body), s) }
	}
	detect := has(`Answer ONLY \"YES\" or \"NO\"`)
	ask := has("ct-dtext-ask")
	llm.On(func(r *mockllm.Request) bool { return detect(r) && ask(r) }, mockllm.Reply{Text: "YES"})
	llm.On(detect, mockllm.Reply{Text: "NO"})
	llm.On(has(`Reply with ONLY \"YES\" or \"NO\"`), mockllm.Reply{Text: "NO"})
	llm.On(has("single emoji reaction"), mockllm.Reply{Text: "none"})
	llm.On(has("SINGLE emoji"), mockllm.Reply{Text: "none"})
	llm.On(has("chat conversation sentiment"), mockllm.Reply{Text: "neutral | 5 | ok"})
	// Distinct replies (MessageBridge drops a reply equal to the last one):
	// the second turn has the first in its thread.
	llm.On(func(r *mockllm.Request) bool {
		msgs, _ := r.JSON["messages"].([]any)
		return r.IsGeneration() && r.Stream && len(msgs) > 2
	}, mockllm.Reply{Text: "ct-dtext heard it"})
	llm.On(func(r *mockllm.Request) bool { return r.IsGeneration() && r.Stream }, mockllm.Reply{Text: "ct-dtext the red one"})

	_, model := ctProvider(t, pre, llm, "custom")
	mcToolModel(t, pre, model)
	h := newTGUpdates(t, token, 998, []any{"1"}, map[string]any{"defaultModel": model})
	h.m.on("POST", h.api+"/getUserProfilePhotos", tgOKJSON(map[string]any{"total_count": 0, "photos": []any{}}))
	h.m.on("POST", h.api+"/getChatMember", tgOKJSON(map[string]any{"status": "member", "user": map[string]any{"id": member, "is_bot": false, "first_name": "Ida"}}))
	h.m.on("POST", h.api+"/getChat", tgOKJSON(map[string]any{"id": group, "type": "group", "title": "CT DText"}))
	files := map[string]string{"dp-1": "photos/d1.jpg", "dvo-1": "voice/d2.oga"}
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

	from := map[string]any{"id": member, "is_bot": false, "first_name": "Ida", "username": "ct_ida"}
	chat := map[string]any{"id": group, "type": "group", "title": "CT DText"}
	msg := func(id int, extra map[string]any) map[string]any {
		m := map[string]any{"message_id": id, "date": 1, "chat": chat, "from": from}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	first := msg(61, map[string]any{"photo": []any{map[string]any{"file_id": "dp-1-small", "width": 90, "height": 90}, map[string]any{"file_id": "dp-1", "width": 800, "height": 800}}, "caption": "ct-dtext-hist harbour"})
	h.sends("hist-photo", 0, 2500*time.Millisecond, suffixes, h.update("message", first))
	h.sends("ask-text", 1, 3*time.Second, suffixes, h.update("message", msg(62, map[string]any{
		"text": "ct-dtext-ask which boat is ours?", "reply_to_message": first})))
	h.sends("ask-voice", 1, 3*time.Second, suffixes, h.update("message", msg(63, map[string]any{
		"voice": map[string]any{"file_id": "dvo-1", "file_unique_id": "udvo", "duration": 3, "mime_type": "audio/ogg"},
		"caption": "ct-dtext-ask listen", "reply_to_message": first})))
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
		// Not tgMessagePart: the images' order is deterministic here (the
		// reply photo, then the recent ones in collectRecentGroupImages's sort).
		text = tgAttachHash.ReplaceAllString(tgSentAtRe.ReplaceAllString(mask(text), ""), "attachments/<hash>/")
		h.record(fmt.Sprintf("turn %d text %q", n, text))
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
	h.golden("telegram-updates-detectedtext.golden.txt")

	inGo := tgSliceInGo("ALMA_NODE_TG_DETECTEDTEXT") && tgSliceInGo("ALMA_NODE_TG_GROUPMEDIA") && tgSliceInGo("ALMA_NODE_TG_MEDIA")
	for _, c := range []struct {
		re   string
		want int
	}{{`\[TelegramBrain\] detected text taken in Go: message 62\b`, 1}, {`\[TelegramBrain\] detected voice taken in Go: message 63\b`, 1}} {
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
