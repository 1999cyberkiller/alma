// Package discordbridge is the Discord bot's brain in Go: DiscordBridge
// (electron/channels/discord-bridge.ts) for a bot whose DiscordBot runs in
// Node. It owns the channel → thread mapping, starting turns (and the busy
// thread's overlap), the slash commands, the typing loop, the generation
// watchdog, the /ws/threads socket and every text reply (server-go/PLAN.md
// "Channel-bot brains in Go").
//
// Node keeps the DiscordBot (gateway client, filters, the should-respond
// classifier, component interactions) and the pieces that need its process:
// the owner's selfie shortcut, the turn's parts and ephemeral context (the
// group history is the bot's), the model menu, voice and media replies, and
// the send dedup the /api/discord routes share (G20 moved the chat log, the
// workspace and thread writes, the commitment classifier and the empty
// media step here: g20.go). The brain
// calls them through /__alma_go/discord-rt {op:'bridge', id, call, args}
// (node.go).
//
// Ownership is chosen once, at startup: Go sets ALMA_GO_DISCORD_BRAIN=1 on
// the Node child unless ALMA_NODE_DISCORD=1, and only then does Node's
// DiscordBridge hand its messages here (op 'start' registers it).
package discordbridge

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
	"github.com/yetone/alma/server-go/internal/discord"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

// Path is where Node's DiscordBridge hands the brain its bot's input
// (X-Alma-Go-Secret):
//
//	{op:'start', id}  → {ok, ledger, send}
//	{op:'stop', id}   → {ok}
//	{op:'ledger', id, call, …} → {result} (ledger.go)
//	{op:'claim', id, channelId, text, replyTo} → {claim: n | null} (send.go)
//	{op:'message', id, channelId, userId, text, username, messageId, imagePaths, audioPaths, filePaths, isGuild, avatarUrl, send?}
//	{op:'command', id, channelId, userId, command, args, send?}
//
// send (G20c, when start answered send): what op 'state' of
// /__alma_go/discord-route answers for a send to the channel, plus botId.
const Path = "/__alma_go/discord-brain"

// EnvBrain is the child env that hands Node's DiscordBridge to this brain.
const EnvBrain = "ALMA_GO_DISCORD_BRAIN"

// Enabled is the kill switch: ALMA_NODE_DISCORD=1 keeps the whole bot —
// brain, gateway and REST wire — in Node.
func Enabled() bool { return os.Getenv("ALMA_NODE_DISCORD") != "1" }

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
	// PluginsEmpty: Node's plugin provider registry is empty, so the
	// /model picker's providers are the database's (picker.go).
	PluginsEmpty func() bool
	// MutateSettings is settings.Service.Mutate (the picker's model).
	MutateSettings func(ctx context.Context, fn func(*jsonx.Object) error) error
	// Speech is textToSpeech(text): the on-device voice as WAV, nil for
	// none (Node's B89 'generate' op) — a reply's auto voice (media.go).
	Speech func(ctx context.Context, text string) ([]byte, error)
	// SelfieBin replaces /usr/local/bin/astra-app for the owner's selfie DM
	// (tests).
	SelfieBin string
	// RT calls Node's /__alma_go/discord-rt (nodebridge.DiscordBridge).
	RT    func(ctx context.Context, body *jsonx.Object) (*jsonx.Object, error)
	WSURL func() string
	Logf  func(format string, args ...any)
	// G20: the default workspace's path (DataDir/workspaces/default) and
	// the tool model's text generation (the commitment classifier).
	DataDir string
	Gen     *toolgen.Service
	// G20c: the ledger file (nil: statePath), and the "system" proxy's
	// resolution for networkFetch (the avatar cache; nil: direct).
	StatePath    func() string
	ResolveProxy func(ctx context.Context, target string) (string, error)
	// G20c: the Discord network runtime: the send dedup and the REST
	// requests the brain's sends make (nil: the sends stay Node's).
	Discord *discord.Runtime
	// G21b: the whole bot (gateway, intake, lifecycle) runs here; Node
	// makes no DiscordBridge (owned.go).
	BotInGo bool
	// ResolveGroupBot routes guild channel messages to a joined multi-bot persona.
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
	// led is the last started bot's group ledger (ledger.go).
	led *ledger
	// own is this.discordBridge when Go holds the bot (owned.go); closed
	// is set by Close.
	own    ownedBridge
	closed bool
}

// ledgerOf is a starting bot's group ledger, loaded from the state file
// like DiscordBot's constructor's loadState: each bot start reads it anew.
// An old bot's pending save still lands, as its saveState timer does.
func (s *Service) ledgerOf() *ledger {
	path := statePath()
	if s.cfg.StatePath != nil {
		path = s.cfg.StatePath()
	}
	l := newLedger(path, s.cfg.Logf)
	s.mu.Lock()
	s.led = l
	s.mu.Unlock()
	return l
}

func New(cfg Config) *Service {
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	return &Service{cfg: cfg, bots: map[string]*Bot{}}
}

func (s *Service) bot(id string) *Bot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bots[id]
}

// prepare is what a new DiscordBridge's bot starts with (G20c): the ledger
// read from the state file, and an empty send dedup.
func (s *Service) prepare(b *Bot) *Bot {
	if inGo(EnvNodeLedger) {
		b.ledger = s.ledgerOf()
	}
	b.sendGo = b.ledger != nil && s.cfg.Discord != nil && inGo(EnvNodeSend)
	if b.sendGo {
		s.cfg.Discord.ResetSends() // the new bridge's messageDedup
	}
	return b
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
		b := s.prepare(newBot(s, id))
		s.mu.Lock()
		old := s.bots[id]
		s.bots[id] = b
		s.mu.Unlock()
		if old != nil {
			old.stop()
		}
		b.start()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jsonx.Marshal(obj("ok", true, "ledger", b.ledger != nil, "send", b.sendGo)))
		return
	case "claim":
		b := s.bot(id)
		if b == nil || !b.sendGo {
			http.Error(w, `{"error":"no such bot"}`, http.StatusGone)
			return
		}
		var claim any
		if c, ok := s.cfg.Discord.ClaimSend(str(body.Val("channelId")), str(body.Val("text")), str(body.Val("replyTo"))); ok {
			claim = float64(c)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jsonx.Marshal(obj("claim", claim)))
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
	case "bot":
		// G21b: the headless DiscordBridge's this.bot.<method>(...args).
		b := s.bot(id)
		if b == nil || b.own == nil {
			http.Error(w, `{"error":"no such bot"}`, http.StatusGone)
			return
		}
		args, _ := body.Val("args").([]any)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jsonx.Marshal(obj("result", b.botOp(str(body.Val("method")), args))))
		return
	case "group-status":
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jsonx.Marshal(obj("result", s.GroupStatus())))
		return
	case "clear-skipped":
		s.ClearSkipped(str(body.Val("chatId")))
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
		b.noteSend(str(body.Val("channelId")), body.Val("send"))
		// DiscordBridge's handlers are fire-and-forget on the DiscordBot
		// side; answer now and run the handler on its own.
		go func() {
			defer func() {
				if p := recover(); p != nil {
					s.cfg.Logf("[DiscordBrain] %s handler panic: %v", op, p)
				}
			}()
			switch op {
			case "message":
				b.handleMessage(inboundMessage{
					channelID:     str(body.Val("channelId")),
					userID:        str(body.Val("userId")),
					text:          str(body.Val("text")),
					username:      str(body.Val("username")),
					userMessageID: str(body.Val("messageId")),
					imagePaths:    body.Val("imagePaths"),
					audioPaths:    body.Val("audioPaths"),
					filePaths:     body.Val("filePaths"),
					isGuild:       body.Val("isGuild") == true,
					avatarURL:     str(body.Val("avatarUrl")),
				})
			case "command":
				b.handleCommand(str(body.Val("channelId")), str(body.Val("userId")), str(body.Val("command")), str(body.Val("args")), body.Val("isGroup") == true)
			}
		}()
	default:
		http.Error(w, "unknown op", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// Close stops every bot (server shutdown).
func (s *Service) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.own.life.Lock()
	s.stopBridge()
	s.own.life.Unlock()
	s.mu.Lock()
	bots := s.bots
	s.bots = map[string]*Bot{}
	s.mu.Unlock()
	for _, b := range bots {
		b.stop()
	}
	s.mu.Lock()
	l := s.led
	s.mu.Unlock()
	if l != nil {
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
