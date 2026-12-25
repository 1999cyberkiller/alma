package sidecar

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/daemon"
)

// HealthInfo is the subset of GET /api/health desktop-native inspects to
// distinguish foreign users' servers, app-owned servers, and managed
// background daemons (plus version/binary identity for auto-updates).
type HealthInfo struct {
	Status          string `json:"status"`
	UID             *int   `json:"uid,omitempty"`
	Daemon          bool   `json:"daemon,omitempty"`
	Version         string `json:"version,omitempty"`
	GoVersion       string `json:"goVersion,omitempty"`
	VersionMismatch bool   `json:"versionMismatch,omitempty"`
	DataDir         string `json:"dataDir,omitempty"`
	ExecPath        string `json:"execPath,omitempty"`
}

func (h HealthInfo) isForeignUser() bool {
	me := os.Getuid()
	return me >= 0 && h.UID != nil && *h.UID != me
}

// ProbeHealth queries GET <base>/api/health and returns the parsed payload
// plus whether the server answered 200 OK.
func ProbeHealth(ctx context.Context, base string) (HealthInfo, bool) {
	ctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/health", nil)
	if err != nil {
		return HealthInfo{}, false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return HealthInfo{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return HealthInfo{}, false
	}
	var h HealthInfo
	_ = json.NewDecoder(resp.Body).Decode(&h)
	return h, true
}

type fa6DaemonController struct {
	supported      func() bool
	status         func() daemon.Info
	buildSpec      func(port int, appVersion, keychainService string) (daemon.Spec, error)
	install        func(spec daemon.Spec) error
	restart        func(ctx context.Context) error
	upgradeTimeout time.Duration
	bootTimeout    time.Duration
	// slowTimeout: how long a daemon that is still on its way up (running
	// under launchd/systemd, or listening as --daemon) is waited for in
	// all, past upgradeTimeout / bootTimeout (fa6AwaitDaemon).
	slowTimeout time.Duration
}

var fa6Daemon = fa6DaemonController{
	supported:      daemon.Supported,
	status:         daemon.Status,
	buildSpec:      BuildDaemonSpec,
	install:        daemon.Install,
	restart:        daemon.Restart,
	upgradeTimeout: 20 * time.Second,
	bootTimeout:    15 * time.Second,
	slowTimeout:    3 * time.Minute,
}

// What already holds the port when the app starts (X: DgdOahd58462: after
// an update the window came up with a spinner for a sidebar and no models,
// relaunching did not help, a reboot did):
//
//   - Alma's own server that no running Alma started (an earlier run's,
//     left by a crash or an update, maybe an older version whose Node half
//     never comes back while Go's /api/health still says ok) is stopped and
//     replaced, healthy or not. It is Alma's when it is the pid file's
//     server, or its program lies in this app's own bundle.
//   - Anything else that answers /api/health is attached to (the Electron
//     app, an alma-server the user runs).
//   - Anything else that holds the port without answering is left alone,
//     and the app's server starts on the next free port. The server used to
//     be started on the held port anyway: it moved itself up a port
//     (server-go listen, server.ts findAvailablePort) while the app waited
//     on the held one for as long as the stray process lived.
//
// Should the server move up a port all the same, the app follows it there
// (fa6Follow).

// fa6Claim clears port of an earlier run's server and reports whether the
// app should attach to what answers there.
func fa6Claim(ctx context.Context, base string, port int) (attach bool) {
	attach, _ = fa6ClaimInfo(ctx, base, port, Options{Attach: true})
	return attach
}

// fa6ClaimInfo clears port of an earlier run's non-daemon server and reports
// whether the app should attach to what answers there (and whether it is a
// managed background daemon).
func fa6ClaimInfo(ctx context.Context, base string, port int, opts Options) (attach bool, isDaemon bool) {
	h, healthy := ProbeHealth(ctx, base)
	if healthy && h.isForeignUser() {
		// Another user signed in on this computer runs Alma: its server
		// holds the port, and its chats, settings and keys are its own. Ours
		// starts on the next free port (Discord: Alex).
		log.Printf("backend: port %d is another user's alma-server; starting ours on a free port", port)
		return false, false
	}
	if healthy && h.Daemon {
		// Managed background daemon belonging to this user: attach instead of
		// terminating it. If the desktop app was updated to a newer bundle,
		// upgrade the service definition and restart the daemon cleanly first.
		if finalH, ok := fa6MaybeUpgradeDaemon(ctx, base, port, h, opts); ok {
			log.Printf("backend: attaching to background daemon on port %d (version %q, goVersion %q)", port, finalH.Version, finalH.GoVersion)
			return true, true
		}
		return false, false
	}
	if !healthy && os.Getenv("ALMA_SERVER_CMD") == "" && fa6Daemon.supported() && !fa6Held(port) {
		if fa6StartInstalledDaemon(ctx, base, port, opts) {
			return true, true
		}
	}
	pid := fa6ListenerPid(port)
	if pid <= 0 || pid == os.Getpid() {
		if healthy {
			logAttachedVersionMismatch(port, h, opts)
		}
		return healthy, false
	}
	cmd := fa6Command(pid)
	if !healthy && strings.Contains(cmd, "--daemon") {
		log.Printf("backend: background daemon %d on port %d is still starting; waiting for it", pid, port)
		if _, ok := fa6AwaitDaemon(ctx, base, port, "", fa6Daemon.bootTimeout); ok {
			return true, true
		}
		if fa6DaemonComing(port) {
			return true, true // fa6AwaitDaemon: never a second server on its data
		}
	}
	if fa6Ours(pid, cmd, port) && !fa6OwnerRuns(port, pid) {
		state := "does not answer"
		if healthy {
			state = "answers"
		}
		log.Printf("backend: alma-server %d on port %d was left by an earlier run (%s): stopping it — %s", pid, port, state, cmd)
		fa6Terminate(pid)
		fa6RemovePidOf(port, pid)
		fa6WaitFree(port, 3*time.Second)
		return false, false
	}
	if !healthy {
		log.Printf("backend: port %d is held by pid %d, which does not answer (%s)", port, pid, cmd)
	} else {
		logAttachedVersionMismatch(port, h, opts)
	}
	return healthy, false
}

func logAttachedVersionMismatch(port int, h HealthInfo, opts Options) {
	want := strings.TrimSpace(opts.AppVersion)
	mismatch := h.VersionMismatch ||
		(want != "" && h.GoVersion != "" && h.GoVersion != want) ||
		(want != "" && h.Version != "" && h.Version != want)
	if mismatch {
		log.Printf("backend: ERROR: attaching to server on port %d with version mismatch (app=%q, version=%q, goVersion=%q, versionMismatch=%v)",
			port, want, h.Version, h.GoVersion, h.VersionMismatch)
	}
}

func fa6SamePath(a, b string) bool {
	if a == "" || b == "" {
		return true
	}
	norm := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		return filepath.Clean(p)
	}
	return norm(a) == norm(b)
}

func fa6DaemonNeedsUpgrade(h HealthInfo, info daemon.Info, spec daemon.Spec, opts Options) bool {
	wantVer := strings.TrimSpace(opts.AppVersion)
	if wantVer == "" {
		wantVer = strings.TrimSpace(spec.Env["ALMA_VERSION"])
	}
	if h.VersionMismatch {
		return true
	}
	if wantVer != "" && h.Version != "" && h.Version != wantVer {
		return true
	}
	if wantVer != "" && h.GoVersion != "" && h.GoVersion != wantVer {
		return true
	}
	if spec.Program != "" && h.ExecPath != "" && !fa6SamePath(h.ExecPath, spec.Program) {
		return true
	}
	if info.Installed && spec.Program != "" && info.Program != "" && !fa6SamePath(info.Program, spec.Program) {
		return true
	}
	return false
}

// fa6MaybeUpgradeDaemon checks whether a healthy background daemon was
// launched from an older Alma bundle; when so, it rewrites the LaunchAgent /
// systemd unit to point to the current bundle, restarts the daemon, and waits
// for it to become healthy again.
func fa6MaybeUpgradeDaemon(ctx context.Context, base string, port int, h HealthInfo, opts Options) (HealthInfo, bool) {
	if !fa6Daemon.supported() {
		return h, true
	}
	spec, err := fa6Daemon.buildSpec(port, opts.AppVersion, opts.KeychainService)
	if err != nil {
		// Dev build or non-bundled launch: attach without modifying user's daemon.
		return h, true
	}
	info := fa6Daemon.status()
	if !info.Installed {
		// User started a standalone --daemon manually; leave it untouched.
		return h, true
	}
	if !fa6DaemonNeedsUpgrade(h, info, spec, opts) {
		return h, true
	}
	wantVer := strings.TrimSpace(opts.AppVersion)
	if wantVer == "" {
		wantVer = strings.TrimSpace(spec.Env["ALMA_VERSION"])
	}
	log.Printf("backend: background daemon on port %d is stale (running version=%q goVersion=%q mismatch=%v exec=%q, bundle version=%q exec=%q); updating service and restarting",
		port, h.Version, h.GoVersion, h.VersionMismatch, h.ExecPath, wantVer, spec.Program)
	if err := fa6Daemon.install(spec); err != nil {
		log.Printf("backend: background daemon upgrade failed: %v", err)
		return ProbeHealth(ctx, base)
	}
	timeout := fa6Daemon.upgradeTimeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	if upgraded, ok := fa6AwaitDaemon(ctx, base, port, wantVer, timeout); ok {
		log.Printf("backend: background daemon upgraded on port %d (version %q)", port, upgraded.Version)
		return upgraded, true
	}
	if h, ok := ProbeHealth(ctx, base); ok {
		return h, true
	}
	if fa6DaemonComing(port) {
		// Still not answering, but there: it is this data folder's server,
		// and the app's client keeps trying it. A second server would share
		// its database, leads.json and bots (fa6AwaitDaemon).
		log.Printf("backend: background daemon on port %d is still not answering; attaching to it anyway", port)
		return HealthInfo{Daemon: true}, true
	}
	log.Printf("backend: background daemon did not come back after upgrade")
	return HealthInfo{}, false
}

// After an update the daemon is restarted, and a restart can be slow: the
// old one closes its bots and database first, the new one may wait on the
// keychain. 0.4.2950 gave it 20 seconds and then started a server of its
// own on 23002 with the same data folder (bot@telestargate): `astra-app lead`
// talked to 24001's, the window to 23002's, each with its own leads.json
// in memory, and both polled the Telegram bot (getUpdates Conflict). So a
// daemon on its way up is waited for as long as it is — up to slowTimeout
// — and a daemon still there after that is attached to all the same; only
// one that went away leaves the app to start its own server.

// fa6AwaitDaemon waits for the daemon on base to answer (wantVer, as
// WaitDaemonHealthy): for first, then for as long as it is still coming
// (fa6DaemonComing), up to slowTimeout in all.
func fa6AwaitDaemon(ctx context.Context, base string, port int, wantVer string, first time.Duration) (HealthInfo, bool) {
	start := time.Now()
	wctx, cancel := context.WithTimeout(ctx, first)
	h, ok := WaitDaemonHealthy(wctx, base, wantVer)
	cancel()
	if ok {
		return h, true
	}
	slow := fa6Daemon.slowTimeout
	if slow <= first {
		return HealthInfo{}, false
	}
	logged := false
	for time.Since(start) < slow && ctx.Err() == nil && fa6DaemonComing(port) {
		if !logged {
			log.Printf("backend: background daemon on port %d is slow to answer (over %v); still waiting for it", port, first)
			logged = true
		}
		wctx, cancel := context.WithTimeout(ctx, min(fa6DaemonPoll, slow-time.Since(start)))
		h, ok := WaitDaemonHealthy(wctx, base, wantVer)
		cancel()
		if ok {
			log.Printf("backend: background daemon on port %d answered after %v", port, time.Since(start).Round(time.Second))
			return h, true
		}
	}
	return HealthInfo{}, false
}

// fa6DaemonPoll is how often fa6AwaitDaemon looks whether the daemon is
// still coming.
var fa6DaemonPoll = 2 * time.Second

// fa6DaemonComing reports whether the managed daemon is on its way up: the
// service manager has it running, or port's listener is a --daemon server.
func fa6DaemonComing(port int) bool {
	if info := fa6Daemon.status(); info.Installed && info.Running && (info.PID <= 0 || fa6Alive(info.PID)) &&
		(info.Port == port || (info.Port == 0 && port == DefaultPort)) {
		return true
	}
	if pid := fa6ListenerPid(port); pid > 0 && pid != os.Getpid() {
		return strings.Contains(fa6Command(pid), "--daemon")
	}
	return false
}

// fa6StartInstalledDaemon starts an already-installed background daemon if
// nothing is holding port yet, keeping daemon mode active on desktop launch.
func fa6StartInstalledDaemon(ctx context.Context, base string, port int, opts Options) bool {
	info := fa6Daemon.status()
	if !info.Installed {
		return false
	}
	if info.Port != port && !(info.Port == 0 && port == DefaultPort) {
		return false
	}
	spec, err := fa6Daemon.buildSpec(port, opts.AppVersion, opts.KeychainService)
	if err != nil {
		return false
	}
	if err := fa6Daemon.install(spec); err != nil {
		log.Printf("backend: failed to start installed daemon: %v", err)
		return false
	}
	timeout := fa6Daemon.bootTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if _, ok := fa6AwaitDaemon(ctx, base, port, "", timeout); ok {
		return true
	}
	return fa6DaemonComing(port) // fa6AwaitDaemon: never a second server on its data
}

// fa6BundlePrefix is this app's bundled server directory with a trailing
// separator, or "" when the app runs without one (dev, ALMA_SERVER_CMD).
var fa6BundlePrefix = func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	dir := BundleDir(exe)
	if resolveBundle(dir) == nil {
		return ""
	}
	return dir + string(filepath.Separator)
}

// fa6Ours reports whether the process pid, running cmd, is an Alma server
// this app's install started: the pid file's (still running the program it
// names), or a program in its bundle.
func fa6Ours(pid int, cmd string, port int) bool {
	if p, name, _, ok := fa6PidEntry(port); ok && p == pid && name != "" && strings.Contains(cmd, name) {
		return true
	}
	prefix := fa6BundlePrefix()
	return prefix != "" && strings.HasPrefix(cmd, prefix)
}

// fa6OwnerRuns reports whether an Alma that still runs started the server
// pid, as its pid file says. A pid of an app long gone that another
// program now has is not one (fa6ReapOrphan took it for a running Alma's).
func fa6OwnerRuns(port, pid int) bool {
	p, _, owner, ok := fa6PidEntry(port)
	if !ok || p != pid || owner <= 1 {
		return false
	}
	if owner == os.Getpid() {
		return true
	}
	if !fa6Alive(owner) {
		return false
	}
	exe, err := os.Executable()
	cmd := fa6Command(owner)
	return err != nil || cmd == "" || strings.Contains(cmd, filepath.Base(exe))
}

func fa6RemovePidOf(port, pid int) {
	if p, _, _, ok := fa6PidEntry(port); ok && p == pid {
		fa6RemovePid(port)
	}
}

// fa6PidEntry reads the pid file of port: the server's pid, its program
// and its app's pid.
func fa6PidEntry(port int) (pid int, name string, owner int, ok bool) {
	f := fa6PidFile(port)
	if f == "" {
		return 0, "", 0, false
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return 0, "", 0, false
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	pid, err = strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil || pid <= 1 {
		return 0, "", 0, false
	}
	if len(lines) >= 2 {
		name = strings.TrimSpace(lines[1])
	}
	if len(lines) >= 3 {
		owner, _ = strconv.Atoi(strings.TrimSpace(lines[2]))
	}
	return pid, name, owner, true
}

// fa6Held reports whether something accepts connections on port.
func fa6Held(port int) bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// fa6WaitFree waits up to d for port to be let go of.
func fa6WaitFree(port int, d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) && fa6Held(port) {
		time.Sleep(100 * time.Millisecond)
	}
}

// fa6FreePort is port when nothing holds it, else the first free one of the
// next hundred (the range the servers move up in), else port.
func fa6FreePort(port int) int {
	for p := port; p < port+100 && p <= 65535; p++ {
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p))
		if err != nil {
			continue
		}
		l.Close()
		if !fa6Held(p) { // a listener on another address of p
			return p
		}
	}
	return port
}

// fa6Follow, while the server starts and does not answer where it was
// told to listen, looks for where it does listen (a port taken after the
// app's check: it moves up by itself) and takes that address when it
// answers there. Only until StartWith returns: the app has not used the
// address yet.
func (s *Server) fa6Follow(ctx context.Context) bool {
	s.mu.Lock()
	pid, port := 0, s.Port
	if s.cmd != nil && s.cmd.Process != nil && !s.settled {
		pid = s.cmd.Process.Pid
	}
	s.mu.Unlock()
	if pid <= 0 {
		return false
	}
	for _, p := range fa6ListenPorts(pid) {
		base := fmt.Sprintf("http://127.0.0.1:%d", p)
		if p == port || !Healthy(ctx, base) {
			continue
		}
		log.Printf("backend: alma-server listens on port %d, not %d", p, port)
		s.mu.Lock()
		s.Port, s.BaseURL = p, base
		s.mu.Unlock()
		return true
	}
	return false
}

func (s *Server) base() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.BaseURL
}

// fa6ForeignUser reports whether the server at base says it runs as another
// user than this app (GET /api/health's uid). A server that does not say
// (an older one, or Windows) is not taken for another user's.
func fa6ForeignUser(ctx context.Context, base string) bool {
	h, ok := ProbeHealth(ctx, base)
	return ok && h.isForeignUser()
}
