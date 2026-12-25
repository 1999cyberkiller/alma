// Package skillspath is the Go port of GET /api/skills-path
// (getSkillsPath in electron/server.ts): the personal skills directory,
// created when missing (skillsManager.ensurePersonalSkillsDir).
//
// The skills group itself is internal/skills.
package skillspath

import (
	"net/http"
	"os"
	"path/filepath"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "skills-path"

// Register adds the route.
func Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/skills-path", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return httpx.ErrDefer
		}
		p := filepath.Join(home, ".config", "astra-app", "skills")
		if _, err := os.Stat(p); err != nil {
			if err := os.MkdirAll(p, 0o777); err != nil {
				return httpx.ErrDefer // Node's 500 carries fs's own message
			}
		}
		out := jsonx.NewObject()
		out.Set("personalPath", p)
		httpx.JSON(w, r, 200, out)
		return nil
	})
}
