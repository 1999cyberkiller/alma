// Package weixinbot is the WeChat (微信) bot's transport in Go: WeixinBot
// (electron/channels/weixin-bot.ts) against the iLink Bot API — the
// getupdates poll and its cursor, the at-least-once dedupe, the merging of
// a user's consecutive messages, quote (ref_msg) restoring, the CDN media
// download and upload (AES-128-ECB), the typing loop, and the sends (text,
// media, voice). Its state files in <userData>/weixin-state — cursor.json,
// context-tokens.json, recent-texts.json — have this process as their only
// writer while the bot is Go's; credentials.json is the QR login's
// (internal/weixin). The brain (internal/weixinbridge) answers each merged
// message through Config.OnMessage.
package weixinbot

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Media is a MediaAttachment: a downloaded image, audio, video or file.
type Media struct {
	Type     string // image | audio | video | file
	Data     []byte
	MimeType string
	FileName string
}

// Reply is a WeixinReply: text, then a voice (sent as an audio file), then
// media files.
type Reply struct {
	Text       string
	MediaFiles []string
	Voice      []byte
}

// Handler answers one (merged) message; an error is sent back as
// "⚠️ Error:\n<message>".
type Handler func(userID, text, contextToken string, media []Media) (Reply, error)

// Config is what the bot needs.
type Config struct {
	// StateDir is <userData>/weixin-state.
	StateDir  string
	HTTP      *http.Client
	OnMessage Handler
	Logf      func(format string, args ...any)
	// LogDir is where the day's weixin-bot log goes (os.tmpdir()/alma-logs).
	LogDir string
	// Debounce, MediaWait and TypingEvery override the merge waits (1.5s,
	// 15s) and the typing interval (10s): unit tests only.
	Debounce, MediaWait, TypingEvery time.Duration
}

const (
	staleTokenErrcode = -14
	staleTokenPause   = time.Hour
	staleTokenRecheck = 5 * time.Second
	minEmptyPoll      = time.Second
	contextTokensFile = "context-tokens.json"
	msgTypeUser       = 1
	itemText          = 1
	itemImage         = 2
	itemVoice         = 3
	itemFile          = 4
	itemVideo         = 5
	typingMax         = 10 * time.Minute
)

type credentials struct {
	botToken, baseURL string
}

type pending struct {
	msgs     []*jsonx.Object
	timer    *time.Timer
	hasMedia bool
	hasText  bool
}

// Bot is one WeixinBot.
type Bot struct {
	cfg    Config
	recent *recentTexts

	mu            sync.Mutex
	running       bool
	loggedIn      bool
	tokenStale    bool
	startedAt     any // ms, or nil
	lastEventTime any // ms, or nil
	creds         *credentials
	contextTokens map[string]string
	contextOrder  []string
	seen          *seenSet
	pending       map[string]*pending
	cancel        context.CancelFunc
	loopDone      chan struct{}
}

// LogDir is os.tmpdir()/alma-logs, where the bot's and the bridge's day
// logs go.
func LogDir() string { return filepath.Join(os.TempDir(), "astra-app-logs") }

// New is new WeixinBot(onMessage): the saved login and its context tokens.
func New(cfg Config) *Bot {
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	if cfg.LogDir == "" {
		cfg.LogDir = LogDir()
	}
	if cfg.Debounce == 0 {
		cfg.Debounce = 1500 * time.Millisecond
	}
	if cfg.MediaWait == 0 {
		cfg.MediaWait = 15 * time.Second
	}
	if cfg.TypingEvery == 0 {
		cfg.TypingEvery = 10 * time.Second
	}
	b := &Bot{
		cfg:           cfg,
		recent:        newRecentTexts(2000, filepath.Join(cfg.StateDir, "recent-texts.json")),
		contextTokens: map[string]string{},
		seen:          newSeenSet(1000),
		pending:       map[string]*pending{},
	}
	if c := b.loadCredentials(); c != nil {
		b.creds = c
		b.loggedIn = true
		b.loadContextTokens()
	}
	return b
}

func (b *Bot) client() *http.Client {
	if b.cfg.HTTP != nil {
		return b.cfg.HTTP
	}
	return http.DefaultClient
}

// logf is debugLog: the day's weixin-bot log and the server log.
func (b *Bot) logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	now := time.Now().UTC()
	if err := os.MkdirAll(b.cfg.LogDir, 0o755); err == nil {
		if f, err := os.OpenFile(filepath.Join(b.cfg.LogDir, "weixin-bot-"+now.Format("2006-01-02")+".log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			_, _ = f.WriteString(now.Format("2006-01-02T15:04:05.000Z") + " " + msg + "\n")
			_ = f.Close()
		}
	}
	b.cfg.Logf("%s", msg)
}

// ── state files ──

func (b *Bot) loadCredentials() *credentials {
	data, err := os.ReadFile(filepath.Join(b.cfg.StateDir, "credentials.json"))
	if err != nil {
		return nil
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return nil
	}
	o, ok := jsonx.AsObject(v)
	if !ok || !jsonx.Truthy(o.Val("bot_token")) {
		return nil
	}
	return &credentials{botToken: jsonx.ToString(o.Val("bot_token")), baseURL: jsonx.ToString(o.Val("base_url"))}
}

func (b *Bot) loadContextTokens() {
	b.contextTokens = map[string]string{}
	b.contextOrder = nil
	data, err := os.ReadFile(filepath.Join(b.cfg.StateDir, contextTokensFile))
	if err != nil {
		return
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	for _, k := range o.Keys() {
		if t, ok := o.Val(k).(string); ok && t != "" {
			b.setContextToken(k, t)
		}
	}
}

// setContextToken is Map.set: a new key goes last. Caller holds mu (or
// owns b).
func (b *Bot) setContextToken(user, token string) {
	if _, ok := b.contextTokens[user]; !ok {
		b.contextOrder = append(b.contextOrder, user)
	}
	b.contextTokens[user] = token
}

// forgetContextToken drops a user's expired token, unless a newer message
// has already replaced it; their next message brings a fresh one.
func (b *Bot) forgetContextToken(user, token string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.contextTokens[user] != token {
		return
	}
	delete(b.contextTokens, user)
	for i, k := range b.contextOrder {
		if k == user {
			b.contextOrder = append(b.contextOrder[:i:i], b.contextOrder[i+1:]...)
			break
		}
	}
	b.saveContextTokens()
}

// saveContextTokens is saveContextTokens: JSON.stringify(Object.fromEntries)
// at mode 0600. Caller holds mu.
func (b *Bot) saveContextTokens() {
	o := jsonx.NewObject()
	for _, k := range b.contextOrder {
		o.Set(k, b.contextTokens[k])
	}
	file := filepath.Join(b.cfg.StateDir, contextTokensFile)
	err := os.MkdirAll(b.cfg.StateDir, 0o755)
	if err == nil {
		err = os.WriteFile(file, jsonx.Marshal(o), 0o600)
	}
	if err == nil {
		err = os.Chmod(file, 0o600)
	}
	if err != nil {
		b.logf("[WeixinBot] Saving context tokens failed: %v", err)
	}
}

func (b *Bot) saveCursor(cursor any) {
	_ = os.MkdirAll(b.cfg.StateDir, 0o755)
	_ = os.WriteFile(filepath.Join(b.cfg.StateDir, "cursor.json"), jsonx.Marshal(obj("cursor", cursor)), 0o644)
}

func (b *Bot) loadCursor() any {
	data, err := os.ReadFile(filepath.Join(b.cfg.StateDir, "cursor.json"))
	if err != nil {
		return ""
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return ""
	}
	o, ok := jsonx.AsObject(v)
	if !ok || !jsonx.Truthy(o.Val("cursor")) {
		return ""
	}
	return o.Val("cursor")
}

func (b *Bot) contextToken(user string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.contextTokens[user]
}

func (b *Bot) credentials() *credentials {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.creds
}

// ── lifecycle and state ──

// Start is start(): the poll loop, when there is a login.
func (b *Bot) Start() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running {
		return
	}
	if b.creds == nil {
		b.mu.Unlock()
		b.logf("[WeixinBot] No credentials, cannot start")
		b.mu.Lock()
		return
	}
	b.running = true
	b.startedAt = float64(time.Now().UnixMilli())
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	done := make(chan struct{})
	b.loopDone = done
	go b.loop(ctx, done)
}

// Stop is stop(): the loop ends (its in-flight poll is cancelled) and the
// recent texts are written.
func (b *Bot) Stop() {
	b.logf("[WeixinBot] Stopping...")
	b.mu.Lock()
	b.running = false
	cancel, done := b.cancel, b.loopDone
	b.cancel, b.loopDone = nil, nil
	b.startedAt = nil
	for u, p := range b.pending {
		p.timer.Stop()
		delete(b.pending, u)
	}
	b.mu.Unlock()
	b.recent.flush()
	if cancel != nil {
		cancel()
		<-done
	}
}

// Adopt is adoptGoLogin: the QR login saved credentials.json; take it up
// and run the loop.
func (b *Bot) Adopt() {
	c := b.loadCredentials()
	if c == nil {
		return
	}
	b.mu.Lock()
	b.creds = c
	b.loggedIn = true
	b.tokenStale = false
	b.mu.Unlock()
	b.Start()
}

// Forget is forgetLoginForGo: doLogout's in-memory half (the QR login's
// logout removes the files).
func (b *Bot) Forget() {
	b.Stop()
	b.mu.Lock()
	b.creds = nil
	b.loggedIn = false
	b.contextTokens = map[string]string{}
	b.contextOrder = nil
	b.mu.Unlock()
}

// IsLoggedIn is isLoggedIn(): sends reach WeChat (without credentials they
// are dropped silently).
func (b *Bot) IsLoggedIn() bool { return b.credentials() != nil }

// UserLoggedIn is isUserLoggedIn(): a login in memory, or one saved since.
func (b *Bot) UserLoggedIn() bool {
	b.mu.Lock()
	if b.loggedIn {
		b.mu.Unlock()
		return true
	}
	b.mu.Unlock()
	c := b.loadCredentials()
	if c == nil {
		return false
	}
	b.mu.Lock()
	b.creds = c
	b.loggedIn = true
	b.mu.Unlock()
	return true
}

// TokenStale is isTokenStale().
func (b *Bot) TokenStale() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.tokenStale
}

// Running is isRunning().
func (b *Bot) Running() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.running
}

// Status is getStatus().
func (b *Bot) Status() *jsonx.Object {
	logged := b.UserLoggedIn()
	b.mu.Lock()
	defer b.mu.Unlock()
	return obj(
		"running", b.running,
		"loggedIn", logged && !b.tokenStale,
		"startedAt", b.startedAt,
		"lastEventTime", b.lastEventTime,
		"logFile", filepath.Join(b.cfg.LogDir, "weixin-bot-"+time.Now().UTC().Format("2006-01-02")+".log"),
	)
}

// sleep is this.sleep: false when the loop was stopped.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ── the poll loop ──

func (b *Bot) loop(ctx context.Context, done chan struct{}) {
	defer close(done)
	cursor := b.loadCursor()
	errs := 0
	if c := b.credentials(); c != nil {
		b.logf("[WeixinBot] Starting poll loop, base: %s", c.baseURL)
	}
	defer func() {
		b.logf("[WeixinBot] Poll loop ended")
		b.mu.Lock()
		if b.loopDone == done {
			b.running = false
		}
		b.mu.Unlock()
	}()
	for ctx.Err() == nil {
		started := time.Now()
		c := b.credentials()
		if c == nil {
			return
		}
		v, err := b.apiPost(ctx, c.baseURL, "/ilink/bot/getupdates", obj("get_updates_buf", cursor, "base_info", baseInfo()), c.botToken)
		if err == nil {
			errs = 0
			err = b.handleUpdates(ctx, c, v, &cursor, started)
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			errs++
			if errs >= 3 {
				b.logf("[WeixinBot] 3 consecutive errors, pausing 30s: %v", err)
				sleep(ctx, 30*time.Second)
				errs = 0
			} else {
				b.logf("[WeixinBot] getUpdates error: %v", err)
				sleep(ctx, 2*time.Second)
			}
		}
	}
}

func num(v any) (float64, bool) { f, ok := v.(float64); return f, ok }

// handleUpdates is one getupdates answer; an error counts as the poll's.
func (b *Bot) handleUpdates(ctx context.Context, c *credentials, v any, cursor *any, started time.Time) error {
	resp, ok := jsonx.AsObject(v)
	if !ok {
		return errors.New("Cannot read properties of null (reading 'errcode')")
	}
	if e, _ := num(resp.Val("errcode")); e == staleTokenErrcode || func() bool { r, _ := num(resp.Val("ret")); return r == staleTokenErrcode }() {
		b.mu.Lock()
		was := b.tokenStale
		b.tokenStale = true
		b.mu.Unlock()
		if !was {
			b.logf("[WeixinBot] Bot token is stale (errcode -14), pausing polls for 1h; scan the QR again to resume sooner")
		}
		until := time.Now().Add(staleTokenPause)
		for ctx.Err() == nil && time.Now().Before(until) {
			if cur := b.credentials(); cur == nil || cur.botToken != c.botToken {
				break
			}
			sleep(ctx, staleTokenRecheck)
		}
		return nil
	}
	msgs, _ := resp.Val("msgs").([]any)
	if len(msgs) > 0 {
		b.logf("[WeixinBot] getUpdates: %d msgs, raw: %s", len(msgs), prefix(jsonx.MarshalString(msgs), 1000))
	}
	if e, has := resp.Get("errcode"); has && e != nil {
		if f, ok := e.(float64); !ok || f != 0 {
			b.logf("[WeixinBot] getUpdates errcode: %s %s", jsonx.ToString(e), jsonx.ToString(resp.Val("errmsg")))
			sleep(ctx, 5*time.Second)
			return nil
		}
	}
	if buf := resp.Val("get_updates_buf"); jsonx.Truthy(buf) {
		*cursor = buf
		b.saveCursor(buf)
	}
	b.mu.Lock()
	b.tokenStale = false
	b.mu.Unlock()
	raw := resp.Val("msgs")
	if raw != nil {
		if _, ok := raw.([]any); !ok {
			return errors.New("msgs is not iterable")
		}
	}
	if len(msgs) == 0 && time.Since(started) < minEmptyPoll {
		sleep(ctx, minEmptyPoll)
	}
	for _, m := range msgs {
		msg, ok := jsonx.AsObject(m)
		if !ok {
			return errors.New("Cannot read properties of null (reading 'message_type')")
		}
		if t, _ := num(msg.Val("message_type")); t != msgTypeUser || !isNum(msg.Val("message_type")) {
			continue
		}
		key := jsString(msg, "from_user_id") + ":" + jsString(msg, "message_id")
		b.mu.Lock()
		dup := b.seen.checkAndMark(key)
		b.mu.Unlock()
		if dup {
			b.logf("[WeixinBot] Duplicate delivery ignored: %s", jsString(msg, "message_id"))
			continue
		}
		if _, ok := msg.Val("item_list").([]any); !ok {
			return errors.New("Cannot read properties of undefined (reading 'map')")
		}
		b.mu.Lock()
		b.lastEventTime = float64(time.Now().UnixMilli())
		b.mu.Unlock()
		b.rememberInbound(msg)
		b.enqueue(msg)
	}
	return nil
}

func isNum(v any) bool { _, ok := v.(float64); return ok }

// jsString is `${o[k]}`.
func jsString(o *jsonx.Object, k string) string {
	v, has := o.Get(k)
	if !has {
		return "undefined"
	}
	return jsonx.ToString(v)
}

func items(msg *jsonx.Object) []*jsonx.Object {
	arr, _ := msg.Val("item_list").([]any)
	out := make([]*jsonx.Object, 0, len(arr))
	for _, v := range arr {
		if o, ok := jsonx.AsObject(v); ok {
			out = append(out, o)
		} else {
			out = append(out, jsonx.NewObject())
		}
	}
	return out
}

func itemType(it *jsonx.Object) float64 {
	if n, ok := it.Val("type").(int); ok { // an item built here
		return float64(n)
	}
	t, _ := num(it.Val("type"))
	return t
}

// sub is it[k] as an object (an empty one when absent).
func sub(o *jsonx.Object, k string) *jsonx.Object {
	if s, ok := jsonx.AsObject(o.Val(k)); ok {
		return s
	}
	return jsonx.NewObject()
}

func strVal(o *jsonx.Object, k string) string { s, _ := o.Val(k).(string); return s }

// rememberInbound remembers an inbound message's text under every id it
// carries.
func (b *Bot) rememberInbound(msg *jsonx.Object) {
	var text strings.Builder
	ids := idsOf(msg)
	for _, it := range items(msg) {
		switch itemType(it) {
		case itemText:
			text.WriteString(jsTextOr(sub(it, "text_item").Val("text")))
		case itemVoice:
			text.WriteString(jsTextOr(sub(it, "voice_item").Val("text")))
		}
		ids = append(ids, idsOf(it)...)
	}
	b.recent.remember(ids, text.String())
}

// jsTextOr is `v ?? ”` joined as a string.
func jsTextOr(v any) string {
	if v == nil {
		return ""
	}
	return jsonx.ToString(v)
}

func (b *Bot) enqueue(msg *jsonx.Object) {
	user := jsString(msg, "from_user_id")
	hasText, hasMedia := false, false
	for _, it := range items(msg) {
		t := itemType(it)
		if t == itemText && jsonx.TrimJS(strVal(sub(it, "text_item"), "text")) != "" || t == itemVoice && jsonx.TrimJS(strVal(sub(it, "voice_item"), "text")) != "" {
			hasText = true
		}
		if t == itemImage || t == itemVideo || t == itemFile || t == itemVoice && !jsonx.Truthy(sub(it, "voice_item").Val("text")) {
			hasMedia = true
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.pending[user]
	if p != nil {
		p.timer.Stop()
		p.msgs = append(p.msgs, msg)
		p.hasText = p.hasText || hasText
		p.hasMedia = p.hasMedia || hasMedia
		if p.hasMedia && p.hasText {
			b.flushLocked(user)
			return
		}
		wait := b.cfg.Debounce
		if p.hasMedia && !p.hasText {
			wait = b.cfg.MediaWait
		}
		p.timer = time.AfterFunc(wait, func() { b.flush(user, p) })
		return
	}
	wait := b.cfg.Debounce
	if hasMedia && !hasText {
		wait = b.cfg.MediaWait
	}
	p = &pending{msgs: []*jsonx.Object{msg}, hasMedia: hasMedia, hasText: hasText}
	p.timer = time.AfterFunc(wait, func() { b.flush(user, p) })
	b.pending[user] = p
}

func (b *Bot) flush(user string, p *pending) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pending[user] != p {
		return
	}
	b.flushLocked(user)
}

func (b *Bot) flushLocked(user string) {
	p := b.pending[user]
	if p == nil {
		return
	}
	delete(b.pending, user)
	go b.process(user, p.msgs)
}

func isMediaItem(it *jsonx.Object) bool {
	switch itemType(it) {
	case itemImage, itemVideo, itemFile, itemVoice:
		return true
	}
	return false
}

func downloadable(m *jsonx.Object) bool {
	return jsonx.Truthy(m.Val("encrypt_query_param")) || jsonx.Truthy(m.Val("full_url"))
}

// process is processMessages: one or more messages of a user as one
// request.
func (b *Bot) process(user string, msgs []*jsonx.Object) {
	latest := ""
	var all []*jsonx.Object
	for _, m := range msgs {
		if t := m.Val("context_token"); jsonx.Truthy(t) {
			latest = jsonx.ToString(t)
		}
		all = append(all, items(m)...)
	}
	if latest != "" {
		b.mu.Lock()
		if b.contextTokens[user] != latest {
			b.setContextToken(user, latest)
			b.saveContextTokens()
		}
		b.mu.Unlock()
	}
	var text strings.Builder
	for _, it := range all {
		switch itemType(it) {
		case itemText:
			t := sub(it, "text_item").Val("text")
			if !jsonx.Truthy(t) {
				continue
			}
			itemText := jsonx.ToString(t)
			if ref, ok := jsonx.AsObject(it.Val("ref_msg")); ok {
				mi, hasMI := jsonx.AsObject(ref.Val("message_item"))
				if !(hasMI && isMediaItem(mi)) {
					ctx := quoteContext(ref, b.recent)
					if strings.Contains(ctx, "无法还原") {
						b.logf("[WeixinBot] unrestorable ref_msg: %s", prefix(jsonx.MarshalString(ref), 500))
					}
					if ctx != "" {
						itemText = ctx + "\n" + itemText
					}
				}
			}
			text.WriteString(itemText)
		case itemVoice:
			if t := sub(it, "voice_item").Val("text"); jsonx.Truthy(t) {
				text.WriteString(jsonx.ToString(t))
			}
		}
	}
	var media []*jsonx.Object
	for _, it := range all {
		t := itemType(it)
		if t == itemImage && downloadable(sub(sub(it, "image_item"), "media")) ||
			t == itemVideo && downloadable(sub(sub(it, "video_item"), "media")) ||
			t == itemFile && downloadable(sub(sub(it, "file_item"), "media")) ||
			t == itemVoice && downloadable(sub(sub(it, "voice_item"), "media")) && !jsonx.Truthy(sub(it, "voice_item").Val("text")) {
			media = append(media, it)
		}
		if t == itemText {
			if mi, ok := jsonx.AsObject(sub(it, "ref_msg").Val("message_item")); ok && isMediaItem(mi) {
				media = append(media, mi)
			}
		}
	}
	msgText := text.String()
	if jsonx.TrimJS(msgText) == "" && len(media) == 0 {
		return
	}
	var atts []Media
	for _, it := range media {
		if a := b.downloadItem(it); a != nil {
			atts = append(atts, *a)
		}
	}
	b.logf("[WeixinBot] Message from %s : %s media: %d (merged %d msgs)", user, prefix(msgText, 100), len(atts), len(msgs))
	stop := b.startTyping(user)
	reply, err := b.cfg.OnMessage(user, msgText, latest, atts)
	stop()
	if err == nil {
		err = b.SendReply(context.Background(), user, reply)
	}
	if err != nil {
		b.logf("[WeixinBot] Handler error: %v", err)
		if err := b.SendText(context.Background(), user, "⚠️ Error:\n"+err.Error()); err != nil {
			b.logf("[WeixinBot] processMessages error: %v", err)
		}
	}
}

// ── typing ──

func (b *Bot) sendTyping(user string) {
	c := b.credentials()
	if c == nil {
		return
	}
	tok := b.contextToken(user)
	if tok == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	v, err := b.apiPost(ctx, c.baseURL, "/ilink/bot/getconfig", obj("ilink_user_id", user, "context_token", tok, "base_info", baseInfo()), c.botToken)
	if err != nil {
		return
	}
	cfg, _ := jsonx.AsObject(v)
	if cfg == nil || !jsonx.Truthy(cfg.Val("typing_ticket")) {
		return
	}
	_, _ = b.apiPost(ctx, c.baseURL, "/ilink/bot/sendtyping", obj("ilink_user_id", user, "typing_ticket", cfg.Val("typing_ticket"), "status", 1, "base_info", baseInfo()), c.botToken)
}

// startTyping is startTypingLoop: a typing indicator now and every 10s,
// for at most 10 minutes; the returned func stops it.
func (b *Bot) startTyping(user string) func() {
	done := make(chan struct{})
	var once sync.Once
	go func() {
		start := time.Now()
		t := time.NewTicker(b.cfg.TypingEvery)
		defer t.Stop()
		go b.sendTyping(user)
		for {
			select {
			case <-done:
				return
			case <-t.C:
				if time.Since(start) > typingMax {
					return
				}
				go b.sendTyping(user)
			}
		}
	}()
	return func() { once.Do(func() { close(done) }) }
}
