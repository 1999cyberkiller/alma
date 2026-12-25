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
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// G21c: a Discord reply's media (sendReplyMedia) — the file paths a reply
// names (an image, an OGG voice, an MP3 through ffmpeg or, failing that, as
// a file, a PDF), and tts.auto "smart": the tool model's VOICE / TEXT call
// (its prompt carries the channel's last lines) and, for VOICE, the
// on-device speech. Recorded: the bot's sends in order and the classifier
// requests; the VOICE reply's voice message (the suite's stand-in audio).
// Compared with testdata/discord-g21c-media.golden.txt, recorded
// from Node. In go mode with Go's own bot the media is Go's: no 'media'
// call reaches Node (ALMA_NODE_DC_REPLY_MEDIA=1 brings it back). Nothing
// reaches discord.com: REST is the auth mock, the gateway a loopback socket.
func TestCtDiscordG21cMedia(t *testing.T) {
	c := newClient(t)
	m := ctAuthServer(t)
	home := ctSandboxHome(t, c)
	gw := ctDiscordGateway(t)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")

	people := filepath.Join(home, ".config", "astra-app", "people")
	if err := os.MkdirAll(people, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(people, "Owner.md"), []byte("---\ndiscord_id: \"901\"\ndiscord_username: \"owner\"\n---\nDiscord user. First seen in Discord chat."), 0o644)
	os.WriteFile(filepath.Join(people, "Owner.avatar.discord.jpg"), []byte("jpg"), 0o644)

	dir := filepath.Join(home, "ctmedia")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{
		"ct-m.png": "\x89PNG\r\n\x1a\nct-m", "ct-m.ogg": "OggS ct-m voice", "ct-m.pdf": "%PDF-1.4 ct-m", "ct-m.mp3": "not really an mp3",
	} {
		os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644)
	}

	body := func(r *mockllm.Request) string { return string(r.Body) }
	isVoiceCall := func(r *mockllm.Request) bool { return strings.Contains(body(r), "VOICE or TEXT?") }
	// The classifiers first: their prompts quote the reply.
	llm.On(func(r *mockllm.Request) bool { return isVoiceCall(r) && strings.Contains(body(r), "ctm-voice") }, mockllm.Reply{Text: "VOICE."})
	llm.On(func(r *mockllm.Request) bool { return isVoiceCall(r) }, mockllm.Reply{Text: "TEXT"})
	llm.On(func(r *mockllm.Request) bool { return strings.Contains(body(r), `Reply with ONLY \"YES\" or \"NO\"`) }, mockllm.Reply{Text: "NO"})
	// A guild turn's context carries the earlier lines: later markers first.
	llm.On(mockllm.MatchUserText("ctm-3"), mockllm.Reply{Text: "Hello there, ctm-voice!"})
	llm.On(mockllm.MatchUserText("ctm-2"), mockllm.Reply{Text: "A plain answer, ctm-text."})
	llm.On(mockllm.MatchUserText("ctm-1"), mockllm.Reply{Text: fmt.Sprintf("Your files: %s/ct-m.png %s/ct-m.ogg %s/ct-m.pdf %s/ct-m.mp3 done.", dir, dir, dir, dir)})

	const api = "/discord.com/api/v10"
	const token = "ct-discord-g21c-media-token"
	m.json("GET", api+"/gateway/bot", 200, map[string]any{
		"url": gw.url, "shards": 1,
		"session_start_limit": map[string]any{"total": 1000, "remaining": 999, "reset_after": 14400000, "max_concurrency": 1},
	})
	var sendMu sync.Mutex
	sendN := 500
	m.on("POST", api+"/channels/700/messages", func(w http.ResponseWriter, _ *http.Request, _ string) {
		sendMu.Lock()
		sendN++
		id := sendN
		sendMu.Unlock()
		ctAuthWrite(w, 200, ctDiscordMessage(fmt.Sprint(id), ctDiscordBot, "sent"))
	})
	m.on("POST", api+"/channels/700/typing", func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(204) })

	norm := strings.NewReplacer(dir, "<dir>", home, "<home>")
	boundary := regexp.MustCompile(`formdata-undici-\d+`)
	sends := func() int { return m.hitCount("POST", api+"/channels/700/messages") }
	var lines []string
	seen := 0
	msgID := 150
	step := func(label, text string, want int) {
		t.Helper()
		before := sends()
		msgID++
		msg := ctDiscordMessage(fmt.Sprint(msgID), ctDiscordOwner, text)
		msg["mentions"] = []any{ctDiscordBot}
		gw.dispatch("MESSAGE_CREATE", msg)
		deadline := time.Now().Add(60 * time.Second)
		for sends() < before+want {
			if time.Now().After(deadline) {
				t.Fatalf("%s: %d of %d sends; %v\nso far:\n%s", label, sends()-before, want, m.take(), strings.Join(lines, "\n"))
			}
			time.Sleep(50 * time.Millisecond)
		}
		// Past the bridge's 2 s finally timer and any late media.
		time.Sleep(3 * time.Second)
		var other []string
		for _, q := range m.take() {
			switch {
			case strings.HasSuffix(q.Path, "/typing"):
			case q.Method == "POST" && strings.HasSuffix(q.Path, "/channels/700/messages"):
				l := boundary.ReplaceAllString(norm.Replace(ctDiscordBrainNorm(q.String())), "formdata-undici-B")
				if strings.Contains(l, "multipart/form-data") {
					l = strconv.QuoteToASCII(l)
				}
				lines = append(lines, label+" > "+l)
			default:
				other = append(other, label+" other > "+ctDiscordNormalize(q.String()))
			}
		}
		sort.Strings(other)
		lines = append(lines, other...)
		// The voice classifier's requests: the messages and the token cap.
		reqs := llm.Requests()
		for i := range reqs[seen:] {
			r := &reqs[seen+i]
			if !isVoiceCall(r) {
				continue
			}
			msgs, _ := json.Marshal(r.JSON["messages"])
			lines = append(lines, fmt.Sprintf("%s classify > %s max=%v/%v", label, norm.Replace(string(msgs)), r.JSON["max_tokens"], r.JSON["max_completion_tokens"]))
		}
		seen = len(reqs)
	}
	ops := func() map[string]int { return g20Ops(t, "discord-rt") }
	opsBefore := ops()

	ctPatchSettingsUndo(t, c, map[string]any{
		"discord":   map[string]any{"enabled": true, "botToken": token, "defaultModel": model},
		"tts":       map[string]any{"auto": "off"},
		"toolModel": map[string]any{"model": model},
	})
	gw.waitFor(t, `"op":3,`)
	m.take()
	seen = len(llm.Requests())

	step("files", "<@900> send the files ctm-1", 5)
	c.put("/api/settings", map[string]any{"tts": map[string]any{"auto": "smart"}}).Want(200)
	step("smart-text", "<@900> a question ctm-2", 1)
	// The speech: the contract suite's stand-in for the engine (Node's
	// textToSpeech reads it under ALMA_TEST_AUTH_BASE; Go asks Node's
	// 'generate' for it), so the VOICE answer sends a voice message.
	ttsDir := filepath.Join(home, ".config", "astra-app", "tts")
	os.MkdirAll(ttsDir, 0o755)
	wav := filepath.Join(ttsDir, "ct-voice.wav")
	os.WriteFile(wav, []byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80\x3e\x00\x00\x00\x7d\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00ct-voice"), 0o644)
	t.Cleanup(func() { os.Remove(wav) })
	step("smart-voice", "<@900> say hi ctm-3", 2)

	if os.Getenv("ALMA_GO_BRIDGE_TRACE") == "1" && strings.HasPrefix(os.Getenv("ALMA_CT_SERVER"), "go") {
		after := ops()
		d := map[string]int{}
		for _, k := range []string{"media", "fallback-image"} {
			if v := after[k] - opsBefore[k]; v > 0 {
				d[k] = v
			}
		}
		t.Logf("media bridge calls to Node %v", d)
		owned := true
		for _, e := range []string{"ALMA_NODE_DISCORD", "ALMA_NODE_CHANNEL_DISCORD", "ALMA_NODE_GEN_OWNER", "ALMA_NODE_GEN_REGISTRY", "ALMA_NODE_DC_GATEWAY", "ALMA_NODE_DC_THREADS", "ALMA_NODE_DC_LOG", "ALMA_NODE_DC_SIGNALS", "ALMA_NODE_DC_MEDIA", "ALMA_NODE_DC_LEDGER", "ALMA_NODE_DC_SEND", "ALMA_NODE_DC_INPUT"} {
			if os.Getenv(e) == "1" {
				owned = false
			}
		}
		switch {
		case !owned:
		case os.Getenv("ALMA_NODE_DC_REPLY_MEDIA") == "1":
			if d["media"] == 0 {
				t.Errorf("ALMA_NODE_DC_REPLY_MEDIA=1: the media never went to Node: %v", d)
			}
		case len(d) > 0:
			t.Errorf("the reply media called Node: %v", d)
		}
	}

	c.put("/api/settings", map[string]any{"discord": map[string]any{"enabled": false, "botToken": token}}).Want(200)
	gw.waitFor(t, "gw 1 closed")
	time.Sleep(500 * time.Millisecond)
	m.take()

	got := strings.Join(lines, "\n") + "\n"
	golden := filepath.Join("testdata", "discord-g21c-media.golden.txt")
	if os.Getenv("CT_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("golden:\n%s", got)
		return
	}
	want, _ := os.ReadFile(golden)
	if got == string(want) {
		return
	}
	wl := strings.Split(string(want), "\n")
	gl := strings.Split(got, "\n")
	for i := 0; i < len(gl) || i < len(wl); i++ {
		var g, w string
		if i < len(gl) {
			g = gl[i]
		}
		if i < len(wl) {
			w = wl[i]
		}
		if g != w {
			t.Errorf("line %d:\n got %.3000s\nwant %.3000s", i+1, g, w)
			break
		}
	}
	t.Fatalf("differs from %s; got:\n%s", golden, got)
}
