import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { networkFetch, homeDirRef, fallbackHome } = vi.hoisted(() => ({
    networkFetch: vi.fn(),
    homeDirRef: { current: '' },
    fallbackHome: { dir: '' },
}));
vi.mock('os', async importOriginal => {
    const actual = await importOriginal<typeof os>();
    const fsActual = await import('fs');
    const pathActual = await import('path');
    fallbackHome.dir = fsActual.mkdtempSync(pathActual.join(actual.tmpdir(), 'alma-tg-state-'));
    const homedir = () => homeDirRef.current || fallbackHome.dir;
    return {
        ...actual,
        default: { ...actual, homedir },
        homedir,
    };
});
vi.mock('../network', () => ({ networkFetch }));
vi.mock('../headless/electron-shim', () => ({ BrowserWindow: class {}, ipcMain: {} }));
vi.mock('../database-sqlite', () => ({
    databaseService: {
        getSettings: () => null,
        getSqlite: () => null,
    },
}));
vi.mock('../ai-model', () => ({ getAIModelByProviderId: vi.fn() }));
vi.mock('../whisper-service', () => ({ whisperService: {} }));
vi.mock('../tools/setReaction', () => ({ setPendingReactionCallback: vi.fn() }));
vi.mock('../tools/sendVoice', () => ({ setPendingSendVoiceCallback: vi.fn() }));
vi.mock('../tools/createThread', () => ({ setPendingSwitchCallback: vi.fn() }));
vi.mock('./channel-mapping', () => ({ channelMappingService: {}, getWorkspaceIdForChannel: vi.fn() }));
vi.mock('./model-picker-providers', () => ({ listModelPickerProviders: vi.fn(), getModelPickerProvider: vi.fn() }));
vi.mock('./tts-utils', () => ({ shouldSendVoiceSmart: vi.fn() }));

import { TelegramBot, formatTelegramDownloadError, sanitizeTelegramFileName, type TelegramFileAttachment } from './telegram-bot';
import { MessageBridge } from './message-bridge';

interface BotUpdateInvoker {
    handleUpdate(update: unknown): Promise<void>;
}

function invokeUpdate(bot: TelegramBot, update: unknown): Promise<void> {
    return (bot as unknown as BotUpdateInvoker).handleUpdate(update);
}

describe('Telegram inbound file handling (Node)', () => {
    let tmpHome: string;

    beforeEach(() => {
        networkFetch.mockReset();
        tmpHome = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-tg-files-'));
        homeDirRef.current = tmpHome;
    });

    afterEach(() => {
        vi.useRealTimers();
        homeDirRef.current = '';
        fs.rmSync(tmpHome, { recursive: true, force: true });
    });

    afterAll(() => {
        if (fallbackHome.dir) fs.rmSync(fallbackHome.dir, { recursive: true, force: true });
    });

    it('sanitizes unsafe filenames consistently while preserving clean names', () => {
        expect(sanitizeTelegramFileName('notes.txt')).toBe('notes.txt');
        expect(sanitizeTelegramFileName('pic.PNG')).toBe('pic.PNG');
        expect(sanitizeTelegramFileName('report (1).pdf')).toBe('report (1).pdf');
        expect(sanitizeTelegramFileName('../evil:name?.pdf')).toBe('_evil_name_.pdf');
        expect(sanitizeTelegramFileName('a\\b/c*d"e<f>g|h')).toBe('a_b_c_d_e_f_g_h');
        expect(sanitizeTelegramFileName('a\x00b\nc\x7fd.md')).toBe('abcd.md');
        expect(sanitizeTelegramFileName('..')).toBe('file');
        expect(sanitizeTelegramFileName('.')).toBe('file');
        expect(sanitizeTelegramFileName('   ...   ')).toBe('file');
        expect(sanitizeTelegramFileName('')).toBe('file');
        expect(sanitizeTelegramFileName(undefined)).toBe('file');
        expect(formatTelegramDownloadError('Bad Request: file is too big')).toContain('20 MB');
    });

    it('notifies user instead of silently dropping when getFile returns file is too big', async () => {
        const onMessage = vi.fn();
        const bot = new TelegramBot('tok-test', { onMessage, onCommand: vi.fn() });
        const sendMessageSpy = vi.spyOn(bot, 'sendMessage').mockResolvedValue(999);

        networkFetch.mockResolvedValueOnce(
            new Response(JSON.stringify({ ok: false, error_code: 400, description: 'Bad Request: file is too big' }), { status: 400 })
        );

        await invokeUpdate(bot, {
            update_id: 1,
            message: {
                message_id: 101,
                date: 1,
                chat: { id: 42, type: 'private' },
                from: { id: 42, first_name: 'Alice', username: 'alice' },
                document: { file_id: 'big-1', file_unique_id: 'u1', file_name: 'huge.pdf', mime_type: 'application/pdf' },
            },
        });

        expect(onMessage).not.toHaveBeenCalled();
        expect(sendMessageSpy).toHaveBeenCalledTimes(1);
        expect(sendMessageSpy.mock.calls[0][0]).toBe(42);
        expect(sendMessageSpy.mock.calls[0][1]).toContain('huge.pdf');
        expect(sendMessageSpy.mock.calls[0][1]).toContain('20 MB');
        expect(sendMessageSpy.mock.calls[0][3]).toBe(101);
        await bot.stop();
    });

    it('forwards caption with failure note and replyContext when download fails with caption', async () => {
        const onMessage = vi.fn();
        const bot = new TelegramBot('tok-test', { onMessage, onCommand: vi.fn() });
        const sendMessageSpy = vi.spyOn(bot, 'sendMessage').mockResolvedValue(999);

        networkFetch.mockResolvedValueOnce(
            new Response(JSON.stringify({ ok: false, error_code: 400, description: 'Bad Request: file is too big' }), { status: 400 })
        );

        await invokeUpdate(bot, {
            update_id: 2,
            message: {
                message_id: 102,
                date: 1,
                chat: { id: 42, type: 'private' },
                from: { id: 42, first_name: 'Alice', username: 'alice' },
                caption: 'please summarize',
                reply_to_message: { message_id: 50, from: { id: 7, first_name: 'Bob' }, text: 'earlier topic' },
                document: { file_id: 'big-2', file_unique_id: 'u2', file_name: 'deck.pdf', mime_type: 'application/pdf' },
            },
        });

        expect(sendMessageSpy).not.toHaveBeenCalled();
        expect(onMessage).toHaveBeenCalledTimes(1);
        const text = onMessage.mock.calls[0][2] as string;
        expect(text).toContain('Replying to Bob');
        expect(text).toContain('please summarize');
        expect(text).toContain('[Failed to download file deck.pdf:');
        expect(text).toContain('20 MB');
        await bot.stop();
    });

    it('rejects non-200 HTTP download without writing error body to disk and notifies user', async () => {
        const onMessage = vi.fn();
        const bot = new TelegramBot('tok-test', { onMessage, onCommand: vi.fn() });
        const sendMessageSpy = vi.spyOn(bot, 'sendMessage').mockResolvedValue(999);

        networkFetch
            .mockResolvedValueOnce(new Response(JSON.stringify({ ok: true, result: { file_path: 'documents/bad.pdf' } }), { status: 200 }))
            .mockResolvedValueOnce(new Response('<html>502 Bad Gateway</html>', { status: 502 }));

        await invokeUpdate(bot, {
            update_id: 3,
            message: {
                message_id: 103,
                date: 1,
                chat: { id: 42, type: 'private' },
                from: { id: 42, first_name: 'Alice', username: 'alice' },
                document: { file_id: 'bad-http', file_unique_id: 'u3', file_name: 'bad.pdf', mime_type: 'application/pdf' },
            },
        });

        const mediaDir = path.join(tmpHome, '.config', 'astra-app', 'chats', 'media');
        const written = fs.existsSync(mediaDir) ? fs.readdirSync(mediaDir) : [];
        expect(written.some(f => f.includes('bad.pdf'))).toBe(false);
        expect(onMessage).not.toHaveBeenCalled();
        expect(sendMessageSpy).toHaveBeenCalledTimes(1);
        expect(sendMessageSpy.mock.calls[0][1]).toContain('HTTP 502');
        await bot.stop();
    });

    it('sanitizes document filename, preserves replyContext, and passes filePaths immediately for single document', async () => {
        const onMessage = vi.fn();
        const bot = new TelegramBot('tok-test', { onMessage, onCommand: vi.fn() });

        networkFetch
            .mockResolvedValueOnce(new Response(JSON.stringify({ ok: true, result: { file_path: 'documents/evil.pdf' } }), { status: 200 }))
            .mockResolvedValueOnce(new Response('%PDF-1.4 sample', { status: 200 }));

        await invokeUpdate(bot, {
            update_id: 4,
            message: {
                message_id: 104,
                date: 1,
                chat: { id: 42, type: 'private' },
                from: { id: 42, first_name: 'Alice', username: 'alice' },
                caption: 'review this',
                reply_to_message: { message_id: 60, from: { id: 7, first_name: 'Bob' }, text: 'previous note' },
                document: { file_id: 'doc-evil', file_unique_id: 'u4', file_name: '../evil:name?.pdf', mime_type: 'application/pdf' },
            },
        });

        expect(onMessage).toHaveBeenCalledTimes(1);
        const text = onMessage.mock.calls[0][2] as string;
        const files = onMessage.mock.calls[0][8] as TelegramFileAttachment[];
        expect(text).toContain('[Replying to Bob');
        expect(text).toContain('review this');
        expect(text).toContain('[User sent a file: _evil_name_.pdf, saved to:');
        expect(files).toHaveLength(1);
        expect(files[0].name).toBe('_evil_name_.pdf');
        expect(files[0].mimeType).toBe('application/pdf');
        expect(files[0].path.endsWith('-_evil_name_.pdf')).toBe(true);
        expect(fs.readFileSync(files[0].path, 'utf8')).toBe('%PDF-1.4 sample');
        await bot.stop();
    });

    it('batches multi-document media_group_id into a single combined turn with caption and both files', async () => {
        vi.useFakeTimers();
        const onMessage = vi.fn();
        const bot = new TelegramBot('tok-test', { onMessage, onCommand: vi.fn() });

        networkFetch
            .mockResolvedValueOnce(new Response(JSON.stringify({ ok: true, result: { file_path: 'documents/one.pdf' } }), { status: 200 }))
            .mockResolvedValueOnce(new Response('%PDF-ONE', { status: 200 }))
            .mockResolvedValueOnce(new Response(JSON.stringify({ ok: true, result: { file_path: 'documents/two.txt' } }), { status: 200 }))
            .mockResolvedValueOnce(new Response('hello two', { status: 200 }));

        await invokeUpdate(bot, {
            update_id: 5,
            message: {
                message_id: 201,
                date: 1,
                chat: { id: 42, type: 'private' },
                from: { id: 42, first_name: 'Alice', username: 'alice' },
                media_group_id: 'grp-docs-1',
                caption: 'compare these two',
                document: { file_id: 'g-1', file_unique_id: 'ug1', file_name: 'one.pdf', mime_type: 'application/pdf' },
            },
        });
        await invokeUpdate(bot, {
            update_id: 6,
            message: {
                message_id: 202,
                date: 1,
                chat: { id: 42, type: 'private' },
                from: { id: 42, first_name: 'Alice', username: 'alice' },
                media_group_id: 'grp-docs-1',
                document: { file_id: 'g-2', file_unique_id: 'ug2', file_name: 'two.txt', mime_type: 'text/plain' },
            },
        });

        expect(onMessage).not.toHaveBeenCalled();
        await vi.advanceTimersByTimeAsync(900);

        expect(onMessage).toHaveBeenCalledTimes(1);
        const text = onMessage.mock.calls[0][2] as string;
        const files = onMessage.mock.calls[0][8] as TelegramFileAttachment[];
        expect(text.startsWith('compare these two\n\n')).toBe(true);
        expect(text).toContain('[User sent a file: one.pdf, saved to:');
        expect(text).toContain('[User sent a file: two.txt, saved to:');
        expect(files).toHaveLength(2);
        expect(files.map(f => f.name)).toEqual(['one.pdf', 'two.txt']);
        await bot.stop();
    });

    it('attaches FileUIPart for PDF and TXT in MessageBridge.buildTurnInput, but not for binary .zip', async () => {
        const pdfPath = path.join(tmpHome, 'report.pdf');
        const txtPath = path.join(tmpHome, 'notes.txt');
        const zipPath = path.join(tmpHome, 'archive.zip');
        fs.writeFileSync(pdfPath, '%PDF-1.7');
        fs.writeFileSync(txtPath, 'plain notes');
        fs.writeFileSync(zipPath, 'PKZIP');

        const bridge = new MessageBridge({ enabled: false, botToken: 'tok' }, 1);
        const { parts } = await bridge.buildTurnInput(
            42,
            42,
            `check\n\n[User sent a file: report.pdf, saved to: ${pdfPath}]\n[User sent a file: archive.zip, saved to: ${zipPath}]`,
            'alice',
            undefined,
            false,
            null,
            [
                { path: pdfPath, name: 'report.pdf', mimeType: 'application/pdf' },
                { path: txtPath, name: 'notes.txt', mimeType: 'text/plain' },
                { path: zipPath, name: 'archive.zip', mimeType: 'application/zip' },
            ]
        );

        expect(parts).toHaveLength(3); // text + pdf + txt (zip excluded)
        expect(parts[0]).toMatchObject({ type: 'text' });
        const firstPart = parts[0];
        expect(typeof firstPart.text === 'string' && firstPart.text).toContain(pdfPath);
        expect(typeof firstPart.text === 'string' && firstPart.text).toContain(zipPath);
        expect(parts[1]).toEqual({
            type: 'file',
            url: `data:application/pdf;base64,${Buffer.from('%PDF-1.7').toString('base64')}`,
            mediaType: 'application/pdf',
            filename: 'report.pdf',
        });
        expect(parts[2]).toEqual({
            type: 'file',
            url: `data:text/plain;base64,${Buffer.from('plain notes').toString('base64')}`,
            mediaType: 'text/plain',
            filename: 'notes.txt',
        });
    });
});
