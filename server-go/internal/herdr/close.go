package herdr

// POST /api/herdr/close (`astra-app herdr close`): the chat's tab closes, or its
// whole workspace when `astra-app herdr new` opened that workspace and this is
// its last chat. The checks, the choice and the opened list run here; the
// hub call is Node's (B88's bridge op). On a machine with no herdr while
// the lazy Node child is idle, the offline answer comes from here too.

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// offlineIdle answers a hub route's `!svc.hub.isOnline()` 502 while Node is
// idle and the machine has no herdr; false leaves the route to the hub.
func (s *Service) offlineIdle(w http.ResponseWriter, r *http.Request) bool {
	reason, ok := s.idleReason(r.Context())
	if !ok {
		return false
	}
	if reason == "" {
		reason = "herdr is not running"
	}
	rpcError(w, r, 502, "herdr_unavailable", reason)
	return true
}

func (s *Service) idleReason(ctx context.Context) (string, bool) {
	if s.Idle == nil {
		return "", false
	}
	e, ok := s.Idle(ctx)
	if !ok {
		return "", false
	}
	reason, _, ok := idleOffline(e, runtime.GOOS)
	return reason, ok
}

// forgetOpened is opened.ts forgetOpened: the file is rewritten only when
// it lists id. A failed write throws in Node, inside the route's try.
func (s *Service) forgetOpened(id string) error {
	ids := s.readOpened()
	if !slices.Contains(ids, id) {
		return nil
	}
	keep := []string{}
	for _, v := range ids {
		if v != id {
			keep = append(keep, v)
		}
	}
	b, _ := json.Marshal(keep)
	file := s.openedFile()
	tmp := file + "." + strconv.Itoa(os.Getpid()) + ".tmp"
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

// closeChat is POST /api/herdr/close.
func (s *Service) closeChat(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	pane := ""
	if p, ok := b.Val("pane").(string); ok {
		pane = normalizePaneRef(jsTrim(p))
	}
	if pane == "" {
		rpcError(w, r, 400, "bad_request", "expected {pane}")
		return nil
	}
	if s.offlineIdle(w, r) {
		return nil
	}
	h := s.session(r)
	st, err := h.state(true, false, false)
	if err != nil {
		return hubFailed(w, r, err)
	}
	if !st.online {
		offline(w, r, st)
		return nil
	}
	snap, ok := parseSnap(st.snapshot)
	if !ok {
		return httpx.ErrDefer
	}
	var ws *workspaceSummary
	var chat *chatSummary
	all := listWorkspaces(snap)
	for i := range all {
		for j := range all[i].chats {
			if all[i].chats[j].pane == pane {
				ws, chat = &all[i], &all[i].chats[j]
				break
			}
		}
		if ws != nil {
			break
		}
	}
	if ws == nil {
		rpcError(w, r, 200, "not_found", "no herdr chat "+pane+"; run `astra-app herdr chats`")
		return nil
	}
	others := 0
	for _, c := range ws.chats {
		if c.tabID != chat.tabID {
			others++
		}
	}
	ours := slices.Contains(s.readOpened(), ws.id)
	whole := ours && others == 0
	p := jsonx.NewObject()
	if whole {
		p.Set("workspace_id", ws.id)
		if _, _, err := h.call("workspace.close", p, 0); err != nil {
			return hubFailed(w, r, err)
		}
		if err := s.forgetOpened(ws.id); err != nil {
			rpcError(w, r, 502, "herdr_unavailable", "Error: "+err.Error())
			return nil
		}
	} else {
		p.Set("tab_id", chat.tabID)
		if _, _, err := h.call("tab.close", p, 0); err != nil {
			return hubFailed(w, r, err)
		}
	}
	h.kick()
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("pane_id", pane)
	o.Set("workspace_id", ws.id)
	o.Set("workspace", ws.label)
	o.Set("closed_workspace", whole)
	switch {
	case whole:
		o.Set("kept", nil)
	case ours:
		o.Set("kept", "other_chats")
	default:
		o.Set("kept", "not_opened_by_new")
	}
	httpx.JSON(w, r, 200, o)
	return nil
}
