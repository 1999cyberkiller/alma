//go:build darwin || linux

package herdr

import (
	"bufio"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
)

// synthBusy writes a made-up Claude Code session of about size bytes,
// its lines as long as a busy Mac's are (medians 1–6 KB; about 40% of the
// bytes in lines over 200 KB, screenshots as base64): prompts, thinking,
// calls and their results (text twice, as Claude Code writes it), files
// sent with `astra-app send`, background jobs and their notices.
func synthBusy(tb testing.TB, file string, size int64, seed int64) (sent []string, prompts int) {
	tb.Helper()
	f, err := os.Create(file)
	if err != nil {
		tb.Fatal(err)
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	r := rand.New(rand.NewSource(seed))
	words := strings.Fields("the server reads each session file line by line and keeps what it learned so a later read starts where it stopped func return err nil if else range append string bytes offset panes status working idle")
	var prose strings.Builder
	for prose.Len() < 256<<10 {
		prose.WriteString(words[r.Intn(len(words))])
		prose.WriteString([]string{" ", " ", " ", "\\n", " \\\"x\\\" ", "\\t"}[r.Intn(6)])
	}
	text := func(n int) string {
		p := prose.String()
		i := r.Intn(len(p) - n - 2)
		s := p[i : i+n]
		for strings.HasPrefix(s, "\"") || strings.HasPrefix(s, "n") || strings.HasPrefix(s, "t") {
			s = s[1:]
		}
		return strings.TrimRight(s, "\\")
	}
	const b64 = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	img := make([]byte, 1<<20)
	for i := range img {
		img[i] = b64[r.Intn(64)]
	}
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var n int64
	line, call := 0, 0
	put := func(s string) {
		k, err := w.WriteString(s + "\n")
		if err != nil {
			tb.Fatal(err)
		}
		n += int64(k)
		line++
		at = at.Add(3 * time.Second)
	}
	stamp := func() string { return at.Format("2006-01-02T15:04:05.000Z") }
	meta := func(typ string) string {
		return fmt.Sprintf(`"parentUuid":"u%d","isSidechain":false,"userType":"external","cwd":"/work/repo","sessionId":"synthetic","version":"2.3.0","gitBranch":"main","type":"%s","uuid":"u%d","timestamp":"%s"`, line-1, typ, line, stamp())
	}
	use := func(id, name, input string) {
		put(fmt.Sprintf(`{%s,"message":{"model":"claude-opus-5-6","id":"m%d","type":"message","role":"assistant","content":[{"type":"tool_use","id":"%s","name":"%s","input":%s}],"usage":{"input_tokens":3,"cache_read_input_tokens":151234,"output_tokens":411}}}`, meta("assistant"), line, id, name, input))
	}
	result := func(id, body string) {
		put(fmt.Sprintf(`{%s,"message":{"role":"user","content":[{"tool_use_id":"%s","type":"tool_result","content":"%s","is_error":false}]},"toolUseResult":{"stdout":"%s","stderr":"","interrupted":false}}`, meta("user"), id, body, body))
	}
	for k := 0; n < size; k++ {
		if k%60 == 0 {
			put(fmt.Sprintf(`{%s,"message":{"role":"user","content":"prompt %d %s"}}`, meta("user"), k, text(200)))
			prompts++
		}
		put(fmt.Sprintf(`{%s,"message":{"model":"claude-opus-5-6","id":"m%d","type":"message","role":"assistant","content":[{"type":"thinking","thinking":"%s","signature":"%s"}]}}`, meta("assistant"), line, text(600), img[:800]))
		call++
		id := fmt.Sprintf("toolu_%08d", call)
		switch {
		case k%97 == 13:
			p := fmt.Sprintf("/work/out/shot-%d.png", k)
			sent = append(sent, p)
			use(id, "Bash", `{"command":"cd /work \u0026\u0026 astra-app send photo `+p+` 'done'","description":"Send"}`)
			result(id, "sent")
		case k%89 == 7:
			use(id, "Bash", fmt.Sprintf(`{"command":"go test ./... # %d","run_in_background":true}`, k))
			result(id, fmt.Sprintf("Command running in background with ID: job%d. Output is being written to: /nowhere/job%d.output", k, k))
			put(fmt.Sprintf(`{%s,"message":{"role":"user","content":"<task-notification>\n<task-id>job%d</task-id>\n<output-file>/nowhere/job%d.output</output-file>\n<status>completed</status>\n</task-notification>"}}`, meta("user"), k, k))
		case k%25 == 3:
			sz := 200<<10 + r.Intn(500<<10)
			use(id, "Read", `{"file_path":"/work/out/shot.png"}`)
			put(fmt.Sprintf(`{%s,"message":{"role":"user","content":[{"tool_use_id":"%s","type":"tool_result","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"%s"}}]}]},"toolUseResult":{"type":"image","file":{"base64":"%s","type":"image/png"}}}`, meta("user"), id, img[:sz/2], img[:sz/2]))
		case k%7 == 1:
			use(id, "Edit", fmt.Sprintf(`{"file_path":"/work/a.go","old_string":"%s","new_string":"%s"}`, text(700), text(900)))
			result(id, text(2500))
		default:
			use(id, "Bash", fmt.Sprintf(`{"command":"%s","description":"Look"}`, text(300)))
			result(id, text(500+r.Intn(5000)))
		}
		if k%4 == 0 {
			put(fmt.Sprintf(`{%s,"message":{"model":"claude-opus-5-6","id":"m%d","type":"message","role":"assistant","content":[{"type":"text","text":"%s"}]}}`, meta("assistant"), line, text(500)))
		}
	}
	if err := w.Flush(); err != nil {
		tb.Fatal(err)
	}
	return sent, prompts
}

// TestStartScanCost reports what each reader that goes through a whole
// session the first time after a start costs, a GB:
// HERDR_SCAN_DIR=<folder for the sessions> HERDR_SCAN_MB=1024.
func TestStartScanCost(t *testing.T) {
	dir := os.Getenv("HERDR_SCAN_DIR")
	if dir == "" {
		t.Skip("HERDR_SCAN_DIR not set")
	}
	mb, _ := strconv.Atoi(os.Getenv("HERDR_SCAN_MB"))
	if mb <= 0 {
		mb = 512
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, fmt.Sprintf("synth-%d.jsonl", mb))
	if _, err := os.Stat(file); err != nil {
		synthBusy(t, file+".part", int64(mb)<<20, 1)
		if err := os.Rename(file+".part", file); err != nil {
			t.Fatal(err)
		}
	}
	st, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	gb := float64(st.Size()) / (1 << 30)
	tr := &herdrtranscript.Transcript{Path: file, Format: herdrtranscript.Claude}
	now := func() float64 { return float64(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC).UnixMilli()) }
	only := os.Getenv("HERDR_SCAN_ONLY")
	for _, c := range []struct {
		name string
		run  func()
	}{
		{"ongoing", func() { herdrtranscript.NewOngoingScan(now).OfWhole(herdrtranscript.Claude, file, "") }},
		{"page", func() {
			if _, err := tr.ReadBefore(-1, 60); err != nil {
				t.Fatal(err)
			}
			herdrtranscript.JobIndexSettled(file)
		}},
		{"turns", func() {
			turns, err := (&TurnIndexes{}).ChatTurns(tr)
			t.Logf("turns: %d, err %v", len(turns), err)
		}},
		{"sent", func() {
			sent, err := (&Service{}).sentIn(tr)
			t.Logf("sent: %d, err %v", len(sent), err)
		}},
	} {
		if only != "" && only != c.name {
			continue
		}
		if p := os.Getenv("HERDR_SCAN_PROFILE"); p != "" {
			f, err := os.Create(p + "." + c.name)
			if err != nil {
				t.Fatal(err)
			}
			pprof.StartCPUProfile(f)
			defer f.Close()
		}
		var cpu, wall time.Duration
		peak, alloc := memPeak(func() {
			t0, c0 := time.Now(), cpuNow()
			c.run()
			cpu, wall = cpuNow()-c0, time.Since(t0)
		})
		pprof.StopCPUProfile()
		t.Logf("%-8s %6.0f cpu-ms/GB  %6.0f ms wall/GB  %7.0f MB allocated/GB  peak heap %4.0f MB", c.name, float64(cpu.Milliseconds())/gb, float64(wall.Milliseconds())/gb, float64(alloc)/(1<<20)/gb, float64(peak)/(1<<20))
	}
}
