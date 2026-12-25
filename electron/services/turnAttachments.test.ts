import fs from 'fs';
import os from 'os';
import path from 'path';
import type { AddressInfo } from 'net';
import type { ModelMessage } from 'ai';
import express from 'express';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { replaceImagesWithUnsupportedNotice } from '../visionImagePolicy';
import { registerPersonalRoutes } from '../personal/routes';
import type { PersonalAgent } from '../personal/personalAgent';
import {
    addAttachmentPathNotes,
    appendAttachmentPaths,
    attachmentPathNote,
    copyToRemoteWorkspace,
    recordTurnAttachments,
    remoteAttachmentPath,
    turnUserMessages,
    type SavedAttachment,
} from './turnAttachments';

/** A PNG header image-size can read: `w`x`h`. */
function png(w: number, h: number, salt = 0): Buffer {
    const ihdr = Buffer.alloc(13);
    ihdr.writeUInt32BE(w, 0);
    ihdr.writeUInt32BE(h, 4);
    ihdr[8] = 8;
    ihdr[9] = 2;
    const len = Buffer.alloc(4);
    len.writeUInt32BE(13);
    return Buffer.concat([Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]), len, Buffer.from('IHDR'), ihdr, Buffer.alloc(4), Buffer.from([salt])]);
}
const dataUrl = (b: Buffer, type = 'image/png') => `data:${type};base64,${b.toString('base64')}`;

let dir: string;
beforeEach(() => {
    dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-turn-attachments-'));
});
afterEach(() => {
    fs.rmSync(dir, { recursive: true, force: true });
});

describe('an image sent to a model without vision', () => {
    it('is saved to disk and the notice the model sees gives its path', async () => {
        const bytes = png(1100, 1600);
        const content = await addAttachmentPathNotes(
            [
                { type: 'file', mediaType: 'image/png', filename: 'photo-1.png', data: dataUrl(bytes) },
                { type: 'text', text: '为什么这个 card 这么高啊？' },
            ],
            dir
        );
        const saved = fs.readdirSync(dir).map(h => path.join(dir, h, 'photo-1.png'));
        expect(saved).toHaveLength(1);
        expect(fs.readFileSync(saved[0]).equals(bytes)).toBe(true);
        // attachments/<hash>/<filename>
        expect(path.basename(path.dirname(saved[0]))).toMatch(/^[0-9a-f]{16}$/);

        const [msg] = replaceImagesWithUnsupportedNotice([{ role: 'user', content } as ModelMessage], 'deepseek-flash', false);
        const texts = (msg.content as { type: string; text?: string }[]).map(p => p.text ?? '');
        expect(JSON.stringify(msg)).not.toContain('data:image/png');
        expect(texts[0]).toContain('无法查看图片「photo-1.png」');
        expect(texts[0]).toContain(`图片文件已保存在 ${saved[0]}`);
        expect(texts[1]).toContain(saved[0]);
        expect(texts[1]).toContain('1100x1600');
        expect(texts[2]).toBe('为什么这个 card 这么高啊？');
    });

    it('handles a path with spaces (Application Support)', async () => {
        const spaced = path.join(dir, 'Application Support', 'attachments');
        const content = await addAttachmentPathNotes([{ type: 'file', mediaType: 'image/png', data: dataUrl(png(2, 2)) }], spaced);
        const [msg] = replaceImagesWithUnsupportedNotice([{ role: 'user', content } as ModelMessage], 'm', false);
        const notice = (msg.content as { text?: string }[])[0].text!;
        expect(notice).toMatch(new RegExp(`图片文件已保存在 ${spaced.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}/[0-9a-f]{16}/attachment\\.png：`));
    });

    it('keeps the image for a vision model and adds the note once, even when replayed', async () => {
        const first = await addAttachmentPathNotes([{ type: 'file', mediaType: 'image/jpeg', filename: 'a.jpg', data: dataUrl(png(3, 4), 'image/jpeg') }], dir);
        expect(first).toHaveLength(2);
        expect(first[0]).toMatchObject({ type: 'file' });
        const again = await addAttachmentPathNotes(first, dir);
        expect(again).toHaveLength(2);
        expect(fs.readdirSync(dir)).toHaveLength(1);
    });

    it('copies into a remote workspace and names the path there', async () => {
        const remoteCopy = vi.fn(async (saved: SavedAttachment) => ({ ...saved, remotePath: remoteAttachmentPath('/home/me/repo', saved.path) }));
        const content = await addAttachmentPathNotes(
            [{ type: 'file', mediaType: 'image/png', filename: 'shot.png', data: dataUrl(png(5, 5)) }],
            dir,
            remoteCopy
        );
        expect(remoteCopy).toHaveBeenCalledOnce();
        const note = (content[1] as unknown as { text: string }).text;
        expect(note).toMatch(/is at \/home\/me\/repo\/\.alma-attachments\/[0-9a-f]{16}\/shot\.png \(on this workspace's host/);
        const [msg] = replaceImagesWithUnsupportedNotice([{ role: 'user', content } as ModelMessage], 'm', false);
        expect((msg.content as { text?: string }[])[0].text).toMatch(/图片文件已保存在 \/home\/me\/repo\/\.alma-attachments\/[0-9a-f]{16}\/shot\.png：/);
    });

    it('keeps the remote copies out of the repo with .alma-attachments/.gitignore', async () => {
        const files = new Map<string, string | Buffer>();
        const io = {
            stat: async (p: string) => (files.has(p) ? { size: Buffer.byteLength(files.get(p)!) } : null),
            writeFile: vi.fn(async (p: string, c: string | Buffer) => void files.set(p, c)),
        };
        const bytes = png(5, 5);
        const saved = { path: path.join(dir, 'abcdef0123456789', 'shot.png'), mediaType: 'image/png', size: bytes.length };
        const got = await copyToRemoteWorkspace(io, '/home/me/repo', saved, bytes);
        expect(got.remotePath).toBe('/home/me/repo/.alma-attachments/abcdef0123456789/shot.png');
        expect(files.get('/home/me/repo/.alma-attachments/.gitignore')).toMatch(/^\*$/m);
        expect(files.has('/home/me/repo/.gitignore')).toBe(false);
        io.writeFile.mockClear();
        await copyToRemoteWorkspace(io, '/home/me/repo', saved, bytes);
        expect(io.writeFile).not.toHaveBeenCalled();
    });
});

describe('recordTurnAttachments', () => {
    const user = (id: string, parts: unknown[], metadata: Record<string, unknown> = {}) => ({ id, message: { id, role: 'user', parts }, metadata });
    const assistant = (id: string) => ({ id, message: { id, role: 'assistant', parts: [] }, metadata: {} });

    it('saves every file of the turn and records path, type and size in the message metadata', async () => {
        const gallery: Record<string, Buffer> = {
            'http://localhost:24001/api/gallery/cache/upload-1.jpg': png(1100, 1600, 1),
            'http://localhost:24001/api/gallery/cache/upload-2.png': png(640, 480, 2),
            'http://localhost:24001/api/gallery/cache/clip.mp4': Buffer.from('not really a video'),
        };
        const rows = [
            user('t--user-old', [{ type: 'file', mediaType: 'image/png', url: 'http://localhost:24001/api/gallery/cache/old.png' }]),
            assistant('t--a-old'),
            user('t--user-1', [
                { type: 'file', mediaType: 'image/jpeg', filename: 'photo-1.jpg', url: 'http://localhost:24001/api/gallery/cache/upload-1.jpg' },
                { type: 'text', text: '看这两张' },
                { type: 'file', mediaType: 'image/png', filename: 'photo-2.png', url: 'http://localhost:24001/api/gallery/cache/upload-2.png' },
            ]),
            user('t--user-steer', [{ type: 'file', mediaType: 'video/mp4', filename: 'clip.mp4', url: 'http://localhost:24001/api/gallery/cache/clip.mp4' }]),
            assistant('t--a-now'),
        ];
        const updates: Record<string, SavedAttachment[]> = {};
        const bytesOf = vi.fn(async (url: string) => gallery[url]);
        const deps = {
            attachmentsDir: dir,
            messages: () => rows,
            bytesOf,
            updateMetadata: (id: string, a: SavedAttachment[]) => {
                updates[id] = a;
                rows.find(r => r.id === id)!.metadata = { attachments: a };
            },
        };

        // ALMA_MESSAGE_ID is the UI id of the reply in progress.
        const got = await recordTurnAttachments(deps, 'a-now');
        expect(got.map(a => a.filename)).toEqual(['photo-1.jpg', 'photo-2.png', 'clip.mp4']);
        expect(Object.keys(updates)).toEqual(['t--user-1', 't--user-steer']);
        expect(updates['t--user-1'][0]).toMatchObject({ mediaType: 'image/jpeg', width: 1100, height: 1600, filename: 'photo-1.jpg' });
        expect(updates['t--user-1'][1]).toMatchObject({ mediaType: 'image/png', width: 640, height: 480 });
        for (const a of got) {
            expect(path.isAbsolute(a.path)).toBe(true);
            expect(fs.existsSync(a.path)).toBe(true);
            expect(a.path.startsWith(dir)).toBe(true);
        }

        // Recorded once: the next hand-off reuses the metadata.
        bytesOf.mockClear();
        expect((await recordTurnAttachments(deps, 'a-now')).map(a => a.path)).toEqual(got.map(a => a.path));
        expect(bytesOf).not.toHaveBeenCalled();
    });

    it('finds the turn when the reply in progress is not stored yet', () => {
        const rows = [user('u0', []), assistant('a0'), user('u1', []), user('u2', [])];
        expect(turnUserMessages(rows, 'not-stored').map(r => r.id)).toEqual(['u1', 'u2']);
        expect(turnUserMessages(rows).map(r => r.id)).toEqual(['u1', 'u2']);
    });
});

describe('a task handed to herdr or a dispatched run', () => {
    const a = (p: string, extra: Partial<SavedAttachment> = {}): SavedAttachment => ({ path: p, mediaType: 'image/jpeg', size: 192728, ...extra });

    it('names every attachment by its absolute path (several images, text in between)', () => {
        const task = appendAttachmentPaths('修一下审批卡片太高的问题', [
            a('/Users/me/Library/Application Support/astra-app/attachments/aa/photo-1.jpg', { width: 1100, height: 1600, filename: 'photo-1.jpg' }),
            a('/Users/me/Library/Application Support/astra-app/attachments/bb/photo-2.png', { mediaType: 'image/png' }),
            a('/Users/me/Library/Application Support/astra-app/attachments/cc/clip.mp4', { mediaType: 'video/mp4' }),
        ]);
        expect(task).toContain(
            '附图：/Users/me/Library/Application Support/astra-app/attachments/aa/photo-1.jpg（image/jpeg, 1100x1600, 188 KB，原名 photo-1.jpg）'
        );
        expect(task).toContain('附图：/Users/me/Library/Application Support/astra-app/attachments/bb/photo-2.png');
        expect(task).toContain('视频：/Users/me/Library/Application Support/astra-app/attachments/cc/clip.mp4');
        expect(task.startsWith('修一下审批卡片太高的问题\n\n')).toBe(true);
    });

    it('does not repeat a path the task already gives, nor add anything without attachments', () => {
        const p = '/x/attachments/aa/photo-1.jpg';
        expect(appendAttachmentPaths(`see ${p}`, [a(p), a(p)])).toBe(`see ${p}`);
        expect(appendAttachmentPaths('fix it', [])).toBe('fix it');
        expect(appendAttachmentPaths('fix it', [a(p)])).toContain(`- Image: ${p} (image/jpeg, 188 KB)`);
    });

    it('`alma personal dispatch` carries the paths into the run', async () => {
        const dispatch = vi.fn(async (input: { task: string }) => ({ id: 'r1', title: 't', threadId: 'th', task: input.task }));
        const app = express();
        app.use(express.json());
        const turnAttachments = vi.fn(async () => [a('/abs/attachments/aa/photo-1.jpg', { filename: 'photo-1.jpg' })]);
        registerPersonalRoutes(
            app,
            () => ({ dispatch }) as unknown as PersonalAgent,
            () => [],
            turnAttachments
        );
        const server = app.listen(0);
        try {
            const port = (server.address() as AddressInfo).port;
            const res = await fetch(`http://127.0.0.1:${port}/api/personal/dispatch`, {
                method: 'POST',
                headers: { 'content-type': 'application/json' },
                body: JSON.stringify({ task: '看下这个卡片', sourceThreadId: 'main', sourceMessageId: 'a-now' }),
            });
            expect(res.status).toBe(200);
        } finally {
            server.close();
        }
        expect(turnAttachments).toHaveBeenCalledWith('main', 'a-now');
        expect(dispatch.mock.calls[0][0].task).toContain('附图：/abs/attachments/aa/photo-1.jpg');
    });

    it('a note the model saw says to carry the path', () => {
        expect(attachmentPathNote(a('/abs/p.jpg'))).toContain('astra-app herdr new/send, alma personal dispatch');
    });
});
