/**
 * `astra-app thread archive|unarchive|delete <id>...` take several ids, so an
 * agent asked to tidy up chats does it in one command (Discord: edc).
 * Archive is the sidebar's: metadata gtdStatus "archived", remembering where
 * the thread came from; unarchive puts it back there.
 */
import { execFile } from 'node:child_process';
import { createServer, type Server } from 'node:http';
import path from 'node:path';
import { promisify } from 'node:util';
import { afterEach, describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

let server: Server | null = null;
afterEach(async () => {
    await new Promise<void>(resolve => (server ? server.close(() => resolve()) : resolve()));
    server = null;
});

type Thread = { id: string; title: string; metadata?: unknown };

async function fakeAlma(threads: Thread[]) {
    const calls: { method: string; path: string; body?: any }[] = [];
    server = createServer((req, res) => {
        let raw = '';
        req.on('data', c => (raw += c));
        req.on('end', () => {
            const p = new URL(req.url ?? '/', 'http://x').pathname;
            calls.push({ method: req.method!, path: p, body: raw ? JSON.parse(raw) : undefined });
            res.setHeader('Content-Type', 'application/json');
            if (req.method === 'GET' && p === '/api/threads') return res.end(JSON.stringify(threads));
            const id = decodeURIComponent(p.split('/').pop() || '');
            if (!threads.some(t => t.id === id)) {
                res.statusCode = 404;
                return res.end(JSON.stringify({ error: 'Thread not found' }));
            }
            res.end(JSON.stringify({ ok: true }));
        });
    });
    await new Promise<void>(resolve => server!.listen(0, '127.0.0.1', resolve));
    const a = server.address();
    if (!a || typeof a === 'string') throw new Error('no port');
    return { url: `http://127.0.0.1:${a.port}`, calls };
}

async function run(url: string, ...args: string[]) {
    try {
        const { stdout, stderr } = await execFileAsync(process.execPath, [cliPath, 'thread', ...args], { env: { ...process.env, ALMA_API_URL: url } });
        return { code: 0, stdout, stderr };
    } catch (err) {
        const e = err as { code?: number; stderr?: string; stdout?: string };
        return { code: e.code ?? 1, stdout: e.stdout ?? '', stderr: e.stderr ?? '' };
    }
}

describe('astra-app thread archive/unarchive/delete', () => {
    it('archives several threads, remembering where each came from, and skips one already archived', async () => {
        const alma = await fakeAlma([
            { id: 'a', title: 'A', metadata: JSON.stringify({ gtdStatus: 'next', pinned: true }) },
            { id: 'b', title: 'B' },
            { id: 'c', title: 'C', metadata: { gtdStatus: 'archived', archivedFrom: 'inbox' } },
        ]);
        const r = await run(alma.url, 'archive', 'a', 'b', 'c');
        expect(r.code).toBe(0);
        const puts = alma.calls.filter(c => c.method === 'PUT');
        expect(puts.map(c => c.path)).toEqual(['/api/threads/a', '/api/threads/b']);
        expect(puts[0].body).toEqual({ metadata: { gtdStatus: 'archived', archivedFrom: 'next', pinned: true }, skipUpdatedAt: true });
        expect(puts[1].body).toEqual({ metadata: { gtdStatus: 'archived', archivedFrom: 'inbox' }, skipUpdatedAt: true });
        expect(r.stdout).toContain('already archived');
        expect(r.stdout).toContain('3/3 done');
    });

    it('unarchive puts a thread back where it was', async () => {
        const alma = await fakeAlma([{ id: 'a', title: 'A', metadata: { gtdStatus: 'archived', archivedFrom: 'waiting', x: 1 } }]);
        const r = await run(alma.url, 'unarchive', 'a');
        expect(r.code).toBe(0);
        expect(alma.calls.find(c => c.method === 'PUT')?.body).toEqual({ metadata: { gtdStatus: 'waiting', x: 1 }, skipUpdatedAt: true });
    });

    it('deletes several, goes on past one that fails, and exits non-zero', async () => {
        const alma = await fakeAlma([
            { id: 'a', title: 'A' },
            { id: 'c', title: 'C' },
        ]);
        const r = await run(alma.url, 'delete', 'a', 'missing', 'c');
        expect(r.code).toBe(1);
        expect(alma.calls.filter(c => c.method === 'DELETE').map(c => c.path)).toEqual(['/api/threads/a', '/api/threads/missing', '/api/threads/c']);
        expect(r.stderr).toContain('missing');
        expect(r.stdout).toContain('2/3 done, 1 failed');
    });

    it('needs at least one id', async () => {
        const alma = await fakeAlma([]);
        const r = await run(alma.url, 'archive');
        expect(r.code).toBe(1);
        expect(r.stderr).toContain('Usage: astra-app thread archive <id>...');
    });
});

describe('astra-app herdr archive/delete', () => {
    async function fakeHerdr() {
        const calls: { path: string; body: any }[] = [];
        server = createServer((req, res) => {
            let raw = '';
            req.on('data', c => (raw += c));
            req.on('end', () => {
                const p = new URL(req.url ?? '/', 'http://x').pathname;
                const body = raw ? JSON.parse(raw) : {};
                calls.push({ path: p, body });
                res.setHeader('Content-Type', 'application/json');
                if (body.pane === 'gone') return res.end(JSON.stringify({ error: { code: 'not_found', message: 'no herdr chat gone' } }));
                if (p === '/api/herdr/archive') return res.end(JSON.stringify({ chat: { title: `T ${body.pane}` } }));
                if (p === '/api/herdr/delete') return res.end(JSON.stringify({ ok: true, removed: [] }));
                res.statusCode = 404;
                res.end('{}');
            });
        });
        await new Promise<void>(resolve => server!.listen(0, '127.0.0.1', resolve));
        const a = server!.address();
        if (!a || typeof a === 'string') throw new Error('no port');
        return { url: `http://127.0.0.1:${a.port}`, calls };
    }
    async function herdr(url: string, env: Record<string, string>, ...args: string[]) {
        const e: Record<string, string | undefined> = { ...process.env, ALMA_API_URL: url, ...env };
        if (!env.HERDR_PANE_ID) delete e.HERDR_PANE_ID;
        delete e.HC_TERMINAL_ID;
        try {
            const { stdout, stderr } = await execFileAsync(process.execPath, [cliPath, 'herdr', ...args], { env: e });
            return { code: 0, stdout, stderr };
        } catch (err) {
            const x = err as { code?: number; stderr?: string; stdout?: string };
            return { code: x.code ?? 1, stdout: x.stdout ?? '', stderr: x.stderr ?? '' };
        }
    }

    it('archives several chats, but never the one running the command', async () => {
        const h = await fakeHerdr();
        const r = await herdr(h.url, { HERDR_PANE_ID: 'self' }, 'archive', 'p1', '--pane', 'p2', 'self');
        expect(r.code).toBe(0);
        expect(h.calls.map(c => c.body.pane)).toEqual(['p1', 'p2']);
        expect(r.stdout).toContain('Archived p1');
        expect(r.stdout).toContain('this chat itself');
    });

    it('deletes several, reports the one that fails, and passes --session-record', async () => {
        const h = await fakeHerdr();
        const r = await herdr(h.url, {}, 'delete', 'p1', 'gone', 'p3', '--session-record');
        expect(r.code).toBe(1);
        expect(h.calls.map(c => [c.path, c.body.pane, c.body.session_record])).toEqual([
            ['/api/herdr/delete', 'p1', true],
            ['/api/herdr/delete', 'gone', true],
            ['/api/herdr/delete', 'p3', true],
        ]);
        expect(r.stderr).toContain('no herdr chat gone');
        expect(r.stdout).toContain('2/3 done, 1 failed');
    });
});
