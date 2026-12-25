package herdr

import (
	"runtime"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/worktreedir"
)

// A pane in the Worktree folder setting's folder (or $ALMA_WORKTREES_DIR)
// is a worktree, as in ~/astra-app/worktrees (X: @lingran7031).
func TestCustomWorktreesDirIsManaged(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("posix paths")
	}
	t.Cleanup(func() { worktreedir.SetSettingSource(nil) })
	t.Setenv(worktreedir.EnvKey, "")
	worktreedir.SetSettingSource(nil)
	wt := "/Volumes/Big/wt/proj/feat-x"
	parse := func(s string) *jsonx.Object {
		v, err := jsonx.Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		o, _ := jsonx.AsObject(v)
		return o
	}
	space := parse(`{"folder":"/Users/me/proj"}`)
	terms := []*jsonx.Object{parse(`{"cwd":"` + wt + `"}`)}

	// The default is still one; the custom folder isn't yet.
	if !isManagedWorktreePath("/Users/me/astra-app/worktrees/proj/a-b") || isManagedWorktreePath(wt) || isTempOrWorktreeDir(wt, false) {
		t.Fatal("before the setting")
	}
	if f, _ := resolveSpaceFolder(space, terms, "/Users/me"); f != wt {
		t.Errorf("unmanaged pane folder: %q", f)
	}

	worktreedir.SetSettingSource(func() string { return "/Volumes/Big/wt/" })
	if !isManagedWorktreePath(wt) || !isManagedWorktreePath(`/volumes/big/WT/proj/x`) || !isTempOrWorktreeDir(wt, false) {
		t.Error("setting's folder not managed")
	}
	if isManagedWorktreePath("/Volumes/Big/wt") || isManagedWorktreePath("/Volumes/Big/wtx/proj") {
		t.Error("the folder itself or a sibling counted")
	}
	if f, _ := resolveSpaceFolder(space, terms, "/Users/me"); f != "/Users/me/proj" {
		t.Errorf("space folder %q, want it kept", f)
	}

	// The environment's.
	worktreedir.SetSettingSource(nil)
	t.Setenv(worktreedir.EnvKey, "/srv/wt")
	if !isManagedWorktreePath("/srv/wt/proj/x") || !isTempOrWorktreeDir("/srv/wt/proj/x", false) || isManagedWorktreePath(wt) {
		t.Error("env folder")
	}
}
