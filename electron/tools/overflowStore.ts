/**
 * Tool-output overflow store.
 *
 * When `cleanToolResult` compacts a large string field (web page markdown, bash
 * stdout, search results, …) the dropped tail is normally lost — and because that
 * content is ephemeral (a network fetch, a command run), recovering it means
 * re-fetching / re-running, which burns tokens. Instead we spill the *full*
 * pre-compaction value to a file and put its path into the compaction marker, so
 * the model can read exactly the slice it needs with `Read offset/limit` or grep.
 *
 * Spills only happen on overflow (the common case is a no-op), are content-addressed
 * (same content → same file, written once even across the cleaner's scale-down loop),
 * and the directory is pruned opportunistically so it can't grow without bound.
 */
import * as path from 'node:path';
import * as fs from 'node:fs';
import * as os from 'node:os';
import { createHash } from 'node:crypto';

export const OVERFLOW_DIR = path.join(os.homedir(), '.config', 'astra-app', 'tool-overflow');

// No size floor: a spill is asked for only when content is being dropped, and a
// floor (it was 2,000 chars) lost exactly the output the cleaner cut below it —
// a 1,500-char result trimmed to 900, or 101 short lines cut to 100, kept no
// original (Discord: kenton).

// Directory growth caps. Pruned oldest-first when either is exceeded.
const MAX_FILES = 200;
const MAX_TOTAL_BYTES = 100 * 1024 * 1024; // 100MB

// Opt-out hatch for headless / constrained environments.
const ENABLED = process.env.ALMA_TOOL_OVERFLOW !== '0';
/** go-bridge(turns) B7: a Go turn's cleaner spills only when this process would. */
export const OVERFLOW_ENABLED = ENABLED;

/**
 * The local archive file a compaction marker points at, or null. Archives live on
 * this machine even when the thread's workspace is remote, so Read must open them
 * here: sent to the remote host the path is always "File does not exist."
 */
export function localOverflowArchivePath(targetPath: string): string | null {
    const expanded = targetPath.startsWith('~/') ? path.join(os.homedir(), targetPath.slice(2)) : targetPath;
    if (!path.isAbsolute(expanded)) return null;
    const resolved = path.resolve(expanded);
    return path.dirname(resolved) === OVERFLOW_DIR ? resolved : null;
}

export interface SpillResult {
    path: string;
    bytes: number;
    lines: number;
}

function extForField(fieldKey?: string): string {
    switch (fieldKey) {
        case 'markdown':
            return 'md';
        case 'stdout':
        case 'stderr':
        case 'output':
        case 'rawOutput':
            return 'log';
        default:
            return 'txt';
    }
}

function sanitize(part: string): string {
    return part.replace(/[^a-zA-Z0-9_-]/g, '').slice(0, 40) || 'field';
}

function countLines(content: string): number {
    let lines = 1;
    for (let i = 0; i < content.length; i++) {
        if (content.charCodeAt(i) === 10) lines++;
    }
    return lines;
}

/**
 * Spill `content` to a file and return a pointer, or `null` if it's empty,
 * disabled, or the write failed. Never throws — a spill failure must not break
 * the tool result it's annotating.
 */
export function spillOverflow(opts: { toolName: string; fieldKey?: string; content: string }): SpillResult | null {
    const { toolName, fieldKey, content } = opts;
    if (!ENABLED || !content) {
        return null;
    }

    try {
        fs.mkdirSync(OVERFLOW_DIR, { recursive: true });

        const hash = createHash('sha1').update(content).digest('hex').slice(0, 12);
        const name = `${sanitize(toolName)}-${sanitize(fieldKey ?? 'field')}-${hash}.${extForField(fieldKey)}`;
        const filePath = path.join(OVERFLOW_DIR, name);

        // Content-addressed: if a file with this content already exists, reuse it.
        // This makes the call idempotent across the cleaner's scale-down loop, which
        // re-runs compaction on the same source value multiple times.
        let bytes: number;
        try {
            bytes = fs.statSync(filePath).size;
        } catch {
            fs.writeFileSync(filePath, content, 'utf8');
            bytes = Buffer.byteLength(content, 'utf8');
        }

        schedulePrune();
        return { path: filePath, bytes, lines: countLines(content) };
    } catch {
        return null;
    }
}

let prunePending = false;

/** Debounced async prune so spilling never blocks on directory housekeeping. */
function schedulePrune(): void {
    if (prunePending) return;
    prunePending = true;
    setTimeout(() => {
        prunePending = false;
        try {
            pruneOverflowDir();
        } catch {
            /* best-effort */
        }
    }, 0);
}

function pruneOverflowDir(): void {
    const entries = fs.readdirSync(OVERFLOW_DIR);
    const stats = entries
        .map(name => {
            const full = path.join(OVERFLOW_DIR, name);
            try {
                const st = fs.statSync(full);
                return st.isFile() ? { full, mtime: st.mtimeMs, size: st.size } : null;
            } catch {
                return null;
            }
        })
        .filter((x): x is { full: string; mtime: number; size: number } => x !== null);

    let totalBytes = stats.reduce((sum, s) => sum + s.size, 0);
    if (stats.length <= MAX_FILES && totalBytes <= MAX_TOTAL_BYTES) {
        return;
    }

    // Oldest first.
    stats.sort((a, b) => a.mtime - b.mtime);
    let count = stats.length;
    for (const s of stats) {
        if (count <= MAX_FILES && totalBytes <= MAX_TOTAL_BYTES) break;
        try {
            fs.unlinkSync(s.full);
            count--;
            totalBytes -= s.size;
        } catch {
            /* ignore */
        }
    }
}
