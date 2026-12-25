package telegrambridge

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/authbase"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/schema"
	"github.com/yetone/alma/server-go/internal/store"
)

func TestIsImageName(t *testing.T) {
	for name, want := range map[string]bool{
		"a.jpg": true, "a.JPEG": true, "b.Png": true, "c.gif": true, "d.webp": true, "e.bmp": true,
		"a.jpg.txt": false, "file": false, "a.tiff": false, "jpg": false, "a.": false,
	} {
		if got := isImageName(name); got != want {
			t.Errorf("isImageName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestPhotoExt(t *testing.T) {
	if photoExt("https://x/file/bot1/photos/a.png") != ".png" || photoExt("https://x/a.jpg") != ".jpg" || photoExt("https://x/a.png.jpg") != ".png" {
		t.Error("photoExt is fileUrl.includes('.png')")
	}
}

func TestLargestPhotoID(t *testing.T) {
	for _, c := range []struct {
		msg         string
		id          string
		present, ok bool
	}{
		{`{}`, "", false, true},
		{`{"photo":null}`, "", false, true},
		{`{"photo":[]}`, "", false, true},
		{`{"photo":[{"file_id":"s"},{"file_id":"b"}]}`, "b", true, true},
		{`{"photo":[{"file_id":7}]}`, "", true, false},
		{`{"photo":"x"}`, "", false, false},
	} {
		id, present, ok := largestPhotoID(parseObj(t, c.msg))
		if id != c.id || present != c.present || ok != c.ok {
			t.Errorf("%s: %q %v %v, want %q %v %v", c.msg, id, present, ok, c.id, c.present, c.ok)
		}
	}
}

func TestVoiceFileID(t *testing.T) {
	for _, c := range []struct {
		msg, id string
		ok      bool
	}{
		{`{}`, "", true},
		{`{"voice":{"file_id":"v"}}`, "v", true},
		{`{"voice":{"file_id":""},"audio":{"file_id":"a"}}`, "a", true},
		{`{"audio":{"file_id":3}}`, "", false},
	} {
		id, ok := voiceFileID(parseObj(t, c.msg))
		if id != c.id || ok != c.ok {
			t.Errorf("%s: %q %v, want %q %v", c.msg, id, ok, c.id, c.ok)
		}
	}
}

// A message Go does not take goes back to Node before any download.
func TestMediaJobHandsBack(t *testing.T) {
	s := New(Config{Logf: func(string, ...any) {}})
	b := newBot(s, "ct")
	defer b.stop()
	base := `"chat":{"id":5,"type":"private"},"from":{"id":5,"first_name":"A"},"message_id":1`
	for _, c := range []string{
		`{"token":"1:x","isGroup":false,"msg":{` + base + `,"text":"hi"}}`,                                   // not media
		`{"isGroup":false,"msg":{` + base + `,"photo":[{"file_id":"p"}]}}`,                                   // no token
		`{"token":"1:x","msg":{` + base + `,"photo":[{"file_id":"p"}],"caption":7}}`,                         // caption not a string
		`{"token":"1:x","msg":{` + base + `,"document":{"file_id":"d","file_name":["x"]}}}`,                  // file_name not a string
		`{"token":"1:x","msg":{` + base + `,"video":{"file_id":"v","mime_type":1}}}`,                         // mime_type not a string
		`{"token":"1:x","msg":{` + base + `,"sticker":{"file_id":"s","set_name":{}}}}`,                       // set_name not a string
		`{"token":"1:x","replyContext":3,"msg":{` + base + `,"photo":[{"file_id":"p"}]}}`,                    // replyContext not a string
		`{"token":"1:x","msg":{"chat":{"id":5},"from":{"id":1.5},"message_id":1,"photo":[{"file_id":"p"}]}}`, // fractional id
		`{"token":"1:x","msg":{` + base + `,"media_group_id":9,"photo":[{"file_id":"p"}]}}`,                  // media_group_id not a string
	} {
		if err := b.mediaJob(parseObj(t, c)); !errors.Is(err, errMediaNode) {
			t.Errorf("%s: %v, want Node's", c, err)
		}
	}
}

func TestSafeName(t *testing.T) {
	for name, want := range map[string]bool{"notes.txt": true, "a b.PNG": true, "..": false, ".": false, "a/b": false, `a\b`: false, "x\x00": false} {
		if got := safeName(name); got != want {
			t.Errorf("safeName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestGroupMediaHandsBack(t *testing.T) {
	s := New(Config{Logf: func(string, ...any) {}})
	b := newBot(s, "ct")
	defer b.stop()
	base := `"chat":{"id":-5,"type":"group"},"from":{"id":5,"first_name":"A"},"message_id":1`
	for _, c := range []string{
		`{"msg":{` + base + `,"photo":[{"file_id":"p"}]}}`,                                    // no token
		`{"token":"1:x","msg":{` + base + `,"document":{"file_id":3}}}`,                       // file_id not a string
		`{"token":"1:x","msg":{` + base + `,"voice":{"file_id":""}}}`,                         // a voice with no file id
		`{"token":"1:x","msg":{` + base + `,"sticker":{"file_id":"s","emoji":1}}}`,            // emoji not a string
		`{"token":"1:x","msg":{"chat":{"id":-5.5},"message_id":1,"photo":[{"file_id":"p"}]}}`, // fractional chat id
	} {
		if _, _, err := b.groupMediaJob(parseObj(t, c)); !errors.Is(err, errMediaNode) {
			t.Errorf("%s: %v, want Node's", c, err)
		}
	}
	det := `{"token":"1:x","senderName":"A","msg":{` + base + `,`
	for c, want := range map[string]error{
		det + `"voice":{"file_id":3}}}`: errMediaNode, // file_id not a string
		det + `"text":3}}`:              errMediaNode, // text not a string
		`{"token":"1:x","msg":{` + base + `,"photo":[{"file_id":"p"}]}}`: errMediaNode, // no senderName
		det + `"photo":[{"file_id":"p"}],"caption":2}}`:                  errMediaNode, // caption not a string
		det + `"video":{"file_id":"v","mime_type":[]}}}`:                 errMediaNode, // mime_type not a string
	} {
		if err := b.detectedMediaJob(parseObj(t, c)); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", c, err, want)
		}
	}
}

func TestDetectedTextAndVoiceKillSwitch(t *testing.T) {
	t.Setenv(EnvNodeDetectedText, "1")
	s := New(Config{Logf: func(string, ...any) {}})
	b := newBot(s, "ct")
	defer b.stop()
	det := `{"token":"1:x","senderName":"A","msg":{"chat":{"id":-5,"type":"group"},"from":{"id":5,"first_name":"A"},"message_id":1,`
	for _, c := range []string{
		det + `"voice":{"file_id":"v"},"photo":[{"file_id":"p"}]}}`, // the voice branch, not the photo's
		det + `"audio":{"file_id":"a"}}}`,
		det + `"text":"hi"}}`,
		det + `"photo":[],"sticker":{"file_id":"s"}}}`, // an empty photo array is the text branch
	} {
		if err := b.detectedMediaJob(parseObj(t, c)); !errors.Is(err, errNotMedia) {
			t.Errorf("%s: %v, want the kill switch's", c, err)
		}
	}
}

func TestRecentGroupImages(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "astra-app", "groups", "media")
	if got := recentGroupImages(home, -7, 60_000, 1e12); got != nil {
		t.Fatalf("no dir: %v", got)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	const now = 1_700_000_100_000
	for _, n := range []string{
		"-7_photo_1700000040000.jpg",         // exactly 60 s old: kept (<=)
		"-7_photo_1700000039999.jpg",         // 1 ms too old
		"-7_photo_1700000050000.PNG",         // /i
		"-7_photo_1700000060000.x.jpeg",      // the timestamp before the first dot
		"-7_photo_1700000070000.gif",         // not jpg/jpeg/png
		"-7_photo_abc.jpg",                   // no timestamp
		"-7_photo_x_photo_1700000080000.jpg", // the first _photo_<digits>. wins: this one
		"-7_photo_1700000090000.jpg",
		"-7_photo_1700000200000.jpg",  // in the future: kept
		"-70_photo_1700000090000.jpg", // another chat
		"-7_doc_1700000090000.jpg",
		"-7_photo_1700000095000.jpKg", // not ASCII
	} {
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := recentGroupImages(home, -7, 60_000, now)
	var names []string
	for _, p := range got {
		names = append(names, filepath.Base(p))
	}
	want := []string{"-7_photo_1700000050000.PNG", "-7_photo_1700000060000.x.jpeg", "-7_photo_1700000090000.jpg", "-7_photo_1700000200000.jpg", "-7_photo_x_photo_1700000080000.jpg"}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("got %v\nwant %v", names, want)
	}
	// U+1F600's lead surrogate (0xD83D) sorts before U+FFFF in UTF-16, after it in UTF-8.
	if !utf16Less("a\U0001F600", "a\uFFFF") || utf16Less("a\uFFFF", "a\U0001F600") {
		t.Error("utf16Less is not UTF-16 order")
	}
}

func TestSanitizeFileName(t *testing.T) {
	cases := map[string]string{
		"notes.txt":         "notes.txt",
		"pic.PNG":           "pic.PNG",
		"report (1).pdf":    "report (1).pdf",
		"../evil:name?.pdf": "_evil_name_.pdf",
		`a\b/c*d"e<f>g|h`:   "a_b_c_d_e_f_g_h",
		"a\x00b\nc\x7fd.md": "abcd.md",
		"..":                "file",
		".":                 "file",
		"   ...   ":         "file",
		"":                  "file",
		" .hidden. ":        "hidden",
		"a...b..txt":        "a.b.txt",
	}
	for in, want := range cases {
		if got := sanitizeFileName(in, "file"); got != want {
			t.Errorf("sanitizeFileName(%q) = %q, want %q", in, got, want)
		}
		if !safeName(sanitizeFileName(in, "file")) {
			t.Errorf("sanitizeFileName(%q) failed safeName", in)
		}
	}
}

func TestMediaSystemProxyDownload(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dbPath := filepath.Join(t.TempDir(), "alma.db")
	if _, err := schema.Migrate(context.Background(), dbPath); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO app_settings (id, settings_data, created_at, updated_at) VALUES ('default', '{"network":{"proxy":{"enabled":true,"type":"system"}}}', '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var proxiedPaths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		proxiedPaths = append(proxiedPaths, r.URL.Path)
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/getFile"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"result":{"file_path":"documents/via_proxy.pdf"}}`))
		case strings.HasSuffix(r.URL.Path, "/documents/via_proxy.pdf"):
			_, _ = w.Write([]byte("%PDF-proxy"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	// Local HTTP CONNECT proxy tunneling to upstream (providers.NetRequest uses CONNECT like undici ProxyAgent).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	upstreamAddr := strings.TrimPrefix(upstream.URL, "http://")
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				req, err := http.ReadRequest(br)
				if err != nil || req.Method != http.MethodConnect {
					return
				}
				up, err := net.Dial("tcp", upstreamAddr)
				if err != nil {
					_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
					return
				}
				defer up.Close()
				_, _ = io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
				go func() { _, _ = io.Copy(up, br) }()
				_, _ = io.Copy(c, up)
			}()
		}
	}()

	// Non-loopback host so netFetcher invokes ResolveSystemProxy instead of bypassing loopback.
	t.Setenv(authbase.Env, "http://tg-proxy-test.invalid")
	var resolvedTargets []string
	s := New(Config{
		DB:   func() *sql.DB { return db },
		Logf: func(string, ...any) {},
		ResolveSystemProxy: func(_ context.Context, target string) (string, error) {
			resolvedTargets = append(resolvedTargets, target)
			return "http://" + ln.Addr().String(), nil
		},
	})
	defer s.Close()
	b := newBot(s, "proxy-bot")
	defer b.stop()

	var got []inboundMessage
	b.deliverHook = func(m inboundMessage) { got = append(got, m) }

	body := parseObj(t, `{"token":"1:tok","isGroup":false,"msg":{"chat":{"id":42,"type":"private"},"from":{"id":42,"first_name":"Alice"},"message_id":10,"document":{"file_id":"doc-proxy","file_name":"report.pdf","mime_type":"application/pdf"}}}`)
	if err := b.mediaJob(body); err != nil {
		t.Fatalf("mediaJob failed under system proxy: %v", err)
	}
	if len(resolvedTargets) != 2 {
		t.Fatalf("expected ResolveSystemProxy called for getFile + file download, got %v", resolvedTargets)
	}
	if len(proxiedPaths) != 2 {
		t.Fatalf("expected 2 proxied requests, got %v", proxiedPaths)
	}
	if len(got) != 1 || len(got[0].filePaths) != 1 {
		t.Fatalf("expected 1 delivered turn with 1 fileAttachment, got %+v", got)
	}
	raw, err := os.ReadFile(got[0].filePaths[0].path)
	if err != nil || string(raw) != "%PDF-proxy" {
		t.Fatalf("downloaded file = %q, %v", string(raw), err)
	}
}

func TestMediaDocumentErrorsAndHTTPStatus(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/getFile") {
			var req struct {
				FileID string `json:"file_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			switch req.FileID {
			case "too-big":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"Bad Request: file is too big"}`))
			case "http-404":
				_, _ = w.Write([]byte(`{"ok":true,"result":{"file_path":"documents/missing.pdf"}}`))
			default:
				http.NotFound(w, r)
			}
			return
		}
		if strings.HasSuffix(r.URL.Path, "/documents/missing.pdf") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<html>404 Not Found</html>"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	t.Setenv(authbase.Env, srv.URL)

	var sent []struct {
		method string
		body   string
	}
	s := New(Config{
		Logf: func(string, ...any) {},
		Send: func(_ context.Context, _, method string, body []byte) (any, error) {
			sent = append(sent, struct {
				method string
				body   string
			}{method, string(body)})
			return parsed(t, `{"ok":true,"result":{"message_id":999}}`), nil
		},
	})
	defer s.Close()
	b := newBot(s, "err-bot")
	defer b.stop()

	var delivered []inboundMessage
	b.deliverHook = func(m inboundMessage) { delivered = append(delivered, m) }

	// 1. file is too big with empty caption -> replies to user with 20 MB explanation, no turn delivered
	if err := b.mediaJob(parseObj(t, `{"token":"1:tok","isGroup":false,"msg":{"chat":{"id":42,"type":"private"},"from":{"id":42,"first_name":"A"},"message_id":11,"document":{"file_id":"too-big","file_name":"huge.pdf"}}}`)); err != nil {
		t.Fatalf("too-big: %v", err)
	}
	if len(delivered) != 0 {
		t.Fatalf("expected no turn on empty-caption failure, got %+v", delivered)
	}
	if len(sent) != 1 || !strings.Contains(sent[0].body, "20 MB") || !strings.Contains(sent[0].body, "huge.pdf") {
		t.Fatalf("expected user-visible 20 MB error reply, got %+v", sent)
	}

	// 2. file is too big WITH caption -> forwards caption + failure note (preserving replyContext)
	if err := b.mediaJob(parseObj(t, `{"token":"1:tok","isGroup":false,"replyContext":"[Replying to Bob]","msg":{"chat":{"id":42,"type":"private"},"from":{"id":42,"first_name":"A"},"message_id":12,"caption":"please check","document":{"file_id":"too-big","file_name":"huge.pdf"}}}`)); err != nil {
		t.Fatalf("too-big caption: %v", err)
	}
	if len(delivered) != 1 || !strings.Contains(delivered[0].text, "[Replying to Bob]") || !strings.Contains(delivered[0].text, "please check") || !strings.Contains(delivered[0].text, "20 MB") {
		t.Fatalf("unexpected caption failure turn: %+v", delivered)
	}

	// 3. Non-200 HTTP download -> NOT written to disk, user notified
	sent = nil
	if err := b.mediaJob(parseObj(t, `{"token":"1:tok","isGroup":false,"msg":{"chat":{"id":42,"type":"private"},"from":{"id":42,"first_name":"A"},"message_id":13,"document":{"file_id":"http-404","file_name":"broken.pdf"}}}`)); err != nil {
		t.Fatalf("http-404: %v", err)
	}
	mediaDir := filepath.Join(home, ".config", "astra-app", "chats", "media")
	entries, _ := os.ReadDir(mediaDir)
	for _, e := range entries {
		if strings.Contains(e.Name(), "broken.pdf") {
			t.Fatalf("non-200 HTTP body should not have been saved to disk: %s", e.Name())
		}
	}
	if len(sent) != 1 || !strings.Contains(sent[0].body, "HTTP 404") {
		t.Fatalf("expected HTTP 404 error reply, got %+v", sent)
	}
}

func TestMediaDocumentSanitizeReplyContextAndGroupBatching(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	oldDebounce := mediaGroupDebounce
	mediaGroupDebounce = 40 * time.Millisecond
	t.Cleanup(func() { mediaGroupDebounce = oldDebounce })

	files := map[string]string{
		"d-evil": "documents/evil.pdf",
		"d-txt":  "documents/notes.txt",
		"d-zip":  "documents/archive.zip",
		"d-g1":   "documents/one.pdf",
		"d-g2":   "documents/two.txt",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/getFile") {
			var req struct {
				FileID string `json:"file_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			p, ok := files[req.FileID]
			if !ok {
				_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: invalid file_id"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"file_path":"` + p + `"}}`))
			return
		}
		for _, p := range files {
			if strings.HasSuffix(r.URL.Path, "/"+p) {
				_, _ = w.Write([]byte("CONTENT:" + p))
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	t.Setenv(authbase.Env, srv.URL)

	s := New(Config{Logf: func(string, ...any) {}})
	defer s.Close()
	b := newBot(s, "doc-bot")
	defer b.stop()

	var mu sync.Mutex
	var delivered []inboundMessage
	b.deliverHook = func(m inboundMessage) {
		mu.Lock()
		delivered = append(delivered, m)
		mu.Unlock()
	}

	// 1. Single document with traversal/illegal chars + replyContext -> sanitized, replyContext preserved, immediate delivery
	if err := b.mediaJob(parseObj(t, `{"token":"1:tok","isGroup":false,"replyContext":"[Replying to Alice]","msg":{"chat":{"id":42,"type":"private"},"from":{"id":42,"first_name":"Bob"},"message_id":21,"caption":"check this","document":{"file_id":"d-evil","file_name":"../evil:name?.pdf","mime_type":"application/pdf"}}}`)); err != nil {
		t.Fatalf("single doc: %v", err)
	}
	mu.Lock()
	if len(delivered) != 1 {
		mu.Unlock()
		t.Fatalf("expected immediate delivery, got %d", len(delivered))
	}
	m0 := delivered[0]
	mu.Unlock()
	if !strings.HasPrefix(m0.text, "[Replying to Alice] check this") {
		t.Fatalf("replyContext not preserved: %q", m0.text)
	}
	if len(m0.filePaths) != 1 || m0.filePaths[0].name != "_evil_name_.pdf" {
		t.Fatalf("unexpected fileAttachment: %+v", m0.filePaths)
	}
	if !strings.HasSuffix(m0.filePaths[0].path, "-_evil_name_.pdf") {
		t.Fatalf("saved path not sanitized: %q", m0.filePaths[0].path)
	}
	if _, err := os.Stat(m0.filePaths[0].path); err != nil {
		t.Fatalf("sanitized file not written: %v", err)
	}

	// 2. Group background document download also sanitizes ../evil:name?.pdf safely
	info, _, err := b.groupMediaJob(parseObj(t, `{"token":"1:tok","msg":{"chat":{"id":-100,"type":"group"},"from":{"id":42,"first_name":"Bob"},"message_id":22,"document":{"file_id":"d-evil","file_name":"../evil:name?.pdf"}}}`))
	if err != nil {
		t.Fatalf("groupMediaJob failed on traversal filename: %v", err)
	}
	if !strings.Contains(info, "_evil_name_.pdf]") {
		t.Fatalf("groupMediaJob info not sanitized: %q", info)
	}

	// 3. TurnInput FileUIPart: PDF & TXT get FileUIPart, ZIP gets text path only
	pdfPath := m0.filePaths[0].path
	txtPath := filepath.Join(home, "notes.txt")
	zipPath := filepath.Join(home, "archive.zip")
	_ = os.WriteFile(txtPath, []byte("hello notes"), 0o644)
	_ = os.WriteFile(zipPath, []byte("PKZIP"), 0o644)
	in := b.turnInputLocal(42, 42, "msg\n\n[User sent a file: notes.txt, saved to: "+txtPath+"]", "bob", nil, false, nil, []fileAttachment{
		{path: pdfPath, name: "_evil_name_.pdf", mimeType: "application/pdf"},
		{path: txtPath, name: "notes.txt", mimeType: "text/plain"},
		{path: zipPath, name: "archive.zip", mimeType: "application/zip"},
	})
	if in == nil {
		t.Fatal("turnInputLocal returned nil")
	}
	parts, _ := in.Val("parts").([]any)
	if len(parts) != 3 { // 1 text + PDF + TXT (no ZIP)
		t.Fatalf("expected 3 parts (text + pdf + txt, excluding zip), got %d: %s", len(parts), jsonx.MarshalString(parts))
	}
	p1 := parts[1].(*jsonx.Object)
	if p1.Val("type") != "file" || p1.Val("mediaType") != "application/pdf" || p1.Val("filename") != "_evil_name_.pdf" ||
		p1.Val("url") != "data:application/pdf;base64,"+base64.StdEncoding.EncodeToString([]byte("CONTENT:documents/evil.pdf")) {
		t.Fatalf("unexpected PDF FileUIPart: %s", jsonx.MarshalString(p1))
	}
	p2 := parts[2].(*jsonx.Object)
	if p2.Val("type") != "file" || p2.Val("mediaType") != "text/plain" || p2.Val("filename") != "notes.txt" ||
		p2.Val("url") != "data:text/plain;base64,"+base64.StdEncoding.EncodeToString([]byte("hello notes")) {
		t.Fatalf("unexpected TXT FileUIPart: %s", jsonx.MarshalString(p2))
	}

	// 4. Multi-document media_group_id batching -> single combined turn with both files + caption
	if err := b.mediaJob(parseObj(t, `{"token":"1:tok","isGroup":false,"msg":{"chat":{"id":42,"type":"private"},"from":{"id":42,"first_name":"Bob","username":"bob"},"message_id":30,"media_group_id":"doc-grp-1","caption":"compare both","document":{"file_id":"d-g1","file_name":"one.pdf","mime_type":"application/pdf"}}}`)); err != nil {
		t.Fatalf("group doc 1: %v", err)
	}
	if err := b.mediaJob(parseObj(t, `{"token":"1:tok","isGroup":false,"msg":{"chat":{"id":42,"type":"private"},"from":{"id":42,"first_name":"Bob","username":"bob"},"message_id":31,"media_group_id":"doc-grp-1","document":{"file_id":"d-g2","file_name":"two.txt","mime_type":"text/plain"}}}`)); err != nil {
		t.Fatalf("group doc 2: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(delivered)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(delivered) != 2 {
		t.Fatalf("expected 1 batched turn (total 2), got %d", len(delivered))
	}
	batched := delivered[1]
	if !strings.HasPrefix(batched.text, "compare both\n\n") || !strings.Contains(batched.text, "one.pdf") || !strings.Contains(batched.text, "two.txt") {
		t.Fatalf("unexpected batched text: %q", batched.text)
	}
	if len(batched.filePaths) != 2 || batched.filePaths[0].name != "one.pdf" || batched.filePaths[1].name != "two.txt" {
		t.Fatalf("unexpected batched filePaths: %+v", batched.filePaths)
	}
}
