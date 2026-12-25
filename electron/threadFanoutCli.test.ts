import { afterAll, beforeAll, beforeEach, describe, expect, it } from 'vitest';
import { createServer, type Server } from 'node:http';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import path from 'node:path';

const run = promisify(execFile);

type Req = { method: string; url: string; body: unknown };

describe('astra-app thread send / spawn / wait', () => {
    let server: Server;
    let base: string;
    const requests: Req[] = [];
    // run-status answers per thread, consumed one per poll (the last one repeats).
    let statuses: Record<string, Array<{ code: number; body: unknown }>> = {};
    let sendBusy = 0;
    let sendSteerWarning: { ignored: string[]; warning: string } | null = null;
    beforeAll(async () => {
        server = createServer(async (req, res) => {
            const chunks: Buffer[] = [];
            for await (const chunk of req) chunks.push(Buffer.from(chunk));
            const raw = Buffer.concat(chunks).toString();
            requests.push({ method: req.method!, url: req.url!, body: raw ? JSON.parse(raw) : undefined });
            const reply = (code: number, body: unknown) => {
                res.writeHead(code, { 'Content-Type': 'application/json' });
                res.end(JSON.stringify(body));
            };
            const url = new URL(req.url!, 'http://x');
            const status = /^\/api\/threads\/([^/]+)\/run-status$/.exec(url.pathname);
            if (status) {
                const list = statuses[decodeURIComponent(status[1])] ?? [{ code: 404, body: { error: 'Thread not found' } }];
                const next = list.length > 1 ? list.shift()! : list[0];
                return reply(next.code, next.body);
            }
            if (/\/send$/.test(url.pathname)) {
                if (sendBusy > 0) {
                    sendBusy--;
                    return reply(409, { error: 'Thread is busy' });
                }
                if (sendSteerWarning) {
                    return reply(200, { ok: true, threadId: 't1', steered: true, ...sendSteerWarning });
                }
                return reply(202, { ok: true, started: true, model: 'p:m' });
            }
            if (req.method === 'POST' && url.pathname === '/api/threads') return reply(201, { id: 'new-1', title: 'x' });
            if (req.method === 'GET' && url.pathname === '/api/threads/coord') return reply(200, { id: 'coord', workspaceId: 'ws-9' });
            return reply(404, { error: 'nope' });
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    });
    afterAll(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
    });
    beforeEach(() => {
        requests.length = 0;
        statuses = {};
        sendBusy = 0;
        sendSteerWarning = null;
    });
    const cli = (env: Record<string, string>, ...args: string[]) =>
        run(process.execPath, [path.resolve('bin/alma'), 'thread', ...args], { env: { ...process.env, ALMA_THREAD_ID: '', ALMA_API_URL: base, ...env } });
    const fails = async (p: Promise<unknown>) => {
        try {
            await p;
        } catch (err) {
            return err as { code: number; stdout: string; stderr: string };
        }
        throw new Error('expected a non-zero exit');
    };
    const idle = (id: string, state: string, text?: string, extra: Record<string, unknown> = {}) => ({
        code: 200,
        body: { id, title: `T ${id}`, busy: false, reasons: [], state, ...(text ? { reply: { messageId: 'm', text } } : { reply: null }), ...extra },
    });
    const busy = (id: string) => ({ code: 200, body: { id, title: `T ${id}`, busy: true, reasons: ['generating'], state: 'running' } });

    it('send posts the prompt with the calling thread', async () => {
        const { stdout } = await cli({ ALMA_THREAD_ID: 'coord' }, 'send', 't1', '--model', 'p:m', 'do', 'part', 'one');
        expect(requests).toEqual([{ method: 'POST', url: '/api/threads/t1/send', body: { text: 'do part one', model: 'p:m', fromThreadId: 'coord' } }]);
        expect(stdout).toContain('astra-app thread wait t1');
    });

    it('send retries while the thread is between turns', async () => {
        sendBusy = 1;
        await cli({}, 'send', 't1', 'again');
        expect(requests.filter(r => r.url.endsWith('/send'))).toHaveLength(2);
    }, 15_000);

    it('send and wait refuse the calling thread itself', async () => {
        const s = await fails(cli({ ALMA_THREAD_ID: 'coord' }, 'send', 'coord', 'x'));
        expect(s.stderr).toContain('cannot send itself');
        const w = await fails(cli({ ALMA_THREAD_ID: 'coord' }, 'wait', 't1', 'coord'));
        expect(w.stderr).toContain('cannot wait itself');
        expect(requests).toEqual([]);
    });

    it('spawn creates the thread in the caller project, sends, prints only the id', async () => {
        const { stdout } = await cli({ ALMA_THREAD_ID: 'coord' }, 'spawn', 'Sub plan A', 'build', 'the', 'API');
        expect(stdout.trim()).toBe('new-1');
        expect(requests.map(r => `${r.method} ${r.url}`)).toEqual(['GET /api/threads/coord?tail=1', 'POST /api/threads', 'POST /api/threads/new-1/send']);
        expect(requests[1].body).toEqual({ title: 'Sub plan A', workspaceId: 'ws-9' });
        expect(requests[2].body).toEqual({ text: 'build the API', fromThreadId: 'coord' });
    });

    it('wait needs two idle reads, then prints each status and reply; exit 0 when all done', async () => {
        statuses = { a: [busy('a'), idle('a', 'done', 'report A'), busy('a'), idle('a', 'done', 'report A2')], b: [idle('b', 'done', 'report B')] };
        const { stdout } = await cli({}, 'wait', 'a', 'b', '--interval', '500ms', '--timeout', '30s');
        expect(stdout).toContain('=== T a [a] — done');
        // The idle read between two turns did not count: the second turn's reply is reported.
        expect(stdout).toContain('report A2');
        expect(stdout).not.toMatch(/report A\n/);
        expect(stdout).toContain('report B');
        expect(requests.every(r => r.url.includes('reply=1'))).toBe(true);
    }, 20_000);

    it('wait exits 1 when a thread errored or is missing', async () => {
        statuses = { a: [idle('a', 'error', undefined, { error: 'upstream 500' })], b: [idle('b', 'done', 'ok')] };
        const e = await fails(cli({}, 'wait', 'a', 'b', 'gone', '--interval', '500ms'));
        expect(e.code).toBe(1);
        expect(e.stdout).toContain('— error');
        expect(e.stdout).toContain('upstream 500');
        expect(e.stdout).toContain('[gone] — missing');
    }, 20_000);

    it('wait exits 124 on timeout, naming what still runs', async () => {
        statuses = { a: [busy('a')] };
        const e = await fails(cli({}, 'wait', 'a', '--interval', '500ms', '--timeout', '1s'));
        expect(e.code).toBe(124);
        expect(e.stdout).toContain('— timeout (still generating)');
    }, 20_000);

    it('wait passes --ignore-shells and keeps waiting through a server that is down', async () => {
        statuses = { a: [idle('a', 'done', 'fine')] };
        await cli({}, 'wait', 'a', '--ignore-shells', '--interval', '500ms');
        expect(requests[0].url).toBe('/api/threads/a/run-status?reply=1&ignoreShells=1');
        const down = await fails(
            run(process.execPath, [path.resolve('bin/alma'), 'thread', 'wait', 'a', '--interval', '500ms', '--timeout', '2s'], {
                env: { ...process.env, ALMA_THREAD_ID: '', ALMA_API_URL: 'http://127.0.0.1:9' },
            })
        );
        expect(down.code).toBe(124);
        expect(down.stderr).toContain('not answering');
    }, 20_000);

    it('help and usage lines document --model and full --effort allowlist, and send prints steer warning', async () => {
        const help = await cli({}, 'spawn', '--help');
        expect(help.stdout).toContain('--model');
        expect(help.stdout).toContain('--effort off|low|medium|high|xhigh|max|ultra|persistent');

        const sendUsage = await fails(cli({}, 'send'));
        expect(sendUsage.stderr).toContain('off|low|medium|high|xhigh|max|ultra|persistent');

        const spawnUsage = await fails(cli({}, 'spawn'));
        expect(spawnUsage.stderr).toContain('off|low|medium|high|xhigh|max|ultra|persistent');

        sendSteerWarning = {
            ignored: ['model', 'reasoningEffort'],
            warning: 'Thread is mid-turn (steered); model and reasoningEffort ignored for the active turn',
        };
        const steered = await cli({}, 'send', 't1', '--model', 'p:m', '--effort', 'high', 'nudge');
        expect(steered.stdout).toContain('mid-turn');
        expect(steered.stderr).toContain('⚠️ Thread is mid-turn (steered); model and reasoningEffort ignored for the active turn');
    });
});
