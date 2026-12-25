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
	"sync/atomic"
	"testing"
	"time"
)

// B95: the /api/feishu/* routes against a fake lark-cli on the sandbox PATH
// (the QR app creation, the user authorization, sends, media, reactions,
// the bot's bookkeeping in feishu-state.json, cancel and disconnect), and
// the /api/weixin/* QR login against the auth mock standing in for
// ilinkai.weixin.qq.com (QR, poll, confirm, credentials, logout, a refused
// QR). No real service is reached: the confirmed login's base URL is a
// closed local port. The transcript is compared with
// testdata/feishu-weixin-b95.golden.txt, recorded from Node; in go mode
// the routes run in Go and the status routes stay Node's.
//
// route: GET /api/feishu/status
// route: GET /api/feishu/connect/state
// route: POST /api/feishu/connect/start
// route: POST /api/feishu/connect/cancel
// route: POST /api/feishu/disconnect
// route: POST /api/feishu/chats/:chatId/send
// route: POST /api/feishu/send-photo
// route: POST /api/feishu/send-file
// route: POST /api/feishu/messages/:messageId/reaction
// route: GET /api/weixin/status
// route: GET /api/weixin/qrcode
// route: POST /api/weixin/logout
func TestCtFeishuWeixinB95(t *testing.T) {
	c := newClient(t)
	m := ctAuthServer(t)
	home := ctSandboxHome(t, c)
	sandbox := b33Sandbox(t)

	script, err := os.ReadFile(filepath.Join("..", "internal", "feishu", "testdata", "lark-cli"))
	if err != nil {
		t.Fatal(err)
	}
	ghbin := filepath.Join(sandbox, "ghbin")
	b33WriteExec(t, filepath.Join(ghbin, "lark-cli"), string(script))
	state := filepath.Join(ghbin, "state")
	os.RemoveAll(state)
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(state) })
	groupState := filepath.Join(home, ".config", "astra-app", "groups", "feishu-state.json")
	os.Remove(groupState)
	t.Cleanup(func() { os.Remove(groupState) })
	touch := func(name string) {
		if err := os.WriteFile(filepath.Join(state, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	ts := regexp.MustCompile(`\b1[7-9]\d{11}\b`)
	iso := regexp.MustCompile(`"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z"`)
	qr := regexp.MustCompile(`"data:image/png;base64,[A-Za-z0-9+/=]+"`)
	norm := func(s string) string {
		s = strings.ReplaceAll(s, home, "HOME")
		s = strings.ReplaceAll(s, sandbox, "SANDBOX")
		s = qr.ReplaceAllString(s, `"<png>"`)
		s = iso.ReplaceAllString(s, `"<iso>"`)
		return ts.ReplaceAllString(s, "<ts>")
	}
	var lines []string
	record := func(label string, r *ctResp) {
		lines = append(lines, fmt.Sprintf("%s %d %s", label, r.Status, norm(string(r.Body))))
	}
	// The fake's calls since the last look: only the ones a route makes
	// (not the bot's health checks or the state polls), repeats folded.
	seen := 0
	keep := regexp.MustCompile(`^(--profile \S+ )?(api POST|im \+messages-send|config init|config remove|auth login|auth logout|profile remove)`)
	recordCalls := func(label string) {
		b, _ := os.ReadFile(filepath.Join(state, "log"))
		all := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		if len(all) == 1 && all[0] == "" {
			all = nil
		}
		last := ""
		for _, l := range all[seen:] {
			_, args, _ := strings.Cut(l, "|")
			if !keep.MatchString(args) || args == last {
				continue
			}
			last = args
			if len(args) > 300 {
				args = fmt.Sprintf("%s... (%d bytes)", args[:300], len(args))
			}
			lines = append(lines, label+" $ "+norm(args))
		}
		seen = len(all)
	}
	until := func(what string, d time.Duration, get func() *ctResp, ok func(map[string]any) bool) *ctResp {
		t.Helper()
		deadline := time.Now().Add(d)
		for {
			r := get()
			if r.Status == 200 && ok(r.Obj()) {
				return r
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: timed out; last %d %s", what, r.Status, r.Body)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	fstate := func(q string) func() *ctResp {
		return func() *ctResp { return c.get("/api/feishu/connect/state" + q) }
	}

	// ── Feishu ──
	ctPatchSettingsUndo(t, c, map[string]any{"feishu": map[string]any{"enabled": true}})
	record("state-idle", c.get("/api/feishu/connect/state"))
	record("start", c.post("/api/feishu/connect/start", map[string]any{}))
	record("state-app", until("app scan", 20*time.Second, fstate(""), func(o map[string]any) bool {
		return o["phase"] == "pending_scan" && o["scanPurpose"] == "app" && o["qrDataUrl"] != nil
	}))
	touch("scan")
	record("state-user", until("user scan", 20*time.Second, fstate("?brand=feishu"), func(o map[string]any) bool {
		return o["phase"] == "pending_scan" && o["scanPurpose"] == "user" && o["qrDataUrl"] != nil
	}))
	touch("user-scan")
	record("state-connected", until("connected", 30*time.Second, fstate(""), func(o map[string]any) bool { return o["phase"] == "connected" }))
	os.Remove(filepath.Join(state, "scan"))
	os.Remove(filepath.Join(state, "user-scan"))
	recordCalls("connect")
	// The connect restarts the bridge, now with a bot.
	st := until("bot running", 30*time.Second, func() *ctResp { return c.get("/api/feishu/status") }, func(o map[string]any) bool { return o["running"] == true })
	lines = append(lines, fmt.Sprintf("status running=%v", st.Obj()["running"]))
	lark := c.get("/api/feishu/status?brand=lark").Want(200).Obj()
	lines = append(lines, fmt.Sprintf("status-lark running=%v logFile=%q", lark["running"], lark["logFile"]))

	record("send", c.post("/api/feishu/chats/oc_ct1/send", map[string]any{"message": "hello from the contract"}))
	recordCalls("send")
	long := strings.Repeat("a long line of the answer\n", 1200) // 31200 units: two chunks
	record("send-long", c.post("/api/feishu/chats/oc_ct1/send", map[string]any{"message": long}))
	recordCalls("send-long")
	record("send-none", c.post("/api/feishu/chats/oc_ct1/send", map[string]any{}))
	record("send-lark", c.post("/api/feishu/chats/oc_ct1/send", map[string]any{"message": "x", "brand": "lark"}))
	touch("api-fails")
	record("send-refused", c.post("/api/feishu/chats/oc_ct2/send", map[string]any{"message": "refused"}))
	recordCalls("send-refused")
	os.Remove(filepath.Join(state, "api-fails"))

	photo := filepath.Join(home, "ct-b95 cat.png")
	doc := filepath.Join(home, "ct-b95.pdf")
	for _, p := range []string{photo, doc} {
		if err := os.WriteFile(p, []byte("ct"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { os.Remove(photo); os.Remove(doc) })
	record("photo", c.post("/api/feishu/send-photo", map[string]any{"chatId": "oc_ct1", "filePath": photo, "caption": "look"}))
	recordCalls("photo")
	record("file", c.post("/api/feishu/send-file", map[string]any{"chatId": "oc_ct1", "filePath": doc}))
	recordCalls("file")
	touch("media-fails")
	record("file-fallback", c.post("/api/feishu/send-file", map[string]any{"chatId": "oc_ct1", "filePath": doc, "caption": "the doc"}))
	recordCalls("file-fallback")
	record("photo-fails", c.post("/api/feishu/send-photo", map[string]any{"chatId": "oc_ct1", "filePath": photo}))
	recordCalls("photo-fails")
	os.Remove(filepath.Join(state, "media-fails"))
	record("photo-no-chat", c.post("/api/feishu/send-photo", map[string]any{"filePath": photo}))
	record("file-no-path", c.post("/api/feishu/send-file", map[string]any{"chatId": "oc_ct1"}))
	record("reaction", c.post("/api/feishu/messages/om_1/reaction", map[string]any{"emoji": "THUMBSUP"}))
	recordCalls("reaction")
	record("reaction-none", c.post("/api/feishu/messages/om_1/reaction", map[string]any{}))

	// The bot's bookkeeping lands in its state file (saved 2s after the
	// last write).
	var saved map[string]any
	deadline := time.Now().Add(15 * time.Second)
	for {
		time.Sleep(500 * time.Millisecond)
		raw, err := os.ReadFile(groupState)
		if err == nil && json.Unmarshal(raw, &saved) == nil {
			h, _ := saved["groupHistory"].(map[string]any)
			if l, _ := h["oc_ct1"].([]any); len(l) >= 5 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("feishu-state.json: %s", raw)
		}
	}
	keys := make([]string, 0, len(saved))
	for k := range saved {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v, _ := json.Marshal(saved[k])
		if len(v) > 600 {
			v = append(v[:600:600], "..."...)
		}
		lines = append(lines, "state "+k+" "+norm(string(v)))
	}

	// A lark connect cancelled while the app scan is pending.
	record("lark-start", c.post("/api/feishu/connect/start", map[string]any{"brand": "lark"}))
	record("lark-pending", until("lark scan", 20*time.Second, fstate("?brand=lark"), func(o map[string]any) bool {
		return o["phase"] == "pending_scan" && o["qrDataUrl"] != nil
	}))
	record("lark-cancel", c.post("/api/feishu/connect/cancel", map[string]any{"brand": "lark"}))
	record("lark-idle", c.get("/api/feishu/connect/state?brand=lark"))
	recordCalls("lark")

	record("disconnect", c.post("/api/feishu/disconnect", map[string]any{}))
	recordCalls("disconnect")
	record("state-after", c.get("/api/feishu/connect/state"))
	until("bot stopped", 15*time.Second, func() *ctResp { return c.get("/api/feishu/status") }, func(o map[string]any) bool { return o["running"] == false })
	lines = append(lines, "status stopped")
	m.take()

	// ── WeChat ──
	const ilink = "/ilinkai.weixin.qq.com/ilink/bot/"
	var confirm atomic.Bool
	m.json("GET", ilink+"get_bot_qrcode", 200, map[string]any{"ret": 0, "qrcode": "ct qr/1", "qrcode_img_content": "https://liteapp.weixin.qq.com/q/ct-b95"})
	m.on("GET", ilink+"get_qrcode_status", func(w http.ResponseWriter, _ *http.Request, _ string) {
		if !confirm.Load() {
			time.Sleep(200 * time.Millisecond)
			ctAuthWrite(w, 200, map[string]any{"status": "wait"})
			return
		}
		ctAuthWrite(w, 200, map[string]any{"status": "confirmed", "bot_token": "ct-bot-token", "ilink_bot_id": "ct@im.bot", "ilink_user_id": "ct@im.wechat", "baseurl": "http://127.0.0.1:9"})
	})
	wxDir := filepath.Join(os.Getenv("ALMA_CT_DATA"), "weixin-state")
	creds := filepath.Join(wxDir, "credentials.json")
	os.Remove(creds)
	t.Cleanup(func() { os.Remove(creds); os.Remove(filepath.Join(wxDir, "cursor.json")) })
	recordWx := func(label string) {
		last := ""
		for _, q := range m.take() {
			if !strings.HasPrefix(q.Path, ilink) {
				continue
			}
			s := fmt.Sprintf("%s %s?%s uin=%v client=%q", q.Method, strings.TrimPrefix(q.Path, ilink), q.Query, q.Header.Get("X-WECHAT-UIN") != "", q.Header.Get("iLink-App-ClientVersion"))
			if s == last {
				continue
			}
			last = s
			lines = append(lines, label+" > "+s)
		}
	}
	wxStatus := func(label string) {
		o := c.get("/api/weixin/status").Want(200).Obj()
		lines = append(lines, fmt.Sprintf("%s loggedIn=%v", label, o["loggedIn"]))
	}
	wxStatus("wx-status-before")
	record("wx-qrcode", c.get("/api/weixin/qrcode"))
	record("wx-qrcode-again", c.get("/api/weixin/qrcode"))
	until("first poll", 10*time.Second, func() *ctResp { return c.get("/api/weixin/status") }, func(map[string]any) bool {
		return m.hitCount("GET", ilink+"get_qrcode_status") > 0
	})
	confirm.Store(true)
	until("credentials", 15*time.Second, func() *ctResp { return c.get("/api/weixin/status") }, func(map[string]any) bool {
		_, err := os.Stat(creds)
		return err == nil
	})
	time.Sleep(300 * time.Millisecond)
	recordWx("wx-login")
	raw, _ := os.ReadFile(creds)
	lines = append(lines, "wx-credentials "+strings.ReplaceAll(string(raw), "\n", "\\n"))
	if st, err := os.Stat(creds); err == nil {
		lines = append(lines, fmt.Sprintf("wx-credentials mode %o", st.Mode().Perm()))
	}
	until("logged in", 10*time.Second, func() *ctResp { return c.get("/api/weixin/status") }, func(o map[string]any) bool { return o["loggedIn"] == true })
	wxStatus("wx-status-in")
	record("wx-qrcode-in", c.get("/api/weixin/qrcode"))
	if err := os.WriteFile(filepath.Join(wxDir, "cursor.json"), []byte(`{"cursor":"ct"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	record("wx-logout", c.post("/api/weixin/logout", map[string]any{}))
	for _, p := range []string{creds, filepath.Join(wxDir, "cursor.json")} {
		_, err := os.Stat(p)
		lines = append(lines, fmt.Sprintf("wx-logout %s gone=%v", filepath.Base(p), os.IsNotExist(err)))
	}
	wxStatus("wx-status-out")
	m.json("GET", ilink+"get_bot_qrcode", 200, map[string]any{"ret": -1})
	record("wx-qrcode-refused", c.get("/api/weixin/qrcode"))
	recordWx("wx-refused")

	got := strings.Join(lines, "\n") + "\n"
	golden := filepath.Join("testdata", "feishu-weixin-b95.golden.txt")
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
