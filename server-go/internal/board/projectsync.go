package board

// projectsync.go is BoardService's project part (board.ts, "Projects"): a
// board's cards follow a GitHub Project's or a Gitea project board's
// statuses, both ways. The CLI calls run outside the lock, as the promises
// Node awaits.

import (
	"context"
	"log"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// itemText is an item's title and body as its card has them.
func itemText(i RemoteItem) (title, body string) {
	title = clip(trim(i.Title), titleMax)
	if title == "" {
		if i.Number != 0 {
			title = "#" + strconv.Itoa(i.Number)
		} else {
			title = "Untitled"
		}
	}
	return title, clip(i.Body, bodyMax)
}

// mapProblem is why a board's columns cannot follow a project's statuses
// (a mapping naming what the project lacks, or nothing matching); "" when
// they can.
func mapProblem(b *Board, l ProjectLink, p *RemoteProject) string {
	what := "the project"
	if l.Provider == "github" {
		field := l.Field
		if field == "" {
			field = DefaultField
		}
		what = `field "` + field + `"`
	}
	quoted := make([]string, len(p.Options))
	for i, o := range p.Options {
		quoted[i] = `"` + o.Name + `"`
	}
	names := strings.Join(quoted, ", ")
	if names == "" {
		names = "none"
	}
	for _, c := range ProjectColumns {
		if named := l.Map[c]; named != "" && OptionFor(p.Options, c, l.Map) == nil {
			return what + ` has no option "` + named + `" for ` + c + " (it has " + names + "): fix it with `astra-app board set " + b.ID + " --project-map " + c + "=<option>`"
		}
	}
	for _, c := range ProjectColumns {
		if OptionFor(p.Options, c, l.Map) != nil {
			return ""
		}
	}
	return "no option of " + what + " matches a column (it has " + names + "): map them with `astra-app board set " + b.ID + " --project-map todo=<option>,doing=<option>,done=<option>`"
}

func noProject(b *Board) *Error {
	return bad(`board "` + b.Name + "\" does not sync with a project; link one with `astra-app board set " + b.ID + " --sync-project <number>`")
}

// applyProjectSync links a board to a project ({ owner, number, repo,
// title, field, map }, or a reference such as "acme/5" or the project's
// address) or unlinks it (false). Linking another project drops the cards'
// items of the old one.
func (s *Service) applyProjectSync(b *Board, v any) error {
	drop := func() {
		for _, c := range s.cards {
			if c.BoardID == b.ID {
				c.Item = nil
			}
		}
	}
	if v == false || v == nil {
		if b.ProjectSync != nil {
			drop()
		}
		b.ProjectSync = nil
		b.ProjectSyncError = ""
		return nil
	}
	if n, isNum := v.(float64); isNum {
		v = jsString(n)
	}
	if raw, isStr := v.(string); isStr {
		ref, ok := ParseProjectRef(raw)
		if !ok {
			return bad(`"` + clip(raw, 120) + `" is not a project: give its number, owner/number, owner/repo/number or its address`)
		}
		o := jsonx.NewRecord(3)
		if ref.Owner != "" {
			o.Set("owner", ref.Owner)
		}
		if ref.Repo != "" {
			o.Set("repo", ref.Repo)
		}
		o.Set("number", float64(ref.Number))
		v = o
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return bad("projectSync is { owner, number, field, map } or false")
	}
	cur := b.ProjectSync
	var remote IssueRemote
	hasRemote := false
	if b.Issues != nil {
		remote, hasRemote = b.Issues.IssueRemote, true
	} else {
		remote, hasRemote = s.remoteOf(b)
	}
	if cur == nil && !hasRemote {
		return &Error{400, "no_remote", noRemote}
	}
	next := &ProjectLink{}
	if cur != nil {
		next.Provider, next.Host = cur.Provider, cur.Host
	} else {
		next.Provider, next.Host = remote.Provider, remote.Host
	}
	if ov := o.Val("owner"); ov != nil && ov != "" {
		name, isStr := ov.(string)
		if !isStr || !isOwner(trim(name)) {
			return bad("projectSync.owner is a user or organization name")
		}
		next.Owner = trim(name)
	} else if cur != nil {
		next.Owner = cur.Owner
	} else {
		next.Owner = strings.Split(remote.Repo, "/")[0]
	}
	if cur != nil {
		next.Number = cur.Number
	}
	if o.Has("number") {
		n := jsonx.ToNumber(o.Val("number"))
		if n != n || n <= 0 || n != float64(int64(n)) || n > 1<<53 {
			return bad("projectSync.number is the project's number")
		}
		next.Number = int(n)
	}
	if next.Number == 0 {
		return bad("projectSync.number is the project's number")
	}
	var repo any
	if o.Has("repo") {
		repo = o.Val("repo")
	} else if cur != nil && cur.Owner == next.Owner && cur.Number == next.Number && cur.Repo != "" {
		repo = cur.Repo
	}
	if repo != nil && repo != "" {
		r, isStr := repo.(string)
		if !isStr || !isOwnerRepo(r) {
			return bad("projectSync.repo is owner/repo")
		}
		if next.Provider == "gitea" {
			next.Repo = r
		}
	}
	same := sameProject(cur, next)
	var title any
	if o.Has("title") {
		title = o.Val("title")
	} else if same {
		title = cur.Title
	}
	if t, isStr := title.(string); isStr && trim(t) != "" {
		next.Title = clip(trim(t), 200)
	}
	var field any
	if o.Has("field") {
		field = o.Val("field")
	} else if cur != nil && cur.Field != "" {
		field = cur.Field
	}
	if field != nil {
		f, isStr := field.(string)
		if !isStr {
			return bad("projectSync.field is the name of a single-select field")
		}
		if trim(f) != "" && next.Provider == "github" {
			next.Field = clip(trim(f), 100)
		}
	}
	m := map[string]string{}
	if cur != nil {
		for k, x := range cur.Map {
			m[k] = x
		}
	}
	if mv, has := o.Get("map"); has && mv == nil {
		m = map[string]string{}
	} else if has {
		mo, isObj := jsonx.AsObject(mv)
		if !isObj {
			return bad("projectSync.map is { todo, doing, review, done } option names")
		}
		for _, k := range mo.Keys() {
			if colIn(ProjectColumns, k) < 0 {
				return bad(`projectSync.map has no column "` + clip(k, 40) + `": columns are ` + strings.Join(ProjectColumns, ", "))
			}
			x := mo.Val(k)
			if xs, isStr := x.(string); x == nil || (isStr && xs == "") {
				delete(m, k)
			} else if isStr && trim(xs) != "" {
				m[k] = clip(trim(xs), 100)
			} else {
				return bad("projectSync.map." + k + " is an option name")
			}
		}
	}
	if len(m) > 0 {
		next.Map = m
	}
	if same && len(cur.Skip) > 0 {
		next.Skip = cur.Skip
	}
	if cur != nil && !same {
		drop()
	}
	if !same || !sameLink(cur, next) {
		b.ProjectSyncError = ""
	}
	b.ProjectSync = next
	return nil
}

func colIn(list []string, k string) int {
	for i, x := range list {
		if x == k {
			return i
		}
	}
	return -1
}

// skipItem: a deleted card's item is not taken again.
func skipItem(b *Board, c *Card) {
	if b == nil || b.ProjectSync == nil || c.Item == nil {
		return
	}
	next := *b.ProjectSync
	next.Skip = itemSkip(append(append([]string(nil), next.Skip...), c.Item.ID))
	b.ProjectSync = &next
}

// projectsDue syncs the project of each board whose last project sync is
// IssueSyncTime old.
func (s *Service) projectsDue() {
	now := s.now()
	for _, b := range s.boards {
		if b.ProjectSync == nil || s.absent[b.ID] || s.projectBusy[b.ID] != nil {
			continue
		}
		if last, ok := s.projectRuns[b.ID]; ok && now.Sub(last) < IssueSyncTime {
			continue
		}
		s.projectRun(b.ID)
	}
}

// SyncWithProject syncs a board with its project now (`astra-app board sync`, a
// client's refresh): the board as it is after.
func (s *Service) SyncWithProject(idOrName string) (*jsonx.Object, error) {
	s.lock()
	s.syncProjects()
	b, err := s.findBoard(idOrName)
	if err != nil {
		s.unlock()
		return nil, err
	}
	if b.ProjectSync == nil {
		s.unlock()
		return nil, noProject(b)
	}
	id := b.ID
	done := s.projectRun(id)
	s.unlock()
	<-done
	// A card moved while it ran is sent by the run after.
	s.lock()
	for s.projectBusy[id] != nil {
		running := s.projectBusy[id]
		s.unlock()
		<-running
		s.lock()
	}
	defer s.unlock()
	if b, err = s.findBoard(id); err != nil {
		return nil, err
	}
	return s.boardView(b, s.panes()), nil
}

// projectRun is one project sync per board at a time; an ask while one
// runs runs once more after it. Called with the lock held.
func (s *Service) projectRun(boardID string) chan struct{} {
	if running := s.projectBusy[boardID]; running != nil {
		s.projectAgain[boardID] = true
		return running
	}
	s.projectRuns[boardID] = s.now()
	done := make(chan struct{})
	s.projectBusy[boardID] = done
	s.goWork(func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[board] syncing a project: %v", r)
			}
			s.lock()
			delete(s.projectBusy, boardID)
			if s.projectAgain[boardID] {
				delete(s.projectAgain, boardID)
				s.projectRun(boardID)
			}
			s.unlock()
			close(done)
		}()
		s.runProjectSync(boardID)
	})
	return done
}

// linked is the board while it is still linked to l's project (a CLI call
// takes a while). Called with the lock held.
func (s *Service) linked(boardID string, l *ProjectLink) *Board {
	for _, b := range s.boards {
		if b.ID == boardID {
			if !s.absent[b.ID] && sameProject(b.ProjectSync, l) {
				return b
			}
			return nil
		}
	}
	return nil
}

type projectPush struct {
	cardID, itemID string
	option         ProjectOption
}

// runProjectSync: the project's items come in as cards (an issue's is the
// card issue sync makes for it, never a second); each card and its item
// then agree on a column (ReconcileItem): an item moved there moves its
// card, a card moved here sets its item's status. A card whose item left
// the project keeps its place and loses the link.
func (s *Service) runProjectSync(boardID string) {
	ctx := context.Background()
	s.lock()
	var b *Board
	for _, x := range s.boards {
		if x.ID == boardID {
			b = x
		}
	}
	if b == nil || b.ProjectSync == nil || s.absent[boardID] {
		s.unlock()
		return
	}
	link := *b.ProjectSync
	dir := s.issueDir(b)
	s.unlock()

	project, e := s.projectCLI.Read(ctx, link, dir, true)

	s.lock()
	defer s.unlock()
	if b = s.linked(boardID, &link); b == nil {
		return
	}
	if e != "" {
		s.projectFailed(b, e)
		return
	}
	if unmatched := mapProblem(b, link, project); unmatched != "" {
		s.projectFailed(b, unmatched)
		return
	}
	changed := s.dedupeIssueCards(b)
	var pushes []projectPush
	seen := map[string]bool{}
	skip := map[string]bool{}
	for _, id := range link.Skip {
		skip[id] = true
	}
	func() {
		s.fromProject = true
		defer func() { s.fromProject = false }()
		for _, item := range project.Items {
			if seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			c, hidden := s.itemCard(b, &link, item)
			// A card a project file no longer shows still holds its item.
			if hidden {
				continue
			}
			if c == nil {
				if skip[item.ID] {
					continue
				}
				s.addItemCard(b, &link, item, project)
				changed = true
				continue
			}
			if c.Item == nil || c.Item.ID != item.ID {
				c.Item = &ItemRef{ID: item.ID}
				changed = true
			}
			if key := itemKey(link.Host, item); key != "" && item.Kind == "issue" && c.Issue == nil {
				c.Issue = &IssueRef{IssueRemote: IssueRemote{Provider: link.Provider, Host: link.Host, Repo: item.Repo}, Number: item.Number, URL: item.URL, Sig: IssueSig(c.Title, c.Body), Closed: item.Closed}
				changed = true
			}
			changed = s.takeItemText(c, item) || changed
			ref := *c.Item
			r := ReconcileItem(c.Column, ref, item, project.Options, link.Map)
			status := item.Status
			switch r.Act {
			case "push":
				pushes = append(pushes, projectPush{c.ID, item.ID, r.Option})
				continue
			case "hold":
				continue
			case "move":
				was := c.Column
				s.place(c, r.Column, -1)
				c.UpdatedAt = s.nowIso()
				s.log(c, Event{Event: "project", Note: "its item moved to " + status})
				if r.Column == "done" && was != "done" {
					c.FinishedAt = c.UpdatedAt
					s.archiveChat(c)
				}
				changed = true
			}
			if ref.Status == nil || *ref.Status != status {
				next := *c.Item
				next.Status = &status
				c.Item = &next
				changed = true
			}
		}
		// Gone from the project (removed there, or archived): the card stays, unlinked.
		if project.Complete {
			for _, c := range s.cards {
				if c.BoardID != boardID || !s.shown(c) || c.Item == nil || seen[c.Item.ID] {
					continue
				}
				c.Item = nil
				s.log(c, Event{Event: "project", Note: "its item left the project"})
				changed = true
			}
		}
	}()
	if b.ProjectSyncError != "" {
		b.ProjectSyncError = ""
		changed = true
	}
	if changed {
		s.save()
		s.changed(boardID)
	}
	for _, p := range pushes {
		s.unlock()
		e := s.projectCLI.Move(ctx, link, project, p.itemID, p.option, dir)
		s.lock()
		if b = s.linked(boardID, &link); b == nil {
			return
		}
		if e != "" {
			s.projectFailed(b, e)
			return
		}
		var c *Card
		for _, x := range s.cards {
			if x.ID == p.cardID && x.Item != nil && x.Item.ID == p.itemID {
				c = x
				break
			}
		}
		// Moved again since: the next run sends that.
		if c == nil {
			continue
		}
		now := ""
		if o := OptionFor(project.Options, c.Column, link.Map); o != nil {
			now = o.Name
		}
		if StatusNorm(now) != StatusNorm(p.option.Name) {
			continue
		}
		next := *c.Item
		name := p.option.Name
		next.Status = &name
		c.Item = &next
		s.log(c, Event{Event: "project", Note: "set its item to " + name})
		s.save()
		s.changed(boardID)
	}
}

func (s *Service) projectFailed(b *Board, e string) {
	if b.ProjectSyncError == e {
		return
	}
	b.ProjectSyncError = e
	s.save()
	s.changed(b.ID)
}

// itemCard is the card of an item: the one linked to it, else its issue's
// card, else the card its id would make; hidden when that card is out of
// its project file.
func (s *Service) itemCard(b *Board, l *ProjectLink, item RemoteItem) (*Card, bool) {
	pick := func(c *Card) (*Card, bool) {
		if !s.shown(c) {
			return nil, true
		}
		return c, false
	}
	var mine []*Card
	for _, c := range s.cards {
		if c.BoardID == b.ID {
			mine = append(mine, c)
		}
	}
	for _, c := range mine {
		if c.Item != nil && c.Item.ID == item.ID {
			return pick(c)
		}
	}
	key := itemKey(l.Host, item)
	if key != "" && item.Kind == "issue" {
		var best *Card
		for _, c := range mine {
			if c.Issue == nil || refKey(c.Issue) != key {
				continue
			}
			// Cards with no item first, then the lowest id.
			if best == nil || (c.Item == nil && best.Item != nil) || ((c.Item == nil) == (best.Item == nil) && lessJS(c.ID, best.ID)) {
				best = c
			}
		}
		if best != nil {
			return pick(best)
		}
	}
	k := key
	if k == "" {
		k = draftKey(item.ID)
	}
	id := IssueCardID(b.ID, k)
	for _, c := range mine {
		if c.ID == id && c.Item == nil {
			return pick(c)
		}
	}
	return nil, false
}

func (s *Service) addItemCard(b *Board, l *ProjectLink, item RemoteItem, project *RemoteProject) {
	key := itemKey(l.Host, item)
	k := key
	if k == "" {
		k = draftKey(item.ID)
	}
	id := IssueCardID(b.ID, k)
	for _, c := range s.cards {
		if c.ID == id {
			id = newID("c")
			break
		}
	}
	title, body := itemText(item)
	column := ColumnFor(project.Options, item.Status, l.Map)
	if column == "" {
		column = "todo"
	}
	at := s.nowIso()
	status := item.Status
	c := &Card{
		ID: id, BoardID: b.ID, Title: title, Body: body, Column: column, Order: len(s.cardsOf(b.ID, column)),
		CreatedAt: at, UpdatedAt: at,
		Item: &ItemRef{ID: item.ID, Status: &status, Sig: IssueSig(title, body)},
	}
	if column == "done" {
		c.FinishedAt = at
	}
	if key != "" && item.Kind == "issue" {
		c.Issue = &IssueRef{IssueRemote: IssueRemote{Provider: l.Provider, Host: l.Host, Repo: item.Repo}, Number: item.Number, URL: item.URL, Sig: IssueSig(title, body), Closed: item.Closed}
	}
	from := "a draft"
	if item.Number != 0 {
		from = item.Repo + "#" + strconv.Itoa(item.Number)
	}
	s.log(c, Event{Event: "created", To: column, Note: "from project item " + from})
	s.cards = append(s.cards, c)
}

// takeItemText is an item's title and body, for its card unless the card
// was edited here since it last took them; true when the card changed.
func (s *Service) takeItemText(c *Card, item RemoteItem) bool {
	title, body := itemText(item)
	sig := IssueSig(title, body)
	ref := *c.Item
	if c.Title == title && c.Body == body {
		if ref.Sig == sig {
			return false
		}
		ref.Sig = sig
		c.Item = &ref
		return true
	}
	if ref.Sig == "" || ref.Sig == sig || IssueSig(c.Title, c.Body) != ref.Sig {
		return false
	}
	c.Title, c.Body = title, body
	ref.Sig = sig
	c.Item = &ref
	c.UpdatedAt = s.nowIso()
	return true
}

// ListProjects is the projects a board can follow: its repo owner's (or
// owner's).
func (s *Service) ListProjects(idOrName string, owner any) (*jsonx.Object, error) {
	s.lock()
	s.syncProjects()
	b, err := s.findBoard(idOrName)
	if err != nil {
		s.unlock()
		return nil, err
	}
	var remote IssueRemote
	ok := false
	if b.Issues != nil {
		remote, ok = b.Issues.IssueRemote, true
	} else {
		remote, ok = s.remoteOf(b)
	}
	if !ok {
		s.unlock()
		return nil, &Error{400, "no_remote", noRemote}
	}
	who := strings.Split(remote.Repo, "/")[0]
	if o, isStr := owner.(string); isStr && trim(o) != "" {
		who = trim(o)
	}
	if !isOwner(who) {
		s.unlock()
		return nil, bad("owner is a user or organization name")
	}
	dir := s.issueDir(b)
	s.unlock()
	list, e := s.projectCLI.List(context.Background(), remote, who, dir)
	if e != "" {
		return nil, &Error{400, "project_failed", e}
	}
	out := make([]any, len(list))
	for i, p := range list {
		out[i] = p.json()
	}
	o := jsonx.NewRecord(1)
	o.Set("projects", out)
	return o, nil
}

// AddToProject puts a card in its board's project at its column's status:
// as its issue when it has one, else as a draft (GitHub) or, on Gitea,
// which has no drafts, as an issue opened for it first.
func (s *Service) AddToProject(id string) (*jsonx.Object, error) {
	ctx := context.Background()
	s.lock()
	s.syncProjects()
	c, err := s.findCard(id)
	if err != nil {
		s.unlock()
		return nil, err
	}
	b := s.boardOf(c)
	if b == nil || b.ProjectSync == nil {
		s.unlock()
		if b == nil {
			return nil, &Error{404, "not_found", "no board for card " + id}
		}
		return nil, noProject(b)
	}
	link := *b.ProjectSync
	if c.Item != nil {
		s.unlock()
		return nil, &Error{409, "exists", c.ID + " is already in the project"}
	}
	needIssue := c.Issue == nil && link.Provider == "gitea"
	s.unlock()
	if needIssue {
		if _, err := s.CreateIssue(id); err != nil {
			return nil, err
		}
	}
	s.lock()
	if c, err = s.findCard(id); err != nil {
		s.unlock()
		return nil, err
	}
	if s.finishing[id] {
		s.unlock()
		return nil, &Error{409, "busy", c.ID + " is being added"}
	}
	s.finishing[id] = true
	dir := s.issueDir(b)
	s.unlock()
	defer func() {
		s.lock()
		delete(s.finishing, id)
		s.unlock()
	}()

	project, e := s.projectCLI.Read(ctx, link, dir, false)
	if e != "" {
		return nil, &Error{400, "project_failed", e}
	}
	s.lock()
	if c, err = s.findCard(id); err != nil {
		s.unlock()
		return nil, err
	}
	option := OptionFor(project.Options, c.Column, link.Map)
	what := ItemContent{Title: c.Title, Body: c.Body}
	if i := c.Issue; i != nil {
		what.URL, what.Repo, what.Number = i.URL, i.Repo, i.Number
		if what.URL == "" {
			what.URL = "https://" + i.Host + "/" + i.Repo + "/issues/" + strconv.Itoa(i.Number)
		}
	}
	s.unlock()

	itemID, e := s.projectCLI.Add(ctx, link, project, what, option, dir)
	if e != "" {
		return nil, &Error{400, "project_failed", e}
	}
	s.lock()
	defer s.unlock()
	if c, err = s.findCard(id); err != nil {
		return nil, err
	}
	ref := &ItemRef{ID: itemID, Sig: IssueSig(c.Title, c.Body)}
	note := "added to the project"
	if option != nil {
		name := option.Name
		ref.Status = &name
		note = "added to the project as " + name
	}
	c.Item = ref
	s.log(c, Event{Event: "project", Note: note})
	s.save()
	s.changed(c.BoardID)
	o := jsonx.NewRecord(1)
	o.Set("card", s.cardView(c, s.panes()))
	return o, nil
}
