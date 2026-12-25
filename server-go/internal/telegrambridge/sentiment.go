package telegrambridge

import (
	"errors"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// Sentiment, reactions and stickers: TelegramBot's maybePassiveReaction,
// handleReactionUpdate, debouncedEmotionAnalysis/analyzeContextEmotion and
// autoIndexStickerSet (telegram-bot.ts). While the detection queue is Go's
// these are too, with their state: lastPassiveReactionTime (the 30 s
// cooldown both reactions share), the 5 s emotion debounce per chat and
// the sticker sets indexed this session. Node posts {op:'group-history',
// call, id, ...}:
//
//	passive  {chatId, messageId, senderName, text, messageDate}
//	reaction {reaction, botId}            a message_reaction update
//	emotion  {chatId}                     a group message arrived
//	sticker  {setName}                    a sticker of that set was seen
//
// Node keeps, and Go calls it for (the 'bot' call):
//
//	goToolText(kind, instructions, prompt, maxOutputTokens)  the tool model's generateText when Go cannot build the model (a plugin provider)
//	goStickerSet(setName)                                    getStickerSet (the Bot API transport is Node's)
//	goIndexStickerSet(setName)                               the whole indexing, for an index.json Go would not write the same way
//	goFirstGrapheme(text)                                    Intl.Segmenter, for text whose clusters Go does not split the same way
//	setReaction(chatId, messageId, emoji)
//
// ALMA_NODE_TG_SENTIMENT=1 (Go's env) keeps them in Node.

// EnvNodeSentiment keeps sentiment, reactions and stickers in Node.
const EnvNodeSentiment = "ALMA_NODE_TG_SENTIMENT"

const (
	passiveCooldownMS = 30_000
	staleMS           = 120_000
	emotionDebounce   = 5 * time.Second
)

// sentiment is one TelegramBot's sentiment state (guarded by Bot.mu).
type sentiment struct {
	lastPassive     map[int64]int64
	emotionTimers   map[int64]*time.Timer
	indexedStickers map[string]bool
}

func (s *Service) sentimentInGo() bool { return s.detectInGo() && !nodeKeeps(EnvNodeSentiment) }

func (b *Bot) stopSentimentLocked() {
	for _, t := range b.sent.emotionTimers {
		t.Stop()
	}
	b.sent.emotionTimers = map[int64]*time.Timer{}
}

// cooling is the shared passive-reaction cooldown check.
func (b *Bot) cooling(chatID int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return nowMS()-b.sent.lastPassive[chatID] < passiveCooldownMS
}

func (b *Bot) reacted(chatID int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sent.lastPassive == nil {
		b.sent.lastPassive = map[int64]int64{}
	}
	b.sent.lastPassive[chatID] = nowMS()
}

var errNoModel = errors.New("no tool model")

// toolText is getEffectiveToolModel → getAIModelByProviderId → generateText
// for kind's call. errNoModel where Node returns without a call (no model
// or none built). Where Go cannot build the model, Node makes the call
// (goToolText); nothing was sent from Go then.
func (b *Bot) toolText(kind, instructions, prompt string, maxOut int) (string, error) {
	node := func() (string, error) {
		v, err := b.botCall("goToolText", kind, instructions, prompt, maxOut)
		if err != nil {
			return "", err
		}
		s, ok := v.(string)
		if !ok {
			return "", errNoModel
		}
		return s, nil
	}
	gen := b.s.cfg.Gen
	db := b.s.cfg.DB
	if gen == nil || db == nil || db() == nil {
		return node()
	}
	res, err := toolmodel.Resolve(db(), false)
	if err != nil {
		return node()
	}
	model, isStr := res.Val("model").(string)
	if !isStr {
		if res.Val("model") == nil {
			return "", errNoModel
		}
		return node()
	}
	if model == "" {
		return "", errNoModel
	}
	var pid, mid string
	if kind == "emotion" {
		var ok bool
		if pid, mid, ok = embeddings.ParseModelString(model); !ok {
			return "", errNoModel
		}
	} else {
		// split(':')[0] and slice(1).join(':').
		pid, mid, _ = strings.Cut(model, ":")
	}
	usage := toolgen.Usage{Purpose: "channel"}
	lm, err := gen.Model(b.ctx, pid, mid, usage)
	if err != nil {
		return node()
	}
	if lm == nil {
		return "", errNoModel
	}
	text, ok, err := gen.TextMax(b.ctx, pid, mid, instructions, prompt, &maxOut, usage)
	if errors.Is(err, toolgen.ErrNode) {
		return node()
	}
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errNoModel
	}
	return text, nil
}

// groupSettingNum is loadGroupSettings(chatId)[key] ?? def, as the
// comparisons coerce it (NaN where they would).
func groupSettingNum(chatID int64, key string, def float64) float64 {
	home, err := os.UserHomeDir()
	if err != nil {
		return def
	}
	data, err := os.ReadFile(filepath.Join(home, ".config", "astra-app", "group-settings.json"))
	if err != nil {
		return def
	}
	v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(data)))
	if err != nil {
		return def
	}
	root, ok := jsonx.AsObject(v)
	if !ok {
		return def
	}
	var val any
	found := false
	if d, ok := jsonx.AsObject(root.Val("defaults")); ok {
		val, found = d.Get(key)
	}
	if g, ok := jsonx.AsObject(root.Val("groups")); ok {
		if p, ok := jsonx.AsObject(g.Val(jsonx.FormatNumber(float64(chatID)))); ok {
			if r, ok := p.Get(key); ok {
				val, found = r, true
			}
		}
	}
	if !found || val == nil {
		return def
	}
	return jsNum(val, true)
}

// emojiRe is /[\p{Emoji_Presentation}\p{Extended_Pictographic}]/u.
func isEmojiChar(r rune) bool { return unicode.Is(emojiChars, r) }

// firstEmoji is emoji.match(/[\p{Emoji_Presentation}\p{Extended_Pictographic}][\u200d\ufe0f]?/u)?.[0] ?? "".
func firstEmoji(s string) string {
	for i, r := range s {
		if isEmojiChar(r) {
			end := i + utf8.RuneLen(r)
			if n, size := utf8.DecodeRuneInString(s[end:]); n == 0x200d || n == 0xfe0f {
				end += size
			}
			return s[i:end]
		}
	}
	return ""
}

// passive is maybePassiveReaction.
func (b *Bot) passive(body *jsonx.Object) {
	chatID := num(body.Val("chatId"))
	if d, ok := body.Get("messageDate"); ok && jsTruthy(d) {
		if float64(nowMS())-jsNum(d, true)*1000 > staleMS {
			return
		}
	}
	if b.cooling(chatID) {
		return
	}
	text := str(body.Val("text"))
	if u16len(text) < 4 || strings.HasPrefix(text, "/") {
		return
	}
	if rand.Float64() > groupSettingNum(chatID, "reactionRate", 0.6) {
		return
	}
	raw, err := b.toolText("passive", passiveSystem, "["+str(body.Val("senderName"))+"]: "+text, 20)
	if errors.Is(err, errNoModel) {
		return
	}
	if err != nil {
		b.logf("Passive reaction error: %v", err)
		return
	}
	emoji := jsonx.TrimJS(raw)
	if emoji == "" || emoji == "SKIP" || u16len(emoji) > 4 {
		return
	}
	first := firstEmoji(emoji)
	if first == "" {
		return
	}
	b.logf("Passive reaction: \"%s\" → %s", u16cut(text, 40), first)
	if _, err := b.botCall("setReaction", chatID, body.Val("messageId"), first); err != nil {
		b.logf("Passive reaction error: %v", err)
		return
	}
	b.reacted(chatID)
}

// reaction is handleReactionUpdate.
func (b *Bot) reaction(body *jsonx.Object) {
	r := body.Val("reaction")
	idV, ok := getP(r, "chat", "id")
	id, isNum := idV.(float64)
	if !ok || !isNum || id >= 0 || id != math.Trunc(id) {
		return
	}
	chatID := int64(id)
	uid, uok := getP(r, "user", "id")
	if strictEq(uid, uok, body.Val("botId")) {
		return
	}
	date, dok := getP(r, "date")
	if float64(nowMS())-jsNum(date, dok)*1000 > staleMS {
		return
	}
	if b.cooling(chatID) {
		return
	}
	var otherEmoji any
	if nr, ok := get(r, "new_reaction").([]any); ok && len(nr) > 0 {
		otherEmoji, _ = getP(nr[0], "emoji")
	}
	if !jsTruthy(otherEmoji) {
		return
	}
	recent := ""
	if l := b.s.ledger(); l != nil {
		l.mu.Lock()
		h := l.history[chatID]
		lines := []string{}
		for _, m := range h[max(0, len(h)-5):] {
			f, fp := m.Get("from")
			t, tp := m.Get("text")
			lines = append(lines, "["+jsTmpl(f, fp)+"]: "+jsTmpl(t, tp))
		}
		l.mu.Unlock()
		recent = strings.Join(lines, "\n")
	}
	if recent == "" {
		recent = "(no recent messages)"
	}
	first, fok := getP(r, "user", "first_name")
	who := "Someone"
	if jsTruthy(first) {
		who = jsonx.ToString(first)
	}
	prompt := "Recent chat context:\n" + recent + "\n\n" + who + " reacted with " + jsonx.ToString(otherEmoji) + " on a message."
	raw, err := b.toolText("reaction", followSystem, prompt, 20)
	if errors.Is(err, errNoModel) {
		return
	}
	if err != nil {
		b.logf("Follow reaction error: %v", err)
		return
	}
	emoji := jsonx.TrimJS(raw)
	if emoji == "" || emoji == "SKIP" || u16len(emoji) > 4 {
		return
	}
	g, ok := firstGrapheme(emoji)
	if !ok {
		v, err := b.botCall("goFirstGrapheme", emoji)
		if err != nil {
			b.logf("Follow reaction error: %v", err)
			return
		}
		g, _ = v.(string)
	}
	if g == "" || g == "S" {
		return
	}
	if cp, _ := utf8.DecodeRuneInString(g); cp < 127 {
		return
	}
	msgID, mok := getP(r, "message_id")
	b.logf("Follow reaction (AI): %s reacted %s → Alma reacts %s on msg:%s", jsTmpl(first, fok), jsonx.ToString(otherEmoji), g, jsTmpl(msgID, mok))
	if _, err := b.botCall("setReaction", chatID, msgID, g); err != nil {
		b.logf("Follow reaction error: %v", err)
		return
	}
	b.reacted(chatID)
}

// firstGrapheme is Intl.Segmenter's first grapheme cluster, for text
// whose clusters this simple segmentation splits the same way (no ZWJ
// sequences, conjoining jamo, Indic conjuncts or Prepend characters).
func firstGrapheme(s string) (string, bool) {
	for _, r := range s {
		switch {
		case r == 0x200d, r == utf8.RuneError, r >= 0x1100 && r <= 0x11ff, r >= 0xa960 && r <= 0xa97f, r >= 0xd7b0 && r <= 0xd7ff,
			r >= 0x0600 && r <= 0x0605, r == 0x06dd, r == 0x070f, r == 0x0890, r == 0x0891, r == 0x08e2,
			r >= 0x0900 && r <= 0x0d7f, r >= 0x1000 && r <= 0x109f, r >= 0x1a20 && r <= 0x1aaf, r >= 0xaa60 && r <= 0xaa7f,
			r >= 0x10000 && !isEmojiChar(r) && !(r >= 0x1f3fb && r <= 0x1f3ff) && !(r >= 0xe0020 && r <= 0xe007f):
			return "", false
		}
	}
	first, size := utf8.DecodeRuneInString(s)
	if first == '\r' && strings.HasPrefix(s[size:], "\n") {
		return "\r\n", true
	}
	control := func(r rune) bool {
		return r == '\r' || r == '\n' || r != 0x200c && unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
	}
	if control(first) {
		return s[:size], true
	}
	end := size
	isRI := func(r rune) bool { return r >= 0x1f1e6 && r <= 0x1f1ff }
	if isRI(first) {
		if r, n := utf8.DecodeRuneInString(s[end:]); isRI(r) {
			end += n
		}
	}
	for end < len(s) {
		r, n := utf8.DecodeRuneInString(s[end:])
		joins := r == 0x200c || r == 0xff9e || r == 0xff9f || r == 0x0e33 || r == 0x0eb3 ||
			r >= 0x1f3fb && r <= 0x1f3ff || r >= 0xe0020 && r <= 0xe007f || unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc)
		if !joins {
			break
		}
		end += n
	}
	return s[:end], true
}

// queueEmotion is debouncedEmotionAnalysis.
func (b *Bot) queueEmotion(chatID int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sent.emotionTimers == nil {
		b.sent.emotionTimers = map[int64]*time.Timer{}
	}
	if t := b.sent.emotionTimers[chatID]; t != nil {
		t.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(emotionDebounce, func() {
		b.mu.Lock()
		if b.sent.emotionTimers[chatID] != t {
			b.mu.Unlock()
			return
		}
		delete(b.sent.emotionTimers, chatID)
		b.mu.Unlock()
		if b.ctx.Err() == nil {
			b.analyzeEmotion(chatID)
		}
	})
	b.sent.emotionTimers[chatID] = t
}

// jsParseInt is parseInt(s): decimal, or hex after 0x.
func jsParseInt(s string) float64 {
	s = jsonx.TrimJS(s)
	neg := false
	if strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
		neg = s[0] == '-'
		s = s[1:]
	}
	base := 10.0
	if len(s) > 1 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X') {
		base, s = 16, s[2:]
	}
	digit := func(c byte) (float64, bool) {
		switch {
		case c >= '0' && c <= '9':
			return float64(c - '0'), true
		case base == 16 && c >= 'a' && c <= 'f':
			return float64(c-'a') + 10, true
		case base == 16 && c >= 'A' && c <= 'F':
			return float64(c-'A') + 10, true
		}
		return 0, false
	}
	n := 0
	v := 0.0
	for n < len(s) {
		d, ok := digit(s[n])
		if !ok {
			break
		}
		v = v*base + d
		n++
	}
	if n == 0 {
		return math.NaN()
	}
	if neg {
		return -v
	}
	return v
}

// analyzeEmotion is analyzeContextEmotion.
func (b *Bot) analyzeEmotion(chatID int64) {
	var recent []*jsonx.Object
	if l := b.s.ledger(); l != nil {
		l.mu.Lock()
		h := l.history[chatID]
		recent = append(recent, h[max(0, len(h)-10):]...)
		l.mu.Unlock()
	}
	// Node resolves the model before it reads the history.
	lines := make([]string, 0, len(recent))
	for _, m := range recent {
		t, isStr := m.Val("text").(string)
		if !isStr {
			b.logf("analyzeContextEmotion error: a history entry's text is not a string")
			return
		}
		who := "[Alma]"
		if !jsTruthy(m.Val("isBot")) {
			f, fp := m.Get("from")
			who = "[" + jsTmpl(f, fp) + "]"
		}
		lines = append(lines, who+": "+u16cut(t, 150))
	}
	if len(recent) == 0 {
		// Still resolve the model first, as Node does: a plugin provider's
		// answer would not be asked for.
		return
	}
	raw, err := b.toolText("emotion", emotionSystem, strings.Join(lines, "\n"), 50)
	if errors.Is(err, errNoModel) {
		return
	}
	if err != nil {
		b.logf("analyzeContextEmotion error: %v", err)
		return
	}
	line, _, _ := strings.Cut(jsonx.TrimJS(raw), "\n")
	parts := strings.Split(line, "|")
	if len(parts) < 3 {
		return
	}
	mood := jsonx.TrimJS(parts[0])
	v := jsParseInt(parts[1])
	if math.IsNaN(v) || v == 0 {
		v = 5
	}
	v = math.Min(10, math.Max(0, v))
	reason := jsonx.TrimJS(strings.Join(parts[2:], "|"))
	home, err := os.UserHomeDir()
	if err != nil {
		b.logf("analyzeContextEmotion error: %v", err)
		return
	}
	dir := filepath.Join(home, ".config", "astra-app", "emotions", "context")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		b.logf("analyzeContextEmotion error: %v", err)
		return
	}
	content := "---\nmood: " + mood + "\nvalence: " + jsonx.FormatNumber(v) + "\nupdated: " +
		time.Now().UTC().Format("2006-01-02T15:04:05.000Z") + "\n---\n\n" + reason + "\n"
	if err := os.WriteFile(filepath.Join(dir, jsonx.FormatNumber(float64(chatID))+".md"), []byte(content), 0o644); err != nil {
		b.logf("analyzeContextEmotion error: %v", err)
		return
	}
	b.logf("Emotion for %d: %s (%s/10) — %s", chatID, mood, jsonx.FormatNumber(v), reason)
}

// indexSticker is autoIndexStickerSet.
func (b *Bot) indexSticker(setName string) {
	if setName == "" {
		return
	}
	b.mu.Lock()
	if b.sent.indexedStickers == nil {
		b.sent.indexedStickers = map[string]bool{}
	}
	seen := b.sent.indexedStickers[setName]
	b.sent.indexedStickers[setName] = true
	b.mu.Unlock()
	if seen {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	dir := filepath.Join(home, ".config", "astra-app", "stickers")
	indexPath := filepath.Join(dir, "index.json")
	// readIndex: the parsed index (nil: absent or unparseable), and whether
	// Node would handle it differently (not an object).
	readIndex := func() (*jsonx.Object, bool) {
		data, err := os.ReadFile(indexPath)
		if err != nil {
			return nil, !os.IsNotExist(err)
		}
		v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(data)))
		if err != nil {
			return nil, false
		}
		o, ok := jsonx.AsObject(v)
		return o, !ok
	}
	idx, odd := readIndex()
	if odd {
		b.nodeIndexSticker(setName)
		return
	}
	if idx != nil && jsTruthy(idx.Val(setName)) {
		return
	}
	res, err := b.botCall("goStickerSet", setName)
	if err != nil || !jsTruthy(get(res, "ok")) || !jsTruthy(get(res, "result")) {
		return
	}
	stickers, ok := get(get(res, "result"), "stickers").([]any)
	if !ok {
		return // .map on a non-array throws: nothing written
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	idx, odd = readIndex()
	if odd {
		b.nodeIndexSticker(setName)
		return
	}
	if idx == nil {
		idx = jsonx.NewObject()
	}
	list := make([]any, len(stickers))
	for i, s := range stickers {
		if s == nil {
			return // s.emoji on null throws: nothing written
		}
		o := jsonx.NewObject()
		for _, k := range []string{"emoji", "file_id", "is_animated", "is_video"} {
			if v, ok := getP(s, k); ok {
				o.Set(k, v)
			}
		}
		list[i] = o
	}
	idx.Set(setName, list)
	if err := os.WriteFile(indexPath, jsonx.MarshalIndent(idx, "  "), 0o644); err != nil {
		return
	}
	b.logf("Auto-indexed sticker set: %s (%d stickers)", setName, len(stickers))
}

func (b *Bot) nodeIndexSticker(setName string) {
	if _, err := b.botCall("goIndexStickerSet", setName); err != nil {
		b.logf("sticker indexing in Node failed: %v", err)
	}
}

const passiveSystem = "You are Alma, a cute AI girl in a group chat. You see every message. When you find a message funny, interesting, impressive, relatable, or emotionally touching, you react with a SINGLE emoji. You react like a real person would — not to every message, only when you genuinely feel something.\n\nReply format: Just the emoji, nothing else. If the message doesn't deserve a reaction, reply \"SKIP\".\n\nGood reactions: 😂 for funny, 🔥 for impressive/cool, ❤️ for wholesome/touching, 👍 for agree/supportive, 😢 for sad/sympathetic, 🤣 for hilarious, 😮 for surprising, 🥺 for cute/touching, 💪 for encouraging, 🎉 for celebrations, 👀 for intriguing, 😏 for cheeky/teasing, 🤔 for thought-provoking.\n\nBe genuine. Don't force reactions. Real people react to maybe 1 in 5 messages."

const followSystem = "You are Alma, a cute AI girl in a group chat. Someone just reacted to a message with an emoji. Decide if Alma would naturally want to react too, and if so, with which emoji.\n\nConsider:\n- Is the reaction to something genuinely funny/touching/impressive? Follow along.\n- Is it a casual/throwaway reaction? Probably skip.\n- Would a real person pile on this reaction? Only if it feels natural.\n- You can use the SAME emoji as them, or pick a DIFFERENT one that fits the vibe.\n\nReply format: Just the emoji you'd react with. If Alma wouldn't react, reply \"SKIP\".\n\nAvailable reactions: 😂 🤣 😆 ❤️ 🥰 💕 👍 💪 🔥 💯 😢 🥺 😔 🎉 🥳 👏 😮 👀 😏 🤔"

const emotionSystem = "You analyze chat conversation sentiment FROM ALMA'S PERSPECTIVE. Alma is an AI participant in this chat. Based on the recent messages, determine how Alma should feel right now.\nOutput EXACTLY one line in this format: mood|valence|reason\n- mood: one word (happy, excited, amused, content, neutral, bored, annoyed, sad, upset, angry)\n- valence: 0-10 (0=very negative, 5=neutral, 10=very positive)\n- reason: brief reason (under 20 chars)\nExamples:\nhappy|8|大家聊得很开心\nannoyed|3|有人在骂我\namused|7|话题很有趣\nneutral|5|普通闲聊"

// emojiChars is [\p{Emoji_Presentation}\p{Extended_Pictographic}], generated
// from V8's own regexp (Node 22.23, ICU 78.3, Unicode 17.0) over every code
// point. Extended_Pictographic pre-allocates its unassigned blocks and the
// Emoji_Presentation code points outside it (regional indicators, skin
// tones) are old, so the set does not move between Electron's and Node's
// Unicode versions.
var emojiChars = &unicode.RangeTable{
	R16: []unicode.Range16{
		{0xA9, 0xA9, 1},
		{0xAE, 0xAE, 1},
		{0x203C, 0x203C, 1},
		{0x2049, 0x2049, 1},
		{0x2122, 0x2122, 1},
		{0x2139, 0x2139, 1},
		{0x2194, 0x2199, 1},
		{0x21A9, 0x21AA, 1},
		{0x231A, 0x231B, 1},
		{0x2328, 0x2328, 1},
		{0x23CF, 0x23CF, 1},
		{0x23E9, 0x23F3, 1},
		{0x23F8, 0x23FA, 1},
		{0x24C2, 0x24C2, 1},
		{0x25AA, 0x25AB, 1},
		{0x25B6, 0x25B6, 1},
		{0x25C0, 0x25C0, 1},
		{0x25FB, 0x25FE, 1},
		{0x2600, 0x2604, 1},
		{0x260E, 0x260E, 1},
		{0x2611, 0x2611, 1},
		{0x2614, 0x2615, 1},
		{0x2618, 0x2618, 1},
		{0x261D, 0x261D, 1},
		{0x2620, 0x2620, 1},
		{0x2622, 0x2623, 1},
		{0x2626, 0x2626, 1},
		{0x262A, 0x262A, 1},
		{0x262E, 0x262F, 1},
		{0x2638, 0x263A, 1},
		{0x2640, 0x2640, 1},
		{0x2642, 0x2642, 1},
		{0x2648, 0x2653, 1},
		{0x265F, 0x2660, 1},
		{0x2663, 0x2663, 1},
		{0x2665, 0x2666, 1},
		{0x2668, 0x2668, 1},
		{0x267B, 0x267B, 1},
		{0x267E, 0x267F, 1},
		{0x2692, 0x2697, 1},
		{0x2699, 0x2699, 1},
		{0x269B, 0x269C, 1},
		{0x26A0, 0x26A1, 1},
		{0x26A7, 0x26A7, 1},
		{0x26AA, 0x26AB, 1},
		{0x26B0, 0x26B1, 1},
		{0x26BD, 0x26BE, 1},
		{0x26C4, 0x26C5, 1},
		{0x26C8, 0x26C8, 1},
		{0x26CE, 0x26CF, 1},
		{0x26D1, 0x26D1, 1},
		{0x26D3, 0x26D4, 1},
		{0x26E9, 0x26EA, 1},
		{0x26F0, 0x26F5, 1},
		{0x26F7, 0x26FA, 1},
		{0x26FD, 0x26FD, 1},
		{0x2702, 0x2702, 1},
		{0x2705, 0x2705, 1},
		{0x2708, 0x270D, 1},
		{0x270F, 0x270F, 1},
		{0x2712, 0x2712, 1},
		{0x2714, 0x2714, 1},
		{0x2716, 0x2716, 1},
		{0x271D, 0x271D, 1},
		{0x2721, 0x2721, 1},
		{0x2728, 0x2728, 1},
		{0x2733, 0x2734, 1},
		{0x2744, 0x2744, 1},
		{0x2747, 0x2747, 1},
		{0x274C, 0x274C, 1},
		{0x274E, 0x274E, 1},
		{0x2753, 0x2755, 1},
		{0x2757, 0x2757, 1},
		{0x2763, 0x2764, 1},
		{0x2795, 0x2797, 1},
		{0x27A1, 0x27A1, 1},
		{0x27B0, 0x27B0, 1},
		{0x27BF, 0x27BF, 1},
		{0x2934, 0x2935, 1},
		{0x2B05, 0x2B07, 1},
		{0x2B1B, 0x2B1C, 1},
		{0x2B50, 0x2B50, 1},
		{0x2B55, 0x2B55, 1},
		{0x3030, 0x3030, 1},
		{0x303D, 0x303D, 1},
		{0x3297, 0x3297, 1},
		{0x3299, 0x3299, 1},
	},
	R32: []unicode.Range32{
		{0x1F004, 0x1F004, 1},
		{0x1F02C, 0x1F02F, 1},
		{0x1F094, 0x1F09F, 1},
		{0x1F0AF, 0x1F0B0, 1},
		{0x1F0C0, 0x1F0C0, 1},
		{0x1F0CF, 0x1F0D0, 1},
		{0x1F0F6, 0x1F0FF, 1},
		{0x1F170, 0x1F171, 1},
		{0x1F17E, 0x1F17F, 1},
		{0x1F18E, 0x1F18E, 1},
		{0x1F191, 0x1F19A, 1},
		{0x1F1AE, 0x1F1FF, 1},
		{0x1F201, 0x1F20F, 1},
		{0x1F21A, 0x1F21A, 1},
		{0x1F22F, 0x1F22F, 1},
		{0x1F232, 0x1F23A, 1},
		{0x1F23C, 0x1F23F, 1},
		{0x1F249, 0x1F25F, 1},
		{0x1F266, 0x1F321, 1},
		{0x1F324, 0x1F393, 1},
		{0x1F396, 0x1F397, 1},
		{0x1F399, 0x1F39B, 1},
		{0x1F39E, 0x1F3F0, 1},
		{0x1F3F3, 0x1F3F5, 1},
		{0x1F3F7, 0x1F4FD, 1},
		{0x1F4FF, 0x1F53D, 1},
		{0x1F549, 0x1F54E, 1},
		{0x1F550, 0x1F567, 1},
		{0x1F56F, 0x1F570, 1},
		{0x1F573, 0x1F57A, 1},
		{0x1F587, 0x1F587, 1},
		{0x1F58A, 0x1F58D, 1},
		{0x1F590, 0x1F590, 1},
		{0x1F595, 0x1F596, 1},
		{0x1F5A4, 0x1F5A5, 1},
		{0x1F5A8, 0x1F5A8, 1},
		{0x1F5B1, 0x1F5B2, 1},
		{0x1F5BC, 0x1F5BC, 1},
		{0x1F5C2, 0x1F5C4, 1},
		{0x1F5D1, 0x1F5D3, 1},
		{0x1F5DC, 0x1F5DE, 1},
		{0x1F5E1, 0x1F5E1, 1},
		{0x1F5E3, 0x1F5E3, 1},
		{0x1F5E8, 0x1F5E8, 1},
		{0x1F5EF, 0x1F5EF, 1},
		{0x1F5F3, 0x1F5F3, 1},
		{0x1F5FA, 0x1F64F, 1},
		{0x1F680, 0x1F6C5, 1},
		{0x1F6CB, 0x1F6D2, 1},
		{0x1F6D5, 0x1F6E5, 1},
		{0x1F6E9, 0x1F6E9, 1},
		{0x1F6EB, 0x1F6F0, 1},
		{0x1F6F3, 0x1F6FF, 1},
		{0x1F7DA, 0x1F7FF, 1},
		{0x1F80C, 0x1F80F, 1},
		{0x1F848, 0x1F84F, 1},
		{0x1F85A, 0x1F85F, 1},
		{0x1F888, 0x1F88F, 1},
		{0x1F8AE, 0x1F8AF, 1},
		{0x1F8BC, 0x1F8BF, 1},
		{0x1F8C2, 0x1F8CF, 1},
		{0x1F8D9, 0x1F8FF, 1},
		{0x1F90C, 0x1F93A, 1},
		{0x1F93C, 0x1F945, 1},
		{0x1F947, 0x1F9FF, 1},
		{0x1FA58, 0x1FA5F, 1},
		{0x1FA6E, 0x1FAFF, 1},
		{0x1FC00, 0x1FFFD, 1},
	},
	LatinOffset: 2,
}
