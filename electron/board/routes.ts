/** The boards' REST routes (docs/board.md); the rules are in board.ts. */
import fs from 'fs';
import path from 'path';
import { createRequire } from 'module';
import express, { type Application, type Request, type Response } from 'express';
import { HerdrRpcError } from '../herdr/client';
import { ATTACH_MAX_BYTES, BoardError, type BoardService } from './board';

/** The upload route reads its own raw bytes: server.ts keeps express.json off this path. */
export const BOARD_UPLOAD_PATH = '/api/boards/attachments';
const THUMB_SIZES = [256, 512, 1024];

type CanvasLib = typeof import('@napi-rs/canvas');
let canvasLib: CanvasLib | null | undefined;
function canvas(): CanvasLib | null {
    if (canvasLib === undefined) {
        try {
            canvasLib = createRequire(import.meta.url)('@napi-rs/canvas') as CanvasLib;
        } catch {
            canvasLib = null;
        }
    }
    return canvasLib;
}

/** A JPEG of `file` at most `size` px on its long side, kept at `out`; null when it can't be drawn (the client gets the file itself). */
async function thumbnail(file: string, out: string, size: number): Promise<string | null> {
    try {
        if (fs.existsSync(out) && fs.statSync(out).mtimeMs >= fs.statSync(file).mtimeMs) return out;
        const lib = canvas();
        if (!lib) return null;
        const img = await lib.loadImage(await fs.promises.readFile(file));
        const scale = Math.min(1, size / Math.max(img.width, img.height));
        const w = Math.max(1, Math.round(img.width * scale));
        const h = Math.max(1, Math.round(img.height * scale));
        const c = lib.createCanvas(w, h);
        const ctx = c.getContext('2d');
        ctx.fillStyle = '#ffffff';
        ctx.fillRect(0, 0, w, h);
        ctx.drawImage(img, 0, 0, w, h);
        await fs.promises.mkdir(path.dirname(out), { recursive: true });
        await fs.promises.writeFile(out, await c.encode('jpeg', 82));
        return out;
    } catch {
        return null;
    }
}

type Handler = (req: Request) => unknown | Promise<unknown>;

function send(res: Response, run: () => unknown | Promise<unknown>): void {
    Promise.resolve()
        .then(run)
        .then(body => res.json(body))
        .catch(err => {
            if (err instanceof BoardError) return res.status(err.status).json({ error: { code: err.code, message: err.message } });
            if (err instanceof HerdrRpcError) return res.status(err.code === 'herdr_unavailable' ? 502 : 200).json({ error: { code: err.code, message: err.message } });
            console.warn('[board]', err);
            res.status(500).json({ error: { code: 'internal', message: err instanceof Error ? err.message : String(err) } });
        });
}

const body = (req: Request) => ((req.body && typeof req.body === 'object' ? req.body : {}) as Record<string, unknown>);
/** The conversation a CLI call came from (ALMA_THREAD_ID): the personal agent follows the chats its own turns start. */
const from = (req: Request) => {
    const t = body(req).thread_id;
    return typeof t === 'string' && t.trim() ? { threadId: t.trim() } : undefined;
};

export function registerBoardRoutes(app: Application, boards: BoardService): void {
    const route = (method: 'get' | 'post' | 'patch' | 'delete', path: string, handler: Handler) =>
        app[method](path, (req: Request, res: Response) => send(res, () => handler(req)));

    // A file for a card, as raw bytes (?name= its file name): `{ attachment }`, claimed by a card's `attach: [id]`.
    app.post(BOARD_UPLOAD_PATH, express.raw({ type: () => true, limit: ATTACH_MAX_BYTES }), (req: Request, res: Response) =>
        send(res, () => {
            const data = Buffer.isBuffer(req.body) ? req.body : Buffer.alloc(0);
            const name = typeof req.query.name === 'string' ? req.query.name : req.get('x-file-name') ? decodeURIComponent(req.get('x-file-name')!) : undefined;
            return { attachment: boards.stageAttachment(name, data, req.get('content-type') ?? undefined) };
        })
    );
    // Files live under the data dir, which is often a dot folder (~/.config/astra-app): send asks for dotfiles: 'allow'
    // or it answers 404 for every one.
    const SEND_OPTS = { dotfiles: 'allow' as const };
    // A card's file (?thumb=256|512|1024: a JPEG of an image that size, else the file itself).
    app.get('/api/boards/cards/:cardId/attachments/:attachmentId', async (req: Request, res: Response) => {
        try {
            const a = boards.attachment(req.params.cardId, req.params.attachmentId);
            const want = Number(req.query.thumb);
            if (a.kind === 'image' && want) {
                const size = THUMB_SIZES.find(s => s >= want) ?? THUMB_SIZES[THUMB_SIZES.length - 1];
                const out = boards.thumbPath(req.params.cardId, a.id, size);
                const thumb = out ? await thumbnail(a.path, out, size) : null;
                if (thumb) {
                    res.setHeader('Cache-Control', 'private, max-age=86400');
                    return res.type('image/jpeg').sendFile(thumb, SEND_OPTS);
                }
            }
            res.setHeader('Content-Disposition', `inline; filename*=UTF-8''${encodeURIComponent(a.name)}`);
            if (a.mime) res.type(a.mime);
            res.sendFile(a.path, SEND_OPTS);
        } catch (err) {
            if (err instanceof BoardError) return res.status(err.status).json({ error: { code: err.code, message: err.message } });
            res.status(500).json({ error: { code: 'internal', message: err instanceof Error ? err.message : String(err) } });
        }
    });
    // Card routes first: `/api/boards/cards/…` is not a board called "cards".
    route('patch', '/api/boards/cards/:cardId', req => boards.updateCard(req.params.cardId, body(req), from(req)));
    route('delete', '/api/boards/cards/:cardId', req => {
        boards.deleteCard(req.params.cardId);
        return { ok: true };
    });
    route('post', '/api/boards/cards/:cardId/run', req => boards.runCard(req.params.cardId, body(req), from(req)));
    route('post', '/api/boards/cards/:cardId/send', req => boards.sendCard(req.params.cardId, body(req), from(req)));
    route('post', '/api/boards/cards/:cardId/issue', req => boards.createIssue(req.params.cardId));
    route('post', '/api/boards/cards/:cardId/item', req => boards.addToProject(req.params.cardId));
    route('get', '/api/boards/cards/:cardId', req => boards.cardWithBoard(req.params.cardId));
    // The card a herdr chat works on (its pane id): `{ card: null, board: null }` for a chat no card started.
    route('get', '/api/boards/by-pane/:paneId', req => boards.byPane(req.params.paneId));

    route('get', '/api/boards', () => ({ boards: boards.list() }));
    route('post', '/api/boards', req => ({ board: boards.createBoard(body(req)) }));
    route('get', '/api/boards/:boardId', req => boards.get(req.params.boardId));
    route('patch', '/api/boards/:boardId', req => ({ board: boards.updateBoard(req.params.boardId, body(req)) }));
    route('delete', '/api/boards/:boardId', req => {
        boards.deleteBoard(req.params.boardId);
        return { ok: true };
    });
    route('post', '/api/boards/:boardId/cards', req => boards.addCard(req.params.boardId, body(req), from(req)));
    // Every agent chat no card holds becomes a card here; a chat is sent to word them (docs/board.md).
    route('post', '/api/boards/:boardId/gather', req => boards.gather(req.params.boardId, from(req)));
    route('post', '/api/boards/:boardId/issues/sync', async req => ({ board: await boards.syncIssues(req.params.boardId) }));
    route('get', '/api/boards/:boardId/projects', req => boards.listProjects(req.params.boardId, req.query.owner));
    route('post', '/api/boards/:boardId/project/sync', async req => ({ board: await boards.syncWithProject(req.params.boardId) }));
}
