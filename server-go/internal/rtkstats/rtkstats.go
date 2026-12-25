// Package rtkstats is the Go port of GET /api/rtk/stats
// (electron/rtk-stats.ts): RTK's savings analytics, read from the tracking
// database Alma's rtk runs write (tools/rtkBridge.ts getRtkDbPath). The
// database belongs to the rtk binary; both servers only read it.
//
// Go answers a missing database, one without a commands table, and a
// successful read. Anything that fails while opening or querying defers, so
// Node's own error path (it answers the empty stats) stays Node's: the
// drivers could fail differently.
package rtkstats

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/store"
)

// Group is the route group's kill-switch name.
const Group = "rtk"

// Register adds the route.
func Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/rtk/stats", Group, false, get)
}

// dbPath is getRtkDbPath: the platform data dir from os.homedir(), not
// ALMA_DATA_DIR.
func dbPath() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	var dir string
	switch runtime.GOOS {
	case "darwin":
		dir = filepath.Join(home, "Library", "Application Support", "astra-app")
	case "windows":
		a := os.Getenv("APPDATA")
		if a == "" {
			a = filepath.Join(home, "AppData", "Roaming")
		}
		dir = filepath.Join(a, "astra-app")
	default:
		x := os.Getenv("XDG_DATA_HOME")
		if x == "" {
			x = filepath.Join(home, ".local", "share")
		}
		dir = filepath.Join(x, "astra-app")
	}
	return filepath.Join(dir, "rtk-tracking.db"), true
}

func empty() *jsonx.Object {
	s := jsonx.NewObject()
	for _, k := range []string{"totalCommands", "totalInputTokens", "totalOutputTokens", "totalSavedTokens", "avgSavingsPct", "totalTimeMs", "avgTimeMs"} {
		s.Set(k, 0.0)
	}
	return obj("available", false, "summary", s, "daily", []any{}, "byCommand", []any{}, "recent", []any{})
}

func obj(kv ...any) *jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i < len(kv); i += 2 {
		o.Set(kv[i].(string), kv[i+1])
	}
	return o
}

func get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	p, ok := dbPath()
	if !ok {
		return httpx.ErrDefer
	}
	if _, err := os.Stat(p); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			httpx.JSON(w, r, 200, empty()) // existsSync false
			return nil
		}
		return httpx.ErrDefer
	}
	out, err := read(r.Context(), p)
	if err != nil {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

var errDefer = errors.New("rtkstats: not reproduced")

// read opens the database read-only, as better-sqlite3's {readonly: true}.
func read(ctx context.Context, p string) (*jsonx.Object, error) {
	db, err := store.OpenReadOnly(p)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	var name any
	err = db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name='commands'`).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return empty(), nil
	}
	if err != nil {
		return nil, err
	}
	// !!row: a NULL name cannot match name='commands'.

	sum, err := rows(ctx, db, `SELECT
                    COUNT(*) as total_commands,
                    COALESCE(SUM(input_tokens), 0) as total_input,
                    COALESCE(SUM(output_tokens), 0) as total_output,
                    COALESCE(SUM(saved_tokens), 0) as total_saved,
                    COALESCE(SUM(exec_time_ms), 0) as total_time
                FROM commands`)
	if err != nil || len(sum) != 1 {
		return nil, errDefer
	}
	sr := sum[0]
	total, input, saved, ttime := sr[0], sr[1], sr[3], sr[4]
	summary := obj(
		"totalCommands", total,
		"totalInputTokens", input,
		"totalOutputTokens", sr[2],
		"totalSavedTokens", saved,
		"avgSavingsPct", 0.0,
		"totalTimeMs", ttime,
		"avgTimeMs", 0.0,
	)
	if num(input) > 0 {
		summary.Set("avgSavingsPct", num(saved)/num(input)*100)
	}
	if num(total) > 0 {
		summary.Set("avgTimeMs", jsRound(num(ttime)/num(total)))
	}

	dailyRows, err := rows(ctx, db, `SELECT
                    DATE(timestamp) as date,
                    COUNT(*) as commands,
                    SUM(input_tokens) as input_tokens,
                    SUM(output_tokens) as output_tokens,
                    SUM(saved_tokens) as saved_tokens,
                    SUM(exec_time_ms) as total_time
                FROM commands
                WHERE timestamp >= DATE('now', '-30 days')
                GROUP BY DATE(timestamp)
                ORDER BY date ASC`)
	if err != nil {
		return nil, err
	}
	daily := make([]any, 0, len(dailyRows))
	for _, d := range dailyRows {
		pct := 0.0
		if num(d[2]) > 0 {
			pct = num(d[4]) / num(d[2]) * 100
		}
		daily = append(daily, obj("date", d[0], "commands", d[1], "inputTokens", d[2], "outputTokens", d[3],
			"savedTokens", d[4], "savingsPct", pct, "totalTimeMs", d[5]))
	}

	cmdRows, err := rows(ctx, db, `SELECT
                    original_cmd as cmd,
                    COUNT(*) as cnt,
                    SUM(saved_tokens) as saved,
                    AVG(savings_pct) as avg_pct,
                    AVG(exec_time_ms) as avg_time
                FROM commands
                GROUP BY SUBSTR(original_cmd, 1, INSTR(original_cmd || ' ', ' ') - 1)
                ORDER BY saved DESC
                LIMIT 10`)
	if err != nil {
		return nil, err
	}
	byCommand := make([]any, 0, len(cmdRows))
	for _, c := range cmdRows {
		cmd, ok := c[0].(string)
		if !ok {
			// r.cmd.split throws; the route answers the empty stats.
			return empty(), nil
		}
		first, _, _ := strings.Cut(cmd, " ")
		byCommand = append(byCommand, obj("command", first, "count", c[1], "savedTokens", c[2],
			"avgSavingsPct", c[3], "avgTimeMs", jsRound(num(c[4]))))
	}

	recentRows, err := rows(ctx, db, `SELECT
                    timestamp, original_cmd, rtk_cmd,
                    input_tokens, output_tokens, saved_tokens,
                    savings_pct, exec_time_ms
                FROM commands
                ORDER BY timestamp DESC
                LIMIT 20`)
	if err != nil {
		return nil, err
	}
	recent := make([]any, 0, len(recentRows))
	for _, c := range recentRows {
		recent = append(recent, obj("timestamp", c[0], "originalCmd", c[1], "rtkCmd", c[2], "inputTokens", c[3],
			"outputTokens", c[4], "savedTokens", c[5], "savingsPct", c[6], "execTimeMs", c[7]))
	}

	return obj("available", true, "summary", summary, "daily", daily, "byCommand", byCommand, "recent", recent), nil
}

// rows reads every row as JS values better-sqlite3 would give: numbers,
// strings and null. BLOBs (Buffers), unsafe integers and driver-converted
// times are not reproduced.
func rows(ctx context.Context, db *sql.DB, q string) ([][]any, error) {
	rs, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	cols, err := rs.Columns()
	if err != nil {
		return nil, err
	}
	var out [][]any
	for rs.Next() {
		raw := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rs.Scan(ptrs...); err != nil {
			return nil, err
		}
		for i, v := range raw {
			switch x := v.(type) {
			case nil, string, float64:
			case int64:
				if x > 1<<53 || x < -(1<<53) {
					return nil, errDefer
				}
				raw[i] = float64(x)
			default:
				return nil, errDefer
			}
		}
		out = append(out, raw)
	}
	return out, rs.Err()
}

// num is a SUM/AVG/COUNT value in arithmetic: null is 0.
func num(v any) float64 {
	f, _ := v.(float64)
	return f
}

// jsRound is Math.round: nearest, ties toward +Infinity.
func jsRound(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return x
	}
	f := math.Floor(x)
	if x-f >= 0.5 {
		f++
	}
	return f
}
