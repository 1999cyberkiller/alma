import crypto from 'crypto';
import fs from 'fs';
import os from 'os';
import path from 'path';

/**
 * Grok Build's sessions as a chat (Discord: KazeM).
 *
 * Grok Build (`grok`) keeps each session in its own folder,
 * `~/.grok/sessions/<the folder it ran in, URL-encoded>/<session id>/`:
 * `chat_history.jsonl` holds the conversation in OpenAI's chat shape (a
 * `system` line, `user` lines, `reasoning`, `assistant` lines with their
 * `tool_calls`, and a `tool_result` line per call), `summary.json` its
 * folder and title, and `rewind_points.jsonl` when each prompt was sent.
 * herdr's grok hook reports the session id; a pane without the hook finds
 * its session by its folder.
 *
 * The lines are read here into Claude Code's transcript lines, written to a
 * copy the chat follows as it follows Claude Code's file:
 *
 *   user query        → a user line with what was typed (not the context
 *                       Grok wraps around it, nor its reminders)
 *   reasoning summary → an assistant line with a thinking block
 *   assistant text    → an assistant line with a text block
 *   tool call         → an assistant line with a tool_use block, under the
 *                       name and input of Claude Code's matching tool
 *   tool result       → a user line with a tool_result block
 *
 * Grok writes a line once it is whole, and the copy only grows, so the
 * byte offsets the chat holds stay good.
 */

export interface GrokLine {
    /** What the line stands for, the same however often the session is read. */
    key: string;
    line: Record<string, unknown>;
}

/** Grok Build's home: `$GROK_HOME`, else `~/.grok`. */
export function grokHome(env: NodeJS.ProcessEnv = process.env, home = os.homedir()): string {
    const g = env.GROK_HOME?.trim();
    return g && path.isAbsolute(g) ? g : path.join(home, '.grok');
}

export function grokSessionsDir(home = grokHome()): string {
    return path.join(home, 'sessions');
}

const SESSION_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

function obj(v: unknown): Record<string, unknown> {
    return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : {};
}

function str(v: unknown): string {
    return typeof v === 'string' ? v : '';
}

function args(raw: unknown): Record<string, unknown> {
    if (raw && typeof raw === 'object') return obj(raw);
    try {
        return obj(JSON.parse(str(raw)));
    } catch {
        return {};
    }
}

/** A Grok Build tool call under the name and input of Claude Code's matching tool, which the clients know how to draw. */
export function grokTool(name: string, a: Record<string, unknown>): { name: string; input: Record<string, unknown> } {
    switch (name) {
        case 'run_terminal_command':
            return { name: 'Bash', input: { command: a.command, description: a.description } };
        case 'read_file':
            return { name: 'Read', input: { file_path: a.target_file ?? a.file_path, offset: a.offset, limit: a.limit } };
        case 'write':
            return { name: 'Write', input: { file_path: a.file_path, content: a.content } };
        case 'search_replace':
            return { name: 'Edit', input: { file_path: a.file_path, old_string: a.old_string ?? '', new_string: a.new_string ?? '', replace_all: a.replace_all } };
        case 'list_dir':
            return { name: 'Bash', input: { command: `ls ${str(a.target_directory)}`.trim() } };
        case 'grep':
            return { name: 'Grep', input: { pattern: a.pattern, path: a.path ?? undefined, glob: a.glob ?? undefined } };
        case 'todo_write':
            return { name: 'TodoWrite', input: { todos: Array.isArray(a.todos) ? a.todos : [] } };
        case 'web_fetch':
            return { name: 'WebFetch', input: { url: a.url } };
        case 'web_search':
            return { name: 'WebSearch', input: { query: a.query } };
        case 'ask_user_question':
            return { name: 'AskUserQuestion', input: a };
        case 'spawn_subagent':
            return { name: 'Agent', input: a };
        default:
            return { name, input: a };
    }
}

/** A message's text: a string, or its text parts joined, an image as `[image]`. */
function textOf(content: unknown): string {
    if (typeof content === 'string') return content;
    if (!Array.isArray(content)) return '';
    return content
        .map(c => obj(c))
        .map(c => (c.type === 'text' ? str(c.text) : c.type === 'image_url' || c.type === 'image' ? '[image]' : ''))
        .filter(Boolean)
        .join('\n');
}

const QUERY = /<user_query>\n?([\s\S]*?)\n?<\/user_query>/;
const REMINDER = /<system-reminder>[\s\S]*?<\/system-reminder>/g;

/**
 * What the person typed, from a user line; null for the lines Grok adds
 * itself (its `<user_info>` and rules, skill and server reminders).
 */
export function grokUserText(o: Record<string, unknown>): string | null {
    if (o.synthetic_reason) return null;
    const raw = textOf(o.content);
    const q = QUERY.exec(raw);
    if (q) return q[1].trim() || null;
    if (/^\s*<user_info>/.test(raw)) return null;
    const t = raw.replace(REMINDER, '').trim();
    return t || null;
}

/** When each prompt was sent, by its index (rewind_points.jsonl). */
function promptTimes(dir: string): Map<number, string> {
    const out = new Map<number, string>();
    let text = '';
    try {
        text = fs.readFileSync(path.join(dir, 'rewind_points.jsonl'), 'utf8');
    } catch {
        return out;
    }
    for (const l of text.split('\n')) {
        if (!l.trim()) continue;
        try {
            const o = obj(JSON.parse(l));
            if (typeof o.prompt_index === 'number' && typeof o.created_at === 'string') out.set(o.prompt_index, o.created_at);
        } catch {
            /* skip */
        }
    }
    return out;
}

function summaryOf(dir: string): Record<string, unknown> {
    try {
        return obj(JSON.parse(fs.readFileSync(path.join(dir, 'summary.json'), 'utf8')));
    } catch {
        return {};
    }
}

/** A session folder's chat as transcript lines, oldest first; null when it has no chat_history.jsonl. */
export function grokLines(dir: string): GrokLine[] | null {
    let buf: string;
    try {
        buf = fs.readFileSync(path.join(dir, 'chat_history.jsonl'), 'utf8');
    } catch {
        return null;
    }
    const summary = summaryOf(dir);
    const session = str(obj(summary.info).id) || path.basename(dir);
    const cwd = str(obj(summary.info).cwd) || undefined;
    const times = promptTimes(dir);
    let at = str(summary.created_at) || undefined;
    const out: GrokLine[] = [];
    const seen = new Map<string, number>();
    // A line is whole once its newline is written; the one still being written waits.
    const end = buf.lastIndexOf('\n');
    const whole = end < 0 ? [] : buf.slice(0, end).split('\n');
    for (const raw of whole) {
        if (!raw.trim()) continue;
        let o: Record<string, unknown>;
        try {
            o = obj(JSON.parse(raw));
        } catch {
            continue;
        }
        // The same line twice ("ok" sent twice) is two lines: keyed by its text and how often it came.
        const h = crypto.createHash('sha1').update(raw).digest('hex').slice(0, 16);
        const n = seen.get(h) ?? 0;
        seen.set(h, n + 1);
        const key = `${session}:${h}:${n}`;
        const base = (k: string) => ({ uuid: k, timestamp: at, sessionId: session, cwd });
        const assistant = (k: string, block: Record<string, unknown>) =>
            out.push({ key: k, line: { type: 'assistant', ...base(k), message: { role: 'assistant', model: str(o.model_id) || undefined, content: [block] } } });
        switch (o.type) {
            case 'user': {
                if (typeof o.prompt_index === 'number') at = times.get(o.prompt_index) ?? at;
                const text = grokUserText(o);
                if (text) out.push({ key, line: { type: 'user', ...base(key), message: { role: 'user', content: text } } });
                break;
            }
            case 'reasoning': {
                const text = (Array.isArray(o.summary) ? o.summary : [])
                    .map(s => str(obj(s).text))
                    .filter(Boolean)
                    .join('\n\n');
                if (text.trim()) assistant(key, { type: 'thinking', thinking: text });
                break;
            }
            case 'assistant': {
                const text = textOf(o.content);
                if (text.trim()) assistant(`${key}:text`, { type: 'text', text });
                const calls = Array.isArray(o.tool_calls) ? o.tool_calls.map(c => obj(c)) : [];
                for (const c of calls) {
                    const id = str(c.id);
                    if (!id) continue;
                    const fn = obj(c.function);
                    const t = grokTool(str(c.name) || str(fn.name), args(c.arguments ?? fn.arguments));
                    assistant(`${key}:${id}`, { type: 'tool_use', id, name: t.name, input: t.input });
                }
                break;
            }
            case 'tool_result':
            case 'tool': {
                const id = str(o.tool_call_id);
                if (!id) break;
                const block: Record<string, unknown> = { type: 'tool_result', tool_use_id: id, content: textOf(o.content) };
                if (o.is_error === true) block.is_error = true;
                out.push({ key, line: { type: 'user', ...base(key), message: { role: 'user', content: [block] } } });
                break;
            }
        }
    }
    return out;
}

/** A session folder's name decoded into the folder Grok ran in. */
function decodeDir(name: string): string | null {
    try {
        return decodeURIComponent(name);
    } catch {
        return null;
    }
}

/** A folder as two of Grok's are compared: on Windows without `\\?\`, backslashes, lower case; never a trailing separator. */
export function grokSameDir(a: string, b: string, platform: NodeJS.Platform = process.platform): boolean {
    if (platform === 'win32') {
        const w = (d: string) => {
            let x = d.trim().replace(/\//g, '\\');
            if (x.startsWith('\\\\?\\UNC\\')) x = `\\\\${x.slice(8)}`;
            else if (x.startsWith('\\\\?\\')) x = x.slice(4);
            return path.win32.normalize(x).toLowerCase().replace(/\\+$/, '');
        };
        return w(a) === w(b);
    }
    const p = (d: string) => path.posix.resolve(d).replace(/\/+$/, '') || '/';
    return p(a) === p(b);
}

/** The folder of a session, found among all of Grok's; null when there is none. */
export function grokSessionDir(id: string, sessions = grokSessionsDir()): string | null {
    if (!SESSION_ID.test(id)) return null;
    let projects: string[];
    try {
        projects = fs.readdirSync(sessions);
    } catch {
        return null;
    }
    for (const p of projects) {
        const dir = path.join(sessions, p, id);
        if (fs.existsSync(path.join(dir, 'chat_history.jsonl'))) return dir;
    }
    return null;
}

/**
 * The session Grok most recently wrote to in `cwd`, for a pane whose Grok
 * doesn't report its session to herdr (no herdr hook). Those last written
 * before `since` (ms) are left out: a tab just opened is not the session
 * its folder had before it.
 */
export function grokSessionIn(cwd: string, since = 0, sessions = grokSessionsDir(), platform: NodeJS.Platform = process.platform): string | null {
    return grokSessionsIn(cwd, sessions, platform).find(c => c.written >= since)?.id ?? null;
}

/** Grok's sessions in `cwd`, the most recently written first. */
export function grokSessionsIn(cwd: string, sessions = grokSessionsDir(), platform: NodeJS.Platform = process.platform): { id: string; written: number }[] {
    if (!cwd) return [];
    let projects: string[];
    try {
        projects = fs.readdirSync(sessions);
    } catch {
        return [];
    }
    let realCwd = '';
    try {
        realCwd = fs.realpathSync(cwd);
    } catch {
        /* missing or remote path */
    }
    const out: { id: string; written: number }[] = [];
    for (const p of projects) {
        const dir = decodeDir(p);
        if (!dir || (!grokSameDir(dir, cwd, platform) && (!realCwd || !grokSameDir(dir, realCwd, platform)))) continue;
        let ids: string[];
        try {
            ids = fs.readdirSync(path.join(sessions, p));
        } catch {
            continue;
        }
        for (const id of ids) {
            if (!SESSION_ID.test(id)) continue;
            let t: number;
            try {
                t = fs.statSync(path.join(sessions, p, id, 'chat_history.jsonl')).mtimeMs;
            } catch {
                continue;
            }
            out.push({ id, written: t });
        }
    }
    return out.sort((a, b) => b.written - a.written);
}

/** The session_summary recorded in a Grok Build session's summary.json, or null when absent. */
export function grokSessionTitle(id: string, sessions = grokSessionsDir()): string | null {
    const src = grokSessionDir(id, sessions);
    if (!src) return null;
    const title = str(summaryOf(src).session_summary).trim();
    return title || null;
}

/** Where the copies are written. */
export function grokCopiesDir(): string {
    return path.join(os.tmpdir(), 'astra-app-grok-history');
}

/** Each session's files as last read, by copy: unchanged, nothing to read again. */
const stamps = new Map<string, string>();

function stampOf(dir: string): string | null {
    const st = (f: string) => {
        try {
            const s = fs.statSync(path.join(dir, f));
            return `${s.mtimeMs}:${s.size}`;
        } catch {
            return '-';
        }
    };
    const chat = st('chat_history.jsonl');
    return chat === '-' ? null : `${chat}/${st('rewind_points.jsonl')}`;
}

/** What each copy has, by file: its size when last seen and the keys of its lines. */
const written = new Map<string, { size: number; keys: Set<string> }>();

function keysOf(file: string): { size: number; keys: Set<string> } | null {
    let buf: Buffer;
    try {
        buf = fs.readFileSync(file);
    } catch {
        return null;
    }
    const known = written.get(file);
    if (known && known.size === buf.length) return known;
    const keys = new Set<string>();
    for (const line of buf.toString('utf8').split('\n')) {
        if (!line) continue;
        try {
            const k = (JSON.parse(line) as { uuid?: unknown }).uuid;
            if (typeof k === 'string') keys.add(k);
        } catch {
            /* skip */
        }
    }
    const out = { size: buf.length, keys };
    written.set(file, out);
    if (written.size > 64) written.delete(written.keys().next().value as string);
    return out;
}

/**
 * A transcript-shaped copy of a Grok Build session (see above), brought up
 * to date: the lines it lacks are added at its end. Null when Grok has no
 * such session.
 */
export function grokHistoryCopy(id: string, sessions = grokSessionsDir(), dir = grokCopiesDir()): string | null {
    const src = grokSessionDir(id, sessions);
    if (!src) return null;
    return grokHistoryCopyDir(id, src, dir);
}

/** Converts a Grok Build session directory (local or mirrored from a remote machine) into a Claude-format transcript copy in `dir`. */
export function grokHistoryCopyDir(id: string, src: string, dir = grokCopiesDir()): string | null {
    if (!id || !src || !dir) return null;
    const file = path.join(dir, `${id}.jsonl`);
    const stamp = stampOf(src);
    if (stamp === null) return null;
    if (stamps.get(file) === stamp && fs.existsSync(file)) return file;
    const lines = grokLines(src);
    if (!lines) return null;
    stamps.set(file, stamp);
    if (stamps.size > 64) stamps.delete(stamps.keys().next().value as string);
    try {
        const have = keysOf(file);
        if (!have) {
            fs.mkdirSync(dir, { recursive: true });
            const text = lines.map(l => JSON.stringify(l.line)).join('\n');
            const tmp = `${file}.${process.pid}.tmp`;
            fs.writeFileSync(tmp, text ? `${text}\n` : '');
            fs.renameSync(tmp, file);
            return file;
        }
        const add = lines.filter(l => !have.keys.has(l.key));
        if (add.length) {
            const text = `${add.map(l => JSON.stringify(l.line)).join('\n')}\n`;
            fs.appendFileSync(file, text);
            for (const l of add) have.keys.add(l.key);
            have.size += Buffer.byteLength(text);
        }
        return file;
    } catch {
        return null;
    }
}

const inDir = new Map<string, { at: number; id: string | null }>();

const listed = new Map<string, { at: number; list: { id: string; written: number }[] }>();

/** `grokSessionsIn`, looked up again at most every two seconds per folder. */
export function grokSessionsFor(cwd: string, sessions = grokSessionsDir(), now = Date.now()): { id: string; written: number }[] {
    if (!cwd) return [];
    const key = `${sessions}\0${cwd}`;
    const known = listed.get(key);
    if (known && now - known.at < 2_000) return known.list;
    const list = grokSessionsIn(cwd, sessions);
    listed.set(key, { at: now, list });
    if (listed.size > 64) listed.delete(listed.keys().next().value as string);
    return list;
}

/** `grokSessionIn`, looked up again at most every two seconds per folder. */
export function grokSessionFor(cwd: string, since = 0, sessions = grokSessionsDir(), now = Date.now()): string | null {
    if (!cwd) return null;
    const key = `${sessions}\0${cwd}\0${since}`;
    const known = inDir.get(key);
    if (known && now - known.at < 2_000) return known.id;
    const id = grokSessionIn(cwd, since, sessions);
    inDir.set(key, { at: now, id });
    if (inDir.size > 64) inDir.delete(inDir.keys().next().value as string);
    return id;
}
