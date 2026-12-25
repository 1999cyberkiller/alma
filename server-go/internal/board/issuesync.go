package board

// issuesync.go is BoardService's issue part (board.ts, "Issues"): open
// issues come in as To do cards, a card reaching Done closes its issue.
// The CLI calls run outside the lock, as the promises Node awaits.

import (
	"context"
	"log"
	"sort"
	"strconv"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

type remoteHit struct {
	at     time.Time
	remote IssueRemote
	ok     bool
}

// issueText is an issue's title and body as its card has them.
func issueText(i RemoteIssue) (title, body string) {
	title = clip(trim(i.Title), titleMax)
	if title == "" {
		title = "#" + strconv.Itoa(i.Number)
	}
	return title, clip(i.Body, bodyMax)
}

func refKey(r *IssueRef) string { return IssueKey(r.Host, r.Repo, r.Number) }

// issueDir is the folder whose git remote has a board's issues: its
// project, else its folder or its workspace's.
func (s *Service) issueDir(b *Board) string {
	if b.ProjectDir != "" {
		return b.ProjectDir
	}
	dir, err := s.projectDirOf(b)
	if err != nil {
		return ""
	}
	return dir
}

// remoteOf is the repo of a board's folder (read again after remoteTTL:
// every board view asks).
func (s *Service) remoteOf(b *Board) (IssueRemote, bool) {
	dir := s.issueDir(b)
	if dir == "" {
		return IssueRemote{}, false
	}
	now := s.now()
	if hit, ok := s.remotes[dir]; ok && now.Sub(hit.at) < remoteTTL {
		return hit.remote, hit.ok
	}
	r, ok := IssueRemoteOf(dir, hostEnv())
	s.remotes[dir] = remoteHit{at: now, remote: r, ok: ok}
	return r, ok
}

// applyIssues turns a board's issue sync on (true, or { label, close }) or
// off (false).
func (s *Service) applyIssues(b *Board, v any) error {
	if v == false || v == nil {
		b.Issues = nil
		b.IssuesError = ""
		return nil
	}
	o := jsonx.NewObject()
	if v != true {
		obj, ok := jsonx.AsObject(v)
		if !ok {
			return bad("issues is true, false or { label, close }")
		}
		o = obj
	}
	label, hasLabel := o.Get("label")
	if hasLabel && label != nil {
		if _, isStr := label.(string); !isStr {
			return bad("issues.label is a label name")
		}
	}
	closeV, hasClose := o.Get("close")
	if hasClose {
		if _, isBool := closeV.(bool); !isBool {
			return bad("issues.close is true or false")
		}
	}
	var next IssueSync
	if b.Issues != nil {
		next = *b.Issues
		next.Skip = append([]int(nil), b.Issues.Skip...)
	} else {
		r, ok := s.remoteOf(b)
		if !ok {
			return &Error{400, "no_remote", noRemote}
		}
		next = IssueSync{IssueRemote: r}
	}
	if hasLabel {
		l, _ := label.(string)
		next.Label = slice16(trim(l), labelMax)
	}
	if hasClose {
		next.NoClose = closeV == false
	}
	b.Issues = &next
	return nil
}

// syncIssuesDue syncs the issues of each board whose last sync is
// IssueSyncTime old.
func (s *Service) syncIssuesDue() {
	now := s.now()
	for _, b := range s.boards {
		if b.Issues == nil || s.absent[b.ID] || s.issueBusy[b.ID] != nil {
			continue
		}
		if last, ok := s.issueRuns[b.ID]; ok && now.Sub(last) < IssueSyncTime {
			continue
		}
		s.issueSync(b.ID)
	}
}

// SyncIssues syncs a board's issues now (`astra-app board sync`, a client's
// refresh): the board as it is after.
func (s *Service) SyncIssues(idOrName string) (*jsonx.Object, error) {
	s.lock()
	s.syncProjects()
	b, err := s.findBoard(idOrName)
	if err != nil {
		s.unlock()
		return nil, err
	}
	if b.Issues == nil {
		s.unlock()
		return nil, bad(`board "` + b.Name + "\" does not sync issues; turn it on with `astra-app board set " + b.ID + " --issues on`")
	}
	id := b.ID
	done := s.issueSync(id)
	s.unlock()
	<-done
	s.lock()
	defer s.unlock()
	if b, err = s.findBoard(id); err != nil {
		return nil, err
	}
	return s.boardView(b, s.panes()), nil
}

// issueSync is one sync of a board's issues at a time: a second ask waits
// for the one running. Called with the lock held.
func (s *Service) issueSync(boardID string) chan struct{} {
	if running := s.issueBusy[boardID]; running != nil {
		return running
	}
	s.issueRuns[boardID] = s.now()
	done := make(chan struct{})
	s.issueBusy[boardID] = done
	s.goWork(func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[board] syncing issues: %v", r)
			}
			s.lock()
			delete(s.issueBusy, boardID)
			s.unlock()
			close(done)
		}()
		s.runIssueSync(boardID)
	})
	return done
}

// syncing is the board while it still syncs repo's issues (a CLI call
// takes a while). Called with the lock held.
func (s *Service) syncing(boardID string, repo IssueRemote) *Board {
	for _, b := range s.boards {
		if b.ID == boardID {
			if b.Issues != nil && !s.absent[b.ID] && b.Issues.Provider == repo.Provider && sameRepo(b.Issues.IssueRemote, repo) {
				return b
			}
			return nil
		}
	}
	return nil
}

// runIssueSync: open issues come in as To do cards (none twice); a card
// takes its issue's edits unless it was edited here; an issue closed moves
// its card to Done, one reopened brings it back; a Done card whose issue
// is still open has it closed.
func (s *Service) runIssueSync(boardID string) {
	ctx := context.Background()
	s.lock()
	var b *Board
	for _, x := range s.boards {
		if x.ID == boardID {
			b = x
		}
	}
	if b == nil || b.Issues == nil || s.absent[boardID] {
		s.unlock()
		return
	}
	sync := *b.Issues
	dir := s.issueDir(b)
	s.unlock()

	listed, e := s.issueCLI.List(ctx, sync.IssueRemote, "open", sync.Label, dir)

	s.lock()
	defer s.unlock()
	if b = s.syncing(boardID, sync.IssueRemote); b == nil {
		return
	}
	if e != "" {
		s.issueFailed(b, e, false)
		return
	}
	changed := s.takeOpenIssues(b, listed)
	open := map[int]bool{}
	for _, i := range listed {
		open[i.Number] = true
	}
	var missing []*Card
	for _, c := range s.cards {
		if c.BoardID == boardID && s.shown(c) && c.Issue != nil && !c.Issue.Closed && sameRepo(c.Issue.IssueRemote, sync.IssueRemote) && !open[c.Issue.Number] {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		sort.SliceStable(missing, func(i, j int) bool {
			a, z := s.viewed[missing[i].ID], s.viewed[missing[j].ID]
			if a != z {
				return a < z
			}
			return lessJS(missing[i].ID, missing[j].ID)
		})
		at := s.now().UnixMilli()
		numbers := make([]int, len(missing))
		for i, c := range missing {
			s.viewed[c.ID] = at
			numbers[i] = c.Issue.Number
		}
		s.unlock()
		seen, e := s.issueCLI.Check(ctx, sync.IssueRemote, numbers, dir)
		s.lock()
		if b = s.syncing(boardID, sync.IssueRemote); b == nil {
			return
		}
		if e != "" {
			s.issueFailed(b, e, changed)
			return
		}
		for _, i := range seen {
			if i.Open {
				open[i.Number] = true
			}
			changed = s.takeIssue(b, i) || changed
		}
	}
	// Done, its issue still open: closing it failed before, or was not tried.
	if !b.Issues.NoClose {
		for _, c := range append([]*Card(nil), s.cards...) {
			if c.BoardID == boardID && s.shown(c) && c.Column == "done" && c.Issue != nil && !c.Issue.Closed && open[c.Issue.Number] && sameRepo(c.Issue.IssueRemote, sync.IssueRemote) {
				s.finishIssue(c.ID)
			}
		}
	}
	if b.IssuesError != "" {
		b.IssuesError = ""
		changed = true
	}
	if changed {
		s.save()
		s.changed(boardID)
	}
}

func (s *Service) issueFailed(b *Board, e string, changed bool) {
	if b.IssuesError != e {
		b.IssuesError = e
		changed = true
	}
	if !changed {
		return
	}
	s.save()
	s.changed(b.ID)
}

// takeOpenIssues takes the open issues: new ones as To do cards, the
// oldest first; edits and reopenings for the cards there are.
func (s *Service) takeOpenIssues(b *Board, issues []RemoteIssue) bool {
	sync := b.Issues
	changed := s.dedupeIssueCards(b)
	// A card a project file no longer shows still holds its issue.
	known := map[string]bool{}
	for _, c := range s.cards {
		if c.BoardID == b.ID && c.Issue != nil {
			known[refKey(c.Issue)] = true
		}
	}
	skip := map[int]bool{}
	for _, n := range sync.Skip {
		skip[n] = true
	}
	sorted := append([]RemoteIssue(nil), issues...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Number < sorted[j].Number })
	for _, i := range sorted {
		key := IssueKey(sync.Host, sync.Repo, i.Number)
		if known[key] || skip[i.Number] {
			continue
		}
		known[key] = true
		s.addIssueCard(b, i, key)
		changed = true
	}
	for _, i := range issues {
		changed = s.takeIssue(b, i) || changed
	}
	return changed
}

func (s *Service) addIssueCard(b *Board, i RemoteIssue, key string) {
	sync := b.Issues
	id := IssueCardID(b.ID, key)
	for _, c := range s.cards {
		if c.ID == id {
			id = newID("c")
			break
		}
	}
	title, body := issueText(i)
	at := s.nowIso()
	c := &Card{
		ID: id, BoardID: b.ID, Title: title, Body: body, Column: "todo", Order: len(s.cardsOf(b.ID, "todo")),
		CreatedAt: at, UpdatedAt: at,
		Issue: &IssueRef{IssueRemote: sync.IssueRemote, Number: i.Number, URL: i.URL, Sig: IssueSig(title, body)},
	}
	s.log(c, Event{Event: "created", To: "todo", Note: "from issue #" + strconv.Itoa(i.Number)})
	s.cards = append(s.cards, c)
}

// dedupeIssueCards: one card per issue. Two teammates who linked the same
// issue to cards of their own keep the one that was started, else the
// lowest id — decided by what the project file shares, so every computer
// keeps the same. The others go, or, holding a chat or files here, keep
// them and lose the link.
func (s *Service) dedupeIssueCards(b *Board) bool {
	groups := map[string][]*Card{}
	var order []string
	for _, c := range s.cards {
		if c.BoardID != b.ID || c.Issue == nil || !s.shown(c) {
			continue
		}
		k := refKey(c.Issue)
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], c)
	}
	changed := false
	for _, k := range order {
		list := groups[k]
		if len(list) < 2 {
			continue
		}
		sort.SliceStable(list, func(i, j int) bool {
			si, sj := list[i].StartedAt == "", list[j].StartedAt == ""
			if si != sj {
				return !si
			}
			return lessJS(list[i].ID, list[j].ID)
		})
		for _, c := range list[1:] {
			changed = true
			if c.Chat != nil || len(c.Attachments) > 0 {
				c.Issue = nil
				c.UpdatedAt = s.nowIso()
				continue
			}
			var cards []*Card
			for _, x := range s.cards {
				if x != c {
					cards = append(cards, x)
				}
			}
			s.cards = cards
			s.renumber(b.ID, c.Column)
		}
	}
	return changed
}

// takeIssue is what an issue says now, for the card that stands for it;
// true when the card changed.
func (s *Service) takeIssue(b *Board, i RemoteIssue) bool {
	sync := b.Issues
	changed := false
	for _, c := range append([]*Card(nil), s.cards...) {
		if c.BoardID != b.ID || !s.shown(c) || c.Issue == nil || c.Issue.Number != i.Number || !sameRepo(c.Issue.IssueRemote, sync.IssueRemote) {
			continue
		}
		ref := *c.Issue
		if i.URL != "" && ref.URL != i.URL {
			ref.URL = i.URL
			c.Issue = &ref
			changed = true
		}
		if !i.Open {
			if ref.Closed {
				continue
			}
			ref.Closed = true
			c.Issue = &ref
			s.log(c, Event{Event: "issue", Note: "#" + strconv.Itoa(i.Number) + " was closed"})
			if c.Column != "done" {
				s.place(c, "done", -1)
				c.FinishedAt = s.nowIso()
				c.UpdatedAt = c.FinishedAt
				s.archiveChat(c)
			}
			changed = true
			continue
		}
		if ref.Closed {
			ref.Closed = false
			c.Issue = &ref
			s.log(c, Event{Event: "issue", Note: "#" + strconv.Itoa(i.Number) + " was reopened"})
			if c.Column == "done" {
				s.place(c, "todo", -1)
				c.UpdatedAt = s.nowIso()
			}
			changed = true
		}
		title, body := issueText(i)
		sig := IssueSig(title, body)
		if c.Title == title && c.Body == body {
			if ref.Sig != sig {
				ref.Sig = sig
				c.Issue = &ref
				changed = true
			}
		} else if IssueSig(c.Title, c.Body) == ref.Sig {
			// Not edited here since it last took the issue's text: it takes the new.
			c.Title, c.Body = title, body
			ref.Sig = sig
			c.Issue = &ref
			c.UpdatedAt = s.nowIso()
			changed = true
		}
	}
	return changed
}

// finishIssue: a card reached Done, so its issue gets a short summary and
// is closed (unless the board says not to). Called with the lock held.
func (s *Service) finishIssue(cardID string) {
	var c *Card
	for _, x := range s.cards {
		if x.ID == cardID {
			c = x
		}
	}
	if c == nil || c.Issue == nil || c.Issue.Closed || s.finishing[cardID] {
		return
	}
	b := s.boardOf(c)
	if b == nil || b.Issues == nil || b.Issues.NoClose || !sameRepo(c.Issue.IssueRemote, b.Issues.IssueRemote) {
		return
	}
	s.finishing[cardID] = true
	ref := *c.Issue
	summary := IssueSummary(b.Name, c.LastReply)
	dir := s.issueDir(b)
	s.goWork(func() {
		e := s.issueCLI.Close(context.Background(), ref.IssueRemote, ref.Number, summary, dir)
		s.lock()
		defer s.unlock()
		delete(s.finishing, cardID)
		var c *Card
		for _, x := range s.cards {
			if x.ID == cardID {
				c = x
			}
		}
		if c == nil || c.Issue == nil || c.Issue.Number != ref.Number || !sameRepo(c.Issue.IssueRemote, ref.IssueRemote) {
			return
		}
		n := strconv.Itoa(ref.Number)
		if e != "" {
			c.Error = &e
			s.log(c, Event{Event: "error", Note: "closing issue #" + n + ": " + e})
		} else {
			next := *c.Issue
			next.Closed = true
			c.Issue = &next
			c.Error = nil
			s.log(c, Event{Event: "issue", Note: "closed #" + n})
		}
		s.save()
		s.changed(c.BoardID)
	})
}

// CreateIssue opens an issue from a card (its title and body) and links
// the two.
func (s *Service) CreateIssue(id string) (*jsonx.Object, error) {
	s.lock()
	s.syncProjects()
	c, err := s.findCard(id)
	if err != nil {
		s.unlock()
		return nil, err
	}
	if c.Issue != nil {
		s.unlock()
		return nil, &Error{409, "exists", c.ID + " is already issue #" + strconv.Itoa(c.Issue.Number) + " (" + c.Issue.URL + ")"}
	}
	b := s.boardOf(c)
	var remote IssueRemote
	ok := false
	label := ""
	if b != nil && b.Issues != nil {
		remote, ok, label = b.Issues.IssueRemote, true, b.Issues.Label
	} else if b != nil {
		remote, ok = s.remoteOf(b)
	}
	if !ok {
		s.unlock()
		return nil, &Error{400, "no_remote", noRemote}
	}
	if s.finishing[id] {
		s.unlock()
		return nil, &Error{409, "busy", "an issue for " + c.ID + " is being opened"}
	}
	s.finishing[id] = true
	title, body, dir := c.Title, c.Body, s.issueDir(b)
	s.unlock()

	n, url, e := s.issueCLI.Create(context.Background(), remote, title, body, label, dir)

	s.lock()
	defer s.unlock()
	delete(s.finishing, id)
	if e != "" {
		return nil, &Error{400, "issue_failed", e}
	}
	if c, err = s.findCard(id); err != nil {
		return nil, err
	}
	c.Issue = &IssueRef{IssueRemote: remote, Number: n, URL: url, Sig: IssueSig(c.Title, c.Body)}
	s.log(c, Event{Event: "issue", Note: "opened #" + strconv.Itoa(n)})
	s.save()
	s.changed(c.BoardID)
	o := jsonx.NewRecord(1)
	o.Set("card", s.cardView(c, s.panes()))
	return o, nil
}

// skipIssue: a deleted card's issue, still open, is not taken again.
func skipIssue(b *Board, c *Card) {
	if b == nil || b.Issues == nil || c.Issue == nil || c.Issue.Closed || !sameRepo(c.Issue.IssueRemote, b.Issues.IssueRemote) {
		return
	}
	next := *b.Issues
	list := make([]any, 0, len(next.Skip)+1)
	for _, n := range next.Skip {
		list = append(list, float64(n))
	}
	next.Skip = skipList(append(list, float64(c.Issue.Number)))
	b.Issues = &next
}
