//go:build contract

package contract

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	b34HHMM    = regexp.MustCompile(`\b\d{2}:\d{2}\b`)
	b34Fatigue = regexp.MustCompile(`"fatigue":[0-9.]+,"level":"[a-z]+"`)
	b34Night   = regexp.MustCompile(`"isNight":(true|false)`)
	b34HTMLErr = regexp.MustCompile(`(?s)^<!DOCTYPE html>.*?<pre>([^<]*)<br>`)
)

// TestCtMiscB34 records the B34 routes' answers in node mode
// (CT_UPDATE_GOLDEN=1); go, go-proxy and TURNS must match them byte for
// byte. Rows are seeded straight into the server's database (only the
// recorder, never started here, writes them) and removed afterwards. No
// upstream is involved: the semantic search is only asked with an empty
// query, which never reaches the embedder.
func TestCtMiscB34(t *testing.T) {
	c := newClient(t)
	rec := &b32Rec{}
	data := os.Getenv("ALMA_CT_DATA")
	if data == "" {
		t.Skip("ALMA_CT_DATA is not set")
	}
	rec.repl = append(rec.repl, filepath.Dir(data), "<SANDBOX>", esc(filepath.Dir(data)), "<SANDBOX>")
	// An etag hashes the body before the sandbox path is replaced, and the
	// content-length counts the sandbox path's bytes (mktemp's length differs
	// between machines): a length that matches the body is recorded as such.
	sandboxed := func(res *ctResp) *ctResp {
		if strings.Contains(string(res.Body), filepath.Dir(data)) || strings.Contains(string(res.Body), esc(filepath.Dir(data))) {
			res.Header.Del("Etag")
			if res.Header.Get("Content-Length") == strconv.Itoa(len(res.Body)) {
				res.Header.Set("Content-Length", "<body length>")
			}
		}
		return res
	}
	// Express's HTML error page carries the bundle's stack: keep the message.
	htmlErr := func(res *ctResp) *ctResp {
		if m := b34HTMLErr.FindSubmatch(res.Body); m != nil {
			res.Body = append([]byte("<html error> "), m[1]...)
			res.Header.Del("Content-Length")
		}
		return res
	}

	// ---- activity-recorder ------------------------------------------------
	arConfig(t, c) // creates the store; restores the config at the end
	out := filepath.Join(data, "ct-b34-rec")
	snaps := filepath.Join(out, "snapshots")
	if err := os.MkdirAll(snaps, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(out) })
	c.put("/api/activity-recorder/config", map[string]any{"outputDir": out}).Want(200)

	db := ctDB(t)
	wipe := func() {
		for _, tb := range []string{"activity_ocr_frames", "activity_snapshots", "activity_events", "activity_summaries", "activity_sessions"} {
			ctExec(t, db, "DELETE FROM "+tb+" WHERE id LIKE 'ctb34%'")
		}
	}
	wipe()
	t.Cleanup(wipe)

	const t0 = int64(978307200000) // 2001-01-01T00:00:00Z
	ctExec(t, db, `INSERT INTO activity_sessions (id, started_at, ended_at, duration_ms, trigger_kind, app_names, event_count,
		snapshot_count, total_bytes, analysis_status, analysis_title, analysis_description, analysis_model, analyzed_at,
		worth_memory, is_meeting, entities, topics, project, highlights, created_at, updated_at) VALUES
		('ctb34-alpha-1', ?, ?, 600000, 'app_switch', '["Code","Safari"]', 3, 2, 1234, 'analyzed', 'Fix é bug', 'two
lines', 'ct-model', ?, 1, 0, '{"people":["ct"]}', '["go"]', 'alma', '[{"t":1}]', ?, ?),
		('ctb34-alpha-2', ?, ?, NULL, 'idle', 'nope', 0, 0, 0, 'pending', NULL, NULL, NULL, NULL, 0, 1, '[1]', '1e400', NULL, '', ?, ?),
		('ctb34-beta', ?, ?, 60000, 'idle', '[]', 1, 0, 99, 'failed', NULL, NULL, NULL, NULL, 0, 0, '{}', '[]', NULL, '[]', ?, ?)`,
		t0, t0+600000, t0+700000, t0, t0+1,
		t0+3600000, t0+3600001, t0+3600000, t0+3600000, // ended: an open session would be the digest's active one
		t0+7200000, t0+7260000, t0+7200000, t0+7200000)
	ctExec(t, db, `INSERT INTO activity_events (id, session_id, timestamp, kind, app_name, data, created_at) VALUES
		('ctb34-e1', 'ctb34-alpha-1', ?, 'app_focus', 'Code', '{"bundle":"x"}', ?),
		('ctb34-e2', 'ctb34-alpha-1', ?, 'keystroke', NULL, 'bad json', ?)`, t0+1000, t0+1000, t0+2000, t0+2000)
	ctExec(t, db, `INSERT INTO activity_snapshots (id, session_id, timestamp, file_path, width, height, size_bytes, trigger,
		app_name, window_title, hash_hex, histogram, diff_pct, created_at) VALUES
		('ctb34-p1', 'ctb34-alpha-1', ?, '/x/1.jpg', 10, 20, 30, 'app_switch', 'Code', 'w', 'ab', '[1,2]', 0.5, ?),
		('ctb34-p2', 'ctb34-alpha-1', ?, '/x/2.jpg', 0, 0, 0, 'heartbeat', NULL, NULL, NULL, NULL, NULL, ?)`, t0+1500, t0+1500, t0+2500, t0+2500)
	ctExec(t, db, `INSERT INTO activity_ocr_frames (id, snapshot_id, session_id, text, char_count, embedding, created_at) VALUES
		('ctb34-o1', 'ctb34-p1', 'ctb34-alpha-1', 'hello ctb34 needle', 18, x'0000803f00000040', ?),
		('ctb34-o2', 'ctb34-p2', 'ctb34-alpha-1', '100% done_ok ctb34', 18, NULL, ?)`, t0+1600, t0+2600)
	ctExec(t, db, `INSERT INTO activity_summaries (id, kind, date_key, summary, stats, model, is_partial, created_at, updated_at) VALUES
		('ctb34-d', 'daily', '2001-01-01', 'a day', '{"sessions":3}', 'ct-model', 0, ?, ?),
		('ctb34-w', 'weekly', '2001-W01', NULL, 'oops', NULL, 1, ?, ?)`, t0, t0, t0, t0)

	// route: GET /api/activity-recorder/status
	rec.resp("status", sandboxed(c.get("/api/activity-recorder/status")), true)

	// route: GET /api/activity-recorder/sessions
	win := fmt.Sprintf("since=%d&until=%d", t0, t0+86400000)
	for _, q := range []string{win, win + "&limit=2", win + "&limit=0", win + "&limit=abc", win + "&limit=2.9",
		win + "&analysisStatus=analyzed", win + "&analysisStatus=", fmt.Sprintf("since=%d&until=%d", t0+3600000, t0+3600000),
		fmt.Sprintf("since=%d&until=%d&since=1", t0, t0), win + "&limit[]=1"} {
		rec.resp("sessions "+q, htmlErr(c.get("/api/activity-recorder/sessions?"+q)), false)
	}
	rec.resp("sessions headers", c.get("/api/activity-recorder/sessions?"+win+"&limit=1"), true)

	// route: GET /api/activity-recorder/sessions/:id
	for _, id := range []string{"ctb34-alpha-1", "ctb34-alpha-2", "ctb34-bet", "ctb34-alph", "ctb3", "ctb34-missing", "CTB34-BETA"} {
		rec.resp("session "+id, c.get("/api/activity-recorder/sessions/"+esc(id)), false)
	}

	// route: GET /api/activity-recorder/search/keyword
	for _, q := range []string{"q=ctb34", "q=needle&limit=1", "q=100%25", "q=done_ok", "q=", "q=%20%20", "q=ctb34&limit=0", "q=ctb34&limit=x", "", "q=nothing-ctb34-here"} {
		rec.resp("keyword "+q, htmlErr(c.get("/api/activity-recorder/search/keyword?"+q)), false)
	}
	// route: GET /api/activity-recorder/search/semantic
	for _, q := range []string{"", "q=", "q=%20", "q=&limit=3"} {
		rec.resp("semantic "+q, c.get("/api/activity-recorder/search/semantic?"+q), true)
	}

	// route: GET /api/activity-recorder/summary/daily/:dateKey
	for _, k := range []string{"2001-01-01", "1999-01-01", "2001-W01"} {
		rec.resp("daily "+k, c.get("/api/activity-recorder/summary/daily/"+esc(k)), false)
	}
	// route: GET /api/activity-recorder/summary/weekly/:weekKey
	for _, k := range []string{"2001-W01", "2001-01-01"} {
		rec.resp("weekly "+k, c.get("/api/activity-recorder/summary/weekly/"+esc(k)), false)
	}

	// route: GET /api/activity-recorder/snapshot-file
	img := filepath.Join(snaps, "ct.jpg")
	mtime := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for name, body := range map[string]string{"ct.jpg": "ct-jpeg", "ct.png": "ct-png", ".hidden.jpg": "h"} {
		f := filepath.Join(snaps, name)
		if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Chtimes(f, mtime, mtime)
	}
	for _, p := range []string{"", img, filepath.Join(snaps, "ct.png"), filepath.Join(snaps, "..", "snapshots", "ct.jpg"),
		filepath.Join(snaps, "missing.jpg"), filepath.Join(data, "chat_threads.db"), "/etc/hosts", out, out + "x/a.jpg"} {
		rec.resp("snapshot-file "+p, sandboxed(c.get("/api/activity-recorder/snapshot-file?path="+esc(p))), true)
	}

	// route: GET /api/activity-recorder/digest
	//
	// The digest counts the sessions started since local midnight ("Today")
	// and those inside the lookback ("Recent", at least 5 minutes), and
	// prints how long ago the open session started. The seeds keep their
	// usual offsets from now (an ended session 50 minutes back, the open one
	// 20) but never start before local midnight: just after midnight they
	// sit right after it instead, and the open session's age (the only
	// number that then moves) is checked against the seed and rewritten to
	// the recorded 20. Within 7 minutes of midnight no seed can be both
	// today and outside a 5-minute lookback, so the test waits that out.
	now := b34DigestClock(t)
	mid := b34LocalMidnight(now).UnixMilli()
	s1 := max(now.Add(-50*time.Minute-10*time.Second).UnixMilli(), mid+30000)
	s2 := max(now.Add(-20*time.Minute-10*time.Second).UnixMilli(), mid+10000)
	minute := int64(60000)
	ctExec(t, db, `INSERT INTO activity_sessions (id, started_at, ended_at, duration_ms, app_names, event_count, snapshot_count,
		analysis_status, analysis_title, analysis_description, created_at, updated_at) VALUES
		('ctb34-now-1', ?, ?, 600000, '["Code","Safari"]', 3, 2, 'analyzed', 'Digest  title', 'desc
two', ?, ?),
		('ctb34-now-2', ?, NULL, NULL, '["Terminal"]', 7, 1, 'pending', NULL, NULL, ?, ?)`,
		s1, s1+10*minute, s1+10*minute+10000, s1+10*minute+10000,
		s2, s2+10000, s2+10000)
	ctExec(t, db, `INSERT INTO activity_events (id, session_id, timestamp, kind, app_name, data, created_at) VALUES
		('ctb34-ne1', 'ctb34-now-1', ?, 'app_focus', 'Code', '{}', 1),
		('ctb34-ne2', 'ctb34-now-1', ?, 'app_focus', 'Safari', '{}', 1)`, s1+1*minute, s1+4*minute)
	ctExec(t, db, `INSERT INTO activity_snapshots (id, session_id, timestamp, file_path, created_at) VALUES
		('ctb34-np1', 'ctb34-now-1', ?, '/x/n.jpg', 1)`, s1+5*minute+10000)
	ctExec(t, db, `INSERT INTO activity_ocr_frames (id, snapshot_id, session_id, text, created_at) VALUES
		('ctb34-no1', 'ctb34-np1', 'ctb34-now-1', '  ocr   text ', 1)`)
	for _, q := range []string{"", "lookbackMin=1", "lookbackMin=0&maxAnalyzed=0", "maxCrystals=1", "maxAnalyzed=x", "lookbackMin=abc", "lookbackMin=99999&maxAnalyzed=99"} {
		before := time.Now().UnixMilli()
		res := c.get("/api/activity-recorder/digest?" + q)
		after := time.Now().UnixMilli()
		b34DigestAge(t, res, q, b34JSRound(float64(before-s2)/60000), b34JSRound(float64(after-s2)/60000))
		res.Body = b34HHMM.ReplaceAll(res.Body, []byte("HH:MM"))
		res.Header.Del("Etag") // hashes the times
		rec.resp("digest "+q, res, true)
	}

	// ---- alma vitals --------------------------------------------------------
	home := ctSandboxHome(t, c)
	cfgDir := filepath.Join(home, ".config", "astra-app")
	fatigueFile := filepath.Join(cfgDir, "fatigue.json")
	baseFile := filepath.Join(cfgDir, "emotions", "base.md")
	for _, f := range []string{fatigueFile, baseFile} {
		if _, err := os.Stat(f); err == nil {
			t.Fatalf("%s already exists in the sandbox", f)
		}
	}
	if err := os.MkdirAll(filepath.Dir(baseFile), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(fatigueFile); os.Remove(baseFile) })
	night := fmt.Sprint(now.Hour() >= 23 || now.Hour() < 8)
	vitals := func(label string) {
		t.Helper()
		res := c.get("/api/alma/vitals")
		if m := b34Night.FindSubmatch(res.Body); m != nil && string(m[1]) != night {
			t.Errorf("%s: isNight %s at hour %d", label, m[1], now.Hour())
		}
		res.Body = b34Night.ReplaceAll(res.Body, []byte(`"isNight":<NIGHT>`))
		// Fatigue with no saved state follows the hour; a saturated one
		// (100, sleeping) does not and is kept.
		if !strings.Contains(string(res.Body), `"fatigue":100,"level":"sleeping"`) {
			res.Body = b34Fatigue.ReplaceAll(res.Body, []byte(`"fatigue":<F>,"level":<L>`))
		}
		res.Header.Del("Etag")
		res.Header.Del("Content-Length")
		rec.resp("vitals "+label, res, true)
	}
	writeF := func(f, s string) {
		t.Helper()
		if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// route: GET /api/alma/vitals
	vitals("no files")
	nowMs := now.UnixMilli()
	writeF(fatigueFile, fmt.Sprintf(`{"fatigue":200,"lastMessageTime":%d}`, nowMs))
	vitals("saturated")
	writeF(fatigueFile, fmt.Sprintf(`{"fatigue":200,"lastMessageTime":%d,"manualSleep":true,"lastRestTime":%d}`, nowMs, nowMs))
	vitals("manual sleep, fresh rest")
	writeF(fatigueFile, `{not json`)
	vitals("broken fatigue.json")
	writeF(fatigueFile, `[1]`)
	vitals("array fatigue.json")
	writeF(fatigueFile, fmt.Sprintf(`{"fatigue":"200","lastMessageTime":%d}`, nowMs))
	vitals("string fatigue")
	os.Remove(fatigueFile)
	fresh := now.UTC().Format("2006-01-02T15:04:05.000Z")
	for _, b := range [][2]string{
		{"base fresh", "---\nmood: ct-calm\nenergy: 3\nvalence: 9\nupdated: " + fresh + "\n---\nbody\n"},
		{"base stale", "---\nmood: ct-old\nenergy: 3\nupdated: 2001-01-01T00:00:00Z\n---\n"},
		{"base no energy", "---\nmood: ct-x\nenergy: abc\nupdated: " + fresh + "\n---\n"},
		{"base no front", "mood: ct\n"},
		{"base proto", "---\n__proto__: x\nmood: ct-p\nupdated: " + fresh + "\n---\n"},
		{"base date only", "---\nmood: ct-d\nupdated: 2001-01-01\n---\n"},
		{"base odd updated", "---\nmood: ct-o\nupdated: yesterday\n---\n"},
	} {
		label := b[0]
		writeF(baseFile, b[1])
		res := c.get("/api/alma/vitals")
		res.Body = []byte(strings.ReplaceAll(string(res.Body), fresh, "<FRESH>"))
		res.Body = b34Night.ReplaceAll(res.Body, []byte(`"isNight":<NIGHT>`))
		res.Body = b34Fatigue.ReplaceAll(res.Body, []byte(`"fatigue":<F>,"level":<L>`))
		rec.line("vitals %s -> %d %s", label, res.Status, res.Body)
	}

	// ---- browser-relay ------------------------------------------------------
	// route: GET /api/browser-relay/config
	for _, origins := range [][]string{nil, {"http://evil.example"}, {"chrome-extension://abc"}, {""}, {"null"},
		{"CHROME-EXTENSION://abc"}, {"http://a.example", "http://b.example"}} {
		cl := newClient(t)
		for _, o := range origins {
			cl.hdr.Add("Origin", o)
		}
		res := cl.get("/api/browser-relay/config")
		if res.Status == 200 {
			rec.line("browser-relay %q -> 200 keys=%v", origins, b32Keys(t, res.Body))
		} else {
			rec.resp(fmt.Sprintf("browser-relay %q", origins), res, true)
		}
	}

	// ---- support exports ----------------------------------------------------
	// The ledger holds whatever earlier tests' turns wrote: entries are
	// reduced to their count class, the titles and empty texts are kept.
	// route: GET /api/support/exports/:kind
	for _, kind := range []string{"errors", "rearview", "secrets", "ERRORS", "errors.json", "%E4%B8%AD"} {
		res := c.get("/api/support/exports/" + kind)
		if res.Status != 200 {
			rec.resp("support "+kind, res, true)
			continue
		}
		var o struct{ Title, Text string }
		if err := json.Unmarshal(res.Body, &o); err != nil {
			t.Fatal(err)
		}
		// Empty (as in a run of this test alone) or "<t> <c> <m>" lines.
		text := "<empty or entries>"
		if o.Text != "（最近 500 条足迹中没有异常 — 问题可能不在已覆盖的系统边界上）" && o.Text != "（倒后镜为空）" {
			for _, l := range strings.Split(o.Text, "\n") {
				if strings.Count(l, " ") < 2 || strings.HasPrefix(l, "（") {
					text = o.Text
				}
			}
		}
		rec.line("support %s -> 200 title=%q text=%q type=%s", kind, o.Title, text, res.Header.Get("Content-Type"))
	}

	goldenCompare(t, "misc-b34.golden.txt", rec.lines)
}

var (
	b34Started  = regexp.MustCompile(`started (-?\d+) min ago`)
	b34Terminal = regexp.MustCompile(`Terminal \((-?\d+)m\)`)
)

// b34LocalMidnight is the digest's startOfDay.setHours(0, 0, 0, 0).
func b34LocalMidnight(now time.Time) time.Time {
	y, m, d := now.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, now.Location())
}

// b34DigestClock is now, once local time is at least 7 minutes past
// midnight and a minute short of the next one (the digest seeds need both).
func b34DigestClock(t *testing.T) time.Time {
	t.Helper()
	now := time.Now()
	mid := b34LocalMidnight(now)
	next := b34LocalMidnight(mid.Add(36 * time.Hour))
	var until time.Time
	switch {
	case now.Sub(mid) < 7*time.Minute:
		until = mid.Add(7 * time.Minute)
	case next.Sub(now) < time.Minute:
		until = next.Add(7 * time.Minute)
	default:
		return now
	}
	t.Logf("digest: local time %s is too close to midnight; waiting until %s", now.Format("15:04:05"), until.Format("15:04:05"))
	time.Sleep(time.Until(until) + time.Second)
	return time.Now()
}

// b34JSRound is Math.round.
func b34JSRound(x float64) int64 { return int64(math.Floor(x + 0.5)) }

// b34DigestAge checks the open session's age in a digest (its "started N
// min ago" and Terminal's minutes, both now - startedAt) against what the
// seed allows at the time of the request, and writes it as the recorded 20.
func b34DigestAge(t *testing.T, res *ctResp, label string, lo, hi int64) {
	t.Helper()
	body := res.Body
	for _, re := range []*regexp.Regexp{b34Started, b34Terminal} {
		m := re.FindSubmatch(body)
		if m == nil {
			t.Errorf("digest %q: no %s in %q", label, re, body)
			continue
		}
		n, err := strconv.ParseInt(string(m[1]), 10, 64)
		if err != nil || n < lo || n > hi {
			t.Errorf("digest %q: open session age %s, want %d..%d", label, m[1], lo, hi)
		}
		body = re.ReplaceAllFunc(body, func(b []byte) []byte {
			return []byte(strings.Replace(string(b), string(m[1]), "20", 1))
		})
	}
	if len(body) != len(res.Body) && res.Header.Get("Content-Length") != "" {
		res.Header.Set("Content-Length", strconv.Itoa(len(body)))
	}
	res.Body = body
}
