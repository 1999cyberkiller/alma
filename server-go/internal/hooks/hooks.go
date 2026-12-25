// Package hooks is the Go port of the hooks routes in electron/server.ts:
// GET /api/hooks (getHooksConfig), PUT /api/hooks (updateHooksConfig),
// GET /api/hooks/path (getHooksConfigPath) and POST /api/hooks/reload
// (reloadHooks).
//
// hooksManager keeps the parsed config, the registered handlers and the
// file watcher in Node's memory, so it stays their owner: reload is
// answered by it through the bridge (/__alma_go/hooks), with the exact text
// its res.json would send. GET reads hooks.json here, the file hooksManager
// holds (see get); ALMA_NODE_HOOKS_GET=1 asks hooksManager instead. PUT validates here, writes
// hooks.json here (JSON.stringify(config, null, 2)), then has hooksManager
// apply the config it was given (saveConfig's reload step). POST
// /api/hooks/app-will-quit stays in Node: it runs plugin hooks.
//
// A body Go does not parse as express.json does (not application/json,
// malformed, an array, compressed, oversized, or carrying a \uD8xx–\uDFxx
// escape that jsonx would not keep), a failed write and an unreachable
// bridge defer to Node, which then does the whole request itself.
package hooks

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "hooks"

// ConfigPath is hooksManager.getConfigPath(): ~/.config/astra-app/hooks.json.
func ConfigPath() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	return filepath.Join(home, ".config", "astra-app", "hooks.json"), true
}

// Bridge is hooksManager in Node (nodebridge.Client.Hooks).
type Bridge func(ctx context.Context, op string, config any) (*nodebridge.Answer, error)

// Service serves the group.
type Service struct {
	Bridge Bridge
	// Path is ConfigPath; tests point it into a temp dir.
	Path func() (string, bool)
}

// Register adds the group's Go routes. With a nil Bridge only
// GET /api/hooks/path is served here.
func Register(r *router.Registry, s *Service) {
	if s.Path == nil {
		s.Path = ConfigPath
	}
	if s.Bridge != nil {
		r.Handle(http.MethodGet, "/api/hooks", Group, false, s.get)
		r.Handle(http.MethodPut, "/api/hooks", Group, true, s.put)
	}
	r.Handle(http.MethodGet, "/api/hooks/path", Group, false, s.path)
	if s.Bridge != nil {
		r.Handle(http.MethodPost, "/api/hooks/reload", Group, false, s.reload)
	}
}

func (s *Service) path(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	p, ok := s.Path()
	if !ok {
		return httpx.ErrDefer
	}
	out := jsonx.NewObject()
	out.Set("path", p)
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *Service) send(w http.ResponseWriter, r *http.Request, op string, config any) error {
	a, err := s.Bridge(r.Context(), op, config)
	if err != nil {
		return httpx.ErrDefer
	}
	httpx.Send(w, r, a.Status, "application/json; charset=utf-8", []byte(a.Body))
	return nil
}

// GetEnv keeps GET /api/hooks with hooksManager in Node.
const GetEnv = "ALMA_NODE_HOOKS_GET"

// get answers GET /api/hooks from hooks.json, read as hooksManager's
// loadConfig reads it: a missing file is { hooks: {} }; an object's falsy
// hooks becomes {} in place. hooksManager holds the last file it loaded (it
// reloads 300 ms after the file changes) or the config Go's PUT handed it,
// which Go also wrote to the file, so the file is what it holds. Anything
// loadConfig would read differently from jsonx goes to Node: a read error,
// a parse error, a lone surrogate, invalid UTF-8, a top level that is not
// an object.
func (s *Service) get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if os.Getenv(GetEnv) != "1" {
		if out, ok := s.readConfig(); ok {
			httpx.JSON(w, r, 200, out)
			return nil
		}
	}
	return s.send(w, r, "get", nil)
}

func (s *Service) readConfig() (*jsonx.Object, bool) {
	p, ok := s.Path()
	if !ok {
		return nil, false
	}
	var config *jsonx.Object
	raw, err := os.ReadFile(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		config = jsonx.NewObject()
		config.Set("hooks", jsonx.NewObject())
	case err != nil:
		return nil, false
	default:
		if hasSurrogateEscape(raw) || !utf8.Valid(raw) {
			return nil, false
		}
		v, err := jsonx.Parse(raw)
		if err != nil {
			return nil, false
		}
		o, ok := jsonx.AsObject(v)
		if !ok {
			return nil, false
		}
		if !jsonx.Truthy(o.Val("hooks")) {
			o.Set("hooks", jsonx.NewObject())
		}
		config = o
	}
	out := jsonx.NewObject()
	out.Set("config", config)
	out.Set("configPath", p)
	return out, true
}

func (s *Service) reload(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	return s.send(w, r, "reload", nil)
}

func hasSurrogateEscape(body []byte) bool {
	s := strings.ToLower(string(body))
	for _, p := range []string{`\ud8`, `\ud9`, `\uda`, `\udb`, `\udc`, `\udd`, `\ude`, `\udf`} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func (s *Service) put(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	var config any
	if len(body) > 0 || over {
		if hasSurrogateEscape(body) {
			return httpx.ErrDefer
		}
		o, ok := httpx.JSONBody(r, body, over)
		if !ok {
			return httpx.ErrDefer
		}
		config = o.Val("config")
	}
	// !config || typeof config !== 'object' || Array.isArray(config)
	co, ok := jsonx.AsObject(config)
	if !ok {
		httpx.Error(w, r, 400, "config (object) is required")
		return nil
	}
	p, ok := s.Path()
	if !ok {
		return httpx.ErrDefer
	}
	// saveConfig: mkdir -p, then writeFileSync (mode 0o666 before umask).
	if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
		return httpx.ErrDefer
	}
	if err := os.WriteFile(p, jsonx.MarshalIndent(co, "  "), 0o666); err != nil {
		// Node redoes the write and answers its own 500.
		return httpx.ErrDefer
	}
	return s.send(w, r, "apply", co)
}
