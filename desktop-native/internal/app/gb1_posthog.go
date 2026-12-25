package app

// A small PostHog client: the capture side of posthog-js as origin uses it
// (src/lib/observability.ts getPostHogConfig, PostHogPageView.tsx).
//
//   - The key and host come in at build time, as origin's
//     VITE_PUBLIC_POSTHOG_KEY / VITE_PUBLIC_POSTHOG_HOST: cmd/almapack
//     passes them with -ldflags -X into gb1PHKey / gb1PHHost. No key: no
//     client, every capture is a no-op and nothing is ever requested.
//   - Events queue (bounded) and a goroutine POSTs them in batches to
//     {host}/batch/; a failed batch is dropped. Capture never blocks.
//   - Until the first settings load the analytics preference is unknown
//     and events wait; general.analyticsEnabled === false drops them and
//     sends nothing (ConditionalPostHogProvider never mounts).
//   - The identity is posthog-js's persistence blob, localStorage
//     ph_<token>_posthog: the Electron one (imported by z1, or read from
//     Electron's leveldb) keeps the same distinct_id.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// Set with -ldflags -X by cmd/almapack (from VITE_PUBLIC_POSTHOG_KEY/HOST).
var (
	gb1PHKey  string
	gb1PHHost string
)

const (
	gb1PHDefaultHost  = "https://us.i.posthog.com"
	gb1PHQueueMax     = 1000
	gb1PHPendingMax   = 200
	gb1PHBatchMax     = 50
	gb1PHInterval     = 3 * time.Second
	gb1PHFlushTimeout = 2 * time.Second
	gb1PHSessionIdle  = 30 * time.Minute // DEFAULT_SESSION_IDLE_TIMEOUT_SECONDS
	gb1PHSessionMax   = 24 * time.Hour   // SESSION_LENGTH_LIMIT_MILLISECONDS
)

// gb1PHConfig is the key and host, the build's unless ALMA_POSTHOG_KEY /
// ALMA_POSTHOG_HOST override them (tests point these at a fake server).
func gb1PHConfig() (key, host string) {
	key, host = gb1PHKey, gb1PHHost
	if v := os.Getenv("ALMA_POSTHOG_KEY"); v != "" {
		key = v
	}
	if v := os.Getenv("ALMA_POSTHOG_HOST"); v != "" {
		host = v
	}
	if host == "" {
		host = gb1PHDefaultHost
	}
	return strings.TrimSpace(key), strings.TrimRight(strings.TrimSpace(host), "/")
}

// gb1Consent is the analytics preference as far as it is known.
type gb1Consent int

const (
	gb1Unknown gb1Consent = iota // settings not loaded yet
	gb1On
	gb1Off
)

type gb1PHEvent struct {
	Event      string         `json:"event"`
	Properties map[string]any `json:"properties"`
	Timestamp  string         `json:"timestamp"`
	UUID       string         `json:"uuid"`
}

type gb1PH struct {
	key, host string
	http      *http.Client

	mu       sync.Mutex
	consent  gb1Consent
	pending  []gb1PHEvent // captured before the preference was known
	queue    []gb1PHEvent
	static   map[string]any
	distinct string
	device   string
	sesID    string
	sesStart time.Time
	sesLast  time.Time
	blob     map[string]any // the persistence object, written back merged
	now      func() time.Time

	kick  chan struct{}
	sendM sync.Mutex // one POST at a time
}

// gb1Client is the process's client; nil without a key.
var (
	gb1Client   *gb1PH
	gb1ClientMu sync.Mutex
)

func gb1PHGet() *gb1PH {
	gb1ClientMu.Lock()
	defer gb1ClientMu.Unlock()
	return gb1Client
}

// gb1NewPH makes a client and starts its sender; nil without a key.
func gb1NewPH(key, host string, hc *http.Client) *gb1PH {
	if key == "" {
		return nil
	}
	if hc == nil {
		hc = c3UpdClient() // settings.network's proxy, else the environment's
	}
	if hc.Timeout == 0 {
		hc.Timeout = 15 * time.Second
	}
	p := &gb1PH{key: key, host: host, http: hc, now: time.Now, kick: make(chan struct{}, 1)}
	p.static = map[string]any{
		"$os":                            gb1OSName(),
		"$device_type":                   "Desktop",
		"$lib":                           "astra-app-native",
		"$lib_version":                   gb1AppVersion(),
		"$timezone":                      ianaZone(),
		"$configured_session_timeout_ms": gb1PHSessionIdle.Milliseconds(),
	}
	p.loadIdentity()
	go p.loop()
	return p
}

func gb1OSName() string {
	switch runtime.GOOS {
	case "darwin":
		return "Mac OS X" // posthog-js detectOS
	case "windows":
		return "Windows"
	default:
		return "Linux"
	}
}

func gb1AppVersion() (v string) {
	defer func() { _ = recover() }()
	return mygo.App.Version()
}

func gb1Language() (l string) {
	defer func() { _ = recover() }()
	if ls := mygo.App.PreferredLanguages(); len(ls) > 0 {
		return ls[0]
	}
	return ""
}

// ---- identity (posthog-persistence.ts) ----

func (p *gb1PH) persistKey() string { return "ph_" + p.key + "_posthog" }

// gb1ElectronLSDir is Electron's localStorage leveldb; tests repoint it.
var gb1ElectronLSDir = func() string {
	d := z1ElectronUserData()
	if d == "" {
		return ""
	}
	return filepath.Join(d, "Local Storage", "leveldb")
}

// gb1ParseBlob reads a ph_<token>_posthog value.
func gb1ParseBlob(v string) map[string]any {
	var m map[string]any
	if json.Unmarshal([]byte(v), &m) != nil {
		return nil
	}
	if id, _ := m["distinct_id"].(string); id == "" {
		return nil
	}
	return m
}

func (p *gb1PH) loadIdentity() {
	key := p.persistKey()
	var blob map[string]any
	if v, ok := cvLocalGet(key); ok {
		blob = gb1ParseBlob(v)
	}
	imported := false
	if blob == nil {
		if dir := gb1ElectronLSDir(); dir != "" {
			if v, ok := c3LSRead(dir, key); ok {
				blob = gb1ParseBlob(v)
				imported = blob != nil
			}
		}
	}
	fresh := blob == nil
	if fresh {
		id := gb1UUIDv7()
		blob = map[string]any{"distinct_id": id, "$device_id": id, "$user_state": "anonymous"}
	}
	p.blob = blob
	p.distinct, _ = blob["distinct_id"].(string)
	p.device, _ = blob["$device_id"].(string)
	if p.device == "" {
		p.device = p.distinct
		blob["$device_id"] = p.device
	}
	// $sesid: [lastActivity ms, sessionId, sessionStart ms]
	if s, ok := blob["$sesid"].([]any); ok && len(s) == 3 {
		last, _ := s[0].(float64)
		id, _ := s[1].(string)
		start, _ := s[2].(float64)
		if id != "" {
			p.sesID, p.sesLast, p.sesStart = id, time.UnixMilli(int64(last)), time.UnixMilli(int64(start))
		}
	}
	if fresh || imported {
		p.persistLocked()
	}
	if imported {
		log.Printf("analytics: kept Electron's PostHog distinct_id")
	}
}

// persistLocked writes the blob back (p.mu held, or before the sender).
func (p *gb1PH) persistLocked() {
	if p.sesID != "" {
		p.blob["$sesid"] = []any{p.sesLast.UnixMilli(), p.sesID, p.sesStart.UnixMilli()}
	}
	if b, err := json.Marshal(p.blob); err == nil {
		cvLocalSet(p.persistKey(), string(b))
	}
}

// session is sessionid.ts checkAndGetSessionAndWindowId: a new id after
// 30 idle minutes or 24 hours. It reports whether the id changed.
func (p *gb1PH) session(now time.Time) bool {
	if p.sesID != "" && now.Sub(p.sesLast) < gb1PHSessionIdle && now.Sub(p.sesStart) < gb1PHSessionMax {
		p.sesLast = now
		return false
	}
	p.sesID, p.sesStart, p.sesLast = gb1UUIDv7At(now), now, now
	return true
}

// ---- capture ----

// capture queues an event. url is $current_url; windowID is $window_id.
func (p *gb1PH) capture(event string, props map[string]any, url, windowID string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.consent == gb1Off {
		return
	}
	now := p.now()
	newSession := p.session(now)
	ev := gb1PHEvent{Event: event, Timestamp: now.UTC().Format("2006-01-02T15:04:05.000Z07:00"), UUID: gb1UUIDv7At(now)}
	pr := make(map[string]any, len(p.static)+len(props)+12)
	for k, v := range p.static {
		pr[k] = v
	}
	pr["token"] = p.key
	pr["distinct_id"] = p.distinct
	pr["$device_id"] = p.device
	pr["$session_id"] = p.sesID
	if windowID != "" {
		pr["$window_id"] = windowID
	}
	if url != "" {
		pr["$current_url"] = url
	}
	_, off := now.Zone()
	pr["$timezone_offset"] = -off / 60 // Date.getTimezoneOffset
	pr["$insert_id"] = gb1RandID()
	pr["$time"] = float64(now.UnixMilli()) / 1000
	pr["$is_identified"] = false
	pr["$process_person_profile"] = false // person_profiles: identified_only
	for k, v := range props {
		if v != nil {
			pr[k] = v
		}
	}
	ev.Properties = pr
	if newSession {
		p.persistLocked()
	}
	if p.consent == gb1Unknown {
		if len(p.pending) < gb1PHPendingMax {
			p.pending = append(p.pending, ev)
		}
		return
	}
	p.enqueueLocked(ev)
}

func (p *gb1PH) enqueueLocked(ev gb1PHEvent) {
	if len(p.queue) >= gb1PHQueueMax {
		return // full: drop
	}
	p.queue = append(p.queue, ev)
	if len(p.queue) >= gb1PHBatchMax {
		select {
		case p.kick <- struct{}{}:
		default:
		}
	}
}

// setConsent applies general.analyticsEnabled. on→ sends $opt_in first
// (PostHogPageView's opt_in_capturing), then whatever waited.
func (p *gb1PH) setConsent(on bool, url, windowID string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	prev := p.consent
	if !on {
		p.consent, p.pending, p.queue = gb1Off, nil, nil
		p.mu.Unlock()
		return
	}
	if prev == gb1On {
		p.mu.Unlock()
		return
	}
	waiting := p.pending
	p.pending = nil
	p.consent = gb1On
	p.mu.Unlock()
	p.capture("$opt_in", nil, url, windowID)
	p.mu.Lock()
	for _, ev := range waiting {
		p.enqueueLocked(ev)
	}
	p.mu.Unlock()
	p.kickNow()
}

func (p *gb1PH) kickNow() {
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

func (p *gb1PH) loop() {
	t := time.NewTicker(gb1PHInterval)
	defer t.Stop()
	for {
		select {
		case <-t.C:
		case <-p.kick:
		}
		p.send(context.Background())
	}
}

// send POSTs the queue in batches of ≤50 (at most a full queue per call).
func (p *gb1PH) send(ctx context.Context) {
	p.sendM.Lock()
	defer p.sendM.Unlock()
	for range 20 {
		p.mu.Lock()
		if len(p.queue) == 0 || p.consent != gb1On {
			p.mu.Unlock()
			return
		}
		n := min(len(p.queue), gb1PHBatchMax)
		batch := append([]gb1PHEvent(nil), p.queue[:n]...)
		p.queue = append(p.queue[:0], p.queue[n:]...)
		p.mu.Unlock()
		if err := p.post(ctx, batch); err != nil {
			log.Printf("analytics: dropped %d events: %v", len(batch), err)
			if ctx.Err() != nil {
				return
			}
		}
	}
}

func (p *gb1PH) post(ctx context.Context, batch []gb1PHEvent) error {
	body, err := json.Marshal(map[string]any{
		"api_key": p.key,
		"batch":   batch,
		"sent_at": p.now().UTC().Format("2006-01-02T15:04:05.000Z07:00"),
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.host+"/batch/", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := p.http.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return nil
}

// flush sends what is queued (on quit), bounded by timeout.
func (p *gb1PH) flush(timeout time.Duration) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.sesID != "" && p.consent != gb1Off {
		p.persistLocked() // the last activity, for the next launch's session
	}
	p.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	done := make(chan struct{})
	go func() { p.send(ctx); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// ---- ids ----

// gb1UUIDv7At is posthog-js uuidv7(): 48-bit ms timestamp, version 7.
func gb1UUIDv7At(t time.Time) string {
	var b [16]byte
	_, _ = rand.Read(b[6:])
	ms := uint64(t.UnixMilli())
	for i := 0; i < 6; i++ {
		b[i] = byte(ms >> (40 - 8*i))
	}
	b[6] = b[6]&0x0f | 0x70
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func gb1UUIDv7() string { return gb1UUIDv7At(time.Now()) }

// gb1RandID is $insert_id (uid(): 16 base-36 characters).
func gb1RandID() string {
	const abc = "0123456789abcdefghijklmnopqrstuvwxyz"
	var b [16]byte
	_, _ = rand.Read(b[:])
	for i := range b {
		b[i] = abc[int(b[i])%len(abc)]
	}
	return string(b[:])
}

// ---- process entry points ----

// Gb1Start creates the client (when the build has a key) and makes a the
// main window's App: its route drives $pageview. Call on the UI thread.
func Gb1Start(a *App) {
	gb1ClientMu.Lock()
	if gb1Client == nil {
		key, host := gb1PHConfig()
		gb1Client = gb1NewPH(key, host, nil)
	}
	gb1ClientMu.Unlock()
	gb1MainApp.Store(a)
	gb1InstallHooks()
	if p := gb1PHGet(); p != nil && a != nil && a.win != nil {
		p.desktop()
		gb1WatchWakes() // G342
	}
}

// desktop adds navigator.language and window.screen once. Both wait on
// mygo's main loop, so only with a running app (a window).
func (p *gb1PH) desktop() {
	if l := gb1Language(); l != "" {
		p.mu.Lock()
		p.static["$browser_language"] = l
		p.static["$browser_language_prefix"] = strings.SplitN(l, "-", 2)[0]
		p.mu.Unlock()
	}
	defer func() { _ = recover() }()
	d := mygo.Screen.PrimaryDisplay()
	if d.Bounds.Width > 0 {
		p.mu.Lock()
		p.static["$screen_width"] = d.Bounds.Width
		p.static["$screen_height"] = d.Bounds.Height
		p.mu.Unlock()
	}
}

// Gb1Flush sends what is queued; on quit, ≤2s.
func Gb1Flush() {
	gb1PHGet().flush(gb1PHFlushTimeout)
}
