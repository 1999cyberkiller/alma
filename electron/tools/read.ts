import fs from 'node:fs/promises';
import { execFile } from 'node:child_process';
import path from 'node:path';
import { tmpdir } from 'node:os';
import { promisify } from 'node:util';
import { tool, zodSchema } from 'ai';
import { z } from 'zod';
import { resolveWorkspacePath, getWorkspaceHostId, isHashlineEnabled } from './utils';
import { wfsReadFile, assertWorkspaceFileExists as assertFileExists } from '../remote/workspaceFs';
import { computeLineHash } from './hashline';
import { localOverflowArchivePath } from './overflowStore';
import { localCompactionArchivePath } from '../compaction-archive';
import { imageNotLoadedNotice, modelCanSeeImages } from './toolHooks';
import { tagNativeTool } from './nativeTool';
import { MAX_TEXT_READ_LINES as MAX_LINES, MAX_TEXT_READ_BYTES as MAX_BYTES, readTextPage } from './readTextPage';

const execFileAsync = promisify(execFile);

// Keep image payloads bounded so tool-result context cannot blow up. The canvas
// encoder resamples to fit within this longest side while preserving aspect.
const MAX_IMAGE_LONGEST_SIDE = 1600;

// Some OpenAI-compatible gateways count inline base64 almost as ordinary text.
// 320 KiB raw is ~437K encoded characters: large enough for a legible 1600px
// screenshot, but bounded enough that one Read cannot consume a 1M-token
// window by itself. The cross-platform canvas pipeline enforces this on macOS,
// Windows, and Linux; unlike the old /usr/bin/sips path, Windows cannot silently
// fall back to the full original PNG.
export const MAX_MODEL_IMAGE_BYTES = 320 * 1024;

const IMAGE_EXTENSIONS: Record<string, 'image/jpeg' | 'image/png' | 'image/gif' | 'image/webp' | 'image/bmp' | 'image/tiff' | 'image/heic'> = {
    '.jpg': 'image/jpeg',
    '.jpeg': 'image/jpeg',
    '.png': 'image/png',
    '.gif': 'image/gif',
    '.webp': 'image/webp',
    '.bmp': 'image/bmp',
    '.tif': 'image/tiff',
    '.tiff': 'image/tiff',
    '.heic': 'image/heic',
};

const readInputSchema = z.object({
    file_path: z.string().describe('Path to the file to read (relative to workspace or absolute)'),
    offset: z.number().int().nonnegative().optional().default(1).describe('Line number to start reading from (1-indexed). Default: 1'),
    limit: z.number().int().positive().max(10000).optional().describe(`Maximum number of lines to read. Default/max: ${MAX_LINES}`),
});

const readOutputSchema = z.object({
    content: z.string(),
    // Image-only fields; populated when the target is an image file.
    is_image: z.boolean().optional(),
    image_base64: z.string().optional(),
    mime_type: z.string().optional(),
    width: z.number().optional(),
    height: z.number().optional(),
});

export const readTool = tool({
    description: `Read a file. Text files: output is truncated to ${MAX_LINES} lines or ${MAX_BYTES / 1024}KB (whichever is hit first). Use offset/limit for large files. Image files (jpg/png/gif/webp/bmp/tiff/heic): returned as visual content for multimodal models — resized to fit ${MAX_IMAGE_LONGEST_SIDE}px on the longest side. Read an image ONLY when YOU need to see its content (inspect, verify, discuss what's in it): the image enters your context (~1-2k tokens each) and stays there for every following turn. If you merely want the USER to see an image — showing a result, a screenshot, generated art — do NOT Read it; use the send-file skill (\`astra-app send photo <path>\`), which displays it in the thread at zero context cost. (A Read image does render inline in the desktop GUI as a side effect, but that is never a reason to Read one. Delivery to channel chats like Telegram/Discord also goes through send-file.)`,
    inputSchema: zodSchema(readInputSchema),
    outputSchema: zodSchema(readOutputSchema),
    execute: async ({ file_path, offset = 1, limit }) => {
        // Overflow and compaction archives are always on this machine, whatever the workspace host.
        const archive = localOverflowArchivePath(file_path) ?? localCompactionArchivePath(file_path);
        const resolved = archive ?? resolveWorkspacePath(file_path);
        if (!archive) {
            await assertFileExists(resolved);
        } else if (
            !(await fs.stat(archive).then(
                s => s.isFile(),
                () => false
            ))
        ) {
            throw new Error('File does not exist.');
        }

        // Route by extension first — cheap and avoids loading a 10MB JPEG
        // as UTF-8 before discovering it's binary.
        const ext = path.extname(resolved).toLowerCase();
        const imageMime = IMAGE_EXTENSIONS[ext];
        if (imageMime) {
            if (!modelCanSeeImages()) {
                return { content: imageNotLoadedNotice() };
            }
            // Remote workspace: pull the bytes down first, then run the local
            // resize/re-encode pipeline (sips) against a temp copy.
            if (getWorkspaceHostId()) {
                const remoteBytes = await wfsReadFile(resolved);
                const tmpPath = path.join(tmpdir(), `alma-remote-read-${Date.now()}-${Math.random().toString(36).slice(2, 8)}${ext}`);
                await fs.writeFile(tmpPath, remoteBytes);
                try {
                    const image = await readImageForModel(tmpPath, imageMime);
                    return { ...image, content: image.content.replace(tmpPath, resolved) };
                } finally {
                    fs.unlink(tmpPath).catch(() => {});
                }
            }
            return await readImageForModel(resolved, imageMime);
        }

        const buffer = archive ? await fs.readFile(archive) : await wfsReadFile(resolved);
        return readTextPage(
            buffer.toString('utf8'),
            offset,
            limit,
            isHashlineEnabled() ? (line, number) => `${number}#${computeLineHash(number, line)}:${line}` : undefined
        );
    },
    // Multimodal models "see" tool results as a list of content blocks.
    // AI SDK v6 routes this through `toModelOutput`, which produces a
    // `ToolResultOutput` — for images we emit a `content` output containing
    // a text summary plus a `file` part so the base64 reaches the provider as
    // a real visual input, not as JSON text.
    toModelOutput: ({ output }) => {
        // Older DB records may have stored this output as a truncated JSON
        // string instead of an object. Never return value:undefined — AI SDK's
        // ModelMessage schema requires value to be a string and will throw
        // AI_InvalidPromptError on subsequent turns.
        if (typeof output !== 'object' || output === null) {
            return { type: 'text' as const, value: typeof output === 'string' ? output : String(output ?? '') };
        }
        if (output.is_image && output.image_base64 && output.mime_type) {
            // A payload that is not clean base64 (e.g. a stored result that an
            // earlier redaction pass wrote "…[redacted N chars]" into) would be
            // rejected by the provider on EVERY later turn of the thread —
            // "string argument should contain only ASCII characters" — so the
            // whole conversation wedges. Degrade to text instead.
            if (!/^[A-Za-z0-9+/]+={0,2}$/.test(output.image_base64)) {
                return {
                    type: 'text' as const,
                    value: `${output.content ?? ''}\n[image payload unavailable: stored data is corrupted; re-run Read on the file to view it]`.trim(),
                };
            }
            // An image stored on an earlier turn (vision model) must not be
            // replayed to a model that cannot see it -- the switch would wedge
            // the thread exactly as a fresh Read would.
            if (!modelCanSeeImages()) {
                return {
                    type: 'text' as const,
                    value: `${output.content ?? ''}\n${imageNotLoadedNotice()}`.trim(),
                };
            }
            return {
                type: 'content' as const,
                value: [
                    { type: 'text' as const, text: output.content ?? '' },
                    { type: 'file' as const, data: { type: 'data' as const, data: output.image_base64 }, mediaType: output.mime_type },
                ],
            };
        }
        return { type: 'text' as const, value: output.content ?? '' };
    },
});
tagNativeTool(readTool, 'Read'); // go-bridge(turns): native.go

/**
 * Read + downsample an image for model consumption.
 *
 * We always re-encode through @napi-rs/canvas so:
 *   • a huge screenshot doesn't blow up the model's context window, and
 *   • HEIC / TIFF / BMP are all normalised to something every multimodal
 *     model is guaranteed to understand (JPEG).
 */
export async function readImageForModel(resolved: string, originalMime: string): Promise<z.infer<typeof readOutputSchema>> {
    // Skia is loaded on first use: at boot it would cost every idle server
    // ~35 MB for a tool most turns never call.
    const { createCanvas, loadImage } = await import('@napi-rs/canvas');
    const sourceBytes = await fs.readFile(resolved);
    let image: Awaited<ReturnType<typeof loadImage>>;
    try {
        image = await loadImage(sourceBytes);
    } catch (error) {
        // Skia does not decode every HEIC/TIFF variant that macOS supports.
        // Preserve that existing Mac capability without making sips the main
        // path (or allowing Windows to fall back to unbounded raw bytes).
        if (process.platform !== 'darwin') {
            const detail = error instanceof Error ? error.message : String(error);
            return { content: `Image ${resolved}: NOT LOADED: image decoder failed (${detail}).` };
        }
        const convertedPath = path.join(tmpdir(), `alma-read-decode-${Date.now()}-${Math.random().toString(36).slice(2, 8)}.jpg`);
        try {
            await execFileAsync('/usr/bin/sips', ['-s', 'format', 'jpeg', resolved, '--out', convertedPath], {
                timeout: 15_000,
                windowsHide: true,
            });
            image = await loadImage(await fs.readFile(convertedPath));
        } catch (fallbackError) {
            const detail = fallbackError instanceof Error ? fallbackError.message : String(fallbackError);
            return { content: `Image ${resolved}: NOT LOADED: image decoder failed (${detail}).` };
        } finally {
            fs.unlink(convertedPath).catch(() => {});
        }
    }

    const origW = image.width;
    const origH = image.height;
    const longest = Math.max(origW, origH);

    let scale = longest > MAX_IMAGE_LONGEST_SIDE ? MAX_IMAGE_LONGEST_SIDE / longest : 1;
    let finalW = Math.max(1, Math.round(origW * scale));
    let finalH = Math.max(1, Math.round(origH * scale));
    let bytes: Buffer = Buffer.alloc(0);

    // A PNG that already fits both caps is handed over untouched. Transcoding
    // it buys nothing -- both bounds are already satisfied -- and it costs
    // exactly the detail such a PNG usually carries: a rendered plot, a
    // toolpath projection, a chart, a screenshot of small type. JPEG's 8x8
    // blocks ring around one-pixel strokes, and in a benchmark run an agent
    // that had correctly projected a G-code file into a line drawing then read
    // glyphs out of it that were not there. Lossy re-encoding is a price worth
    // paying to get under a cap, never something to do to an image already
    // under it. The refusals below still apply: passing the bytes through must
    // not also skip the checks that keep an image from wedging the thread.
    const losslessPng = originalMime === 'image/png' && longest <= MAX_IMAGE_LONGEST_SIDE && sourceBytes.byteLength <= MAX_MODEL_IMAGE_BYTES;

    // First reduce JPEG quality, then dimensions. Screenshots and slide sheets
    // can be visually simple yet very large as PNG; transcoding anything that
    // misses either cap prevents a sub-1600px PNG (the exact reported failure)
    // from bypassing the byte budget.
    const qualities = [84, 76, 68, 58];
    for (let sizeAttempt = 0; !losslessPng && sizeAttempt < 5; sizeAttempt++) {
        const canvas = createCanvas(finalW, finalH);
        const context = canvas.getContext('2d');
        context.fillStyle = '#ffffff';
        context.fillRect(0, 0, finalW, finalH);
        context.drawImage(image, 0, 0, finalW, finalH);

        for (const quality of qualities) {
            bytes = await canvas.encode('jpeg', quality);
            if (bytes.byteLength <= MAX_MODEL_IMAGE_BYTES) break;
        }
        if (bytes.byteLength <= MAX_MODEL_IMAGE_BYTES) break;

        const nextLongest = Math.max(320, Math.round(Math.max(finalW, finalH) * 0.78));
        scale = Math.min(1, nextLongest / longest);
        finalW = Math.max(1, Math.round(origW * scale));
        finalH = Math.max(1, Math.round(origH * scale));
    }

    if (losslessPng) bytes = sourceBytes;
    const finalMime = losslessPng ? 'image/png' : 'image/jpeg';
    const sizeKB = (bytes.byteLength / 1024).toFixed(1);
    const resized = finalW !== origW || finalH !== origH || originalMime !== finalMime;
    const resizeNote = resized ? ` (optimized from ${origW}×${origH} ${originalMime} for context budget)` : '';
    const descriptor = `Image ${resolved}: ${finalW}×${finalH}, ${finalMime}, ${sizeKB}KB${resizeNote}.`;

    // Two ways an inlined image poisons a thread instead of helping it, both
    // observed in a benchmark run where a single Read of a 710KB PNG on a
    // text-only model ended the task: the provider 502s on every subsequent
    // request, and nothing downstream can undo it because the payload is one
    // atomic tool-result part. Refuse up front in both cases and hand the agent
    // a sentence it can act on -- an unreadable image it knows about beats a
    // wedged conversation it doesn't.
    const refuse = (reason: string) => ({ content: `${descriptor}\n${reason}` });

    if (!modelCanSeeImages()) {
        return refuse(
            'NOT LOADED: the model running this turn has no vision capability (or its ' +
                'capabilities could not be determined), so this image cannot enter the ' +
                'conversation -- inlining it would send raw base64 as text and break the ' +
                'thread. Work with the file programmatically instead (parse/inspect it with ' +
                'Bash), or switch to a vision-capable model. If this model does support ' +
                'images, set a vision capability override for it in Settings.'
        );
    }

    if (bytes.byteLength > MAX_MODEL_IMAGE_BYTES) {
        const capKB = (MAX_MODEL_IMAGE_BYTES / 1024).toFixed(0);
        return refuse(
            `NOT LOADED: could not be reduced below the ${capKB}KB per-image context cap. ` +
                'Crop it into smaller regions and Read only the region needed for the current decision.'
        );
    }

    return {
        content: descriptor,
        is_image: true,
        image_base64: bytes.toString('base64'),
        mime_type: finalMime,
        width: finalW || undefined,
        height: finalH || undefined,
    };
}

/** Minimal single-quote shell escaping for paths. */
