// go-bridge(b88): GET /api/herdr/info and /api/herdr/workspaces, PUT and
// DELETE /api/herdr/live-activity, POST /api/herdr/task, /follow, /answer
// and /restart-agent (server-go/PLAN.md "B88"). The Go server runs the
// routes: their checks, the task's steps (sendTask), the answer's keys
// (parsePrompt, answerSteps), the restart's sequence (restartAgent) and the
// answers. What stays here is the herdr service's own state, one op each:
//
// state {snapshot?, followed?, host?} → {online, why, snapshot?, followed?, host?}
// snapshot → {snapshot}               the hub's snapshot, as JSON text
// call {method, params, timeoutMs}    one hub call (svc.call) →
//          {result?} (JSON text; absent for undefined) or
//          {error: {rpc, code, message, text}}: rpc for a HerdrRpcError,
//          message is err.message, text is String(err)
// kick                                svc.hub.kick()
// restarting {pane, on}               svc.restarting add (on) or delete: a restart Go runs
// watch {watch} / unwatch {pane}      the followed chats (watch: the six strings,
//          and nudgeMs, maxNudges, projectId when the follow gave them)
// follower {thread} → {stops, follower}  (follower null for an empty thread)
// attachments {thread, message?} → {has:false} | {has:true, attachments} | {has:true, error}
// activity {token, environment} / activity-off {token?}
// setup {action: state|install|start} → {has:false} | {has:true, ok?, online, state}
//          Herdr Core's setup (B100); state is setup.state() as JSON text,
//          ok is install()+waitOnline() or ensureOnline()
// windows → {rows}                    open-url's window list (null without the helper or on an error)
// chrome-open {url} → {connected:false} | {connected:true, tabId} | {error}
// local-panes → {panes: [{pane, cwd}]}  svc.localPaneCwds() (herdr/prs.go)
// local-cwd {pane} → {cwd}            svc.localCwdOf(pane): null for a remote or unknown pane
//
// Every op answers {found:false} before the herdr routes are registered
// (Go then defers), else {found:true, ...}.

import type express from 'express';
import { chromeOpenHere, herdrB88ForGo, type HerdrB88Ops } from './herdr';
import { HerdrRpcError } from './herdr/client';

const asRecord = (v: unknown): Record<string, unknown> => (v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : {});

const message = (err: unknown) => (err instanceof Error ? err.message : String(err));

export function registerB88GoBridge(
    app: express.Express,
    authorized: (req: express.Request) => boolean,
    ops: () => HerdrB88Ops | null = herdrB88ForGo
): void {
    app.post('/__alma_go/herdr/b88', async (req, res) => {
        if (!authorized(req)) return res.status(403).end();
        const b = asRecord(req.body);
        const svc = ops();
        if (!svc) return res.json({ found: false });
        const bad = () => res.status(400).json({ error: 'bad bridge request' });
        switch (b.op) {
            case 'state': {
                const out: Record<string, unknown> = { found: true, online: svc.online(), why: svc.whyOffline() };
                if (b.snapshot === true) out.snapshot = JSON.stringify(svc.snapshot() ?? null);
                if (b.followed === true) out.followed = svc.followed();
                if (b.host === true) out.host = svc.host();
                return res.json(out);
            }
            case 'snapshot':
                return res.json({ found: true, snapshot: JSON.stringify(svc.snapshot() ?? null) });
            case 'call': {
                if (typeof b.method !== 'string' || !b.method) return bad();
                const timeout = typeof b.timeoutMs === 'number' ? b.timeoutMs : undefined;
                try {
                    const result = await svc.call(b.method, b.params, timeout);
                    return res.json({ found: true, ...(result === undefined ? {} : { result: JSON.stringify(result) }) });
                } catch (err) {
                    const rpc = err instanceof HerdrRpcError;
                    return res.json({
                        found: true,
                        error: { rpc, code: rpc ? err.code : null, message: message(err), text: String(err) },
                    });
                }
            }
            case 'kick':
                svc.kick();
                return res.json({ found: true });
            case 'restarting':
                if (typeof b.pane !== 'string' || typeof b.on !== 'boolean') return bad();
                svc.restarting(b.pane, b.on);
                return res.json({ found: true });
            case 'watch': {
                const w = asRecord(b.watch);
                const keys = ['paneId', 'threadId', 'task', 'workspace', 'workspaceId', 'agent'] as const;
                if (!keys.every(k => typeof w[k] === 'string')) return bad();
                // followOptions' (`astra-app herdr follow --nudge-after/--max-nudges/--project`), when given.
                const opts: { nudgeMs?: number; maxNudges?: number; projectId?: string } = {};
                for (const k of ['nudgeMs', 'maxNudges'] as const) {
                    if (w[k] === undefined) continue;
                    if (typeof w[k] !== 'number') return bad();
                    opts[k] = w[k] as number;
                }
                if (w.projectId !== undefined) {
                    if (typeof w.projectId !== 'string') return bad();
                    opts.projectId = w.projectId as string;
                }
                svc.watch({
                    paneId: w.paneId as string,
                    threadId: w.threadId as string,
                    task: w.task as string,
                    workspace: w.workspace as string,
                    workspaceId: w.workspaceId as string,
                    agent: w.agent as string,
                    ...opts,
                });
                return res.json({ found: true });
            }
            case 'unwatch':
                if (typeof b.pane !== 'string') return bad();
                svc.unwatch(b.pane);
                return res.json({ found: true });
            case 'follower':
                if (typeof b.thread !== 'string') return bad();
                return res.json({ found: true, stops: svc.follows(), follower: b.thread ? svc.followerOf(b.thread) : null });
            case 'attachments': {
                if (typeof b.thread !== 'string' || (b.message !== undefined && typeof b.message !== 'string')) return bad();
                if (!svc.turnAttachments) return res.json({ found: true, has: false });
                try {
                    return res.json({ found: true, has: true, attachments: await svc.turnAttachments(b.thread, b.message) });
                } catch (err) {
                    return res.json({ found: true, has: true, error: message(err) });
                }
            }
            case 'activity':
                if (typeof b.token !== 'string' || (b.environment !== 'development' && b.environment !== 'production')) return bad();
                svc.registerActivity(b.token, b.environment);
                return res.json({ found: true });
            case 'activity-off':
                if (b.token !== undefined && typeof b.token !== 'string') return bad();
                svc.unregisterActivity(b.token);
                return res.json({ found: true });
            case 'setup': {
                if (b.action !== 'state' && b.action !== 'install' && b.action !== 'start') return bad();
                const setup = svc.setup;
                if (!setup) return res.json({ found: true, has: false });
                const out: Record<string, unknown> = { found: true, has: true };
                if (b.action === 'install') out.ok = await setup.install();
                if (b.action === 'start') out.ok = await setup.start();
                out.online = svc.online();
                out.state = JSON.stringify(setup.state());
                return res.json(out);
            }
            case 'windows': {
                const rows = await svc.windows().catch(() => null);
                return res.json({ found: true, rows: rows ?? null });
            }
            case 'local-panes':
                return res.json({ found: true, panes: svc.localPanes() });
            case 'local-cwd':
                if (typeof b.pane !== 'string') return bad();
                return res.json({ found: true, cwd: svc.localCwdOf(b.pane) });
            case 'chrome-open': {
                if (typeof b.url !== 'string') return bad();
                try {
                    const opened = await svc.chromeOpen(b.url);
                    return res.json(opened ? { found: true, connected: true, tabId: opened.tabId } : { found: true, connected: false });
                } catch (err) {
                    return res.json({ found: true, error: message(err) });
                }
            }
        }
        return bad();
    });
}

/**
 * go-bridge(turn-attachments): recordTurnAttachments for herdr on Go
 * (server-go g142_herdrattach.go), where Node's herdr service, which the
 * attachments op asks, is not running. Go reuses the paths a message's
 * metadata already records; a file still to be saved comes here.
 */
export function registerTurnAttachmentsGoBridge(
    app: express.Express,
    authorized: (req: express.Request) => boolean,
    record: (threadId: string, messageId?: string) => Promise<unknown>
): void {
    app.post('/__alma_go/turn-attachments', async (req, res) => {
        if (!authorized(req)) return res.status(403).end();
        const b = asRecord(req.body);
        if (typeof b.thread !== 'string' || (b.message !== undefined && typeof b.message !== 'string')) {
            return res.status(400).json({ error: 'bad bridge request' });
        }
        try {
            return res.json({ attachments: await record(b.thread, b.message) });
        } catch (err) {
            return res.json({ error: message(err) });
        }
    });
}

/**
 * go-bridge(herdr-chrome-open): open-url's chromeOpen for herdr on Go
 * (server-go g147_herdrhooks.go), where Node's herdr service, which the
 * chrome-open op asks, is not running. The tab is opened here, where
 * chrome-live keeps the tabs /ws/chrome shows.
 * {url} → {connected:false} | {connected:true, tabId} | {error}
 */
export function registerHerdrChromeOpenGoBridge(
    app: express.Express,
    authorized: (req: express.Request) => boolean,
    open: (url: string) => Promise<{ tabId: unknown } | null> = chromeOpenHere
): void {
    app.post('/__alma_go/herdr-chrome-open', async (req, res) => {
        if (!authorized(req)) return res.status(403).end();
        const b = asRecord(req.body);
        if (typeof b.url !== 'string') return res.status(400).json({ error: 'bad bridge request' });
        try {
            const opened = await open(b.url);
            return res.json(opened ? { connected: true, tabId: opened.tabId } : { connected: false });
        } catch (err) {
            return res.json({ error: message(err) });
        }
    });
}
