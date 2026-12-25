import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { createServer, type Server } from 'node:http';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import path from 'node:path';

const run = promisify(execFile);
const almaBin = path.resolve('bin/alma');

// yetone: a bot should be able to search the chat history by keyword, best
// match or newest first, in a time range. `astra-app messages search` is
// GET /api/search/messages; `astra-app bot memory <slug> search` adds the bot's
// own chat hits; `astra-app thread search --sort time` orders threads by activity.
describe('astra-app messages search', () => {
    let server: Server;
    let base = '';
    const seen: URLSearchParams[] = [];

    beforeAll(async () => {
        server = createServer((req, res) => {
            const url = new URL(req.url || '/', 'http://x');
            const json = (data: unknown) => {
                res.writeHead(200, { 'Content-Type': 'application/json' });
                res.end(JSON.stringify(data));
            };
            if (url.pathname === '/api/search/messages') {
                seen.push(url.searchParams);
                const q = url.searchParams.get('q');
                if (q === 'zebra') return json({ query: q, sort: 'relevance', matched: 'none', results: [] });
                return json({
                    query: q,
                    sort: url.searchParams.get('sort') || 'relevance',
                    matched: q === 'milk rotates' ? 'any' : 'all',
                    since: url.searchParams.get('since') ? '2026-12-13T08:30:00.000Z' : undefined,
                    results: [
                        {
                            threadId: 'th_relay',
                            threadTitle: 'Relay deploy',
                            threadUpdatedAt: '2026-12-10T10:00:00.000Z',
                            messageId: 'u_a',
                            role: 'user',
                            author: 'user',
                            timestamp: '2026-12-01T10:00:00.000Z',
                            snippet: 'we agreed the deploy key rotates every month',
                            score: 1.2,
                        },
                        {
                            threadId: 'room1',
                            threadTitle: 'Launch room',
                            threadUpdatedAt: '2026-12-11T10:00:00.000Z',
                            messageId: 'u_b',
                            role: 'assistant',
                            author: 'Finn (@fin)',
                            timestamp: '2026-12-11T10:00:00.000Z',
                            snippet: '…deploy key owner is Ann',
                            score: 0.4,
                        },
                    ],
                });
            }
            if (url.pathname === '/api/bots/fin/memory/search') {
                return json({
                    results: [
                        { source: 'file', path: '/m/MEMORY.md', line: 3, text: 'deploy key: Ann' },
                        { source: 'chat', text: 'Ann owns the deploy key', threadId: 'dm_fin', threadTitle: 'Finn', messageId: 'u_c', author: 'user', timestamp: '2026-12-02T10:00:00.000Z' },
                    ],
                });
            }
            if (url.pathname === '/api/search/threads') {
                return json([
                    { id: 'old', title: 'Old busy', matchCount: 9, updatedAt: '2026-01-01T00:00:00.000Z', hits: [] },
                    { id: 'new', title: 'New', matchCount: 1, updatedAt: '2026-12-01T00:00:00.000Z', hits: [] },
                ]);
            }
            res.writeHead(404);
            res.end('{}');
        });
        await new Promise<void>(r => server.listen(0, '127.0.0.1', () => r()));
        const addr = server.address();
        base = `http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`;
    });
    afterAll(() => server.close());

    const alma = async (...args: string[]) =>
        (await run('node', [almaBin, ...args], { env: { ...process.env, ALMA_API_URL: base, ALMA_THREAD_ID: '', ALMA_BOT_ID: '' } })).stdout;

    it('passes the query, sort, range and scope to the server', async () => {
        await alma('messages', 'search', 'deploy', 'key', '--sort', 'time', '--since', '7d', '--until', '2026-12-20', '--bot', 'fin', '--thread', 't1', '--project', 'w1', '--role', 'user', '--limit', '5');
        const p = seen.at(-1)!;
        expect(Object.fromEntries(p)).toEqual({
            q: 'deploy key',
            sort: 'time',
            since: '7d',
            until: '2026-12-20',
            botId: 'fin',
            threadId: 't1',
            workspaceId: 'w1',
            role: 'user',
            limit: '5',
        });
    });

    it('prints each hit with its author, time and thread, and how to read around it', async () => {
        const out = await alma('messages', 'search', 'deploy key');
        expect(out).toContain('2 message(s) matching "deploy key" — best match first.');
        expect(out).toMatch(/\[2026-12-01 \d\d:\d\d\] user in "Relay deploy"  thread th_relay  message u_a\n  we agreed the deploy key rotates every month/);
        expect(out).toContain('Finn (@fin) in "Launch room"  thread room1');
        expect(out).toContain('astra-app thread messages <threadId> 20 --full');
        expect(await alma('messages', 'search', 'deploy key', '--sort', 'time', '--since', '7d')).toMatch(/newest first, since 2026-12-1\d/);
        expect(await alma('messages', 'search', 'milk rotates')).toContain('No message has every word');
        expect(await alma('messages', 'search', 'zebra')).toContain('No messages match "zebra".');
    });

    it('prints JSON as the server sent it', async () => {
        const res = JSON.parse(await alma('messages', 'search', 'deploy', '--json'));
        expect(res.results[1]).toMatchObject({ author: 'Finn (@fin)', threadId: 'room1', score: 0.4 });
    });

    it('needs words', async () => {
        await expect(alma('messages', 'search', '--sort', 'time')).rejects.toMatchObject({ stderr: expect.stringContaining('Usage: astra-app messages search') });
        await expect(alma('messages', 'search', 'x', '--sort')).rejects.toMatchObject({ stderr: expect.stringContaining('--sort needs a value') });
    });

    it('shows the bot’s own chat hits in its memory search', async () => {
        const out = await alma('bot', 'memory', 'fin', 'search', 'deploy key');
        expect(out).toContain('/m/MEMORY.md:3  deploy key: Ann');
        expect(out).toMatch(/\[chat 2026-12-02 \d\d:\d\d user in "Finn" thread dm_fin\]  Ann owns the deploy key/);
        expect(out).toContain('astra-app messages search "deploy key" --bot fin --sort time --since 30d');
    });

    it('orders thread search by activity with --sort time', async () => {
        const byMatch = await alma('thread', 'search', 'busy');
        expect(byMatch.indexOf('old  Old busy')).toBeLessThan(byMatch.indexOf('new  New'));
        const byTime = await alma('thread', 'search', 'busy', '--sort', 'time');
        expect(byTime.indexOf('new  New')).toBeLessThan(byTime.indexOf('old  Old busy'));
    });
});
