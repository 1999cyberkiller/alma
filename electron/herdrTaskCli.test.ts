import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { createServer, type Server } from 'node:http';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import path from 'node:path';
import { parseHerdrChats } from '../shared/lib/herdr/taskCards';

const run = promisify(execFile);

// `astra-app herdr new|send` prints the card line; the apps find it in the tool
// output. A caller piping through `tail` must not lose the card.
describe('astra-app herdr new prints the card line at both ends', () => {
    let server: Server;
    let base: string;
    beforeAll(async () => {
        server = createServer(async (req, res) => {
            for await (const _ of req) void _;
            res.writeHead(200, { 'Content-Type': 'application/json' });
            res.end(
                JSON.stringify({
                    result: { pane_id: 'w2:p22', agent: 'claude', workspace: 'alma', reused: false, cwd: '/tmp/alma' },
                    line: 'Herdr chat started: w2:p22 [claude] in "alma"',
                    followed: true,
                })
            );
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    });
    afterAll(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
    });

    it('the first and the last line both carry it, identically', async () => {
        const { stdout } = await run(process.execPath, [path.resolve('bin/alma'), 'herdr', 'new', '--cwd', '/tmp/alma', 'fix the bug'], {
            env: { ...process.env, ALMA_API_URL: base, ALMA_THREAD_ID: '' },
        });
        const lines = stdout.trimEnd().split('\n');
        expect(lines[0]).toBe('✅ Herdr chat started: w2:p22 [claude] in "alma"');
        expect(lines.at(-1)).toBe(lines[0]);
        const card = [{ paneId: 'w2:p22', agent: 'claude', workspace: 'alma', reused: false }];
        expect(parseHerdrChats(lines.slice(-2).join('\n'))).toEqual(card); // `| tail -2`
        expect(parseHerdrChats(lines.slice(-1).join('\n'))).toEqual(card); // `| tail -1`
        expect(parseHerdrChats(lines[0])).toEqual(card); // `| head -1`
        expect(parseHerdrChats(stdout)).toEqual(card); // once, not twice
    });
});

// A chat whose agent exited (or never started) must still be listed, marked,
// or a dispatch that failed looks like it never happened.
describe('astra-app herdr chats lists panes with no agent', () => {
    let server: Server;
    let base: string;
    beforeAll(async () => {
        server = createServer(async (req, res) => {
            for await (const _ of req) void _;
            res.writeHead(200, { 'Content-Type': 'application/json' });
            res.end(
                JSON.stringify({
                    workspaces: [
                        {
                            workspace_id: 'w2',
                            label: 'alma',
                            folder: '/tmp/alma',
                            chats: [
                                { pane_id: 'w2:p1', tab_id: 't1', tab: 'Tab 1', agent: 'claude', status: 'idle', title: 'old', cwd: '/tmp/alma' },
                                { pane_id: 'w2:p9', tab_id: 't9', tab: 'Tab 9', agent: null, status: 'unknown', title: '', cwd: '/tmp/alma' },
                            ],
                        },
                    ],
                })
            );
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    });
    afterAll(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
    });

    it('marks the agentless pane instead of hiding it', async () => {
        const { stdout } = await run(process.execPath, [path.resolve('bin/alma'), 'herdr', 'chats', 'w2'], { env: { ...process.env, ALMA_API_URL: base } });
        expect(stdout).toMatch(/w2:p1\s+claude\s+idle/);
        expect(stdout).toMatch(/w2:p9\s+none\s+no agent/);
    });
});

// `astra-app herdr send` refuses a chat mid-turn, and the user still needs the card
// that opens it: `astra-app herdr card` prints it, busy or not, and sends nothing.
describe('astra-app herdr card prints the card line of a busy chat', () => {
    let server: Server;
    let base: string;
    const posts: string[] = [];
    beforeAll(async () => {
        server = createServer(async (req, res) => {
            for await (const _ of req) void _;
            res.writeHead(200, { 'Content-Type': 'application/json' });
            if (req.method === 'POST') {
                posts.push(req.url ?? '');
                const pane = 'w2:p7J';
                return res.end(
                    JSON.stringify({
                        error: { code: 'busy', message: `${pane} is in the middle of a turn, so it can't take a task now. To only show the user where it is, run \`astra-app herdr card --pane ${pane}\` (its card, nothing sent); to hand work over, wait until it is free, pick a free chat or open a new one` },
                    })
                );
            }
            res.end(
                JSON.stringify({
                    workspaces: [
                        {
                            workspace_id: 'w2',
                            label: 'alma',
                            folder: '/tmp/alma',
                            chats: [
                                { pane_id: 'w2:p7J', tab_id: 't7', tab: 'Fix login timeout', agent: 'claude', status: 'working', title: 'Editing auth.ts', cwd: '/tmp/alma' },
                                { pane_id: 'w2:p9', tab_id: 't9', tab: 'Tab 9', agent: null, status: 'unknown', title: '', cwd: '/tmp/alma' },
                            ],
                        },
                    ],
                })
            );
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    });
    afterAll(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
    });
    const env = () => ({ ...process.env, ALMA_API_URL: base, ALMA_THREAD_ID: '' });

    it('prints the card line first and last, and the apps read it as one card', async () => {
        const { stdout } = await run(process.execPath, [path.resolve('bin/alma'), 'herdr', 'card', '--pane', 'w2:p7J'], { env: env() });
        const lines = stdout.trimEnd().split('\n');
        expect(lines[0]).toBe('✅ Herdr chat: w2:p7J [claude] in "alma" — Fix login timeout');
        expect(lines.at(-1)).toBe(lines[0]);
        expect(stdout).toContain('Status: working — Editing auth.ts');
        const card = [{ paneId: 'w2:p7J', agent: 'claude', workspace: 'alma', reused: true, shown: true }];
        expect(parseHerdrChats(stdout)).toEqual(card);
        expect(parseHerdrChats(lines.at(-1)!)).toEqual(card);
        expect(posts).toEqual([]); // nothing was sent to the chat
    });

    it('takes the pane without --pane too, and refuses an unknown or agentless one', async () => {
        const { stdout } = await run(process.execPath, [path.resolve('bin/alma'), 'herdr', 'card', 'w2:p7J'], { env: env() });
        expect(stdout.split('\n')[0]).toBe('✅ Herdr chat: w2:p7J [claude] in "alma" — Fix login timeout');
        await expect(run(process.execPath, [path.resolve('bin/alma'), 'herdr', 'card', '--pane', 'w5:p1'], { env: env() })).rejects.toMatchObject({
            stderr: expect.stringMatching(/no herdr chat w5:p1 on this computer: it was closed.*Tell the user in words that this chat is closed.*\(not_found\)/),
        });
        await expect(run(process.execPath, [path.resolve('bin/alma'), 'herdr', 'card', '--pane', 'w2:p9'], { env: env() })).rejects.toMatchObject({
            stderr: expect.stringContaining('no_agent'),
        });
    });

    it('send to the busy chat points at the card command', async () => {
        const err = await run(process.execPath, [path.resolve('bin/alma'), 'herdr', 'send', '--pane', 'w2:p7J', 'also this'], { env: env() }).catch(e => e);
        expect(err.code).toBe(1);
        expect(err.stderr).toContain('`astra-app herdr card --pane w2:p7J`');
        expect(err.stderr).toContain('(busy)');
    });
});

describe('Plan B CLI flags (--new-workspace, --workspace, --no-group)', () => {
    let server: Server;
    let base: string;
    const seen: { method: string; url: string; body: Record<string, unknown> }[] = [];
    beforeAll(async () => {
        server = createServer(async (req, res) => {
            const chunks: Buffer[] = [];
            for await (const c of req) chunks.push(c as Buffer);
            const raw = Buffer.concat(chunks).toString('utf8');
            const body = raw ? (JSON.parse(raw) as Record<string, unknown>) : {};
            seen.push({ method: req.method ?? '', url: req.url ?? '', body });
            res.writeHead(200, { 'Content-Type': 'application/json' });
            if (req.url === '/api/lead/spawn') {
                return res.end(JSON.stringify({ n: 1, title: body.title, agent: body.agent ?? 'codex', ref: 'herdr:w2:p9' }));
            }
            if (req.url === '/api/lead/handoff') {
                return res.end(JSON.stringify({ target: { title: 'Handoff', agent: 'codex', ref: 'herdr:w2:p10' } }));
            }
            res.end(
                JSON.stringify({
                    result: { pane_id: 'w2:p22', agent: 'claude', workspace: 'alma', reused: false, cwd: body.cwd ?? '/tmp/alma' },
                    line: 'Herdr chat started: w2:p22 [claude] in "alma"',
                    followed: false,
                })
            );
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    });
    afterAll(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
    });

    it('sends new_workspace:true and preserves caller_pane + no_group:true on astra-app herdr new', async () => {
        seen.length = 0;
        await run(process.execPath, [path.resolve('bin/alma'), 'herdr', 'new', '--cwd', '/tmp/brand-new', '--new-workspace', 'start'], {
            env: { ...process.env, ALMA_API_URL: base, ALMA_THREAD_ID: '', HERDR_PANE_ID: '' },
        });
        expect(seen[0]).toMatchObject({
            method: 'POST',
            url: '/api/herdr/task',
            body: { cwd: '/tmp/brand-new', new_workspace: true, text: 'start' },
        });

        seen.length = 0;
        await run(process.execPath, [path.resolve('bin/alma'), 'herdr', 'new', '--cwd', '/tmp/wt', '--no-group', 'work'], {
            env: { ...process.env, ALMA_API_URL: base, ALMA_THREAD_ID: '', HERDR_PANE_ID: 'w2:p1' },
        });
        expect(seen[0]).toMatchObject({
            method: 'POST',
            url: '/api/herdr/task',
            body: { cwd: '/tmp/wt', caller_pane: 'w2:p1', no_group: true, text: 'work' },
        });
        expect(seen[0].body).not.toHaveProperty('new_workspace');
    });

    it('sends workspace and newWorkspace:true on astra-app lead spawn and astra-app lead handoff', async () => {
        seen.length = 0;
        await run(
            process.execPath,
            [path.resolve('bin/alma'), 'lead', 'spawn', '--agent', 'codex', '--workspace', 'alma', '--cwd', '/tmp/wt', '--new-workspace', 'Fix bug', 'Do the fix'],
            {
                env: { ...process.env, ALMA_API_URL: base, ALMA_THREAD_ID: '', HERDR_PANE_ID: 'w2:p1' },
            }
        );
        expect(seen[0]).toMatchObject({
            method: 'POST',
            url: '/api/lead/spawn',
            body: {
                lead: 'herdr:w2:p1',
                agent: 'codex',
                workspace: 'alma',
                cwd: path.resolve('/tmp/wt'),
                newWorkspace: true,
                title: 'Fix bug',
                brief: 'Do the fix',
            },
        });

        seen.length = 0;
        await run(
            process.execPath,
            [path.resolve('bin/alma'), 'lead', 'handoff', '--to', 'codex', '--workspace', 'alma', '--cwd', '/tmp/wt', '--new-workspace', 'Take over'],
            {
                env: { ...process.env, ALMA_API_URL: base, ALMA_THREAD_ID: '', HERDR_PANE_ID: 'w2:p1' },
            }
        );
        expect(seen[0]).toMatchObject({
            method: 'POST',
            url: '/api/lead/handoff',
            body: {
                from: 'herdr:w2:p1',
                to: {
                    agent: 'codex',
                    workspace: 'alma',
                    cwd: path.resolve('/tmp/wt'),
                    newWorkspace: true,
                },
                note: 'Take over',
            },
        });
    });
});
