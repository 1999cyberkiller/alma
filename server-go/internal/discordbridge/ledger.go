package discordbridge

import (
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The group ledger (G20c): DiscordBot's groupHistory and lastBotReplyTime
// (discord-bot.ts) and the file they persist to,
// ~/.config/astra-app/groups/discord-state.json. For a bot whose brain is Go's
// it lives here, one per Service, the file's only writer; Node's
// DiscordBot keeps no copy and reads and writes through
// {op:'ledger', id, call, ...} on Path, its calls chained so a read sees
// every write made before it:
//
//	add     {channelId, from, text, isBot, username?, userId?, messageId?}  addToGroupHistory
//	reply   {channelId, text, messageId?, userId?}  a send's bookkeeping: Alma's line and lastBotReplyTime
//	forget  {channelId, messageId}      forgetMessage (an edit replaces the line)
//	view    {channelId?} → {history: [[channelId, msgs]…], lastBotReply: [[channelId, at]…]}
//
// The skipped messages (in memory only) stay in Node.
//
// ALMA_NODE_DC_LEDGER=1 (Go's env) keeps the ledger in Node: the start op
// answers ledger:false and DiscordBot loads and saves the file itself. The
// sends and the turn input are Go's only while the ledger is.
const EnvNodeLedger = "ALMA_NODE_DC_LEDGER"

const (
	groupHistoryMax   = 50
	groupHistoryTTLMS = 2 * 60 * 60 * 1000
	stateSaveDebounce = 2 * time.Second
	stateSaveKeep     = 30
)

type ledger struct {
	path string
	logf func(string, ...any)
	mu   sync.Mutex
	// JS Maps: insertion order is kept beside the values.
	histOrder  []string
	history    map[string][]*jsonx.Object
	replyOrder []string
	lastReply  map[string]any
	timer      *time.Timer
}

func statePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "astra-app", "groups", "discord-state.json")
}

func newLedger(path string, logf func(string, ...any)) *ledger {
	l := &ledger{path: path, logf: logf, history: map[string][]*jsonx.Object{}, lastReply: map[string]any{}}
	l.load()
	return l
}

// jsNum is a JSON value as JS arithmetic sees it (NaN: absent or not a number).
func jsNum(v any, present bool) float64 {
	if !present {
		return math.NaN()
	}
	switch x := v.(type) {
	case float64:
		return x
	case int64:
		return float64(x)
	case string:
		return jsonx.StringToNumber(x)
	case bool:
		if x {
			return 1
		}
		return 0
	case nil:
		return 0
	}
	return math.NaN()
}

// load is DiscordBot.loadState: what parsed before an error is kept.
func (l *ledger) load() {
	if l.path == "" {
		return
	}
	data, err := os.ReadFile(l.path)
	if err != nil {
		return
	}
	v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(data)))
	if err != nil {
		l.logf("[DiscordBrain] group ledger: failed to load state: %v", err)
		return
	}
	raw, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	now := float64(nowMS())
	if lr, ok := jsonx.AsObject(raw.Val("lastBotReplyTime")); ok {
		for _, k := range lr.Keys() {
			l.setReply(k, lr.Val(k))
		}
	}
	if gh, ok := jsonx.AsObject(raw.Val("groupHistory")); ok {
		for _, k := range gh.Keys() {
			msgs, ok := gh.Val(k).([]any)
			if !ok {
				l.logf("[DiscordBrain] group ledger: failed to load state: groupHistory %s is not a list", k)
				break
			}
			var valid []*jsonx.Object
			bad := false
			for _, m := range msgs {
				if m == nil {
					bad = true // null.timestamp throws
					break
				}
				o, ok := jsonx.AsObject(m)
				if !ok {
					continue // a primitive's timestamp is undefined: filtered out
				}
				ts, present := o.Get("timestamp")
				if now-jsNum(ts, present) < groupHistoryTTLMS {
					valid = append(valid, o)
				}
			}
			if bad {
				l.logf("[DiscordBrain] group ledger: failed to load state: a groupHistory entry is null")
				break
			}
			if len(valid) > 0 {
				l.setHistory(k, valid)
			}
		}
	}
	l.logf("[DiscordBrain] group ledger loaded: %d reply times, %d histories", len(l.replyOrder), len(l.histOrder))
}

func (l *ledger) setReply(id string, v any) {
	if _, ok := l.lastReply[id]; !ok {
		l.replyOrder = append(l.replyOrder, id)
	}
	l.lastReply[id] = v
}

func (l *ledger) setHistory(id string, msgs []*jsonx.Object) {
	if _, ok := l.history[id]; !ok {
		l.histOrder = append(l.histOrder, id)
	}
	l.history[id] = msgs
}

// saveLocked is DiscordBot.saveState: one write, 2 s after the last change.
func (l *ledger) saveLocked() {
	if l.path == "" {
		return
	}
	if l.timer != nil {
		l.timer.Stop()
	}
	l.timer = time.AfterFunc(stateSaveDebounce, l.write)
}

func (l *ledger) write() {
	l.mu.Lock()
	l.timer = nil
	state := l.stateLocked()
	l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		l.logf("[DiscordBrain] group ledger: failed to save state: %v", err)
		return
	}
	if err := os.WriteFile(l.path, jsonx.MarshalIndent(state, "  "), 0o644); err != nil {
		l.logf("[DiscordBrain] group ledger: failed to save state: %v", err)
	}
}

func (l *ledger) stateLocked() *jsonx.Object {
	lr := jsonx.NewObject()
	for _, id := range l.replyOrder {
		lr.Set(id, l.lastReply[id])
	}
	gh := jsonx.NewObject()
	for _, id := range l.histOrder {
		h := l.history[id]
		if len(h) > stateSaveKeep {
			h = h[len(h)-stateSaveKeep:]
		}
		a := make([]any, len(h))
		for i, m := range h {
			a[i] = m
		}
		gh.Set(id, a)
	}
	return obj("lastBotReplyTime", lr, "groupHistory", gh, "savedAt", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
}

// flush writes a pending save now (the bot stopped; Node's timer would
// still have fired).
func (l *ledger) flush() {
	l.mu.Lock()
	pending := l.timer != nil && l.timer.Stop()
	l.timer = nil
	l.mu.Unlock()
	if pending {
		l.write()
	}
}

// add is addToGroupHistory: the line, then the chat's history kept to the
// last 2 h and at most 50 lines.
func (l *ledger) add(chatID string, in *jsonx.Object) {
	// {from, text, isBot, timestamp, messageId, username, userId}; JSON
	// drops what Node left undefined.
	m := jsonx.NewObject()
	for _, k := range []string{"from", "text", "isBot"} {
		if v, ok := in.Get(k); ok {
			m.Set(k, v)
		}
	}
	now := nowMS()
	m.Set("timestamp", now)
	for _, k := range []string{"messageId", "username", "userId"} {
		if v, ok := in.Get(k); ok && v != nil {
			m.Set(k, v)
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.addLocked(chatID, m, now)
}

func (l *ledger) addLocked(chatID string, m *jsonx.Object, now int64) {
	var h []*jsonx.Object
	for _, x := range append(append([]*jsonx.Object(nil), l.history[chatID]...), m) {
		ts, present := x.Get("timestamp")
		if float64(now)-jsNum(ts, present) < groupHistoryTTLMS {
			h = append(h, x)
		}
	}
	if len(h) > groupHistoryMax {
		h = h[len(h)-groupHistoryMax:]
	}
	if h == nil {
		h = []*jsonx.Object{}
	}
	l.setHistory(chatID, h)
	l.saveLocked()
}

// reply is a send's bookkeeping (recordGoSend 'send', sendMessageParts):
// addToGroupHistory(channelId, 'Alma', text, true, undefined, botId,
// firstId), then lastBotReplyTime.
func (l *ledger) reply(chatID, text string, messageID, userID any) {
	m := obj("from", "Alma", "text", text, "isBot", true)
	now := nowMS()
	m.Set("timestamp", now)
	if s, ok := messageID.(string); ok && s != "" {
		m.Set("messageId", s)
	}
	if s, ok := userID.(string); ok && s != "" {
		m.Set("userId", s)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.addLocked(chatID, m, now)
	l.setReply(chatID, nowMS())
	l.saveLocked()
}

// forget is forgetMessage's history half: the line with messageId goes.
// (Node's filter keeps the chat's entry, even emptied, and does not save.)
func (l *ledger) forget(chatID string, messageID any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h, ok := l.history[chatID]
	if !ok {
		return
	}
	kept := []*jsonx.Object{}
	for _, m := range h {
		if v, has := m.Get("messageId"); has && sameID(v, messageID) {
			continue
		}
		kept = append(kept, m)
	}
	l.history[chatID] = kept
}

// sameID is === for the ids on the wire (strings; a line without one
// never matches).
func sameID(a, b any) bool {
	as, aok := a.(string)
	bs, bok := b.(string)
	return aok && bok && as == bs
}

// recent is getRecentGroupMessages(chatId, n): the last n of the chat's
// history (copied).
func (l *ledger) recent(chatID string, n int) []*jsonx.Object {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.history[chatID]
	if len(h) > n {
		h = h[len(h)-n:]
	}
	return append([]*jsonx.Object(nil), h...)
}

// view is the Maps, in their order, for one chat or all.
func (l *ledger) view(chatID string, one bool) *jsonx.Object {
	l.mu.Lock()
	defer l.mu.Unlock()
	hist := []any{}
	for _, id := range l.histOrder {
		if one && id != chatID {
			continue
		}
		h := l.history[id]
		a := make([]any, len(h))
		for i, m := range h {
			a[i] = m
		}
		hist = append(hist, []any{id, a})
	}
	replies := []any{}
	for _, id := range l.replyOrder {
		if one && id != chatID {
			continue
		}
		replies = append(replies, []any{id, l.lastReply[id]})
	}
	return obj("history", hist, "lastBotReply", replies)
}

// op answers {op:'ledger'}.
func (l *ledger) op(body *jsonx.Object) any {
	chatID := str(body.Val("channelId"))
	switch str(body.Val("call")) {
	case "add":
		l.add(chatID, body)
	case "reply":
		l.reply(chatID, str(body.Val("text")), body.Val("messageId"), body.Val("userId"))
	case "forget":
		l.forget(chatID, body.Val("messageId"))
	case "view":
		id, one := body.Val("channelId").(string)
		return l.view(id, one)
	default:
		return nil
	}
	return true
}
