import http from 'node:http';
import type { AddressInfo } from 'node:net';
import { describe, expect, it } from 'vitest';
import { DEFAULT_PORT, parseArgs, runUpdate } from './cli';

describe('alma-server parseArgs', () => {
    it('serves on the default port with no arguments', () => {
        expect(parseArgs([], {})).toMatchObject({ command: 'serve', port: DEFAULT_PORT, e2e: true, newCode: false });
    });

    it('takes the port and data dir from the environment, flags winning', () => {
        expect(parseArgs([], { ALMA_PORT: '24000', ALMA_DATA_DIR: '/srv/alma' })).toMatchObject({ port: 24000, dataDir: '/srv/alma' });
        expect(parseArgs(['--port', '25000'], { ALMA_PORT: '24000' }).port).toBe(25000);
        expect(parseArgs(['--port=25001'], {}).port).toBe(25001);
    });

    it('parses pair options', () => {
        expect(parseArgs(['pair', '--token', 'abc', '--relay', 'https://relay.example.com/', '--no-e2e', '--new-code'], {})).toMatchObject({
            command: 'pair',
            token: 'abc',
            relay: 'https://relay.example.com',
            e2e: false,
            newCode: true,
        });
    });

    it('reports bad input instead of guessing', () => {
        expect(parseArgs(['--port', 'x'], {}).error).toMatch(/port/);
        expect(parseArgs(['--token'], {}).error).toMatch(/token/);
        expect(parseArgs(['--relay', 'relay.example.com'], {}).error).toMatch(/http/);
        expect(parseArgs(['frobnicate'], {}).error).toMatch(/Unknown command/);
        expect(parseArgs(['pair', 'status'], {}).error).toMatch(/Unknown command/);
        expect(parseArgs(['--verbose'], {}).error).toMatch(/Unknown option/);
    });

    it('parses --daemon flag and ALMA_DAEMON env', () => {
        expect(parseArgs([], {})).toMatchObject({ command: 'serve', daemon: false });
        expect(parseArgs(['--daemon'], {})).toMatchObject({ command: 'serve', daemon: true });
        expect(parseArgs(['serve', '--daemon', '--port', '24123'], {})).toMatchObject({ command: 'serve', daemon: true, port: 24123 });
        expect(parseArgs([], { ALMA_DAEMON: '1' })).toMatchObject({ command: 'serve', daemon: true });
        expect(parseArgs([], { ALMA_DAEMON: 'true' })).toMatchObject({ command: 'serve', daemon: true });
        expect(parseArgs([], { ALMA_DAEMON: '0' })).toMatchObject({ command: 'serve', daemon: false });
    });

    it('stops at --help and --version', () => {
        expect(parseArgs(['pair', '--help', '--bogus'], {}).command).toBe('help');
        expect(parseArgs(['-v'], {}).command).toBe('version');
    });
});

describe('alma-server update', () => {
    it('parses update and --check', () => {
        expect(parseArgs(['update'], {})).toMatchObject({ command: 'update', checkOnly: false });
        expect(parseArgs(['update', '--check'], {})).toMatchObject({ command: 'update', checkOnly: true });
    });

    // A server whose self-updater has `latest` out; install "restarts" it into that version.
    async function fakeServer(opts: { supported?: boolean; current: string; latest: string; downloaded?: boolean }) {
        let version = opts.current;
        let downloaded = opts.downloaded ?? false;
        const calls: string[] = [];
        const server = http.createServer((req, res) => {
            calls.push(`${req.method} ${req.url}`);
            const json = (body: unknown) => {
                res.setHeader('content-type', 'application/json');
                res.end(JSON.stringify(body));
            };
            if (req.url === '/api/update/status') {
                return json(
                    opts.supported === false
                        ? { version, autoUpdateSupported: false, autoUpdateStatus: { status: 'unsupported', detail: 'Auto-update is only available for distribution builds.' } }
                        : { version, autoUpdateSupported: true, autoUpdateStatus: { status: 'idle' } }
                );
            }
            if (req.url === '/api/update/check') {
                if (version === opts.latest) return json({ status: 'update-not-available' });
                return json({ status: downloaded ? 'update-downloaded' : 'update-available', version: opts.latest });
            }
            if (req.url === '/api/update/download') {
                downloaded = true;
                return json({ success: true });
            }
            if (req.url === '/api/update/install') {
                if (!downloaded) return json({ status: 'not-ready' });
                json({ status: 'installing' });
                version = opts.latest;
                return;
            }
            res.statusCode = 404;
            res.end();
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        return { port: (server.address() as AddressInfo).port, calls, close: () => new Promise(resolve => server.close(resolve)) };
    }

    const deps = { sleep: async () => {}, restartTimeoutMs: 5_000 };

    it('downloads, restarts and waits for the new version', async () => {
        const s = await fakeServer({ current: '0.4.1', latest: '0.4.2' });
        const out: string[] = [];
        const code = await runUpdate({ ...parseArgs(['update'], {}), port: s.port }, l => out.push(l ?? ''), deps);
        await s.close();
        expect(code).toBe(0);
        expect(s.calls).toEqual(['GET /api/update/status', 'POST /api/update/check', 'POST /api/update/download', 'POST /api/update/install', 'GET /api/update/status']);
        expect(out.at(-1)).toBe('Updated to Alma 0.4.2.');
    });

    it('installs an already downloaded version without downloading again', async () => {
        const s = await fakeServer({ current: '0.4.1', latest: '0.4.2', downloaded: true });
        const code = await runUpdate({ ...parseArgs(['update'], {}), port: s.port }, () => {}, deps);
        await s.close();
        expect(code).toBe(0);
        expect(s.calls).not.toContain('POST /api/update/download');
    });

    it('--check only reports', async () => {
        const s = await fakeServer({ current: '0.4.1', latest: '0.4.2' });
        const out: string[] = [];
        const code = await runUpdate({ ...parseArgs(['update', '--check'], {}), port: s.port }, l => out.push(l ?? ''), deps);
        await s.close();
        expect(code).toBe(0);
        expect(s.calls).toEqual(['GET /api/update/status', 'POST /api/update/check']);
        expect(out.at(-1)).toMatch(/Alma 0.4.2 is available/);
    });

    it('says when it is already up to date', async () => {
        const s = await fakeServer({ current: '0.4.2', latest: '0.4.2' });
        const out: string[] = [];
        expect(await runUpdate({ ...parseArgs(['update'], {}), port: s.port }, l => out.push(l ?? ''), deps)).toBe(0);
        await s.close();
        expect(out.at(-1)).toBe('Already up to date (Alma 0.4.2).');
    });

    it('points a server that cannot update itself at the manual download', async () => {
        const s = await fakeServer({ supported: false, current: '0.4.1', latest: '0.4.2' });
        const out: string[] = [];
        expect(await runUpdate({ ...parseArgs(['update'], {}), port: s.port }, l => out.push(l ?? ''), deps)).toBe(1);
        await s.close();
        expect(out.join('\n')).toMatch(/Astra has no server downloads/);
        expect(s.calls).toEqual(['GET /api/update/status']);
    });

    it('tells how to start the server when none answers', async () => {
        const out: string[] = [];
        expect(await runUpdate({ ...parseArgs(['update'], {}), port: 1 }, l => out.push(l ?? ''), deps)).toBe(1);
        expect(out.join('\n')).toMatch(/Start it first/);
    });
});
