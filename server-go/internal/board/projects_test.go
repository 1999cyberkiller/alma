package board

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// projects.test.ts checks the same vectors.

func opts(names ...string) []ProjectOption {
	out := make([]ProjectOption, len(names))
	for i, n := range names {
		out[i] = ProjectOption{ID: "o" + strconv.Itoa(i+1), Name: n}
	}
	return out
}

func optName(o *ProjectOption) string {
	if o == nil {
		return "<nil>"
	}
	return o.Name
}

func sp(s string) *string { return &s }

func TestProjectColumnsAndStatuses(t *testing.T) {
	std := opts("Todo", "In Progress", "Done")
	// The default names, case and spacing aside.
	eq(t, optName(OptionFor(std, "todo", nil)), "Todo")
	eq(t, optName(OptionFor(opts("to-do", "in_progress", "DONE"), "doing", nil)), "in_progress")
	eq(t, optName(OptionFor(opts("To Do"), "todo", nil)), "To Do")
	// Review takes In progress's option when the project has no review status.
	eq(t, optName(OptionFor(std, "review", nil)), "In Progress")
	eq(t, optName(OptionFor(opts("Todo", "In Progress", "In Review", "Done"), "review", nil)), "In Review")
	eq(t, ColumnFor(std, "in progress", nil), "doing")
	eq(t, ColumnFor(std, "Backlog", nil), "")
	eq(t, ColumnFor(std, "", nil), "")

	// The board's own names over the defaults.
	o := opts("Backlog", "Building", "QA", "Shipped")
	m := map[string]string{"todo": "backlog", "doing": "Building", "review": "QA", "done": "Shipped"}
	eq(t, optName(OptionFor(o, "todo", nil)), "<nil>")
	eq(t, OptionFor(o, "todo", m).ID, "o1")
	eq(t, ColumnFor(o, "qa", m), "review")
	eq(t, optName(OptionFor(o, "done", map[string]string{"done": "Gone"})), "<nil>")
}

func TestProjectReconcile(t *testing.T) {
	std := opts("Todo", "In Progress", "Done")
	base := ItemRef{Status: sp("Todo")}
	moved := func(at string) ItemRef { r := base; r.MovedAt = at; return r }
	check := func(got Reconcile, want Reconcile) {
		t.Helper()
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
	// Only the item moved.
	check(ReconcileItem("todo", base, RemoteItem{Status: "Done"}, std, nil), Reconcile{Act: "move", Column: "done"})
	// Only the card moved.
	check(ReconcileItem("done", moved("2026-12-11T10:00:00Z"), RemoteItem{Status: "Todo", StatusAt: "2026-12-11T11:00:00Z"}, std, nil), Reconcile{Act: "push", Option: std[2]})
	// Both: the later wins.
	check(ReconcileItem("done", moved("2026-12-11T10:00:00Z"), RemoteItem{Status: "In Progress", StatusAt: "2026-12-11T11:00:00Z"}, std, nil), Reconcile{Act: "move", Column: "doing"})
	check(ReconcileItem("done", moved("2026-12-11T12:00:00Z"), RemoteItem{Status: "In Progress", StatusAt: "2026-12-11T11:00:00Z"}, std, nil), Reconcile{Act: "push", Option: std[2]})
	// Gitea keeps no time for a move: the card's wins.
	check(ReconcileItem("done", moved("2026-12-11T12:00:00Z"), RemoteItem{Status: "In Progress"}, std, nil), Reconcile{Act: "push", Option: std[2]})
	// Never agreed, never moved here: the item's.
	check(ReconcileItem("review", ItemRef{}, RemoteItem{Status: "Done", StatusAt: "2026-12-11T11:00:00Z"}, std, nil), Reconcile{Act: "move", Column: "done"})
	// Same status (review shares In Progress): nothing to do.
	check(ReconcileItem("review", base, RemoteItem{Status: "In Progress"}, std, nil), Reconcile{Act: "same"})
	// A status no column stands for: the card stays.
	check(ReconcileItem("todo", base, RemoteItem{Status: "Backlog"}, std, nil), Reconcile{Act: "keep"})
	// An item with no status, a card never moved: the card stays.
	check(ReconcileItem("todo", ItemRef{}, RemoteItem{}, std, nil), Reconcile{Act: "keep"})
	check(ReconcileItem("todo", ItemRef{Status: sp("")}, RemoteItem{}, std, nil), Reconcile{Act: "keep"})
	check(ReconcileItem("doing", ItemRef{Status: sp(""), MovedAt: "2026-12-11T12:00:00Z"}, RemoteItem{}, std, nil), Reconcile{Act: "push", Option: std[1]})
	// A column no option stands for: nothing to send.
	check(ReconcileItem("doing", moved("2026-12-11T12:00:00Z"), RemoteItem{Status: "Todo"}, opts("Todo", "Done"), nil), Reconcile{Act: "hold"})
}

func TestProjectRefs(t *testing.T) {
	for raw, want := range map[string]ProjectRef{
		"5":           {Number: 5},
		"#5":          {Number: 5},
		"acme/12":     {Owner: "acme", Number: 12},
		"team/tool/3": {Owner: "team", Repo: "team/tool", Number: 3},
		"https://github.com/orgs/acme/projects/7/views/2":    {Owner: "acme", Number: 7},
		"https://github.com/users/me/projects/1":             {Owner: "me", Number: 1},
		"https://gitea.example.com/team/-/projects/4":        {Owner: "team", Number: 4},
		"https://gitea.example.com/team/tool/projects/9?q=1": {Owner: "team", Repo: "team/tool", Number: 9},
	} {
		got, ok := ParseProjectRef(raw)
		if !ok || got != want {
			t.Fatalf("%q: got %+v %v, want %+v", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"", "x", "0", "acme/", "a/b/c/4", "https://github.com/acme"} {
		if got, ok := ParseProjectRef(raw); ok {
			t.Fatalf("%q: got %+v", raw, got)
		}
	}
}

func TestProjectLinksAndRefs(t *testing.T) {
	l := ProjectLinkFrom(parseJSON(t, `{"provider":"github","host":"GitHub.com","owner":"acme","number":5,"repo":"acme/app","field":" Stage ","map":{"todo":"Backlog","bogus":"x","done":""},"skip":["b","a","a",3]}`))
	eq(t, jsonx.MarshalString(l.json()), `{"provider":"github","host":"github.com","owner":"acme","number":5,"field":"Stage","map":{"todo":"Backlog"},"skip":["a","b"]}`)
	l = ProjectLinkFrom(parseJSON(t, `{"provider":"gitea","host":"g.example.com","owner":"team","repo":"team/tool","number":2,"field":"x"}`))
	eq(t, jsonx.MarshalString(l.json()), `{"provider":"gitea","host":"g.example.com","owner":"team","number":2,"repo":"team/tool"}`)
	eq(t, ProjectLinkFrom(parseJSON(t, `{"provider":"gitlab","host":"x","owner":"a","number":1}`)) == nil, true)
	eq(t, ProjectLinkFrom(parseJSON(t, `{"provider":"github","host":"x","owner":"a/b","number":1}`)) == nil, true)
	r := ItemRefFrom(parseJSON(t, `{"id":"PVTI_1","status":"Done","movedAt":"nope","sig":"abc"}`))
	eq(t, jsonx.MarshalString(r.json()), `{"id":"PVTI_1","status":"Done","sig":"abc"}`)
	eq(t, ItemRefFrom(parseJSON(t, `{"id":""}`)) == nil, true)
	// A draft has its own card id.
	eq(t, IssueCardID("b_abc123", draftKey("PVTI_lADOA")), IssueCardID("b_abc123", "item:PVTI_lADOA"))
}

func TestProjectProblems(t *testing.T) {
	who := projectWho{Host: "github.com", Owner: "acme", Number: 5}
	r := CLIResult{
		Code:   1,
		Stdout: `{"errors":[{"type":"INSUFFICIENT_SCOPES","message":"Your token has not been granted the required scopes to execute this query. The 'id' field requires one of the following scopes: ['read:project'], but your token has only been granted the: ['gist', 'read:org', 'repo'] scopes."}]}`,
		Stderr: "gh: Your token has not been granted the required scopes to execute this query.",
	}
	eq(t, ProjectProblem("gh", who, "api graphql", r), "`gh` may not use GitHub Projects yet: run `gh auth refresh -s project`")
	ghe := projectWho{Host: "ghe.corp.com", Owner: "acme", Number: 5}
	eq(t, ProjectProblem("gh", ghe, "api graphql", CLIResult{Code: 1, Stderr: "error: your authentication token is missing required scopes [read:project]"}), "`gh` may not use GitHub Projects yet: run `gh auth refresh -s project --hostname ghe.corp.com`")
	// The rest as issue sync says it.
	eq(t, ProjectProblem("gh", who, "api graphql", CLIResult{Code: 4, Stderr: "To get started with GitHub CLI, please run:  gh auth login"}), "`gh` is not logged in to github.com: run `gh auth login --hostname github.com`")
	if got := ProjectProblem("gh", who, "api graphql", CLIResult{Code: -1, Missing: true}); !strings.Contains(got, "not installed") {
		t.Fatal(got)
	}
	eq(t, ProjectProblem("gh", who, "api graphql", CLIResult{Code: 1, Stderr: "gh: Could not resolve to a ProjectV2 with the number 5."}), "acme has no GitHub project 5")
	eq(t, ProjectProblem("gt", projectWho{Host: "g.example.com", Owner: "team", Number: 2}, "api", CLIResult{Code: 1, Stdout: `{"message":"Not Found"}`, Stderr: "HTTP 404"}), "g.example.com has no project 2 for team (project boards need Gitea 28 or newer)")
}

// fakeGitHub is gh as GitHub answers a Project (v2) and its repo's issues:
// every call made.
type fakeGitHub struct {
	mu      sync.Mutex
	options []ProjectOption
	order   []string
	items   map[string]*ghItem
	issues  map[int][2]string
	calls   []ghCall
	fail    *CLIResult
	n       int
}

type ghItem struct {
	kind, title, body string
	number            int
	status, statusAt  string
	closed            bool
}

type ghCall struct {
	args cliCall
	vars map[string]string
}

func newFakeGitHub() *fakeGitHub {
	return &fakeGitHub{options: opts("Todo", "In Progress", "Done"), items: map[string]*ghItem{}, issues: map[int][2]string{}}
}

func (g *fakeGitHub) add(i ghItem) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	id := "PVTI_" + strconv.Itoa(g.n)
	g.items[id] = &i
	g.order = append(g.order, id)
	return id
}

func (g *fakeGitHub) item(id string) ghItem {
	g.mu.Lock()
	defer g.mu.Unlock()
	return *g.items[id]
}

func (g *fakeGitHub) set(id, status string, at time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.items[id].status = status
	g.items[id].statusAt = at.UTC().Format("2006-01-02T15:04:05.000Z")
}

func (g *fakeGitHub) retitle(id, title string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.items[id].title = title
}

func (g *fakeGitHub) clear() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.items, g.order = map[string]*ghItem{}, nil
}

func (g *fakeGitHub) failWith(r *CLIResult) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fail = r
}

func (g *fakeGitHub) moves() []ghCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []ghCall
	for _, c := range g.calls {
		if strings.Contains(c.vars["query"], "updateProjectV2ItemFieldValue") {
			out = append(out, c)
		}
	}
	return out
}

func gqlOK(data any) CLIResult {
	raw, _ := json.Marshal(map[string]any{"data": data})
	return CLIResult{Stdout: string(raw)}
}

func (g *fakeGitHub) run(_ context.Context, cmd string, args []string, _ string) CLIResult {
	g.mu.Lock()
	defer g.mu.Unlock()
	vars := map[string]string{}
	for i := 0; i < len(args); i++ {
		if (args[i] == "-f" || args[i] == "-F") && i+1 < len(args) {
			i++
			k, v, _ := strings.Cut(args[i], "=")
			vars[k] = v
		}
	}
	g.calls = append(g.calls, ghCall{append(cliCall{cmd}, args...), vars})
	if g.fail != nil {
		return *g.fail
	}
	argOf := func(flag string) string {
		if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
			return args[i+1]
		}
		return ""
	}
	if args[0] == "issue" && args[1] == "create" {
		n := 0
		for k := range g.issues {
			n = max(n, k)
		}
		n++
		g.issues[n] = [2]string{argOf("--title"), argOf("--body")}
		return CLIResult{Stdout: "https://github.com/acme/app/issues/" + strconv.Itoa(n) + "\n"}
	}
	if args[0] == "issue" && args[1] == "list" {
		out := []any{}
		for n, i := range g.issues {
			out = append(out, map[string]any{"number": n, "title": i[0], "body": i[1], "url": "https://github.com/acme/app/issues/" + strconv.Itoa(n), "state": "OPEN"})
		}
		return ghOK(out)
	}
	if args[0] != "api" || args[1] != "graphql" {
		return CLIResult{Code: 1, Stderr: "unknown " + strings.Join(args, " ")}
	}
	q := vars["query"]
	switch {
	case strings.Contains(q, "projectsV2("):
		return gqlOK(map[string]any{"repositoryOwner": map[string]any{"projectsV2": map[string]any{"nodes": []any{map[string]any{"number": 5, "title": "Roadmap", "url": "https://github.com/orgs/acme/projects/5", "closed": false}}}}})
	case strings.Contains(q, "updateProjectV2ItemFieldValue"):
		i := g.items[vars["item"]]
		for _, o := range g.options {
			if o.ID == vars["option"] {
				i.status = o.Name
			}
		}
		i.statusAt = time.Now().UTC().Format(time.RFC3339Nano)
		return gqlOK(map[string]any{"updateProjectV2ItemFieldValue": map[string]any{"projectV2Item": map[string]any{"id": vars["item"]}}})
	case strings.Contains(q, "resource(url"):
		parts := strings.Split(vars["url"], "/")
		return gqlOK(map[string]any{"resource": map[string]any{"__typename": "Issue", "id": "I_" + parts[len(parts)-1]}})
	case strings.Contains(q, "addProjectV2ItemById"):
		num, _ := strconv.Atoi(vars["content"][2:])
		g.n++
		id := "PVTI_" + strconv.Itoa(g.n)
		g.items[id] = &ghItem{kind: "issue", number: num, title: g.issues[num][0]}
		g.order = append(g.order, id)
		return gqlOK(map[string]any{"addProjectV2ItemById": map[string]any{"item": map[string]any{"id": id}}})
	case strings.Contains(q, "addProjectV2DraftIssue"):
		g.n++
		id := "PVTI_" + strconv.Itoa(g.n)
		g.items[id] = &ghItem{kind: "draft", title: vars["title"], body: vars["body"]}
		g.order = append(g.order, id)
		return gqlOK(map[string]any{"addProjectV2DraftIssue": map[string]any{"projectItem": map[string]any{"id": id}}})
	case strings.Contains(q, "projectV2(number"):
		if vars["number"] != "5" {
			return CLIResult{Code: 1, Stdout: `{"errors":[{"type":"NOT_FOUND"}]}`, Stderr: "gh: Could not resolve to a ProjectV2 with the number " + vars["number"] + "."}
		}
		var field any
		if vars["field"] == "Status" {
			options := []any{}
			for _, o := range g.options {
				options = append(options, map[string]any{"id": o.ID, "name": o.Name})
			}
			field = map[string]any{"__typename": "ProjectV2SingleSelectField", "id": "F_status", "name": "Status", "options": options}
		}
		p := map[string]any{"id": "PVT_5", "title": "Roadmap", "url": "https://github.com/orgs/acme/projects/5", "closed": false, "field": field}
		if vars["items"] == "true" {
			nodes := []any{}
			for _, id := range g.order {
				if i := g.items[id]; i != nil {
					nodes = append(nodes, g.node(id, i))
				}
			}
			p["items"] = map[string]any{"pageInfo": map[string]any{"hasNextPage": false, "endCursor": nil}, "nodes": nodes}
		}
		return gqlOK(map[string]any{"repositoryOwner": map[string]any{"projectV2": p}})
	}
	return CLIResult{Code: 1, Stderr: "unknown query"}
}

func (g *fakeGitHub) node(id string, i *ghItem) map[string]any {
	var value any
	if i.status != "" {
		at := i.statusAt
		if at == "" {
			at = "2026-01-01T00:00:00Z"
		}
		option := ""
		for _, o := range g.options {
			if o.Name == i.status {
				option = o.ID
			}
		}
		value = map[string]any{"name": i.status, "optionId": option, "updatedAt": at}
	}
	var content map[string]any
	if i.kind == "draft" {
		content = map[string]any{"__typename": "DraftIssue", "title": i.title, "body": i.body}
	} else {
		typename, path := "Issue", "issues"
		if i.kind == "pr" {
			typename, path = "PullRequest", "pull"
		}
		state := "OPEN"
		if i.closed {
			state = "CLOSED"
		}
		content = map[string]any{"__typename": typename, "number": i.number, "title": i.title, "body": i.body, "url": "https://github.com/acme/app/" + path + "/" + strconv.Itoa(i.number), "state": state, "repository": map[string]any{"nameWithOwner": "acme/app"}}
	}
	kind := map[string]string{"draft": "DRAFT_ISSUE", "pr": "PULL_REQUEST", "issue": "ISSUE"}[i.kind]
	return map[string]any{"id": id, "type": kind, "isArchived": false, "fieldValueByName": value, "content": content}
}

func TestProjectCLIGitHub(t *testing.T) {
	gh := newFakeGitHub()
	gh.add(ghItem{kind: "issue", number: 3, title: "Crash", body: "x", status: "In Progress", statusAt: "2026-12-11T01:00:00Z"})
	gh.add(ghItem{kind: "draft", title: "Idea"})
	cli := NewProjectCLI(gh.run, NewIssueCLI(gh.run))
	ctx := context.Background()
	p, e := cli.Read(ctx, ProjectLink{Provider: "github", Host: "github.com", Owner: "acme", Number: 5}, "", true)
	eq(t, e, "")
	eq(t, p.ID, "PVT_5")
	eq(t, p.FieldID, "F_status")
	eq(t, p.Complete, true)
	eq(t, len(p.Items), 2)
	eq(t, p.Items[0], RemoteItem{ID: "PVTI_1", Kind: "issue", Title: "Crash", Body: "x", URL: "https://github.com/acme/app/issues/3", Repo: "acme/app", Number: 3, Status: "In Progress", StatusAt: "2026-12-11T01:00:00Z"})
	eq(t, p.Items[1], RemoteItem{ID: "PVTI_2", Kind: "draft", Title: "Idea"})
	args := []string(gh.calls[0].args)
	eqList(t, args[:5], "gh", "api", "graphql", "--hostname", "github.com")
	eq(t, args[slices.Index(args, "number=5")-1], "-F")
	eq(t, args[slices.Index(args, "owner=acme")-1], "-f")
	_, e = cli.Read(ctx, ProjectLink{Provider: "github", Host: "github.com", Owner: "acme", Number: 5, Field: "Stage"}, "", true)
	eq(t, e, `GitHub project acme/5 has no field "Stage"`)
}

func TestProjectCLIGitea(t *testing.T) {
	var mu sync.Mutex
	var calls []cliCall
	run := func(_ context.Context, cmd string, args []string, _ string) CLIResult {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, append(cliCall{cmd}, args...))
		if args[0] == "issue" && args[1] == "--help" {
			return CLIResult{Stdout: "Manage issues on Gitea"}
		}
		ep := args[len(args)-1]
		switch {
		case ep == "repos/team/tool/projects/2":
			return ghOK(map[string]any{"id": 2, "title": "Sprint", "html_url": "https://g.example.com/team/tool/projects/2"})
		case strings.HasPrefix(ep, "repos/team/tool/projects/2/columns?"):
			return ghOK([]any{map[string]any{"id": 10, "title": "To Do", "default": true}, map[string]any{"id": 11, "title": "In Progress"}, map[string]any{"id": 12, "title": "Done"}})
		case strings.HasPrefix(ep, "repos/team/tool/projects/2/columns/11/issues?page=1"):
			return ghOK([]any{map[string]any{"id": 901, "number": 4, "title": "Fix", "body": "", "html_url": "https://g.example.com/team/tool/issues/4", "state": "open", "repository": map[string]any{"full_name": "team/tool"}}})
		case strings.Contains(ep, "/columns/") && strings.Contains(ep, "/issues?"):
			return ghOK([]any{})
		case ep == "repos/team/tool/issues/7":
			return ghOK(map[string]any{"id": 907, "number": 7})
		}
		return ghOK(nil)
	}
	cli := NewProjectCLI(run, NewIssueCLI(run))
	ctx := context.Background()
	link := ProjectLink{Provider: "gitea", Host: "g.example.com", Owner: "team", Repo: "team/tool", Number: 2}
	p, e := cli.Read(ctx, link, "", true)
	eq(t, e, "")
	eqList(t, []string{p.Options[0].Name, p.Options[1].Name, p.Options[2].Name}, "To Do", "In Progress", "Done")
	eq(t, p.DefaultOption, "10")
	eq(t, len(p.Items), 1)
	eq(t, p.Items[0], RemoteItem{ID: "901", Kind: "issue", Title: "Fix", URL: "https://g.example.com/team/tool/issues/4", Repo: "team/tool", Number: 4, Status: "In Progress"})
	eqCall(t, calls[1], "gt", "api", "--host", "https://g.example.com", "repos/team/tool/projects/2")
	calls = nil
	eq(t, cli.Move(ctx, link, p, "901", p.Options[2], ""), "")
	eqCall(t, calls[0], "gt", "api", "--host", "https://g.example.com", "-X", "POST", "-F", "column_id=12", "repos/team/tool/projects/2/issues/901/move")
	calls = nil
	id, e := cli.Add(ctx, link, p, ItemContent{Repo: "team/tool", Number: 7, Title: "x"}, nil, "")
	eq(t, e, "")
	eq(t, id, "907")
	var tails []string
	for _, c := range calls {
		tails = append(tails, strings.Join(c[4:], " "))
	}
	eqList(t, tails, "repos/team/tool/issues/7", "-X POST repos/team/tool/projects/2/columns/10/issues/907")
	_, e = cli.Add(ctx, link, p, ItemContent{Title: "x"}, nil, "")
	eq(t, e, "a Gitea project takes issues only: open an issue for the card first")
}

// ── A board synced with a GitHub project ───────────────────────────

type projectRig struct {
	*projRig
	gh *fakeGitHub
}

func newProjectRig(t *testing.T) *projectRig {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(root, "app")
	gitRepo(t, proj, "[remote \"origin\"]\n\turl = git@github.com:acme/app.git\n")
	file := filepath.Join(root, "userData", "boards.json")
	gh := newFakeGitHub()
	r := newRig(t, Options{File: file, RunCLI: gh.run})
	return &projectRig{projRig: &projRig{rig: r, root: root, proj: proj, file: file}, gh: gh}
}

func (p *projectRig) sync(board string) *jsonx.Object {
	p.t.Helper()
	b, err := p.svc.SyncWithProject(board)
	if err != nil {
		p.t.Fatal(err)
	}
	p.svc.Wait()
	return b
}

func (p *projectRig) linked(kv ...any) string {
	p.t.Helper()
	b := p.create(append([]any{"name", "Ship", "cwd", p.proj, "project", true, "parallel", 0, "projectSync", "acme/5"}, kv...)...)
	id := str(b, "id")
	p.sync(id)
	return id
}

func (p *projectRig) boardOf(id string) *jsonx.Object {
	p.t.Helper()
	p.svc.Wait()
	g, err := p.svc.Get(id)
	if err != nil {
		p.t.Fatal(err)
	}
	b, _ := jsonx.AsObject(g.Val("board"))
	return b
}

func itemOf(c *jsonx.Object) *jsonx.Object {
	o, _ := jsonx.AsObject(c.Val("item"))
	return o
}

func byItem(cards []*jsonx.Object, id string) *jsonx.Object {
	for _, c := range cards {
		if i := itemOf(c); i != nil && str(i, "id") == id {
			return c
		}
	}
	return nil
}

func hasNote(c *jsonx.Object, event, note string) bool {
	list, _ := c.Val("history").([]any)
	for _, x := range list {
		e, _ := jsonx.AsObject(x)
		if e != nil && str(e, "event") == event && str(e, "note") == note {
			return true
		}
	}
	return false
}

func TestProjectImportAndShare(t *testing.T) {
	p := newProjectRig(t)
	issue := p.gh.add(ghItem{kind: "issue", number: 3, title: "Crash", body: "on save", status: "In Progress"})
	draft := p.gh.add(ghItem{kind: "draft", title: "Idea", body: "later"})
	pr := p.gh.add(ghItem{kind: "pr", number: 9, title: "Fix crash", status: "Done", closed: true})
	id := p.linked()
	link := `{"provider":"github","host":"github.com","owner":"acme","number":5}`
	b := p.boardOf(id)
	eq(t, jsonx.MarshalString(b.Val("projectSync")), link)
	eq(t, b.Has("projectSyncError"), false)
	got := p.cards(id)
	c := byItem(got, issue)
	eq(t, str(c, "id"), IssueCardID(id, "github.com/acme/app#3"))
	eq(t, str(c, "column"), "doing")
	eq(t, str(c, "title"), "Crash")
	eq(t, issueNumber(c), 3)
	eq(t, str(itemOf(c), "status"), "In Progress")
	c = byItem(got, draft)
	eq(t, str(c, "id"), IssueCardID(id, draftKey(draft)))
	eq(t, str(c, "column"), "todo")
	eq(t, str(c, "title"), "Idea")
	eq(t, itemOf(c).Has("status") && str(itemOf(c), "status") == "", true)
	eq(t, issueOf(c) == nil, true)
	c = byItem(got, pr)
	eq(t, str(c, "id"), IssueCardID(id, "github.com/acme/app#9"))
	eq(t, str(c, "column"), "done")
	eq(t, issueOf(c) == nil, true)

	// Shared: a teammate's Alma reading the project file has the same board.
	entry := entries(p.read())[0]
	eq(t, jsonx.MarshalString(entry.Val("projectSync")), `{"host":"github.com","number":5,"owner":"acme","provider":"github"}`)
	for _, ce := range entryCards(entry) {
		if str(ce, "id") == str(byItem(got, issue), "id") {
			eq(t, str(itemOf(ce), "id"), issue)
			eq(t, str(itemOf(ce), "status"), "In Progress")
		}
	}
	p.herdr.spaces = []Workspace{{ID: "w7", Label: "app", Folder: p.proj}}
	other := New(Options{File: filepath.Join(p.root, "other", "boards.json"), Host: func() Host { return p.herdr }, RunCLI: p.gh.run})
	refs := func(list []*jsonx.Object) []string {
		var out []string
		for _, c := range list {
			out = append(out, str(c, "id")+"|"+str(c, "column")+"|"+str(itemOf(c), "id"))
		}
		slices.Sort(out)
		return out
	}
	eqList(t, refs(getCards(t, other, id)), refs(got)...)
	g, err := other.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	ob, _ := jsonx.AsObject(g.Val("board"))
	eq(t, jsonx.MarshalString(ob.Val("projectSync")), link)

	// A second sync changes nothing.
	before := p.text()
	p.sync(id)
	eq(t, p.text(), before)
	eq(t, len(p.gh.moves()), 0)
}

func TestProjectDedupeWithIssueSync(t *testing.T) {
	p := newProjectRig(t)
	p.gh.issues[3] = [2]string{"Crash", "on save"}
	p.gh.add(ghItem{kind: "issue", number: 3, title: "Crash", body: "on save", status: "Todo"})
	b := p.create("name", "Ship", "cwd", p.proj, "project", true, "parallel", 0, "issues", true, "projectSync", 5)
	id := str(b, "id")
	syncIssues := func() {
		if _, err := p.svc.SyncIssues(id); err != nil {
			t.Fatal(err)
		}
		p.svc.Wait()
	}
	syncIssues()
	p.sync(id)
	syncIssues()
	got := p.cards(id)
	eq(t, len(got), 1)
	eq(t, str(got[0], "id"), IssueCardID(id, "github.com/acme/app#3"))
	eq(t, issueNumber(got[0]), 3)
	eq(t, str(itemOf(got[0]), "id"), "PVTI_1")
	eq(t, str(itemOf(got[0]), "status"), "Todo")
}

func TestProjectMovesBothWays(t *testing.T) {
	p := newProjectRig(t)
	item := p.gh.add(ghItem{kind: "issue", number: 3, title: "Crash", status: "Todo"})
	id := p.linked()
	card := str(p.cards(id)[0], "id")
	p.update(card, "column", "review")
	p.sync(id)
	moves := p.gh.moves()
	eq(t, len(moves), 1)
	v := moves[0].vars
	eqList(t, []string{v["project"], v["item"], v["field"], v["option"]}, "PVT_5", item, "F_status", "o2")
	eq(t, p.gh.item(item).status, "In Progress")
	eq(t, str(itemOf(p.card(card)), "status"), "In Progress")
	eq(t, str(itemOf(p.card(card)), "movedAt") != "", true)

	// Moved on GitHub: the card follows on the next sync, and nothing goes back.
	p.gh.set(item, "Done", p.clock.Now().Add(time.Second))
	p.sync(id)
	c := p.card(card)
	eq(t, str(c, "column"), "done")
	eq(t, str(itemOf(c), "status"), "Done")
	eq(t, str(c, "finishedAt") != "", true)
	eq(t, len(p.gh.moves()), 1)
	eq(t, hasNote(c, "project", "its item moved to Done"), true)
}

func TestProjectConflictLaterWins(t *testing.T) {
	p := newProjectRig(t)
	item := p.gh.add(ghItem{kind: "issue", number: 3, title: "Crash", status: "Todo"})
	id := p.linked()
	card := str(p.cards(id)[0], "id")
	// GitHub's move came after the card's: GitHub's wins.
	p.gh.set(item, "Done", p.clock.Now().Add(time.Minute))
	p.update(card, "column", "review")
	p.sync(id)
	eq(t, str(p.card(card), "column"), "done")
	eq(t, len(p.gh.moves()), 0)
	// The card's move came after GitHub's: the card's wins.
	p.gh.set(item, "Todo", p.clock.Now().Add(-time.Minute))
	p.update(card, "column", "review")
	p.sync(id)
	eq(t, str(p.card(card), "column"), "review")
	eq(t, p.gh.item(item).status, "In Progress")
}

func TestProjectScopeAndLogin(t *testing.T) {
	p := newProjectRig(t)
	p.gh.add(ghItem{kind: "draft", title: "Idea"})
	p.gh.failWith(&CLIResult{Code: 1, Stdout: `{"errors":[{"type":"INSUFFICIENT_SCOPES","message":"Your token has not been granted the required scopes to execute this query."}]}`, Stderr: "gh: Your token has not been granted the required scopes"})
	id := p.linked()
	eq(t, str(p.boardOf(id), "projectSyncError"), "`gh` may not use GitHub Projects yet: run `gh auth refresh -s project`")
	eq(t, len(p.cards(id)), 0)
	// The error is this computer's: the project file does not carry it.
	eq(t, strings.Contains(p.text(), "auth refresh"), false)
	p.gh.failWith(&CLIResult{Code: 4, Stderr: "To get started with GitHub CLI, please run:  gh auth login"})
	p.sync(id)
	eq(t, str(p.boardOf(id), "projectSyncError"), "`gh` is not logged in to github.com: run `gh auth login --hostname github.com`")
	// The tick goes on.
	p.svc.Sweep()
	p.svc.Wait()
	p.gh.failWith(nil)
	p.sync(id)
	eq(t, p.boardOf(id).Has("projectSyncError"), false)
	eq(t, len(p.cards(id)), 1)
}

func TestProjectOwnMapping(t *testing.T) {
	p := newProjectRig(t)
	item := p.gh.add(ghItem{kind: "issue", number: 3, title: "Crash", status: "In Progress"})
	id := p.linked("projectSync", in("owner", "acme", "number", 5, "map", in("review", "In Progress", "doing", "Todo")))
	// In Progress stands for Review here.
	c := p.cards(id)[0]
	eq(t, str(c, "column"), "review")
	eq(t, str(itemOf(c), "id"), item)
	eq(t, jsonx.MarshalString(p.boardOf(id).Val("projectSync")), `{"provider":"github","host":"github.com","owner":"acme","number":5,"map":{"doing":"Todo","review":"In Progress"}}`)
	if _, err := p.svc.UpdateBoard(id, in("projectSync", in("map", in("done", "Shipped")))); err != nil {
		t.Fatal(err)
	}
	p.sync(id)
	eq(t, str(p.boardOf(id), "projectSyncError"), `field "Status" has no option "Shipped" for done (it has "Todo", "In Progress", "Done"): fix it with `+"`astra-app board set "+id+" --project-map done=<option>`")
	if _, err := p.svc.UpdateBoard(id, in("projectSync", in("map", nil))); err != nil {
		t.Fatal(err)
	}
	p.sync(id)
	b := p.boardOf(id)
	eq(t, b.Has("projectSyncError"), false)
	link, _ := jsonx.AsObject(b.Val("projectSync"))
	eq(t, link.Has("map"), false)
}

func TestProjectAddCards(t *testing.T) {
	p := newProjectRig(t)
	id := p.linked()
	a, _ := p.add(id, "title", "Write docs", "body", "all of them", "column", "done")
	added, err := p.svc.AddToProject(str(a, "id"))
	if err != nil {
		t.Fatal(err)
	}
	ac, _ := jsonx.AsObject(added.Val("card"))
	eq(t, str(itemOf(ac), "status"), "Done")
	got := p.gh.item(str(itemOf(ac), "id"))
	eq(t, got.kind+"|"+got.title+"|"+got.status, "draft|Write docs|Done")
	b, _ := p.add(id, "title", "Bug")
	if _, err := p.svc.CreateIssue(str(b, "id")); err != nil {
		t.Fatal(err)
	}
	via, err := p.svc.AddToProject(str(b, "id"))
	if err != nil {
		t.Fatal(err)
	}
	vc, _ := jsonx.AsObject(via.Val("card"))
	got = p.gh.item(str(itemOf(vc), "id"))
	eq(t, got.kind+"|"+strconv.Itoa(got.number)+"|"+got.status, "issue|1|Todo")
	_, err = p.svc.AddToProject(str(b, "id"))
	wantErr(t, err, "already in the project")
	// The next sync brings no second card for either.
	p.sync(id)
	eq(t, len(p.cards(id)), 2)
}

func TestProjectDeletedAndGone(t *testing.T) {
	p := newProjectRig(t)
	one := p.gh.add(ghItem{kind: "draft", title: "One"})
	p.gh.add(ghItem{kind: "draft", title: "Two"})
	id := p.linked()
	if err := p.svc.DeleteCard(str(byItem(p.cards(id), one), "id")); err != nil {
		t.Fatal(err)
	}
	p.sync(id)
	var titles []string
	for _, c := range p.cards(id) {
		titles = append(titles, str(c, "title"))
	}
	eqList(t, titles, "Two")
	link, _ := jsonx.AsObject(p.boardOf(id).Val("projectSync"))
	eq(t, jsonx.MarshalString(link.Val("skip")), `["`+one+`"]`)
	p.gh.clear()
	p.sync(id)
	got := p.cards(id)
	eq(t, len(got), 1)
	eq(t, itemOf(got[0]) == nil, true)
}

func TestProjectTakesTitles(t *testing.T) {
	p := newProjectRig(t)
	item := p.gh.add(ghItem{kind: "draft", title: "Idea"})
	id := p.linked()
	p.gh.retitle(item, "Better idea")
	p.sync(id)
	eq(t, str(p.cards(id)[0], "title"), "Better idea")
	p.update(str(p.cards(id)[0], "id"), "title", "Mine")
	p.gh.retitle(item, "Best idea")
	p.sync(id)
	eq(t, str(p.cards(id)[0], "title"), "Mine")
}

func TestProjectListAndLink(t *testing.T) {
	p := newProjectRig(t)
	b := p.create("name", "Ship", "cwd", p.proj, "parallel", 0)
	id := str(b, "id")
	list, err := p.svc.ListProjects(id, nil)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, jsonx.MarshalString(list), `{"projects":[{"owner":"acme","number":5,"title":"Roadmap","url":"https://github.com/orgs/acme/projects/5"}]}`)
	eq(t, p.gh.calls[0].vars["owner"], "acme")
	bare := filepath.Join(p.root, "bare")
	if err := os.MkdirAll(bare, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = p.svc.CreateBoard(in("name", "Bare", "cwd", bare, "parallel", 0, "projectSync", 5))
	wantErr(t, err, "no GitHub or Gitea remote")
	_, err = p.svc.UpdateBoard(id, in("projectSync", "nope"))
	wantErr(t, err, "is not a project")
	// Off: the link and the cards' items go.
	if _, err := p.svc.UpdateBoard(id, in("projectSync", 5)); err != nil {
		t.Fatal(err)
	}
	p.sync(id)
	if _, err := p.svc.UpdateBoard(id, in("projectSync", false)); err != nil {
		t.Fatal(err)
	}
	eq(t, p.boardOf(id).Has("projectSync"), false)
}
