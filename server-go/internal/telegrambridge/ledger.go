package telegrambridge

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The group ledger: TelegramBot's groupHistory, lastBotReplyTime and
// ownerUsername (telegram-bot.ts), and the file they persist to,
// ~/.config/astra-app/groups/state.json. For a bot whose brain is Go's it lives
// here, the file's only writer; Node's TelegramBot keeps no copy and reads
// and writes through {op:'group-history', call, ...} on Path (ServeNode):
//
//	add     {chatId, from, text, isBot, messageId?}   addToGroupHistory's history half
//	replied {chatId}                                  sendMessage's lastBotReplyTime
//	voice   {chatId, from, text}                      updateGroupVoiceTranscription
//	owner   {username}                                the owner's @username (Node knows who the owner is)
//	view    {chatId?}  → {history: [[chatId, msgs]…], lastBotReply: [[chatId, at]…], ownerUsername}
//
// Node keeps what is not in state.json: the group metadata (README.md), the
// group and chat logs, the member list.
//
// ALMA_NODE_TG_LEDGER=1 (Go's env) keeps the ledger in Node: the start op
// answers ledger:false and TelegramBot loads and saves state.json itself.

// EnvNodeLedger keeps the group ledger and owner learning in Node.
const EnvNodeLedger = "ALMA_NODE_TG_LEDGER"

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
	histOrder  []int64
	history    map[int64][]*jsonx.Object
	replyOrder []int64
	lastReply  map[int64]any
	ownerName  string // "" is null
	timer      *time.Timer
	closed     bool
}

func statePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "astra-app", "groups", "state.json")
}

func newLedger(path string, logf func(string, ...any)) *ledger {
	l := &ledger{path: path, logf: logf, history: map[int64][]*jsonx.Object{}, lastReply: map[int64]any{}}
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

func chatKey(k string) (int64, bool) {
	f := jsonx.StringToNumber(k)
	if math.IsNaN(f) || f != math.Trunc(f) {
		return 0, false
	}
	return int64(f), true
}

// load is TelegramBot.loadState: what parsed before an error is kept.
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
		l.logf("[TelegramBrain] group ledger: failed to load state: %v", err)
		return
	}
	raw, ok := jsonx.AsObject(v)
	if !ok {
		l.logf("[TelegramBrain] group ledger: failed to load state: not an object")
		return
	}
	now := float64(nowMS())
	if s, ok := raw.Val("ownerUsername").(string); ok && s != "" {
		l.ownerName = s
	}
	if lr, ok := jsonx.AsObject(raw.Val("lastBotReplyTime")); ok {
		for _, k := range lr.Keys() {
			if id, ok := chatKey(k); ok {
				l.setReply(id, lr.Val(k))
			}
		}
	}
	if gh, ok := jsonx.AsObject(raw.Val("groupHistory")); ok {
		for _, k := range gh.Keys() {
			msgs, ok := gh.Val(k).([]any)
			if !ok {
				l.logf("[TelegramBrain] group ledger: failed to load state: groupHistory %s is not a list", k)
				break
			}
			var valid []*jsonx.Object
			bad := false
			for _, m := range msgs {
				o, ok := jsonx.AsObject(m)
				if !ok {
					bad = true
					break
				}
				ts, present := o.Get("timestamp")
				if now-jsNum(ts, present) < groupHistoryTTLMS {
					valid = append(valid, o)
				}
			}
			if bad {
				l.logf("[TelegramBrain] group ledger: failed to load state: a groupHistory entry is not an object")
				break
			}
			if id, ok := chatKey(k); ok && len(valid) > 0 {
				l.setHistory(id, valid)
			}
		}
	}
	l.logf("[TelegramBrain] group ledger loaded: %d reply times, %d group histories", len(l.replyOrder), len(l.histOrder))
}

func (l *ledger) setReply(id int64, v any) {
	if _, ok := l.lastReply[id]; !ok {
		l.replyOrder = append(l.replyOrder, id)
	}
	l.lastReply[id] = v
}

func (l *ledger) setHistory(id int64, msgs []*jsonx.Object) {
	if _, ok := l.history[id]; !ok {
		l.histOrder = append(l.histOrder, id)
	}
	l.history[id] = msgs
}

// saveLocked is TelegramBot.saveState: one write, 2 s after the last change.
func (l *ledger) saveLocked() {
	if l.closed || l.path == "" {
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
		l.logf("[TelegramBrain] group ledger: failed to save state: %v", err)
		return
	}
	if err := os.WriteFile(l.path, jsonx.MarshalIndent(state, "  "), 0o644); err != nil {
		l.logf("[TelegramBrain] group ledger: failed to save state: %v", err)
	}
}

func (l *ledger) stateLocked() *jsonx.Object {
	lr := jsonx.NewObject()
	for _, id := range l.replyOrder {
		lr.Set(jsonx.FormatNumber(float64(id)), l.lastReply[id])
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
		gh.Set(jsonx.FormatNumber(float64(id)), a)
	}
	var owner any
	if l.ownerName != "" {
		owner = l.ownerName
	}
	return obj("lastBotReplyTime", lr, "groupHistory", gh, "ownerUsername", owner,
		"savedAt", time.Now().UTC().Format("2006-01-02T15:04:05.000Z"))
}

// close writes a pending save now (Node's timer would still fire after stop).
func (l *ledger) close() {
	l.mu.Lock()
	pending := l.timer != nil && l.timer.Stop()
	l.timer = nil
	l.closed = true
	l.mu.Unlock()
	if pending {
		l.write()
	}
}

// add is addToGroupHistory's history half.
func (l *ledger) add(chatID int64, in *jsonx.Object) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.history[chatID]
	now := nowMS()
	for len(h) > 0 {
		ts, present := h[0].Get("timestamp")
		if !(float64(now)-jsNum(ts, present) > groupHistoryTTLMS) {
			break
		}
		h = h[1:]
	}
	// {from, text, isBot, timestamp, messageId}; JSON drops what Node left undefined.
	m := jsonx.NewObject()
	for _, k := range []string{"from", "text", "isBot"} {
		if v, ok := in.Get(k); ok {
			m.Set(k, v)
		}
	}
	m.Set("timestamp", now)
	if v, ok := in.Get("messageId"); ok {
		m.Set("messageId", v)
	}
	h = append(append([]*jsonx.Object(nil), h...), m)
	for len(h) > groupHistoryMax {
		h = h[1:]
	}
	l.setHistory(chatID, h)
	l.saveLocked()
}

// replied is sendMessage's lastBotReplyTime.set(chatId, Date.now()).
func (l *ledger) replied(chatID int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.setReply(chatID, nowMS())
	l.saveLocked()
}

// voice is updateGroupVoiceTranscription: the sender's last audio line
// becomes its transcription (no save, as in Node).
func (l *ledger) voice(chatID int64, from, text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.history[chatID]
	for i := len(h) - 1; i >= 0; i-- {
		f, _ := h[i].Val("from").(string)
		t, _ := h[i].Val("text").(string)
		if f == from && strings.Contains(t, "[audio:") {
			h[i] = h[i].Clone()
			h[i].Set("text", "🎤 \""+text+"\"")
			break
		}
	}
}

// learnOwner is handleUpdate's owner learning: a message from the owner
// (Node decides that: the owner id is MessageBridge's) teaches their
// @username, for spotting @mentions of them.
func (l *ledger) learnOwner(username string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if username != "" && username != l.ownerName {
		l.ownerName = username
		l.saveLocked()
	}
}

// view is the Maps, in their order, for one chat or all.
func (l *ledger) view(chatID int64, one bool) *jsonx.Object {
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
		hist = append(hist, []any{float64(id), a})
	}
	replies := []any{}
	for _, id := range l.replyOrder {
		if one && id != chatID {
			continue
		}
		replies = append(replies, []any{float64(id), l.lastReply[id]})
	}
	var owner any
	if l.ownerName != "" {
		owner = l.ownerName
	}
	return obj("history", hist, "lastBotReply", replies, "ownerUsername", owner)
}

// op answers {op:'group-history'}.
func (l *ledger) op(body *jsonx.Object) any {
	chatID := num(body.Val("chatId"))
	switch str(body.Val("call")) {
	case "add":
		l.add(chatID, body)
	case "replied":
		l.replied(chatID)
	case "voice":
		l.voice(chatID, str(body.Val("from")), str(body.Val("text")))
	case "owner":
		l.learnOwner(str(body.Val("username")))
	case "view":
		_, one := body.Get("chatId")
		return l.view(chatID, one && body.Val("chatId") != nil)
	default:
		return nil
	}
	return true
}
