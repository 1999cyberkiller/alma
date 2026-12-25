//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCtPTCStats(t *testing.T) {
	c := newClient(t)
	// route: GET /api/ptc/stats
	r := c.get("/api/ptc/stats").Want(200).Obj()
	assertShape(t, "ptc stats", r, obj{
		"available": "bool", "totalRuns": "number", "totalToolCalls": "number", "totalResultTokens": "number",
		"totalStdoutTokens": "number", "totalSavedTokens": "number",
		"daily": arr{obj{"date": "string", "runs": "number", "toolCalls": "number", "savedTokens": "number"}},
	})
	if r["available"] != true {
		t.Fatalf("ptc stats unavailable: %v", r)
	}
}

// TestCtPTCStatsSeeded reads the ptc-stats.json scripts/contract.sh seeds
// before boot: the file's keys spread over the defaults (an extra key
// kept, after updatedAt) and the daily table sorted newest first.
func TestCtPTCStatsSeeded(t *testing.T) {
	data := os.Getenv("ALMA_CT_DATA")
	if data == "" {
		t.Skip("ALMA_CT_DATA is not set; run server-go/scripts/contract.sh")
	}
	home := filepath.Dir(data)
	p := filepath.Join(home, ".local", "share", "astra-app", "ptc-stats.json")
	if runtime.GOOS == "darwin" {
		p = filepath.Join(home, "Library", "Application Support", "astra-app", "ptc-stats.json")
	}
	if _, err := os.Stat(p); err != nil {
		t.Skipf("no seeded %s", p)
	}
	c := newClient(t)
	want := `{"available":true,"totalRuns":3,"totalToolCalls":7,"totalResultTokens":900,"totalStdoutTokens":100,"totalSavedTokens":800,` +
		`"daily":[{"date":"2026-01-03","runs":2,"toolCalls":5,"savedTokens":500},{"date":"2026-01-02","runs":1,"toolCalls":2,"savedTokens":300}],` +
		`"updatedAt":"2026-01-03T00:00:00.000Z","legacy":true}`
	if got := string(c.get("/api/ptc/stats").Want(200).Body); got != want {
		t.Fatalf("ptc stats\n got %s\nwant %s", got, want)
	}
}
