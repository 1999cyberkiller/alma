/**
 * `astra-app herdr --computer <name>`: coding work handed from a conversation to
 * herdr on another of the user's computers — the one the Herdr sidebar
 * already reaches (remembered computers, LAN direct or through the relay).
 *
 * Those computers and their tunnels belong to the native desktop app, not
 * to this server, so the server asks the app over the host socket it
 * already keeps open (/ws/iab-host, iab-native-host.ts) with two ops of
 * its own (desktop-native/internal/app/hc_computers.go):
 *
 *   GET  /api/herdr/computers                → herdr-computers
 *   *    /api/herdr/computers/<id>/<rest>    → herdr-remote, /api/herdr/<rest> there
 *
 * The other computer's Alma answers its own /api/herdr/* routes, so
 * `workspaces`, `new`, `send` and `answer` work there unchanged.
 */
import type { Application, Request, Response } from 'express';

export interface ComputerHost {
    isConnected(): boolean;
    request(op: string, body: unknown): Promise<{ status: number; body: unknown }>;
}

export interface Computer {
    id: string;
    label: string;
    /** The tunnel's state: idle (not dialled yet), connecting, ready, closed, error. */
    state: string;
}

const NO_APP = {
    error: {
        code: 'computers_unavailable',
        message: "other computers are reached through the Alma desktop app, which isn't connected to this server",
    },
};

const HOST_ID = /^[a-f0-9]{16}$/;

/** A computer by id, then name, then the one name that contains it. */
export function findComputer(all: Computer[], query: string): Computer | undefined {
    const q = query.trim();
    if (!q) return undefined;
    const lower = q.toLowerCase();
    return (
        all.find(c => c.id === q) ??
        all.find(c => c.label.toLowerCase() === lower) ??
        (() => {
            const partial = all.filter(c => c.label.toLowerCase().includes(lower));
            return partial.length === 1 ? partial[0] : undefined;
        })()
    );
}

/**
 * The body sent on to the other computer: this conversation's thread and
 * message ids mean nothing there (a chat there is not followed from here,
 * and the user's files here are not on that disk).
 */
export function remoteBody(body: unknown): unknown {
    if (!body || typeof body !== 'object' || Array.isArray(body)) return body;
    const { thread_id: _t, message_id: _m, ...rest } = body as Record<string, unknown>;
    return rest;
}

export function registerHerdrComputerRoutes(app: Application, host: ComputerHost): void {
    app.get('/api/herdr/computers', async (_req: Request, res: Response) => {
        if (!host.isConnected()) return res.status(503).json(NO_APP);
        const r = await host.request('herdr-computers', {});
        res.status(r.status).json(r.body);
    });

    app.all(/^\/api\/herdr\/computers\/([a-f0-9]{16})\/(.+)$/, async (req: Request, res: Response) => {
        const m = /^\/api\/herdr\/computers\/([a-f0-9]{16})\/([^?]+)(\?.*)?$/.exec(req.originalUrl);
        if (!m || !HOST_ID.test(m[1])) return res.status(404).json({ error: { code: 'not_found', message: 'unknown computer path' } });
        if (!host.isConnected()) return res.status(503).json(NO_APP);
        const r = await host.request('herdr-remote', {
            host: m[1],
            method: req.method,
            path: `/api/herdr/${m[2]}${m[3] ?? ''}`,
            body: req.method === 'GET' || req.method === 'HEAD' ? undefined : remoteBody(req.body),
        });
        res.status(r.status).json(r.body);
    });
}
