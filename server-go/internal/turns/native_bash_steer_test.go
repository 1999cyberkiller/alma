//go:build !windows

package turns

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
)

// TestNativeBashPromotedBySteer verifies that a long foreground Bash command
// — even one given an explicit timeout (like `astra-app lead wait` with 600s) —
// promotes to a background shell immediately when a steering message arrives,
// without killing the command.
func TestNativeBashPromotedBySteer(t *testing.T) {
	tr, _, _ := newBashTestTurn(t)
	oldPoll := bashSteerPoll
	bashSteerPoll = 15 * time.Millisecond
	defer func() { bashSteerPoll = oldPoll }()

	var steered atomic.Bool
	tr.r.SteerQueue = func(threadID string) []string {
		if threadID == "thread1" && steered.Load() {
			return []string{"user-steer-bash-1"}
		}
		return nil
	}

	go func() {
		time.Sleep(60 * time.Millisecond)
		steered.Store(true)
	}()

	start := time.Now()
	v, err := runNative(t, tr, "Bash", bashIn("command", "echo before; sleep 1.5; echo after", "timeout_ms", float64(60000)))
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 1200*time.Millisecond {
		t.Fatalf("Bash did not promote promptly on steer (took %v)", elapsed)
	}
	o := v.(*jsjson.Object)
	if bg, _ := o.Get("background"); bg != true {
		t.Fatalf("expected background=true, got %s", jsjson.MarshalString(o))
	}
	if !strings.Contains(o.GetString("notice"), "moved to the background to let you read and respond to the user now") {
		t.Fatalf("unexpected notice: %s", o.GetString("notice"))
	}
	id := o.GetString("bash_id")
	if id == "" {
		t.Fatal("missing bash_id")
	}
	// Process stays alive in the background and can be killed cleanly.
	defer func() { _, _ = runNative(t, tr, "KillShell", bashIn("shell_id", id)) }()

	// Blocking BashOutput also cuts its wait short when a steer is pending.
	oldTaskPoll := taskSteerPoll
	taskSteerPoll = 15 * time.Millisecond
	defer func() { taskSteerPoll = oldTaskPoll }()

	outStart := time.Now()
	outV, err := runNative(t, tr, "BashOutput", bashIn("bash_id", id, "timeout", float64(10000)))
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(outStart); elapsed > 1000*time.Millisecond {
		t.Fatalf("BashOutput did not return early on steer (took %v)", elapsed)
	}
	out := outV.(*jsjson.Object)
	if run, _ := out.Get("running"); run != true {
		t.Fatalf("expected running=true, got %s", jsjson.MarshalString(out))
	}
	if st, _ := out.Get("steered"); st != true || !strings.Contains(out.GetString("notice"), "wait ended early") {
		t.Fatalf("expected steered=true with notice, got %s", jsjson.MarshalString(out))
	}
}
