/**
 * Parent -> child GTD status cascade for Lead threads (X: @CaptainXTop).
 *
 * When a Lead main conversation transitions to `done` or `archived`, its Alma
 * Lead child threads (and nested descendants) follow to that status, recording
 * `metadata.leadStatusCascade = { by, to, from }` so Undo / Unarchive on the
 * parent restores only the children it cascaded without clobbering unrelated
 * or manually-reopened threads.
 *
 * Parity partner: server-go/internal/threadshttp/lead_cascade.go.
 */

export interface LeadStatusCascadeRecord {
    by: string;
    to: 'done' | 'archived';
    from: string;
}

export interface LeadCascadeThreadRow {
    id: string;
    isGenerating?: boolean;
    metadata?: Record<string, unknown> | null;
}

export interface LeadCascadeStore {
    getThread(id: string): LeadCascadeThreadRow | null | undefined;
    /** Direct children persisted in SQLite (`metadata.leadParentId == parentId`). */
    childIdsByParentMeta(parentId: string): string[];
    /** Direct Alma children known to LeadService / leads.json (active or lead-archived). */
    childIdsByLeadStore?(parentId: string): string[];
    /** Whether a thread is actively generating (generation registry + DB flag). */
    isGenerating?(id: string): boolean;
    /** Merge metadata patch with skipUpdatedAt: true and return the updated row to broadcast. */
    patchMetadata(id: string, patch: Record<string, unknown>): unknown;
}

const MAX_CASCADE_DEPTH = 8;

export function normalizedGtdStatus(meta: Record<string, unknown> | null | undefined): string {
    const s = meta && typeof meta.gtdStatus === 'string' ? meta.gtdStatus : '';
    return s || 'inbox';
}

export function parseCascadeRecord(meta: Record<string, unknown> | null | undefined): LeadStatusCascadeRecord | null {
    const raw = meta?.leadStatusCascade;
    if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
    const o = raw as Record<string, unknown>;
    const by = typeof o.by === 'string' ? o.by : '';
    const to = o.to === 'done' || o.to === 'archived' ? o.to : null;
    const from = typeof o.from === 'string' && o.from ? o.from : 'inbox';
    if (!by || !to) return null;
    return { by, to, from };
}

/**
 * The metadata patch that makes an Alma thread follow `astra-app lead archive`
 * (Discord: bastijr): archiving a child in the lead panel archives the chat
 * itself at once, generating or not, so the panel never shows
 * "working · [archived]" over a chat that stays in the active list.
 * Bringing it back restores only what this lead archived. `by` is the lead's
 * ref. null: nothing to change.
 */
export function leadArchivePatch(
    meta: Record<string, unknown> | null | undefined,
    by: string,
    archived: boolean
): Record<string, unknown> | null {
    if (!by) return null;
    const status = normalizedGtdStatus(meta);
    if (archived) {
        if (status === 'archived') return null;
        return { gtdStatus: 'archived', archivedFrom: status, leadStatusCascade: { by, to: 'archived', from: status } };
    }
    if (status !== 'archived') return null;
    const rec = parseCascadeRecord(meta);
    if (!rec || rec.by !== by || rec.to !== 'archived') return null;
    const restoreTo = rec.from && rec.from !== 'archived' ? rec.from : 'inbox';
    return { gtdStatus: restoreTo, archivedFrom: null, leadStatusCascade: null };
}

/**
 * BFS all Alma Lead descendants of `parentId` from both persisted
 * `metadata.leadParentId` and `leads.json`, guarding against cycles.
 */
export function collectLeadDescendants(parentId: string, store: Pick<LeadCascadeStore, 'childIdsByParentMeta' | 'childIdsByLeadStore'>): string[] {
    if (!parentId) return [];
    const seen = new Set<string>([parentId]);
    const out: string[] = [];
    const queue: { id: string; depth: number }[] = [{ id: parentId, depth: 0 }];
    while (queue.length > 0) {
        const cur = queue.shift()!;
        if (cur.depth >= MAX_CASCADE_DEPTH) continue;
        const direct = [...store.childIdsByParentMeta(cur.id), ...(store.childIdsByLeadStore?.(cur.id) ?? [])];
        for (const cid of direct) {
            if (!cid || seen.has(cid)) continue;
            seen.add(cid);
            out.push(cid);
            queue.push({ id: cid, depth: cur.depth + 1 });
        }
    }
    return out;
}

/**
 * Apply forward cascade (`done` / `archived`) or undo/restore cascade on
 * `parentId`'s Lead descendants after `parentId` transitioned from `prevStatus`
 * to `newStatus`. Returns the updated child rows to broadcast as `thread_updated`.
 */
export function applyLeadStatusCascade(
    parentId: string,
    prevStatus: string,
    newStatus: string,
    store: LeadCascadeStore,
    opts?: { autoArchivedAt?: string }
): unknown[] {
    if (!parentId || prevStatus === newStatus) return [];

    // Forward cascade: parent moved to `done` or `archived`.
    if (newStatus === 'done' || newStatus === 'archived') {
        const descendants = collectLeadDescendants(parentId, store);
        const updatedRows: unknown[] = [];
        for (const cid of descendants) {
            const child = store.getThread(cid);
            if (!child) continue;
            const childStatus = normalizedGtdStatus(child.metadata);
            if (newStatus === 'done') {
                if (childStatus === 'done' || childStatus === 'archived') continue;
            } else {
                // archived: skip already archived or actively generating children
                if (childStatus === 'archived') continue;
                if (child.isGenerating || store.isGenerating?.(cid)) continue;
            }
            const patch: Record<string, unknown> = {
                gtdStatus: newStatus,
                leadStatusCascade: { by: parentId, to: newStatus, from: childStatus } satisfies LeadStatusCascadeRecord,
            };
            if (newStatus === 'archived') {
                patch.archivedFrom = childStatus;
                if (opts?.autoArchivedAt) patch.autoArchivedAt = opts.autoArchivedAt;
            }
            const updated = store.patchMetadata(cid, patch);
            if (updated) updatedRows.push(updated);
        }
        return updatedRows;
    }

    // Undo / restore cascade: parent moved away from `done` (to non-archived) or away from `archived`.
    const restoringDone = prevStatus === 'done' && newStatus !== 'done' && newStatus !== 'archived';
    const restoringArchived = prevStatus === 'archived' && newStatus !== 'archived';
    if (!restoringDone && !restoringArchived) return [];

    const descendants = collectLeadDescendants(parentId, store);
    const updatedRows: unknown[] = [];
    for (const cid of descendants) {
        const child = store.getThread(cid);
        if (!child) continue;
        const childStatus = normalizedGtdStatus(child.metadata);
        if (childStatus !== prevStatus) continue;
        const rec = parseCascadeRecord(child.metadata);
        if (!rec || rec.by !== parentId || rec.to !== prevStatus) continue;
        const restoreTo = rec.from && rec.from !== prevStatus ? rec.from : 'inbox';
        const patch: Record<string, unknown> = {
            gtdStatus: restoreTo,
            leadStatusCascade: null,
        };
        if (prevStatus === 'archived') {
            patch.archivedFrom = null;
        }
        const updated = store.patchMetadata(cid, patch);
        if (updated) updatedRows.push(updated);
    }
    return updatedRows;
}

/**
 * Checks whether setting `childId`'s `leadParentId = parentId` would create a cycle.
 */
export function wouldCreateLeadCycle(
    childId: string,
    parentId: string,
    getParent: (id: string) => string | null | undefined
): boolean {
    if (!childId || !parentId || childId === parentId) return true;
    const seen = new Set<string>([childId]);
    let cur: string | null | undefined = parentId;
    for (let depth = 0; cur && depth <= MAX_CASCADE_DEPTH + 4; depth++) {
        if (seen.has(cur)) return true;
        seen.add(cur);
        cur = getParent(cur);
    }
    return false;
}
