/**
 * `alma` run by an ACP agent (codex-acp): the thread comes from the agent's
 * spawn env, the turn's message id from ALMA_TURN_FILE (acp-thread-env.ts);
 * a command that needs a thread and has none says so (Discord: jplay0647).
 */
import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest';
import { createServer, type Server } from 'node:http';
import { execFile } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';

const run = promisify(execFile);
const bin = path.resolve('bin/alma');

let server: Server;
let base: string;
let requests: Array<{ url: string; body: Record<string, unknown> }> = [];
let reply: Record<string, unknown> = {};
let dir: string;

beforeAll(async () => {
    dir = mkdtempSync(path.join(os.tmpdir(), 'alma-acp-cli-'));
    server = createServer(async (req, res) => {
        let raw = '';
        for await (const chunk of req) raw += chunk;
        requests.push({ url: req.url ?? '', body: raw ? JSON.parse(raw) : {} });
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify(reply));
    });
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
    base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
});

afterAll(async () => {
    await new Promise<void>(resolve => server.close(() => resolve()));
    rmSync(dir, { recursive: true, force: true });
});

afterEach(() => {
    requests = [];
    reply = {};
});

const env = (extra: Record<string, string>) => ({ ...process.env, ALMA_API_URL: base, ALMA_THREAD_ID: '', ALMA_MESSAGE_ID: '', ALMA_TURN_FILE: '', ...extra });

const taskReply = (extra: Record<string, unknown> = {}) => ({
    result: { pane_id: 'w2:p22', agent: 'codex', workspace: 'alma', reused: false, cwd: '/tmp/alma' },
    line: 'Herdr chat started: w2:p22 [codex] in "alma"',
    followed: false,
    ...extra,
});

describe('ALMA_TURN_FILE', () => {
    it("fills the turn's message id (and the thread, if the env lacks it)", async () => {
        const file = path.join(dir, 'turn.json');
        writeFileSync(file, JSON.stringify({ threadId: 'main-thread', messageId: 'msg-7' }));
        reply = taskReply({ followed: true });
        await run(process.execPath, [bin, 'herdr', 'new', '--cwd', '/tmp/alma', 'fix it'], { env: env({ ALMA_TURN_FILE: file }) });
        expect(requests[0].body).toMatchObject({ thread_id: 'main-thread', message_id: 'msg-7' });
    });

    it('a turn file for another thread does not lend its message id', async () => {
        const file = path.join(dir, 'other.json');
        writeFileSync(file, JSON.stringify({ threadId: 'other', messageId: 'msg-x' }));
        reply = taskReply({ followed: true });
        await run(process.execPath, [bin, 'herdr', 'new', '--cwd', '/tmp/alma', 'fix it'], {
            env: env({ ALMA_TURN_FILE: file, ALMA_THREAD_ID: 'main-thread' }),
        });
        expect(requests[0].body.thread_id).toBe('main-thread');
        expect(requests[0].body.message_id).toBeUndefined();
    });

    it('a missing turn file leaves the env as it is', async () => {
        reply = taskReply({ followed: true });
        await run(process.execPath, [bin, 'herdr', 'new', '--cwd', '/tmp/alma', 'fix it'], {
            env: env({ ALMA_TURN_FILE: path.join(dir, 'gone.json'), ALMA_THREAD_ID: 'main-thread' }),
        });
        expect(requests[0].body.thread_id).toBe('main-thread');
    });
});

describe('astra-app herdr new says when it is not following', () => {
    it('prints why, and the card line stays first and last', async () => {
        reply = taskReply({ notFollowed: { code: 'missing_thread', message: 'missing ALMA_THREAD_ID: not run from an Alma conversation' } });
        const { stdout } = await run(process.execPath, [bin, 'herdr', 'new', '--cwd', '/tmp/alma', 'fix it'], { env: env({}) });
        const lines = stdout.trimEnd().split('\n');
        expect(stdout).toContain('Not following it: missing ALMA_THREAD_ID: not run from an Alma conversation (missing_thread)');
        expect(lines[0]).toBe('✅ Herdr chat started: w2:p22 [codex] in "alma"');
        expect(lines.at(-1)).toBe(lines[0]);
    });

    it('says nothing extra when followed', async () => {
        reply = taskReply({ followed: true });
        const { stdout } = await run(process.execPath, [bin, 'herdr', 'new', '--cwd', '/tmp/alma', 'fix it'], { env: env({ ALMA_THREAD_ID: 'main' }) });
        expect(stdout).not.toContain('Not following');
    });
});

describe('commands that need a thread fail clearly without one', () => {
    it('astra-app herdr follow: missing ALMA_THREAD_ID, and nothing is sent', async () => {
        const err = await run(process.execPath, [bin, 'herdr', 'follow', '--pane', 'w2:p22', 'building the app'], { env: env({}) }).catch(e => e);
        expect(err.code).toBe(1);
        expect(err.stderr).toContain('missing ALMA_THREAD_ID');
        expect(requests).toHaveLength(0);
    });

    it('astra-app herdr follow --stop needs no thread', async () => {
        reply = { ok: true, followed: false };
        const { stdout } = await run(process.execPath, [bin, 'herdr', 'follow', '--pane', 'w2:p22', '--stop'], { env: env({}) });
        expect(stdout).toContain('No longer following w2:p22');
    });

    it('alma personal progress: missing ALMA_THREAD_ID', async () => {
        const err = await run(process.execPath, [bin, 'personal', 'progress', 'halfway'], { env: env({}) }).catch(e => e);
        expect(err.code).toBe(1);
        expect(err.stderr).toContain('missing ALMA_THREAD_ID');
        expect(requests).toHaveLength(0);
    });
});

describe('alma personal send / stop', () => {
    it('send posts to the run with the turn it came from, and says whether it steered', async () => {
        reply = { run: { id: 'r1', title: 'Flights', threadId: 't9' }, steered: false };
        const { stdout } = await run(process.execPath, [bin, 'personal', 'send', 'r1', 'only', 'nonstop'], {
            env: env({ ALMA_THREAD_ID: 'main', ALMA_MESSAGE_ID: 'm7' }),
        });
        expect(requests[0]).toEqual({ url: '/api/personal/send', body: { runId: 'r1', text: 'only nonstop', sourceThreadId: 'main', sourceMessageId: 'm7' } });
        expect(stdout).toContain('picks the job up again on thread t9');
        reply = { run: { id: 'r1', title: 'Flights', threadId: 't9' }, steered: true };
        const steered = await run(process.execPath, [bin, 'personal', 'send', 'r1', 'x'], { env: env({}) });
        expect(steered.stdout).toContain('takes this in now');
    });

    it('send without a message sends nothing', async () => {
        const err = await run(process.execPath, [bin, 'personal', 'send', 'r1'], { env: env({}) }).catch(e => e);
        expect(err.code).toBe(1);
        expect(requests).toHaveLength(0);
    });

    it('stop names what it stopped; --all stops every running run', async () => {
        reply = { stopped: [{ id: 'r1', title: 'Flights' }] };
        const { stdout } = await run(process.execPath, [bin, 'personal', 'stop', 'r1'], { env: env({}) });
        expect(requests[0]).toEqual({ url: '/api/personal/stop', body: { runId: 'r1' } });
        expect(stdout).toContain('Stopped 1 run');
        expect(stdout).toContain('r1  Flights');
        reply = { stopped: [] };
        const all = await run(process.execPath, [bin, 'personal', 'stop', '--all'], { env: env({}) });
        expect(requests[1].body).toEqual({ all: true });
        expect(all.stdout).toContain('Nothing was running.');
    });
});
