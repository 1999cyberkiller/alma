// Package pluginspath is the Go port of GET /api/plugins-path
// (getPluginsPath in electron/server.ts): pluginManager's global plugins
// directory, ALMA_PLUGINS_DIR or ~/.config/astra-app/plugins. Node does not
// create it here, so neither does Go.
package pluginspath

import (
	"net/http"
	"os"
	"path/filepath"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "plugins-path"

// Register adds the route.
func Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/plugins-path", Group, false, get)
}

// Dir is pluginManager's globalPluginsPath (ok=false: no home directory).
func Dir() (string, bool) {
	p := os.Getenv("ALMA_PLUGINS_DIR")
	if p == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", false
		}
		p = filepath.Join(home, ".config", "astra-app", "plugins")
	}
	return p, true
}

func get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	p, ok := Dir()
	if !ok {
		return httpx.ErrDefer
	}
	out := jsonx.NewObject()
	out.Set("globalPath", p)
	httpx.JSON(w, r, 200, out)
	return nil
}
