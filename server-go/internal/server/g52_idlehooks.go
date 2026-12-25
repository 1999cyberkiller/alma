package server

// File-based hooks (~/.config/astra-app/hooks.json) on the Go Node-idle path:
//
//   - thread.created and thread.deleted: while Node is idle, Go's local hub
//     absorbs thread_created and thread_deleted broadcasts without Node ever
//     seeing them, so Go runs the matching hooks.json rules directly (just like
//     G52 app.ready). When Node is awake, LocalOpen() is false and Node's
//     broadcastThreadSync fires pluginHooks.trigger, so Go skips them (no
//     double-fire). Any rule Go cannot plan identically to JS wakes Node at
//     boot (idleThreadHooksBootNeed).
//   - thread.activated: ActivateIdle returns false when hooks.json defines a
//     thread.activated entry, deferring to Node so usage sums and pricing are
//     computed and passed to the hook.
//   - turn/tool hooks (chat.message.willSend, chat.message.didReceive,
//     chat.subagent.didComplete, chat.system.transform, chat.params.transform,
//     tool.willExecute, tool.didExecute, tool.onError): idleBuild, PluginGate,
//     afterTurn.NoPlugins, and turnNativeInputs defer to Node when hooks.json
//     registers any of them.
//
// Kill switch ALMA_NODE_IDLE_HOOKS=1 wakes Node at boot for thread.created /
// thread.deleted rules instead of running them from Go.

import (
	"context"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"github.com/yetone/alma/server-go/internal/hooks"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

const idleThreadHooksKill = "ALMA_NODE_IDLE_HOOKS"

var (
	idleThreadHookNames = []string{"thread.created", "thread.deleted"}
	toolHookNames       = []string{"tool.willExecute", "tool.didExecute", "tool.onError"}
	turnHookNames       = []string{
		"chat.message.willSend",
		"chat.message.didReceive",
		"chat.subagent.didComplete",
		"chat.system.transform",
		"chat.params.transform",
		"tool.willExecute",
		"tool.didExecute",
		"tool.onError",
	}
)

// hooksJSONPath returns the Node child's ~/.config/astra-app/hooks.json path, or ""
// when the child's home is unset.
func (s *Server) hooksJSONPath() string {
	home := s.nodeHome()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "astra-app", "hooks.json")
}

// hooksHasAny reports whether hooks.json may register a rule for any of names,
// reading and parsing the file at most once.
func (s *Server) hooksHasAny(names ...string) bool {
	p := s.hooksJSONPath()
	if p == "" || len(names) == 0 {
		return false
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return true
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return true
	}
	h, ok := o.Get("hooks")
	if !ok || h == nil {
		return false
	}
	ho, ok := jsonx.AsObject(h)
	if !ok {
		return true
	}
	for _, name := range names {
		if ho.Has(name) {
			return true
		}
	}
	return false
}

// activateIdle is threadshttp.Service.ActivateIdle: while Node is idle with no
// enabled plugin AND no hooks.json thread.activated rule, Go records the active
// thread without waking Node.
func (s *Server) activateIdle(ctx context.Context) bool {
	return s.pluginsIdle(ctx) && !s.hooksHasAny("thread.activated")
}

// idleThreadHooksBootNeed returns a wake reason if hooks.json has a
// thread.created / thread.deleted rule that Go cannot run identically to Node
// (or when ALMA_NODE_IDLE_HOOKS=1).
func (s *Server) idleThreadHooksBootNeed(path string) string {
	if os.Getenv(idleThreadHooksKill) == "1" {
		for _, name := range idleThreadHookNames {
			if hooksHas(path, name) {
				return "hooks.json " + name
			}
		}
		return ""
	}
	for _, name := range idleThreadHookNames {
		if _, why := hooks.PlanEvent(path, name); why != "" {
			return "hooks.json " + name + " (" + why + ")"
		}
	}
	return ""
}

// idleThreadHookEvent runs file-based thread.created / thread.deleted hooks
// for a broadcast frame emitted by Go's local hub while Node is idle.
// When Node is awake, LocalOpen() is false and Node's broadcastThreadSync runs
// the hooks itself, preventing double execution.
func (s *Server) idleThreadHookEvent(frame []byte) {
	if s.Threads == nil || !s.Threads.LocalOpen() {
		return
	}
	v, err := jsonx.Parse(frame)
	if err != nil {
		return
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	typ, _ := o.Val("type").(string)
	if typ != "thread_created" && typ != "thread_deleted" {
		return
	}
	data, _ := jsonx.AsObject(o.Val("data"))
	s.runIdleThreadHook(typ, data)
}

// idleThreadHookData runs file-based thread.created / thread.deleted hooks
// when Bridge.IdleSync fires while Go's local threads hub is off (e.g.
// ALMA_GO_TURN_BEGIN=0).
func (s *Server) idleThreadHookData(typ string, data any) {
	if typ != "thread_created" && typ != "thread_deleted" {
		return
	}
	v, err := jsonx.Parse(jsonx.Marshal(data))
	if err != nil {
		return
	}
	obj, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	if typ == "thread_created" {
		if id, _ := obj.Val("id").(string); id != "" && s.isChannelMappedThread(id) {
			return
		}
	}
	s.runIdleThreadHook(typ, obj)
}

func (s *Server) isChannelMappedThread(id string) bool {
	db := s.DB()
	if db == nil {
		return false
	}
	var one int
	return db.QueryRow(`SELECT 1 FROM channel_mappings WHERE is_active = 1 AND thread_id = ? AND COALESCE(attached, 0) = 0 LIMIT 1`, id).Scan(&one) == nil
}

func (s *Server) runIdleThreadHook(typ string, data *jsonx.Object) {
	if data == nil || os.Getenv(idleThreadHooksKill) == "1" {
		return
	}
	id, _ := data.Val("id").(string)
	if id == "" {
		return
	}
	p := s.hooksJSONPath()
	if p == "" {
		return
	}
	var hookName string
	var stdin []byte
	switch typ {
	case "thread_created":
		hookName = "thread.created"
		title, _ := data.Val("title").(string)
		stdin = hooks.ThreadCreatedInput(id, title, data.Val("model"))
	case "thread_deleted":
		hookName = "thread.deleted"
		stdin = hooks.ThreadDeletedInput(id)
	default:
		return
	}
	rules, why := hooks.PlanEvent(p, hookName)
	if why != "" {
		log.Printf("[Hooks] %s left to Node: %s", hookName, why)
		return
	}
	if len(rules) == 0 {
		return
	}
	env := append([]string(nil), s.nodeEnv...)
	log.Printf("[Hooks] %s: running %d hooks.json rule(s) from Go (Node idle)", hookName, len(rules))
	go hooks.RunRules(context.Background(), rules, stdin, env, log.Printf)
}
