package herdr

// The runtime's sleep sweep and agent exits (index.ts: sweepSleep every
// minute, noteAgentExits every five seconds, and the waitsOnAnswer and
// goesOn they ask before an agent is quit): the SleepSweep over the
// runtime's hub, sleep list, follows and panes in use.

import (
	"path/filepath"
	"runtime"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// newSleepSweep is the service's sweep: agents-seen.json for its own
// herdr only (a session's server has none), spawned-chats.json always.
func (r *Runtime) newSleepSweep() *SleepSweep {
	exitsFile := ""
	if r.o.Session == "" {
		exitsFile = filepath.Join(r.o.DataDir, "agents-seen.json")
	}
	w := &SleepSweep{
		Calls:       r.Calls,
		Exits:       NewAgentExits(exitsFile),
		SpawnedFile: filepath.Join(r.o.DataDir, "spawned-chats.json"),
		Prefs: func() SleepPrefs {
			st := r.Archive.Settings()
			return SleepPrefs{SleepEnabled: st.SleepEnabled, SleepMinutes: st.SleepMinutes, ReapEnabled: st.ReapEnabled, ReapMinutes: st.ReapMinutes}
		},
		Online:     r.Hub.Online,
		MaySweep:   r.maySweep,
		Follow:     r.followState,
		LastActive: r.paneLastActive,
		Viewed:     r.Use.Viewed,
		Closing:    r.Use.Closing,
		Restarting: r.Restarting,
		AtTerminal: func(id string) bool { return r.Use.AtTerminal(id, r.o.Now()) },
		TypedInto:  func(id string) bool { return r.Use.TypedInto(id, r.o.Now()) },
		// Quitting the agent would cancel the question it asked, or end its
		// loop or stall its goal.
		WaitsOnAnswer: r.PaneWaitsOnAnswer,
		GoesOn:        r.GoesOn,
		Rest:          r.restPane,
		Archive: func(id string) error {
			_, err := r.archivePane(id, "auto")
			return err
		},
		Ptys:         PtyUsage,
		AsleepMax:    asleepMax(runtime.GOOS),
		AfterRestart: true,
	}
	if r.CoreSource != nil {
		w.Lost, w.Reopen = r.CoreSource.LostTerminals, r.CoreSource.ReopenTerminal
	}
	return w
}

// startSleep is the two intervals (ALMA_HERDR_SLEEP=0 turns them off);
// none for a session's server.
func (r *Runtime) startSleep() []func() {
	if r.o.Session != "" || r.o.Getenv("ALMA_HERDR_SLEEP") == "0" {
		return nil
	}
	return []func(){
		r.o.Every(60_000, func() { go r.Sweeper.Sweep() }),
		r.o.Every(5_000, func() { go r.Sweeper.NoteExits() }),
	}
}

// followState is watches.get(pane) as the sweep reads it: when the follow
// began and last moved (nil: not followed).
func (r *Runtime) followState(paneID string) *FollowState {
	w := r.Watches.Get(paneID)
	if w == nil {
		return nil
	}
	f := &FollowState{StartedAt: numOf(w, "startedAt")}
	if !nullish(w, "activeAt") {
		at := jsonx.ToNumber(w.Val("activeAt"))
		f.ActiveAt = &at
	}
	return f
}

// PaneWaitsOnAnswer is waitsOnAnswer: whether the pane's chat ends on a
// question to the person still unanswered (its last 60 items).
func (r *Runtime) PaneWaitsOnAnswer(paneID string) bool {
	r.Transcripts.Prepare(paneID)
	t := r.Transcripts.For(paneID).Reader(r.Images)
	if t == nil {
		return false
	}
	page, err := t.ReadBefore(-1, 60)
	if err != nil {
		return false
	}
	items := make([]any, len(page.Items))
	for i, it := range page.Items {
		items[i] = it.JS()
	}
	return WaitsOnAnswer(items)
}

// restPane rests a sleeping chat's idle shell (corerest.go): herdr-core
// panes on this computer only, the script kept in the shared folder.
func (r *Runtime) restPane(paneID string) (bool, error) {
	if r.CoreSource == nil || !isCoreID(paneID) || r.sharedDir == "" {
		return false, nil
	}
	script, err := EnsureRestScript(r.sharedDir)
	if err != nil {
		return false, err
	}
	return r.CoreSource.Rest(fromCoreID(paneID), script)
}

// wakeShell runs a resting pane's shell again before a wake starts its agent.
func (r *Runtime) wakeShell(paneID string) error {
	if r.CoreSource == nil || !isCoreID(paneID) {
		return nil
	}
	_, err := r.CoreSource.WakeShell(fromCoreID(paneID))
	return err
}

// sleepNoticeText is the line a sleeping chat's shell shows: typed as a
// command that does nothing (`true` with a quoted word, the same in sh,
// bash, zsh and fish), led by a space so a shell that ignores such lines
// keeps it out of its history.
const sleepNoticeText = " true '[Alma] Asleep: this chat sat idle, so Alma quit its agent to free memory. The next message (astra-app herdr send, run or keys) starts it again in the same session. Settings: astra-app herdr sleep'"

// sleepNotice types sleepNoticeText into a chat whose agent was just put
// to sleep: without it the pane fell back to a bare shell, and an agent
// watching it took the sleep for a crash and resumed the session by hand
// (Discord: ylorn). CallDirect: typing through Call would wake it again.
// Not on Windows, whose shells have no `true`.
func (r *Runtime) sleepNotice(paneID string) {
	if runtime.GOOS == "windows" {
		return
	}
	if _, err := r.Router.CallDirect("pane.send_text", obj("pane_id", paneID, "text", sleepNoticeText), 3*time.Second); err != nil {
		return
	}
	time.Sleep(150 * time.Millisecond)
	_, _ = r.Router.CallDirect("pane.send_keys", obj("pane_id", paneID, "keys", []any{"enter"}), 3*time.Second)
}
