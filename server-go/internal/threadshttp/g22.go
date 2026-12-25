package threadshttp

// G22: a deleted thread's cleanup (server.ts deletedThreadEffects) in Go
// while the lazy Node child is idle. Node's half has nothing to do then —
// no generation, no ACP session and no /ws/threads client of its own —
// except what Go does here:
//
//   - the chat's own folder (trashOrphanedChatWorkspace): a session or
//     incognito workspace no thread uses any more, under Alma's own roots,
//     goes to the trash (internal/trash) and its row is deleted; a failed
//     move leaves both, as Node's catch does. Where Go has no trash
//     (Windows), such a delete still asks Node;
//   - the thread's terminal sessions (Go's terminal manager, KillThread);
//   - thread_deleted, through ThreadSync (Go's hub while Node is idle).
//
// ALMA_NODE_GEN_LAZY_THREADS=1 sends it to Node (threads-rt `deleted`), as
// before.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/trash"
)

// trashItem is trash.Item (tests replace it).
var trashItem = trash.Item

// deletedEffects runs Node's half of a delete Go committed: in Go while
// Node is idle, else threads-rt `deleted`.
func (s *Service) deletedEffects(ctx context.Context, db *sql.DB, id, workspaceID, tag string) {
	if s.NodeIdle != nil && s.NodeIdle() && os.Getenv("ALMA_NODE_GEN_LAZY_THREADS") != "1" && s.ThreadSync != nil {
		if s.trashOrphanedChat(ctx, db, workspaceID) {
			if s.KillThread != nil {
				s.KillThread(id)
			}
			ev := jsonx.NewObject()
			ev.Set("id", id)
			s.broadcast(ctx, "thread_deleted", ev)
			log.Printf("[%s] delete thread %s: cleanup in Go (Node idle)", tag, id)
			return
		}
	}
	if _, err := s.threadsRT(ctx, "deleted", "threadId", id, "workspaceId", workspaceID); err != nil {
		log.Printf("[%s] delete thread %s: Node's cleanup did not answer: %v", tag, id, err)
	}
}

// trashOrphanedChat is trashOrphanedChatWorkspace; false = the folder needs
// Node's trash (Go has none here).
func (s *Service) trashOrphanedChat(ctx context.Context, db *sql.DB, workspaceID string) bool {
	if workspaceID == "" {
		return true
	}
	p, ok := s.orphanedChat(ctx, db, workspaceID)
	if !ok {
		return true
	}
	if _, err := os.Stat(p); err == nil {
		if err := trashItem(p); err != nil {
			if errors.Is(err, trash.ErrUnsupported) {
				return false
			}
			log.Printf("[DeleteThread] Could not move chat workspace to Trash: %s %v", p, err)
			return true
		}
	}
	if err := deleteWorkspaceRow(ctx, db, workspaceID); err != nil {
		log.Printf("[DeleteThread] Could not delete chat workspace %s: %v", workspaceID, err)
	}
	return true
}

// orphanedChat is databaseService.orphanedChatWorkspace: the folder of a
// session or temporary workspace (not listed, not a worktree) that no
// thread uses, when it lies under Alma's own roots for it.
func (s *Service) orphanedChat(ctx context.Context, db *sql.DB, id string) (string, bool) {
	var p sql.NullString
	var show, worktree, session, temporary sql.NullBool
	err := db.QueryRowContext(ctx, `SELECT "path", "show_in_list", "is_worktree", "is_session", "is_temporary" FROM "workspaces" WHERE "id" = ?`, id).
		Scan(&p, &show, &worktree, &session, &temporary)
	if err != nil || p.String == "" || show.Bool || worktree.Bool || (!session.Bool && !temporary.Bool) {
		return "", false
	}
	var n int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM "chat_threads" WHERE "workspace_id" = ? OR "artifact_workspace_id" = ?`, id, id).Scan(&n); err != nil || n > 0 {
		return "", false
	}
	if trashedThreadUses(ctx, db, id) {
		return "", false // a chat in Recently Deleted keeps its folder until purged
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false
	}
	documents := filepath.Join(home, "Documents")
	var roots []string
	if session.Bool {
		roots = []string{sessionRoot(ctx, db, home, documents), filepath.Join(documents, "Astra")}
	} else {
		if s.DataDir == "" {
			return "", false
		}
		roots = []string{filepath.Join(s.DataDir, "workspaces")}
	}
	resolved, err := filepath.Abs(p.String)
	if err != nil {
		return "", false
	}
	for _, root := range roots {
		r, err := filepath.Abs(root)
		if err == nil && strings.HasPrefix(resolved, r+string(filepath.Separator)) {
			return p.String, true
		}
	}
	return "", false
}

// sessionRoot is getSessionWorkspaceRoot: general.sessionWorkspaceRoot
// (a leading ~ is the home folder), else <documents>/Alma.
func sessionRoot(ctx context.Context, db *sql.DB, home, documents string) string {
	var raw sql.NullString
	if db.QueryRowContext(ctx, `SELECT settings_data FROM app_settings WHERE id = 'default'`).Scan(&raw) == nil && raw.Valid {
		var v struct {
			General struct {
				SessionWorkspaceRoot any `json:"sessionWorkspaceRoot"`
			} `json:"general"`
		}
		if json.Unmarshal([]byte(raw.String), &v) == nil {
			if c, ok := v.General.SessionWorkspaceRoot.(string); ok {
				c = strings.TrimFunc(c, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' })
				if c != "" {
					if c == "~" || strings.HasPrefix(c, "~/") || strings.HasPrefix(c, `~\`) {
						c = home + c[1:]
					}
					return c
				}
			}
		}
	}
	return filepath.Join(documents, "Astra")
}

// deleteWorkspaceRow is databaseService.deleteWorkspace for a workspace no
// thread uses and whose folder is gone: the threads are detached and the
// row deleted in one transaction (foreign keys on: preview_servers rows
// cascade).
func deleteWorkspaceRow(ctx context.Context, db *sql.DB, id string) error {
	return writeTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE chat_threads SET workspace_id = NULL WHERE workspace_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE chat_threads SET artifact_workspace_id = NULL WHERE artifact_workspace_id = ?`, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM workspaces WHERE id = ?`, id)
		return err
	})
}

// SessionRoot is getSessionWorkspaceRoot for a session workspace Go
// provisions (documents = ~/Documents, as Node's headless app.getPath).
func SessionRoot(ctx context.Context, db *sql.DB) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return sessionRoot(ctx, db, home, filepath.Join(home, "Documents")), nil
}
