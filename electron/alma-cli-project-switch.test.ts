/**
 * `astra-app project switch <id> [title]` in a desktop conversation created an
 * empty thread in the project, then failed to switch (no Telegram/Discord
 * channel) and left the conversation itself outside the project (Discord:
 * Lifesign). There it moves the conversation instead, renamed to the title.
 */
import { execFile } from 'node:child_process';
import { createServer, type IncomingMessage, type ServerResponse } from 'node:http';
import path from 'node:path';
import { promisify } from 'node:util';
import { describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

type Call = { method: string; url: string; body: unknown };

async function mockServer(hasMapping: boolean) {
    const calls: Call[] = [];
    const server = createServer((req: IncomingMessage, res: ServerResponse) => {
        let raw = '';
        req.on('data', c => (raw += c));
        req.on('end', () => {
            const body = raw ? JSON.parse(raw) : undefined;
            calls.push({ method: req.method!, url: req.url!, body });
            const json = (status: number, v: unknown) => {
                res.writeHead(status, { 'Content-Type': 'application/json' });
                res.end(JSON.stringify(v));
            };
            if (req.method === 'POST' && req.url === '/api/threads') return json(200, { id: 'new1', title: body.title });
            if (req.method === 'POST' && req.url === '/api/threads/new1/switch') {
                return hasMapping
                    ? json(200, { success: true, switched: 1, targetThread: { id: 'new1' } })
                    : json(404, { error: 'No channel mapping found for source thread' });
            }
            if (req.method === 'DELETE' && req.url === '/api/threads/new1') return json(200, { success: true });
            if (req.method === 'PUT' && req.url === '/api/threads/cur1') return json(200, { id: 'cur1', ...body });
            json(500, { error: 'unexpected' });
        });
    });
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
    const addr = server.address();
    if (!addr || typeof addr === 'string') throw new Error('no port');
    return { calls, url: `http://127.0.0.1:${addr.port}`, close: () => new Promise<void>(r => server.close(() => r())) };
}

describe('astra-app project switch', () => {
    it('in a desktop conversation moves it into the project, renamed, and leaves no empty thread', async () => {
        const srv = await mockServer(false);
        try {
            const { stdout } = await execFileAsync(process.execPath, [cliPath, 'project', 'switch', 'p1', 'Subcast', 'Mobile'], {
                env: { ...process.env, ALMA_API_URL: srv.url, ALMA_THREAD_ID: 'cur1' },
            });
            expect(stdout).toContain('Moved this conversation');
            const tail = srv.calls.slice(2).map(c => `${c.method} ${c.url}`);
            expect(tail).toEqual(['DELETE /api/threads/new1', 'PUT /api/threads/cur1']);
            expect(srv.calls[3].body).toEqual({ workspaceId: 'p1', title: 'Subcast Mobile' });
        } finally {
            await srv.close();
        }
    });

    it('without a title keeps the conversation name', async () => {
        const srv = await mockServer(false);
        try {
            await execFileAsync(process.execPath, [cliPath, 'project', 'switch', 'p1'], {
                env: { ...process.env, ALMA_API_URL: srv.url, ALMA_THREAD_ID: 'cur1' },
            });
            expect(srv.calls.at(-1)?.body).toEqual({ workspaceId: 'p1' });
        } finally {
            await srv.close();
        }
    });

    it('in a Telegram/Discord chat still switches the channel to a new thread', async () => {
        const srv = await mockServer(true);
        try {
            const { stdout } = await execFileAsync(process.execPath, [cliPath, 'project', 'switch', 'p1', 'T'], {
                env: { ...process.env, ALMA_API_URL: srv.url, ALMA_THREAD_ID: 'cur1' },
            });
            expect(stdout).toContain('Created and switched');
            expect(srv.calls.map(c => c.method)).toEqual(['POST', 'POST']);
        } finally {
            await srv.close();
        }
    });
});
