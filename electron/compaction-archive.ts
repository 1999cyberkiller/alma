/**
 * Compaction archive.
 *
 * A compaction REPLACES earlier messages with a summary. Before this module the
 * replaced originals were gone from the model's reach: when the summary missed a
 * path, a command or an error string, the agent could only guess. Now every
 * compaction first dumps the messages it is about to fold — in full, tool
 * outputs untruncated — to a Markdown file, and the summary carries a fixed
 * pointer block listing every archive of the thread so far, so the agent can
 * Read offset/limit or grep the originals on demand.
 *
 * Layout: ~/.config/astra-app/compaction-archive/<threadId>/<seq>-<timestamp>.md,
 * one file per compaction, enumerable per thread.
 *
 * The pointer block is appended deterministically by code (never left to the
 * summarizer), and every later compaction re-collects the paths from the
 * messages it folds, so a second compaction never loses the first archive.
 *
 * Writing is best-effort: any failure returns null and the compaction goes on.
 */
import * as fs from 'node:fs';
import * as os from 'node:os';
import * as path from 'node:path';
import type { ModelMessage, UIMessage } from 'ai';

export function compactionArchiveRoot(): string {
    return path.join(os.homedir(), '.config', 'astra-app', 'compaction-archive');
}

/** One file may get big, but not unbounded: past this the remaining messages are listed, not dumped. */
export const MAX_ARCHIVE_CHARS = 32 * 1024 * 1024;
/** A single value (one text part, one tool output) is cut beyond this, with an explicit marker. */
export const MAX_ARCHIVE_VALUE_CHARS = 2 * 1024 * 1024;
/** Whole-store cap across threads; oldest archives are pruned first. */
const MAX_STORE_BYTES = 2 * 1024 * 1024 * 1024;

const ENABLED = process.env.ALMA_COMPACTION_ARCHIVE !== '0';

/** Whether compactions are archived at all (ALMA_COMPACTION_ARCHIVE=0 turns it off). */
export function compactionArchiveEnabled(): boolean {
    return ENABLED;
}

export const ARCHIVES_TAG = 'compaction_archives';

export interface CompactionArchiveRef {
    path: string;
    messageCount: number;
}

export interface CompactionArchiveResult extends CompactionArchiveRef {
    bytes: number;
    /** True when any value or message was cut by the size caps (and marked so in the file). */
    truncated: boolean;
}

/**
 * The local compaction archive a path points at, or null. Like tool-overflow
 * archives these live on this machine even when the workspace is remote.
 */
export function localCompactionArchivePath(targetPath: string): string | null {
    const expanded = targetPath.startsWith('~/') ? path.join(os.homedir(), targetPath.slice(2)) : targetPath;
    if (!path.isAbsolute(expanded)) return null;
    const resolved = path.resolve(expanded);
    const root = compactionArchiveRoot();
    return path.dirname(path.dirname(resolved)) === root && resolved.endsWith('.md') ? resolved : null;
}

export function sanitizeThreadId(threadId: string): string {
    return threadId.replace(/[^a-zA-Z0-9_-]/g, '_').slice(0, 120) || 'unknown';
}

// Inline base64 (images, file uploads) is useless as text and would blow the cap.
const BINARY_KEYS = new Set(['data', 'image', 'base64', 'url', 'file_data', 'bytes']);
function looksBinary(key: string, v: string): boolean {
    if (v.length <= 4_000) return false;
    if (v.startsWith('data:') && v.includes(';base64,')) return true;
    return BINARY_KEYS.has(key) && /^[A-Za-z0-9+/=\-_]+$/.test(v.slice(0, 256));
}

function stringify(value: unknown): string {
    if (value === undefined) return '';
    if (typeof value === 'string') return value;
    try {
        return JSON.stringify(
            value,
            (key, v) => (typeof v === 'string' && looksBinary(key, v) ? `[binary data omitted from archive: ${v.length} chars]` : v),
            2
        );
    } catch {
        return String(value);
    }
}

/**
 * Write a tool payload so its text stays greppable verbatim: JSON-escaping a
 * multi-line stdout turns every newline into "\\n" and an error line can no
 * longer be found by grepping for it. AI SDK output wrappers are unwrapped,
 * long or multi-line string fields of an object get their own raw block, the
 * remaining fields stay JSON.
 */
function writePayload(w: ArchiveWriter, label: string, value: unknown): void {
    if (typeof value === 'string') {
        w.value(label, looksBinary('', value) ? `[binary data omitted from archive: ${value.length} chars]` : value);
        return;
    }
    if (value && typeof value === 'object' && !Array.isArray(value)) {
        const v = value as Record<string, unknown>;
        const type = typeof v.type === 'string' ? v.type : null;
        if ((type === 'text' || type === 'error-text') && typeof v.value === 'string' && Object.keys(v).length <= 3) {
            writePayload(w, label, v.value);
            return;
        }
        if ((type === 'json' || type === 'error-json') && 'value' in v && Object.keys(v).length <= 3) {
            writePayload(w, label, v.value);
            return;
        }
        if (type === 'content' && Array.isArray(v.value)) {
            for (const item of v.value as Array<Record<string, unknown>>) {
                if (item?.type === 'text' && typeof item.text === 'string') writePayload(w, label, item.text);
                else w.push(`[${String(item?.type ?? 'item')}${item?.mediaType ? ` (${String(item.mediaType)})` : ''}]\n\n`);
            }
            return;
        }
        const raw: Array<[string, string]> = [];
        const rest: Record<string, unknown> = {};
        for (const [key, field] of Object.entries(v)) {
            if (typeof field === 'string' && !looksBinary(key, field) && (field.includes('\n') || field.length > 200)) raw.push([key, field]);
            else rest[key] = field;
        }
        if (raw.length > 0) {
            if (Object.keys(rest).length > 0) w.value(label, stringify(rest));
            for (const [key, field] of raw) {
                w.push(`${label} \`${key}\`:\n\n`);
                w.value(`${label} field "${key}"`, field);
            }
            return;
        }
    }
    w.value(label, stringify(value));
}

class ArchiveWriter {
    private chunks: string[] = [];
    private size = 0;
    truncated = false;
    full = false;

    get length(): number {
        return this.size;
    }

    push(text: string): void {
        this.chunks.push(text);
        this.size += text.length;
    }

    value(label: string, raw: string): void {
        let text = raw;
        if (text.length > MAX_ARCHIVE_VALUE_CHARS) {
            this.truncated = true;
            text = `${text.slice(0, MAX_ARCHIVE_VALUE_CHARS)}\n[ARCHIVE TRUNCATED: ${raw.length - MAX_ARCHIVE_VALUE_CHARS} more chars of this ${label} were not archived (per-value cap ${MAX_ARCHIVE_VALUE_CHARS} chars)]`;
        }
        // A fence longer than any backtick run inside keeps the block intact.
        const longest = Math.max(2, ...Array.from(text.matchAll(/`+/g), m => m[0].length));
        const fence = '`'.repeat(longest + 1);
        this.push(`${fence}\n${text}\n${fence}\n\n`);
    }

    toString(): string {
        return this.chunks.join('');
    }
}

function writeUIMessage(w: ArchiveWriter, msg: UIMessage, index: number): void {
    const meta = (msg.metadata ?? {}) as Record<string, unknown>;
    const sentAt = typeof meta.sentAt === 'string' ? ` · sent-at ${meta.sentAt}` : '';
    w.push(`## [${index}] ${msg.role.toUpperCase()} · id \`${msg.id}\`${sentAt}\n\n`);
    if (typeof meta.compactedPartsBefore === 'number') {
        w.push(`(parts before #${meta.compactedPartsBefore} of the stored row were archived by an earlier compaction)\n\n`);
    }
    for (const [i, part] of (msg.parts || []).entries()) {
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        const p = part as any;
        if (part.type === 'step-start') {
            w.push(`--- step ---\n\n`);
        } else if (part.type === 'text') {
            if (p.text) w.value('text', p.text);
        } else if (part.type === 'reasoning') {
            if (p.text) {
                w.push(`### reasoning (part ${i})\n\n`);
                w.value('reasoning', p.text);
            }
        } else if (part.type.startsWith('tool-') || part.type === 'dynamic-tool') {
            const name = p.toolName || p.name || part.type.replace(/^tool-/, '') || 'tool';
            w.push(`### tool: ${name} (part ${i}${p.toolCallId ? `, call \`${p.toolCallId}\`` : ''}${p.state ? `, ${p.state}` : ''})\n\n`);
            const input = p.input ?? p.args ?? p.arguments;
            if (input !== undefined) {
                w.push(`input:\n\n`);
                writePayload(w, 'tool input', input);
            }
            const output = p.output ?? p.result;
            if (output !== undefined) {
                w.push(`output:\n\n`);
                writePayload(w, 'tool output', output);
            }
            if (p.errorText) {
                w.push(`error:\n\n`);
                w.value('tool error', String(p.errorText));
            }
        } else if (part.type === 'file') {
            const url = typeof p.url === 'string' && !p.url.startsWith('data:') ? ` ${p.url}` : '';
            w.push(`[file: ${p.filename || p.name || 'attachment'}${p.mediaType ? ` (${p.mediaType})` : ''}${url}]\n\n`);
        } else {
            w.push(`### ${part.type} (part ${i})\n\n`);
            w.value(part.type, stringify(part));
        }
    }
}

function writeModelMessage(w: ArchiveWriter, msg: ModelMessage, index: number): void {
    w.push(`## [${index}] ${msg.role.toUpperCase()}\n\n`);
    if (typeof msg.content === 'string') {
        w.value('text', msg.content);
        return;
    }
    for (const [i, part] of (msg.content as Array<Record<string, unknown>>).entries()) {
        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        const p = part as any;
        if (p?.type === 'text') {
            if (p.text) w.value('text', p.text);
        } else if (p?.type === 'reasoning') {
            if (p.text) {
                w.push(`### reasoning (part ${i})\n\n`);
                w.value('reasoning', p.text);
            }
        } else if (p?.type === 'tool-call') {
            w.push(`### tool call: ${p.toolName} (call \`${p.toolCallId}\`)\n\n`);
            writePayload(w, 'tool input', p.input ?? p.args);
        } else if (p?.type === 'tool-result') {
            w.push(`### tool result: ${p.toolName} (call \`${p.toolCallId}\`)\n\n`);
            writePayload(w, 'tool output', p.output ?? p.result);
        } else if (p?.type === 'image' || p?.type === 'file') {
            w.push(`[${p.type}${p.mediaType ? ` (${p.mediaType})` : ''}]\n\n`);
        } else {
            w.push(`### ${p?.type ?? 'part'} (part ${i})\n\n`);
            w.value(String(p?.type ?? 'part'), stringify(p));
        }
    }
}

function uiMessageId(msg: UIMessage | ModelMessage): string | null {
    return 'id' in msg && typeof msg.id === 'string' ? msg.id : null;
}

/** Render the archive body. Exported for tests. */
export function renderCompactionArchive(
    messages: Array<UIMessage | ModelMessage>,
    info: { threadId: string; seq: number; createdAt: Date; previous: CompactionArchiveRef[] }
): { text: string; truncated: boolean } {
    const w = new ArchiveWriter();
    for (const [i, msg] of messages.entries()) {
        if (w.length > MAX_ARCHIVE_CHARS) {
            w.truncated = true;
            const rest = messages.slice(i);
            const ids = rest.map(m => uiMessageId(m)).filter((id): id is string => !!id);
            w.push(
                `## [ARCHIVE TRUNCATED]\n\nThe file reached its ${MAX_ARCHIVE_CHARS}-char cap; the remaining ${rest.length} message(s) were NOT archived.` +
                    (ids.length ? ` Their ids: ${ids.map(id => `\`${id}\``).join(', ')}.` : '') +
                    `\n`
            );
            break;
        }
        if ('parts' in msg) writeUIMessage(w, msg as UIMessage, i + 1);
        else writeModelMessage(w, msg as ModelMessage, i + 1);
    }
    const header =
        `# Compaction archive #${info.seq} — thread ${info.threadId}\n\n` +
        `Archived ${info.createdAt.toISOString()}: the full original text of the ${messages.length} message(s) this compaction folded into its summary, in order.\n` +
        `Sections are \`## [n] ROLE · id\`; grep for an id, a path or an error string, or Read with offset/limit.\n` +
        (w.truncated ? `NOTE: parts of this archive were cut by size caps; every cut is marked "ARCHIVE TRUNCATED".\n` : '') +
        (info.previous.length
            ? `Earlier compactions of this thread are archived in:\n${info.previous.map(a => `- \`${a.path}\` (${a.messageCount} messages)`).join('\n')}\n`
            : '') +
        `\n---\n\n`;
    return { text: header + w.toString(), truncated: w.truncated };
}

function nextSeq(dir: string): number {
    let max = 0;
    try {
        for (const name of fs.readdirSync(dir)) {
            const m = /^(\d+)-/.exec(name);
            if (m) max = Math.max(max, Number(m[1]));
        }
    } catch {
        /* new dir */
    }
    return max + 1;
}

/**
 * Dump the messages a compaction is about to fold. Never throws: a failed write
 * returns null (with a warning) and the compaction proceeds without an archive.
 */
export function writeCompactionArchive(opts: {
    threadId: string;
    messages: Array<UIMessage | ModelMessage>;
    previous?: CompactionArchiveRef[];
}): CompactionArchiveResult | null {
    if (!ENABLED || opts.messages.length === 0) return null;
    try {
        const dir = path.join(compactionArchiveRoot(), sanitizeThreadId(opts.threadId));
        fs.mkdirSync(dir, { recursive: true });
        const seq = nextSeq(dir);
        const createdAt = new Date();
        const { text, truncated } = renderCompactionArchive(opts.messages, {
            threadId: opts.threadId,
            seq,
            createdAt,
            previous: opts.previous ?? [],
        });
        const stamp = createdAt.toISOString().replace(/[:.]/g, '-');
        const filePath = path.join(dir, `${String(seq).padStart(4, '0')}-${stamp}.md`);
        fs.writeFileSync(filePath, text, { encoding: 'utf8', flag: 'wx' });
        schedulePrune();
        return { path: filePath, messageCount: opts.messages.length, bytes: Buffer.byteLength(text, 'utf8'), truncated };
    } catch (error) {
        console.warn('[CompactionArchive] Could not write the compaction archive; compacting without one:', error instanceof Error ? error.message : error);
        return null;
    }
}

// ---------------------------------------------------------------------------
// The pointer block carried in the summary
// ---------------------------------------------------------------------------

const ARCHIVES_BLOCK_REGEX = new RegExp(`<${ARCHIVES_TAG}>[\\s\\S]*?</${ARCHIVES_TAG}>`, 'g');
const ARCHIVE_LINE_REGEX = /^- `([^`]+)` \((\d+) messages?\)/gm;

/** Every archive referenced anywhere in `text`, in order, deduplicated. */
export function parseArchiveRefs(text: string): CompactionArchiveRef[] {
    const refs: CompactionArchiveRef[] = [];
    for (const block of text.match(ARCHIVES_BLOCK_REGEX) ?? []) {
        for (const m of block.matchAll(ARCHIVE_LINE_REGEX)) refs.push({ path: m[1], messageCount: Number(m[2]) });
    }
    return dedupeRefs(refs);
}

export function dedupeRefs(refs: CompactionArchiveRef[]): CompactionArchiveRef[] {
    const seen = new Set<string>();
    return refs.filter(r => (seen.has(r.path) ? false : (seen.add(r.path), true)));
}

export function stripArchiveBlocks(text: string): string {
    return text.replace(ARCHIVES_BLOCK_REGEX, '').trim();
}

/**
 * Maximum number of archive file paths listed in `<compaction_archives>` inside
 * a summary so very long-lived threads with dozens of compactions don't accumulate
 * an unbounded pointer block (Discord: iamguantik). Earlier files remain on disk
 * in the same directory and are chained in each archive file's header.
 */
export const MAX_RENDERED_ARCHIVE_REFS = 10;

export function renderArchiveBlock(refs: CompactionArchiveRef[]): string {
    if (refs.length === 0) return '';
    const truncated = refs.length > MAX_RENDERED_ARCHIVE_REFS;
    const shown = truncated ? refs.slice(-MAX_RENDERED_ARCHIVE_REFS) : refs;
    const latest = shown[shown.length - 1];
    const lines = shown.map((r, i) => `- \`${r.path}\` (${r.messageCount} messages)${i === shown.length - 1 ? ' — latest' : ''}`);
    let scope: string;
    if (truncated) {
        const slash = Math.max(latest.path.lastIndexOf('/'), latest.path.lastIndexOf('\\'));
        const dir = slash > 0 ? latest.path.slice(0, slash) : latest.path;
        scope = `showing the latest ${shown.length} files, oldest first; earlier archives live in \`${dir}\` and are linked from \`${shown[0].path}\``;
    } else {
        scope = shown.length === 1 ? 'one file' : `${shown.length} files, oldest first; each covers one compaction`;
    }
    return (
        `<${ARCHIVES_TAG}>\n` +
        `The full original text of the compacted messages is archived on this machine (${scope}):\n` +
        `${lines.join('\n')}\n` +
        `This summary is lossy. When you need an exact detail — a path, a command, an error message, a tool output, what the user literally said — grep these files or Read them with offset/limit instead of guessing from the summary. Start with \`${latest.path}\`.\n` +
        `</${ARCHIVES_TAG}>`
    );
}

/** `summary` with its archive block replaced by one listing `refs`. */
export function withArchiveBlock(summary: string, refs: CompactionArchiveRef[]): string {
    const body = stripArchiveBlocks(summary);
    const block = renderArchiveBlock(dedupeRefs(refs));
    return block ? (body ? `${body}\n\n${block}` : block) : body;
}

// ---------------------------------------------------------------------------
// Housekeeping
// ---------------------------------------------------------------------------

let prunePending = false;
function schedulePrune(): void {
    if (prunePending) return;
    prunePending = true;
    setTimeout(() => {
        prunePending = false;
        try {
            pruneStore();
        } catch {
            /* best-effort */
        }
    }, 0).unref?.();
}

function pruneStore(): void {
    const root = compactionArchiveRoot();
    const files: Array<{ full: string; mtime: number; size: number }> = [];
    for (const dir of fs.readdirSync(root)) {
        const full = path.join(root, dir);
        let names: string[];
        try {
            names = fs.readdirSync(full);
        } catch {
            continue;
        }
        for (const name of names) {
            try {
                const st = fs.statSync(path.join(full, name));
                if (st.isFile()) files.push({ full: path.join(full, name), mtime: st.mtimeMs, size: st.size });
            } catch {
                /* ignore */
            }
        }
    }
    let total = files.reduce((sum, f) => sum + f.size, 0);
    if (total <= MAX_STORE_BYTES) return;
    files.sort((a, b) => a.mtime - b.mtime);
    for (const f of files) {
        if (total <= MAX_STORE_BYTES) break;
        try {
            fs.unlinkSync(f.full);
            total -= f.size;
        } catch {
            /* ignore */
        }
    }
}
