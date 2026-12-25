package legion

// ops.go is legion.ts' operations: deploy and debrief, the battle (the
// watch over members, spend, asks, messages to the commander), the user's
// commands from the battle panel, unit files and bases.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

var liveStates = []string{"starting", "working", "needs_you"}

func (s *Service) activeOp(squadID string) *Op {
	for _, o := range s.st.Ops {
		if o.SquadID == squadID && o.State == "active" {
			return o
		}
	}
	return nil
}

func (s *Service) members(x *Squad) []commandUnit {
	var out []commandUnit
	for _, sl := range x.Slots {
		if u := s.unit(sl.UnitID); u != nil {
			out = append(out, commandUnit{unit: u, slot: sl})
		}
	}
	return out
}

func dataOf(kv ...any) *Obj {
	o := newObj()
	for i := 0; i+1 < len(kv); i += 2 {
		o.set(kv[i].(string), kv[i+1])
	}
	return o
}

// Deploy sends a squad on a task. With lead (a conversation's ref, from the
// CLI) that conversation commands and gets the brief back to read; without
// it a new chat is opened in the project for the commander and handed the
// brief as its first message.
func (s *Service) Deploy(ctx context.Context, b *jsonx.Object) (any, error) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	x, err := s.findSquad(b.Val("squad"), str(b.Val("cwd")))
	if err != nil {
		return nil, err
	}
	task := str(b.Val("task"))
	if task == "" {
		return nil, lerr(400, "task required")
	}
	if running := s.activeOp(x.ID); running != nil {
		return nil, lerr(409, x.Name+" is already in operation "+running.ID+"; debrief or end it first")
	}
	members := s.members(x)
	var cmd *Unit
	hasScout := false
	for _, m := range members {
		if cmd == nil && m.unit.Role == "cmd" {
			cmd = m.unit
		}
		if m.unit.Role == "sco" {
			hasScout = true
		}
	}
	orders := x.Orders
	var sc *Scan
	var bases []*Base
	cwd, name := x.Cwd, x.Name
	s.unlocked(func() {
		sc = s.scan(ctx, cwd, name)
		if orders.Base == "auto" && s.host.RemoteBase != nil {
			bases = s.bases(ctx).Bases
		}
	})
	var regions []*Region
	var computers []HostComputer
	if sc != nil {
		regions, computers = sc.Regions, sc.Computers
	}
	board := layoutBoard(regions, x.Objectives, !hasScout)
	taken := map[string]int{}
	fighting := []*Member{}
	for _, m := range members {
		if m.unit.Role == "cmd" {
			continue
		}
		base := ""
		forceLocal := orders.Base == "here"
		if !forceLocal && m.unit.Computer == nil && m.unit.Agent != "alma" {
			if orders.Base != "" && orders.Base != "auto" {
				for _, c := range computers {
					if c.ID == orders.Base || strings.EqualFold(c.Label, orders.Base) {
						base = c.Label
						break
					}
				}
			} else if orders.Base == "auto" && len(bases) > 1 {
				kind := ""
				if m.slot.Area != nil {
					for _, r := range board.Regions {
						if r.Dir == *m.slot.Area {
							kind = r.Kind
							break
						}
					}
				}
				if pick := pickBase(kind, bases, taken); pick != nil {
					taken[pick.ID]++
					if !pick.Local {
						base = pick.Label
					}
				}
			}
		}
		mem := s.newMember(m.unit, m.slot, base)
		if forceLocal {
			mem.Base = ""
		}
		fighting = append(fighting, mem)
	}
	for _, m := range fighting {
		if m.Area == "" {
			continue
		}
		for _, r := range board.Regions {
			if r.Dir == m.Area {
				if r.Owner == "" {
					r.Owner = m.Callsign
				}
				break
			}
		}
	}
	phase := "battle"
	if hasScout || orders.ConfirmBrief {
		phase = "briefing"
	}
	var tasks []PlanTask
	var units []*Unit
	for _, m := range fighting {
		if m.Role != "sco" {
			tasks = append(tasks, PlanTask{Callsign: m.Callsign})
		}
		if u := s.unit(m.UnitID); u != nil {
			units = append(units, u)
		}
	}
	est := estimate([]*Round{{Tasks: tasks}}, units, nil)
	op := &Op{
		ID: newID("op"), SquadID: x.ID, Task: cut(task, 4000), State: "active", StartedAt: s.now(),
		Debriefs: []Debrief{}, Reworks: Obj{jsonx.NewObject()}, Phase: phase,
		ScoutOnly: b.Val("scoutOnly") == true && hasScout,
		Board:     board, Members: fighting, Rounds: []*Round{}, Conflicts: []*Conflict{}, Asks: []*Ask{}, Feed: []FeedItem{},
		Estimate: &est,
	}
	brief := commanderBrief(op, x, members)
	title := x.Name + ": " + cut(firstLine(task), 60)
	lead := str(b.Val("lead"))
	threadID := ""
	self := b.Val("self") == true
	switch {
	case lead != "":
		if s.host.StartLead != nil {
			s.unlocked(func() { err = s.host.StartLead(ctx, lead, task, "", self) })
		}
	case cmd == nil || cmd.Agent == "alma":
		pid, model, effort := "", "", ""
		if x.ProjectID != nil {
			pid = *x.ProjectID
		}
		if cmd != nil {
			// The commander starts on its unit's model and thinking effort, as a member does (Discord: jym).
			model, effort = cmd.Model, cmd.Effort
		}
		if s.host.CreateThread == nil {
			return nil, lerr(503, "Alma chats are not available on this computer")
		}
		s.unlocked(func() {
			threadID, err = s.host.CreateThread(ctx, title, pid, model, effort)
			if err == nil {
				lead = "alma:" + threadID
				if s.host.StartLead != nil {
					err = s.host.StartLead(ctx, lead, task, title, false)
				}
			}
		})
	default:
		if s.host.StartHerdr == nil {
			return nil, lerr(503, "herdr is not available on this computer")
		}
		hs := HerdrStart{Text: brief, Agent: cmd.Agent, Title: title, Cwd: x.Cwd, NewWorkspace: true, Effort: cmd.Effort}
		if cmd.Model != "" {
			hs.Args = []string{"--model", cmd.Model}
		}
		s.unlocked(func() {
			var pane string
			pane, err = s.host.StartHerdr(ctx, hs)
			if err == nil {
				lead = "herdr:" + pane
				if s.host.StartLead != nil {
					err = s.host.StartLead(ctx, lead, task, title, false)
				}
			}
		})
	}
	if err != nil {
		return nil, err
	}
	op.Lead = lead
	s.st.Ops = append(s.st.Ops, op)
	if len(s.st.Ops) > maxOps {
		var active, ended []*Op
		for _, o := range s.st.Ops {
			if o.State == "active" {
				active = append(active, o)
			} else {
				ended = append(ended, o)
			}
		}
		if len(ended) > maxOps {
			ended = ended[len(ended)-maxOps:]
		}
		s.st.Ops = append(active, ended...)
	}
	s.save()
	s.start()
	if threadID != "" {
		model, effort := "", ""
		if cmd != nil {
			model, effort = cmd.Model, cmd.Effort
		}
		var status int
		var body any
		if s.host.SendAlma != nil {
			s.unlocked(func() { status, body = s.host.SendAlma(ctx, threadID, brief, model, effort) })
		}
		if status >= 400 {
			msg := "HTTP " + strconv.Itoa(status)
			if o, ok := jsonx.AsObject(body); ok && o.Val("error") != nil {
				msg = jsonx.ToString(o.Val("error"))
			}
			return nil, lerr(status, "the commander's chat was made ("+lead+") but did not start: "+msg)
		}
	} else if lead != "" && b.Val("sendBrief") == true && s.host.Tell != nil {
		// From a chat's /legion: the brief goes into that chat.
		s.queueTell(lead, brief)
		s.goBg(func() { s.FlushTells(context.Background()) })
		s.startTellRetry()
	}
	out := jsonx.NewObject()
	out.Set("op", op)
	out.Set("lead", lead)
	out.Set("brief", brief)
	if threadID != "" {
		out.Set("threadId", threadID)
	}
	return out, nil
}

// Debrief runs the operation's objectives. All green: won (stats, ranks,
// MVP); end ends it as lost; otherwise it stays active and the failures
// come back. rework (callsigns) records work sent back.
func (s *Service) Debrief(ctx context.Context, b *jsonx.Object) (any, error) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.findOp(b.Val("op"), str(b.Val("lead")))
	if err != nil {
		return nil, err
	}
	if op.State != "active" {
		return nil, lerr(409, "operation "+op.ID+" has ended ("+op.State+")")
	}
	x := s.squadOf(op)
	var rework []string
	switch v := b.Val("rework").(type) {
	case []any:
		for _, e := range v {
			rework = append(rework, strings.ToLower(jsonx.ToString(e)))
		}
	case string:
		if str(v) != "" {
			rework = []string{strings.ToLower(v)}
		}
	}
	why := str(b.Val("why"))
	for _, c := range rework {
		if m := memberOf(op, c); m != nil {
			s.rework(op, m, why)
		} else {
			op.Reworks.set(c, op.Reworks.num(c)+1)
		}
	}
	if b.Val("signoff") == true {
		op.SignedOff = true
	}
	endWhy, ended := "", false
	switch v := b.Val("end").(type) {
	case string:
		endWhy, ended = jsonx.TrimJS(v), true
		if endWhy == "" {
			endWhy = "ended"
		}
	case bool:
		if v {
			endWhy, ended = "ended", true
		}
	}
	// --lost with --end: given up on, a loss; --end alone: stopped by hand.
	gaveUp := ended && b.Val("lost") == true
	runs := []ObjectiveRun{}
	if !ended && x != nil {
		objectives, cwd := slices.Clone(x.Objectives), x.Cwd
		s.unlocked(func() {
			for _, o := range objectives {
				runs = append(runs, s.runObjective(cwd, o))
			}
		})
		op.Debriefs = append(op.Debriefs, Debrief{At: s.now(), Runs: runs})
		// A green objective takes its region.
		if op.Board != nil {
			for _, r := range runs {
				for _, reg := range op.Board.Regions {
					if reg.Dir == r.Dir {
						if r.OK {
							reg.State = "taken"
							reg.Progress = 1
						}
						break
					}
				}
			}
		}
	}
	objectivesOk := false
	if x != nil {
		if len(x.Objectives) > 0 {
			objectivesOk = passed(runs)
		} else {
			objectivesOk = op.SignedOff
		}
	}
	won := !ended && objectivesOk && (x == nil || !x.Signoff || op.SignedOff)
	promoted := newObj()
	if won || ended {
		now := s.now()
		// --end is the commander or the user stopping it: "ended", told
		// apart from a loss, given up on with --lost (Discord: jym).
		switch {
		case won:
			op.State = "won"
		case gaveUp:
			op.State = "lost"
		default:
			op.State = "ended"
		}
		op.EndedAt = &now
		if ended {
			op.Summary = cut(endWhy, 2000)
		}
		for _, m := range op.Members {
			if n := len(m.Segments); n > 0 && m.Segments[n-1].To == nil {
				m.Segments[n-1].To = &now
			}
		}
		if op.Round > 0 && op.Round <= len(op.Rounds) {
			if cur := op.Rounds[op.Round-1]; cur.EndedAt == nil {
				cur.EndedAt = &now
			}
		}
		var units []*Unit
		if x != nil {
			for _, m := range s.members(x) {
				units = append(units, m.unit)
			}
		}
		// Members swapped in or sent as reinforcement fought too.
		for _, m := range op.Members {
			if u := s.unit(m.UnitID); u != nil && !slices.Contains(units, u) && len(m.Segments) > 0 {
				units = append(units, u)
			}
		}
		minutes := jsRound(float64(now-op.StartedAt) / 60_000)
		promoted = applyOutcome(units, op, won, minutes)
		op.Promotions = promoted
		memberCost := 0.0
		for _, m := range op.Members {
			memberCost += m.Cost
		}
		for _, u := range units {
			var m *Member
			for _, y := range op.Members {
				if y.UnitID == u.ID {
					m = y
					break
				}
			}
			if m != nil && m.State == "withdrawn" && len(m.Segments) == 0 {
				continue
			}
			cost := 0.0
			mins := minutes
			if m != nil {
				cost = m.Cost
				mins = jsRound(minutesIn(m, now))
				// applyOutcome counted the whole operation; a member counts what it worked.
				u.Stats.Minutes += mins - minutes
			} else if u.Role == "cmd" {
				cost = max(0, op.Cost-memberCost)
			}
			total := round2(u.Stats.cost() + cost)
			u.Stats.Cost = &total
			with := []string{}
			for _, y := range units {
				if y != u {
					with = append(with, y.Callsign)
				}
			}
			u.History = append(u.History, Served{OpID: op.ID, At: now, Won: won, Ended: op.State == "ended", Minutes: mins, Cost: round2(cost), Reworks: op.Reworks.num(u.Callsign), With: with})
			if len(u.History) > historyMax {
				u.History = u.History[len(u.History)-historyMax:]
			}
			if promoted.has(u.Callsign) {
				if options := perkOptions(u, m, op, now, time.Local); len(options) > 0 {
					u.PendingPerk = &PendingPerk{Rank: int(promoted.num(u.Callsign)), OpID: op.ID, Options: options}
				}
			}
		}
		if won {
			var mvp *Mvp
			if len(op.Members) > 0 {
				mvp = mvpFrom(op.Members, now)
			}
			if mvp != nil {
				op.Mvp = mvp.Callsign
				op.MvpWhy = mvp.Why
			} else {
				op.Mvp = mvpOf(units, op)
			}
		}
		if x != nil && s.host.Changes != nil {
			cwd := x.Cwd
			var ch *Changes
			s.unlocked(func() {
				var err error
				if ch, err = s.host.Changes(ctx, cwd); err != nil {
					ch = nil
				}
			})
			op.Changes = ch
		}
		s.feed(op, "debrief", op.Mvp, endWhy, dataOf("state", op.State), "")
		if s.host.Notify != nil {
			title := "Legion"
			if x != nil {
				title = x.Name
			}
			body := "Lost · "
			if won {
				body = "Won · "
			} else if op.State == "ended" {
				body = "Ended · "
			}
			data := jsonx.NewObject()
			data.Set("legionOp", op.ID)
			s.host.Notify(op.Lead, title, body+cut(firstLine(op.Task), 100), data)
		}
		s.dropTells(op.Lead)
	} else {
		failed := 0
		for _, r := range runs {
			if !r.OK {
				failed++
			}
		}
		s.feed(op, "debrief", "", "", dataOf("failed", failed, "of", len(runs)), "")
	}
	s.save()
	mvp := op.Mvp
	text := debriefText(op, runs, promoted, mvp)
	if !ended && x != nil && !won {
		if len(x.Objectives) == 0 && !op.SignedOff {
			text += "\n\nThis squad has no objectives: debrief with --signoff once the reviewer has signed off."
		} else if x.Signoff && objectivesOk && !op.SignedOff {
			text += "\n\nThe objectives pass; the reviewer signs off too: debrief with --signoff once it has."
		}
	}
	out := jsonx.NewObject()
	out.Set("op", op)
	out.Set("runs", runs)
	out.Set("text", text)
	return out, nil
}

// ── The battle ───────────────────────────────────────────────────────

// Start watches active operations (members' states, spend).
func (s *Service) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.goBg(s.mapOld)
	s.start()
}

// mapOld gives each active operation without a map one. An operation sent
// out before the battle map existed had none, or an empty one once a
// command upgraded it, so its battle view drew no map. Its squad's folder
// is scanned once, in the background, and each member holds its slot's
// region as at deploy.
func (s *Service) mapOld() {
	type want struct {
		op         *Op
		cwd, name  string
		objectives []Objective
	}
	unmapped := func(op *Op) bool {
		return op.State == "active" && (op.Board == nil || len(op.Board.Regions) == 0)
	}
	s.mu.Lock()
	var todo []want
	for _, op := range s.st.Ops {
		if x := s.squadOf(op); unmapped(op) && x != nil && x.Cwd != "" {
			todo = append(todo, want{op, x.Cwd, x.Name, slices.Clone(x.Objectives)})
		}
	}
	s.mu.Unlock()
	boards := make([]*Board, len(todo))
	for i, w := range todo {
		var regions []*Region
		if sc := s.scan(context.Background(), w.cwd, w.name); sc != nil {
			regions = sc.Regions
		}
		boards[i] = layoutBoard(regions, w.objectives, true)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for i, w := range todo {
		b := boards[i]
		if s.closed || len(b.Regions) == 0 || !unmapped(w.op) {
			continue
		}
		for _, m := range w.op.Members {
			for _, r := range b.Regions {
				if m.Area != "" && r.Dir == m.Area && r.Owner == "" {
					r.Owner = m.Callsign
					if m.Ref != "" {
						r.State = "active"
					}
				}
			}
		}
		w.op.Board = b
		changed = true
	}
	if changed {
		s.save()
	}
}

func (s *Service) start() {
	if s.timer != nil || s.host.LeadStatus == nil || s.closed {
		return
	}
	if !slices.ContainsFunc(s.st.Ops, func(o *Op) bool { return o.State == "active" && o.Members != nil }) {
		return
	}
	stop := make(chan struct{})
	s.timer = stop
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		t := time.NewTicker(s.opts.Tick)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.Tick(context.Background())
			}
		}
	}()
}

func (s *Service) stopTimer() {
	if s.timer != nil {
		close(s.timer)
		s.timer = nil
	}
}

// Stop ends the watch and waits for what runs in the background.
func (s *Service) Stop() {
	s.mu.Lock()
	s.stopTimer()
	if s.tellTick != nil {
		close(s.tellTick)
		s.tellTick = nil
	}
	s.closed = true
	s.mu.Unlock()
	s.bg.Wait()
}

// Tick is one pass over active operations: members' states from Lead,
// spend, the budget, queued messages.
func (s *Service) Tick(ctx context.Context) {
	s.mu.Lock()
	if s.ticking {
		s.mu.Unlock()
		return
	}
	s.ticking = true
	now := s.now()
	dirty := false
	costDue := now-s.lastCost >= costMs
	if costDue {
		s.lastCost = now
	}
	var active []*Op
	for _, o := range s.st.Ops {
		if o.State == "active" && o.Members != nil {
			active = append(active, o)
		}
	}
	for _, op := range active {
		var kids []LeadChild
		if s.host.LeadStatus != nil {
			lead := op.Lead
			s.unlocked(func() { kids, _ = s.host.LeadStatus(ctx, lead) })
		}
		if op.State != "active" || op.Members == nil {
			continue
		}
		for _, c := range kids {
			var m *Member
			for _, y := range op.Members {
				if y.Ref == c.Ref {
					m = y
					break
				}
			}
			if m == nil {
				for _, y := range op.Members {
					if y.Ref == "" && strings.HasPrefix(strings.ToLower(c.Title), y.Callsign+":") {
						m = y
						break
					}
				}
			}
			if m == nil || m.State == "withdrawn" {
				continue
			}
			if m.Ref != c.Ref {
				m.Ref, m.N = c.Ref, c.N
				dirty = true
			}
			prev := m.State
			if stepMember(m, memberState(c.State), now) {
				dirty = true
				s.onMemberState(op, m, prev, c.LastReply)
			}
		}
		if costDue && s.host.CostOf != nil && s.pollCost(ctx, op) {
			dirty = true
		}
	}
	if dirty {
		s.save()
	}
	s.mu.Unlock()
	s.FlushTells(ctx)
	s.mu.Lock()
	if len(active) == 0 {
		s.stopTimer()
	}
	s.ticking = false
	s.mu.Unlock()
}

func (s *Service) pollCost(ctx context.Context, op *Op) bool {
	dirty := false
	since := op.StartedAt
	c := func(ref string) *float64 {
		var v *float64
		s.unlocked(func() {
			var err error
			if v, err = s.host.CostOf(ctx, ref, since); err != nil {
				v = nil
			}
		})
		return v
	}
	for _, m := range slices.Clone(op.Members) {
		if m.Ref == "" {
			continue
		}
		if v := c(m.Ref); v != nil && abs(*v-m.Cost) >= 0.005 {
			m.Cost = round2(*v)
			dirty = true
		}
	}
	if lv := c(op.Lead); lv != nil && abs(*lv-op.LeadCost) >= 0.005 {
		op.LeadCost = round2(*lv)
		dirty = true
	}
	total := op.LeadCost
	for _, m := range op.Members {
		total += m.Cost
	}
	total = round2(total)
	if total != op.Cost {
		op.Cost = total
		dirty = true
	}
	x := s.squadOf(op)
	if x != nil && x.Orders.OverBudget != "continue" && total > x.Orders.Budget && !op.BudgetAsked {
		op.BudgetAsked = true
		if x.Orders.OverBudget == "pause" {
			s.setPaused(op, true, false)
		}
		s.addAsk(op, askIn{
			from:    s.commanderOf(op),
			text:    "Over budget: $" + strconv.FormatFloat(total, 'f', 2, 64) + " of $" + fmtNum(x.Orders.Budget) + ".",
			options: []string{"raise", "end"},
			kind:    "budget",
		})
		dirty = true
	}
	return dirty
}

func abs(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

func (s *Service) commanderOf(op *Op) string {
	if x := s.squadOf(op); x != nil {
		for _, m := range s.members(x) {
			if m.unit.Role == "cmd" {
				return m.unit.Callsign
			}
		}
	}
	return "commander"
}

func (s *Service) onMemberState(op *Op, m *Member, prev string, lastReply *string) {
	now := s.now()
	if m.State == "needs_you" {
		reply := ""
		if lastReply != nil {
			reply = *lastReply
		}
		var lines []string
		for _, l := range strings.Split(jsonx.TrimJS(reply), "\n") {
			if l != "" {
				lines = append(lines, l)
			}
		}
		if len(lines) > 3 {
			lines = lines[len(lines)-3:]
		}
		s.addAsk(op, askIn{from: m.Callsign, text: cut(strings.Join(lines, "\n"), 400), options: []string{}, auto: true})
	} else if prev == "needs_you" {
		for _, a := range op.Asks {
			if a.Auto && a.From == m.Callsign && a.AnsweredAt == nil {
				a.AnsweredAt = &now
				if a.Answer == nil {
					a.Answer = strp("")
				}
			}
		}
	}
	if op.Board != nil {
		for _, r := range op.Board.Regions {
			if r.Owner == m.Callsign && (m.State == "working" || m.State == "starting") && r.State == "idle" {
				r.State = "active"
			}
		}
	}
	switch m.State {
	case "done", "error", "stopped", "missing":
		s.feed(op, "state", m.Callsign, "", dataOf("state", m.State), "")
		if m.State == "error" {
			if x := s.squadOf(op); x != nil && x.Orders.OnFail == "halt" {
				s.setPaused(op, true, false)
				s.tell(op, titleCase(m.Callsign)+" failed. Standing orders say halt: tell no member anything new; tell the user what failed and wait for them.")
			}
		}
	}
}

func (s *Service) feed(op *Op, kind, who, text string, data *Obj, ask string) {
	op.Feed = append(op.Feed, FeedItem{At: s.now(), Kind: kind, Who: who, Text: cut(text, 2000), Ask: ask, Data: data})
	if len(op.Feed) > feedMax {
		op.Feed = slices.Clone(op.Feed[len(op.Feed)-feedMax:])
	}
}

type askIn struct {
	from, text string
	options    []string
	auto       bool
	kind       string
}

func (s *Service) addAsk(op *Op, a askIn) *Ask {
	opts := []string{}
	for i, o := range a.options {
		if i == 6 {
			break
		}
		opts = append(opts, cut(o, 200))
	}
	ask := &Ask{ID: newID("ask"), From: a.from, Text: cut(a.text, 2000), Options: opts, At: s.now(), Auto: a.auto, Kind: a.kind}
	if len(op.Asks) > 49 {
		op.Asks = slices.Clone(op.Asks[len(op.Asks)-49:])
	}
	op.Asks = append(op.Asks, ask)
	var data *Obj
	if a.kind != "" {
		data = dataOf("kind", a.kind)
	}
	s.feed(op, "ask", a.from, ask.Text, data, ask.ID)
	if s.host.Notify != nil {
		name := "Legion"
		if x := s.squadOf(op); x != nil {
			name = x.Name
		}
		body := ask.Text
		if a.kind != "budget" && body == "" {
			body = titleCase(a.from) + " is waiting for you"
		}
		d := jsonx.NewObject()
		d.Set("legionOp", op.ID)
		d.Set("legionAsk", ask.ID)
		s.host.Notify(op.Lead, name+" · "+titleCase(a.from), body, d)
	}
	return ask
}

// ── Messages to the commander ────────────────────────────────────────

func (s *Service) queueTell(ref, msg string) {
	q := s.tells[ref]
	if q == nil {
		q = &tellQueue{}
		s.tells[ref] = q
		s.tellKeys = append(s.tellKeys, ref)
	}
	q.msgs = append(q.msgs, msg)
}

func (s *Service) dropTells(ref string) {
	if _, ok := s.tells[ref]; !ok {
		return
	}
	delete(s.tells, ref)
	s.tellKeys = slices.DeleteFunc(s.tellKeys, func(k string) bool { return k == ref })
}

// tell queues a message for the commander, sent when its conversation is free.
func (s *Service) tell(op *Op, text string) {
	s.queueTell(op.Lead, `<legion-op id="`+op.ID+`">`+"\n"+text+"\n</legion-op>")
	s.goBg(func() { s.FlushTells(context.Background()) })
	if s.timer == nil {
		// A busy commander is retried on the next tick.
		s.startTellRetry()
	}
}

func (s *Service) startTellRetry() {
	if s.tellTick != nil || s.host.Tell == nil || s.closed {
		return
	}
	stop := make(chan struct{})
	s.tellTick = stop
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		t := time.NewTicker(s.opts.Tick)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
			}
			s.mu.Lock()
			if s.tellTick != stop {
				s.mu.Unlock()
				return
			}
			if len(s.tells) == 0 {
				s.tellTick = nil
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
			s.FlushTells(context.Background())
		}
	}()
}

// FlushTells sends what waits for each commander, one message per
// commander; flushes run one at a time.
func (s *Service) FlushTells(ctx context.Context) {
	if s.host.Tell == nil {
		return
	}
	s.flushMu.Lock()
	defer s.flushMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ref := range slices.Clone(s.tellKeys) {
		q := s.tells[ref]
		if q == nil {
			continue
		}
		if len(q.msgs) == 0 {
			s.dropTells(ref)
			continue
		}
		n := len(q.msgs)
		text := strings.Join(q.msgs, "\n\n")
		ok := false
		s.unlocked(func() {
			var err error
			if ok, err = s.host.Tell(ctx, ref, text); err != nil {
				ok = false
			}
		})
		if ok {
			q.msgs = q.msgs[min(n, len(q.msgs)):]
			if len(q.msgs) == 0 && s.tells[ref] == q {
				s.dropTells(ref)
			}
		}
	}
}

// PendingTells is what waits for a busy commander.
func (s *Service) PendingTells(lead string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if q := s.tells[lead]; q != nil {
		return slices.Clone(q.msgs)
	}
	return []string{}
}

// ── The commander's commands ─────────────────────────────────────────

// commanding is the active operation a commander's command is for.
func (s *Service) commanding(b *jsonx.Object) (*Op, error) {
	op, err := s.findOp(b.Val("op"), str(b.Val("lead")))
	if err != nil {
		return nil, err
	}
	if op.State != "active" {
		return nil, lerr(409, "operation "+op.ID+" has ended ("+op.State+")")
	}
	if op.Members == nil {
		s.upgrade(op)
	}
	return op, nil
}

// reporting resolves the active operation for Report and, when called from a
// member's own conversation (ref or lead), returns that member so direct
// reports cannot impersonate another callsign.
func (s *Service) reporting(b *jsonx.Object) (*Op, *Member, error) {
	caller := str(b.Val("ref"))
	if caller == "" {
		caller = str(b.Val("lead"))
	}
	if str(b.Val("op")) != "" {
		op, err := s.commanding(b)
		if err != nil {
			return nil, nil, err
		}
		if caller != "" && op.Lead != caller {
			for _, m := range op.Members {
				if m.Ref == caller {
					return op, m, nil
				}
			}
		}
		return op, nil, nil
	}
	if caller != "" {
		newest := slices.Clone(s.st.Ops)
		sort.SliceStable(newest, func(i, j int) bool {
			ai, aj := newest[i].State == "active", newest[j].State == "active"
			if ai != aj {
				return ai
			}
			return newest[i].StartedAt > newest[j].StartedAt
		})
		for _, o := range newest {
			if o.Lead == caller {
				if o.State != "active" {
					return nil, nil, lerr(409, "operation "+o.ID+" has ended ("+o.State+")")
				}
				if o.Members == nil {
					s.upgrade(o)
				}
				return o, nil, nil
			}
			for _, m := range o.Members {
				if m.Ref == caller {
					if o.State != "active" {
						return nil, nil, lerr(409, "operation "+o.ID+" has ended ("+o.State+")")
					}
					return o, m, nil
				}
			}
		}
	}
	op, err := s.commanding(b)
	return op, nil, err
}

// upgrade gives an operation from before the battle its members and board.
func (s *Service) upgrade(op *Op) {
	op.Members = []*Member{}
	if x := s.squadOf(op); x != nil {
		for _, m := range s.members(x) {
			if m.unit.Role != "cmd" {
				op.Members = append(op.Members, s.newMember(m.unit, m.slot, ""))
			}
		}
	}
	if op.Board == nil {
		op.Board = &Board{Regions: []*BoardRegion{}}
	}
	if op.Phase == "" {
		op.Phase = "battle"
	}
}

func (s *Service) newMember(u *Unit, sl Slot, base string) *Member {
	m := &Member{Callsign: u.Callsign, UnitID: u.ID, Role: u.Role, Agent: u.Agent, Model: u.Model, Effort: u.Effort, State: "pending", Segments: []Segment{}}
	if sl.Area != nil {
		m.Area = *sl.Area
	}
	if base != "" {
		m.Base = base
	} else if u.Computer != nil {
		m.Base = u.Computer.Label
	}
	return m
}

func memberOf(op *Op, callsign string) *Member {
	for _, m := range op.Members {
		if m.Callsign == callsign {
			return m
		}
	}
	return nil
}

func (s *Service) member(op *Op, callsign any) (*Member, error) {
	c := strings.ToLower(str(callsign))
	if c != "" {
		if m := memberOf(op, c); m != nil {
			return m, nil
		}
	}
	names := make([]string, len(op.Members))
	for i, m := range op.Members {
		names[i] = titleCase(m.Callsign)
	}
	who := "(no callsign)"
	if c != "" {
		who = titleCase(c)
	}
	return nil, lerr(404, who+" is not in this operation ("+strings.Join(names, ", ")+")")
}

func bodyText(b *jsonx.Object) (string, error) {
	t, _ := b.Val("text").(string)
	if t = jsonx.TrimJS(t); t == "" {
		return "", lerr(400, "text required")
	}
	return t, nil
}

// Spawn starts a member: its agent, model and base, linked to the operation.
func (s *Service) Spawn(ctx context.Context, b *jsonx.Object) (any, error) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.commanding(b)
	if err != nil {
		return nil, err
	}
	m, err := s.member(op, b.Val("callsign"))
	if err != nil {
		return nil, err
	}
	text, err := bodyText(b)
	if err != nil {
		return nil, err
	}
	T := titleCase(m.Callsign)
	switch {
	case s.host.LeadSpawn == nil:
		return nil, lerr(503, "use astra-app lead spawn on this computer")
	case m.State == "withdrawn":
		return nil, lerr(409, T+" was withdrawn by the user")
	case op.Paused:
		return nil, lerr(409, "the user paused the squad; wait for resume")
	case op.Phase == "briefing" && m.Role != "sco":
		return nil, lerr(409, "the briefing is not confirmed yet: file the plan (astra-app legion plan) and wait for the user’s go")
	case m.Ref != "" && slices.Contains(liveStates, m.State):
		n := strconv.Itoa(m.N)
		return nil, lerr(409, T+" is already at work as #"+n+"; send it more with astra-app lead send #"+n)
	}
	x := s.squadOf(op)
	what := str(b.Val("title"))
	if what == "" {
		what = firstLine(text)
	}
	what = cut(what, 120)
	title := T + ": " + what
	brief := text
	if u := s.unit(m.UnitID); u != nil {
		if extra := carried(u); extra != "" {
			brief = text + "\n\n" + extra
		}
	}
	brief += "\n\nReport notable progress directly to the battle panel from this session: `astra-app legion report \"<one line>\"` (optional: `--dir <folder> --progress 0..1`)."
	sb := jsonx.NewObject()
	sb.Set("lead", op.Lead)
	sb.Set("title", title)
	sb.Set("brief", brief)
	sb.Set("agent", m.Agent)
	if m.Model != "" {
		sb.Set("model", m.Model)
	}
	if m.Effort != "" {
		sb.Set("effort", m.Effort)
	}
	if m.Base != "" && !isLocalBase(m.Base) && m.Agent != "alma" {
		sb.Set("computer", m.Base)
	}
	if m.Agent != "alma" && x != nil {
		sb.Set("cwd", x.Cwd)
		sb.Set("newWorkspace", true)
	}
	if x != nil && x.ProjectID != nil && m.Agent == "alma" {
		sb.Set("projectId", *x.ProjectID)
	}
	var child Spawned
	s.unlocked(func() { child, err = s.host.LeadSpawn(ctx, sb) })
	if err != nil {
		return nil, err
	}
	m.Ref, m.N = child.Ref, child.N
	if op.Round > 0 {
		m.Round = op.Round
	}
	stepMember(m, "starting", s.now())
	if op.Board != nil {
		for _, r := range op.Board.Regions {
			if r.Owner == m.Callsign && r.State == "idle" {
				r.State = "active"
			}
		}
	}
	s.feed(op, "spawn", m.Callsign, what, dataOf("n", child.N), "")
	s.save()
	s.start()
	out := jsonx.NewObject()
	out.Set("ref", child.Ref)
	out.Set("n", child.N)
	out.Set("title", child.Title)
	out.Set("callsign", m.Callsign)
	return out, nil
}

// Scouted is the scout's map: files read and folders covered.
func (s *Service) Scouted(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.commanding(b)
	if err != nil {
		return nil, err
	}
	fv := jsonx.ToNumber(b.Val("files"))
	if fv != fv {
		fv = 0
	}
	files := max(0, jsRound(fv))
	var dirs []string
	clean := func(v any) string {
		d := jsonx.ToString(v)
		d = leadDot.ReplaceAllString(d, "")
		return trailSlash.ReplaceAllString(d, "")
	}
	switch v := b.Val("dirs").(type) {
	case []any:
		for _, e := range v {
			dirs = append(dirs, clean(e))
		}
	case string:
		if str(v) != "" {
			dirs = []string{clean(v)}
		}
	}
	var sco *Member
	for _, m := range op.Members {
		if m.Role == "sco" {
			sco = m
			break
		}
	}
	from := op.StartedAt
	if sco != nil && len(sco.Segments) > 0 {
		from = sco.Segments[0].From
	}
	now := s.now()
	by := s.commanderOf(op)
	if sco != nil {
		by = sco.Callsign
	}
	op.Scouting = &Scouting{Files: files, Ms: max(0, now-from), At: now, By: by}
	if op.Board != nil {
		for _, r := range op.Board.Regions {
			if len(dirs) == 0 || slices.ContainsFunc(dirs, func(d string) bool {
				return d == r.Dir || strings.HasPrefix(d, r.Dir+"/") || strings.HasPrefix(r.Dir, d+"/")
			}) {
				r.Scouted = true
			}
		}
	}
	s.feed(op, "scout", by, "", dataOf("files", files, "ms", op.Scouting.Ms), "")
	s.save()
	return s.opView(op), nil
}

type planView struct {
	*OpView
	Wait bool `json:"wait"`
}

// Plan is the commander's plan: rounds, conflicts, estimate. It waits for
// the user's go when the squad confirms briefings.
func (s *Service) Plan(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.commanding(b)
	if err != nil {
		return nil, err
	}
	raw := b.Val("plan")
	if t, ok := raw.(string); ok {
		v, err := jsonx.Parse([]byte(t))
		if err != nil {
			return nil, lerr(400, "the plan is not JSON: "+err.Error())
		}
		raw = v
	}
	callsigns := make([]string, len(op.Members))
	for i, m := range op.Members {
		callsigns[i] = m.Callsign
	}
	parsed, err := parsePlan(raw, callsigns)
	if err != nil {
		if pe, ok := err.(*PlanError); ok {
			return nil, lerr(400, pe.Msg)
		}
		return nil, err
	}
	x := s.squadOf(op)
	op.Rounds = parsed.Rounds
	op.Conflicts = parsed.Conflicts
	var units []*Unit
	for _, m := range op.Members {
		if u := s.unit(m.UnitID); u != nil {
			units = append(units, u)
		}
	}
	est := estimate(parsed.Rounds, units, parsed.Estimate)
	op.Estimate = &est
	first := map[string]int{}
	for i, r := range parsed.Rounds {
		for _, t := range r.Tasks {
			if _, ok := first[t.Callsign]; !ok {
				first[t.Callsign] = i + 1
			}
		}
	}
	for _, r := range parsed.Rounds {
		for _, t := range r.Tasks {
			m := memberOf(op, t.Callsign)
			if m == nil {
				continue
			}
			if t.Area != "" {
				if m.Area == "" {
					m.Area = t.Area
				}
				if op.Board != nil {
					if reg := regionFor(op.Board, t.Area); reg != nil && reg.Owner == "" {
						reg.Owner = t.Callsign
					}
				}
			}
			if t.Base != "" && m.Agent != "alma" {
				if isLocalBase(t.Base) {
					m.Base = ""
				} else {
					m.Base = t.Base
				}
			}
		}
	}
	for _, m := range op.Members {
		if r, ok := first[m.Callsign]; ok {
			m.Round = r
		}
	}
	confirm := defaultOrders.ConfirmBrief
	if x != nil {
		confirm = x.Orders.ConfirmBrief
	}
	wait := op.ScoutOnly || confirm
	if !wait {
		op.Phase = "battle"
	}
	s.feed(op, "plan", s.commanderOf(op), "", dataOf("rounds", len(parsed.Rounds), "conflicts", len(parsed.Conflicts)), "")
	if wait && s.host.Notify != nil {
		name := "Legion"
		if x != nil {
			name = x.Name
		}
		d := jsonx.NewObject()
		d.Set("legionOp", op.ID)
		d.Set("legionBrief", "1")
		s.host.Notify(op.Lead, name, cut(firstLine(op.Task), 120), d)
	}
	s.save()
	return planView{s.opView(op), wait}, nil
}

type roundTask struct {
	Callsign string `json:"callsign"`
	What     string `json:"what"`
	Area     string `json:"area,omitempty"`
}

// NextRound starts the next round.
func (s *Service) NextRound(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.commanding(b)
	if err != nil {
		return nil, err
	}
	if op.Phase == "briefing" {
		return nil, lerr(409, "the briefing is not confirmed yet; wait for the user’s go")
	}
	now := s.now()
	cur := op.Round
	if cur > 0 && cur <= len(op.Rounds) && op.Rounds[cur-1].EndedAt == nil {
		op.Rounds[cur-1].EndedAt = &now
	}
	if cur >= len(op.Rounds) {
		s.save()
		if len(op.Rounds) > 0 {
			return nil, lerr(409, "that was the last round: debrief (astra-app legion debrief)")
		}
		return nil, lerr(409, "no plan yet (astra-app legion plan)")
	}
	op.Round = cur + 1
	r := op.Rounds[cur]
	r.StartedAt = &now
	s.feed(op, "round", "", r.Title, dataOf("round", op.Round, "of", len(op.Rounds)), "")
	s.save()
	tasks := []roundTask{}
	for _, t := range r.Tasks {
		tasks = append(tasks, roundTask{t.Callsign, t.What, t.Area})
	}
	out := jsonx.NewObject()
	out.Set("round", op.Round)
	out.Set("title", r.Title)
	out.Set("tasks", tasks)
	return out, nil
}

// Take: an area changed and its tests pass.
func (s *Service) Take(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.commanding(b)
	if err != nil {
		return nil, err
	}
	m, err := s.member(op, b.Val("callsign"))
	if err != nil {
		return nil, err
	}
	dir := str(b.Val("dir"))
	if dir == "" {
		dir = m.Area
	}
	if dir == "" {
		return nil, lerr(400, "which folder? (--dir)")
	}
	var reg *BoardRegion
	if op.Board != nil {
		reg = regionFor(op.Board, dir)
	}
	if reg == nil {
		return nil, lerr(404, dir+" is not on the board")
	}
	reg.State = "taken"
	reg.Progress = 1
	if reg.Owner == "" {
		reg.Owner = m.Callsign
	}
	data := dataOf("dir", reg.Dir)
	if tests := str(b.Val("tests")); tests != "" {
		reg.Tests = cut(tests, 20)
		data.set("tests", reg.Tests)
	}
	s.feed(op, "take", m.Callsign, "", data, "")
	s.save()
	return s.opView(op), nil
}

// Report is progress worth telling.
func (s *Service) Report(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, self, err := s.reporting(b)
	if err != nil {
		return nil, err
	}
	var m *Member
	if self != nil {
		if want := strings.ToLower(str(b.Val("callsign"))); want != "" && want != self.Callsign {
			return nil, lerr(403, "as "+titleCase(self.Callsign)+", report only for your own callsign")
		}
		m = self
	} else {
		m, err = s.member(op, b.Val("callsign"))
	}
	if err != nil {
		return nil, err
	}
	text, err := bodyText(b)
	if err != nil {
		return nil, err
	}
	if dir := str(b.Val("dir")); dir != "" && op.Board != nil {
		if reg := regionFor(op.Board, dir); reg != nil {
			if p := jsonx.ToNumber(b.Val("progress")); finite(p) {
				if p > 1 {
					p /= 100
				}
				reg.Progress = max(0, min(1, p))
			}
			if reg.State == "idle" {
				reg.State = "active"
			}
			if reg.Progress >= 1 {
				reg.State = "taken"
			}
			if reg.Owner == "" {
				reg.Owner = m.Callsign
			}
		}
	}
	if c := jsonx.ToNumber(b.Val("cost")); finite(c) && c >= 0 && c > m.Cost {
		m.Cost = round2(c)
		total := op.LeadCost
		for _, y := range op.Members {
			total += y.Cost
		}
		op.Cost = round2(total)
	}
	s.feed(op, "report", m.Callsign, text, nil, "")
	s.save()
	return s.opView(op), nil
}

func finite(f float64) bool { return f == f && !isInf(f) }

// Ask is a question only the user can answer; the answer goes back to the
// commander.
func (s *Service) Ask(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.commanding(b)
	if err != nil {
		return nil, err
	}
	who := strings.ToLower(str(b.Val("callsign")))
	from := ""
	if who == "" || who == "me" {
		from = s.commanderOf(op)
	} else {
		m, err := s.member(op, who)
		if err != nil {
			return nil, err
		}
		from = m.Callsign
	}
	text, err := bodyText(b)
	if err != nil {
		return nil, err
	}
	options := []string{}
	if list, ok := b.Val("options").([]any); ok {
		for _, e := range list {
			if t := jsonx.TrimJS(jsonx.ToString(e)); t != "" {
				options = append(options, t)
			}
		}
	}
	a := s.addAsk(op, askIn{from: from, text: text, options: options})
	s.save()
	return map[string]any{"ask": a.ID}, nil
}

// Lesson is work sent back, and what it taught: the lesson goes with the unit.
func (s *Service) Lesson(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.commanding(b)
	if err != nil {
		return nil, err
	}
	m, err := s.member(op, b.Val("callsign"))
	if err != nil {
		return nil, err
	}
	text, err := bodyText(b)
	if err != nil {
		return nil, err
	}
	s.rework(op, m, text)
	s.save()
	return s.opView(op), nil
}

func (s *Service) rework(op *Op, m *Member, why string) {
	n := op.Reworks.num(m.Callsign) + 1
	op.Reworks.set(m.Callsign, n)
	m.Reworking = true
	m.Reworked = true
	if u := s.unit(m.UnitID); u != nil && why != "" {
		u.Lessons = append(u.Lessons, Lesson{Text: cut(why, 300), At: s.now(), OpID: op.ID})
		if len(u.Lessons) > 12 {
			u.Lessons = slices.Clone(u.Lessons[len(u.Lessons)-12:])
		}
	}
	s.feed(op, "rework", m.Callsign, why, dataOf("times", n), "")
	limit := defaultOrders.MaxRework
	if x := s.squadOf(op); x != nil {
		limit = x.Orders.MaxRework
	}
	if n > limit {
		s.addAsk(op, askIn{
			from:    m.Callsign,
			text:    "Sent back " + fmtNum(n) + " times (limit " + fmtNum(limit) + ").",
			options: []string{"once_more", "withdraw"},
			kind:    "rework",
		})
	}
}

// ── The user, from the battle panel ──────────────────────────────────

// OpOf is an operation by id, by its commander, or by a member's conversation.
func (s *Service) OpOf(q *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := str(coalesce(q, "op", "id"))
	lead, ref := str(q.Val("lead")), str(q.Val("ref"))
	newest := slices.Clone(s.st.Ops)
	sort.SliceStable(newest, func(i, j int) bool {
		ai, aj := newest[i].State == "active", newest[j].State == "active"
		if ai != aj {
			return ai
		}
		return newest[i].StartedAt > newest[j].StartedAt
	})
	var op *Op
	switch {
	case id != "":
		for _, o := range s.st.Ops {
			if o.ID == id {
				op = o
				break
			}
		}
	case lead != "":
		for _, o := range newest {
			if o.Lead == lead {
				op = o
				break
			}
		}
	case ref != "":
		for _, o := range newest {
			if o.Lead == ref || slices.ContainsFunc(o.Members, func(m *Member) bool { return m.Ref == ref }) {
				op = o
				break
			}
		}
	}
	if op == nil {
		return nil, lerr(404, "no operation here")
	}
	return s.opView(op), nil
}

// Active is every operation in progress, oldest first.
func (s *Service) Active() any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var list []*Op
	for _, o := range s.st.Ops {
		if o.State == "active" {
			list = append(list, o)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].StartedAt < list[j].StartedAt })
	out := []*OpView{}
	for _, o := range list {
		out = append(out, s.opView(o))
	}
	return map[string]any{"ops": out}
}

func (s *Service) userOp(b *jsonx.Object) (*Op, error) {
	op, err := s.findOp(b.Val("op"), str(b.Val("lead")))
	if err != nil {
		return nil, err
	}
	if op.State != "active" {
		return nil, lerr(409, "this operation has ended")
	}
	if op.Members == nil {
		s.upgrade(op)
	}
	return op, nil
}

// Confirm is the user's go on the briefing, with a choice for each conflict.
func (s *Service) Confirm(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.userOp(b)
	if err != nil {
		return nil, err
	}
	choices, _ := jsonx.AsObject(b.Val("choices"))
	for _, c := range op.Conflicts {
		if choices == nil {
			break
		}
		v, ok := choices.Get(c.ID)
		if !ok {
			continue
		}
		if !isConflictChoice(v, c) {
			return nil, lerr(400, "not a choice for "+c.Path+": "+jsonx.ToString(v))
		}
		c.Choice = v.(string)
	}
	if op.Phase == "battle" && !op.ScoutOnly {
		return s.opView(op), nil
	}
	op.Phase = "battle"
	op.ScoutOnly = false
	s.feed(op, "go", "", "", nil, "")
	lines := []string{"GO: the user confirmed the briefing. Start round 1 (`astra-app legion round`)."}
	if len(op.Conflicts) > 0 {
		lines = append(lines, "Conflicts:")
		for _, c := range op.Conflicts {
			lines = append(lines, "- "+conflictOrder(c))
		}
	}
	s.tell(op, strings.Join(lines, "\n"))
	s.save()
	return s.opView(op), nil
}

// Resolve is a choice for one conflict, at any time.
func (s *Service) Resolve(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.userOp(b)
	if err != nil {
		return nil, err
	}
	id := str(b.Val("conflict"))
	var c *Conflict
	for _, x := range op.Conflicts {
		if x.ID == id {
			c = x
			break
		}
	}
	if c == nil || id == "" {
		return nil, lerr(404, "no such conflict")
	}
	if !isConflictChoice(b.Val("choice"), c) {
		return nil, lerr(400, "not a choice for "+c.Path)
	}
	c.Choice = b.Val("choice").(string)
	if op.Phase == "battle" {
		s.tell(op, "The user decided a conflict: "+conflictOrder(c))
	}
	s.save()
	return s.opView(op), nil
}

// Answer is the user's answer to an ask: to the waiting member, or to the
// commander.
func (s *Service) Answer(ctx context.Context, b *jsonx.Object) (any, error) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.userOp(b)
	if err != nil {
		return nil, err
	}
	id := str(b.Val("ask"))
	var a *Ask
	for _, x := range op.Asks {
		if x.ID == id {
			a = x
			break
		}
	}
	if a == nil || id == "" {
		return nil, lerr(404, "no such question")
	}
	answer := ""
	if t, ok := b.Val("answer").(string); ok {
		answer = cut(jsonx.TrimJS(t), 4000)
	}
	if answer == "" {
		return nil, lerr(400, "answer required")
	}
	now := s.now()
	a.Answer = &answer
	a.AnsweredAt = &now
	s.feed(op, "answer", a.From, answer, nil, a.ID)
	m := memberOf(op, a.From)
	switch {
	case a.Kind == "budget":
		x := s.squadOf(op)
		if answer == "raise" && x != nil {
			x.Orders.Budget = jsRound(x.Orders.Budget*1.5*100) / 100
			op.BudgetAsked = false
			s.setPaused(op, false, true)
		} else if answer == "end" {
			s.tell(op, "The user ends the operation over budget: stop every member and run `astra-app legion debrief --end \"over budget\"`.")
		}
	case a.Kind == "rework" && m != nil:
		if answer == "withdraw" {
			s.withdrawMember(op, m, false)
		} else {
			s.tell(op, "The user allows "+titleCase(m.Callsign)+" one more rework.")
		}
	case a.Auto && m != nil && m.Ref != "" && s.host.LeadSend != nil:
		lead, ref := op.Lead, m.Ref
		s.unlocked(func() { err = s.host.LeadSend(ctx, lead, ref, answer) })
		if err != nil {
			return nil, err
		}
	default:
		s.tell(op, titleCase(a.From)+" asked: "+a.Text+"\nThe user's answer: "+answer)
	}
	s.save()
	return s.opView(op), nil
}

// Order is the user's order to one member (or, for the commander's
// callsign, the commander).
func (s *Service) Order(ctx context.Context, b *jsonx.Object) (any, error) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.userOp(b)
	if err != nil {
		return nil, err
	}
	text, err := bodyText(b)
	if err != nil {
		return nil, err
	}
	c := strings.ToLower(str(b.Val("callsign")))
	if c == "" || c == s.commanderOf(op) {
		s.tell(op, "From the user: "+text)
		s.feed(op, "order", s.commanderOf(op), text, nil, "")
	} else {
		m, err := s.member(op, c)
		if err != nil {
			return nil, err
		}
		if m.Ref == "" || s.host.LeadSend == nil {
			return nil, lerr(409, titleCase(m.Callsign)+" has not started yet")
		}
		lead, ref := op.Lead, m.Ref
		s.unlocked(func() { err = s.host.LeadSend(ctx, lead, ref, text) })
		if err != nil {
			return nil, err
		}
		s.feed(op, "order", m.Callsign, text, nil, "")
		s.tell(op, "The user told "+titleCase(m.Callsign)+" directly: "+text)
	}
	s.save()
	return s.opView(op), nil
}

func areaSlot(u *Unit, area string) Slot {
	sl := Slot{UnitID: u.ID}
	if area != "" {
		sl.Area = strp(area)
	}
	return sl
}

// Swap is another model for a member, or another unit in its place.
func (s *Service) Swap(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.userOp(b)
	if err != nil {
		return nil, err
	}
	m, err := s.member(op, b.Val("callsign"))
	if err != nil {
		return nil, err
	}
	model := str(b.Val("model"))
	T := titleCase(m.Callsign)
	switch {
	case str(b.Val("unit")) != "":
		u, err := s.findUnit(b.Val("unit"))
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(op.Members, func(x *Member) bool { return x.UnitID == u.ID && x.State != "withdrawn" }) {
			return nil, lerr(409, titleCase(u.Callsign)+" is already in this operation")
		}
		n := s.newMember(u, areaSlot(u, m.Area), m.Base)
		n.Round = m.Round
		s.withdrawMember(op, m, true)
		op.Members = append(op.Members, n)
		if op.Board != nil {
			for _, r := range op.Board.Regions {
				if r.Owner == m.Callsign {
					r.Owner = n.Callsign
				}
			}
		}
		for _, r := range op.Rounds {
			for i := range r.Tasks {
				if r.Tasks[i].Callsign == m.Callsign {
					r.Tasks[i].Callsign = n.Callsign
				}
			}
		}
		s.feed(op, "swap", n.Callsign, "", dataOf("for", m.Callsign), "")
		N := titleCase(n.Callsign)
		with := label(agentLabels, n.Agent)
		if n.Model != "" {
			with += " · " + n.Model
		}
		s.tell(op, "The user swapped "+T+" for "+N+" ("+with+"). "+T+" is out; start "+N+" on its part with `astra-app legion spawn "+n.Callsign+"`, telling it what "+T+" left.")
	case model != "":
		m.Model = cut(model, 80)
		s.feed(op, "swap", m.Callsign, "", dataOf("model", m.Model), "")
		next := ""
		if m.Ref != "" {
			next = "Its next start (`astra-app legion spawn " + m.Callsign + "`) uses it; let its current thread finish first."
		}
		s.tell(op, jsonx.TrimJS("The user moved "+T+" to model "+m.Model+". "+next))
	default:
		return nil, lerr(400, "unit or model required")
	}
	s.save()
	return s.opView(op), nil
}

// Reinforce sends a second unit beside a member that is behind.
func (s *Service) Reinforce(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.userOp(b)
	if err != nil {
		return nil, err
	}
	m, err := s.member(op, b.Val("callsign"))
	if err != nil {
		return nil, err
	}
	var u *Unit
	if str(b.Val("unit")) != "" {
		if u, err = s.findUnit(b.Val("unit")); err != nil {
			return nil, err
		}
	} else {
		busy := map[string]bool{}
		for _, o := range s.st.Ops {
			if o.State != "active" {
				continue
			}
			for _, x := range o.Members {
				if x.State != "withdrawn" {
					busy[x.UnitID] = true
				}
			}
		}
		var free []*Unit
		for _, x := range s.st.Units {
			if x.Role == "eng" && !busy[x.ID] {
				free = append(free, x)
			}
		}
		sort.SliceStable(free, func(i, j int) bool { return rankOf(free[i].Stats) > rankOf(free[j].Stats) })
		if len(free) > 0 {
			u = free[0]
		} else {
			agent := m.Agent
			if agent == "alma" {
				agent = "claude"
			}
			u = s.newUnit("eng", agent, nextCallsign(s.callsigns()))
			u.Model = m.Model
			s.st.Units = append(s.st.Units, u)
		}
	}
	if slices.ContainsFunc(op.Members, func(x *Member) bool { return x.UnitID == u.ID && x.State != "withdrawn" }) {
		return nil, lerr(409, titleCase(u.Callsign)+" is already in this operation")
	}
	n := s.newMember(u, areaSlot(u, m.Area), m.Base)
	n.Reinforces = m.Callsign
	n.Round = op.Round
	if n.Round == 0 {
		n.Round = m.Round
	}
	op.Members = append(op.Members, n)
	s.feed(op, "reinforce", n.Callsign, "", dataOf("for", m.Callsign), "")
	in := ""
	if m.Area != "" {
		in = " in " + m.Area
	}
	N := titleCase(n.Callsign)
	s.tell(op, "Reinforcement: the user sent "+N+" ("+label(agentLabels, n.Agent)+") to help "+titleCase(m.Callsign)+in+". Split what is left of its part and start "+N+" with `astra-app legion spawn "+n.Callsign+"`.")
	s.save()
	return s.opView(op), nil
}

// Withdraw takes a member out of the operation.
func (s *Service) Withdraw(ctx context.Context, b *jsonx.Object) (any, error) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.userOp(b)
	if err != nil {
		return nil, err
	}
	m, err := s.member(op, b.Val("callsign"))
	if err != nil {
		return nil, err
	}
	if m.Ref != "" && slices.Contains(liveStates, m.State) && s.host.LeadSend != nil {
		lead, ref := op.Lead, m.Ref
		s.unlocked(func() {
			_ = s.host.LeadSend(ctx, lead, ref, "Stop here: the user withdrew you from this operation. Leave your work as it is and do nothing more.")
		})
	}
	s.withdrawMember(op, m, false)
	s.save()
	return s.opView(op), nil
}

func (s *Service) withdrawMember(op *Op, m *Member, quiet bool) {
	stepMember(m, "withdrawn", s.now())
	for _, a := range op.Asks {
		if a.From == m.Callsign && a.AnsweredAt == nil {
			now := s.now()
			a.AnsweredAt = &now
		}
	}
	if quiet {
		return
	}
	s.feed(op, "withdraw", m.Callsign, "", nil, "")
	more := ""
	if m.Area != "" {
		more = "; " + m.Area + " needs another owner or waits"
	}
	s.tell(op, "The user withdrew "+titleCase(m.Callsign)+": send it nothing more"+more+".")
}

// Pause holds the whole squad, or lets it go on.
func (s *Service) Pause(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.userOp(b)
	if err != nil {
		return nil, err
	}
	s.setPaused(op, b.Val("paused") != false, true)
	s.save()
	return s.opView(op), nil
}

func (s *Service) setPaused(op *Op, paused, tell bool) {
	if op.Paused == paused {
		return
	}
	op.Paused = paused
	p := 0
	if paused {
		p = 1
	}
	s.feed(op, "pause", "", "", dataOf("paused", p), "")
	if tell || paused {
		if paused {
			s.tell(op, "The squad is paused by the user: give no member anything new and start nobody; members at work finish their current step.")
		} else {
			s.tell(op, "The user lifted the pause: carry on.")
		}
	}
}

// Retry: again for one member; its failure goes back to it.
func (s *Service) Retry(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.userOp(b)
	if err != nil {
		return nil, err
	}
	m, err := s.member(op, b.Val("callsign"))
	if err != nil {
		return nil, err
	}
	var failed []string
	if n := len(op.Debriefs); n > 0 {
		for _, r := range op.Debriefs[n-1].Runs {
			if !r.OK && (m.Area == "" || r.Dir == m.Area || strings.HasPrefix(r.Dir, m.Area+"/") || r.Dir == "") {
				failed = append(failed, objectiveLine(r.Cmd, r.Dir))
			}
		}
	}
	s.rework(op, m, "")
	what := ""
	if len(failed) > 0 {
		what = ": " + strings.Join(failed, ", ") + " failed"
	}
	s.tell(op, "The user wants "+titleCase(m.Callsign)+"'s part done again"+what+". Send it back with what failed, then debrief again.")
	s.save()
	return s.opView(op), nil
}

// Followup: after an operation, land its branches or a short retrospective.
func (s *Service) Followup(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	op, err := s.findOp(b.Val("op"), str(b.Val("lead")))
	if err != nil {
		return nil, err
	}
	switch b.Val("kind") {
	case "merge":
		var branches []string
		if op.Changes != nil {
			branches = op.Changes.Branches
		}
		which := ""
		if len(branches) > 0 {
			which = " (" + strings.Join(branches, ", ") + ")"
		}
		s.tell(op, "The user asks you to land the squad's work"+which+": rebase each onto main, run the objectives, merge, and remove the worktrees.")
	case "retro":
		s.tell(op, "The user asks for a retrospective: in five lines or fewer, what went well, what was sent back and why, and what each member should do differently next time. Record each lesson with `astra-app legion lesson <callsign> \"<text>\" --op "+op.ID+"`.")
	default:
		return nil, lerr(400, "kind is merge or retro")
	}
	return map[string]any{"ok": true}, nil
}

// Perk is a promotion's ability, picked by the user (or skipped).
func (s *Service) Perk(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, err := s.findUnit(b.Val("unit"))
	if err != nil {
		return nil, err
	}
	p := u.PendingPerk
	if p == nil {
		return nil, lerr(409, titleCase(u.Callsign)+" has no ability to pick")
	}
	choice := str(b.Val("choice"))
	var pick *PerkOption
	for i := range p.Options {
		if choice != "" && p.Options[i].ID == choice {
			pick = &p.Options[i]
			break
		}
	}
	if pick == nil && b.Val("choice") != "skip" {
		return nil, lerr(400, "choice is one of the options or skip")
	}
	if pick != nil {
		u.Abilities = append(u.Abilities, Ability{ID: pick.ID, Text: pick.Text, Rank: p.Rank, At: s.now(), From: pick.From})
	}
	u.PendingPerk = nil
	s.save()
	return s.unitView(u), nil
}

// ExportUnit is a unit as a file: its make-up and record, to take to
// another computer.
func (s *Service) ExportUnit(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, err := s.findUnit(b.Val("unit"))
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(u)
	if err != nil {
		return nil, err
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return nil, err
	}
	src, _ := jsonx.AsObject(v)
	out := jsonx.NewObject()
	out.Set("legionUnit", 1)
	for _, k := range src.Keys() {
		if k != "id" && k != "pendingPerk" && k != "origin" {
			out.Set(k, src.Val(k))
		}
	}
	return out, nil
}

// ImportUnit adds a unit from a file ExportUnit made.
func (s *Service) ImportUnit(b *jsonx.Object) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, ok := jsonx.AsObject(b.Val("unit"))
	if !ok {
		if _, isArr := b.Val("unit").([]any); isArr {
			raw = jsonx.NewObject()
		} else {
			raw = b
		}
	}
	if f, ok := raw.Val("legionUnit").(float64); !ok || f != 1 {
		return nil, lerr(400, "not a Legion unit file")
	}
	role := "eng"
	if isRole(raw.Val("role")) {
		role = raw.Val("role").(string)
	}
	agent := "claude"
	if isAgent(raw.Val("agent")) {
		agent = raw.Val("agent").(string)
	}
	taken := s.callsigns()
	callsign, _ := raw.Val("callsign").(string)
	if !callsignRE.MatchString(callsign) || slices.Contains(taken, callsign) {
		callsign = nextCallsign(taken)
	}
	u := s.newUnit(role, agent, callsign)
	if m := str(raw.Val("model")); m != "" {
		u.Model = m
	}
	if e := str(raw.Val("effort")); e != "" {
		u.Effort = e
	}
	list := func(k string) ([]any, bool) { l, ok := raw.Val(k).([]any); return l, ok }
	if l, ok := list("notes"); ok {
		u.Notes = strsOf(l, 12)
	}
	if l, ok := list("skills"); ok {
		u.Skills = strsOf(l, 12)
	}
	if st, ok := jsonx.AsObject(raw.Val("stats")); ok {
		n := func(k string) float64 {
			if f, ok := st.Val(k).(float64); ok && finite(f) && f >= 0 {
				return f
			}
			return 0
		}
		c := n("cost")
		u.Stats = Stats{Ops: n("ops"), Wins: min(n("wins"), n("ops")), Reworks: n("reworks"), Minutes: n("minutes"), Cost: &c}
	}
	// Abilities, lessons and history: the entries that read, as Node keeps them.
	keep := func(k, field string) []byte {
		l, ok := list(k)
		if !ok {
			return nil
		}
		var out []any
		for _, e := range l {
			if o, ok := jsonx.AsObject(e); ok {
				if _, ok := o.Val(field).(string); ok {
					out = append(out, o)
				}
			}
		}
		switch k {
		case "abilities":
			if len(out) > 12 {
				out = out[:12]
			}
		case "lessons":
			if len(out) > 12 {
				out = out[len(out)-12:]
			}
		case "history":
			if len(out) > historyMax {
				out = out[len(out)-historyMax:]
			}
		}
		if out == nil {
			out = []any{}
		}
		return jsonx.Marshal(out)
	}
	if j := keep("abilities", "text"); j != nil {
		_ = json.Unmarshal(j, &u.Abilities)
	}
	if j := keep("lessons", "text"); j != nil {
		_ = json.Unmarshal(j, &u.Lessons)
	}
	if j := keep("history", "opId"); j != nil {
		_ = json.Unmarshal(j, &u.History)
	}
	s.st.Units = append(s.st.Units, u)
	s.save()
	return s.unitView(u), nil
}

// ── Bases ────────────────────────────────────────────────────────────

type basesOp struct {
	ID    string   `json:"id"`
	Task  string   `json:"task"`
	State string   `json:"state"`
	At    int64    `json:"at"`
	Bases []string `json:"bases"`
	Cost  float64  `json:"cost"`
}

// BasesView is where members can run, the week's spend and recent operations.
type BasesView struct {
	Bases    []*Base   `json:"bases"`
	WeekCost float64   `json:"weekCost"`
	Ops      []basesOp `json:"ops"`
}

// Bases is where members can run: this computer and the paired ones, with
// their load and toolchains.
func (s *Service) Bases(ctx context.Context) any { return s.bases(context.WithoutCancel(ctx)) }

// bases asks the host first; call it with the store unlocked.
func (s *Service) bases(ctx context.Context) *BasesView {
	var local *jsonx.Object
	if s.host.LocalBase != nil {
		if l, err := s.host.LocalBase(ctx); err == nil {
			local = l
		}
	}
	lb := baseOf(local)
	if local == nil || local.Val("label") == nil {
		lb.Label = "This computer"
	}
	lb.ID, lb.State, lb.Local, lb.Slots = "", "online", true, slotsFor(lb.Cores)
	list := []*Base{lb}
	var computers []HostComputer
	if s.host.Computers != nil {
		if c, err := s.host.Computers(ctx); err == nil {
			computers = c
		}
	}
	remote := make([]*Base, len(computers))
	var wg sync.WaitGroup
	for i, c := range computers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var r *jsonx.Object
			if s.host.RemoteBase != nil {
				if v, err := s.host.RemoteBase(ctx, c.ID); err == nil {
					r = v
				}
			}
			b := baseOf(r)
			b.ID, b.Label, b.Local, b.State, b.Slots = c.ID, c.Label, false, "unknown", slotsFor(b.Cores)
			if r != nil {
				b.State = "online"
			}
			remote[i] = b
		}()
	}
	wg.Wait()
	list = append(list, remote...)
	s.mu.Lock()
	defer s.mu.Unlock()
	// Slots held by our own members right now.
	for _, op := range s.st.Ops {
		if op.State != "active" {
			continue
		}
		for _, m := range op.Members {
			if !slices.Contains(liveStates, m.State) {
				continue
			}
			for _, b := range list {
				if (m.Base != "" && (b.Label == m.Base || b.ID == m.Base)) || (m.Base == "" && b.Local) {
					b.Busy++
					break
				}
			}
		}
	}
	week := s.now() - 7*24*60*60_000
	weekCost := 0.0
	for _, o := range s.st.Ops {
		if o.StartedAt >= week {
			weekCost += o.Cost
		}
	}
	sorted := slices.Clone(s.st.Ops)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].StartedAt > sorted[j].StartedAt })
	if len(sorted) > 12 {
		sorted = sorted[:12]
	}
	ops := []basesOp{}
	for _, o := range sorted {
		where := []string{}
		for _, m := range o.Members {
			if m.Ref != "" && !slices.Contains(where, m.Base) {
				where = append(where, m.Base)
			}
		}
		ops = append(ops, basesOp{ID: o.ID, Task: cut(firstLine(o.Task), 120), State: o.State, At: o.StartedAt, Bases: where, Cost: o.Cost})
	}
	return &BasesView{Bases: list, WeekCost: round2(weekCost), Ops: ops}
}

// ── Objectives ───────────────────────────────────────────────────────

// tailBuf keeps the last max bytes written to it.
type tailBuf struct {
	mu  sync.Mutex
	b   []byte
	max int
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append([]byte(nil), t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuf) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.ToValidUTF8(string(t.b), "�")
}

// runObjective runs one objective's command in its folder; call it unlocked.
func (s *Service) runObjective(cwd string, o Objective) ObjectiveRun {
	dir := o.Dir
	if dir == "" {
		dir = "."
	}
	dir = filepath.Join(cwd, dir)
	started := time.Now()
	out := &tailBuf{max: tailMax * 2}
	c := objectiveCmd(o.Cmd)
	c.Dir = dir
	c.Env = append(os.Environ(), "CI=1")
	c.Stdout, c.Stderr = out, out
	c.WaitDelay = 2 * time.Second
	run := ObjectiveRun{Cmd: o.Cmd, Dir: o.Dir}
	finish := func(code *int, timedOut bool) ObjectiveRun {
		run.OK = code != nil && *code == 0 && !timedOut
		run.Code = code
		if timedOut {
			run.Code = nil
		}
		run.Ms = time.Since(started).Milliseconds()
		run.Tail = jsonx.TrimJS(tailOf(out.String(), tailMax))
		return run
	}
	if err := c.Start(); err != nil {
		_, _ = out.Write([]byte("\n" + err.Error()))
		code := 127
		return finish(&code, false)
	}
	var timedOut atomic.Bool
	pid := c.Process.Pid
	t := time.AfterFunc(s.opts.ObjectiveTimeout, func() {
		timedOut.Store(true)
		s.opts.Kill(pid)
	})
	_ = c.Wait()
	t.Stop()
	var code *int
	if c.ProcessState != nil {
		if ec := c.ProcessState.ExitCode(); ec >= 0 {
			code = &ec
		}
	}
	return finish(code, timedOut.Load())
}
