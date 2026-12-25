package lead

import (
	"testing"
	"time"
)

// A herdr lead's thread on its own computer starts as its lead's child in
// Herdr Core (parent_pane), so the snapshot says whose it is and a Mac
// viewing this one nests it (bot@telestargate). Elsewhere, and under an
// Alma lead, there is no parent pane to give.
func TestSpawnGivesHerdrLeadAsParentPane(t *testing.T) {
	r := newRig(t)
	r.f.panes = append(r.f.panes, Pane{ID: "w1:p5", Agent: "claude", AgentStatus: "idle", Cwd: "/code/app"})
	must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"herdr:w1:p5","agent":"codex","title":"Fix","brief":"fix it"}`)))
	ss := r.f.starts()
	if got := ss[len(ss)-1].Val("parent_pane"); got != "w1:p5" {
		t.Fatalf("parent_pane = %v, want w1:p5", got)
	}
	must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"herdr:w1:p5","agent":"codex","computer":"mac1","cwd":"/home/me/x","title":"GPU","brief":"train"}`)))
	if got := r.f.sentRemote[len(r.f.sentRemote)-1].Val("parent_pane"); got != nil {
		t.Fatalf("parent_pane sent to another computer: %v", got)
	}
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	must(r.svc.Spawn(r.ctx, obj(t, `{"lead":"alma:lead1","agent":"codex","title":"Other","brief":"b"}`)))
	ss = r.f.starts()
	if got := ss[len(ss)-1].Val("parent_pane"); got != nil {
		t.Fatalf("parent_pane under an Alma lead: %v", got)
	}
}

// Two servers on one data folder (0.4.2950's update: the daemon on 24001,
// the window's own on 23002): a lead spawned through one is seen by the
// other, and the other's next save keeps it.
func TestLeadsJSONWrittenElsewhereIsRead(t *testing.T) {
	r := newRig(t)
	r.f.panes = append(r.f.panes, Pane{ID: "w1:p5", Agent: "claude", AgentStatus: "idle", Cwd: "/code/app"})
	other := r.open(Options{}) // the second server, same leads.json
	t.Cleanup(other.Stop)
	// Distinct mtimes even on a coarse clock.
	time.Sleep(20 * time.Millisecond)
	must(other.Spawn(r.ctx, obj(t, `{"lead":"herdr:w1:p5","agent":"codex","title":"Fix","brief":"fix it"}`)))

	all := r.svc.All(r.ctx)
	if n := countLeadChildren(t, all, "herdr:w1:p5"); n != 1 {
		t.Fatalf("the first server sees %d threads under herdr:w1:p5, want 1: %s", n, js(all))
	}
	// The first one's own change keeps the second's lead in the file.
	time.Sleep(20 * time.Millisecond)
	must(r.svc.StartLead(r.ctx, obj(t, `{"ref":"alma:lead1"}`)))
	fresh := r.open(Options{})
	t.Cleanup(fresh.Stop)
	all = fresh.All(r.ctx)
	if countLeadChildren(t, all, "herdr:w1:p5") != 1 || countLeads(all, "alma:lead1") != 1 {
		t.Fatalf("leads.json lost a server's lead: %s", js(all))
	}
}

func countLeadChildren(t *testing.T, all any, ref string) int {
	t.Helper()
	leads, _ := at(all, "leads").([]any)
	for _, l := range leads {
		if at(l, "ref") == ref {
			kids, _ := at(l, "children").([]any)
			return len(kids)
		}
	}
	return -1
}

func countLeads(all any, ref string) int {
	n := 0
	leads, _ := at(all, "leads").([]any)
	for _, l := range leads {
		if at(l, "ref") == ref {
			n++
		}
	}
	return n
}
