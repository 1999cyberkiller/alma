// Package worktreedir is worktrees-dir.ts: the folder Alma's worktrees go
// in on this computer, the auto worktrees of a project's chats
// (workspaces.CreateAutoWorktree) and herdr's (herdr.MakeWorktree, as the
// script's ALMA_WORKTREES_DIR). Settings → Projects → Advanced → "Worktree
// folder" (general.worktreesDir) comes first, then an ALMA_WORKTREES_DIR
// already in the environment, then ~/astra-app/worktrees; a folder that can't be
// made is logged and the next one is taken (X: @lingran7031, whose C drive
// filled up on Windows).
package worktreedir

import (
	"context"
	"database/sql"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// SettingKey is general.<SettingKey>.
const SettingKey = "worktreesDir"

// EnvKey is the environment's override, also what the herdr script reads.
const EnvKey = "ALMA_WORKTREES_DIR"

// Where a resolved folder came from.
const (
	FromSetting = "setting"
	FromEnv     = "env"
	FromDefault = "default"
)

// Setting is general.worktreesDir of a settings object, trimmed ("" unset).
func Setting(settings *jsonx.Object) string {
	if settings == nil {
		return ""
	}
	g, _ := jsonx.AsObject(settings.Val("general"))
	if g == nil {
		return ""
	}
	s, _ := g.Val(SettingKey).(string)
	return strings.TrimSpace(s)
}

// Stored is Setting of the settings row ("" with none, or on any error).
func Stored(ctx context.Context, db *sql.DB) string {
	if db == nil {
		return ""
	}
	var raw string
	if db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw) != nil {
		return ""
	}
	v, err := jsonx.Parse([]byte(raw))
	if err != nil {
		return ""
	}
	o, _ := jsonx.AsObject(v)
	return Setting(o)
}

// Default is ~/astra-app/worktrees.
func Default(home string) string { return filepath.Join(home, "astra-app", "worktrees") }

// Expand is p with a leading ~ made home, cleaned; "" when p is empty or
// not absolute after that (a relative folder has no fixed place).
func Expand(p, home string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" {
		p = home
	} else if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home == "" {
			return ""
		}
		p = filepath.Join(home, p[2:])
	}
	if !filepath.IsAbs(p) {
		return ""
	}
	return filepath.Clean(p)
}

// Candidate is a folder to try, and where it came from.
type Candidate struct {
	Dir    string
	Source string
	// Raw is what was asked for, for the log.
	Raw string
}

// Candidates are the folders in the order they are tried: the setting,
// the environment's, the default (always last).
func Candidates(setting, env, home string) []Candidate {
	var out []Candidate
	if s := strings.TrimSpace(setting); s != "" {
		out = append(out, Candidate{Expand(s, home), FromSetting, s})
	}
	if e := strings.TrimSpace(env); e != "" {
		out = append(out, Candidate{Expand(e, home), FromEnv, e})
	}
	return append(out, Candidate{Default(home), FromDefault, ""})
}

// Resolve is the first candidate that is usable: mkdir makes it (nil:
// os.MkdirAll), and one it can't make, or that isn't an absolute path, is
// logged and passed over. The default is taken as it is.
func Resolve(setting, env, home string, mkdir func(string) error) (dir, source string) {
	if mkdir == nil {
		mkdir = func(d string) error { return os.MkdirAll(d, 0o777) }
	}
	for _, c := range Candidates(setting, env, home) {
		if c.Source == FromDefault {
			return c.Dir, c.Source
		}
		if c.Dir == "" {
			log.Printf("[Worktrees] %s %q is not an absolute folder; using the next one", c.Source, c.Raw)
			continue
		}
		if err := mkdir(c.Dir); err != nil {
			log.Printf("[Worktrees] can't use %s folder %s: %v; using the next one", c.Source, c.Dir, err)
			continue
		}
		return c.Dir, c.Source
	}
	return Default(home), FromDefault // not reached
}

// Dir is Resolve on this computer: setting, $ALMA_WORKTREES_DIR, the home
// folder.
func Dir(setting string) (dir, source string) {
	home, _ := os.UserHomeDir()
	return Resolve(setting, os.Getenv(EnvKey), home, nil)
}

// Override is Dir for a script that has its own default
// ($HOME/astra-app/worktrees, which Git for Windows' sh names /c/Users/…): ""
// when the default is what Resolve came to.
func Override(setting string) string {
	dir, source := Dir(setting)
	if source == FromDefault {
		return ""
	}
	return dir
}

// settingTTL is how long ManagedDirs keeps a reading of the setting.
const settingTTL = 5 * time.Second

var managed struct {
	sync.Mutex
	source func() string
	at     time.Time
	home   string
	read   bool
	dirs   []string
}

// SetSettingSource is where ManagedDirs reads general.worktreesDir from
// (the server's settings; nil: nowhere, e.g. Stored). It forgets the
// folders remembered so far.
func SetSettingSource(fn func() string) {
	managed.Lock()
	defer managed.Unlock()
	managed.source, managed.read, managed.dirs = fn, false, nil
}

// ManagedDirs is managedDirs on this computer: its home folder and
// $ALMA_WORKTREES_DIR, now.
func ManagedDirs() []string {
	home, _ := os.UserHomeDir()
	return managedDirs(home, os.Getenv(EnvKey), time.Now())
}

// managedDirs are the folders besides ~/astra-app/worktrees that Alma's
// worktrees are in on this computer, for herdr's "is this a worktree
// folder" checks: the Worktree folder setting (read at most every 5s, and
// every folder it has been since the server started, so worktrees made
// before a change still count) and the environment's; ~ expanded,
// absolute folders only.
func managedDirs(home, env string, now time.Time) []string {
	managed.Lock()
	if managed.source != nil && (!managed.read || managed.home != home || now.Sub(managed.at) >= settingTTL) {
		dir := Expand(managed.source(), home)
		managed.at, managed.home, managed.read = now, home, true
		if dir != "" && !slices.Contains(managed.dirs, dir) {
			managed.dirs = append(managed.dirs, dir)
		}
	}
	out := slices.Clone(managed.dirs)
	managed.Unlock()
	if e := Expand(env, home); e != "" && !slices.Contains(out, e) {
		out = append(out, e)
	}
	return out
}
