//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/store"
)

// TestCtRTKStatsSeeded writes an rtk tracking database into the server's
// sandbox HOME and checks the whole response byte for byte: the summary
// arithmetic, the 30-day window, the per-command grouping and the order.
func TestCtRTKStatsSeeded(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the seeded path is the macOS one")
	}
	c := newClient(t)
	home := ctSandboxHome(t, c)
	dir := filepath.Join(home, "Library", "Application Support", "astra-app")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "rtk-tracking.db")
	t.Cleanup(func() { os.Remove(p) })
	db, err := store.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	d0 := now.Format("2006-01-02")
	d1 := now.AddDate(0, 0, -1).Format("2006-01-02")
	old := now.AddDate(0, 0, -40).Format("2006-01-02")
	_, err = db.Exec(`CREATE TABLE commands (
                id INTEGER PRIMARY KEY,
                timestamp TEXT NOT NULL,
                original_cmd TEXT NOT NULL,
                rtk_cmd TEXT NOT NULL,
                input_tokens INTEGER NOT NULL,
                output_tokens INTEGER NOT NULL,
                saved_tokens INTEGER NOT NULL,
                savings_pct REAL NOT NULL
            , exec_time_ms INTEGER DEFAULT 0, project_path TEXT DEFAULT '');
		INSERT INTO commands (timestamp, original_cmd, rtk_cmd, input_tokens, output_tokens, saved_tokens, savings_pct, exec_time_ms) VALUES
		('` + d1 + `T10:00:00.100000+00:00', 'git status -s', 'rtk git status -s', 100, 40, 60, 60.0, 12),
		('` + d1 + `T10:00:01.200000+00:00', 'git log', 'rtk git log', 200, 50, 150, 75.0, 7),
		('` + old + `T08:00:00.000000+00:00', 'ls -la', 'rtk ls -la', 10, 10, 0, 0.0, 3),
		('` + d0 + `T00:00:00.500000+00:00', 'cargo test', 'rtk cargo test', 1000, 100, 900, 90.0, 1001)`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}

	saved, input := 1110.0, 1310.0 // float64 ops as in JS, not exact constant folding

	// route: GET /api/rtk/stats
	got := string(c.get("/api/rtk/stats").Want(200).Body)
	want := `{"available":true,"summary":{"totalCommands":4,"totalInputTokens":1310,"totalOutputTokens":200,"totalSavedTokens":1110,` +
		`"avgSavingsPct":` + jsonx.FormatNumber(saved/input*100) + `,"totalTimeMs":1023,"avgTimeMs":256},` +
		`"daily":[{"date":"` + d1 + `","commands":2,"inputTokens":300,"outputTokens":90,"savedTokens":210,"savingsPct":70,"totalTimeMs":19},` +
		`{"date":"` + d0 + `","commands":1,"inputTokens":1000,"outputTokens":100,"savedTokens":900,"savingsPct":90,"totalTimeMs":1001}],` +
		`"byCommand":[{"command":"cargo","count":1,"savedTokens":900,"avgSavingsPct":90,"avgTimeMs":1001},` +
		`{"command":"git","count":2,"savedTokens":210,"avgSavingsPct":67.5,"avgTimeMs":10},` +
		`{"command":"ls","count":1,"savedTokens":0,"avgSavingsPct":0,"avgTimeMs":3}],` +
		`"recent":[` +
		`{"timestamp":"` + d0 + `T00:00:00.500000+00:00","originalCmd":"cargo test","rtkCmd":"rtk cargo test","inputTokens":1000,"outputTokens":100,"savedTokens":900,"savingsPct":90,"execTimeMs":1001},` +
		`{"timestamp":"` + d1 + `T10:00:01.200000+00:00","originalCmd":"git log","rtkCmd":"rtk git log","inputTokens":200,"outputTokens":50,"savedTokens":150,"savingsPct":75,"execTimeMs":7},` +
		`{"timestamp":"` + d1 + `T10:00:00.100000+00:00","originalCmd":"git status -s","rtkCmd":"rtk git status -s","inputTokens":100,"outputTokens":40,"savedTokens":60,"savingsPct":60,"execTimeMs":12},` +
		`{"timestamp":"` + old + `T08:00:00.000000+00:00","originalCmd":"ls -la","rtkCmd":"rtk ls -la","inputTokens":10,"outputTokens":10,"savedTokens":0,"savingsPct":0,"execTimeMs":3}]}`
	if got != want {
		t.Fatalf("rtk stats\n got %s\nwant %s", got, want)
	}
}
