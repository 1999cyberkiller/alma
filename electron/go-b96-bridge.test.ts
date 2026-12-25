import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import type { AddressInfo } from 'node:net';
import path from 'node:path';
import express from 'express';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import { registerB96GoBridge } from './go-b96-bridge';
import { windowsFirewallAllowScript, windowsFirewallCheckScript, windowsFirewallUacScript } from './lan-direct-server';

describe('android boot map and LAN firewall ops (B96)', () => {
    let base = '';
    let server: import('node:http').Server;
    let lan: { instance: number; port: number | null; stored: unknown[] } | null = null;
    const pending = new Map<string, Promise<unknown>>();
    const settled: Array<[string, string | null]> = [];

    beforeAll(async () => {
        const app = express();
        app.use(express.json());
        registerB96GoBridge(app, req => req.headers['x-alma-go-secret'] === 's3cret', {
            execPath: 'C:\\Alma\\Duruo.exe',
            lanDirect: () =>
                lan && {
                    firewallTarget: () => (lan!.port === null ? null : { port: lan!.port, instance: lan!.instance }),
                    storeFirewall: (instance, found) => {
                        if (instance !== lan!.instance) return false;
                        lan!.stored.push(found);
                        return true;
                    },
                },
            claim: name => {
                const p = pending.get(name);
                if (p) return { pending: p as never };
                return {
                    settle: error => {
                        settled.push([name, error]);
                        return error === 'gone' ? 'The emulator exited' : error;
                    },
                };
            },
        });
        server = await new Promise(resolve => {
            const s = app.listen(0, '127.0.0.1', () => resolve(s));
        });
        base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
    });
    afterAll(() => server.close());

    const post = async (p: string, body: unknown, secret = 's3cret') => {
        const r = await fetch(`${base}/__alma_go/${p}`, {
            method: 'POST',
            headers: { 'content-type': 'application/json', 'x-alma-go-secret': secret },
            body: JSON.stringify(body),
        });
        return r.status === 200 ? r.json() : r.status;
    };

    it('refuses a caller without the secret and an unknown op', async () => {
        expect(await post('android-boot', { op: 'join', name: 'x' }, 'nope')).toBe(403);
        expect(await post('android-boot', { op: 'boot' })).toBe(400);
        expect(await post('lan-firewall', { op: 'toString' })).toBe(400);
    });

    it('holds an AVD for Go and settles it once', async () => {
        const j = (await post('android-boot', { op: 'join', name: 'Pixel' })) as { joined: boolean; token: string };
        expect(j.joined).toBe(false);
        expect(typeof j.token).toBe('string');
        expect(await post('android-boot', { op: 'release', name: 'Pixel', token: j.token, error: null })).toEqual({ error: null });
        expect(await post('android-boot', { op: 'release', name: 'Pixel', token: j.token, error: null })).toEqual({ stale: true });
        const k = (await post('android-boot', { op: 'join', name: 'Tab' })) as { token: string };
        expect(await post('android-boot', { op: 'release', name: 'Tab', token: k.token, error: 'gone' })).toEqual({ error: 'The emulator exited' });
        expect(settled).toEqual([
            ['Pixel', null],
            ['Tab', 'gone'],
        ]);
    });

    it('joins a boot the live view started', async () => {
        pending.set('Live', Promise.resolve({}));
        expect(await post('android-boot', { op: 'join', name: 'Live' })).toEqual({ joined: true });
        const failed = Promise.reject(new Error('Timed out waiting for Android to boot'));
        failed.catch(() => undefined);
        pending.set('Bad', failed);
        expect(await post('android-boot', { op: 'join', name: 'Bad' })).toEqual({ joined: true, error: 'Timed out waiting for Android to boot' });
    });

    it('answers LAN direct and stores a recheck for the same server', async () => {
        expect(await post('lan-firewall', { op: 'state' })).toEqual({ running: false });
        lan = { instance: 3, port: null, stored: [] };
        expect(await post('lan-firewall', { op: 'state' })).toEqual({ running: false });
        lan.port = 23017;
        expect(await post('lan-firewall', { op: 'state' })).toEqual({ running: true, port: 23017, instance: 3, execPath: 'C:\\Alma\\Duruo.exe' });
        expect(await post('lan-firewall', { op: 'set', instance: 3, found: 'windows' })).toEqual({ stored: true });
        expect(await post('lan-firewall', { op: 'set', instance: 3, found: null })).toEqual({ stored: true });
        expect(await post('lan-firewall', { op: 'set', instance: 2, found: 'windows' })).toEqual({ stored: false });
        expect(await post('lan-firewall', { op: 'set', instance: '3', found: 'windows' })).toEqual({ stored: false });
        expect(lan.stored).toEqual(['windows', null]);
        lan = null;
        expect(await post('lan-firewall', { op: 'set', instance: 3, found: 'windows' })).toEqual({ stored: false });
    });
});

// The Go port's scripts (server-go/internal/mobilerelay/lanfirewall.go)
// must be these bytes: this golden is recorded here and read by its tests.
describe('Windows Firewall scripts golden (B96)', () => {
    const golden = path.join(__dirname, '..', 'server-go', 'internal', 'mobilerelay', 'testdata', 'lan_firewall_scripts.golden');
    const cases: Array<[string, number]> = [
        ['C:\\Program Files\\Alma\\Duruo.exe', 23017],
        ["C:\\Users\\O'Brien\\Alma's ''x''\\Duruo.exe", 1],
        ['C:\\用户\\Alma 😀\\Duruo.exe', 65535],
        ['', 0],
    ];
    const lines = cases.map(([exe, port]) =>
        JSON.stringify({
            exe,
            port,
            check: windowsFirewallCheckScript(exe, port),
            allow: windowsFirewallAllowScript(exe, port),
            uac: windowsFirewallUacScript(exe, port),
        })
    );

    it('matches', () => {
        const want = lines.join('\n') + '\n';
        if (process.env.CT_UPDATE_GOLDEN === '1' || !existsSync(golden)) {
            mkdirSync(path.dirname(golden), { recursive: true });
            writeFileSync(golden, want);
            console.log('B96-GOLDEN-BEGIN\n' + want + 'B96-GOLDEN-END');
        }
        expect(readFileSync(golden, 'utf8')).toBe(want);
    });
});
