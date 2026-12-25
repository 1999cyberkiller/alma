import http from 'node:http';
import type { AddressInfo } from 'node:net';
import { afterEach, describe, expect, it } from 'vitest';
import { createAutoWorktreeInGo, useGoWorktree } from './go-worktree';

async function fakeGo(status: number, answer: unknown) {
    let got: any;
    const server = http.createServer((rq, rs) => {
        let body = '';
        rq.on('data', c => (body += c));
        rq.on('end', () => {
            expect(rq.url).toBe('/__alma_go/turn/worktree');
            expect(rq.headers['x-alma-go-secret']).toBe('sec');
            got = JSON.parse(body);
            rs.writeHead(status, { 'Content-Type': 'application/json' });
            rs.end(JSON.stringify(answer));
        });
    });
    await new Promise<void>(r => server.listen(0, '127.0.0.1', r));
    useGoWorktree(`http://127.0.0.1:${(server.address() as AddressInfo).port}`, 'sec');
    return { body: () => got, close: () => new Promise<void>(r => server.close(() => r())) };
}

afterEach(() => useGoWorktree('', ''));

describe('go-worktree (turn begin S3)', () => {
    it('is off without a server', async () => {
        expect(await createAutoWorktreeInGo('t', 'w', 'x')).toBeUndefined();
    });

    it("returns Go's workspace path, a string or null", async () => {
        for (const workspacePath of ['/home/u/astra-app/worktrees/p/brave-otter', null]) {
            const go = await fakeGo(200, { workspacePath });
            try {
                expect(await createAutoWorktreeInGo('t1', 'w1', 'add a toggle')).toEqual({ workspacePath });
                expect(go.body()).toEqual({ threadId: 't1', workspaceId: 'w1', userText: 'add a toggle' });
            } finally {
                await go.close();
            }
        }
    });

    it('hands a fallback, a bad answer or a failed call back to the caller', async () => {
        for (const [status, answer] of [
            [200, { fallback: 'toolmodel' }],
            [200, {}],
            [200, { workspacePath: 7 }],
            [500, { workspacePath: '/x' }],
        ] as const) {
            const go = await fakeGo(status, answer);
            try {
                expect(await createAutoWorktreeInGo('t', 'w', '')).toBeUndefined();
            } finally {
                await go.close();
            }
        }
    });
});
