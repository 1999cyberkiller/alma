//go:build contract

package contract

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// Turn begin S3: a thread's first turn in a project with Auto Worktree on
// gets a worktree of its own (server.ts prepareTurn; Go's
// internal/threadshttp/turn_worktree.go when ALMA_GO_WORKTREE_URL is
// handed to Node): ~/astra-app/worktrees/<project>/<adjective-animal>, branched
// from the remote's default branch after a fetch (or the project's base
// branch, or HEAD without a remote), a workspaces row the thread moves to,
// and a background rename of the branch to what the tool model calls it.
// The golden keeps, per case, the branch-name requests, the new row, the
// thread's workspace, the worktree's files, branch and history, and the
// rename broadcast.

func isBranchReq(tag string) func(*mockllm.Request) bool {
	return func(r *mockllm.Request) bool {
		return bytes.Contains(r.Body, []byte("generates valid git branch names")) && bytes.Contains(r.Body, []byte(tag))
	}
}

// worktreeInGo: turn begin S3 is on (go mode, routes on, no kill switch).
func worktreeInGo() bool {
	return ctServer() == "go" && os.Getenv("ALMA_GO_ROUTES") != "off" && os.Getenv("ALMA_NODE_GEN_WORKTREE") != "1" &&
		os.Getenv("ALMA_NODE_GEN_OWNER") != "1" && os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

var ctWorktreeName = regexp.MustCompile(`^[a-z]+-[a-z]+$`)

func TestCtTurnWorktree(t *testing.T) {
	c := newClient(t)
	home := ctSandboxHome(t, c)
	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)
	mcToolModel(t, c, model)
	ws := wsDial(t, "/ws/threads")

	// origin (bare) ← repo: origin/main is one commit ahead of the clone's
	// fetch ("fetched"), origin/dev has its own; the clone's main has an
	// unpushed commit ("local only").
	root := ctTempDir(t)
	origin := filepath.Join(root, "origin.git")
	ctGit(t, root, "init", "-q", "--bare", "-b", "main", origin)
	repo := ctGitRepo(t)
	ctGit(t, repo, "remote", "add", "origin", origin)
	ctGit(t, repo, "push", "-q", "origin", "main")
	ctGit(t, repo, "checkout", "-q", "-b", "dev")
	ctWriteFile(t, repo, "dev.txt", "dev\n")
	ctGit(t, repo, "add", "dev.txt")
	ctGit(t, repo, "commit", "-q", "-m", "dev")
	ctGit(t, repo, "push", "-q", "origin", "dev")
	ctGit(t, repo, "checkout", "-q", "main")
	other := filepath.Join(root, "other")
	ctGit(t, root, "clone", "-q", origin, other)
	ctWriteFile(t, other, "fetched.txt", "fetched\n")
	ctGit(t, other, "add", "fetched.txt")
	ctGit(t, other, "-c", "user.name=CT", "-c", "user.email=ct@example.invalid", "commit", "-q", "-m", "fetched")
	ctGit(t, other, "push", "-q", "origin", "main")
	ctWriteFile(t, repo, "local.txt", "local\n")
	ctGit(t, repo, "add", "local.txt")
	ctGit(t, repo, "commit", "-q", "-m", "local only")

	bare := filepath.Join(ctTempDir(t), "bare-repo")
	if err := os.MkdirAll(bare, 0o755); err != nil {
		t.Fatal(err)
	}
	ctGit(t, bare, "init", "-q", "-b", "main")
	ctWriteFile(t, bare, "solo.txt", "solo\n")
	ctGit(t, bare, "add", "solo.txt")
	ctGit(t, bare, "-c", "user.name=CT", "-c", "user.email=ct@example.invalid", "commit", "-q", "-m", "solo")

	plain := filepath.Join(ctTempDir(t), "plain")
	ctWriteFile(t, plain, "notes.txt", "x")

	wsRepo := ctWorkspace(t, c, repo)
	wsBare := ctWorkspace(t, c, bare)
	wsPlain := ctWorkspace(t, c, plain)
	setAuto := func(w map[string]any, on bool, base any) {
		t.Helper()
		c.put("/api/workspaces/"+esc(str(w["id"])), map[string]any{"autoWorktree": on, "autoWorktreeBaseBranch": base}).Want(200)
	}
	setAuto(wsRepo, true, nil)
	setAuto(wsBare, true, nil)
	setAuto(wsPlain, true, nil)

	var lines []string
	var firstThread, firstWorktree string
	type tcase struct {
		name   string
		w      map[string]any
		meta   map[string]any
		text   string
		reply  mockllm.Reply
		rename bool
		thread string // a thread that already had its first turn
		setup  func()
	}
	cases := []tcase{
		{name: "rename", w: wsRepo, text: "帮我添加深色模式 TAG", reply: mockllm.Reply{Text: `  "Add Dark Mode TAG Toggle"  `}, rename: true},
		{name: "second-turn", w: wsRepo, text: "again TAG"},
		{name: "too-short", w: wsRepo, text: "short TAG", reply: mockllm.Reply{Text: `'ab'`}},
		{name: "error", w: wsRepo, text: "error TAG", reply: mockllm.Reply{Status: 400, ErrorMessage: "no branches today"}},
		{name: "base-branch", w: wsRepo, text: "on dev TAG", reply: mockllm.Reply{Text: "dev-work-TAG"}, rename: true,
			setup: func() { setAuto(wsRepo, true, "dev") }},
		{name: "no-remote", w: wsBare, text: "solo TAG", reply: mockllm.Reply{Text: "solo-TAG"}, rename: true},
		{name: "not-git", w: wsPlain, text: "plain TAG", reply: mockllm.Reply{Text: "plain-TAG"}},
		{name: "thread-off", w: wsRepo, meta: map[string]any{"useWorktree": false}, text: "off TAG", reply: mockllm.Reply{Text: "off-TAG"},
			setup: func() { setAuto(wsRepo, true, nil) }},
		{name: "all-projects", w: wsRepo, text: "all TAG", reply: mockllm.Reply{Text: "all-projects-TAG"}, rename: true,
			setup: func() {
				setAuto(wsRepo, false, nil)
				before := c.get("/api/settings").Want(200).Obj()
				general := map[string]any{}
				if g, ok := before["general"].(map[string]any); ok {
					for k, v := range g {
						general[k] = v
					}
				}
				general["autoWorktreeAll"] = true
				ctPatchSettings(t, c, map[string]any{"general": general})
			}},
	}
	for _, tc := range cases {
		if tc.setup != nil {
			tc.setup()
		}
		tag := uniq("ct-wt")
		norm := func(s string) string { return strings.ReplaceAll(s, tag, "TAG") }
		sub := func(s string) string { return strings.ReplaceAll(s, "TAG", tag) }
		if tc.reply.Text != "" || tc.reply.Status != 0 {
			reply := tc.reply
			reply.Text = sub(reply.Text)
			llm.On(isBranchReq(tag), reply)
		}
		parentID := str(tc.w["id"])
		tid := firstThread
		if tc.name != "second-turn" {
			extra := map[string]any{"model": model, "title": uniq("ct wt"), "workspaceId": parentID}
			tid = str(ctThread(t, c, extra)["id"])
			if tc.meta != nil {
				c.put("/api/threads/"+esc(tid), map[string]any{"metadata": tc.meta}).Want(200)
			}
		}
		if tc.name == "rename" {
			firstThread = tid
		}
		from := b25LogLen(t)
		mark := ws.mark()
		titleTurn(t, c, ws, model, tid, sub(tc.text))
		var created map[string]any
		threadWS := ""
		for _, m := range ws.since(mark) {
			if m["type"] == "workspace_created" && dig(m, "data", "parentWorkspaceId") == parentID {
				created = m
			}
			if m["type"] == "thread_updated" && dig(m, "data", "id") == tid {
				if v := str(dig(m, "data", "workspaceId")); v != "" && v != parentID {
					threadWS = v
				}
			}
		}
		lines = append(lines, "== "+tc.name)
		if created == nil {
			lines = append(lines, "workspace_created: none")
		}
		var wt, wtPath, wtName string
		if created != nil {
			wid := str(dig(created, "data", "id"))
			t.Cleanup(func() { c.del("/api/workspaces/" + esc(wid)) })
			if tc.name == "rename" {
				firstWorktree = wid
			}
			if threadWS != wid {
				t.Errorf("%s: thread_updated workspaceId %q, created %q", tc.name, threadWS, wid)
			}
			d, _ := created["data"].(map[string]any)
			wt = str(d["worktreeBranch"])
			wtPath = str(d["path"])
			if !ctWorktreeName.MatchString(wt) {
				t.Errorf("%s: worktree name %q", tc.name, wt)
			}
			parentName := str(tc.w["name"])
			wtName = parentName
			nm := func(s string) string {
				s = strings.ReplaceAll(s, wt, "<wt>")
				s = strings.ReplaceAll(s, strings.ToLower(parentName), "<project>")
				return strings.ReplaceAll(norm(s), parentName, "<project>")
			}
			var keys []string
			for k := range d {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			lines = append(lines, "workspace_created keys: "+strings.Join(keys, ","))
			rel, _ := filepath.Rel(home, wtPath)
			lines = append(lines, "path: ~/"+nm(filepath.ToSlash(rel)))
			lines = append(lines, "name: "+nm(str(d["name"])))
			lines = append(lines, "worktreeBranch: "+nm(wt))
			for _, k := range []string{"isWorktree", "isTemporary", "showInList", "autoWorktree", "autoWorktreeBaseBranch", "remoteHostId"} {
				lines = append(lines, k+": "+string(mustJSON(d[k])))
			}
			var files []string
			entries, _ := os.ReadDir(wtPath)
			for _, e := range entries {
				if !strings.HasPrefix(e.Name(), ".") {
					files = append(files, e.Name())
				}
			}
			lines = append(lines, "worktree files: "+strings.Join(files, " "))
			lines = append(lines, "worktree history: "+strings.ReplaceAll(ctGit(t, wtPath, "log", "--format=%s"), "\n", " < "))
		}
		th := c.get("/api/threads/" + esc(tid)).Want(200).Obj()
		thWS := str(th["workspaceId"])
		if t2, ok := th["thread"].(map[string]any); ok && thWS == "" {
			thWS = str(t2["workspaceId"])
		}
		switch {
		case thWS == parentID:
			lines = append(lines, "thread workspace: parent")
		case created != nil && thWS == str(dig(created, "data", "id")):
			lines = append(lines, "thread workspace: worktree")
		case thWS != "" && thWS == firstWorktree:
			lines = append(lines, "thread workspace: the first case's worktree")
		default:
			lines = append(lines, "thread workspace: "+thWS)
		}
		var reqs []mockllm.Request
		wantReqs := 0
		if created != nil {
			wantReqs = 1
		}
		eventually(t, 15*time.Second, tc.name+": branch-name request", func() bool {
			reqs = reqs[:0]
			for _, r := range llm.Requests() {
				if isBranchReq(tag)(&r) {
					reqs = append(reqs, r)
				}
			}
			return len(reqs) >= wantReqs
		})
		lines = append(lines, "branch requests: "+itoa(len(reqs)))
		for _, r := range reqs {
			b, _ := json.Marshal(r.JSON)
			lines = append(lines, "body: "+norm(string(b)))
		}
		if created != nil {
			wid := str(dig(created, "data", "id"))
			if tc.rename {
				upd := ws.waitFor(mark, 30*time.Second, "workspace_updated", func(m map[string]any) bool {
					return m["type"] == "workspace_updated" && dig(m, "data", "id") == wid
				})
				lines = append(lines, "workspace_updated: name="+strings.ReplaceAll(norm(str(dig(upd, "data", "name"))), wtName, "<project>")+
					" worktreeBranch="+norm(str(dig(upd, "data", "worktreeBranch"))))
			} else {
				// The failed or refused name is logged right after the
				// answer; give a rename that should not come a moment.
				deadline := time.Now().Add(1500 * time.Millisecond)
				for time.Now().Before(deadline) {
					time.Sleep(100 * time.Millisecond)
				}
				for _, m := range ws.since(mark) {
					if m["type"] == "workspace_updated" && dig(m, "data", "id") == wid {
						t.Errorf("%s: unexpected rename %v", tc.name, m["data"])
					}
				}
				lines = append(lines, "workspace_updated: none")
			}
			lines = append(lines, "branch now: "+strings.ReplaceAll(norm(ctGit(t, wtPath, "branch", "--show-current")), wt, "<wt>"))
		}
		if b24HasLog(t) {
			want := 0
			if worktreeInGo() && (created != nil || tc.name == "not-git") {
				want = 1
			}
			if k := b27Count(t, from, "[AutoWorktree] in Go"); k != want {
				t.Errorf("%s: %d worktree(s) made in Go, want %d", tc.name, k, want)
			}
		}
	}
	goldenCompare(t, "turn-worktree.golden.txt", lines)
}
