import { execFileSync } from 'child_process';
import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import {
    appName,
    batchByApp,
    batchText,
    decodeRecord,
    chatKey,
    dropMutedChats,
    filterBatch,
    isSkippedApp,
    MacNotificationWatcher,
    parseBinaryPlist,
    type MacNotification,
    type NotificationBatch,
    type RecordReader,
} from './macNotifications';

// ── a minimal bplist00 writer, so the tests need no real notification data ──

type PV = string | number | boolean | Date | PV[] | { [k: string]: PV };

function writeBinaryPlist(root: PV): Buffer {
    const objects: Buffer[] = [];
    const refSize = 2;
    const ref = (n: number) => {
        const b = Buffer.alloc(2);
        b.writeUInt16BE(n);
        return b;
    };
    const lenMarker = (kind: number, len: number) => {
        if (len < 15) return Buffer.from([(kind << 4) | len]);
        const b = Buffer.alloc(4);
        b[0] = (kind << 4) | 0x0f;
        b[1] = 0x11; // 2-byte int follows
        b.writeUInt16BE(len, 2);
        return b.subarray(0, 4);
    };
    const add = (v: PV): number => {
        const i = objects.length;
        objects.push(Buffer.alloc(0));
        let out: Buffer;
        if (typeof v === 'boolean') out = Buffer.from([v ? 0x09 : 0x08]);
        else if (typeof v === 'number') {
            out = Buffer.alloc(9);
            out[0] = 0x13;
            out.writeBigInt64BE(BigInt(v), 1);
        } else if (v instanceof Date) {
            out = Buffer.alloc(9);
            out[0] = 0x33;
            out.writeDoubleBE(v.getTime() / 1000 - 978307200, 1);
        } else if (typeof v === 'string') {
            if (![...v].some(c => c.charCodeAt(0) > 0x7f)) out = Buffer.concat([lenMarker(0x5, v.length), Buffer.from(v, 'latin1')]);
            else {
                const u = Buffer.from(v, 'utf16le');
                u.swap16();
                out = Buffer.concat([lenMarker(0x6, v.length), u]);
            }
        } else if (Array.isArray(v)) {
            const refs = v.map(add);
            out = Buffer.concat([lenMarker(0xa, refs.length), ...refs.map(ref)]);
        } else {
            const keys = Object.keys(v);
            const kr = keys.map(k => add(k));
            const vr = keys.map(k => add(v[k]));
            out = Buffer.concat([lenMarker(0xd, keys.length), ...kr.map(ref), ...vr.map(ref)]);
        }
        objects[i] = out;
        return i;
    };
    const top = add(root);
    const header = Buffer.from('bplist00', 'ascii');
    const offsets: number[] = [];
    let at = header.length;
    for (const o of objects) {
        offsets.push(at);
        at += o.length;
    }
    const table = Buffer.concat(
        offsets.map(o => {
            const b = Buffer.alloc(4);
            b.writeUInt32BE(o);
            return b;
        })
    );
    const trailer = Buffer.alloc(32);
    trailer[6] = 4;
    trailer[7] = refSize;
    trailer.writeBigUInt64BE(BigInt(objects.length), 8);
    trailer.writeBigUInt64BE(BigInt(top), 16);
    trailer.writeBigUInt64BE(BigInt(at), 24);
    return Buffer.concat([header, ...objects, table, trailer]);
}

function record(app: string, req: Record<string, string>, date = new Date('2026-11-04T09:30:00Z')): Buffer {
    return writeBinaryPlist({ app, date, req, uuid: 'x', styl: 1, srce: ['a', 'b'] });
}

// ── tests ───────────────────────────────────────────────────────────────

describe('parseBinaryPlist', () => {
    it('reads dicts, arrays, strings, numbers, booleans and dates', () => {
        const v = parseBinaryPlist(
            writeBinaryPlist({
                s: 'hello',
                u: 'Grüße 你好 👋',
                n: 42,
                neg: -7,
                t: true,
                f: false,
                d: new Date('2026-01-02T03:04:05Z'),
                a: ['x', 1],
                long: 'y'.repeat(40),
            })
        ) as Record<string, unknown>;
        expect(v).toMatchObject({ s: 'hello', u: 'Grüße 你好 👋', n: 42, neg: -7, t: true, f: false, a: ['x', 1], long: 'y'.repeat(40) });
        expect((v.d as Date).toISOString()).toBe('2026-01-02T03:04:05.000Z');
    });

    it('rejects what is not a binary plist', () => {
        expect(() => parseBinaryPlist(Buffer.from('<?xml version="1.0"?><plist></plist>'.padEnd(64)))).toThrow();
        expect(() => parseBinaryPlist(Buffer.from('bplist00'))).toThrow();
        const bad = writeBinaryPlist({ a: 'b' });
        bad.writeBigUInt64BE(99n, bad.length - 16); // top object out of range
        expect(() => parseBinaryPlist(bad)).toThrow();
    });

    it.runIf(process.platform === 'darwin' && fs.existsSync('/usr/bin/plutil'))('reads what Apple’s own writer produces', () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'bplist-'));
        try {
            const file = path.join(dir, 'p.plist');
            fs.writeFileSync(
                file,
                `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>app</key><string>com.tinyspeck.slackmacgap</string><key>date</key><real>784000000.5</real><key>req</key><dict><key>titl</key><string>Amy — #general</string><key>body</key><string>Lunch at 12? 🍜</string></dict><key>big</key><integer>5000000000</integer></dict></plist>`
            );
            execFileSync('/usr/bin/plutil', ['-convert', 'binary1', file]);
            const v = parseBinaryPlist(fs.readFileSync(file)) as Record<string, unknown>;
            expect(v).toMatchObject({
                app: 'com.tinyspeck.slackmacgap',
                date: 784000000.5,
                big: 5000000000,
                req: { titl: 'Amy — #general', body: 'Lunch at 12? 🍜' },
            });
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });
});

describe('decodeRecord', () => {
    it('turns a Notification Center record into a notification', () => {
        const n = decodeRecord(7, 'com.tinyspeck.slackmacgap', record('com.tinyspeck.slackmacgap', { titl: 'Amy', subt: '#general', body: 'Lunch?' }));
        expect(n).toMatchObject({ recId: 7, bundleId: 'com.tinyspeck.slackmacgap', app: 'Slack', title: 'Amy', subtitle: '#general', body: 'Lunch?' });
        expect(n?.deliveredAt?.toISOString()).toBe('2026-11-04T09:30:00.000Z');
    });
    it('skips records without text, and garbage', () => {
        expect(decodeRecord(1, 'x', record('com.x.app', { titl: '  ' }))).toBeNull();
        expect(decodeRecord(1, 'x', Buffer.from('nope'))).toBeNull();
    });
});

describe('apps', () => {
    it('names known and unknown apps', () => {
        expect(appName('com.apple.MobileSMS')).toBe('Messages');
        expect(appName('com.example.coolapp')).toBe('Coolapp');
    });
    it('always skips Alma and system plumbing, and the muted ones', () => {
        expect(isSkippedApp('me.cyberkiller1999.astra.desk', [])).toBe(true);
        expect(isSkippedApp('com.apple.screentime.notifications', [])).toBe(true);
        expect(isSkippedApp('com.tinyspeck.slackmacgap', [])).toBe(false);
        expect(isSkippedApp('com.tinyspeck.slackmacgap', ['COM.tinyspeck.slackmacgap'])).toBe(true);
    });
});

describe('batching', () => {
    const n = (recId: number, bundleId: string, title: string, body?: string): MacNotification => ({ recId, bundleId, app: appName(bundleId), title, body });

    it('groups per app, oldest first, keeping the newest few', () => {
        const items = [n(3, 'a.slack', 'c'), n(1, 'a.slack', 'a'), n(2, 'b.mail', 'm'), n(4, 'a.slack', 'd')];
        const batches = batchByApp(items, 2);
        expect(batches.map(b => [b.bundleId, b.items.map(i => i.title)])).toEqual([
            ['a.slack', ['c', 'd']],
            ['b.mail', ['m']],
        ]);
    });
    it('writes one notification plainly and several as a list', () => {
        const one: NotificationBatch = { bundleId: 'x', app: 'X', items: [n(1, 'x', 'Amy', 'Lunch?')] };
        expect(batchText(one)).toEqual({ subject: 'Amy', text: 'Lunch?', threadKey: 'x:amy' });
        const two: NotificationBatch = { bundleId: 'x', app: 'X', items: [n(1, 'x', 'Amy', 'Lunch?'), { ...n(2, 'x', 'Bob', 'CI red'), subtitle: '#eng' }] };
        expect(batchText(two)).toEqual({ subject: '2 notifications', text: '- Amy: Lunch?\n- Bob (#eng): CI red', threadKey: 'x' });
    });
    it('keeps one chat on one key however many notifications a batch holds', () => {
        const batch = (k: number): NotificationBatch => ({
            bundleId: 'com.tencent.xinwechat',
            app: 'WeChat',
            items: Array.from({ length: k }, (_, i) => n(i + 1, 'com.tencent.xinwechat', 'Amy', `m${i}`)),
        });
        const keys = [1, 2, 3].map(k => batchText(batch(k)).threadKey);
        expect(new Set(keys)).toEqual(new Set(['com.tencent.xinwechat:amy']));
    });
});

describe('MacNotificationWatcher', () => {
    let dir: string;
    let db: string;
    beforeEach(() => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'notif-'));
        db = path.join(dir, 'db');
        fs.writeFileSync(db, 'v1');
    });
    afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

    function setup(rows: { recId: number; bundleId: string; data: Buffer }[]) {
        let enabled = true;
        let muted: string[] = [];
        const batches: NotificationBatch[] = [];
        const statuses: string[] = [];
        const reader: RecordReader = (_file, after) => ({
            maxRecId: rows.reduce((m, r) => Math.max(m, r.recId), 0),
            rows: after == null ? [] : rows.filter(r => r.recId > after),
            apps:
                after == null
                    ? [...new Set(rows.map(r => r.bundleId))].map(b => ({ bundleId: b, count: rows.filter(r => r.bundleId === b).length }))
                    : undefined,
        });
        const w = new MacNotificationWatcher({
            enabled: () => enabled,
            muted: () => muted,
            onBatch: b => batches.push(b),
            onStatus: s => statuses.push(s),
            workDir: path.join(dir, 'work'),
            reader,
            dbPaths: [db],
            platform: 'darwin',
        });
        // The watcher re-reads only when size or mtime moved. Same-size writes a
        // few ms apart can share an mtime on a coarse-clock filesystem (Linux,
        // WSL), so each touch also steps the mtime forward a second.
        let tick = Math.floor(Date.now() / 1000);
        const touch = (v: string) => {
            fs.writeFileSync(db, v);
            tick += 1;
            fs.utimesSync(db, tick, tick);
        };
        return { w, batches, statuses, touch, setEnabled: (v: boolean) => (enabled = v), setMuted: (m: string[]) => (muted = m) };
    }

    const slack = (id: number, body: string) => ({
        recId: id,
        bundleId: 'com.tinyspeck.slackmacgap',
        data: record('com.tinyspeck.slackmacgap', { titl: 'Amy', body }),
    });

    it('treats what is already there as history, then batches what is new', () => {
        const rows = [slack(1, 'old')];
        const { w, batches, touch } = setup(rows);
        w.poll();
        expect(w.status).toBe('ok');
        expect(batches).toHaveLength(0);

        rows.push(slack(2, 'new one'), slack(3, 'another'), {
            recId: 4,
            bundleId: 'me.cyberkiller1999.astra.desk',
            data: record('me.cyberkiller1999.astra.desk', { titl: 'Alma', body: 'its own' }),
        });
        w.poll(); // unchanged file: not read again
        expect(batches).toHaveLength(0);
        touch('v2');
        w.poll();
        expect(batches).toHaveLength(1);
        expect(batches[0].items.map(i => i.body)).toEqual(['new one', 'another']);
        expect(w.seenApps()).toEqual([expect.objectContaining({ bundleId: 'com.tinyspeck.slackmacgap', app: 'Slack', count: 2 })]);
    });

    it('lists the apps already in the database right away, for muting', () => {
        const rows = [
            slack(1, 'old'),
            { recId: 2, bundleId: 'com.tencent.xinWeChat', data: record('com.tencent.xinWeChat', { titl: 'A', body: 'b' }) },
            { recId: 3, bundleId: 'com.apple.controlcenter', data: record('com.apple.controlcenter', { titl: 'x', body: 'y' }) },
        ];
        const { w, batches, touch } = setup(rows);
        w.poll();
        expect(batches).toHaveLength(0);
        expect(w.seenApps().map(a => [a.bundleId, a.count])).toEqual([
            ['com.tinyspeck.slackmacgap', 0],
            ['com.tencent.xinwechat', 0],
        ]);
        rows.push(slack(4, 'new one'));
        touch('v2');
        w.poll();
        expect(w.seenApps()[0]).toMatchObject({ bundleId: 'com.tinyspeck.slackmacgap', app: 'Slack', count: 1 });
        expect(w.seenApps()).toHaveLength(2);
    });

    it('skips muted apps but still lists them', () => {
        const rows = [slack(1, 'old')];
        const { w, batches, touch, setMuted } = setup(rows);
        w.poll();
        setMuted(['com.tinyspeck.slackmacgap']);
        rows.push(slack(2, 'muted'));
        touch('v2');
        w.poll();
        expect(batches).toHaveLength(0);
        expect(w.seenApps()[0]).toMatchObject({ app: 'Slack', count: 1 });
    });

    it('starts over from now after being switched off', () => {
        const rows = [slack(1, 'old')];
        const { w, batches, touch, setEnabled } = setup(rows);
        w.poll();
        setEnabled(false);
        rows.push(slack(2, 'while off'));
        touch('v2');
        w.poll();
        expect(w.status).toBe('off');
        setEnabled(true);
        w.poll();
        expect(batches).toHaveLength(0);
        rows.push(slack(3, 'after'));
        touch('v3');
        w.poll();
        expect(batches[0].items.map(i => i.body)).toEqual(['after']);
    });

    it('reports when it lacks Full Disk Access', () => {
        const { w, statuses } = setup([]);
        const denied: RecordReader = () => {
            throw Object.assign(new Error('operation not permitted'), { code: 'EPERM' });
        };
        const blocked = new MacNotificationWatcher({
            enabled: () => true,
            muted: () => [],
            onBatch: () => {},
            workDir: path.join(dir, 'work2'),
            reader: denied,
            dbPaths: [db],
            platform: 'darwin',
        });
        blocked.poll();
        expect(blocked.status).toBe('needs_access');
        w.poll();
        expect(statuses).toEqual(['ok']);
    });

    it('does nothing off macOS', () => {
        const w = new MacNotificationWatcher({
            enabled: () => true,
            muted: () => [],
            onBatch: () => {},
            workDir: dir,
            reader: () => ({ maxRecId: 0, rows: [] }),
            platform: 'linux',
        });
        w.poll();
        expect(w.status).toBe('unsupported');
    });
});

describe('filterBatch', () => {
    const n = (recId: number, title: string, body?: string, subtitle?: string): MacNotification => ({ recId, bundleId: 'feishu', app: 'Feishu', title, body, subtitle });
    const b: NotificationBatch = {
        bundleId: 'feishu',
        app: 'Feishu',
        items: [n(1, '项目周会群', '张三: 下午三点开会'), n(2, '李四', '在吗'), n(3, '闲聊群', 'Boss：今晚上线'), n(4, 'Other', 'hi', 'Release Team')],
    };
    const ids = (x: NotificationBatch) => x.items.map(i => i.recId);

    it('keeps everything when no rule is set', () => {
        expect(filterBatch(b, [], [])).toBe(b);
        expect(filterBatch(b, ['  '], [''])).toBe(b);
    });

    it('drops a group or person by part of its name, any case', () => {
        expect(ids(filterBatch(b, ['闲聊'], []))).toEqual([1, 2, 4]);
        expect(ids(filterBatch(b, ['张三', 'release'], []))).toEqual([2, 3]);
    });

    it('keeps only the listed ones, and an ignored one stays out', () => {
        expect(ids(filterBatch(b, [], ['boss', '李四']))).toEqual([2, 3]);
        expect(ids(filterBatch(b, ['闲聊群'], ['boss', '李四']))).toEqual([2]);
    });

    it('reads a sender only at the start of the body', () => {
        expect(ids(filterBatch({ ...b, items: [n(5, 'Chat', '会议: 张三 也来')] }, ['张三'], []))).toEqual([5]);
    });
});

describe('dropMutedChats', () => {
    const n = (recId: number, title: string): MacNotification => ({ recId, bundleId: 'com.tencent.xinWeChat', app: 'WeChat', title });
    const b: NotificationBatch = { bundleId: 'com.tencent.xinWeChat', app: 'WeChat', items: [n(1, '闲聊群'), n(2, ' Boss '), n(3, '闲聊群2')] };

    it('switches off one chat under its app (Discord: tangcuyu)', () => {
        expect(dropMutedChats(b, [])).toBe(b);
        expect(dropMutedChats(b, [chatKey('com.tencent.xinwechat', '闲聊群')]).items.map(i => i.recId)).toEqual([2, 3]);
        expect(dropMutedChats(b, ['com.tencent.xinwechat:boss']).items.map(i => i.recId)).toEqual([1, 3]);
        expect(dropMutedChats(b, ['other.app:闲聊群'])).toBe(b);
    });
});
