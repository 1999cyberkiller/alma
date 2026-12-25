import type { AddressInfo } from 'node:net';
import express from 'express';
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';

import { type B95Deps, registerB95GoBridge } from './go-b95-bridge';

/* eslint-disable @typescript-eslint/no-explicit-any -- stubbed bridges */

describe('feishu/weixin routes in go mode (B95)', () => {
    let base = '';
    let server: import('node:http').Server;
    let feishuBot: any;
    let feishu: any;
    let lark: any;
    let wxBot: any;
    let wx: any;
    let wxExists: boolean;
    let deps: { [K in keyof B95Deps]: ReturnType<typeof vi.fn> };

    beforeEach(() => {
        feishuBot = { getProfileArgs: vi.fn(() => ['--profile', 'alma-feishu']), recordGoReply: vi.fn(), addToGroupHistory: vi.fn() };
        feishu = { getBotForGo: vi.fn(() => feishuBot) };
        lark = { getBotForGo: vi.fn(() => null) };
        wxBot = { isUserLoggedIn: vi.fn(() => true), isTokenStale: vi.fn(() => false), adoptGoLogin: vi.fn(async () => {}), forgetLoginForGo: vi.fn(async () => {}) };
        wxExists = true;
        wx = { ensureBotForGo: vi.fn(() => wxBot), getBotForGo: vi.fn(() => wxBot), connectForGo: vi.fn() };
        Object.assign(deps, {
            resourcesPath: vi.fn(() => '/Applications/Astra.app/Contents/Resources'),
            cwd: vi.fn(() => '/'),
            feishuBridge: vi.fn((b: string) => (b === 'lark' ? lark : feishu)),
            restartFeishu: vi.fn(),
            stopFeishu: vi.fn(async () => {}),
            weixinBridge: vi.fn((create: boolean) => (wxExists || create ? wx : null)),
        });
    });

    beforeAll(async () => {
        deps = {} as any;
        const app = express();
        app.use(express.json());
        registerB95GoBridge(app, req => req.headers['x-alma-go-secret'] === 's3cret', new Proxy({} as B95Deps, { get: (_t, k) => (deps as any)[k] }));
        server = await new Promise(resolve => {
            const s = app.listen(0, '127.0.0.1', () => resolve(s));
        });
        base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
    });
    afterAll(() => server.close());

    const post = async (path: string, body: unknown, secret = 's3cret') => {
        const res = await fetch(`${base}/__alma_go/${path}`, {
            method: 'POST',
            headers: { 'content-type': 'application/json', 'x-alma-go-secret': secret },
            body: JSON.stringify(body),
        });
        return { status: res.status, body: res.status === 403 ? null : await res.json() };
    };

    it('refuses a caller without the secret and an unknown op', async () => {
        expect((await post('feishu', { op: 'env' }, 'nope')).status).toBe(403);
        expect((await post('weixin', { op: 'prepare' }, 'nope')).status).toBe(403);
        expect(await post('feishu', { op: 'x' })).toEqual({ status: 400, body: { error: 'unknown op' } });
        expect(await post('weixin', {})).toEqual({ status: 400, body: { error: 'unknown op' } });
    });

    it('answers env and the bridges', async () => {
        expect((await post('feishu', { op: 'env' })).body).toEqual({ resourcesPath: '/Applications/Astra.app/Contents/Resources', cwd: '/' });
        expect((await post('feishu', { op: 'bridges' })).body).toEqual({ feishu: { bot: true, profileArgs: ['--profile', 'alma-feishu'] }, lark: { bot: false } });
        deps.feishuBridge.mockImplementation(() => null);
        expect((await post('feishu', { op: 'bridges' })).body).toEqual({ feishu: null, lark: null });
    });

    it('replays the bookkeeping in order', async () => {
        const records = [
            { kind: 'reply', chatId: 'oc_1', text: 'hi', messageId: 'om_1' },
            { kind: 'history', chatId: 'oc_1', text: '[photo]' },
            { kind: 'reply', chatId: 'oc_1', text: 'x' },
            { kind: 'bogus' },
        ];
        expect((await post('feishu', { op: 'done', brand: 'feishu', records })).body).toEqual({});
        expect(feishuBot.recordGoReply.mock.calls).toEqual([
            ['oc_1', 'hi', 'om_1'],
            ['oc_1', 'x', null],
        ]);
        expect(feishuBot.addToGroupHistory).toHaveBeenCalledWith('oc_1', 'Alma', '[photo]', true);
        // A bookkeeping error does not stop the rest.
        feishuBot.recordGoReply.mockImplementationOnce(() => {
            throw new Error('disk');
        });
        await post('feishu', { op: 'done', records: [records[0], records[1]] });
        expect(feishuBot.addToGroupHistory).toHaveBeenCalledTimes(2);
        // No bot for the brand: nothing.
        expect((await post('feishu', { op: 'done', brand: 'lark', records })).body).toEqual({});
    });

    it('restarts and stops a brand', async () => {
        await post('feishu', { op: 'connected', brand: 'lark' });
        expect(deps.restartFeishu).toHaveBeenCalledWith('lark');
        await post('feishu', { op: 'stop', brand: 'other' });
        expect(deps.stopFeishu).toHaveBeenCalledWith('feishu');
        deps.stopFeishu.mockRejectedValueOnce(new Error('busy'));
        expect(await post('feishu', { op: 'stop' })).toEqual({ status: 500, body: { error: 'Error: busy' } });
    });

    it('runs the weixin ops', async () => {
        expect((await post('weixin', { op: 'prepare' })).body).toEqual({ loggedIn: true });
        wxBot.isTokenStale.mockReturnValue(true);
        expect((await post('weixin', { op: 'prepare' })).body).toEqual({ loggedIn: false });
        expect(deps.weixinBridge).toHaveBeenCalledWith(true);

        expect((await post('weixin', { op: 'start' })).body).toEqual({});
        expect(wx.connectForGo).toHaveBeenCalled();
        expect(wxBot.adoptGoLogin).toHaveBeenCalled();

        expect((await post('weixin', { op: 'logout' })).body).toEqual({ bot: true });
        expect(wxBot.forgetLoginForGo).toHaveBeenCalled();
        wxExists = false;
        expect((await post('weixin', { op: 'logout' })).body).toEqual({ bot: false });
        expect(deps.weixinBridge).toHaveBeenLastCalledWith(false);
    });
});
