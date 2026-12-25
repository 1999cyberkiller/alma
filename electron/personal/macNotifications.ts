/**
 * Mac notifications as a source for the personal agent's routing.
 *
 * macOS keeps every delivered notification in Notification Center's SQLite
 * database (`record.data` is a binary plist: app, title, subtitle, body).
 * The folder is TCC-protected, so Alma needs Full Disk Access to read it; when
 * it does not have it, the watcher reports `needs_access` and does nothing.
 *
 * The live database is in WAL mode and owned by usernoted, so each poll copies
 * db + db-wal into a private folder and reads the copy: no lock is ever taken
 * on the real file, and a half-written WAL just means the next poll sees it.
 *
 * New notifications are batched per app per poll, so a chat app that fires ten
 * banners in a minute costs one triage call, not ten.
 */

import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import { execFileSync } from 'child_process';

export type NotificationWatchStatus = 'off' | 'ok' | 'needs_access' | 'unsupported' | 'error';

export interface MacNotification {
    recId: number;
    /** Bundle id as macOS stores it (lowercased in the app table). */
    bundleId: string;
    app: string;
    title?: string;
    subtitle?: string;
    body?: string;
    deliveredAt?: Date;
}

export interface NotificationBatch {
    bundleId: string;
    app: string;
    items: MacNotification[];
}

let cachedDarwinUserDir: string | null | undefined;

/** Where Notification Center keeps its database: macOS 15+ first, then older releases. */
export function notificationDbCandidates(): string[] {
    const out = [path.join(os.homedir(), 'Library', 'Group Containers', 'group.com.apple.usernoted', 'db2', 'db')];
    if (cachedDarwinUserDir === undefined) {
        try {
            const dir = execFileSync('/usr/bin/getconf', ['DARWIN_USER_DIR'], { encoding: 'utf-8', timeout: 2000 }).trim();
            cachedDarwinUserDir = dir || null;
        } catch {
            // Not macOS, or getconf missing: only the first path.
            cachedDarwinUserDir = null;
        }
    }
    if (cachedDarwinUserDir) out.push(path.join(cachedDarwinUserDir, 'com.apple.notificationcenter', 'db2', 'db'));
    return out;
}

// Never routed: Alma's own banners (they are already about the main
// conversation) and system plumbing (Wi-Fi, Bluetooth, Screen Time…).
const ALWAYS_SKIPPED = [
    /^me\.cyberkiller1999\.astra\.desk/,
    /^com\.github\.electron$/,
    /^_system_center_:/,
    /^com\.apple\.(screentime|wifi|bluetooth|btusernotifications|controlcenter|tccd|timezoneupdates|replaykit|cmio|universalcontrol)/,
];

export function isSystemApp(bundleId: string): boolean {
    const id = bundleId.toLowerCase();
    return ALWAYS_SKIPPED.some(re => re.test(id));
}

export function isSkippedApp(bundleId: string, muted: string[]): boolean {
    const id = bundleId.toLowerCase();
    return isSystemApp(id) || muted.some(m => m.toLowerCase() === id);
}

export interface SeenApp {
    bundleId: string;
    app: string;
    count: number;
    lastAt: string;
    /** The chats (a group, or a person) its notifications came from, so each can be switched off. */
    chats?: SeenChat[];
}

export interface SeenChat {
    name: string;
    count: number;
}

const SEEN_CHAT_CAP = 40;

/** The chat a notification belongs to: its title (a group's or a person's name in chat apps). */
export function chatName(n: { title?: string }): string {
    return (n.title ?? '').trim();
}

/** A chat as routing.mutedChats stores it (Discord: tangcuyu). */
export function chatKey(bundleId: string, name: string): string {
    return `${bundleId.trim().toLowerCase()}:${name.trim().toLowerCase()}`;
}

function addChat(e: SeenApp, name: string): void {
    if (!name) return;
    const chats = (e.chats ??= []);
    const c = chats.find(x => x.name.toLowerCase() === name.toLowerCase());
    if (c) c.count++;
    else if (chats.length < SEEN_CHAT_CAP) chats.push({ name, count: 1 });
}

/** Leaves out the notifications from chats switched off under their app. */
export function dropMutedChats(b: NotificationBatch, muted: readonly string[]): NotificationBatch {
    if (!muted.length) return b;
    const off = new Set(muted.map(k => k.toLowerCase()));
    const items = b.items.filter(n => {
        const name = chatName(n);
        return !name || !off.has(chatKey(b.bundleId, name));
    });
    return items.length === b.items.length ? b : { ...b, items };
}

const APP_NAMES: Record<string, string> = {
    'com.apple.mail': 'Mail',
    'com.apple.mobilesms': 'Messages',
    'com.apple.ichat': 'Messages',
    'com.apple.ical': 'Calendar',
    'com.apple.reminders': 'Reminders',
    'com.apple.facetime': 'FaceTime',
    'com.apple.mobilephone': 'Phone',
    'com.apple.findmy': 'Find My',
    'com.apple.home': 'Home',
    'com.apple.passbook': 'Wallet',
    'com.apple.notes': 'Notes',
    'com.apple.clock': 'Clock',
    'com.apple.testflight': 'TestFlight',
    'com.apple.appstore': 'App Store',
    'com.google.chrome': 'Chrome',
    'company.thebrowser.browser': 'Arc',
    'com.apple.safari': 'Safari',
    'com.tinyspeck.slackmacgap': 'Slack',
    'ru.keepcoder.telegram': 'Telegram',
    'org.telegram.desktop': 'Telegram',
    'com.tencent.xinwechat': 'WeChat',
    'com.hnc.discord': 'Discord',
    'net.whatsapp.whatsapp': 'WhatsApp',
    'com.microsoft.teams2': 'Teams',
    'us.zoom.xos': 'Zoom',
    'com.raycast.macos': 'Raycast',
    'com.electron.lark': 'Lark',
    'com.bytedance.lark': 'Feishu',
};

export function appName(bundleId: string): string {
    const id = bundleId.toLowerCase();
    if (APP_NAMES[id]) return APP_NAMES[id];
    const last = id.split(/[.:]/).filter(Boolean).pop() ?? id;
    return last ? last[0].toUpperCase() + last.slice(1) : bundleId;
}

// ── binary plist ────────────────────────────────────────────────────────

/** Apple's reference date (2001-01-01) in Unix seconds. */
const MAC_EPOCH = 978307200;

/**
 * A small `bplist00` reader: enough for Notification Center records
 * (dicts, arrays, strings, numbers, dates, data, UIDs). Throws on anything
 * that is not a well-formed binary plist.
 */
export function parseBinaryPlist(buf: Buffer): unknown {
    if (buf.length < 40 || buf.toString('ascii', 0, 8) !== 'bplist00') throw new Error('not a binary plist');
    const t = buf.length - 32;
    const offsetSize = buf.readUInt8(t + 6);
    const refSize = buf.readUInt8(t + 7);
    const numObjects = Number(buf.readBigUInt64BE(t + 8));
    const top = Number(buf.readBigUInt64BE(t + 16));
    const tableAt = Number(buf.readBigUInt64BE(t + 24));
    if (!offsetSize || !refSize || numObjects <= 0 || top >= numObjects || tableAt + numObjects * offsetSize > t) throw new Error('bad plist trailer');

    const uint = (at: number, size: number): number => {
        let v = 0;
        for (let i = 0; i < size; i++) v = v * 256 + buf[at + i];
        return v;
    };
    const offsetOf = (ref: number) => uint(tableAt + ref * offsetSize, offsetSize);
    const depth = { n: 0 };

    const read = (ref: number): unknown => {
        if (ref >= numObjects) throw new Error('bad object ref');
        if (++depth.n > 512) throw new Error('plist too deep');
        try {
            return readAt(offsetOf(ref));
        } finally {
            depth.n--;
        }
    };

    // Length nibble 0xF means an int object follows with the real length.
    const lengthAt = (at: number): { len: number; start: number } => {
        const nib = buf[at] & 0x0f;
        if (nib !== 0x0f) return { len: nib, start: at + 1 };
        const size = 1 << (buf[at + 1] & 0x0f);
        return { len: uint(at + 2, size), start: at + 2 + size };
    };

    const readAt = (at: number): unknown => {
        const marker = buf[at];
        const kind = marker >> 4;
        const info = marker & 0x0f;
        switch (kind) {
            case 0x0:
                return info === 0x08 ? false : info === 0x09 ? true : null;
            case 0x1: {
                const size = 1 << info;
                if (size === 8) return Number(buf.readBigInt64BE(at + 1));
                if (size === 16) return Number(buf.readBigInt64BE(at + 9));
                return uint(at + 1, size);
            }
            case 0x2:
                return info === 2 ? buf.readFloatBE(at + 1) : buf.readDoubleBE(at + 1);
            case 0x3:
                return new Date((buf.readDoubleBE(at + 1) + MAC_EPOCH) * 1000);
            case 0x4: {
                const { len, start } = lengthAt(at);
                return buf.subarray(start, start + len);
            }
            case 0x5: {
                const { len, start } = lengthAt(at);
                return buf.toString('latin1', start, start + len);
            }
            case 0x6: {
                const { len, start } = lengthAt(at);
                const raw = Buffer.from(buf.subarray(start, start + len * 2));
                raw.swap16();
                return raw.toString('utf16le');
            }
            case 0x8:
                return { uid: uint(at + 1, info + 1) };
            case 0xa:
            case 0xc: {
                const { len, start } = lengthAt(at);
                const out: unknown[] = [];
                for (let i = 0; i < len; i++) out.push(read(uint(start + i * refSize, refSize)));
                return out;
            }
            case 0xd: {
                const { len, start } = lengthAt(at);
                const out: Record<string, unknown> = {};
                for (let i = 0; i < len; i++) {
                    const k = read(uint(start + i * refSize, refSize));
                    out[String(k)] = read(uint(start + (len + i) * refSize, refSize));
                }
                return out;
            }
            default:
                throw new Error(`unsupported plist object 0x${marker.toString(16)}`);
        }
    };

    return read(top);
}

/** One `record` row → a notification, or null when it carries no text. */
export function decodeRecord(recId: number, bundleId: string, data: Buffer): MacNotification | null {
    let root: unknown;
    try {
        root = parseBinaryPlist(data);
    } catch {
        return null;
    }
    if (!root || typeof root !== 'object') return null;
    const r = root as Record<string, unknown>;
    const req = (r.req && typeof r.req === 'object' ? r.req : {}) as Record<string, unknown>;
    const str = (v: unknown) => (typeof v === 'string' && v.trim() ? v.trim() : undefined);
    const title = str(req.titl);
    const subtitle = str(req.subt);
    const body = str(req.body);
    if (!title && !body) return null;
    const app = str(r.app) ?? bundleId;
    return {
        recId,
        bundleId: app.toLowerCase(),
        app: appName(app),
        title,
        subtitle,
        body,
        deliveredAt: r.date instanceof Date ? r.date : typeof r.date === 'number' ? new Date((r.date + MAC_EPOCH) * 1000) : undefined,
    };
}

/** Group notifications per app, oldest first, at most `perApp` each (the newest). */
export function batchByApp(items: MacNotification[], perApp = 10): NotificationBatch[] {
    const groups = new Map<string, NotificationBatch>();
    for (const n of [...items].sort((a, b) => a.recId - b.recId)) {
        let g = groups.get(n.bundleId);
        if (!g) groups.set(n.bundleId, (g = { bundleId: n.bundleId, app: n.app, items: [] }));
        g.items.push(n);
    }
    for (const g of groups.values()) if (g.items.length > perApp) g.items = g.items.slice(-perApp);
    return [...groups.values()];
}

/**
 * The text triage reads for one app's batch, and the conversation it
 * belongs to. The key is the chat (the title, which apps such as WeChat set
 * to the sender or group) when every notification shares one, else the
 * app: never the count, which changed with each batch and split one chat
 * into a new thread per batch size.
 */
export function batchText(b: NotificationBatch): { subject?: string; text: string; threadKey: string } {
    const line = (n: MacNotification) =>
        [n.title, n.subtitle && n.subtitle !== n.title ? `(${n.subtitle})` : '', n.body ? `: ${n.body}` : ''].join(' ').replace(/\s+:/, ':').trim();
    const titles = new Set(b.items.map(n => (n.title ?? '').trim().toLowerCase()));
    const chat = titles.size === 1 ? [...titles][0] : '';
    const threadKey = chat ? `${b.bundleId}:${chat}` : b.bundleId;
    if (b.items.length === 1) {
        const n = b.items[0];
        return { subject: n.title, text: [n.subtitle, n.body].filter(Boolean).join('\n') || n.title || '', threadKey };
    }
    return { subject: `${b.items.length} notifications`, text: b.items.map(n => `- ${line(n)}`).join('\n'), threadKey };
}

/** The sender at the start of a group message's body ("Name: text"), when it looks like a name. */
function bodySender(body: string | undefined): string {
    const m = /^\s*([^:：\n]{1,40})[:：]/.exec(body ?? '');
    return m ? m[1].trim() : '';
}

/** A pattern is part of a chat or sender name, any case; blanks never match. */
export function notificationMatches(n: MacNotification, patterns: readonly string[]): boolean {
    const names = [n.title, n.subtitle, bodySender(n.body)].map(x => (x ?? '').trim().toLowerCase()).filter(Boolean);
    return patterns.some(p => {
        const q = p.trim().toLowerCase();
        return !!q && names.some(x => x.includes(q));
    });
}

/**
 * The notifications that may reach triage by chat or sender (Settings →
 * Personal agent → notifications): any matching `ignore` are left out, and
 * when `only` has entries, so is any matching none of them. A group or a
 * person is matched by part of its name in the title, subtitle, or the
 * "Name:" a group message starts with (Discord: tangcuyu, Feishu groups on
 * Linux).
 */
export function filterBatch(b: NotificationBatch, ignore: readonly string[], only: readonly string[]): NotificationBatch {
    const wanted = only.some(x => x.trim());
    const items = b.items.filter(n => !notificationMatches(n, ignore) && (!wanted || notificationMatches(n, only)));
    return items.length === b.items.length ? b : { ...b, items };
}

// ── the watcher ─────────────────────────────────────────────────────────

/** Rows newer than `afterRecId`, read from a database file. Injected in tests. */
export type RecordReader = (
    dbFile: string,
    afterRecId: number | null
) => {
    maxRecId: number;
    rows: { recId: number; bundleId: string; data: Buffer }[];
    /** On the first read: the apps the database already holds notifications from, busiest first. */
    apps?: { bundleId: string; count: number }[];
};

export interface WatcherOptions {
    enabled(): boolean;
    muted(): string[];
    onBatch(batch: NotificationBatch): void;
    onStatus?(status: NotificationWatchStatus): void;
    /** New apps or counts in `seenApps()`. */
    onSeen?(): void;
    workDir: string;
    reader: RecordReader;
    intervalMs?: number;
    dbPaths?: string[];
    platform?: NodeJS.Platform;
}

export class MacNotificationWatcher {
    private timer: ReturnType<typeof setInterval> | null = null;
    private cursor: number | null = null;
    private lastStamp = '';
    private _status: NotificationWatchStatus = 'off';
    private _error: string | undefined;
    private seen = new Map<string, SeenApp>();

    constructor(private readonly opts: WatcherOptions) {}

    get status(): NotificationWatchStatus {
        return this._status;
    }

    get error(): string | undefined {
        return this._error;
    }

    /** Apps that sent notifications since Alma started, busiest first (for the mute list). */
    seenApps(limit = 30): SeenApp[] {
        return [...this.seen.values()]
            .sort((a, b) => b.count - a.count || b.lastAt.localeCompare(a.lastAt))
            .slice(0, limit)
            .map(a => ({ ...a, chats: [...(a.chats ?? [])].sort((x, y) => y.count - x.count) }));
    }

    start(): void {
        if (this.timer) return;
        this.timer = setInterval(() => this.poll(), this.opts.intervalMs ?? 30_000);
        this.timer.unref?.();
        this.poll();
    }

    stop(): void {
        if (this.timer) clearInterval(this.timer);
        this.timer = null;
    }

    /** One pass. Public so a settings change can take effect at once. */
    poll(): void {
        if ((this.opts.platform ?? process.platform) !== 'darwin') return this.setStatus('unsupported');
        if (!this.opts.enabled()) {
            // Turning it back on starts from "now", not from what piled up meanwhile.
            this.cursor = null;
            this.lastStamp = '';
            return this.setStatus('off');
        }
        const src = (this.opts.dbPaths ?? notificationDbCandidates()).find(p => {
            try {
                fs.accessSync(path.dirname(p));
                return fs.existsSync(p);
            } catch (err) {
                return isPermissionError(err);
            }
        });
        if (!src) return this.setStatus('unsupported');
        try {
            const stamp = statStamp(src);
            if (stamp === this.lastStamp && this.cursor != null) return this.setStatus('ok');
            const copy = this.copyDb(src);
            const { maxRecId, rows, apps } = this.opts.reader(copy, this.cursor);
            this.lastStamp = stamp;
            const first = this.cursor == null;
            // A flood past the read limit is dropped, and a rebuilt database starts over.
            this.cursor = maxRecId;
            this.setStatus('ok');
            if (first) {
                // History is not news, but its apps belong in the mute list:
                // otherwise the list is empty after every restart until each
                // app happens to post again (Discord: Linka).
                if (this.seedSeen(apps ?? [])) this.opts.onSeen?.();
                return;
            }
            const decoded = rows
                .filter(r => !isSystemApp(r.bundleId))
                .map(r => decodeRecord(r.recId, r.bundleId, r.data))
                .filter((n): n is MacNotification => !!n && !isSystemApp(n.bundleId));
            const now = new Date().toISOString();
            for (const n of decoded) {
                const e = this.seen.get(n.bundleId) ?? { bundleId: n.bundleId, app: n.app, count: 0, lastAt: now };
                e.count++;
                e.lastAt = now;
                addChat(e, chatName(n));
                this.seen.set(n.bundleId, e);
            }
            if (decoded.length) this.opts.onSeen?.();
            const muted = this.opts.muted();
            for (const b of batchByApp(decoded.filter(n => !isSkippedApp(n.bundleId, muted)))) this.opts.onBatch(b);
        } catch (err) {
            if (isPermissionError(err)) return this.setStatus('needs_access');
            this._error = err instanceof Error ? err.message : String(err);
            this.setStatus('error');
        }
    }

    private seedSeen(apps: { bundleId: string; count: number }[]): boolean {
        let added = false;
        for (const a of apps) {
            const id = a.bundleId.trim().toLowerCase();
            if (!id || isSystemApp(id) || this.seen.has(id)) continue;
            // count 0: the list's numbers stay "since Alma started".
            this.seen.set(id, { bundleId: id, app: appName(id), count: 0, lastAt: '' });
            added = true;
        }
        return added;
    }

    private copyDb(src: string): string {
        fs.mkdirSync(this.opts.workDir, { recursive: true });
        const dst = path.join(this.opts.workDir, 'notifications.db');
        for (const suffix of ['-wal', '-shm', '-journal']) fs.rmSync(dst + suffix, { force: true });
        fs.copyFileSync(src, dst);
        if (fs.existsSync(src + '-wal')) fs.copyFileSync(src + '-wal', dst + '-wal');
        return dst;
    }

    private setStatus(s: NotificationWatchStatus): void {
        if (s !== 'error') this._error = undefined;
        if (s === this._status) return;
        this._status = s;
        this.opts.onStatus?.(s);
    }
}

function statStamp(file: string): string {
    const parts = [file, file + '-wal'].map(f => {
        try {
            const st = fs.statSync(f);
            return `${st.size}:${st.mtimeMs}`;
        } catch (err) {
            if (isPermissionError(err)) throw err;
            return '-';
        }
    });
    return parts.join('|');
}

function isPermissionError(err: unknown): boolean {
    const code = (err as NodeJS.ErrnoException)?.code;
    return code === 'EPERM' || code === 'EACCES';
}

/** The reader the app uses: better-sqlite3 on the private copy. */
export function sqliteRecordReader(open: (file: string) => SqliteLike): RecordReader {
    return (file, after) => {
        const db = open(file);
        try {
            const max = (db.prepare('SELECT MAX(rec_id) AS m FROM record').get() as { m: number | null } | undefined)?.m ?? 0;
            if (after == null) {
                const apps = db
                    .prepare(
                        'SELECT a.identifier AS bundleId, COUNT(*) AS count FROM record r JOIN app a ON a.app_id = r.app_id GROUP BY a.app_id ORDER BY count DESC LIMIT 60'
                    )
                    .all() as { bundleId: string; count: number }[];
                return { maxRecId: max, rows: [], apps: apps.filter(x => typeof x.bundleId === 'string') };
            }
            const rows = db
                .prepare(
                    'SELECT r.rec_id AS recId, a.identifier AS bundleId, r.data AS data FROM record r JOIN app a ON a.app_id = r.app_id WHERE r.rec_id > ? ORDER BY r.rec_id LIMIT 300'
                )
                .all(after) as { recId: number; bundleId: string; data: Buffer }[];
            return { maxRecId: max, rows: rows.filter(r => Buffer.isBuffer(r.data)) };
        } finally {
            db.close();
        }
    };
}

export interface SqliteLike {
    prepare(sql: string): { get(...a: unknown[]): unknown; all(...a: unknown[]): unknown[] };
    close(): void;
}
