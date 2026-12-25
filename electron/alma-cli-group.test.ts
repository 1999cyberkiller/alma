import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { createServer, type Server } from 'node:http';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import path from 'node:path';

const run = promisify(execFile);
const almaBin = path.resolve('bin/alma');

describe('astra-app thread group & herdr group CLI', () => {
    let server: Server;
    let base = '';
    const calls: Array<{ method: string; url: string; body: unknown }> = [];
    const threads: Record<string, { id: string; title: string; workspaceId?: string; reasoningEffort?: string; metadata: Record<string, unknown> }> = {
        t_cap: {
            id: 't_cap',
            title: 'Captain',
            workspaceId: 'ws1',
            reasoningEffort: 'high',
            metadata: { threadGroup: { id: 'grp_mu', name: 'Mu 编辑与文档组件' } },
        },
        t_plain: {
            id: 't_plain',
            title: 'Plain',
            workspaceId: 'ws1',
            metadata: {},
        },
    };
    let herdrGroups: Record<string, { id: string; name: string }> = {
        'w1:t1': { id: 'grp_mu', name: 'Mu 编辑与文档组件' },
    };

    beforeAll(async () => {
        server = createServer(async (req, res) => {
            const chunks: Buffer[] = [];
            for await (const c of req) chunks.push(c as Buffer);
            const raw = Buffer.concat(chunks).toString('utf8');
            const body = raw ? JSON.parse(raw) : undefined;
            const url = req.url || '/';
            calls.push({ method: req.method || 'GET', url, body });

            const json = (status: number, data: unknown) => {
                res.writeHead(status, { 'Content-Type': 'application/json' });
                res.end(JSON.stringify(data));
            };

            if (req.method === 'GET' && url === '/api/threads') {
                return json(200, Object.values(threads));
            }
            if (req.method === 'GET' && url.startsWith('/api/threads/')) {
                const id = url.slice('/api/threads/'.length).split('?')[0];
                const t = threads[id];
                return t ? json(200, t) : json(404, { error: 'not found' });
            }
            if (req.method === 'POST' && url === '/api/threads') {
                const b = (body ?? {}) as { title: string; workspaceId?: string; threadGroup?: { id: string; name: string } };
                const id = `t_new_${Object.keys(threads).length + 1}`;
                const created = {
                    id,
                    title: b.title,
                    workspaceId: b.workspaceId,
                    metadata: b.threadGroup ? { threadGroup: b.threadGroup } : {},
                };
                threads[id] = created;
                return json(201, created);
            }
            if (req.method === 'POST' && /^\/api\/threads\/[^/]+\/send$/.test(url)) {
                return json(200, { ok: true, model: 'mock:1' });
            }
            if (req.method === 'PUT' && url.startsWith('/api/threads/')) {
                const id = url.slice('/api/threads/'.length).split('?')[0];
                const t = threads[id];
                if (!t) return json(404, { error: 'not found' });
                const b = (body ?? {}) as { metadata?: Record<string, unknown> };
                if (b.metadata) {
                    for (const [k, v] of Object.entries(b.metadata)) {
                        if (v === null) delete t.metadata[k];
                        else t.metadata[k] = v;
                    }
                }
                return json(200, t);
            }
            if (req.method === 'GET' && url === '/api/herdr/groups') {
                return json(200, { groups: herdrGroups });
            }
            if (req.method === 'PUT' && url === '/api/herdr/groups') {
                const b = (body ?? {}) as {
                    pane?: string;
                    tabs?: string[];
                    group?: { id: string; name: string } | null;
                    rename?: { id: string; name: string };
                    dissolve?: string;
                };
                if (b.rename) {
                    for (const [k, v] of Object.entries(herdrGroups)) {
                        if (v.id === b.rename.id) herdrGroups[k] = { id: v.id, name: b.rename.name };
                    }
                } else if (b.dissolve) {
                    for (const [k, v] of Object.entries(herdrGroups)) {
                        if (v.id === b.dissolve) delete herdrGroups[k];
                    }
                } else if (b.tabs) {
                    for (const tab of b.tabs) {
                        if (b.group) herdrGroups[tab] = b.group;
                        else delete herdrGroups[tab];
                    }
                } else if (b.pane) {
                    const tab = b.pane.replace(':p', ':t');
                    if (b.group) herdrGroups[tab] = b.group;
                    else delete herdrGroups[tab];
                }
                return json(200, { groups: herdrGroups });
            }
            if (req.method === 'POST' && url === '/api/herdr/task') {
                return json(200, {
                    result: { pane_id: 'w1:p9', agent: 'codex', workspace: 'alma', reused: false, cwd: '/tmp/alma' },
                    line: 'Herdr chat started: w1:p9 [codex] in "alma"',
                    followed: false,
                });
            }
            json(404, { error: 'unhandled ' + req.method + ' ' + url });
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    });

    afterAll(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
    });

    const cli = (args: string[], extraEnv: Record<string, string> = {}) =>
        run(process.execPath, [almaBin, ...args], {
            env: { ...process.env, ALMA_API_URL: base, ALMA_THREAD_ID: '', HERDR_PANE_ID: '', HC_TERMINAL_ID: '', ...extraEnv },
        });

    it('lists, sets, renames, ungroups, and dissolves Alma thread groups', async () => {
        const listRes = await cli(['thread', 'group', 'list', '--json']);
        const parsed = JSON.parse(listRes.stdout);
        expect(parsed.groups).toEqual([{ id: 'grp_mu', name: 'Mu 编辑与文档组件', threads: [{ id: 't_cap', title: 'Captain' }] }]);

        // Assigning by existing group name reuses grp_mu.
        await cli(['thread', 'group', 'set', 'Mu 编辑与文档组件', 't_plain']);
        expect(threads.t_plain.metadata.threadGroup).toEqual({ id: 'grp_mu', name: 'Mu 编辑与文档组件' });

        // Rename updates every member.
        await cli(['thread', 'group', 'rename', 'grp_mu', 'Mu Docs']);
        expect(threads.t_cap.metadata.threadGroup).toEqual({ id: 'grp_mu', name: 'Mu Docs' });
        expect(threads.t_plain.metadata.threadGroup).toEqual({ id: 'grp_mu', name: 'Mu Docs' });

        // Ungroup removes one member.
        await cli(['thread', 'group', 'ungroup', 't_plain']);
        expect(threads.t_plain.metadata.threadGroup).toBeUndefined();
        expect(threads.t_cap.metadata.threadGroup).toEqual({ id: 'grp_mu', name: 'Mu Docs' });
    });

    it('inherits caller group on astra-app thread spawn unless --no-group is passed', async () => {
        const inherited = await cli(['thread', 'spawn', 'Worker A', 'Do work'], { ALMA_THREAD_ID: 't_cap' });
        const idA = inherited.stdout.trim();
        expect(threads[idA].metadata.threadGroup).toEqual({ id: 'grp_mu', name: 'Mu Docs' });

        const optedOut = await cli(['thread', 'spawn', '--no-group', 'Worker B', 'Standalone'], { ALMA_THREAD_ID: 't_cap' });
        const idB = optedOut.stdout.trim();
        expect(threads[idB].metadata.threadGroup).toBeUndefined();
    });

    it('manages herdr groups and sends caller_pane + --group on astra-app herdr new', async () => {
        await cli(['herdr', 'group', 'set', 'Mu 编辑与文档组件', '--pane', 'w1:p2']);
        expect(herdrGroups['w1:t2']).toEqual({ id: 'grp_mu', name: 'Mu 编辑与文档组件' });

        await cli(['herdr', 'group', 'rename', 'grp_mu', 'Mu Suite']);
        expect(herdrGroups['w1:t1']).toEqual({ id: 'grp_mu', name: 'Mu Suite' });
        expect(herdrGroups['w1:t2']).toEqual({ id: 'grp_mu', name: 'Mu Suite' });

        calls.length = 0;
        await cli(['herdr', 'new', '--cwd', '/tmp/alma', '--group', 'Mu Suite', 'Fix diff'], { HERDR_PANE_ID: 'w1:p1' });
        const taskCall = calls.find(c => c.url === '/api/herdr/task');
        expect(taskCall?.body).toMatchObject({
            group: { id: 'grp_mu', name: 'Mu Suite' },
            caller_pane: 'w1:p1',
        });

        await cli(['herdr', 'group', 'dissolve', 'grp_mu']);
        expect(herdrGroups).toEqual({});
    });
});
