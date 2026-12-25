package threadshttp

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/store"
)

// The read paths on a copy of a real database: ALMA_BENCH_DB names it (a
// chat_threads.db snapshot; the benchmarks are skipped without one). The
// threads read are picked from the data: the one with the longest active
// path and the one with the most message bytes. ALMA_BENCH_Q is the search
// word (default "error").
//
//	ALMA_BENCH_DB=/path/chat_threads.db go test -run '^$' -bench BenchmarkRealDB ./internal/threadshttp/
func realDB(b *testing.B) (*router.Registry, *sql.DB) {
	b.Helper()
	path := os.Getenv("ALMA_BENCH_DB")
	if path == "" {
		b.Skip("ALMA_BENCH_DB not set")
	}
	db, err := store.Open(path)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })
	reg := router.New("")
	Register(reg, &Service{DB: func() *sql.DB { return db }, PublicPort: 24001, ThreadSync: func(context.Context, string, any) error { return nil }})
	return reg, db
}

func realPick(b *testing.B, db *sql.DB, q string) string {
	b.Helper()
	var id string
	if err := db.QueryRow(q).Scan(&id); err != nil {
		b.Fatal(err)
	}
	return id
}

// longestPath is the thread whose stored activePath is longest.
const longestPath = `SELECT id FROM chat_threads WHERE json_valid(metadata) AND json_type(metadata, '$.activePath') = 'array' ORDER BY json_array_length(metadata, '$.activePath') DESC LIMIT 1`

// heaviest is the thread whose active-path rows hold the most bytes.
const heaviest = `SELECT t.id FROM chat_threads t, json_each(t.metadata, '$.activePath') p JOIN chat_messages m ON m.id = p.value
	WHERE json_valid(t.metadata) GROUP BY t.id ORDER BY sum(length(m.message)) DESC LIMIT 1`

func realGet(b *testing.B, reg *router.Registry, target string) {
	b.Helper()
	req := httptest.NewRequest("GET", target, nil)
	rt := reg.Lookup(req)
	if rt == nil {
		b.Fatalf("no route %s", target)
	}
	// Warm once (a first read may refresh the chronology and write).
	w := httptest.NewRecorder()
	if err := rt.Handler(w, httptest.NewRequest("GET", target, nil), nil, false); err != nil {
		b.Skipf("%s: %v", target, err)
	}
	size := w.Body.Len()
	var took []time.Duration
	b.ReportAllocs()
	b.ResetTimer()
	cpu0 := processCPU()
	for b.Loop() {
		start := time.Now()
		w := httptest.NewRecorder()
		if err := rt.Handler(w, httptest.NewRequest("GET", target, nil), nil, false); err != nil {
			if err == httpx.ErrDefer {
				b.Fatalf("%s deferred to Node", target)
			}
			b.Fatal(err)
		}
		if w.Code != 200 {
			b.Fatalf("%s: %d", target, w.Code)
		}
		took = append(took, time.Since(start))
	}
	b.ReportMetric(float64(processCPU()-cpu0)/float64(len(took)), "cpu-ns/op")
	b.ReportMetric(float64(size), "resp-bytes")
	slices.Sort(took)
	b.ReportMetric(float64(took[len(took)/2]), "p50-ns")
	b.ReportMetric(float64(took[min(len(took)-1, len(took)*95/100)]), "p95-ns")
}

func BenchmarkRealDBList(b *testing.B) {
	reg, _ := realDB(b)
	realGet(b, reg, "/api/threads?fields=list")
}

func BenchmarkRealDBListFull(b *testing.B) {
	reg, _ := realDB(b)
	realGet(b, reg, "/api/threads")
}

func BenchmarkRealDBThreadLongTail(b *testing.B) {
	reg, db := realDB(b)
	realGet(b, reg, "/api/threads/"+realPick(b, db, longestPath)+"?tail=300")
}

func BenchmarkRealDBThreadLongFull(b *testing.B) {
	reg, db := realDB(b)
	realGet(b, reg, "/api/threads/"+realPick(b, db, longestPath))
}

func BenchmarkRealDBThreadHeavyTail(b *testing.B) {
	reg, db := realDB(b)
	realGet(b, reg, "/api/threads/"+realPick(b, db, heaviest)+"?tail=300")
}

func BenchmarkRealDBTurns(b *testing.B) {
	reg, db := realDB(b)
	realGet(b, reg, "/api/threads/"+realPick(b, db, longestPath)+"/turns")
}

func realQ() string {
	if q := os.Getenv("ALMA_BENCH_Q"); q != "" {
		return q
	}
	return "error"
}

func BenchmarkRealDBSearchMessages(b *testing.B) {
	reg, _ := realDB(b)
	realGet(b, reg, "/api/search/messages?q="+url.QueryEscape(realQ()))
}

func BenchmarkRealDBSearchThreads(b *testing.B) {
	reg, _ := realDB(b)
	realGet(b, reg, "/api/search/threads?q="+url.QueryEscape(realQ()))
}

// TestRealDBDump writes each benchmarked response under ALMA_BENCH_DUMP,
// so two builds' answers can be compared byte for byte.
func TestRealDBDump(t *testing.T) {
	dir := os.Getenv("ALMA_BENCH_DUMP")
	if dir == "" || os.Getenv("ALMA_BENCH_DB") == "" {
		t.Skip("ALMA_BENCH_DUMP / ALMA_BENCH_DB not set")
	}
	db, err := store.Open(os.Getenv("ALMA_BENCH_DB"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reg := router.New("")
	Register(reg, &Service{DB: func() *sql.DB { return db }, PublicPort: 24001, ThreadSync: func(context.Context, string, any) error { return nil }})
	pick := func(q string) string {
		var id string
		if err := db.QueryRow(q).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	long, heavy := pick(longestPath), pick(heaviest)
	targets := map[string]string{
		"list":          "/api/threads?fields=list",
		"listfull":      "/api/threads",
		"longtail":      "/api/threads/" + long + "?tail=300",
		"longfull":      "/api/threads/" + long,
		"heavytail":     "/api/threads/" + heavy + "?tail=300",
		"turns":         "/api/threads/" + long + "/turns",
		"searchmsg":     "/api/search/messages?q=" + url.QueryEscape(realQ()),
		"searchthreads": "/api/search/threads?q=" + url.QueryEscape(realQ()),
	}
	for name, target := range targets {
		for i := 0; i < 2; i++ { // the second read is the one benchmarked
			req := httptest.NewRequest("GET", target, nil)
			w := httptest.NewRecorder()
			if err := reg.Lookup(req).Handler(w, req, nil, false); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if i == 1 {
				if err := os.WriteFile(dir+"/"+name+".json", w.Body.Bytes(), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
