import { beforeEach, describe, expect, it, vi } from 'vitest';

const resolveProxy = vi.fn<(url: string) => Promise<string>>();
let appReady = true;
vi.mock('./headless/electron-shim', () => ({ app: { getPath: () => '/tmp', isReady: () => appReady }, session: { defaultSession: { resolveProxy: (url: string) => resolveProxy(url) } } }));
vi.mock('./database-sqlite', () => ({ databaseService: { getSettings: () => null } }));

const { resolveSystemProxyFor, useGoSystemProxy } = await import('./network');

describe('resolveSystemProxyFor (go-bridge turns B10)', () => {
    beforeEach(() => {
        appReady = true;
        resolveProxy.mockReset();
    });

    it('asks Chromium for the origin, parses the PAC answer and caches it per host', async () => {
        resolveProxy.mockResolvedValue('PROXY 127.0.0.1:7890; DIRECT');
        expect(await resolveSystemProxyFor('https://api.b10-cache.example/v1/chat?x=1')).toBe('http://127.0.0.1:7890');
        expect(await resolveSystemProxyFor('https://api.b10-cache.example/other')).toBe('http://127.0.0.1:7890');
        expect(resolveProxy.mock.calls).toEqual([['https://api.b10-cache.example']]);
    });

    it('goes direct for DIRECT, loopback, private LAN and unparseable targets', async () => {
        resolveProxy.mockResolvedValue('DIRECT');
        expect(await resolveSystemProxyFor('https://api.b10-direct.example/')).toBeNull();
        expect(await resolveSystemProxyFor('http://127.0.0.1:1234/v1')).toBeNull();
        expect(await resolveSystemProxyFor('http://192.168.1.233:5566/v1')).toBeNull();
        expect(await resolveSystemProxyFor('http://10.0.0.5:8080/v1')).toBeNull();
        expect(await resolveSystemProxyFor('http://ollama.local:11434/v1')).toBeNull();
        expect(await resolveSystemProxyFor('not a url')).toBeNull();
        expect(resolveProxy).toHaveBeenCalledTimes(1);
    });

    it('falls back to environment proxy when headless (app.isReady() === false) while honoring NO_PROXY', async () => {
        appReady = false;
        const prevHttps = process.env.HTTPS_PROXY;
        const prevNoProxy = process.env.NO_PROXY;
        process.env.HTTPS_PROXY = 'http://127.0.0.1:7890';
        process.env.NO_PROXY = 'direct.corp.example';
        try {
            expect(await resolveSystemProxyFor('https://api.headless-env.example/v1')).toBe('http://127.0.0.1:7890');
            expect(await resolveSystemProxyFor('https://direct.corp.example/v1')).toBeNull();
            expect(await resolveSystemProxyFor('http://192.168.1.233:5566/v1')).toBeNull();
            expect(resolveProxy).not.toHaveBeenCalled();
        } finally {
            if (prevHttps === undefined) delete process.env.HTTPS_PROXY;
            else process.env.HTTPS_PROXY = prevHttps;
            if (prevNoProxy === undefined) delete process.env.NO_PROXY;
            else process.env.NO_PROXY = prevNoProxy;
        }
    });

    it('maps SOCKS answers and treats a lookup failure as direct', async () => {
        resolveProxy.mockResolvedValueOnce('SOCKS5 10.0.0.1:1080');
        expect(await resolveSystemProxyFor('https://api.b10-socks.example/')).toBe('socks5://10.0.0.1:1080');
        resolveProxy.mockRejectedValueOnce(new Error('boom'));
        expect(await resolveSystemProxyFor('https://api.b10-fail.example/')).toBeNull();
    });

    it('asks the Go server instead when it answers for the OS settings (G359)', async () => {
        const go = vi.fn(async (target: string) => (target.includes('g359-direct') ? null : 'http://127.0.0.1:7890'));
        useGoSystemProxy(go);
        try {
            expect(await resolveSystemProxyFor('https://api.g359.example/v1')).toBe('http://127.0.0.1:7890');
            expect(await resolveSystemProxyFor('https://api.g359-direct.example/')).toBeNull();
            expect(await resolveSystemProxyFor('http://localhost:24001/x')).toBeNull();
            expect(go.mock.calls).toEqual([['https://api.g359.example'], ['https://api.g359-direct.example']]);
            go.mockRejectedValueOnce(new Error('go down'));
            expect(await resolveSystemProxyFor('https://api.g359-fail.example/')).toBeNull();
            expect(resolveProxy).not.toHaveBeenCalled();
        } finally {
            useGoSystemProxy(null);
        }
    });
});
