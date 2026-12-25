//go:build contract

package contract

import (
	"bytes"
	"crypto/aes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// G13b: the WeixinBot transport — the iLink poll, the sends, the CDN and
// the state files — against a fake iLink API and CDN served here (named by
// the credentials.json the test writes; nothing reaches weixin.qq.com):
// an inbound message with an image (downloaded from the fake CDN,
// decrypted, handed to the turn), the bot's status, /api/chat/:id/send-*
// (a photo with a Markdown caption, a document, a voice file that is not
// there), a routine's result delivered to WeChat (deliveryPlatform weixin),
// then the QR login's logout and a delivery with no bot. The transcript —
// the requests the fake received (bodies with their random keys masked;
// the polls and typing calls left out), the routes' answers and the runs'
// errors — is compared with testdata/weixin-g13b.golden.txt, recorded from
// Node. In go mode the bot runs in Go (internal/weixinbot);
// ALMA_NODE_CHANNEL_WEIXIN=1 leaves it to Node.
func TestCtWeixinG13b(t *testing.T) {
	c := newClient(t)
	marker := uniq("ct13b")
	cronReady(t, c)
	ctSandboxHome(t, c)
	llm := ctLLM(t)
	_, model := ctProvider(t, c, llm, "custom")

	const user = "wxid_ct13b@im.wechat"
	// The image the fake CDN serves, encrypted with imgKey.
	var jb bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for i := 0; i < 16; i++ {
		img.Set(i%4, i/4, color.RGBA{uint8(40 * (i % 4)), uint8(60 * (i / 4)), 128, 255})
	}
	if err := jpeg.Encode(&jb, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	imgPlain := jb.Bytes()
	imgKey, _ := hex.DecodeString("0f1e2d3c4b5a69788796a5b4c3d2e1f0")
	imgCipher := ctAesEcb(imgKey, imgPlain, true)

	var (
		mu     sync.Mutex
		queue  []map[string]any
		reqs   []string
		seq    int
		upKeys = map[string]string{} // filekey → aeskey (hex), from getuploadurl
		upN    int
	)
	mask := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|\b[0-9a-f]{32}\b`)
	aesKeyRe := regexp.MustCompile(`"aes_key":"[^"]*"`)
	var fake *httptest.Server
	fake = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		head := func() string {
			uin, _ := base64.StdEncoding.DecodeString(r.Header.Get("X-WECHAT-UIN"))
			return fmt.Sprintf("auth=%q type=%q ct=%q uin-digits=%v", r.Header.Get("Authorization"), r.Header.Get("AuthorizationType"), r.Header.Get("Content-Type"), regexp.MustCompile(`^\d+$`).Match(uin))
		}
		rec := func(s string) {
			mu.Lock()
			reqs = append(reqs, s)
			mu.Unlock()
		}
		switch r.URL.Path {
		case "/ilink/bot/getupdates":
			deadline := time.Now().Add(1100 * time.Millisecond)
			for {
				mu.Lock()
				if len(queue) > 0 || time.Now().After(deadline) {
					msgs := queue
					queue = nil
					seq++
					n := seq
					mu.Unlock()
					if msgs == nil {
						msgs = []map[string]any{}
					}
					json.NewEncoder(w).Encode(map[string]any{"ret": 0, "msgs": msgs, "get_updates_buf": fmt.Sprintf("ct13b-%d", n)})
					return
				}
				mu.Unlock()
				select {
				case <-r.Context().Done():
					return
				case <-time.After(50 * time.Millisecond):
				}
			}
		case "/ilink/bot/getconfig":
			io.WriteString(w, `{"ret":0,"typing_ticket":"ct13b-ticket"}`)
		case "/ilink/bot/sendtyping":
			io.WriteString(w, `{"ret":0}`)
		case "/ilink/bot/getuploadurl":
			var d struct {
				FileKey string `json:"filekey"`
				AesKey  string `json:"aeskey"`
			}
			json.Unmarshal(body, &d)
			mu.Lock()
			upKeys[d.FileKey] = d.AesKey
			mu.Unlock()
			rec("getuploadurl " + head() + " " + mask.ReplaceAllString(string(body), "<hex>"))
			fmt.Fprintf(w, `{"ret":0,"upload_full_url":"%s/cdn/upload?filekey=%s"}`, fake.URL, d.FileKey)
		case "/cdn/upload":
			mu.Lock()
			key := upKeys[r.URL.Query().Get("filekey")]
			upN++
			n := upN
			mu.Unlock()
			k, _ := hex.DecodeString(key)
			plain := ctAesEcb(k, body, false)
			rec(fmt.Sprintf("cdn upload ct=%q cipher=%d plain=%d sha-ish=%x", r.Header.Get("Content-Type"), len(body), len(plain), ctSum(bytes.ReplaceAll(plain, []byte(marker), []byte("<marker>")))))
			w.Header().Set("x-encrypted-param", fmt.Sprintf("ct13b-dl-%d", n))
			w.WriteHeader(200)
		case "/cdn/media.bin":
			rec("cdn download")
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Write(imgCipher)
		case "/ilink/bot/sendmessage":
			s := aesKeyRe.ReplaceAllString(string(body), `"aes_key":"<key>"`)
			rec("sendmessage " + head() + " " + mask.ReplaceAllString(s, "<id>"))
			io.WriteString(w, `{"ret":0}`)
		default:
			rec("other " + r.URL.Path)
			io.WriteString(w, `{"ret":0}`)
		}
	}))
	t.Cleanup(fake.Close)

	wxDir := filepath.Join(os.Getenv("ALMA_CT_DATA"), "weixin-state")
	files := []string{"credentials.json", "cursor.json", "context-tokens.json", "recent-texts.json"}
	for _, f := range files {
		os.Remove(filepath.Join(wxDir, f))
	}
	t.Cleanup(func() {
		for _, f := range files {
			os.Remove(filepath.Join(wxDir, f))
		}
	})
	if err := os.MkdirAll(wxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"bot_token": "ct13b-bot-token", "base_url": fake.URL, "bot_id": "ct13b@im.bot", "user_id": "ct13b@im.wechat"})
	if err := os.WriteFile(filepath.Join(wxDir, "credentials.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	var lines []string
	var subs []string
	norm := func(s string) string {
		s = strings.ReplaceAll(s, fake.URL, "<fake>")
		s = strings.ReplaceAll(s, model, "MODEL")
		for i := len(subs) - 2; i >= 0; i -= 2 {
			s = strings.ReplaceAll(s, subs[i], subs[i+1])
		}
		return s
	}
	take := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := reqs
		reqs = nil
		return out
	}
	flush := func(label string) {
		for _, q := range take() {
			lines = append(lines, label+" > "+norm(q))
		}
	}
	sends := func() int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, q := range reqs {
			if strings.HasPrefix(q, "sendmessage") {
				n++
			}
		}
		return n
	}
	waitSends := func(label string, want int) {
		t.Helper()
		deadline := time.Now().Add(60 * time.Second)
		for sends() < want {
			if time.Now().After(deadline) {
				mu.Lock()
				so := strings.Join(reqs, "\n")
				mu.Unlock()
				t.Fatalf("%s: fewer than %d sends:\n%s", label, want, so)
			}
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(2500 * time.Millisecond) // past any late send
	}
	rec := func(label string, v any) {
		s, ok := v.(string)
		if !ok {
			s = string(mustJSON(v))
		}
		lines = append(lines, label+" "+norm(s))
	}
	statusLine := func(label string) {
		st := c.get("/api/weixin/status").Want(200).Obj()
		out := map[string]any{}
		for k, v := range st {
			switch k {
			case "startedAt", "lastEventTime":
				_, num := v.(float64)
				out[k] = map[bool]string{true: "number", false: fmt.Sprint(v)}[num]
			case "logFile", "bridgeLogFile":
				s := fmt.Sprint(v)
				if s != "" {
					s = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`).ReplaceAllString(filepath.Base(s), "<date>") + " in tmp/alma-logs:" + fmt.Sprint(filepath.Dir(s) == filepath.Join(os.TempDir(), "astra-app-logs") || strings.HasSuffix(filepath.Dir(s), "/alma-logs"))
				}
				out[k] = s
			default:
				out[k] = v
			}
		}
		rec(label, out)
	}

	statusLine("status before")
	subs = append(subs, marker, "<marker>")
	llm.On(mockllm.MatchUserText(marker+"-img"), mockllm.Reply{Text: "A **small** picture, " + marker + "."})
	llm.On(mockllm.MatchUserText(marker+"-cron"), mockllm.Reply{Text: "Routine says hi, " + marker + "."})

	ctPatchSettingsUndo(t, c, map[string]any{"weixin": map[string]any{"enabled": true, "defaultModel": model}})
	deadline := time.Now().Add(30 * time.Second)
	for {
		mu.Lock()
		n := seq
		mu.Unlock()
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the WeixinBot never polled the fake iLink API")
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(1500 * time.Millisecond)
	flush("start")
	statusLine("status running")

	// An inbound text + image: one message, the image fetched from the CDN.
	mu.Lock()
	queue = append(queue, map[string]any{
		"message_type": 1, "message_id": 13001, "from_user_id": user, "to_user_id": "ct13b@im.bot",
		"context_token": "ctx13b-1",
		"item_list": []any{
			map[string]any{"type": 1, "text_item": map[string]any{"text": "what is this " + marker + "-img"}},
			map[string]any{"type": 2, "image_item": map[string]any{"aeskey": hex.EncodeToString(imgKey), "media": map[string]any{"full_url": fake.URL + "/cdn/media.bin"}}},
		},
	})
	mu.Unlock()
	waitSends("image turn", 1)
	flush("image turn")
	seen := false
	b64 := base64.StdEncoding.EncodeToString(imgPlain)
	for _, r := range llm.Requests() {
		if r.IsGeneration() && strings.Contains(r.LastUserText(), marker+"-img") && bytes.Contains(r.Body, []byte(b64)) {
			seen = true
		}
	}
	rec("model saw the image", seen)
	var tokens map[string]any
	if data, err := os.ReadFile(filepath.Join(wxDir, "context-tokens.json")); err == nil {
		json.Unmarshal(data, &tokens)
	}
	rec("context-tokens.json", tokens)
	if data, err := os.ReadFile(filepath.Join(wxDir, "cursor.json")); err == nil {
		rec("cursor.json has cursor", bytes.HasPrefix(data, []byte(`{"cursor":"ct13b-`)))
	}

	// /api/chat/:chatId/send-*: the chat is WeChat's (its mapping).
	dir := t.TempDir()
	photo := filepath.Join(dir, "ct13b-photo.jpg")
	doc := filepath.Join(dir, "ct13b-notes.txt")
	os.WriteFile(photo, imgPlain, 0o644)
	os.WriteFile(doc, []byte("notes for "+marker+"\n"), 0o644)
	subs = append(subs, dir, "<dir>")
	r := c.post("/api/chat/"+esc(user)+"/send-photo", map[string]any{"filePath": photo, "caption": "**Look** at `this` " + marker})
	rec("send-photo", fmt.Sprintf("%d %s", r.Status, r.Body))
	flush("send-photo")
	r = c.post("/api/chat/"+esc(user)+"/send-document", map[string]any{"filePath": doc})
	rec("send-document", fmt.Sprintf("%d %s", r.Status, r.Body))
	flush("send-document")
	r = c.post("/api/chat/"+esc(user)+"/send-voice", map[string]any{"filePath": filepath.Join(dir, "missing.mp3")})
	rec("send-voice missing", fmt.Sprintf("%d %s", r.Status, r.Body))
	flush("send-voice missing")

	// A routine's result delivered to the chat.
	var names []string
	job := func() string {
		n := uniq("ct g13b weixin")
		names = append(names, n)
		subs = append(subs, n, "<name>")
		j := ctCronJob(t, c, map[string]any{
			"name": n, "scheduleType": "every", "schedule": "1h", "enabled": false,
			"payload": map[string]any{"agentTurn": "send " + marker + "-cron", "model": model, "deliverTo": user, "deliveryPlatform": "weixin"},
		})
		return str(j["id"])
	}
	cronJob := job()
	run := g10bRun(t, c, cronJob, 1)
	rec("weixin run", map[string]any{"result": run["result"] != nil, "error": run["error"]})
	flush("weixin run")

	// The QR login's logout: the bot forgets its login, the files go.
	r = c.post("/api/weixin/logout", nil)
	rec("logout", fmt.Sprintf("%d %s", r.Status, r.Body))
	time.Sleep(1500 * time.Millisecond)
	for _, f := range files {
		if f == "cursor.json" {
			// Racy in both: the logout removes it, and a getupdates still in
			// flight may write it again (Node's poll is not aborted).
			continue
		}
		_, err := os.Stat(filepath.Join(wxDir, f))
		rec("after logout "+f, err == nil)
	}
	statusLine("status logged out")
	take()
	run = g10bRun(t, c, cronJob, 2)
	rec("logged-out run", map[string]any{"result": run["result"] != nil, "error": run["error"]})
	r = c.post("/api/chat/"+esc(user)+"/send-document", map[string]any{"filePath": doc})
	rec("logged-out send-document", fmt.Sprintf("%d %s", r.Status, r.Body))
	for _, q := range take() {
		if !strings.HasPrefix(q, "cdn") && !strings.HasPrefix(q, "other") {
			t.Errorf("a request with the bot logged out: %s", q)
		}
	}

	c.put("/api/settings", map[string]any{"weixin": map[string]any{"enabled": false}}).Want(200)
	time.Sleep(1500 * time.Millisecond)
	statusLine("status off")
	// The threads this test made (the chat's, the routine's).
	for _, th := range c.get("/api/threads?showExternal=true").Want(200).Arr() {
		if o, ok := th.(map[string]any); ok {
			for _, n := range append(names, marker) {
				if strings.Contains(fmt.Sprint(o["title"]), n) {
					c.del("/api/threads/" + esc(fmt.Sprint(o["id"])))
				}
			}
		}
	}
	goldenCompare(t, "weixin-g13b.golden.txt", lines)
}

// ctAesEcb is AES-128-ECB with PKCS7, the WeChat CDN's.
func ctAesEcb(key, in []byte, encrypt bool) []byte {
	c, err := aes.NewCipher(key)
	if err != nil {
		return nil
	}
	if encrypt {
		pad := 16 - len(in)%16
		buf := append(append([]byte(nil), in...), bytes.Repeat([]byte{byte(pad)}, pad)...)
		for i := 0; i < len(buf); i += 16 {
			c.Encrypt(buf[i:i+16], buf[i:i+16])
		}
		return buf
	}
	if len(in) == 0 || len(in)%16 != 0 {
		return nil
	}
	out := make([]byte, len(in))
	for i := 0; i < len(in); i += 16 {
		c.Decrypt(out[i:i+16], in[i:i+16])
	}
	pad := int(out[len(out)-1])
	if pad == 0 || pad > 16 {
		return nil
	}
	return out[:len(out)-pad]
}

// ctSum is a short checksum of the bytes (FNV-1a).
func ctSum(b []byte) uint32 {
	h := uint32(2166136261)
	for _, c := range b {
		h ^= uint32(c)
		h *= 16777619
	}
	return h
}
