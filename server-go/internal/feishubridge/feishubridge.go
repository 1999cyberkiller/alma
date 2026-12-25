// Package feishubridge is the Feishu / Lark bot's brain in Go: FeishuBridge
// (electron/channels/feishu-bridge.ts) for a bot whose FeishuBot runs in
// Node. It owns the chat → thread mapping, starting turns (and the busy
// thread's overlap), the commands, the "Typing" reaction, the generation
// watchdog, the /ws/threads socket and every text reply (server-go/PLAN.md
// "Channel-bot brains in Go").
//
// Node keeps the FeishuBot — the lark-cli event consumer, the message
// fetch, the mention filter and the downloads — and the pieces that need its
// process: the owner's selfie shortcut, the turn's parts and ephemeral
// context (the group history and the quoted reply live in the bot), and the
// sends themselves (lark-cli, with the bot's group history bookkeeping).
// G20 moved the chat log, the workspace and thread writes, and the empty
// tool-result-files step here (g20.go). The brain calls them through /__alma_go/feishu-rt
// {op:'bridge', id, call, args} (node.go).
//
// Ownership is chosen once, at startup: Go sets ALMA_GO_FEISHU_BRAIN=1 on
// the Node child unless ALMA_NODE_FEISHU=1, and only then does Node's
// FeishuBridge hand its messages here (op 'start' registers it).
package feishubridge

import (
	"context"
	"database/sql"
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/chanbind"
	"github.com/yetone/alma/server-go/internal/cloudstt"
	"github.com/yetone/alma/server-go/internal/feishu"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Path is where Node's FeishuBridge hands the brain its bot's input
// (X-Alma-Go-Secret):
//
//	{op:'start', id, platform, profileArgs} → {ok, ledger}
//	{op:'stop', id}            → {ok}
//	{op:'ledger', id, call, …} → {result} (ledger.go)
//	{op:'message', id, chatId, userId, text, username, messageId, imagePaths, isGroup, replyToMessageId, topicId}
//	{op:'command', id, chatId, userId, command, args}
const Path = "/__alma_go/feishu-brain"

// EnvBrain is the child env that hands Node's FeishuBridge to this brain;
// EnvURL is where Node reaches it.
const (
	EnvBrain = "ALMA_GO_FEISHU_BRAIN"
	EnvURL   = "ALMA_GO_FEISHU_URL"
)

// Enabled is the kill switch: ALMA_NODE_FEISHU=1 keeps the whole bot in
// Node.
func Enabled() bool { return os.Getenv("ALMA_NODE_FEISHU") != "1" }

// Config is what the brain needs of the server.
type Config struct {
	DB       func() *sql.DB
	Settings func(ctx context.Context) (*jsonx.Object, error)
	// G405 (bridgeidle): the server still runs the thread's turn; the idle
	// watchdog waits then (nil: it fires).
	Generating func(threadID string) bool
	// STT transcribes voice notes with the cloud speech provider picked
	// in Settings → Speech Input (nil: Node does).
	STT *cloudstt.Service
	// RT calls Node's /__alma_go/feishu-rt (nodebridge.FeishuBridge).
	RT    func(ctx context.Context, body *jsonx.Object) (*jsonx.Object, error)
	WSURL func() string
	Logf  func(format string, args ...any)
	// G20: the default workspace's path (DataDir/workspaces/default).
	DataDir string
	// G20b: lark-cli, shared with the /api/feishu routes (nil: the sends
	// stay Node's), and the ledger file by brand (nil: statePath).
	CLI       *feishu.CLI
	StatePath func(brand string) string
	// G21a (owned.go): the whole bot is Go's (BotInGo(), fixed at
	// startup); Profile is the brand's lark-cli manager (connected, its
	// profileArgs()); Fetch is networkFetch for the whisper upload; SelfieBin
	// overrides /usr/local/bin/astra-app (tests).
	BotInGo   bool
	Profile   func(brand string) (configured bool, profileArgs []string)
	Fetch     func(ctx context.Context, url string, headers [][2]string, body []byte) (status int, resp []byte, err error)
	SelfieBin string
	// ResolveGroupBot routes group chat messages to a joined multi-bot persona.
	ResolveGroupBot func(ctx context.Context, platform, chatID, text string) (botID, model, badge string, ok bool)
	// BoundChannel is the chat's partner binding (chanbind): a bound
	// chat's messages go to the bot's DM thread.
	BoundChannel chanbind.Resolver
}

// Service holds the bots Node has handed over, by id.
type Service struct {
	cfg  Config
	mu   sync.Mutex
	bots map[string]*Bot
	// ledgers are the group ledgers by brand (ledger.go), loaded once.
	ledgers map[string]*ledger
	// owners are the Go-held bridges by brand (owned.go).
	owners map[string]*ownedBridge
	closed bool
}

// ledgerFor is a starting bot's group ledger, loaded from the state file
// like FeishuBot's constructor's loadState: each bot start reads it anew
// (the last one is kept for Close's flush). An old bot's pending save
// still lands, as its saveState timer does.
func (s *Service) ledgerFor(platform string) *ledger {
	path := statePath(platform)
	if s.cfg.StatePath != nil {
		path = s.cfg.StatePath(platform)
	}
	l := newLedger(path, s.cfg.Logf)
	s.mu.Lock()
	s.ledgers[platform] = l
	s.mu.Unlock()
	return l
}

func New(cfg Config) *Service {
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	return &Service{cfg: cfg, bots: map[string]*Bot{}, ledgers: map[string]*ledger{}}
}

func (s *Service) bot(id string) *Bot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bots[id]
}

// ServeNode answers Path.
func (s *Service) ServeNode(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	v, err := jsonx.Parse(data)
	body, ok := jsonx.AsObject(v)
	if err != nil || !ok {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	id := str(body.Val("id"))
	op := str(body.Val("op"))
	switch op {
	case "start":
		b := newBot(s, id, str(body.Val("platform")))
		if args, ok := body.Val("profileArgs").([]any); ok {
			b.profile, b.profileKnown = []string{}, true
			for _, a := range args {
				b.profile = append(b.profile, jsonx.ToString(a))
			}
		}
		if inGo(EnvNodeLedger) {
			b.ledger = s.ledgerFor(b.platform)
		}
		s.mu.Lock()
		old := s.bots[id]
		s.bots[id] = b
		s.mu.Unlock()
		if old != nil {
			old.stop()
		}
		b.start()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jsonx.Marshal(obj("ok", true, "ledger", b.ledger != nil)))
		return
	case "ledger":
		b := s.bot(id)
		if b == nil || b.ledger == nil {
			http.Error(w, `{"error":"no such bot"}`, http.StatusGone)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jsonx.Marshal(obj("result", b.ledger.op(body))))
		return
	case "group-status": // G21a: the heartbeat's getGroupChatStatus()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jsonx.Marshal(obj("result", s.GroupStatus(str(body.Val("brand"))))))
		return
	case "clear-skipped":
		s.ClearSkipped(str(body.Val("brand")), str(body.Val("chatId")))
	case "stop":
		s.mu.Lock()
		b := s.bots[id]
		delete(s.bots, id)
		s.mu.Unlock()
		if b != nil {
			b.stop()
		}
	case "message", "command":
		b := s.bot(id)
		if b == nil {
			http.Error(w, `{"error":"no such bot"}`, http.StatusGone)
			return
		}
		// FeishuBot's handlers are fire-and-forget; answer now and run the
		// handler on its own.
		go func() {
			defer func() {
				if p := recover(); p != nil {
					s.cfg.Logf("[FeishuBrain] %s handler panic: %v", op, p)
				}
			}()
			switch op {
			case "message":
				b.handleMessage(inboundMessage{
					chatID:           str(body.Val("chatId")),
					userID:           str(body.Val("userId")),
					text:             str(body.Val("text")),
					username:         str(body.Val("username")),
					userMessageID:    str(body.Val("messageId")),
					imagePaths:       body.Val("imagePaths"),
					isGroup:          body.Val("isGroup") == true,
					replyToMessageID: str(body.Val("replyToMessageId")),
					topicID:          str(body.Val("topicId")),
				})
			case "command":
				b.handleCommand(str(body.Val("chatId")), str(body.Val("userId")), str(body.Val("command")), str(body.Val("args")), body.Val("isGroup") == true)
			}
		}()
	default:
		http.Error(w, "unknown op", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// exitStopTimeout is stopChatBotsForExit's timeoutMs.
const exitStopTimeout = 4 * time.Second

// Close stops every bot (server shutdown).
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	owners := make([]*ownedBridge, 0, len(s.owners))
	for _, o := range s.owners {
		owners = append(owners, o)
	}
	s.mu.Unlock()
	// stopChatBotsForExit (Node bd5050160): the bridges stop side by side,
	// each ending its lark-cli event bus, for at most exitStopTimeout.
	var wg sync.WaitGroup
	for _, o := range owners {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.stopBridge(o) // without o.life: a start in flight sees s.closed
		}()
	}
	stopped := make(chan struct{})
	go func() { wg.Wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(exitStopTimeout):
	}
	s.mu.Lock()
	bots := s.bots
	s.bots = map[string]*Bot{}
	s.mu.Unlock()
	for _, b := range bots {
		b.stop()
	}
	s.mu.Lock()
	var ls []*ledger
	for _, l := range s.ledgers {
		ls = append(ls, l)
	}
	s.mu.Unlock()
	for _, l := range ls {
		l.flush()
	}
}

// --- small JSON helpers ---

func str(v any) string {
	s, _ := v.(string)
	return s
}

// optStr is a JS optional string argument: undefined (null on the wire) for "".
func optStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func get(v any, keys ...string) any {
	for _, k := range keys {
		o, ok := jsonx.AsObject(v)
		if !ok {
			return nil
		}
		v = o.Val(k)
	}
	return v
}

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

func nowMS() int64 { return time.Now().UnixMilli() }
