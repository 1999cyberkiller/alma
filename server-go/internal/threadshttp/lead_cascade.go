package threadshttp

// Parent -> child GTD status cascade for Lead threads (X: @CaptainXTop).
// Parity partner: electron/lead-status-cascade.ts.

import (
	"database/sql"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const maxLeadCascadeDepth = 8

type leadCascadeRec struct {
	by   string
	to   string
	from string
}

func metaGtdStatus(meta any) string {
	if o, ok := jsonx.AsObject(meta); ok {
		if s, ok := o.Val("gtdStatus").(string); ok && s != "" {
			return s
		}
	}
	return "inbox"
}

func parseLeadCascadeRec(meta any) (leadCascadeRec, bool) {
	o, ok := jsonx.AsObject(meta)
	if !ok {
		return leadCascadeRec{}, false
	}
	raw, ok := jsonx.AsObject(o.Val("leadStatusCascade"))
	if !ok {
		return leadCascadeRec{}, false
	}
	by, _ := raw.Val("by").(string)
	to, _ := raw.Val("to").(string)
	from, _ := raw.Val("from").(string)
	if by == "" || (to != "done" && to != "archived") {
		return leadCascadeRec{}, false
	}
	if from == "" {
		from = "inbox"
	}
	return leadCascadeRec{by: by, to: to, from: from}, true
}

// collectLeadDescendantsTx BFS-collects all Alma Lead descendants of parentID
// from both SQLite metadata.leadParentId and the optional leadChildrenFn (leads.json).
func collectLeadDescendantsTx(tx dbtx, parentID string, leadChildrenFn func(string) []string) ([]string, error) {
	if parentID == "" {
		return nil, nil
	}
	type node struct {
		id    string
		depth int
	}
	seen := map[string]bool{parentID: true}
	var out []string
	queue := []node{{id: parentID, depth: 0}}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.depth >= maxLeadCascadeDepth {
			continue
		}
		var direct []string
		rows, err := tx.Query(`SELECT "id" FROM "chat_threads" WHERE json_valid("metadata") AND json_extract("metadata", '$.leadParentId') = ?`, cur.id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var cid string
			if err := rows.Scan(&cid); err != nil {
				rows.Close()
				return nil, err
			}
			direct = append(direct, cid)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if leadChildrenFn != nil {
			direct = append(direct, leadChildrenFn(cur.id)...)
		}
		for _, cid := range direct {
			if cid == "" || seen[cid] {
				continue
			}
			seen[cid] = true
			out = append(out, cid)
			queue = append(queue, node{id: cid, depth: cur.depth + 1})
		}
	}
	return out, nil
}

// clearManualCascadeProvenance clears metadata.leadStatusCascade when a caller
// explicitly changes a thread's own gtdStatus without supplying leadStatusCascade,
// so a later Undo/Unarchive on the parent will not overwrite the user's manual edit.
func clearManualCascadeProvenance(existing *jsonx.Object, prevStatus string, updates *jsonx.Object) {
	if existing == nil || updates == nil {
		return
	}
	m, has := updates.Get("metadata")
	if !has {
		return
	}
	mo, ok := jsonx.AsObject(m)
	if !ok {
		return
	}
	nextRaw, hasStatus := mo.Val("gtdStatus").(string)
	if !hasStatus || nextRaw == "" || mo.Has("leadStatusCascade") {
		return
	}
	if nextRaw == prevStatus {
		return
	}
	if _, hasPrev := parseLeadCascadeRec(existing.Val("metadata")); !hasPrev {
		return
	}
	cp := mo.Clone()
	cp.Set("leadStatusCascade", nil)
	updates.Set("metadata", cp)
}

// applyLeadStatusCascadeTx applies forward cascade (done / archived) or undo/restore
// cascade to parentID's Lead descendants inside tx. Returns updated child rows to broadcast.
func applyLeadStatusCascadeTx(
	tx dbtx,
	parentID, prevStatus, newStatus string,
	leadChildrenFn func(string) []string,
	busyFn func(string) bool,
	autoArchivedAt string,
) ([]*jsonx.Object, error) {
	if parentID == "" || prevStatus == newStatus {
		return nil, nil
	}
	if newStatus == "done" || newStatus == "archived" {
		kids, err := collectLeadDescendantsTx(tx, parentID, leadChildrenFn)
		if err != nil {
			return nil, err
		}
		var updated []*jsonx.Object
		for _, cid := range kids {
			child, err := threadsTable.One(tx, `WHERE "id" = ?`, cid)
			if err != nil || child == nil {
				continue
			}
			childStatus := metaGtdStatus(child.Val("metadata"))
			if newStatus == "done" {
				if childStatus == "done" || childStatus == "archived" {
					continue
				}
			} else {
				if childStatus == "archived" {
					continue
				}
				if jsonx.Truthy(child.Val("isGenerating")) || (busyFn != nil && busyFn(cid)) {
					continue
				}
			}
			cas := jsonx.NewObject()
			cas.Set("by", parentID)
			cas.Set("to", newStatus)
			cas.Set("from", childStatus)
			patch := jsonx.NewObject()
			patch.Set("gtdStatus", newStatus)
			patch.Set("leadStatusCascade", cas)
			if newStatus == "archived" {
				patch.Set("archivedFrom", childStatus)
				if autoArchivedAt != "" {
					patch.Set("autoArchivedAt", autoArchivedAt)
				}
			}
			upd := jsonx.NewObject()
			upd.Set("metadata", patch)
			row, err := updateRow(tx, cid, upd, true)
			if err != nil || row == nil {
				continue
			}
			updated = append(updated, row)
		}
		return updated, nil
	}

	restoringDone := prevStatus == "done" && newStatus != "done" && newStatus != "archived"
	restoringArchived := prevStatus == "archived" && newStatus != "archived"
	if !restoringDone && !restoringArchived {
		return nil, nil
	}
	kids, err := collectLeadDescendantsTx(tx, parentID, leadChildrenFn)
	if err != nil {
		return nil, err
	}
	var updated []*jsonx.Object
	for _, cid := range kids {
		child, err := threadsTable.One(tx, `WHERE "id" = ?`, cid)
		if err != nil || child == nil {
			continue
		}
		if metaGtdStatus(child.Val("metadata")) != prevStatus {
			continue
		}
		rec, ok := parseLeadCascadeRec(child.Val("metadata"))
		if !ok || rec.by != parentID || rec.to != prevStatus {
			continue
		}
		restoreTo := rec.from
		if restoreTo == "" || restoreTo == prevStatus {
			restoreTo = "inbox"
		}
		patch := jsonx.NewObject()
		patch.Set("gtdStatus", restoreTo)
		patch.Set("leadStatusCascade", nil)
		if prevStatus == "archived" {
			patch.Set("archivedFrom", nil)
		}
		upd := jsonx.NewObject()
		upd.Set("metadata", patch)
		row, err := updateRow(tx, cid, upd, true)
		if err != nil || row == nil {
			continue
		}
		updated = append(updated, row)
	}
	return updated, nil
}

// LinkLeadParentTx stamps metadata.leadParentId = leadThreadID on childThreadID
// if both threads exist, no cycle would be formed, and it is not already set to
// the same parent. Returns the updated row (nil if unchanged/skipped).
func LinkLeadParentTx(tx dbtx, childThreadID, leadThreadID string) (*jsonx.Object, error) {
	childThreadID = strings.TrimSpace(childThreadID)
	leadThreadID = strings.TrimSpace(leadThreadID)
	if childThreadID == "" || leadThreadID == "" || childThreadID == leadThreadID {
		return nil, nil
	}
	child, err := threadsTable.One(tx, `WHERE "id" = ?`, childThreadID)
	if err != nil || child == nil {
		return nil, err
	}
	parent, err := threadsTable.One(tx, `WHERE "id" = ?`, leadThreadID)
	if err != nil || parent == nil {
		return nil, err
	}
	if mo, ok := jsonx.AsObject(child.Val("metadata")); ok {
		if cur, _ := mo.Val("leadParentId").(string); cur == leadThreadID {
			return nil, nil
		}
	}
	// Cycle guard: walk leadParentId ancestors from leadThreadID.
	seen := map[string]bool{childThreadID: true}
	cur := leadThreadID
	for step := 0; cur != "" && step <= maxLeadCascadeDepth+4; step++ {
		if seen[cur] {
			return nil, nil
		}
		seen[cur] = true
		var next sql.NullString
		if err := tx.QueryRow(`SELECT CASE WHEN json_valid("metadata") THEN json_extract("metadata", '$.leadParentId') END FROM "chat_threads" WHERE "id" = ?`, cur).Scan(&next); err != nil {
			break
		}
		cur = next.String
	}
	patch := jsonx.NewObject()
	patch.Set("leadParentId", leadThreadID)
	upd := jsonx.NewObject()
	upd.Set("metadata", patch)
	row, err := updateRow(tx, childThreadID, upd, true)
	if err != nil {
		return nil, nil // malformed JSON on unrelated columns: skip gracefully
	}
	return row, nil
}

// LeadArchivePatch is lead-status-cascade.ts leadArchivePatch: the metadata
// patch that makes an Alma chat follow `astra-app lead archive` (Discord:
// bastijr). Archiving a child in the lead panel archives the chat itself at
// once, generating or not, so the panel never shows "working · [archived]"
// over a chat left in the active list; bringing it back restores only what
// this lead archived. by is the lead's ref; nil: nothing to change.
func LeadArchivePatch(meta any, by string, archived bool) *jsonx.Object {
	if by == "" {
		return nil
	}
	status := metaGtdStatus(meta)
	p := jsonx.NewObject()
	if archived {
		if status == "archived" {
			return nil
		}
		cas := jsonx.NewObject()
		cas.Set("by", by)
		cas.Set("to", "archived")
		cas.Set("from", status)
		p.Set("gtdStatus", "archived")
		p.Set("archivedFrom", status)
		p.Set("leadStatusCascade", cas)
		return p
	}
	if status != "archived" {
		return nil
	}
	rec, ok := parseLeadCascadeRec(meta)
	if !ok || rec.by != by || rec.to != "archived" {
		return nil
	}
	restoreTo := rec.from
	if restoreTo == "" || restoreTo == "archived" {
		restoreTo = "inbox"
	}
	p.Set("gtdStatus", restoreTo)
	p.Set("archivedFrom", nil)
	p.Set("leadStatusCascade", nil)
	return p
}

// LeadArchiveTx applies LeadArchivePatch to thread id inside tx (metadata
// only, updated_at kept). Returns the updated row to broadcast; nil when
// the thread is gone or nothing changed.
func LeadArchiveTx(tx dbtx, id, by string, archived bool) (*jsonx.Object, error) {
	t, err := threadsTable.One(tx, `WHERE "id" = ?`, id)
	if err != nil || t == nil {
		return nil, err
	}
	patch := LeadArchivePatch(t.Val("metadata"), by, archived)
	if patch == nil {
		return nil, nil
	}
	upd := jsonx.NewObject()
	upd.Set("metadata", patch)
	return updateRow(tx, id, upd, true)
}
