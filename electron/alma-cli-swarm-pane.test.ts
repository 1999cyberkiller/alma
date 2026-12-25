/**
 * `astra-app swarm` read only the old herdr's HERDR_PANE_ID, so in a Herdr.app
 * chat (herdr-core sets HC_TERMINAL_ID) every command stopped at "runs
 * inside a herdr chat" (Discord: T_KMO). A herdr-core terminal t7 is pane
 * hc:t7 in Alma's herdr snapshot.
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

/** A server that answers `swarm status` and records the pane it was asked for. */
async function fakeAlma(): Promise<{ url: string; panes: string[] }> {
    const panes: string[] = [];
    server = createServer((req, res) => {
        const u = new URL(req.url ?? '/', 'http://x');
        panes.push(u.searchParams.get('pane') ?? '');
        res.setHeader('Content-Type', 'application/json');
        res.end(JSON.stringify({ text: 'ok' }));
    });
    await new Promise<void>(resolve => server!.listen(0, '127.0.0.1', resolve));
    const a = server.address();
    if (!a || typeof a === 'string') throw new Error('no port');
    return { url: `http://127.0.0.1:${a.port}`, panes };
}

async function run(env: Record<string, string | undefined>) {
    const base = { ...process.env };
    delete base.HERDR_PANE_ID;
    delete base.HC_TERMINAL_ID;
    try {
        const { stdout, stderr } = await execFileAsync(process.execPath, [cliPath, 'swarm', 'status'], { env: { ...base, ...env } as NodeJS.ProcessEnv });
        return { code: 0, stdout, stderr };
    } catch (err) {
        const e = err as { code?: number; stderr?: string; stdout?: string };
        return { code: e.code ?? 1, stdout: e.stdout ?? '', stderr: e.stderr ?? '' };
    }
}

describe('astra-app swarm in a herdr chat', () => {
    it('takes a Herdr.app terminal (HC_TERMINAL_ID) as pane hc:<id>', async () => {
        const alma = await fakeAlma();
        const r = await run({ ALMA_API_URL: alma.url, HC_TERMINAL_ID: 't7' });
        expect(r.stderr).not.toContain('runs inside a herdr chat');
        expect(r.code).toBe(0);
        expect(alma.panes).toEqual(['hc:t7']);
    });

    it('keeps the old herdr pane first', async () => {
        const alma = await fakeAlma();
        const r = await run({ ALMA_API_URL: alma.url, HERDR_PANE_ID: 'w1:p3', HC_TERMINAL_ID: 't7' });
        expect(r.code).toBe(0);
        expect(alma.panes).toEqual(['w1:p3']);
    });

    it('still refuses outside any herdr chat', async () => {
        const alma = await fakeAlma();
        const r = await run({ ALMA_API_URL: alma.url });
        expect(r.code).toBe(1);
        expect(r.stderr).toContain('HC_TERMINAL_ID');
        expect(alma.panes).toEqual([]);
    });
});
