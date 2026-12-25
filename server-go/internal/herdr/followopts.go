package herdr

// G141: the options `astra-app herdr follow` gives a watch (index.ts
// followOptions), and options.projectOf, server.ts's project lookup.

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// minNudgeMinutes is MIN_NUDGE_MINUTES: idle chats are looked at every five.
const minNudgeMinutes = 5

// errProjectDefer is a project lookup Go can't answer as Node does.
var errProjectDefer = errors.New("herdr: the project lookup is Node's")

// watchOptions is HerdrWatchOptions: each set only when given.
type watchOptions struct {
	nudgeMs, maxNudges float64
	hasNudge, hasMax   bool
	projectID          string
}

// followOptions is followOptions(b, projectOf): the options, or the error
// the route answers ({code, message}); errProjectDefer from projectOf
// passes through.
func followOptions(b *jsonx.Object, projectOf func(idOrName string) (string, error)) (watchOptions, *jsonx.Object, error) {
	var out watchOptions
	bad := func(message string) *jsonx.Object {
		e := jsonx.NewObject()
		e.Set("code", "bad_request")
		e.Set("message", message)
		return e
	}
	given := func(k string) (any, bool) {
		v := b.Val(k)
		return v, v != nil && v != ""
	}
	if v, ok := given("nudge_after"); ok {
		m := jsonx.ToNumber(v)
		if math.IsNaN(m) || math.IsInf(m, 0) || m < minNudgeMinutes {
			return out, bad("--nudge-after takes minutes, at least " + strconv.Itoa(minNudgeMinutes)), nil
		}
		// Math.round of a positive number: half up, as math.Round is above zero.
		out.nudgeMs, out.hasNudge = math.Round(m*60_000), true
	}
	if v, ok := given("max_nudges"); ok {
		n := jsonx.ToNumber(v)
		if math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) || n < 0 {
			return out, bad("--max-nudges takes a whole number, 0 for never"), nil
		}
		out.maxNudges, out.hasMax = n+0, true // -0 is 0 in JSON
	}
	project := ""
	if p, ok := b.Val("project").(string); ok {
		project = jsonx.TrimJS(p)
	}
	if project != "" {
		id := ""
		if projectOf != nil {
			var err error
			if id, err = projectOf(project); err != nil {
				return out, nil, err
			}
		}
		if id == "" {
			e := jsonx.NewObject()
			e.Set("code", "project_not_found")
			e.Set("message", `no project "`+project+`"`)
			return out, e, nil
		}
		out.projectID = id
	}
	return out, nil, nil
}

// projectOf is server.ts projectOf: getWorkspaceById(idOrName), else the
// first of getAllWorkspaces() (no worktrees, shown in the list, not
// archived; newest first) named idOrName, case aside. "" is none.
func (s *Service) projectOf(ctx context.Context) func(idOrName string) (string, error) {
	return func(idOrName string) (string, error) {
		if s.DB == nil {
			return "", errProjectDefer
		}
		db := s.DB()
		if db == nil {
			return "", errProjectDefer
		}
		var id string
		err := db.QueryRowContext(ctx, `SELECT "id" FROM "workspaces" WHERE "id" = ?`, idOrName).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", errProjectDefer
		}
		want, ok := jsLower(idOrName)
		if !ok {
			return "", errProjectDefer
		}
		rows, err := db.QueryContext(ctx, `SELECT "id", "name" FROM "workspaces"
			WHERE ("is_worktree" = 0 OR "is_worktree" IS NULL) AND "show_in_list" = 1 AND "archived_at" IS NULL
			ORDER BY "created_at" DESC`)
		if err != nil {
			return "", errProjectDefer
		}
		defer rows.Close()
		for rows.Next() {
			var wid, name string
			if err := rows.Scan(&wid, &name); err != nil {
				return "", errProjectDefer
			}
			got, ok := jsLower(name)
			if !ok {
				return "", errProjectDefer // a name Go lowers its own way, before the match
			}
			if got == want {
				return wid, nil
			}
		}
		if rows.Err() != nil {
			return "", errProjectDefer
		}
		return "", nil
	}
}
