// Package mcpservers is the Go port of /api/mcp-servers (the MCP server
// list kept in ~/.config/astra-app/mcp.json). Saving the file refreshes the
// connections in the background, which needs the Go server to own them:
// while the mcp-client group is off (Node owns the connections) every
// route defers to Node. The OAuth routes under /api/mcp-servers/:id/oauth
// are package mcpoauth's.
package mcpservers

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "mcp-servers"

// Service is what the routes need.
type Service struct {
	Manager *mcpclient.Manager
	// Owned reports whether the Go server owns the connections (the
	// mcp-client group is on); the routes defer to Node when it does not.
	Owned func() bool
	// MigrateOAuth is databaseService.migrateMCPOAuthToken(from, to), in Node.
	MigrateOAuth func(ctx context.Context, from, to string) error
	// Now is the clock (tests).
	Now func() time.Time
}

func (s *Service) now() string {
	t := time.Now()
	if s.Now != nil {
		t = s.Now()
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func (s *Service) path() string {
	if s.Manager.ConfigPath != "" {
		return s.Manager.ConfigPath
	}
	return mcpclient.ConfigPath()
}

// protoKeys are Object.prototype's properties: config.mcpServers[k] finds
// one of them on any plain object, which this port does not mirror.
var protoKeys = map[string]bool{
	"__proto__": true, "constructor": true, "hasOwnProperty": true, "isPrototypeOf": true,
	"propertyIsEnumerable": true, "toLocaleString": true, "toString": true, "valueOf": true,
	"__defineGetter__": true, "__defineSetter__": true, "__lookupGetter__": true, "__lookupSetter__": true,
}

// lookup is config.mcpServers[k]; ok=false defers (a prototype property).
func lookup(servers *jsonx.Object, k string) (v any, found, ok bool) {
	if protoKeys[k] && !servers.Has(k) || k == "__proto__" {
		return nil, false, false
	}
	v, has := servers.Get(k)
	return v, has && jsonx.Truthy(v), true
}

// refresh is mcpClientManager.refresh() in the background.
func (s *Service) refresh(what string) {
	go func() {
		if err := s.Manager.Refresh(context.Background()); err != nil {
			log.Printf("[MCP] Background refresh failed after %s server: %v", what, err)
		}
	}()
}

func (s *Service) status() map[string]mcpclient.ServerState {
	out := map[string]mcpclient.ServerState{}
	for _, sv := range s.Manager.View().Servers {
		if _, dup := out[sv.Name]; !dup {
			out[sv.Name] = sv
		}
	}
	return out
}

func connected(st mcpclient.ServerState, ok bool) string {
	if ok && st.Initialized {
		return "connected"
	}
	return "disconnected"
}

// Register adds the group's routes (in Express's order).
func Register(r *router.Registry, s *Service) {
	r.Handle(http.MethodGet, "/api/mcp-servers", Group, false, s.list)
	r.Handle(http.MethodGet, "/api/mcp-servers/:id", Group, false, s.get)
	r.Handle(http.MethodPost, "/api/mcp-servers", Group, true, s.create)
	r.Handle(http.MethodPut, "/api/mcp-servers/:id", Group, true, s.update)
	r.Handle(http.MethodDelete, "/api/mcp-servers/:id", Group, false, s.delete)
}

func (s *Service) read() (cfg, servers *jsonx.Object, err error) {
	cfg, err = mcpclient.ReadConfig(s.path())
	if err != nil {
		return nil, nil, err
	}
	servers, _ = jsonx.AsObject(cfg.Val("mcpServers"))
	return cfg, servers, nil
}

func (s *Service) list(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Owned != nil && !s.Owned() {
		return httpx.ErrDefer
	}
	servers, typeErr, err := s.readAsNode() // G465
	if err != nil {
		return err
	}
	if typeErr != "" {
		httpx.Error(w, r, 500, "Failed to load MCP servers: "+typeErr)
		return nil
	}
	status := s.status()
	out := []any{}
	// The servers of Agent Plugins (~/.agents/plugins) are listed after mcp.json's.
	if s.Manager.Plugins != nil {
		servers = s.Manager.Plugins(servers)
	}
	for _, name := range servers.Keys() {
		st, ok := status[name]
		o := jsonx.NewObject()
		o.Set("id", name)
		o.Set("name", name)
		o.Set("config", servers.Val(name))
		o.Set("enabled", true)
		o.Set("status", connected(st, ok))
		if ok && st.LastError != nil {
			o.Set("lastError", *st.LastError)
		}
		now := s.now()
		o.Set("installedAt", now)
		o.Set("updatedAt", now)
		out = append(out, o)
	}
	httpx.JSON(w, r, 200, out)
	return nil
}

func (s *Service) get(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Owned != nil && !s.Owned() {
		return httpx.ErrDefer
	}
	servers, typeErr, err := s.readAsNode() // G465
	if err != nil {
		return err
	}
	if typeErr != "" {
		return httpx.DeferBecause("mcp config servers missing")
	}
	id := router.Param(r, "id")
	cfg, found, ok := lookup(servers, id)
	if !ok {
		return httpx.ErrDefer
	}
	if !found {
		httpx.Error(w, r, 404, "MCP server not found")
		return nil
	}
	st, has := s.status()[id]
	o := jsonx.NewObject()
	o.Set("id", id)
	o.Set("name", id)
	o.Set("config", cfg)
	o.Set("enabled", true)
	o.Set("status", connected(st, has))
	now := s.now()
	o.Set("installedAt", now)
	o.Set("updatedAt", now)
	httpx.JSON(w, r, 200, o)
	return nil
}

// field is obj.k for a value that may not be an object (undefined then).
func field(v any, k string) any {
	if o, ok := jsonx.AsObject(v); ok {
		return o.Val(k)
	}
	return nil
}

func (s *Service) create(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.Owned != nil && !s.Owned() {
		return httpx.ErrDefer
	}
	b, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	nameV, sc := b.Val("name"), b.Val("config")
	if !jsonx.Truthy(nameV) || !jsonx.Truthy(sc) || (!jsonx.Truthy(field(sc, "command")) && !jsonx.Truthy(field(sc, "url"))) {
		httpx.Error(w, r, 400, "Missing required fields: name and config (with command or url) are required")
		return nil
	}
	name, isStr := nameV.(string)
	if !isStr {
		return httpx.ErrDefer
	}
	scObj, _ := jsonx.AsObject(sc)
	defer mcpclient.LockConfig()()
	cfg, servers, err := s.read()
	if err != nil {
		return httpx.ErrDefer
	}
	_, found, ok := lookup(servers, name)
	if !ok {
		return httpx.ErrDefer
	}
	if found {
		httpx.Error(w, r, 409, "MCP server with this name already exists")
		return nil
	}
	nc := jsonx.NewObject()
	if jsonx.Truthy(scObj.Val("command")) {
		for _, k := range []string{"command", "args", "env"} {
			if v, has := scObj.Get(k); has {
				nc.Set(k, v)
			}
		}
	} else {
		url, isStr := scObj.Val("url").(string)
		if !isStr {
			return httpx.ErrDefer // `pending:${url}` of a non-string
		}
		for _, k := range []string{"url", "headers"} {
			if v, has := scObj.Get(k); has {
				nc.Set(k, v)
			}
		}
		if s.MigrateOAuth != nil {
			if err := s.MigrateOAuth(r.Context(), "pending:"+url, name); err != nil {
				httpx.Error(w, r, 500, "Failed to create MCP server: "+err.Error())
				return nil
			}
		}
	}
	servers.Set(name, nc)
	if err := mcpclient.SaveConfig(s.path(), cfg); err != nil {
		httpx.Error(w, r, 500, "Failed to create MCP server: "+err.Error())
		return nil
	}
	s.refresh("adding")
	o := jsonx.NewObject()
	o.Set("id", name)
	o.Set("name", name)
	o.Set("config", sc)
	o.Set("enabled", true)
	o.Set("status", "connecting")
	now := s.now()
	o.Set("installedAt", now)
	o.Set("updatedAt", now)
	httpx.JSON(w, r, 201, o)
	return nil
}

// keepStartupTimeout is the update's `startupTimeoutSec: new ?? existing`
// (and Codex's startup_timeout_sec): a server's own startup timeout in
// mcp.json outlives an edit that does not set it. sameKind says whether the
// existing config is of the kind being written (else Node falls back to an
// object without these keys).
func keepStartupTimeout(newCfg, ex *jsonx.Object, sameKind bool, set func(k string, v any, has bool)) {
	for _, k := range []string{"startupTimeoutSec", "startup_timeout_sec"} {
		var e any
		var eHas bool
		if sameKind {
			e, eHas = ex.Get(k)
		}
		v, has := orElse(newCfg, k, e, eHas)
		set(k, v, has)
	}
}

// orElse is a ?? b.
func orElse(o *jsonx.Object, k string, fallback any, fallbackHas bool) (any, bool) {
	if v, has := o.Get(k); has && v != nil {
		return v, true
	}
	return fallback, fallbackHas
}

func (s *Service) update(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if s.Owned != nil && !s.Owned() {
		return httpx.ErrDefer
	}
	b, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	id := router.Param(r, "id")
	defer mcpclient.LockConfig()()
	cfg, servers, err := s.read()
	if err != nil {
		return httpx.ErrDefer
	}
	existing, found, ok := lookup(servers, id)
	if !ok {
		return httpx.ErrDefer
	}
	if !found {
		httpx.Error(w, r, 404, "MCP server not found")
		return nil
	}
	newName := ""
	if nv := b.Val("name"); jsonx.Truthy(nv) {
		n, isStr := nv.(string)
		if !isStr || (n != id && (protoKeys[n] || n == "__proto__")) {
			return httpx.ErrDefer
		}
		newName = n
	}
	var replacement *jsonx.Object
	if c := b.Val("config"); jsonx.Truthy(c) {
		newCfg, isObj := jsonx.AsObject(c)
		ex, exObj := jsonx.AsObject(existing)
		if !isObj || !exObj {
			return httpx.ErrDefer // `'url' in` a non-object throws in Node
		}
		replacement = jsonx.NewObject()
		set := func(k string, v any, has bool) {
			if has {
				replacement.Set(k, v)
			}
		}
		if jsonx.Truthy(newCfg.Val("url")) || ex.Has("url") {
			var eu, eh, et any = "", nil, nil
			var huHas, hhHas, htHas = true, false, false
			if ex.Has("url") {
				eu, huHas = ex.Get("url")
				eh, hhHas = ex.Get("headers")
				et, htHas = ex.Get("transport")
			}
			if u := newCfg.Val("url"); jsonx.Truthy(u) {
				set("url", u, true)
			} else {
				set("url", eu, huHas)
			}
			v, has := orElse(newCfg, "headers", eh, hhHas)
			set("headers", v, has)
			v, has = orElse(newCfg, "transport", et, htHas)
			set("transport", v, has)
			// "poppy" (a Company's domain, or false): kept unless the update sets it.
			ep, hpHas := ex.Get("poppy")
			v, has = orElse(newCfg, "poppy", ep, hpHas)
			set("poppy", v, has)
			keepStartupTimeout(newCfg, ex, ex.Has("url"), set)
		} else {
			var ec, ea, ee any = "", nil, nil
			var hcHas, haHas, heHas = true, false, false
			if ex.Has("command") {
				ec, hcHas = ex.Get("command")
				ea, haHas = ex.Get("args")
				ee, heHas = ex.Get("env")
			}
			if c := newCfg.Val("command"); jsonx.Truthy(c) {
				set("command", c, true)
			} else {
				set("command", ec, hcHas)
			}
			v, has := orElse(newCfg, "args", ea, haHas)
			set("args", v, has)
			v, has = orElse(newCfg, "env", ee, heHas)
			set("env", v, has)
			keepStartupTimeout(newCfg, ex, ex.Has("command"), set)
		}
		servers.Set(id, replacement)
	}
	final := id
	if newName != "" && newName != id {
		servers.Set(newName, servers.Val(id))
		servers.Delete(id)
		final = newName
	}
	if err := mcpclient.SaveConfig(s.path(), cfg); err != nil {
		httpx.Error(w, r, 500, "Failed to update MCP server: "+err.Error())
		return nil
	}
	s.refresh("updating")
	o := jsonx.NewObject()
	o.Set("id", final)
	o.Set("name", final)
	o.Set("config", servers.Val(final))
	o.Set("enabled", true)
	o.Set("status", "connecting")
	now := s.now()
	o.Set("installedAt", now)
	o.Set("updatedAt", now)
	httpx.JSON(w, r, 200, o)
	return nil
}

func (s *Service) delete(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Owned != nil && !s.Owned() {
		return httpx.ErrDefer
	}
	id := router.Param(r, "id")
	defer mcpclient.LockConfig()()
	cfg, servers, err := s.read()
	if err != nil {
		return httpx.ErrDefer
	}
	_, found, ok := lookup(servers, id)
	if !ok {
		return httpx.ErrDefer
	}
	if !found {
		httpx.Error(w, r, 404, "MCP server not found")
		return nil
	}
	servers.Delete(id)
	if err := mcpclient.SaveConfig(s.path(), cfg); err != nil {
		httpx.Error(w, r, 500, "Failed to delete MCP server: "+err.Error())
		return nil
	}
	httpx.NoContent(w)
	s.refresh("deleting")
	return nil
}
