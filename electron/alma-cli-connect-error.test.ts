/**
 * `alma` used to answer every failed request with "Cannot connect … Is Alma
 * running?". Codex's sandbox (network access off) gets EPERM on 127.0.0.1,
 * so the agent concluded Alma was down while it was running fine
 * (Discord: jplay0647). The CLI must report what actually happened.
 */
import { execFile } from 'node:child_process';
import { createServer } from 'node:net';
import path from 'node:path';
import { promisify } from 'node:util';
import { describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

/** Make fetch fail the way undici does inside a no-network sandbox. */
const epermFetch = `data:text/javascript,${encodeURIComponent(
    "globalThis.fetch = async () => { const cause = Object.assign(new Error('connect EPERM 127.0.0.1:24001 - Local (0.0.0.0:0)'), { code: 'EPERM' }); throw new TypeError('fetch failed', { cause }); };"
)}`;

async function runCli(args: string[], env: Record<string, string>, nodeArgs: string[] = []) {
    try {
        await execFileAsync(process.execPath, [...nodeArgs, cliPath, ...args], { env: { ...process.env, ...env } });
        throw new Error('expected the CLI to fail');
    } catch (err) {
        const e = err as { code?: number; stderr?: string; stdout?: string };
        return { code: e.code, stderr: e.stderr ?? '', stdout: e.stdout ?? '' };
    }
}

async function closedPort(): Promise<number> {
    const server = createServer();
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
    const address = server.address();
    if (!address || typeof address === 'string') throw new Error('no port');
    await new Promise<void>(resolve => server.close(() => resolve()));
    return address.port;
}

describe('alma CLI connection errors', () => {
    it('a sandbox EPERM is reported as blocked, not as Alma being down', async () => {
        const { code, stderr } = await runCli(['config', 'list'], { ALMA_API_URL: 'http://127.0.0.1:24001' }, ['--import', epermFetch]);
        expect(code).toBe(1);
        expect(stderr).toContain('EPERM');
        expect(stderr).toContain('blocked');
        expect(stderr).toMatch(/sandbox/i);
        expect(stderr).not.toContain('Is Alma running');
    });

    it('a refused connection still says Alma may not be running, with the code', async () => {
        const port = await closedPort();
        const { code, stderr } = await runCli(['config', 'list'], { ALMA_API_URL: `http://127.0.0.1:${port}` });
        expect(code).toBe(1);
        expect(stderr).toContain('ECONNREFUSED');
        expect(stderr).toContain('Is Alma running');
    });

    it('`astra-app status` tells a blocked connection apart too', async () => {
        const { code, stdout } = await runCli(['status'], { ALMA_API_URL: 'http://127.0.0.1:24001' }, ['--import', epermFetch]);
        expect(code).toBe(1);
        expect(stdout).toContain('EPERM');
        expect(stdout).not.toContain('not running');
    });
});
