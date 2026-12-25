package server

// Leads and legion live where Node kept them: app.getPath('userData')
// (server.ts: <userData>/leads/leads.json, <userData>/legion/legion.json),
// the folder chat_threads.db is in. G159/G160 put them under
// ~/.config/astra-app instead, so on every system an update showed no leads and
// no squads (Discord: Harry, Windows: %APPDATA%\alma\leads). What was made
// in that folder since is merged back once (adoptConfigStore).

import (
	"log"
	"os"
	"path/filepath"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/store"
)

// userDataDir is <userData>/<name>: dataDir (chat_threads.db's folder, else
// the default). ALMA_USER_DATA_DIR still wins, as in userConfigDir, so a
// test or a dev run keeps to its own folder.
func userDataDir(dataDir, name string) string {
	if d := os.Getenv("ALMA_USER_DATA_DIR"); d != "" {
		return filepath.Join(d, name)
	}
	if dataDir == "" {
		dataDir = store.DataDir()
	}
	return filepath.Join(dataDir, name)
}

// leadsFile is LeadService's store.
func (s *Server) leadsFile() string {
	return filepath.Join(userDataDir(s.cfg.DataDir, "leads"), "leads.json")
}

// legionFile is LegionService's store.
func (s *Server) legionFile() string {
	return filepath.Join(userDataDir(s.cfg.DataDir, "legion"), "legion.json")
}

// adoptConfigStore merges what G159/G160 wrote at ~/.config/astra-app/<name>/
// <file> into the store at want, then renames that file aside (.moved) so
// it is merged once. Nothing happens when they are the same file.
func adoptConfigStore(want, name string, merge func(into, from *jsonx.Object)) {
	home, err := os.UserHomeDir()
	if err != nil || os.Getenv("ALMA_USER_DATA_DIR") != "" {
		return
	}
	old := filepath.Join(home, ".config", "astra-app", name, filepath.Base(want))
	adoptStore(old, want, merge)
}

func adoptStore(old, want string, merge func(into, from *jsonx.Object)) {
	if a, err := filepath.Abs(old); err == nil {
		if b, err := filepath.Abs(want); err == nil && a == b {
			return
		}
	}
	raw, err := os.ReadFile(old)
	if err != nil {
		return
	}
	from, ok := parseObj(raw)
	if !ok {
		return
	}
	into := from
	if cur, err := os.ReadFile(want); err == nil {
		o, ok := parseObj(cur)
		if !ok {
			log.Printf("[userdata] %s is not JSON: %s left where it is", want, old)
			return
		}
		merge(o, from)
		into = o
	}
	if err := os.MkdirAll(filepath.Dir(want), 0o755); err != nil {
		log.Printf("[userdata] %v", err)
		return
	}
	tmp := want + ".adopt.tmp"
	if err := os.WriteFile(tmp, append(jsonx.MarshalIndent(into, " "), '\n'), 0o644); err != nil {
		log.Printf("[userdata] %v", err)
		return
	}
	if err := os.Rename(tmp, want); err != nil {
		log.Printf("[userdata] %v", err)
		return
	}
	if err := os.Rename(old, old+".moved"); err != nil {
		log.Printf("[userdata] %v", err)
	}
	log.Printf("[userdata] merged %s into %s", old, want)
}

func parseObj(b []byte) (*jsonx.Object, bool) {
	v, err := jsonx.Parse(b)
	if err != nil {
		return nil, false
	}
	o, ok := v.(*jsonx.Object)
	return o, ok
}

// mergeKeyed adds from's keyed entries (leads: ref → lead) that into does
// not have, and takes from's where it was updated later.
func mergeKeyed(into, from *jsonx.Object, key string) {
	src, ok := from.Val(key).(*jsonx.Object)
	if !ok {
		return
	}
	dst, ok := into.Val(key).(*jsonx.Object)
	if !ok {
		into.Set(key, src)
		return
	}
	for _, k := range src.Keys() {
		v := src.Val(k)
		if cur := dst.Val(k); cur != nil {
			if updatedAt(v) <= updatedAt(cur) {
				continue
			}
		}
		dst.Set(k, v)
	}
}

func updatedAt(v any) float64 {
	if o, ok := v.(*jsonx.Object); ok {
		if n, ok := o.Val("updatedAt").(float64); ok {
			return n
		}
	}
	return 0
}

// mergeList appends from's entries of a list that into does not hold:
// the same id when they have one, else the same JSON.
func mergeList(into, from *jsonx.Object, key string) {
	src, ok := from.Val(key).([]any)
	if !ok {
		return
	}
	dst, _ := into.Val(key).([]any)
	seen := map[string]bool{}
	ident := func(v any) string {
		if o, ok := v.(*jsonx.Object); ok {
			if id, ok := o.Val("id").(string); ok && id != "" {
				return "id:" + id
			}
		}
		return jsonx.MarshalString(v)
	}
	for _, v := range dst {
		seen[ident(v)] = true
	}
	for _, v := range src {
		if !seen[ident(v)] {
			dst = append(dst, v)
			seen[ident(v)] = true
		}
	}
	into.Set(key, dst)
}

func mergeLeads(into, from *jsonx.Object) {
	mergeKeyed(into, from, "leads")
	mergeList(into, from, "handoffs")
}

func mergeLegion(into, from *jsonx.Object) {
	for _, k := range []string{"units", "squads", "ops"} {
		mergeList(into, from, k)
	}
}
