package herdr

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
)

// Peak-memory measurements of reads over a long agent session, run only
// with ALMA_PERF_MEM_MB set (the synthetic transcript's size in MB):
//
//	ALMA_PERF_MEM_MB=512 go test -run 'PeakMem' -v ./internal/herdr/
//
// The transcript mixes what a long Claude Code session holds: replies,
// Bash calls and their output (a few large), and the lines the chat
// skips (attachments, request blobs).

// synthClaude writes about size bytes of Claude Code session lines to
// path, with a finished `astra-app send file` for each of sends spread through
// it, and returns the number of lines.
func synthClaude(t testing.TB, path string, size int64, sends []string) int {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	line := func(v any) int {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(b)
		w.WriteByte('\n')
		return len(b) + 1
	}
	text := strings.Repeat("The change keeps the reply as it was and reads less. ", 20)
	out := strings.Repeat("ok  \tgithub.com/x/y/internal/pkg\t0.412s\n", 100)
	big := strings.Repeat("0123456789abcdef", 300<<10/16)
	blob := strings.Repeat("Zm9vYmFy", 12<<10/8)
	var n int64
	lines := 0
	sendEvery := int64(0)
	if len(sends) > 0 {
		sendEvery = size / int64(len(sends)+1)
	}
	nextSend := sendEvery
	for i := 0; n < size; i++ {
		id := "toolu_" + strconv.Itoa(i)
		ts := "2026-12-21T01:00:00.000Z"
		cmd := "go test ./internal/pkg/"
		if len(sends) > 0 && sendEvery > 0 && n >= nextSend {
			cmd = `cd /w && astra-app send file "` + sends[0] + `"`
			sends = sends[1:]
			nextSend += sendEvery
		}
		n += int64(line(map[string]any{"type": "assistant", "uuid": "a-" + id, "timestamp": ts,
			"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}}))
		n += int64(line(map[string]any{"type": "assistant", "uuid": "c-" + id, "timestamp": ts,
			"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": id, "name": "Bash", "input": map[string]any{"command": cmd}}}}}))
		res := out
		if i%40 == 39 {
			res = big
		}
		n += int64(line(map[string]any{"type": "user", "uuid": "r-" + id, "timestamp": ts,
			"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": res, "is_error": false}}}}))
		n += int64(line(map[string]any{"type": "attachment", "uuid": "t-" + id, "timestamp": ts, "attachment": map[string]any{"type": "hook", "blob": blob}}))
		lines += 4
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	return lines
}

// memPeak runs fn and reports the most heap its objects took at once
// (sampled every 200 µs, over what was live before) and what it allocated.
func memPeak(fn func()) (peak, alloc uint64) {
	runtime.GC()
	runtime.GC()
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/gc/heap/allocs:bytes"}}
	metrics.Read(s)
	base, alloc0 := s[0].Value.Uint64(), s[1].Value.Uint64()
	var top atomic.Uint64
	top.Store(base)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ss := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		tk := time.NewTicker(200 * time.Microsecond)
		defer tk.Stop()
		for {
			metrics.Read(ss)
			if v := ss[0].Value.Uint64(); v > top.Load() {
				top.Store(v)
			}
			select {
			case <-stop:
				return
			case <-tk.C:
			}
		}
	}()
	fn()
	close(stop)
	<-done
	metrics.Read(s)
	if v := s[0].Value.Uint64(); v > top.Load() {
		top.Store(v)
	}
	return top.Load() - base, s[1].Value.Uint64() - alloc0
}

func perfMemMB(t *testing.T) int64 {
	mbs := os.Getenv("ALMA_PERF_MEM_MB")
	if mbs == "" {
		t.Skip("ALMA_PERF_MEM_MB not set")
	}
	n, err := strconv.ParseInt(mbs, 10, 64)
	if err != nil || n <= 0 {
		t.Fatalf("ALMA_PERF_MEM_MB=%q", mbs)
	}
	return n
}

// The phone's card for a file an agent sent asks GET /api/herdr/sent,
// which reads the pane's whole session the first time.
func TestSentPeakMem(t *testing.T) {
	size := perfMemMB(t) << 20
	reg, root, transcript := sentSetup(t)
	report := root + "/out/report.pdf"
	write(t, report, "%PDF-1.7 report")
	lines := synthClaude(t, transcript, size, []string{root + "/out/a.pdf", report, root + "/out/b.pdf"})
	st, _ := os.Stat(transcript)
	old := debug.SetGCPercent(100)
	defer debug.SetGCPercent(old)
	peak, alloc := memPeak(func() { want(t, reg, "GET", sentURL("p1", report), "", "", 200) })
	t.Logf("sent first read: transcript %d MB (%d lines): peak heap %d MB, allocated %d MB", st.Size()>>20, lines, peak>>20, alloc>>20)
	appendTo(t, transcript, bashCall(t, "x1", "astra-app send file "+report)+bashResult(t, "x1", false))
	peak, alloc = memPeak(func() { want(t, reg, "GET", sentURL("p1", report), "", "", 200) })
	t.Logf("sent next read: peak heap %d KB, allocated %d KB", peak>>10, alloc>>10)
}

// synthScreens writes about size bytes of a Claude Code session that is
// mostly screenshots: a short reply, a screenshot call and its result (a
// PNG of about 1 MB, one of a few) per turn, so a page of items spans
// hundreds of MB. It returns the number of lines.
func synthScreens(t testing.TB, path string, size int64) int {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	line := func(v any) int {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(b)
		w.WriteByte('\n')
		return len(b) + 1
	}
	var pngs []string
	for k := range 6 {
		pngs = append(pngs, strings.Repeat("iVBORw0KGgo"+strconv.Itoa(k)+"AAAANSUhEUgAA", 1<<20/24))
	}
	var n int64
	lines := 0
	for i := 0; n < size; i++ {
		id := "toolu_" + strconv.Itoa(i)
		ts := "2026-12-21T01:00:00.000Z"
		n += int64(line(map[string]any{"type": "assistant", "uuid": "a-" + id, "timestamp": ts,
			"message": map[string]any{"role": "assistant", "content": []any{
				map[string]any{"type": "text", "text": "Taking a look at the screen."},
				map[string]any{"type": "tool_use", "id": id, "name": "mcp__computer-use__screenshot", "input": map[string]any{}}}}}))
		n += int64(line(map[string]any{"type": "user", "uuid": "r-" + id, "timestamp": ts,
			"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": []any{
				map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": pngs[i%len(pngs)]}}}}}}}))
		lines += 2
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	return lines
}

// synthAgy writes about size bytes of an Antigravity session: a message
// every tenth turn, a reply with a call, and the call's result (a few
// large).
func synthAgy(t testing.TB, path string, size int64) int {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	w := bufio.NewWriterSize(f, 1<<20)
	// agy writes step_index first.
	line := func(v map[string]any) int {
		si := v["step_index"].(int)
		delete(v, "step_index")
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		k, _ := w.WriteString(`{"step_index":` + strconv.Itoa(si) + ",")
		w.Write(b[1:])
		w.WriteByte('\n')
		return k + len(b)
	}
	text := strings.Repeat("The change keeps the reply as it was and reads less. ", 20)
	out := strings.Repeat("ok  \tgithub.com/x/y/internal/pkg\t0.412s\n", 100)
	big := strings.Repeat("0123456789abcdef", 300<<10/16)
	var n int64
	lines := 0
	step := 0
	for i := 0; n < size; i++ {
		ts := "2026-12-21T01:00:00Z"
		if i%10 == 0 {
			n += int64(line(map[string]any{"step_index": step, "source": "USER_EXPLICIT", "type": "USER_INPUT", "status": "DONE",
				"created_at": ts, "content": "<USER_REQUEST>\nrun the tests " + strconv.Itoa(i) + "\n</USER_REQUEST>"}))
			step++
			lines++
		}
		n += int64(line(map[string]any{"step_index": step, "source": "MODEL", "type": "PLANNER_RESPONSE", "status": "DONE",
			"created_at": ts, "thinking": "checking", "content": text,
			"tool_calls": []any{map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": "go test ./internal/pkg/"}}}}))
		step++
		res := out
		if i%40 == 39 {
			res = big
		}
		n += int64(line(map[string]any{"step_index": step, "source": "MODEL", "type": "GENERIC", "status": "DONE",
			"created_at": ts, "content": res}))
		step++
		lines += 2
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	return lines
}

// The reads that ask ReadBefore for many items: a branch from a message
// not among the rewind points and agy's rewind and turn index (all of
// it), and the agents-list search (300 items) over a session of
// screenshots. ReadBefore grows its window ×4 up to 512 MB. The page's
// hash shows the answer is the same before and after.
func TestReadBeforePeakMem(t *testing.T) {
	size := perfMemMB(t) << 20
	dir := t.TempDir()
	old := debug.SetGCPercent(100)
	defer debug.SetGCPercent(old)
	run := func(name string, tr *herdrtranscript.Transcript, want int) {
		var page *herdrtranscript.Page
		var err error
		c0 := cpuTime()
		peak, alloc := memPeak(func() { page, err = tr.ReadBefore(-1, want) })
		cpu := cpuTime() - c0
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(page.JS())
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		t.Logf("%s: peak heap %d MB, allocated %d MB, cpu %d ms; %d items, start %d end %d, sha %x",
			name, peak>>20, alloc>>20, cpu.Milliseconds(), len(page.Items), page.Start, page.End, sum[:8])
	}
	claude := filepath.Join(dir, "claude.jsonl")
	lines := synthClaude(t, claude, size, nil)
	t.Logf("claude session: %d MB, %d lines", size>>20, lines)
	run("claude all (branch)", &herdrtranscript.Transcript{Path: claude}, math.MaxInt32)
	run("claude 60 (chat page)", &herdrtranscript.Transcript{Path: claude}, 60)
	os.Remove(claude)

	screens := filepath.Join(dir, "screens.jsonl")
	lines = synthScreens(t, screens, size)
	t.Logf("screenshot session: %d MB, %d lines", size>>20, lines)
	images := herdrtranscript.NewImageStore(filepath.Join(dir, "images"))
	run("screens 300 (search)", &herdrtranscript.Transcript{Path: screens, Images: images}, 300)
	os.Remove(screens)

	agy := filepath.Join(dir, "agy.jsonl")
	lines = synthAgy(t, agy, size)
	t.Logf("agy session: %d MB, %d lines", size>>20, lines)
	run("agy all (rewind, turn index)", &herdrtranscript.Transcript{Path: agy, Format: herdrtranscript.Agy}, math.MaxInt)
	os.Remove(agy)
}
