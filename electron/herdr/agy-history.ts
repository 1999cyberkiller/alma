import Database from 'better-sqlite3';
import fs from 'fs';
import os from 'os';
import path from 'path';

/**
 * The steps of an Antigravity (agy) conversation that its transcript lacks.
 *
 * agy writes `brain/<id>/.system_generated/logs/transcript.jsonl` only for
 * the steps it takes while it has the transcript open: a conversation begun
 * elsewhere (the Antigravity app) and then resumed in a herdr pane has a
 * transcript that starts at the resume, or none until the first new step,
 * and its chat showed blank or only the latest turns (Discord: sukkk). The
 * whole conversation is in `<app data>/conversations/<id>.db`, a `steps`
 * table of protobuf rows. They are read here into the transcript's own line
 * shape, so the transcript parser takes them as it takes the file:
 *
 *   step_type 14  USER_INPUT        19.2 the user's text
 *   step_type 15  PLANNER_RESPONSE  20.1 text, 20.3 thinking, 20.7 calls (.2 name, .3 JSON args)
 *   step_type 132 GENERIC           140.2.1 a call's result
 *   step_type 17  ERROR_MESSAGE     24.3.1 the error
 *
 * Every step keeps its time in 5.1 (seconds, nanos). Other step types
 * (system notices meant for the model) are left out, as the parser leaves
 * them out of the file.
 */

export interface AgyHistoryStep {
    step_index: number;
    source: string;
    type: string;
    status: string;
    created_at?: string;
    content?: string;
    thinking?: string;
    error?: string;
    tool_calls?: { name: string; args: Record<string, string> }[];
}

type PbValue = number | Buffer;

/** One message's fields, by number, in order; null when `b` is not a message. */
export function pbFields(b: Buffer): Map<number, PbValue[]> | null {
    const out = new Map<number, PbValue[]>();
    let i = 0;
    const varint = (): number | null => {
        let r = 0;
        let mul = 1;
        for (let n = 0; n < 10; n++) {
            if (i >= b.length) return null;
            const c = b[i++];
            r += (c & 0x7f) * mul;
            if (c < 0x80) return r;
            mul *= 128;
        }
        return null;
    };
    while (i < b.length) {
        const key = varint();
        if (key === null) return null;
        const field = Math.floor(key / 8);
        const wire = key % 8;
        if (field === 0) return null;
        let v: PbValue;
        if (wire === 0) {
            const n = varint();
            if (n === null) return null;
            v = n;
        } else if (wire === 1 || wire === 5) {
            const len = wire === 1 ? 8 : 4;
            if (i + len > b.length) return null;
            i += len;
            continue;
        } else if (wire === 2) {
            const n = varint();
            if (n === null || i + n > b.length) return null;
            v = b.subarray(i, i + n);
            i += n;
        } else {
            return null;
        }
        const list = out.get(field);
        if (list) list.push(v);
        else out.set(field, [v]);
    }
    return out;
}

/** The message at `path` (field numbers, the first of each), or null. */
function pbMessage(fields: Map<number, PbValue[]> | null, ...path: number[]): Map<number, PbValue[]> | null {
    let at = fields;
    for (const f of path) {
        const v = at?.get(f)?.[0];
        if (!Buffer.isBuffer(v)) return null;
        at = pbFields(v);
    }
    return at;
}

function pbText(fields: Map<number, PbValue[]> | null, f: number): string {
    const v = fields?.get(f)?.[0];
    return Buffer.isBuffer(v) ? v.toString('utf8') : '';
}

function pbNumber(fields: Map<number, PbValue[]> | null, f: number): number | null {
    const v = fields?.get(f)?.[0];
    return typeof v === 'number' ? v : null;
}

/** The step's time as the transcript writes it: `2026-11-25T10:02:20Z`. */
function stepTime(fields: Map<number, PbValue[]>): string | undefined {
    const secs = pbNumber(pbMessage(fields, 5, 1), 1);
    if (!secs) return undefined;
    return new Date(secs * 1000).toISOString().replace(/\.\d+Z$/, 'Z');
}

/** One `steps` row as a transcript line, or null for a step the chat doesn't show. */
export function agyHistoryStep(index: number, type: number, payload: Buffer): AgyHistoryStep | null {
    const fields = pbFields(payload);
    if (!fields) return null;
    const base = { step_index: index, status: 'DONE', created_at: stepTime(fields) };
    switch (type) {
        case 14: {
            const input = pbMessage(fields, 19);
            const content = pbText(input, 2) || pbText(pbMessage(input, 3), 1);
            return content ? { ...base, source: 'USER_EXPLICIT', type: 'USER_INPUT', content } : null;
        }
        case 15: {
            const res = pbMessage(fields, 20);
            if (!res) return null;
            const step: AgyHistoryStep = { ...base, source: 'MODEL', type: 'PLANNER_RESPONSE' };
            const content = pbText(res, 1) || pbText(res, 8);
            if (content) step.content = content;
            const thinking = pbText(res, 3);
            if (thinking) step.thinking = thinking;
            const calls: { name: string; args: Record<string, string> }[] = [];
            for (const raw of res.get(7) ?? []) {
                if (!Buffer.isBuffer(raw)) continue;
                const call = pbFields(raw);
                const name = pbText(call, 2);
                if (!name) continue;
                // The transcript writes each argument as JSON text (`"\"ls\""`); so does this.
                const args: Record<string, string> = {};
                try {
                    const parsed = JSON.parse(pbText(call, 3) || '{}') as unknown;
                    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
                        for (const [k, v] of Object.entries(parsed)) args[k] = JSON.stringify(v);
                    }
                } catch {
                    /* no arguments to show */
                }
                calls.push({ name, args });
            }
            if (calls.length) step.tool_calls = calls;
            return step;
        }
        case 132:
            return { ...base, source: 'MODEL', type: 'GENERIC', content: pbText(pbMessage(fields, 140, 2), 1) };
        case 17: {
            const error = pbText(pbMessage(fields, 24, 3), 1);
            return error ? { ...base, source: 'SYSTEM', type: 'ERROR_MESSAGE', status: 'ERROR', error } : null;
        }
        default:
            return null;
    }
}

/** The conversation database next to an agy transcript (`<root>/brain/<id>/.system_generated/logs/transcript.jsonl`). */
export function agyDbOf(transcript: string): string {
    const logs = path.dirname(transcript);
    const id = path.basename(path.dirname(path.dirname(logs)));
    const root = path.dirname(path.dirname(path.dirname(path.dirname(logs))));
    return path.join(root, 'conversations', `${id}.db`);
}

const cache = new Map<string, { key: string; lines: Buffer }>();

/**
 * The conversation's steps before step `before`, as transcript lines (one
 * JSON object a line), read from its database; empty when there is none.
 * Read again only when the database changes.
 */
export function agyHistoryLines(db: string, before = Infinity): Buffer {
    let key: string;
    try {
        const st = fs.statSync(db);
        let wal = 0;
        try {
            wal = fs.statSync(`${db}-wal`).mtimeMs;
        } catch {
            /* no write-ahead log */
        }
        key = `${st.mtimeMs}:${st.size}:${wal}:${before}`;
    } catch {
        return Buffer.alloc(0);
    }
    const had = cache.get(db);
    if (had?.key === key) return had.lines;
    let lines = Buffer.alloc(0);
    let conn: Database.Database | null = null;
    try {
        conn = new Database(db, { readonly: true, fileMustExist: true });
        const rows = conn
            .prepare('SELECT idx, step_type AS type, step_payload AS payload FROM steps WHERE idx < ? ORDER BY idx')
            .all(Number.isFinite(before) ? before : Number.MAX_SAFE_INTEGER) as { idx: number; type: number; payload: Buffer | null }[];
        const out: string[] = [];
        for (const r of rows) {
            if (!Buffer.isBuffer(r.payload)) continue;
            const step = agyHistoryStep(Number(r.idx), Number(r.type), r.payload);
            if (step) out.push(JSON.stringify(step));
        }
        lines = Buffer.from(out.length ? `${out.join('\n')}\n` : '', 'utf8');
    } catch {
        /* locked, or not a conversation database */
    } finally {
        conn?.close();
    }
    cache.set(db, { key, lines });
    if (cache.size > 32) cache.delete(cache.keys().next().value as string);
    return lines;
}

/** Where copies of agy conversations with no transcript of their own are written. */
export function agyCopiesDir(): string {
    return path.join(os.tmpdir(), 'astra-app-agy-history');
}

/** Whether `transcript` is such a copy (`agyHistoryCopy`), not agy's own file. */
export function isAgyHistoryCopy(transcript: string): boolean {
    return path.resolve(transcript).startsWith(path.resolve(agyCopiesDir()) + path.sep);
}

/**
 * For a conversation agy has written no transcript for yet (begun in the
 * Antigravity app, open in a pane but not yet moved on), a transcript-shaped
 * copy of its steps from its database, laid out as agy's own
 * (`brain/<id>/.system_generated/logs/transcript.jsonl`); null when no app
 * data folder has the conversation. Written again when the steps change.
 */
export function agyHistoryCopy(id: string, roots: string[], dir = agyCopiesDir()): string | null {
    if (!/^[0-9a-f-]{36}$/i.test(id)) return null;
    for (const root of roots) {
        const db = path.join(root, 'conversations', `${id.toLowerCase()}.db`);
        if (!fs.existsSync(db)) continue;
        const lines = agyHistoryLines(db);
        if (lines.length === 0) return null;
        const file = path.join(dir, 'brain', id.toLowerCase(), '.system_generated', 'logs', 'transcript.jsonl');
        try {
            let same = false;
            try {
                same = fs.readFileSync(file).equals(lines);
            } catch {
                /* not written yet */
            }
            if (!same) {
                fs.mkdirSync(path.dirname(file), { recursive: true });
                const tmp = `${file}.${process.pid}.tmp`;
                fs.writeFileSync(tmp, lines);
                fs.renameSync(tmp, file);
            }
            return file;
        } catch {
            return null;
        }
    }
    return null;
}
