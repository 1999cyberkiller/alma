import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { createServer, type Server } from 'node:http';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import path from 'node:path';

const run = promisify(execFile);

describe('astra-app thread notify', () => {
    let server: Server;
    let base: string;
    let busyReplies = 0;
    const requests: { url: string; body: unknown }[] = [];
    beforeAll(async () => {
        server = createServer(async (req, res) => {
            const chunks: Buffer[] = [];
            for await (const chunk of req) chunks.push(Buffer.from(chunk));
            requests.push({ url: req.url!, body: JSON.parse(Buffer.concat(chunks).toString()) });
            const busy = busyReplies > 0;
            if (busy) busyReplies--;
            res.writeHead(busy ? 409 : 200, { 'Content-Type': 'application/json' });
            res.end(JSON.stringify(busy ? { error: 'Thread is generating' } : { ok: true, messageId: 'm1' }));
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    });
    afterAll(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
    });
    const cli = (...args: string[]) =>
        run(process.execPath, [path.resolve('bin/alma'), 'thread', 'notify', ...args], { env: { ...process.env, ALMA_API_URL: base } });

    it('posts the text to the thread', async () => {
        requests.length = 0;
        const { stdout } = await cli('t1', 'SSH', '隧道断线，正在重连');
        expect(requests).toEqual([{ url: '/api/threads/t1/notify', body: { text: 'SSH 隧道断线，正在重连' } }]);
        expect(stdout).toContain('m1');
    });

    it('sends noContext with --no-context', async () => {
        requests.length = 0;
        await cli('t1', '--no-context', 'heartbeat', 'ok');
        expect(requests).toEqual([{ url: '/api/threads/t1/notify', body: { text: 'heartbeat ok', noContext: true } }]);
    });

    it('waits while the thread is generating, then posts', async () => {
        requests.length = 0;
        busyReplies = 1;
        await cli('t1', '--text', 'tunnel back up');
        expect(requests).toHaveLength(2);
        expect(requests[1].body).toEqual({ text: 'tunnel back up' });
    }, 15_000);
});
