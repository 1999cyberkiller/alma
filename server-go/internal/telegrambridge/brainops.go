package telegrambridge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/embeddings"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/msgindex"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// G13e: the calls a private-chat turn still made into its bot in Node
// (MessageBridge.goBridgeCall), done here.
//
//	signals  fatigue (fatigueService.recordMessage), commitment
//	         (detectCommitment), react (detectAndReact)
//	threads  workspace (getWorkspaceIdForChannel), create-thread
//	         (databaseService.createThread), update-thread (updateThread)
//	pending  callbacks / clear-callbacks: the pending reaction, send-voice
//	         and switch callbacks of the turn in flight, with their readers
//	         POST /api/reaction/set and /__alma_go/voice-pending's op
//
// Each group has a kill switch (Go's env), and each follows nodeChannel().
// What Go cannot do the same way still goes to Node through the old call
// before anything was written or sent.
const (
	EnvNodeSignals = "ALMA_NODE_TG_SIGNALS"
	EnvNodeThreads = "ALMA_NODE_TG_THREADS"
	EnvNodePending = "ALMA_NODE_TG_PENDING"
)

func signalsInGo() bool { return !nodeChannel() && !nodeKeeps(EnvNodeSignals) }
func threadsInGo() bool { return !nodeChannel() && !nodeKeeps(EnvNodeThreads) }

// pendingInGo also needs the routes that read the callbacks to be Go's
// (Config.PendingRoutes): otherwise Node's reader would find its registry
// empty.
func (s *Service) pendingInGo() bool {
	return !nodeChannel() && !nodeKeeps(EnvNodePending) && s.cfg.PendingRoutes != nil && s.cfg.PendingRoutes()
}

// --- fatigue ---

var fatigueMu sync.Mutex

const fatigueHourMS = 2 * 60 * 60 * 1000

func fatiguePath() string {
	home := os.Getenv("HOME")
	if home == "" {
		home = os.Getenv("USERPROFILE")
	}
	if home == "" {
		home = "~"
	}
	return filepath.Join(home, ".config", "astra-app", "fatigue.json")
}

// recordFatigue is fatigueService.recordMessage(); false (nothing written)
// for a state file Node would read or write differently.
func (b *Bot) recordFatigue() bool {
	fatigueMu.Lock()
	defer fatigueMu.Unlock()
	return recordFatigueAt(fatiguePath(), time.Now())
}

func recordFatigueAt(p string, at time.Time) bool {
	now := float64(at.UnixMilli())
	defaults := func() *jsonx.Object {
		return obj("fatigue", 0.0, "messageCount", 0.0, "lastMessageTime", now, "lastRestTime", now, "manualSleep", false, "manualWake", false)
	}
	var st *jsonx.Object
	data, err := os.ReadFile(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		st = defaults()
	case err != nil:
		return false
	case !utf8.Valid(data) || strings.Contains(string(data), `\u`):
		return false
	default:
		v, perr := jsonx.Parse(data)
		if perr != nil {
			if json.Valid(data) {
				return false
			}
			st = defaults() // JSON.parse threw: loadState's defaults
			break
		}
		o, ok := jsonx.AsObject(v)
		if !ok {
			return false
		}
		for _, k := range []string{"fatigue", "messageCount", "lastMessageTime"} {
			if _, isNum := o.Val(k).(float64); !isNum {
				return false
			}
		}
		for _, k := range []string{"manualSleep", "manualWake"} {
			if x, has := o.Get(k); has {
				if _, isBool := x.(bool); !isBool {
					return false
				}
			}
		}
		if x, has := o.Get("lastRestTime"); has {
			if _, isNum := x.(float64); !isNum {
				return false
			}
		}
		st = o
	}
	f := func(k string) float64 { v, _ := st.Val(k).(float64); return v }
	// autoWakeCheck
	if st.Val("manualSleep") == true {
		h := at.Hour()
		rest := f("lastRestTime")
		if h >= 8 && h < 22 && now-rest > fatigueHourMS {
			st.Set("manualSleep", false)
			st.Set("fatigue", math.Max(0, f("fatigue")-40))
			st.Set("lastRestTime", now)
			if !saveFatigue(p, st) {
				return true // saveState threw: recordMessage's caller swallows it
			}
			os.Stdout.WriteString("[FatigueService] Auto-wake: morning/daytime, slept 2+ hours\n")
		}
	}
	minutes := (now - f("lastMessageTime")) / 60000
	recovery := minutes * 0.8
	st.Set("fatigue", math.Max(0, f("fatigue")-recovery))
	st.Set("fatigue", math.Min(100, f("fatigue")+1.5))
	st.Set("messageCount", f("messageCount")+1)
	st.Set("lastMessageTime", now)
	if st.Val("manualWake") == true {
		if _, has := st.Get("lastRestTime"); has && now-f("lastRestTime") > fatigueHourMS {
			st.Set("manualWake", false)
		}
	}
	saveFatigue(p, st)
	return true
}

func saveFatigue(p string, st *jsonx.Object) bool {
	if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
		return false
	}
	return os.WriteFile(p, jsonx.MarshalIndent(st, "  "), 0o666) == nil
}

func (b *Bot) fatigue() {
	if signalsInGo() && b.recordFatigue() {
		return
	}
	_, _ = b.call("fatigue", nil)
}

// --- the tool model's yes/no and emoji ---

// signalModel is getEffectiveToolModel + parseModelString: ok false where
// Node returns without a call, node where Node is to decide.
func (b *Bot) signalModel() (pid, mid string, ok, node bool) {
	gen, db := b.s.cfg.Gen, b.s.cfg.DB
	if gen == nil || db == nil || db() == nil {
		return "", "", false, true
	}
	res, err := toolmodel.Resolve(db(), false)
	if err != nil {
		return "", "", false, true
	}
	model, isStr := res.Val("model").(string)
	if !isStr {
		return "", "", false, res.Val("model") != nil
	}
	if model == "" {
		return "", "", false, false
	}
	pid, mid, ok = embeddings.ParseModelString(model)
	return pid, mid, ok, false
}

const reactInstructions = `You analyze the emotion/sentiment of a message and respond with ONLY a single emoji reaction, or "none" if no reaction is appropriate. Only react to messages with clear emotion (happiness, sadness, excitement, humor, love, anger, surprise). For neutral/factual messages, respond "none". Examples: "我好开心" → "❤️", "哈哈哈太搞笑了" → "😂", "今天天气怎样" → "none", "谢谢你" → "❤️", "卧槽" → "😮", "好难过" → "😢", "牛逼" → "🔥"`

// react is detectAndReact(chatId, messageId, text).
func (b *Bot) react(chatID, messageID int64, text string) {
	node := func() { _, _ = b.call("react", obj("chatId", chatID, "messageId", messageID, "text", text)) }
	if !signalsInGo() {
		node()
		return
	}
	pid, mid, ok, toNode := b.signalModel()
	if toNode {
		node()
		return
	}
	if !ok {
		return
	}
	gen := b.s.cfg.Gen
	lm, err := gen.Model(b.ctx, pid, mid, toolgen.Usage{})
	if err != nil {
		node()
		return
	}
	if lm == nil {
		return
	}
	maxOut := 20
	out, ok, err := gen.TextMax(b.ctx, pid, mid, reactInstructions, text, &maxOut, toolgen.Usage{})
	if errors.Is(err, toolgen.ErrNode) {
		node()
		return
	}
	if err != nil || !ok {
		return // detectAndReact's catch
	}
	emoji := jsonx.TrimJS(out)
	if emoji != "" && emoji != "none" && len(utf16.Encode([]rune(emoji))) <= 4 {
		b.setReaction(chatID, messageID, emoji)
	}
}

// commitmentPrompt is message-bridge.ts detectCommitment's, verbatim; its
// look-something-up line ends in two spaces there (kept as a literal so no
// editor strips them).
const commitmentPrompt = `Analyze this chat message and determine if it contains a COMMITMENT or PROMISE to perform an action that requires using tools/commands (like writing files, running commands, searching, fetching data, etc.).

A commitment means the speaker said they WILL DO something concrete (not just chatting/discussing). Examples:
- "我现在就去写" → YES (promised to write something)
- "我帮你查一下" → YES (promised to look something up)` + "  " + `
- "等一下我来处理" → YES (promised to handle something)
- "好的我知道了" → NO (just acknowledging)
- "哈哈确实" → NO (just chatting)
- "这个问题很复杂" → NO (just discussing)
- "我觉得应该这样做" → NO (giving opinion, not committing to act)

Message to analyze:
"%s"

Reply with ONLY "YES" or "NO". Nothing else.`

// cut16 is s.substring(0, n); ok false where the cut splits a surrogate
// pair (a lone surrogate a Go string cannot carry).
func cut16(s string, n int) (string, bool) {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s, true
	}
	if utf16.IsSurrogate(rune(u[n-1])) && u[n-1] < 0xdc00 {
		return "", false
	}
	return string(utf16.Decode(u[:n])), true
}

// commitment is detectCommitment(responseText).
func (b *Bot) commitment(responseText string) bool {
	node := func() bool {
		v, err := b.call("commitment", obj("text", responseText))
		return err == nil && v == true
	}
	if !signalsInGo() {
		return node()
	}
	excerpt, cutOK := cut16(responseText, 300)
	if !cutOK {
		return node()
	}
	pid, mid, ok, toNode := b.signalModel()
	if toNode {
		return node()
	}
	if !ok {
		return false
	}
	gen := b.s.cfg.Gen
	// getUnifiedProvider + getAIModel: no usage tracking; a plugin
	// provider's getAIModelByProviderId is Node's (ErrNode).
	usage := toolgen.Usage{Off: true}
	lm, err := gen.Model(b.ctx, pid, mid, usage)
	if err != nil {
		return node()
	}
	if lm == nil {
		return false
	}
	out, ok, err := gen.Prompt(b.ctx, pid, mid, strings.Replace(commitmentPrompt, "%s", excerpt, 1), usage)
	if errors.Is(err, toolgen.ErrNode) {
		return node()
	}
	if err != nil || !ok {
		return false
	}
	return strings.ToUpper(jsonx.TrimJS(out)) == "YES"
}

// --- threads and workspaces ---

// stripItemIDs is the 'strip-item-ids' call: Go's own rewrite
// (threadshttp.StripStaleItemIDs, then each rewritten row's FTS entry and
// reference links) when the thread ops are Go's, else Node's.
func (b *Bot) stripItemIDs(threadID string) (any, error) {
	if threadsInGo() {
		if db, err := b.db(); err == nil {
			ctx, cancel := b.opCtx()
			defer cancel()
			last, rewritten, err := threadshttp.StripStaleItemIDs(ctx, db, threadID)
			if err == nil {
				for _, id := range rewritten {
					if err := msgindex.Reindex(ctx, db, id, time.Now()); err != nil {
						b.logf("strip-item-ids index %s: %v", id, err)
					}
				}
				b.logf("Stripped stale itemIds from %d messages in thread %s", len(rewritten), threadID)
				var id any
				if last != "" {
					id = last
				}
				return obj("lastAssistantId", id), nil
			}
			b.logf("strip-item-ids in Go: %v (Node's)", err)
		}
	}
	return b.call("strip-item-ids", obj("threadId", threadID))
}

var errThreadsNode = errors.New("threads: Node's")

func (b *Bot) opCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(b.ctx, 30*time.Second)
}

func workspaceExists(ctx context.Context, db *sql.DB, id string) (bool, error) {
	var one int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM "workspaces" WHERE "id" = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// goWorkspace is getWorkspaceIdForChannel('telegram', String(chatId)).
func (b *Bot) goWorkspace(chatKey string) (any, error) {
	db, err := b.db()
	if err != nil || b.s.cfg.Settings == nil || b.s.cfg.DataDir == "" {
		return nil, errThreadsNode
	}
	ctx, cancel := b.opCtx()
	defer cancel()
	st, err := b.s.cfg.Settings(ctx)
	if err != nil {
		return nil, errThreadsNode
	}
	// bound is the value at one place of the settings: the workspace when
	// it exists, "" to fall through.
	bound := func(v any) (string, error) {
		if !jsonx.Truthy(v) {
			return "", nil
		}
		id, ok := v.(string)
		if !ok {
			return "", errThreadsNode
		}
		found, err := workspaceExists(ctx, db, id)
		if err != nil {
			return "", errThreadsNode
		}
		if found {
			return id, nil
		}
		return "", nil
	}
	if st != nil {
		if tg, ok := jsonx.AsObject(st.Val("telegram")); ok {
			cm := tg.Val("channelWorkspaceMap")
			if m, isObj := jsonx.AsObject(cm); isObj {
				id, err := bound(m.Val(chatKey))
				if err != nil || id != "" {
					return id, err
				}
			} else if _, isArr := cm.([]any); isArr {
				return nil, errThreadsNode
			}
		}
		if g, ok := jsonx.AsObject(st.Val("general")); ok {
			id, err := bound(g.Val("defaultWorkspaceId"))
			if err != nil || id != "" {
				return id, err
			}
		}
	}
	// getOrCreateDefaultWorkspace: creating it (a directory and a row) is Node's.
	var id string
	err = db.QueryRowContext(ctx, `SELECT "id" FROM "workspaces" WHERE "path" = ? LIMIT 1`, filepath.Join(b.s.cfg.DataDir, "workspaces", "default")).Scan(&id)
	if err != nil {
		return nil, errThreadsNode
	}
	return id, nil
}

// workspace is the 'workspace' call's workspaceId.
func (b *Bot) workspace(chatID int64) (any, error) {
	if threadsInGo() {
		if id, err := b.goWorkspace(strconv.FormatInt(chatID, 10)); err == nil {
			return id, nil
		}
	}
	ws, err := b.call("workspace", obj("chatId", chatID))
	if err != nil {
		return nil, err
	}
	return get(ws, "workspaceId"), nil
}

func truthyStr(v any) (any, bool) {
	if !jsonx.Truthy(v) {
		return nil, true
	}
	s, ok := v.(string)
	return s, ok
}

// goCreateThread is databaseService.createThread(title, model || undefined,
// workspaceId || undefined, undefined, parentThreadId || undefined).
func (b *Bot) goCreateThread(title string, model, workspaceID, parentThreadID any) (string, error) {
	db, err := b.db()
	if err != nil {
		return "", errThreadsNode
	}
	m, ok1 := truthyStr(model)
	ws, ok2 := truthyStr(workspaceID)
	parent, ok3 := truthyStr(parentThreadID)
	if !ok1 || !ok2 || !ok3 {
		return "", errThreadsNode
	}
	ctx, cancel := b.opCtx()
	defer cancel()
	id := dbrow.NewID()
	now := dbrow.Now()
	// The insert as Drizzle binds it: the given values, the schema defaults
	// (false, 'medium', {}), NULL for the rest.
	if _, err := db.ExecContext(ctx, `INSERT INTO "chat_threads" ("id", "title", "model", "tools", "tools_compact_view", "prompt_app_id", "workspace_id", "artifact_workspace_id", "is_generating", "is_favorited", "is_favorite_pinned", "favorite_pinned_order", "sidebar_pin_slot", "is_incognito", "enable_artifacts", "parent_thread_id", "reasoning_effort", "fast_mode", "skill_ids", "metadata", "created_at", "updated_at")
		VALUES (?, ?, ?, NULL, NULL, NULL, ?, NULL, 0, 0, 0, NULL, NULL, 0, 0, ?, 'medium', NULL, NULL, '{}', ?, ?)`,
		id, title, m, ws, parent, now, now); err != nil {
		return "", err
	}
	return id, nil
}

// goUpdateThread is databaseService.updateThread(threadId, updates).
func (b *Bot) goUpdateThread(threadID string, updates *jsonx.Object) error {
	db, err := b.db()
	if err != nil {
		return errThreadsNode
	}
	ctx, cancel := b.opCtx()
	defer cancel()
	err = threadshttp.WriteTx(ctx, db, func(tx *sql.Tx) error {
		_, err := threadshttp.UpdateThread(tx, threadID, updates, false)
		return err
	})
	if errors.Is(err, httpx.ErrDefer) {
		return errThreadsNode
	}
	return err
}

// updateThread is the 'update-thread' call (title or workspaceId).
func (b *Bot) updateThread(threadID, key string, value any) error {
	if threadsInGo() {
		if s, ok := value.(string); ok {
			err := b.goUpdateThread(threadID, obj(key, s))
			if !errors.Is(err, errThreadsNode) {
				return err
			}
		}
	}
	_, err := b.call("update-thread", obj("threadId", threadID, key, value))
	return err
}

// --- the pending callbacks (tools/setReaction, sendVoice, createThread) ---

type pendingReaction struct {
	bot           *Bot
	chatID        int64
	userMessageID int64
}

type pendingVoice struct {
	bot              *Bot
	chatID, topicID  int64
	threadID         string
	mappingUserID    string
	switchToThreadID string
}

// pending is the module-level callbacks of Node's tools, one slot each.
// The switch callback has no reader left (createThreadTool is not wired
// into any tool set); it is kept so clear-callbacks reads the same.
type pending struct {
	mu       sync.Mutex
	reaction *pendingReaction
	voice    *pendingVoice
	sw       *pendingVoice
}

// setCallbacks is the 'callbacks' call.
func (b *Bot) setCallbacks(chatID int64, mappingUserID string, userMessageID, topicID int64, threadID string) error {
	if !b.s.pendingInGo() {
		_, err := b.call("callbacks", obj("chatId", chatID, "mappingUserId", mappingUserID, "userMessageId", opt(userMessageID), "topicId", opt(topicID), "threadId", threadID))
		return err
	}
	p := &b.s.pend
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sw = &pendingVoice{bot: b, chatID: chatID, mappingUserID: mappingUserID}
	if userMessageID != 0 {
		p.reaction = &pendingReaction{bot: b, chatID: chatID, userMessageID: userMessageID}
	}
	p.voice = &pendingVoice{bot: b, chatID: chatID, topicID: topicID, threadID: threadID}
	return nil
}

// clearCallbacks is the 'clear-callbacks' call.
func (b *Bot) clearCallbacks() {
	if !b.s.pendingInGo() {
		_, _ = b.call("clear-callbacks", nil)
		return
	}
	p := &b.s.pend
	p.mu.Lock()
	p.reaction, p.voice, p.sw = nil, nil, nil
	p.mu.Unlock()
}

// PendingReaction is invokePendingReaction(emoji, messageId): handled is
// false while the callbacks are Node's.
func (s *Service) PendingReaction(emoji string, messageID any) (success any, handled bool) {
	if !s.pendingInGo() {
		return nil, false
	}
	s.pend.mu.Lock()
	r := s.pend.reaction
	s.pend.mu.Unlock()
	if r == nil {
		return false, true
	}
	target := messageID
	if !jsonx.Truthy(target) {
		target = r.userMessageID
	}
	v, err := r.bot.botCall("setReaction", r.chatID, target, emoji)
	if err != nil || v == nil {
		return false, true
	}
	return v, true
}

// PendingSendVoice is invokePendingSendVoice(text) ({success}); the
// callback's TTS and voice upload are Node's ('send-voice', only when the
// tool runs). handled is false while the callbacks are Node's.
func (s *Service) PendingSendVoice(ctx context.Context, text string) (*jsonx.Object, bool) {
	if !s.pendingInGo() {
		return nil, false
	}
	s.pend.mu.Lock()
	v := s.pend.voice
	s.pend.mu.Unlock()
	if v == nil {
		return obj("success", false), true
	}
	res, err := v.bot.call("send-voice", obj("chatId", v.chatID, "topicId", opt(v.topicID), "threadId", v.threadID, "text", text))
	return obj("success", err == nil && res == true), true
}
