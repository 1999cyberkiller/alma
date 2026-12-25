import { afterAll, beforeAll, describe, expect, it, vi } from 'vitest';
import { createServer, type Server } from 'node:http';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import * as fs from 'node:fs';
import * as os from 'node:os';
import * as path from 'node:path';
import { fileURLToPath } from 'node:url';
import type { Application } from 'express';

vi.mock('../services/turnAttachments', () => ({
    appendAttachmentPaths: (task: string) => task,
}));

import { PersonalAgent, type PersonalHost } from './personalAgent';
import { registerPersonalRoutes } from './routes';
import { parseNewChatReasoningEffort, resolveNewThreadReasoningEffort, resolvePersonalThreadReasoningEffort } from './reasoningEffort';

const run = promisify(execFile);
const almaBin = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../bin/alma');

async function listenLocal(srv: Server): Promise<string> {
    const { promise, resolve } = Promise.withResolvers<void>();
    srv.listen(0, '127.0.0.1', resolve);
    await promise;
    const addr = srv.address();
    return `http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`;
}

async function closeServer(srv: Server): Promise<void> {
    const { promise, resolve } = Promise.withResolvers<void>();
    srv.close(() => resolve());
    await promise;
}

describe('reasoningEffort inheritance (POST /api/threads, Personal Agent, CLI)', () => {
    it('parses chat.newChatReasoningEffort from serialized settings', () => {
        expect(parseNewChatReasoningEffort(JSON.stringify({ chat: { newChatReasoningEffort: ' low ' } }))).toBe('low');
        expect(parseNewChatReasoningEffort(JSON.stringify({ chat: { newChatReasoningEffort: 'xhigh' } }))).toBe('xhigh');
        expect(parseNewChatReasoningEffort(JSON.stringify({ chat: { newChatReasoningEffort: 'bogus' } }))).toBeUndefined();
        expect(parseNewChatReasoningEffort(JSON.stringify({ chat: {} }))).toBeUndefined();
        expect(parseNewChatReasoningEffort('not json')).toBeUndefined();
        expect(parseNewChatReasoningEffort(null)).toBeUndefined();
    });

    it('resolves POST /api/threads effort: request -> project -> chat.newChatReasoningEffort -> undefined (medium)', () => {
        // Omitted request effort inherits global chat.newChatReasoningEffort.
        expect(resolveNewThreadReasoningEffort({ globalNewChatEffort: 'low' })).toBe('low');
        // Omitted request effort inherits project defaultReasoningEffort over global setting.
        expect(resolveNewThreadReasoningEffort({ projectEffort: 'xhigh', globalNewChatEffort: 'low' })).toBe('xhigh');
        // Explicit request effort overrides project defaultReasoningEffort and global setting (Discord: youngw).
        expect(resolveNewThreadReasoningEffort({ projectEffort: 'xhigh', requestEffort: 'high', globalNewChatEffort: 'low' })).toBe('high');
        // Invalid request effort falls back to project default, then global setting.
        expect(resolveNewThreadReasoningEffort({ projectEffort: 'xhigh', requestEffort: 'bogus', globalNewChatEffort: 'low' })).toBe('xhigh');
        expect(resolveNewThreadReasoningEffort({ requestEffort: 'bogus', globalNewChatEffort: 'low' })).toBe('low');
        // Nothing valid returns undefined (DB column default 'medium').
        expect(resolveNewThreadReasoningEffort({ requestEffort: 'bogus', globalNewChatEffort: 'invalid' })).toBeUndefined();
    });

    it('resolves Personal Agent thread effort: explicit -> project -> chat.newChatReasoningEffort -> parent -> undefined (medium)', () => {
        // Explicit dispatch effort wins over project, global, and parent.
        expect(
            resolvePersonalThreadReasoningEffort({
                explicitEffort: 'max',
                projectEffort: 'xhigh',
                globalNewChatEffort: 'low',
                parentThreadEffort: 'high',
            })
        ).toBe('max');
        // Project default wins over global and parent.
        expect(
            resolvePersonalThreadReasoningEffort({
                projectEffort: 'xhigh',
                globalNewChatEffort: 'low',
                parentThreadEffort: 'high',
            })
        ).toBe('xhigh');
        // Global chat.newChatReasoningEffort wins over parent.
        expect(
            resolvePersonalThreadReasoningEffort({
                globalNewChatEffort: 'low',
                parentThreadEffort: 'high',
            })
        ).toBe('low');
        // Parent/main thread effort wins when global setting is unset.
        expect(resolvePersonalThreadReasoningEffort({ parentThreadEffort: 'high' })).toBe('high');
        // Falls back to undefined (DB default 'medium').
        expect(resolvePersonalThreadReasoningEffort({})).toBeUndefined();
    });

    it('forwards dispatch & send reasoningEffort through PersonalAgent and HTTP routes', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-personal-effort-'));
        const createdMeta: Array<Record<string, unknown>> = [];
        const startedTurns: Array<{ threadId: string; reasoningEffort?: string }> = [];
        let generating = false;
        const host: PersonalHost = {
            threadExists: id => id === 'main' || id.startsWith('bg'),
            threadMetadata: () => ({}),
            threadModel: () => 'p:m',
            defaultModel: () => 'p:m',
            isGenerating: () => generating,
            postNotice: () => 'n1',
            updateNoticeMeta: () => {},
            createThread: (_title, _model, meta) => {
                createdMeta.push(meta);
                return `bg${createdMeta.length}`;
            },
            startTurn: async (threadId, _model, _text, _source, _metadata, reasoningEffort) => {
                startedTurns.push({ threadId, reasoningEffort });
            },
            messageText: () => '',
            pushPhone: () => {},
            costOf: () => 0,
            smallText: async () => null,
            recentThreads: () => [],
            broadcast: () => {},
        };
        const agent = new PersonalAgent(dir);
        agent.attach(host);
        type Handler = (
            req: { body?: Record<string, unknown> },
            res: { status: (code: number) => { json: (v: unknown) => void }; json: (v: unknown) => void }
        ) => Promise<void> | void;
        const postHandlers = new Map<string, Handler>();
        const fakeApp = {
            get: () => {},
            put: () => {},
            post: (route: string, fn: Handler) => postHandlers.set(route, fn),
        } as unknown as Application;
        registerPersonalRoutes(fakeApp, () => agent);
        const dispatchHandler = postHandlers.get('/api/personal/dispatch');
        const sendHandler = postHandlers.get('/api/personal/send');
        expect(dispatchHandler).toBeTypeOf('function');
        expect(sendHandler).toBeTypeOf('function');

        const invoke = async (handler: Handler, body: Record<string, unknown>) => {
            let statusCode = 200;
            let payload: unknown;
            const res = {
                status(code: number) {
                    statusCode = code;
                    return res;
                },
                json(v: unknown) {
                    payload = v;
                },
            };
            await handler({ body }, res);
            return { statusCode, payload };
        };

        try {
            const r1 = await invoke(dispatchHandler!, { title: 'T1', task: 'Do research', reasoningEffort: 'high' });
            expect(r1.statusCode).toBe(200);
            expect(createdMeta[0]?.reasoningEffort).toBe('high');
            expect(startedTurns[0]).toEqual({ threadId: 'bg1', reasoningEffort: 'high' });

            const r2 = await invoke(dispatchHandler!, { title: 'T2', task: 'Do more', effort: 'low' });
            expect(r2.statusCode).toBe(200);
            expect(createdMeta[1]?.reasoningEffort).toBe('low');
            expect(startedTurns[1]).toEqual({ threadId: 'bg2', reasoningEffort: 'low' });

            const r3 = await invoke(dispatchHandler!, { title: 'T3', task: 'Default effort' });
            expect(r3.statusCode).toBe(200);
            expect('reasoningEffort' in (createdMeta[2] ?? {})).toBe(false);
            expect(startedTurns[2]).toEqual({ threadId: 'bg3', reasoningEffort: undefined });

            const rBadDispatch = await invoke(dispatchHandler!, { title: 'Bad', task: 'Oops', effort: 'bogus' });
            expect(rBadDispatch.statusCode).toBe(400);

            const runId = (r1.payload as { id: string }).id;
            // Idle follow-up forwards reasoningEffort to startTurn.
            generating = false;
            const s1 = await invoke(sendHandler!, { runId, text: 'Go deeper', effort: 'xhigh' });
            expect(s1.statusCode).toBe(200);
            expect(s1.payload).toMatchObject({ steered: false });
            expect(startedTurns.at(-1)).toEqual({ threadId: 'bg1', reasoningEffort: 'xhigh' });

            // Steered send with explicit effort warns and ignores effort for active turn.
            generating = true;
            const s2 = await invoke(sendHandler!, { runId, text: 'Mid-turn tweak', reasoningEffort: 'max' });
            expect(s2.statusCode).toBe(200);
            expect(s2.payload).toMatchObject({ steered: true, ignored: ['reasoningEffort'] });
            expect((s2.payload as { warning?: string }).warning).toContain('steered');
            expect(startedTurns.at(-1)).toEqual({ threadId: 'bg1', reasoningEffort: undefined });

            // Invalid effort on send returns 400.
            const sBad = await invoke(sendHandler!, { runId, text: 'Bad', effort: 'bogus' });
            expect(sBad.statusCode).toBe(400);
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    describe('bin/alma CLI', () => {
        let server: Server;
        let base = '';
        const calls: Array<{ method: string; url: string; body: Record<string, unknown> | undefined }> = [];

        beforeAll(async () => {
            server = createServer(async (req, res) => {
                const chunks: Buffer[] = [];
                for await (const c of req) chunks.push(c as Buffer);
                const raw = Buffer.concat(chunks).toString('utf8');
                const body = raw ? (JSON.parse(raw) as Record<string, unknown>) : undefined;
                const url = req.url || '/';
                calls.push({ method: req.method || 'GET', url, body });
                res.writeHead(req.method === 'POST' && url === '/api/threads' ? 201 : 200, { 'Content-Type': 'application/json' });
                if (req.method === 'POST' && url === '/api/threads') {
                    res.end(JSON.stringify({ id: 'th_1', title: body?.title ?? 'New Thread', reasoningEffort: body?.reasoningEffort ?? 'low' }));
                    return;
                }
                if (req.method === 'POST' && url === '/api/personal/dispatch') {
                    res.end(JSON.stringify({ id: 'run_1', title: body?.title ?? 'Work', threadId: 'th_2' }));
                    return;
                }
                if (req.method === 'POST' && url === '/api/personal/send') {
                    const steered = body?.text === 'steer-me';
                    res.end(
                        JSON.stringify({
                            run: { id: body?.runId ?? 'run_1', title: 'Work', threadId: 'th_2' },
                            steered,
                            ...(steered && body?.reasoningEffort
                                ? {
                                      ignored: ['reasoningEffort'],
                                      warning: 'Run is mid-turn (steered); reasoningEffort ignored for the active turn',
                                  }
                                : {}),
                        })
                    );
                    return;
                }
                if (req.method === 'POST' && url === '/api/lead/send') {
                    const steered = body?.text === 'steer-me';
                    res.end(
                        JSON.stringify({
                            ok: true,
                            ...(steered ? { steered: true } : {}),
                            ...(steered && body?.effort
                                ? {
                                      ignored: ['reasoningEffort'],
                                      warning: 'Thread is mid-turn (steered); reasoningEffort ignored for the active turn',
                                  }
                                : {}),
                        })
                    );
                    return;
                }
                if (req.method === 'POST' && url === '/api/lead/handoff') {
                    const to = (body?.to ?? {}) as Record<string, unknown>;
                    res.end(JSON.stringify({ target: { agent: to.agent ?? 'alma', title: 'Plan', ref: 'alma:th_9' }, child: null }));
                    return;
                }
                res.end(JSON.stringify({}));
            });
            base = await listenLocal(server);
        });

        afterAll(async () => {
            await closeServer(server);
        });

        it('omits reasoningEffort by default on `alma thread create` and passes --effort / --reasoning-effort', async () => {
            const env = { ...process.env, ALMA_API_URL: base, ALMA_THREAD_ID: '' };
            calls.length = 0;

            await run(process.execPath, [almaBin, 'thread', 'create', 'test'], { env });
            expect(calls.at(-1)).toMatchObject({ method: 'POST', url: '/api/threads', body: { title: 'test' } });
            expect('reasoningEffort' in (calls.at(-1)?.body ?? {})).toBe(false);

            await run(process.execPath, [almaBin, 'thread', 'create', 'test high', '--effort', 'high'], { env });
            expect(calls.at(-1)).toMatchObject({ method: 'POST', url: '/api/threads', body: { title: 'test high', reasoningEffort: 'high' } });

            await run(process.execPath, [almaBin, 'thread', 'create', 'test low', '--reasoning-effort', 'low'], { env });
            expect(calls.at(-1)).toMatchObject({ method: 'POST', url: '/api/threads', body: { title: 'test low', reasoningEffort: 'low' } });
        });

        it('forwards --effort on `alma personal dispatch`, `alma personal send`, `astra-app lead send`, and `astra-app lead handoff`', async () => {
            const env = { ...process.env, ALMA_API_URL: base, ALMA_THREAD_ID: 'th_lead' };
            calls.length = 0;

            await run(process.execPath, [almaBin, 'personal', 'dispatch', '--title', 'Job', '--effort', 'xhigh', 'Do work'], { env });
            expect(calls.at(-1)).toMatchObject({
                method: 'POST',
                url: '/api/personal/dispatch',
                body: { title: 'Job', task: 'Do work', reasoningEffort: 'xhigh' },
            });

            await run(process.execPath, [almaBin, 'personal', 'send', 'run_1', '--effort', 'high', 'Follow up'], { env });
            expect(calls.at(-1)).toMatchObject({
                method: 'POST',
                url: '/api/personal/send',
                body: { runId: 'run_1', text: 'Follow up', reasoningEffort: 'high' },
            });

            const pSteer = await run(process.execPath, [almaBin, 'personal', 'send', 'run_1', '--reasoning-effort', 'max', 'steer-me'], { env });
            expect(pSteer.stderr).toContain('Run is mid-turn (steered); reasoningEffort ignored for the active turn');

            await run(process.execPath, [almaBin, 'lead', 'send', '#1', '--effort', 'xhigh', 'Check again'], { env });
            expect(calls.at(-1)).toMatchObject({
                method: 'POST',
                url: '/api/lead/send',
                body: { lead: 'alma:th_lead', child: '#1', text: 'Check again', effort: 'xhigh' },
            });

            const lSteer = await run(process.execPath, [almaBin, 'lead', 'send', '#1', '--effort', 'high', 'steer-me'], { env });
            expect(lSteer.stderr).toContain('Thread is mid-turn (steered); reasoningEffort ignored for the active turn');

            await run(process.execPath, [almaBin, 'lead', 'handoff', '--to', 'claude', '--model', 'opus', '--effort', 'high', 'Continue'], { env });
            expect(calls.at(-1)).toMatchObject({
                method: 'POST',
                url: '/api/lead/handoff',
                body: {
                    from: 'alma:th_lead',
                    to: { agent: 'claude', model: 'opus', effort: 'high' },
                    note: 'Continue',
                },
            });
        });
    });
});
