import { mkdtempSync, writeFileSync } from 'node:fs';
import type { AddressInfo } from 'node:net';
import { tmpdir } from 'node:os';
import path from 'node:path';
import express from 'express';
import { afterAll, beforeAll, beforeEach, describe, expect, it } from 'vitest';
import { registerChatSendGoBridge, type GoChatSendBot, type GoChatSendTelegram, type GoChatSendWeixin } from './go-chat-send-bridge';

describe('POST /__alma_go/chat-send', () => {
    let base = '';
    let server: import('node:http').Server;
    const calls: unknown[][] = [];
    let telegram: GoChatSendTelegram | null = null;
    let discord: GoChatSendBot | null = null;
    let feishu: GoChatSendBot | null = null;
    let lark: GoChatSendBot | null = null;
    let weixin: GoChatSendWeixin | null = null;
    let opusFails = false;
    const dir = mkdtempSync(path.join(tmpdir(), 'ct-chat-send-'));
    const audio = path.join(dir, 'a.mp3');
    writeFileSync(audio, 'MP3');

    const bot = (name: string): GoChatSendBot => ({
        sendPhoto: async (...a) => (calls.push([name, 'sendPhoto', ...a]), `${name}-p`),
        sendFile: async (...a) => (calls.push([name, 'sendFile', ...a]), `${name}-f`),
        sendMessage: async (...a) => (calls.push([name, 'sendMessage', ...a]), a[1] === 'refused' ? null : `${name}-t`),
    });
    const tg: GoChatSendTelegram = {
        sendGroupPhoto: async (...a) => (calls.push(['tg', 'photo', ...a]), 1),
        sendGroupDocument: async (...a) => (calls.push(['tg', 'document', ...a]), 2),
        sendGroupVideo: async (...a) => (calls.push(['tg', 'video', ...a]), null),
        sendGroupVoice: async (chatId, buf) => (calls.push(['tg', 'voice', chatId, buf.toString()]), 4),
        sendGroupMessage: async (...a) => (calls.push(['tg', 'text', ...a]), 5),
    };

    beforeAll(async () => {
        const app = express();
        app.use(express.json());
        registerChatSendGoBridge(app, req => req.headers['x-alma-go-secret'] === 's3cret', {
            telegram: () => telegram,
            discord: () => discord,
            feishu: () => feishu,
            lark: () => lark,
            weixin: () => weixin,
            convertToOpus: async input => {
                if (opusFails) throw new Error('ffmpeg missing');
                return Buffer.from(`OPUS(${input.toString()})`);
            },
        });
        server = await new Promise(resolve => {
            const s = app.listen(0, '127.0.0.1', () => resolve(s));
        });
        base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
    });
    afterAll(() => server.close());
    beforeEach(() => {
        calls.length = 0;
        telegram = discord = feishu = lark = weixin = null;
        opusFails = false;
    });

    const post = async (body: unknown, secret = 's3cret') => {
        const res = await fetch(`${base}/__alma_go/chat-send`, {
            method: 'POST',
            headers: { 'content-type': 'application/json', 'x-alma-go-secret': secret },
            body: JSON.stringify(body),
        });
        return { status: res.status, body: res.status === 200 ? await res.json() : null };
    };

    it('refuses a caller without the secret', async () => {
        telegram = tg;
        expect((await post({ platform: 'telegram', kind: 'photo', chatId: 1, filePath: '/a' }, 'nope')).status).toBe(403);
        expect(calls).toEqual([]);
    });

    it('answers inactive for a platform whose bot is not running', async () => {
        discord = bot('dc');
        for (const platform of ['telegram', 'feishu', 'lark', 'weixin']) {
            expect((await post({ platform, kind: 'photo', chatId: 'x', filePath: '/a' })).body).toEqual({ inactive: true });
        }
        expect(calls).toEqual([]);
    });

    it('sends through the platform bot the routes use', async () => {
        discord = bot('dc');
        feishu = bot('fs');
        lark = bot('lk');
        expect((await post({ platform: 'discord', kind: 'photo', chatId: 'c', filePath: '/p', caption: 'hi' })).body).toEqual({ sent: true, messageId: 'dc-p' });
        expect((await post({ platform: 'feishu', kind: 'document', chatId: 'c', filePath: '/d', caption: 'x' })).body).toEqual({ sent: true, messageId: 'fs-f' });
        expect((await post({ platform: 'lark', kind: 'voice', chatId: 'c', filePath: '/v', caption: 'x' })).body).toEqual({ sent: true, messageId: 'lk-f' });
        expect(calls).toEqual([
            ['dc', 'sendPhoto', 'c', '/p', 'hi'],
            ['fs', 'sendFile', 'c', '/d', 'x'],
            ['lk', 'sendFile', 'c', '/v', undefined],
        ]);
    });

    it('sends Telegram media, voice from the file, audio through Opus', async () => {
        telegram = tg;
        expect((await post({ platform: 'telegram', kind: 'video', chatId: -100, filePath: '/v' })).body).toEqual({ sent: true, messageId: null });
        expect((await post({ platform: 'telegram', kind: 'voice', chatId: 5, filePath: audio })).body).toEqual({ sent: true, messageId: 4 });
        expect((await post({ platform: 'telegram', kind: 'audio', chatId: 5, filePath: audio })).body).toEqual({ sent: true, messageId: 4 });
        opusFails = true;
        expect((await post({ platform: 'telegram', kind: 'audio', chatId: 5, filePath: audio })).body).toEqual({ sent: true, messageId: 4 });
        expect(calls).toEqual([
            ['tg', 'video', -100, '/v', undefined],
            ['tg', 'voice', 5, 'MP3'],
            ['tg', 'voice', 5, 'OPUS(MP3)'],
            ['tg', 'voice', 5, 'MP3'],
        ]);
    });

    it('sends WeChat media to the user id, voice from the file', async () => {
        weixin = {
            sendMediaMessage: async (...a) => void calls.push(['wx', 'media', ...a]),
            sendVoiceMessage: async (userId, buf) => void calls.push(['wx', 'voice', userId, buf.toString()]),
            sendTextMessage: async () => {},
        };
        expect((await post({ platform: 'weixin', kind: 'photo', chatId: 'u1@im.wechat', filePath: '/p.png', caption: 'hi' })).body).toEqual({ sent: true });
        expect((await post({ platform: 'weixin', kind: 'document', chatId: 'u1@im.wechat', filePath: '/d.pdf' })).body).toEqual({ sent: true });
        expect((await post({ platform: 'weixin', kind: 'voice', chatId: 'u1@im.wechat', filePath: audio })).body).toEqual({ sent: true });
        expect(calls).toEqual([
            ['wx', 'media', 'u1@im.wechat', '/p.png', 'hi'],
            ['wx', 'media', 'u1@im.wechat', '/d.pdf', undefined],
            ['wx', 'voice', 'u1@im.wechat', 'MP3'],
        ]);
    });

    it('sends text as is on every platform (astra-app send text)', async () => {
        telegram = tg;
        discord = bot('dc');
        feishu = bot('fs');
        weixin = {
            sendMediaMessage: async () => {},
            sendVoiceMessage: async () => {},
            sendTextMessage: async (...a) => void calls.push(['wx', 'text', ...a]),
        };
        expect((await post({ platform: 'weixin', kind: 'text', chatId: 'u1@im.wechat', text: 'a\nb' })).body).toEqual({ sent: true });
        expect((await post({ platform: 'telegram', kind: 'text', chatId: -100, text: 'hi' })).body).toEqual({ sent: true, messageId: 5 });
        expect((await post({ platform: 'discord', kind: 'text', chatId: 'c', text: 'hi' })).body).toEqual({ sent: true, messageId: 'dc-t' });
        expect((await post({ platform: 'feishu', kind: 'text', chatId: 'oc', text: 'refused' })).body.failed).toBe(true);
        expect(calls).toEqual([
            ['wx', 'text', 'u1@im.wechat', 'a\nb'],
            ['tg', 'text', -100, 'hi'],
            ['dc', 'sendMessage', 'c', 'hi'],
            ['fs', 'sendMessage', 'oc', 'refused'],
        ]);
    });

    it("reports a send's throw as the routes' 500 message", async () => {
        telegram = tg;
        const r = await post({ platform: 'telegram', kind: 'voice', chatId: 5, filePath: path.join(dir, 'missing.ogg') });
        expect(r.body.failed).toBe(true);
        expect(r.body.message).toMatch(/ENOENT/);
    });
});
