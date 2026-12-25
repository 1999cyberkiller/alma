package telegrambridge

import (
	"context"
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/schema"
	"github.com/yetone/alma/server-go/internal/store"
)

// G41: the image a turn made and the files its tool results name are sent
// here ('deliver-media', 'images'), not by Node's MessageBridge.
func TestG41DeliverMedia(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "alma.db")
	if _, err := schema.Migrate(context.Background(), dbPath); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, th := range []string{"t1", "t2", "t3"} {
		if _, err := db.Exec(`INSERT INTO chat_threads (id, title, created_at, updated_at) VALUES (?, 'T', 'c', 'u')`, th); err != nil {
			t.Fatal(err)
		}
	}
	addMsg := func(thread, id, msg string) {
		t.Helper()
		id = thread + "-" + id
		if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, depth, message, timestamp, created_at, updated_at) VALUES (?, ?, 0, ?, ?, 'c', 'u')`, id, thread, msg, id); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"out/a.mp4", "out/song.mp3", "out/r.pdf", ".config/astra-app/selfies/s.jpg"} {
		p := filepath.Join(home, f)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte("DATA-"+filepath.Base(f)), 0o644)
	}
	img := `{"type":"file","mediaType":"image/png","url":"data:image/png;base64,` + base64.StdEncoding.EncodeToString([]byte("IMG")) + `"}`
	ref := `{"type":"file","mediaType":"image/jpeg","url":"data:image/jpeg;base64,UkVG"}`
	addMsg("t1", "1", `{"role":"user","parts":[]}`)
	addMsg("t1", "2", `{"role":"assistant","parts":[`+ref+`,`+img+`,{"type":"tool-Bash","result":"saved ~/out/a.mp4 and /nope/x.png, ~/out/song.mp3 ~/.config/astra-app/selfies/s.jpg ~/out/r.pdf."},{"type":"text","text":"done"}]}`)
	addMsg("t2", "1", `{"role":"assistant","parts":[{"type":"tool-Bash","args":{"command":"alma  selfie take"}},`+img+`]}`)
	addMsg("t3", "1", `{"role":"assistant","parts":[null,`+img+`]}`)

	rec := &sendRec{reply: func(string) (any, error) { return parsed(t, `{"ok":true,"result":true}`), nil }}
	form := &formRec{reply: func(string) (any, error) { return parsed(t, `{"ok":true,"result":{"message_id":88}}`), nil }}
	rig := &ownedRig{settings: `{"telegram":{"enabled":true,"botToken":"tok1"}}`}
	cfg := rig.cfg(t, &rtLog{}, rec)
	cfg.DB = func() *sql.DB { return db }
	cfg.DataDir = dataDir
	cfg.SendForm = form.send
	s := New(cfg)
	defer s.Close()
	s.Boot()
	b := s.owned()
	if b == nil || b.groups == nil {
		t.Fatal("no owned bot")
	}
	// Wait out the socket's first failure (no socket here): it drops every
	// gen, so the ones below come after it, well before the next (3 s on).
	b.mu.Lock()
	b.gens["sentinel"] = &gen{chatID: 1, threadID: "sentinel"}
	b.mu.Unlock()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		b.mu.Lock()
		_, alive := b.gens["sentinel"]
		b.mu.Unlock()
		if !alive {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the socket never failed")
		}
	}
	time.Sleep(50 * time.Millisecond) // (its notice sent)
	rec.take()
	form.take()
	b.groups.mu.Lock()
	b.groups.topics[-100] = float64(7)
	b.groups.mu.Unlock()
	orig := ffmpegRun
	defer func() { ffmpegRun = orig }()
	ffmpegRun = func(_ context.Context, args []string) error {
		return os.WriteFile(args[len(args)-1], []byte("OPUS"), 0o644)
	}
	history := func() []string {
		var out []string
		for _, o := range s.ledger().recent(-100, 20) {
			// (the socket's failure notice to the gen inserted aside: no socket here)
			if txt := jsonx.ToString(o.Val("text")); !strings.Contains(txt, "WebSocket 断连") {
				out = append(out, txt)
			}
		}
		return out
	}

	// The last image, then the tool results' files in the turn's topic: a
	// video, the audio as a voice bubble, a document; no selfie, nothing missing.
	g := &gen{chatID: -100, threadID: "t1"} // (the socket's retries may drop it again)
	b.mu.Lock()
	b.gens["t1"] = g
	b.mu.Unlock()
	out := b.mediaGo(-100, 0, 9, "t1", true)
	if jsonx.MarshalString(out) != `{"sentImages":true}` {
		t.Fatalf("deliver %s", jsonx.MarshalString(out))
	}
	calls, forms := form.take()
	if strings.Join(calls, ",") != "go-telegram sendPhoto,go-telegram sendVideo,go-telegram sendVoice,go-telegram sendDocument" {
		t.Fatalf("calls %q", calls)
	}
	if !samePartsG40(forms[0], []formPart{{"chat_id", "", "", "-100"}, {"photo", "photo.png", "image/png", "IMG"}, {"message_thread_id", "", "", "9"}}) ||
		forms[1][1] != (formPart{"video", "a.mp4", "application/octet-stream", "DATA-a.mp4"}) ||
		forms[2][1] != (formPart{"voice", "voice.ogg", "audio/ogg", "OPUS"}) ||
		forms[3][1] != (formPart{"document", "r.pdf", "application/octet-stream", "DATA-r.pdf"}) {
		t.Fatalf("forms %+v", forms)
	}
	var actions []string // (the gen's own notices aside: no socket here)
	for _, c := range rec.take() {
		if strings.Contains(c, "sendChatAction") {
			actions = append(actions, c)
		}
	}
	if c := actions; len(c) != 4 || c[0] != `go-telegram sendChatAction {"chat_id":-100,"action":"upload_photo","message_thread_id":9}` {
		t.Fatalf("chat actions %q", c)
	}
	if h := strings.Join(history(), "|"); h != " [msg:88] [photo]| [msg:88] [video]| [msg:88] [document]" {
		t.Fatalf("history %q", h)
	}
	b.mu.Lock()
	marked := g.sentImages
	b.mu.Unlock()
	if !marked {
		t.Fatal("the generation was not marked")
	}
	tmps, _ := filepath.Glob(filepath.Join(os.TempDir(), "alma-gen-*.png"))
	if len(tmps) == 0 {
		t.Fatal("no temp image")
	}

	// 'images': the image only; a DM has no topic.
	if out := b.mediaGo(42, 0, 0, "t1", false); jsonx.MarshalString(out) != `{"sent":true}` {
		t.Fatalf("images %s", jsonx.MarshalString(out))
	}
	calls, forms = form.take()
	if len(calls) != 1 || len(forms[0]) != 2 {
		t.Fatalf("dm %q %+v", calls, forms)
	}
	rec.take()

	// A selfie turn goes only to the owner.
	if out := b.mediaGo(-100, 5, 0, "t2", true); jsonx.MarshalString(out) != `{"sentImages":false}` {
		t.Fatalf("selfie %s", jsonx.MarshalString(out))
	}
	if c, _ := form.take(); len(c) != 0 {
		t.Fatalf("selfie sent %q", c)
	}
	_ = os.WriteFile(filepath.Join(home, ".config", "astra-app", "USER.md"), []byte("---\nname: Me\ntelegram_id: \"5\"\n---\n"), 0o644)
	if out := b.mediaGo(-100, 5, 0, "t2", true); jsonx.MarshalString(out) != `{"sentImages":true}` {
		t.Fatalf("owner selfie %s", jsonx.MarshalString(out))
	}
	if _, forms := form.take(); len(forms) != 1 || forms[0][2] != (formPart{"message_thread_id", "", "", "7"}) {
		t.Fatalf("owner selfie %+v", forms)
	}
	rec.take()

	// Node's: a part its scan throws on, an upload Go cannot make, or no
	// message to send with.
	if out := b.mediaGo(-100, 0, 0, "t3", true); out != nil {
		t.Fatalf("null part %s", jsonx.MarshalString(out))
	}
	form.reply = func(string) (any, error) { return nil, ErrSendDefer }
	if out := b.mediaGo(-100, 0, 0, "t1", true); out != nil {
		t.Fatalf("deferred %s", jsonx.MarshalString(out))
	}
	if c, _ := form.take(); len(c) != 1 {
		t.Fatalf("after the deferral %q", c)
	}
	s.cfg.SendForm = nil
	if b.mediaGo(-100, 0, 0, "t1", true) != nil {
		t.Fatal("no SendForm")
	}
}
