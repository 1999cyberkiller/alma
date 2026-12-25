import { execFile } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import type { AddressInfo } from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';
import { afterEach, describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

const tempDirs: string[] = [];
function makeTempDir(prefix: string): string {
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), prefix));
    tempDirs.push(dir);
    return dir;
}

afterEach(() => {
    while (tempDirs.length) {
        const dir = tempDirs.pop()!;
        fs.rmSync(dir, { recursive: true, force: true });
    }
});

async function runCli(args: string[], env: Record<string, string>) {
    try {
        const { stdout, stderr } = await execFileAsync(process.execPath, [cliPath, ...args], {
            env: { ...process.env, ...env },
        });
        return { code: 0, stdout, stderr };
    } catch (err) {
        const e = err as { code?: number; stdout?: string; stderr?: string };
        return { code: e.code ?? 1, stdout: e.stdout ?? '', stderr: e.stderr ?? '' };
    }
}

function makeFakeBundle(root: string): string {
    const bundle = path.join(root, 'Astra.app', 'Contents', 'Resources', 'alma-server');
    fs.mkdirSync(path.join(bundle, 'go'), { recursive: true });
    fs.mkdirSync(path.join(bundle, 'runtime'), { recursive: true });
    fs.mkdirSync(path.join(bundle, 'lib'), { recursive: true });
    fs.mkdirSync(path.join(bundle, 'resources'), { recursive: true });
    fs.writeFileSync(path.join(bundle, 'go', 'alma-server'), '#!/bin/sh\n', { mode: 0o755 });
    fs.writeFileSync(path.join(bundle, 'runtime', 'alma-server'), '#!/bin/sh\n', { mode: 0o755 });
    fs.writeFileSync(path.join(bundle, 'lib', 'server.mjs'), '// alma-version: 0.4.2752\n');
    fs.writeFileSync(path.join(bundle, 'VERSION'), 'alma-server 0.4.2752\n');
    fs.writeFileSync(
        path.join(root, 'Astra.app', 'Contents', 'Info.plist'),
        '<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>me.cyberkiller1999.astra.desk</string></dict></plist>'
    );
    return bundle;
}

describe('astra-app daemon CLI', () => {
    it('shows help for `astra-app daemon --help` and rejects unknown subcommands', async () => {
        const help = await runCli(['daemon', '--help'], {});
        expect(help.code).toBe(0);
        expect(help.stdout).toContain('astra-app daemon status');
        expect(help.stdout).toContain('astra-app daemon install');
        expect(help.stdout).toContain('astra-app daemon uninstall');
        expect(help.stdout).toContain('astra-app daemon restart');
        expect(help.stdout).toContain('astra-app daemon logs');

        const bad = await runCli(['daemon', 'frobnicate'], {});
        expect(bad.code).toBe(1);
        expect(bad.stderr).toContain('Usage: astra-app daemon');
    });

    it('renders launchd plist via `install --dry-run` and strips safeStorage keys', async () => {
        const tmp = makeTempDir('alma-daemon-plist-');
        const home = path.join(tmp, 'home');
        const dataDir = path.join(tmp, 'data & logs');
        fs.mkdirSync(home, { recursive: true });
        const bundle = makeFakeBundle(tmp);

        const res = await runCli(
            ['daemon', 'install', '--dry-run', '--bundle', bundle, '--port', '24567', '--data-dir', dataDir],
            {
                HOME: home,
                ALMA_DAEMON_PLATFORM: 'darwin',
                ALMA_SAFE_STORAGE_KEY: 'SUPER_SECRET_NEVER_WRITE',
            }
        );
        expect(res.code).toBe(0);
        expect(res.stdout).toContain('<string>me.cyberkiller1999.astra.desk.server</string>');
        expect(res.stdout).toContain(`<string>${path.join(bundle, 'go', 'alma-server')}</string>`);
        expect(res.stdout).toContain('<string>--daemon</string>');
        expect(res.stdout).toContain('<string>24567</string>');
        expect(res.stdout).toContain('data &amp; logs');
        expect(res.stdout).toContain('<key>ALMA_VERSION</key>\n\t\t<string>0.4.2752</string>');
        expect(res.stdout).toContain('<key>ALMA_KEYCHAIN_SERVICE</key>\n\t\t<string>me.cyberkiller1999.astra.desk</string>');
        expect(res.stdout).not.toContain('SUPER_SECRET_NEVER_WRITE');
        expect(res.stdout).not.toContain('ALMA_SAFE_STORAGE_KEY');
    });

    it('renders systemd unit via `install --dry-run` on linux and escapes %', async () => {
        const tmp = makeTempDir('alma-daemon-systemd-');
        const home = path.join(tmp, 'home');
        const dataDir = path.join(tmp, '100%data');
        fs.mkdirSync(home, { recursive: true });
        const bundle = makeFakeBundle(tmp);

        const res = await runCli(
            ['daemon', 'install', '--dry-run', '--bundle', bundle, '--port', '24568', '--data-dir', dataDir],
            {
                HOME: home,
                XDG_CONFIG_HOME: path.join(home, '.config'),
                ALMA_DAEMON_PLATFORM: 'linux',
                ALMA_SAFE_STORAGE_KEY: 'SUPER_SECRET_NEVER_WRITE',
            }
        );
        expect(res.code).toBe(0);
        expect(res.stdout).toContain('[Service]');
        expect(res.stdout).toContain('"--daemon" "--port" "24568"');
        expect(res.stdout).toContain('100%%data');
        expect(res.stdout).toContain('Environment="ALMA_DAEMON=1"');
        expect(res.stdout).toContain('Environment="ALMA_VERSION=0.4.2752"');
        expect(res.stdout).toContain('Restart=on-failure');
        expect(res.stdout).not.toContain('SUPER_SECRET_NEVER_WRITE');
    });

    it('rejects temporary AppImage mount paths', async () => {
        const res = await runCli(
            ['daemon', 'install', '--dry-run', '--bundle', '/tmp/.mount_AlmaXYZ/usr/bin/alma-server'],
            { ALMA_DAEMON_PLATFORM: 'linux' }
        );
        expect(res.code).toBe(1);
        expect(res.stderr).toMatch(/AppImage/i);
    });

    it('reports `daemon status --json` against an installed config and mock health endpoint', async () => {
        const tmp = makeTempDir('alma-daemon-status-');
        const home = path.join(tmp, 'home');
        const dataDir = path.join(tmp, 'data');
        fs.mkdirSync(home, { recursive: true });
        const bundle = makeFakeBundle(tmp);

        const server = http.createServer((req, res) => {
            if (req.url === '/api/health') {
                res.setHeader('content-type', 'application/json');
                res.end(JSON.stringify({ status: 'ok', daemon: true, version: '0.4.2752', dataDir }));
                return;
            }
            res.statusCode = 404;
            res.end();
        });
        await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
        const port = (server.address() as AddressInfo).port;

        try {
            const dry = await runCli(
                ['daemon', 'install', '--dry-run', '--bundle', bundle, '--port', String(port), '--data-dir', dataDir],
                { HOME: home, ALMA_DAEMON_PLATFORM: 'darwin' }
            );
            expect(dry.code).toBe(0);

            // Not installed yet
            const before = await runCli(['daemon', 'status', '--json'], {
                HOME: home,
                ALMA_DAEMON_PLATFORM: 'darwin',
                ALMA_DAEMON_SKIP_OS_QUERY: '1',
                ALMA_API_URL: `http://127.0.0.1:${port}`,
            });
            expect(before.code).toBe(0);
            const beforeJson = JSON.parse(before.stdout);
            expect(beforeJson.installed).toBe(false);
            expect(beforeJson.health.reachable).toBe(true);
            expect(beforeJson.health.daemon).toBe(true);

            // Write plist into temp HOME LaunchAgents and verify parsed status
            const plistPath = path.join(home, 'Library', 'LaunchAgents', 'me.cyberkiller1999.astra.desk.server.plist');
            fs.mkdirSync(path.dirname(plistPath), { recursive: true });
            fs.writeFileSync(plistPath, dry.stdout);

            const after = await runCli(['daemon', 'status', '--json'], {
                HOME: home,
                ALMA_DAEMON_PLATFORM: 'darwin',
                ALMA_DAEMON_SKIP_OS_QUERY: '1',
            });
            expect(after.code).toBe(0);
            const afterJson = JSON.parse(after.stdout);
            expect(afterJson.installed).toBe(true);
            expect(afterJson.running).toBe(true);
            expect(afterJson.port).toBe(port);
            expect(afterJson.dataDir).toBe(dataDir);
            expect(afterJson.health.version).toBe('0.4.2752');

            // Verify `astra-app daemon logs -n 2` reads the configured daemon.log
            const logFile = path.join(dataDir, 'logs', 'daemon.log');
            fs.mkdirSync(path.dirname(logFile), { recursive: true });
            fs.writeFileSync(logFile, 'line1\nline2\nline3\nline4\n');
            const logs = await runCli(['daemon', 'logs', '-n', '2'], {
                HOME: home,
                ALMA_DAEMON_PLATFORM: 'darwin',
                ALMA_DAEMON_SKIP_OS_QUERY: '1',
            });
            expect(logs.code).toBe(0);
            expect(logs.stdout.trim()).toBe('line3\nline4');
        } finally {
            await new Promise<void>(resolve => server.close(() => resolve()));
        }
    });
});
