package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/heartbeat"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/plugins"
	"github.com/yetone/alma/server-go/internal/pluginspath"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/proxy"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/schema"
	"github.com/yetone/alma/server-go/internal/startup"
	"github.com/yetone/alma/server-go/internal/store"
	"github.com/yetone/alma/server-go/internal/teamhost"
	"github.com/yetone/alma/server-go/internal/threads"
)

// G19: lazy Node.
//
// By default (G23; ALMA_GO_LAZY_NODE=0 is the kill switch, logged) the
// Node child is not started with the Go server. Go serves alone (G18d's early serving is required) until
// something needs Node, which then starts it once and waits for it
// (nodechild.Demand):
//
//   - boot: a launch Go cannot serve alone (a startup step left to Node,
//     an enabled plugin, a generation to resume, a channel bot / relay /
//     team / activity recorder / cron job / personal agent state that
//     Node starts at boot; lazyBootNeed);
//   - a nodebridge call that is not a pure cache notification (nodeAddr),
//   - the proxy (an unmatched route, an ErrDefer),
//   - a WebSocket whose clients Node must see (/ws/threads, the Node
//     upstreams of /ws/settings and /ws/providers under the G8 kill
//     switch, /ws/iab-host),
//   - a route of a service Node starts at boot (cron, heartbeat,
//     personal; lazyRouteStarted), which also waits for that start,
//   - a settings write that turns on something Node runs (IdleSettings).
//
// While idle, the bridge's cache notifications are no-ops (a Node that
// starts later reads the database and files fresh), the boot queries are
// answered in Go (the plugin set, the push status) and the WebSocket
// upstreams are not dialed: they wait for the child (passive WaitReady).
//
// Each first wake logs "[GoLazy] wake <reason>"; ALMA_GO_LAZY_TRACE=1
// also logs "[GoLazy] need <reason>" for every later need (the G19 tally).
//
// Kill switch ALMA_NODE_GEN_LAZY=1 (and _READY / _OWNER / _REGISTRY, which
// turn G18d off): the child starts with the Go server, as before.

// lazyOn: G19 is on (the default since G23) and not killed. Each reason
// for an eager child is logged.
func lazyOn() bool {
	off := lazyOffReason(os.Getenv, readyInGo() && schema.InGo() && startup.InGo())
	if off != "" {
		log.Printf("[GoLazy] off: %s; Node starts with the Go server", off)
	}
	return off == ""
}

// lazyOffReason names what keeps the child eager ("" none).
func lazyOffReason(env func(string) string, inGo bool) string {
	switch {
	case env("ALMA_GO_LAZY_NODE") == "0":
		return "kill switch ALMA_GO_LAZY_NODE=0"
	case env("ALMA_NODE_GEN_LAZY") == "1":
		return "kill switch ALMA_NODE_GEN_LAZY=1"
	case !inGo:
		return "boot steps left to Node (a G18d kill switch)"
	}
	return ""
}

var lazyTrace = os.Getenv("ALMA_GO_LAZY_TRACE") == "1"

// lazy reports a lazy child (started on demand).
func (s *Server) lazy() bool { return s.Child != nil && s.Child.Lazy() }

// nodeIdle: a lazy child not asked for yet.
func (s *Server) nodeIdle() bool { return s.lazy() && s.Child.Idle() }

// lazyWants reports whether a need should be named now: before the wake,
// or always with the trace on.
func (s *Server) lazyWants() bool {
	return s.lazy() && (lazyTrace || s.Child.Idle() || s.needs.open()) // G206: and while the tally takes reasons
}

// need asks for the Node child (no wait).
func (s *Server) need(reason string) {
	if !s.lazy() {
		return
	}
	s.parkUse(reason) // G245
	if lazyTrace {
		log.Printf("[GoLazy] need %s", reason)
	} else if !s.Child.Idle() {
		s.tallyNeed(reason) // G206
	}
	s.Child.Demand(reason)
}

// nodeToolWakeWait bounds how long a Node-less turn's tool call waits for
// a woken Node: a child that cannot start (or never answers its health
// check) failed the call only when the stream gave up after 10 minutes,
// with no word of why (Discord: cgyy).
var nodeToolWakeWait = 2 * time.Minute

// needNodeTool is the turn runner's NeedNode: Child.Need, bounded by
// nodeToolWakeWait, its error saying what became of the child.
func (s *Server) needNodeTool(ctx context.Context, reason string) error {
	wctx, cancel := context.WithTimeout(ctx, nodeToolWakeWait)
	defer cancel()
	err := s.Child.Need(wctx, reason)
	if err == nil || ctx.Err() != nil || !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	why := "it did not start"
	if last := s.Child.LastExit(); last != "" {
		why = "it exited: " + last
	} else if s.Child.Starts() > 0 {
		why = "it started but did not answer its health check"
	}
	log.Printf("[GoLazy] %s: Node not ready in %s, %s", reason, nodeToolWakeWait, why)
	return fmt.Errorf("this tool runs on Alma's Node server, which was not ready in %s (%s); restart Alma and try again", nodeToolWakeWait, why)
}

// needWait is waitReady for a caller that cannot go on without Node: it
// asks for the child first.
func (s *Server) needWait(reason string) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		if s.lazyWants() {
			s.need(reason)
		}
		return s.waitReady(ctx)
	}
}

// proxyDemand is the proxy's ask before it waits for Node.
func (s *Server) proxyDemand(r *http.Request) {
	if !s.lazy() {
		return
	}
	reason := proxyWakeReason(r)
	s.parkUse(reason) // G245
	if s.lazyWants() {
		s.need(reason)
	}
}

// proxyWakeReason names a proxied request's wake: the route, then why the
// Go handler deferred it when it said (G349).
func proxyWakeReason(r *http.Request) string {
	reason := "proxy " + r.Method + " " + proxy.TracePath(r.URL.Path)
	if why := httpx.DeferWhyOf(r.Context()); why != "" {
		reason += " (" + why + ")"
	}
	return reason
}

// bridgeDemand is nodeAddr's ask (one frame below it: proxy.BridgeCall),
// with why the Go side left the call to Node when it said (G358).
func (s *Server) bridgeDemand(why string) {
	if !s.lazy() {
		return
	}
	s.demandAs(bridgeWakeReason(proxy.BridgeCall(), why))
}

// demandAs wakes a lazy child for reason (G427: a caller that names its
// own reason; bridgeDemand names a bridge call from the stack).
func (s *Server) demandAs(reason string) {
	s.parkUse(reason) // G245
	if s.lazyWants() {
		s.need(reason)
	}
}

// bridgeWakeReason names a bridge call's wake: the call and its caller,
// then why the Go side left it to Node when it said (G358).
func bridgeWakeReason(call, why string) string {
	reason := "bridge " + call
	if why != "" {
		reason += " (" + why + ")"
	}
	return reason
}

// lazyWire sets the hooks once the services exist (end of New).
func (s *Server) lazyWire() {
	if !s.lazy() {
		return
	}
	s.Proxy.Demand = s.proxyDemand
	s.Proxy.Track = s.parkTrack // G245
	s.Bridge.Idle = s.nodeIdle
	s.Bridge.AddrFor = s.nodeAddrFor // G358
	// A threads-rt call pushed on the threads bridge while Node is waking
	// (or up before every channel's upstream joined) waits for the
	// handovers too, as a call through Addr does: Node's broadcast for it
	// went out before /ws/memory's upstream was in (TestCtRTPushHandover).
	s.Bridge.Handover = s.awaitHandovers
	s.Bridge.IdleSettings = func(previous, current *jsonx.Object) {
		if !s.recOwned() {
			s.activityFollowWrite(previous, current) // G23
		}
		s.herdrSkillsWritten(previous, current) // herdr P1
		if r := nodeServiceReason(current, s.nativeRecorderInNode(), s.feishuBotGo(), s.discordBotGo(), s.relayGo(), s.telegramBotGo(), s.weixinBotGo(), s.teamHostGo(context.Background(), current), s.raftGo()); r != "" {
			s.need("settings " + r)
			return
		}
		s.teamHostIdle(context.Background()) // G283
	}
	wake := func(reason string) {
		if s.lazyWants() {
			s.need(reason)
		}
	}
	if s.SettingsW != nil {
		s.SettingsW.Wake = wake
	}
	if s.Threads != nil && s.Threads.Channel != nil {
		s.Threads.Channel.Wake = wake
		if s.Registry.Enabled(threads.Group) {
			// G7 part 6 (threads/localhub.go): unless ALMA_GO_TURN_BEGIN=0,
			// Go's hub serves /ws/threads alone while the child is idle;
			// a client frame that needs Node asks for it there.
			th := s.Threads
			th.LocalHub = s.nodeIdle
			th.Demand = wake
			th.Channel.Idle = th.LocalOpen
			th.Channel.Wake = func(reason string) {
				if !th.LocalOpen() {
					wake(reason)
				}
			}
			s.Bridge.IdleSync = func(typ string, data any) {
				if th.LocalOpen() {
					th.IdleSync(typ, data)
					return
				}
				s.idleThreadHookData(typ, data)
			}
		} else {
			s.Bridge.IdleSync = s.idleThreadHookData
		}
	} else {
		s.Bridge.IdleSync = s.idleThreadHookData
	}
	if s.Providers != nil && s.Providers.Channel != nil {
		s.Providers.Channel.Wake = wake
	}
}

// lazyBoot decides, once the database is migrated and the startup steps
// ran, whether this launch needs Node at once.
func (s *Server) lazyBoot(ctx context.Context) {
	if !s.lazy() {
		return
	}
	// G24: initializeActivityRecorder, Go's whether Node starts now or not.
	defer s.recorderBoot(ctx)
	if !s.early.Load() {
		reason := "boot: startup steps left to Node"
		if s.earlyWhy != "" { // G371: which step, or which switch
			reason += " (" + s.earlyWhy + ")"
		}
		s.need(reason)
		return
	}
	db := s.DB()
	if db == nil {
		s.need("boot: database not open")
		return
	}
	// teamCore.ensureTables(): Node's team step creates the ledger tables
	// the Go team routes read.
	if err := teamhost.EnsureTables(ctx, db); err != nil {
		s.need("boot: team tables: " + err.Error())
		return
	}
	if r := s.lazyBootNeed(ctx, db); r != "" {
		s.need("boot: " + r)
		return
	}
	log.Printf("[GoLazy] Node not started: serving in Go alone")
	s.teamMemberIdle(ctx)    // G47: the member's socket to its host
	s.teamHostIdle(ctx)      // G283: the host's listener and tunnel
	s.scheduledSendIdle(ctx) // G49: the scheduled-send timer
	s.loopTimerIdle(ctx)     // G50: the loop timer
	s.recoveryIdle(ctx, db)  // G51: startup recovery
	s.taskCleanup(ctx, db)   // G29: taskManager's startup cleanup
	s.codexCatalogIdle(ctx)  // G341: Codex models' Fast and depths
	s.taskSeed()             // G32a: Go's copy of the records
	s.pluginHostBoot(ctx)    // G23
	s.selfStartSchedulers(ctx, db)
	s.personalAttachIdle(ctx) // G38a
	s.lazyBootWork(ctx, db)   // email runners, computer-use entry, image probe
	// 6c(b) group 3: Node's startup runs mcpClientManager.initialize()
	// (goCall initialize); with no Node, Go starts its MCP servers itself,
	// so a woken Node's initialize finds them up and has no state to be
	// handed (its answer carries the state).
	if s.MCP != nil && os.Getenv("ALMA_NODE_GEN_MCP_BOOT") != "1" {
		go s.MCP.Initialize(context.WithoutCancel(ctx))
	}
}

// lazyBootNeed names what this launch needs Node for at once ("" none).
func (s *Server) lazyBootNeed(ctx context.Context, db *sql.DB) string {
	if s.lazyResets > 0 && !s.recoveryInGo() { // G51: Go resumes them
		return "generations to resume"
	}
	if plugins.SetKill() {
		return "plugins (G1 kill switch)"
	}
	dir, ok := pluginspath.Dir()
	if !ok {
		return "plugins dir unknown"
	}
	set := plugins.ReadSet(ctx, db, dir)
	if !set.Known {
		if set.Why != "" { // G349
			return "plugins unknown (" + set.Why + ")"
		}
		return "plugins unknown"
	}
	if !set.NodeFree() {
		if set.HooksWhy != "" { // G350
			return "plugins enabled (" + set.HooksWhy + ")"
		}
		return "plugins enabled"
	}
	if d := set.Dormant(); len(d) > 0 && ctx.Value(parkQuiet{}) == nil { // G46b: each wakes Node when used (G245: the parker's checks say it once)
		log.Printf("[GoLazy] plugins dormant until used: %s", strings.Join(d, ", "))
	}
	st, err := s.Settings.Stored(ctx)
	if err != nil {
		return "settings unreadable"
	}
	if s.selfUpdating() {
		return "self-update"
	}
	if r := nodeServiceReason(st, s.nativeRecorderInNode(), s.feishuBotGo(), s.discordBotGo(), s.relayGo(), s.telegramBotGo(), s.weixinBotGo(), s.teamHostGo(ctx, st), s.raftGo()); r != "" {
		return r
	}
	// initializeActivityRecorder upgrades a stored config in place (G24:
	// Go does, recorderBoot).
	if _, ok := jsonx.AsObject(field(st, "activityRecorder")); ok && !s.recOwned() {
		return "activityRecorder settings"
	}
	// A recorder from the default-on days with no choice stored: Node's
	// initializeActivityRecorder writes it down as opted in and starts it.
	if s.nativeRecorderInNode() && legacyRecorderOptIn(runtime.GOOS, nil, hasActivityRecords(ctx, db)) {
		return "activityRecorder opt-in upgrade"
	}
	if r := s.teamMemberBootNeed(ctx, db, st); r != "" { // G47
		return r
	}
	// Node's loop timer, unless Go runs the loops (G50).
	if r := loopsBootNeed(ctx, db); r != "" && !(r == "thread loops" && s.loopsInGo()) {
		return r
	}
	// Node's scheduled-send timer, unless Go holds the sends (G49).
	if r := scheduledSendBootNeed(ctx, db); r != "" && !(r == "scheduled sends" && s.schedSendInGo()) {
		return r
	}
	if r := cronJobsNeed(db); r != "" && !s.cronSelfStarts(r) {
		return r
	}
	// G22: Node's HeartbeatService ticks only when it starts with the
	// heartbeat on; Go's timer starts with it (heartbeatSelfStarts).
	if heartbeat.EnabledIn(st) && !s.heartbeatSelfStarts() {
		return "heartbeat"
	}
	if r := s.personalBootNeed(ctx, db); r != "" { // G38a
		return r
	}
	// G158: a swarm on Go rings its doorbells itself.
	if s.swarms == nil && activeSwarm(filepath.Join(store.DataDir(), "swarms"), time.Now()) {
		return "active swarm"
	}
	return s.bootNeedMore(ctx, db, time.Now()) // G23 lazy-default audit
}

// activeSwarmAge: a swarm not done and written within this long still has
// members to wake, which Node's SwarmService does (electron/swarm).
const activeSwarmAge = 24 * time.Hour

// activeSwarm reports a swarm under dir (<id>/swarm.json) that is not done
// and was updated within activeSwarmAge of now.
func activeSwarm(dir string, now time.Time) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "sw_") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name(), "swarm.json"))
		if err != nil {
			continue
		}
		var st struct {
			UpdatedAt string `json:"updatedAt"`
			Done      any    `json:"done"`
		}
		if json.Unmarshal(raw, &st) != nil || st.Done != nil {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, st.UpdatedAt); err == nil && now.Sub(t) < activeSwarmAge {
			return true
		}
	}
	return false
}

// nodeServiceReason names a section of settings st that makes Node start
// something at boot or on its write ("" none): the channel bots, the relay,
// the team host, the activity recorder's auto-start.
// feishuGo (G21a): the Feishu / Lark bots run in Go, so an enabled one
// needs no Node. relayGo (G37c): the relay settings, LAN direct and the
// phone pushes are Go's, so a paired relay needs no Node either. weixinGo
// (G45): the WeChat bot is Go's. raftGo (G284): the raft.build agent is.
func nodeServiceReason(st *jsonx.Object, native, feishuGo, discordGo, relayGo, telegramGo, weixinGo, teamGo, raftGo bool) string {
	sec := func(k string) *jsonx.Object { o, _ := jsonx.AsObject(field(st, k)); return o }
	on := func(o *jsonx.Object, k string) bool { return jsonx.Truthy(field(o, k)) }
	for _, k := range []string{"telegram", "discord"} {
		if k == "discord" && discordGo {
			continue // G21b: the bot is Go's (discordbridge/owned.go)
		}
		if k == "telegram" && telegramGo {
			continue // G39: the bot is Go's (telegrambridge/owned.go)
		}
		if o := sec(k); on(o, "enabled") && on(o, "botToken") {
			return k
		}
	}
	for _, k := range []string{"feishu", "lark", "weixin"} {
		if feishuGo && k != "weixin" || weixinGo && k == "weixin" {
			continue // G21a / G45: the bot is Go's
		}
		if on(sec(k), "enabled") {
			return k
		}
	}
	// initializeRaftBot: the raft.build agent is Node's (G189), unless Go
	// owns it (G284, raftbridge).
	if o := sec("raft"); !raftGo && on(o, "enabled") && on(o, "credential") {
		return "raft"
	}
	if o := sec("mobileRelay"); !relayGo && field(o, "enabled") == true {
		url, _ := field(o, "serverUrl").(string)
		code, _ := field(o, "connectCode").(string)
		if strings.TrimRight(url, "/") != "" && code != "" {
			return "mobileRelay"
		}
	}
	if host, _ := jsonx.AsObject(field(sec("team"), "host")); field(host, "enabled") == true && !teamGo {
		return "team host" // G283: unless Go hosts while Node is idle
	}
	// shouldAutoStartActivityRecorder, for Node's headless entry: opt-in
	// everywhere (X: @AnderLu29).
	if native && field(sec("activityRecorder"), "enabled") == true {
		return "activityRecorder"
	}
	return ""
}

// cronJobsNeed: Node starts the cron scheduler at boot; with a job to
// schedule (jobs.json, or the legacy cron_jobs table it migrates from),
// the launch needs Node.
func cronJobsNeed(db *sql.DB) string {
	data, err := os.ReadFile(filepath.Join(userConfigDir("cron"), "jobs.json"))
	if err == nil {
		v, perr := jsonx.Parse(data)
		if a, ok := v.([]any); perr != nil || !ok || len(a) > 0 {
			return "cron jobs"
		}
		return ""
	}
	if !os.IsNotExist(err) {
		return "cron jobs unreadable"
	}
	var n int
	if db.QueryRow("SELECT COUNT(*) FROM cron_jobs").Scan(&n) == nil && n > 0 {
		return "cron jobs (legacy table)"
	}
	return ""
}

// userConfigDir is CRON_DIR / personalStateDir for Node's headless entry
// (app.isPackaged false): $ALMA_USER_DATA_DIR/<name>, else
// ~/.config/astra-app/<name>.
func userConfigDir(name string) string {
	if d := os.Getenv("ALMA_USER_DATA_DIR"); d != "" {
		return filepath.Join(d, name)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "astra-app", name)
}

// lazyRouteStarted is, for a route group whose service Node starts at
// boot, whether it has started (nil: the group needs nothing).
func (s *Server) lazyRouteStarted(group string) func() bool {
	switch group {
	case cron.Group:
		if s.Cron != nil {
			return s.Cron.Started
		}
	case heartbeat.Group:
		if s.Heartbeat != nil && !s.hbOwned() { // G211: a held heartbeat waits for nothing
			return s.Heartbeat.Started
		}
	case personal.Group:
		if s.Personal != nil {
			return s.Personal.Started
		}
	}
	return nil
}

// lazyIdleRoute (G22): a read of a service Node starts at boot that need
// not wait for it while Node is idle. GET /api/cron/jobs with no job (a job
// on disk starts Node at boot, adding one wakes it) is a started service's
// empty list, which the route answers unstarted too; the heartbeat reads
// answer Node's start themselves (heartbeat.Service.Idle); the personal
// overview, approvals and runs read the agent Node would start
// (personalIdle; the runs' herdr chats come from personalHerdrChatsIdle,
// else Node's op wakes it).
// Kill switches ALMA_NODE_GEN_LAZY_CRON=1, ALMA_NODE_GEN_LAZY_HEARTBEAT=1,
// ALMA_NODE_GEN_LAZY_PERSONAL=1 (and ALMA_NODE_GEN_LAZY_PERSONALRUNS=1 for
// the runs).
func (s *Server) lazyIdleRoute(r *http.Request, group string) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	path := strings.ToLower(strings.TrimSuffix(r.URL.Path, "/"))
	switch group {
	case cron.Group:
		if path != "/api/cron/jobs" || !s.idleFor("CRON") {
			return false
		}
		db := s.DB()
		return db != nil && cronJobsNeed(db) == ""
	case heartbeat.Group:
		return (path == "/api/heartbeat/config" || path == "/api/heartbeat/status") && s.idleFor("HEARTBEAT")
	case personal.Group:
		switch path {
		case "/api/personal", "/api/personal/approvals":
		case "/api/personal/runs", "/api/personal/today":
			if !s.idleFor("PERSONALRUNS") {
				return false
			}
		default:
			// G23: the past main threads and a run by id, of the empty
			// agent. Kill switch ALMA_NODE_GEN_LAZY_PERSONALREADS=1.
			id, isRun := strings.CutPrefix(path, "/api/personal/runs/")
			if path != "/api/personal/past" && (!isRun || id == "" || strings.Contains(id, "/")) || !s.idleFor("PERSONALREADS") {
				return false
			}
		}
		return s.personalIdle() != nil
	}
	return false
}

// personalIdle is the agent Node's start would make while Node is idle:
// with no state.json (a state starts Node at boot) it is the empty agent,
// no main thread, so the notification watcher stays "off" and Node never
// pushes notification info. nil: Node's.
func (s *Server) personalIdle() *personal.Agent {
	if !s.idleFor("PERSONAL") {
		return nil
	}
	dir := userConfigDir("personal")
	if _, err := os.Stat(filepath.Join(dir, "state.json")); !os.IsNotExist(err) {
		return nil
	}
	a := personal.New(dir, nil)
	s.macNotifySyncInfo(a)
	return a
}

// lazyBootWait bounds a route's wait for the launch's lazyBoot.
const lazyBootWait = 15 * time.Second

// awaitLazyBoot (G273): a request that comes while Run is still in
// lazyBoot (Go serves from the first moment, G18d) waits for it, bounded
// by ctx and lazyBootWait, since the boot may yet start the service in Go
// (the personal agent of a state.json, a scheduler Go starts itself). A
// personal read that came before personalAttachIdle woke Node for nothing.
// true: it waited. Kill switch ALMA_NODE_GEN_LAZY_BOOTWAIT=1.
func (s *Server) awaitLazyBoot(ctx context.Context) bool {
	if !s.bootPending.Load() || !lazyIdleOn("BOOTWAIT") {
		return false
	}
	end := time.Now().Add(lazyBootWait)
	for s.bootPending.Load() && time.Now().Before(end) {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(20 * time.Millisecond):
		}
	}
	return true
}

// lazyRoute asks for Node before a route whose service only Node starts,
// and waits (bounded by ctx) for that start.
func (s *Server) lazyRoute(ctx context.Context, group string) error {
	if !s.lazy() {
		return nil
	}
	started := s.lazyRouteStarted(group)
	if started == nil || started() {
		return nil
	}
	if s.awaitLazyBoot(ctx) && started() { // G273
		return nil
	}
	if group == cron.Group && s.cronSelfStartIdle() { // g23_cron.go
		return nil
	}
	if group == personal.Group && s.personalWriteIdle(ctx) && started() { // G366
		return nil
	}
	s.need("route " + group)
	for !started() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	return nil
}

// nodeEnvOn: Node's process.env[k] === '1'.
// selfUpdating: the package's launcher started this server
// (ALMA_SERVER_VERSIONS), so Node's self-updater checks for and installs new
// versions in the background (electron/headless/self-update.ts) unless
// ALMA_AUTO_UPDATE turns that off.
func (s *Server) selfUpdating() bool {
	if s.nodeGetenv("ALMA_SERVER_VERSIONS") == "" {
		return false
	}
	if v, _ := s.selfUpdateGo(); v != "" {
		return false // G182: Go runs it
	}
	switch strings.ToLower(strings.TrimSpace(s.nodeGetenv("ALMA_AUTO_UPDATE"))) {
	case "0", "off", "false", "no", "manual":
		return false
	}
	return true
}

func (s *Server) nodeEnvOn(k string) bool {
	for i := len(s.nodeEnv) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(s.nodeEnv[i], k+"="); ok {
			return v == "1"
		}
	}
	return false
}

// memoryState is nodebridge.MemoryState, answered in Go while the lazy
// child is idle: memoryService.initialize() is loading sqlite-vec and
// createTables, which Go's schema step ran (schema.createMemoryTables, with
// the sqlite-vec Go's driver loads). A Node started later is a new child
// epoch, which Readiness asks again.
//
// G7 part 6c(b): with Go's memory state on, a lazy launch answers from Go's
// schema step after the wake too: the Node a turn woke runs no memory
// route Go serves, and asking it was the turn's MemoryState need (kill
// switch ALMA_NODE_GEN_MEMORY_STATE=1; OWNER and REGISTRY imply it).
func (s *Server) memoryState(ctx context.Context) (*nodebridge.MemoryStatus, error) {
	if s.nodeIdle() || (s.lazy() && memoryStateInGo()) {
		if db := s.DB(); db != nil {
			var one int
			if db.QueryRowContext(ctx, "SELECT 1 FROM sqlite_master WHERE name = 'memory_embeddings'").Scan(&one) == nil {
				return &nodebridge.MemoryStatus{Initialized: true}, nil
			}
		}
	}
	return s.Bridge.MemoryState(ctx)
}

// field is o[k] for an o that may be nil.
func field(o *jsonx.Object, k string) any {
	if o == nil {
		return nil
	}
	return o.Val(k)
}

// gatewayLimitsRegistry is r, or "off" when ALMA_NODE_GEN_GATEWAY_LIMITS=1
// leaves the gateway limits refresh to Node.
func gatewayLimitsRegistry(r *router.Registry) *router.Registry {
	if !providers.GatewayLimitsInGo() {
		return router.New("off")
	}
	return r
}

// memoryStateInGo: a lazy launch's memory state is Go's after the wake too.
func memoryStateInGo() bool {
	return os.Getenv("ALMA_NODE_GEN_MEMORY_STATE") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// feishuBotGo is whether the Feishu / Lark bots are Go's (G21a).
func (s *Server) feishuBotGo() bool { return s.FeishuBrain != nil && s.FeishuBrain.BotInGo() }

// discordBotGo is whether the Discord bot is Go's (G21b).
// relayGo: the relay sync (G37a) and the push sender (G37b) are both Go's.
func (s *Server) relayGo() bool { return s.RelaySync != nil && s.Push != nil }

func (s *Server) discordBotGo() bool { return s.DiscordBrain != nil && s.DiscordBrain.BotInGo() }
