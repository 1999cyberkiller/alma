//go:build contract

package contract

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// G22: deleting a chat takes its own folder with it (a session workspace
// no other thread uses, under ~/Documents/Astra) — to the trash, with the
// row — while a listed project the chat used stays. Node does it with
// Electron's trash (the headless shim moves into the sandbox's trash in
// contract runs); a lazy Go server with Node idle does it itself.
func TestCtG22DeleteChatFolder(t *testing.T) {
	c := newClient(t)
	ctG22DeleteChatFolder(t, c, "")
}

// ctHomeTrash is where a trashed item lands in the sandbox home: Finder's
// ~/.Trash, else the freedesktop home trash (internal/trash and the
// headless shim's contract-run move).
func ctHomeTrash(home string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, ".Trash")
	}
	if x := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "Trash", "files")
	}
	return filepath.Join(home, ".local", "share", "Trash", "files")
}

func ctG22DeleteChatFolder(t *testing.T, c *ctClient, model string) {
	t.Helper()
	home := ctSandboxHome(t, c)
	name := uniq("g22-chat")
	dir := filepath.Join(home, "Documents", "Astra", "2026-11-25", name)
	ctWriteFile(t, dir, "outputs/report.md", "report")
	w := ctWorkspace(t, c, dir)
	wid := str(w["id"])
	c.put("/api/workspaces/"+esc(wid), map[string]any{"isSession": true, "isTemporary": false, "showInList": false}).Want(200)
	proj := ctTempDir(t)
	p := ctWorkspace(t, c, proj)
	pid := str(p["id"])

	extra := map[string]any{"workspaceId": wid}
	if model != "" {
		extra["model"] = model
	}
	th := ctThread(t, c, extra)
	extra["workspaceId"] = pid
	th2 := ctThread(t, c, extra)
	// A plain DELETE now keeps the folder while the chat waits in Recently
	// Deleted (e8b0ddc6a); ?permanent=1 is the delete that takes it.
	c.del("/api/threads/" + esc(str(th["id"])) + "?permanent=1").Want(204)
	c.del("/api/threads/" + esc(str(th2["id"]))).Want(204)

	rows := func() map[string]bool {
		got := map[string]bool{}
		for _, v := range c.get("/api/workspaces?includeHiddenTemporary=true&includeWorktrees=true&includeArchived=true").Arr() {
			if m, _ := v.(map[string]any); m != nil {
				got[str(m["id"])] = true
			}
		}
		return got
	}
	ctEventually(t, "the chat's workspace row goes", func() bool { return !rows()[wid] })
	if !rows()[pid] {
		t.Fatal("the listed project's row went with its chat")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the chat folder is still at %s: %v", dir, err)
	}
	if b, err := os.ReadFile(filepath.Join(ctHomeTrash(home), name, "outputs", "report.md")); err != nil || string(b) != "report" {
		t.Fatalf("the chat folder in the trash: %q %v", b, err)
	}
	if _, err := os.Stat(proj); err != nil {
		t.Fatalf("the project folder went: %v", err)
	}
}
