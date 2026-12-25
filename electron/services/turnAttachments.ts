import fs from 'fs';
import path from 'path';
import imageSize from 'image-size';
import { materializeAttachment } from './attachmentFiles';

/**
 * Files the user sends in a conversation — images above all — must survive as
 * real files whatever the model can do with them, and every agent the work is
 * handed to must be told where they are.
 *
 * Images used to live only as `gallery_cache/upload-<hash>.jpg` behind a
 * localhost URL. A model without vision got "[无法查看图片…]" with no path,
 * and a task handed to herdr (`astra-app herdr new|send`) or to a background run
 * (`alma personal dispatch`) carried no trace of the picture at all: the
 * coding agent never knew there was one (user report, 2026-11-05).
 *
 * Now each attachment is copied to `attachments/<content hash>/<filename>`,
 * recorded in its message's metadata (`attachments`), named with its path
 * in the model's context, and appended to any task the turn hands off.
 */

export interface SavedAttachment {
    filename?: string;
    /** Absolute path on this machine. */
    path: string;
    mediaType: string;
    size: number;
    width?: number;
    height?: number;
    /** The same file copied onto the remote host of the thread's workspace, when it has one. */
    remotePath?: string;
}

/** Pixel size of an image, when its bytes say so. */
export function imageDimensions(bytes: Buffer, mediaType: string | undefined): { width: number; height: number } | undefined {
    if (mediaType && !mediaType.startsWith('image/')) return undefined;
    try {
        const d = imageSize(bytes);
        if (!d.width || !d.height) return undefined;
        // EXIF orientations 5–8 are stored rotated a quarter turn.
        const rotated = typeof d.orientation === 'number' && d.orientation >= 5;
        return rotated ? { width: d.height, height: d.width } : { width: d.width, height: d.height };
    } catch {
        return undefined;
    }
}

/** Writes the bytes under `rootDir` (content-addressed, so a replay reuses the file) and describes them. */
export async function saveAttachment(rootDir: string, bytes: Buffer, filename: string | undefined, mediaType: string | undefined): Promise<SavedAttachment> {
    const type = mediaType || 'application/octet-stream';
    const filePath = await materializeAttachment(rootDir, bytes, filename, type);
    return {
        ...(filename ? { filename } : {}),
        path: filePath,
        mediaType: type,
        size: bytes.length,
        ...(imageDimensions(bytes, type) ?? {}),
    };
}

/** Where a remote workspace keeps the copies (the same folder Alma already uses for CI logs). */
export function remoteAttachmentPath(workspaceRoot: string, localPath: string): string {
    // `<hash>/<filename>`: the two last segments of the local, content-addressed path.
    const rel = path.join(path.basename(path.dirname(localPath)), path.basename(localPath));
    return path.posix.join(workspaceRoot.replace(/\\/g, '/'), '.alma-attachments', rel.replace(/\\/g, '/'));
}

export interface RemoteFsLike {
    stat(p: string): Promise<{ size: number } | null>;
    writeFile(p: string, content: string | Buffer): Promise<void>;
}

/**
 * Copies a saved attachment into a remote workspace's `.alma-attachments/`.
 * That folder carries its own `.gitignore` (`*`), so the copies never show up
 * in the repository's `git status` and the repo's own .gitignore is untouched.
 */
export async function copyToRemoteWorkspace(io: RemoteFsLike, workspaceRoot: string, saved: SavedAttachment, bytes: Buffer): Promise<SavedAttachment> {
    const remotePath = remoteAttachmentPath(workspaceRoot, saved.path);
    const ignore = path.posix.join(workspaceRoot.replace(/\\/g, '/'), '.alma-attachments', '.gitignore');
    if (!(await io.stat(ignore))) await io.writeFile(ignore, '# Files the user sent to Alma, copied here for the agent. Not part of the repo.\n*\n');
    const there = await io.stat(remotePath);
    if (!there || there.size !== bytes.length) await io.writeFile(remotePath, bytes);
    return { ...saved, remotePath };
}

function formatSize(bytes: number): string {
    if (bytes >= 1_048_576) return `${(bytes / 1_048_576).toFixed(1)} MB`;
    return `${Math.max(1, Math.round(bytes / 1024))} KB`;
}

function describe(a: SavedAttachment): string {
    const dims = a.width && a.height ? `, ${a.width}x${a.height}` : '';
    return `${a.mediaType}${dims}, ${formatSize(a.size)}`;
}

/** Marks the note, so it is recognised (and not repeated) wherever it is seen again. */
export const ATTACHMENT_NOTE_PREFIX = '[Attachment saved:';

/**
 * What the model reads next to (or, without vision, instead of) a file the
 * user sent: where it is, and that a handed-off task must carry the path.
 */
export function attachmentPathNote(a: SavedAttachment): string {
    const label = a.filename ? `"${a.filename}"` : a.mediaType.startsWith('image/') ? 'image' : 'file';
    const where = a.remotePath ? `${a.remotePath} (on this workspace's host; the original is ${a.path} on the Mac running Alma)` : a.path;
    return (
        `${ATTACHMENT_NOTE_PREFIX} ${label} (${describe(a)}) from the user is at ${where}. ` +
        'Open it with Read when you can see images; when you hand this work to another agent (astra-app herdr new/send, alma personal dispatch), put this path in the task.]'
    );
}

/** The user messages of the turn under way: those after the last assistant reply before `messageId`. */
export function turnUserMessages<M extends { id: string; message?: { role?: string } | null }>(messages: M[], messageId?: string): M[] {
    const at = messageId ? messages.findIndex(m => m.id === messageId || m.id.endsWith(`--${messageId}`)) : -1;
    // The reply in progress (when it is already stored) is not the boundary: the one before it is.
    let start = 0;
    for (let i = (at >= 0 ? at : messages.length) - 1; i >= 0; i--) {
        if (messages[i].message?.role === 'assistant') {
            start = i + 1;
            break;
        }
    }
    return messages.slice(start).filter(m => m.message?.role === 'user');
}

export interface FilePartRef {
    url: string;
    mediaType?: string;
    filename?: string;
}

/** The file parts of a stored UI message (images, videos, documents). */
export function filePartsOf(message: { parts?: unknown[] } | null | undefined): FilePartRef[] {
    const out: FilePartRef[] = [];
    for (const p of message?.parts ?? []) {
        const part = p as { type?: string; url?: unknown; mediaType?: unknown; filename?: unknown };
        if (part?.type !== 'file' || typeof part.url !== 'string' || !part.url) continue;
        out.push({
            url: part.url,
            ...(typeof part.mediaType === 'string' ? { mediaType: part.mediaType } : {}),
            ...(typeof part.filename === 'string' ? { filename: part.filename } : {}),
        });
    }
    return out;
}

/** A metadata `attachments` value read back, keeping only well-formed entries. */
export function storedAttachments(value: unknown): SavedAttachment[] {
    if (!Array.isArray(value)) return [];
    return value.filter(
        (a): a is SavedAttachment =>
            !!a && typeof a === 'object' && typeof (a as SavedAttachment).path === 'string' && typeof (a as SavedAttachment).mediaType === 'string'
    );
}

const CJK = /[぀-ヿ㐀-鿿가-힯]/;

/**
 * The task with every attachment of the turn named by its path. Paths the
 * task already gives are not repeated; nothing to add returns it unchanged.
 */
export function appendAttachmentPaths(task: string, attachments: SavedAttachment[]): string {
    const seen = new Set<string>();
    const missing = attachments.filter(a => {
        if (seen.has(a.path) || task.includes(a.path)) return false;
        seen.add(a.path);
        return true;
    });
    if (!missing.length) return task;
    const zh = CJK.test(task);
    const kind = (a: SavedAttachment) =>
        a.mediaType.startsWith('image/') ? (zh ? '附图' : 'Image') : a.mediaType.startsWith('video/') ? (zh ? '视频' : 'Video') : zh ? '附件' : 'File';
    const lines = missing.map(a =>
        zh
            ? `- ${kind(a)}：${a.path}（${describe(a)}${a.filename ? `，原名 ${a.filename}` : ''}）`
            : `- ${kind(a)}: ${a.path} (${describe(a)}${a.filename ? `, originally ${a.filename}` : ''})`
    );
    const head = zh
        ? '[用户在这条请求里发来的附件，已保存在本机，可直接用 Read 打开：'
        : '[Files the user sent with this request, saved on this Mac; open them with Read:';
    return `${task.trimEnd()}\n\n${head}\n${lines.join('\n')}]`;
}

interface ContentPartLike {
    type: string;
    text?: string;
    data?: unknown;
    mediaType?: string;
    filename?: string;
}

/**
 * A user message's model content with a path note after each inline image.
 * `remoteCopy` puts the file where a remote workspace's tools can reach it.
 * An image already followed by a note, or one that is not inline bytes, is
 * left as it is.
 */
export async function addAttachmentPathNotes<C extends string | ContentPartLike>(
    content: C[],
    attachmentsDir: string,
    remoteCopy?: (saved: SavedAttachment, bytes: Buffer) => Promise<SavedAttachment>
): Promise<C[]> {
    const isImage = (p: C): p is Exclude<C, string> =>
        typeof p !== 'string' && p.type === 'file' && typeof p.mediaType === 'string' && p.mediaType.startsWith('image/');
    if (!content.some(isImage)) return content;
    const out: C[] = [];
    for (let i = 0; i < content.length; i++) {
        const part = content[i];
        out.push(part);
        if (!isImage(part) || typeof part.data !== 'string' || !part.data.startsWith('data:')) continue;
        const next = content[i + 1];
        if (next && typeof next !== 'string' && next.type === 'text' && next.text?.startsWith(ATTACHMENT_NOTE_PREFIX)) continue;
        try {
            const comma = part.data.indexOf(',');
            if (comma < 0) continue;
            const bytes = Buffer.from(part.data.slice(comma + 1), 'base64');
            if (!bytes.length) continue;
            let saved = await saveAttachment(attachmentsDir, bytes, part.filename, part.mediaType);
            if (remoteCopy) saved = await remoteCopy(saved, bytes);
            out.push({ type: 'text', text: attachmentPathNote(saved) } as C);
        } catch (e) {
            console.error('[attachments] failed to save an image the user sent:', e);
        }
    }
    return out;
}

export interface TurnAttachmentDeps {
    attachmentsDir: string;
    /** The thread's active path, oldest first. */
    messages(): { id: string; message?: unknown; metadata?: unknown }[];
    /** The bytes behind a stored file part's URL (data URL, gallery cache, …). */
    bytesOf(url: string, mediaType?: string): Promise<Buffer | undefined>;
    updateMetadata(messageId: string, attachments: SavedAttachment[]): void;
}

/**
 * The files the user sent in the turn under way (`messageId`: any message of
 * that turn, e.g. the reply in progress — ALMA_MESSAGE_ID), saved under the
 * attachments folder and recorded in each message's metadata, whatever the
 * model can read. A message already recorded (and still on disk) is reused.
 */
export async function recordTurnAttachments(deps: TurnAttachmentDeps, messageId?: string): Promise<SavedAttachment[]> {
    let rows: ReturnType<TurnAttachmentDeps['messages']>;
    try {
        rows = deps.messages();
    } catch {
        return [];
    }
    const all: SavedAttachment[] = [];
    for (const row of turnUserMessages(rows as { id: string; message?: { role?: string } | null; metadata?: unknown }[], messageId)) {
        const parts = filePartsOf(row.message as { parts?: unknown[] } | null);
        if (!parts.length) continue;
        const stored = storedAttachments((row.metadata as { attachments?: unknown } | null | undefined)?.attachments);
        if (stored.length >= parts.length && stored.every(a => fs.existsSync(a.path))) {
            all.push(...stored);
            continue;
        }
        const saved: SavedAttachment[] = [];
        for (const p of parts) {
            try {
                const bytes = await deps.bytesOf(p.url, p.mediaType);
                if (!bytes?.length) {
                    console.warn(`[attachments] no bytes for ${p.filename ?? p.url} in ${row.id}`);
                    continue;
                }
                saved.push(await saveAttachment(deps.attachmentsDir, bytes, p.filename, p.mediaType));
            } catch (e) {
                console.error('[attachments] failed to save', p.filename ?? p.url, e);
            }
        }
        if (saved.length) {
            try {
                deps.updateMetadata(row.id, saved);
            } catch (e) {
                console.warn('[attachments] could not record paths in metadata:', e);
            }
        }
        all.push(...saved);
    }
    return all;
}
