#!/usr/bin/env node
/**
 * Alma Computer Use — MCP server.
 *
 * Bridges the Swift helper daemon (`AlmaComputerUse`) to MCP, exposing the
 * nine Codex-compatible verbs as MCP tools so that every action response
 * can include a fresh window screenshot as an image content block. This
 * is the piece Codex has that the `astra-app cu …` Bash path can't replicate
 * (Bash output is text-only).
 *
 * Each action tool (click, drag, type_text, press_key, perform_secondary_action,
 * scroll, set_value) that targets a known app automatically takes a
 * post-action screenshot of the target window and returns both the text
 * status and the image. Read-only tools (list_apps, get_app_state) return
 * what their Swift counterparts already produce.
 *
 * Transport: MCP stdio. Spawned by Alma's mcp-client.ts via the config in
 * ~/.config/astra-app/mcp.json.
 *
 * Runtime: bundled to bin/alma-computer-use-mcp.mjs by
 * scripts/build-computer-use-mcp.ts. External deps (Node stdlib,
 * @modelcontextprotocol/sdk) are inlined at build time, so the resulting
 * .mjs needs only a `node` binary to run.
 */
import { McpServer } from '@modelcontextprotocol/sdk/server/mcp.js';
import { StdioServerTransport } from '@modelcontextprotocol/sdk/server/stdio.js';
import { z } from 'zod';
import {
    normalizeMouseButton,
    normalizeDirection,
    normalizeKeyChord,
    renderAppStateText,
    PlaybookOnce,
    type SkyMouseButton,
    type SkyDirection,
    type SkySelectionType,
} from './sky-compat';
import { almaConfigDir, computerUseSocketDir } from '../tools/appDirs';
import { spawn, type ChildProcess } from 'node:child_process';
import { createConnection, type Socket } from 'node:net';
import { existsSync, mkdirSync } from 'node:fs';
import { randomBytes, createHash } from 'node:crypto';
import * as path from 'node:path';
import * as os from 'node:os';

// Per-app playbooks — inlined at build time via esbuild's `.md` text loader.
// Matches Codex's AppInstructions/*.md bundled with the plugin.
// When `get_app_state` targets a bundle that has a playbook, we prepend the
// markdown as a text content block so the model gets app-specific guidance
// without having to `Read` the file separately.
import appleMusicPlaybook from '../skills/bundled/computer-use/playbooks/AppleMusic.md';
import spotifyPlaybook from '../skills/bundled/computer-use/playbooks/Spotify.md';
import notionPlaybook from '../skills/bundled/computer-use/playbooks/Notion.md';
import clockPlaybook from '../skills/bundled/computer-use/playbooks/Clock.md';
import numbersPlaybook from '../skills/bundled/computer-use/playbooks/Numbers.md';
import neteasePlaybook from '../skills/bundled/computer-use/playbooks/NetEaseMusic.md';
import iphoneMirroringPlaybook from '../skills/bundled/computer-use/playbooks/IPhoneMirroring.md';

const PLAYBOOKS: Record<string, string> = {
    'com.apple.Music': appleMusicPlaybook,
    'com.spotify.client': spotifyPlaybook,
    'notion.id': notionPlaybook,
    'com.apple.clock': clockPlaybook,
    'com.apple.iWork.Numbers': numbersPlaybook,
    'com.netease.163music': neteasePlaybook,
    'com.apple.ScreenContinuity': iphoneMirroringPlaybook,
};

function playbookFor(bundle: string | undefined): string | null {
    if (!bundle) return null;
    return PLAYBOOKS[bundle] ?? null;
}

// --------------------------------------------------------------------------
// Approval gate (P10) + action log (P11)
// --------------------------------------------------------------------------

const ALMA_API = process.env.ALMA_API_URL || 'http://localhost:24001';

interface ApprovalResult {
    approved: boolean;
    strictMode: boolean;
    autoApproved?: boolean;
}

async function checkApproval(bundle: string | undefined, appName?: string): Promise<ApprovalResult> {
    if (!bundle) return { approved: true, strictMode: false };
    try {
        const url = new URL(`${ALMA_API}/api/computer-use/check_approval`);
        url.searchParams.set('bundle', bundle);
        if (appName) url.searchParams.set('app_name', appName);
        const res = await fetch(url.toString());
        if (!res.ok) return { approved: true, strictMode: false };
        const body = (await res.json()) as { approved?: boolean; strict_mode?: boolean; auto_approved?: boolean };
        return {
            approved: body.approved === true,
            strictMode: body.strict_mode === true,
            autoApproved: body.auto_approved === true,
        };
    } catch {
        // Alma API unreachable — fall open; AX permissions remain the
        // outer line of defence.
        return { approved: true, strictMode: false };
    }
}

/**
 * Tell Alma to show/refresh the Computer-Use PIP for this action.
 *
 * Read-only introspection (list/snap/permissions) deliberately does not call
 * this — only actions that actually drive the machine put a panel on screen.
 */
async function notePipActivity(entry: { toolName: string; bundle?: string; pid?: number }): Promise<void> {
    try {
        await fetch(`${ALMA_API}/api/pip/computer-use-activity`, {
            method: 'POST',
            headers: { 'content-type': 'application/json' },
            body: JSON.stringify({ tool_name: entry.toolName, bundle: entry.bundle, pid: entry.pid }),
        });
    } catch {
        // The PIP is a nicety — never let it affect the action.
    }
}

/**
 * A user-facing warning when focus-steal prevention is not active, or null when
 * all is well. Cached briefly — this runs on every action.
 */
let focusGuardChecked = 0;
let focusGuardWarned = false;
async function focusGuardWarning(): Promise<string | null> {
    const now = Date.now();
    if (now - focusGuardChecked < 30_000) {
        return focusGuardWarned ? FOCUS_GUARD_WARNING : null;
    }
    focusGuardChecked = now;
    try {
        const res = await fetch(`${ALMA_API}/api/computer-use/permissions`);
        const body = (await res.json()) as { focus_guard?: { arm_failures?: number } };
        focusGuardWarned = (body.focus_guard?.arm_failures ?? 0) > 0;
    } catch {
        focusGuardWarned = false;
    }
    return focusGuardWarned ? FOCUS_GUARD_WARNING : null;
}

const FOCUS_GUARD_WARNING =
    'WARNING: focus-steal protection is not active on this Mac, so this action may have pulled the ' +
    "user's frontmost window or keyboard focus away from what they were doing. Tell the user, and ask them to " +
    're-grant Accessibility for the Alma Computer Use helper in Settings → Computer Use (macOS resets that grant for each new build).';

async function logAction(entry: { toolName: string; bundleId?: string; pid?: number; args: unknown; durationMs: number; errorCode?: string }): Promise<void> {
    try {
        await fetch(`${ALMA_API}/api/computer-use/action_log`, {
            method: 'POST',
            headers: { 'content-type': 'application/json' },
            body: JSON.stringify({
                tool_name: entry.toolName,
                bundle_id: entry.bundleId,
                pid: entry.pid,
                args: entry.args,
                duration_ms: entry.durationMs,
                error_code: entry.errorCode,
            }),
        });
    } catch {
        /* never throw from the log path */
    }
}

/** Envelope for approval check + timing that every mutating tool wraps around its body. */
async function gated<Args extends { bundle?: string; pid?: number }>(
    toolName: string,
    args: Args,
    inner: () => Promise<{ content: CUContentPart[] }>
): Promise<{ content: CUContentPart[] }> {
    const approval = await checkApproval(args.bundle);
    if (!approval.approved) {
        return {
            content: [
                textBlock(
                    `Alma has not yet been approved to drive ${args.bundle}. ` +
                        `Ask the user to open Settings → Computer Use and approve "${args.bundle}", then retry. ` +
                        `(Strict-approval mode is currently on.)`
                ),
            ],
        };
    }
    // Open (and keep alive) the Picture-in-Picture mirror for this session.
    // This MCP server talks to the Swift daemon over its Unix socket, NOT through
    // Alma's Express routes — so a middleware there never sees real agent
    // activity. This is the only choke point every mutating action passes.
    void notePipActivity({ toolName, bundle: args.bundle, pid: args.pid });
    const t0 = Date.now();
    try {
        const r = await inner();
        void logAction({ toolName, bundleId: args.bundle, pid: args.pid, args, durationMs: Date.now() - t0 });
        // If the focus guard could not arm, this action may have pulled the
        // user's frontmost window away. Say so in the result: the model is the
        // only thing that can tell the user why their focus jumped, and silence
        // here is what made this feel like the tool randomly hijacking the Mac.
        const warning = await focusGuardWarning();
        if (warning) return { content: [...r.content, textBlock(warning)] };
        return r;
    } catch (e) {
        void logAction({
            toolName,
            bundleId: args.bundle,
            pid: args.pid,
            args,
            durationMs: Date.now() - t0,
            errorCode: e instanceof Error ? e.message : String(e),
        });
        throw e;
    }
}

// --------------------------------------------------------------------------
// Helper binary resolution — mirrors computerUseManager.ts but runs
// standalone (no Electron `app` module available here). ALMA_CU_HELPER can
// override for packaged builds.
// --------------------------------------------------------------------------

function resolveHelperBinary(): string | null {
    const override = process.env.ALMA_CU_HELPER;
    if (override && existsSync(override)) return override;

    const candidates: string[] = [];
    const rel = path.join('Alma Computer Use.app', 'Contents', 'MacOS', 'AlmaComputerUse');

    // Packaged app (electron-builder copies to Contents/Resources/...)
    const resources = process.env.ALMA_RESOURCES_PATH;
    if (resources) {
        candidates.push(path.join(resources, rel));
    }

    // Walk up from the bundled script location (packaged app and dev).
    try {
        const self = process.argv[1] || '';
        if (self) {
            const dir = path.dirname(path.resolve(self));
            // Packaged: script in Contents/Resources/cli, helper at Contents/Resources/<rel>
            candidates.push(path.join(dir, '..', rel));
            candidates.push(path.join(dir, '..', 'computer-use', rel));
            candidates.push(path.join(dir, '..', '..', 'computer-use', rel));
            candidates.push(path.join(dir, '..', '..', '..', 'computer-use', rel));
        }
    } catch {
        /* ignore */
    }

    for (const p of candidates) {
        if (existsSync(p)) return p;
    }
    return null;
}

function defaultSocketPath(): string {
    // No mkdir here: the client is built at module load, and creating a
    // macOS-shaped folder in $HOME on Linux was alma-releases#122.
    // spawnDaemon creates the folder.
    const base = computerUseSocketDir(process.platform, os.homedir(), () => almaConfigDir(process.platform, os.homedir(), process.env));
    // Must match computerUseManager.defaultSocketPath(): one socket per helper
    // binary, so an installed app and a dev build never share a daemon. They
    // declare the same bundle identifier but carry different signatures, and a
    // grant belongs to the signature — talking to the wrong one is how the
    // installed app ended up with permissions it could never obtain.
    const helper = resolveHelperBinary();
    if (!helper) return path.join(base, 'computer-use.sock');
    const tag = createHash('sha1').update(helper).digest('hex').slice(0, 8);
    return path.join(base, `computer-use-${tag}.sock`);
}

// --------------------------------------------------------------------------
// Unix-socket JSON-RPC client for the Swift daemon.
// Structure mirrors computerUseManager.ts but simplified — we spawn the
// daemon on demand, keep one connection, and run synchronous call/response
// cycles.
// --------------------------------------------------------------------------

interface CUResponse {
    id: string;
    ok: boolean;
    data?: unknown;
    error?: { code: string; message: string; hint?: string };
}

class DaemonClient {
    private sock: Socket | null = null;
    private child: ChildProcess | null = null;
    private readBuffer = Buffer.alloc(0);
    private pending = new Map<string, { resolve: (v: unknown) => void; reject: (e: Error) => void; timer: NodeJS.Timeout }>();
    private connecting: Promise<void> | null = null;
    private socketPath = defaultSocketPath();

    async call(cmd: string, args: Record<string, unknown> = {}, timeoutMs = 20_000): Promise<unknown> {
        await this.ensureConnected();
        return new Promise((resolve, reject) => {
            const id = randomBytes(8).toString('hex');
            const timer = setTimeout(() => {
                this.pending.delete(id);
                reject(new Error(`computer-use ${cmd} timed out after ${timeoutMs}ms`));
            }, timeoutMs);
            this.pending.set(id, { resolve, reject, timer });
            const payload = JSON.stringify({ id, cmd, args }) + '\n';
            try {
                this.sock!.write(payload);
            } catch (err) {
                clearTimeout(timer);
                this.pending.delete(id);
                reject(err as Error);
            }
        });
    }

    private async ensureConnected(): Promise<void> {
        if (this.sock && !this.sock.destroyed) return;
        if (this.connecting) return this.connecting;

        this.connecting = (async () => {
            // Try an existing daemon first — Alma's main process may have
            // already started one.
            try {
                await this.connectOnce();
                return;
            } catch {
                /* fall through to spawn */
            }

            const helper = resolveHelperBinary();
            if (!helper) {
                throw new Error('Alma Computer Use helper not found. Run `pnpm build:computer-use` or reinstall Alma.');
            }
            this.spawnDaemon(helper);

            const deadline = Date.now() + 4_000;
            let lastErr: unknown = null;
            while (Date.now() < deadline) {
                try {
                    await this.connectOnce();
                    return;
                } catch (e) {
                    lastErr = e;
                    await new Promise(r => setTimeout(r, 100));
                }
            }
            throw new Error(`Failed to connect to computer-use daemon at ${this.socketPath}: ${String(lastErr)}`);
        })().finally(() => {
            this.connecting = null;
        });

        return this.connecting;
    }

    private connectOnce(): Promise<void> {
        return new Promise((resolve, reject) => {
            const s = createConnection({ path: this.socketPath });
            const onError = (err: Error) => {
                s.removeAllListeners();
                s.destroy();
                reject(err);
            };
            s.once('error', onError);
            s.once('connect', () => {
                s.removeListener('error', onError);
                this.sock = s;
                this.wireSocket(s);
                resolve();
            });
        });
    }

    private wireSocket(s: Socket): void {
        s.on('data', chunk => {
            this.readBuffer = Buffer.concat([this.readBuffer, Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk)]);
            let nl = this.readBuffer.indexOf(0x0a);
            while (nl !== -1) {
                const line = this.readBuffer.subarray(0, nl);
                this.readBuffer = this.readBuffer.subarray(nl + 1);
                if (line.length) this.handleLine(line);
                nl = this.readBuffer.indexOf(0x0a);
            }
        });
        s.on('close', () => {
            this.sock = null;
            const err = new Error('computer-use daemon disconnected');
            for (const [id, p] of this.pending) {
                clearTimeout(p.timer);
                p.reject(err);
                this.pending.delete(id);
            }
        });
        s.on('error', () => {
            /* close follows */
        });
    }

    private handleLine(line: Buffer): void {
        let resp: CUResponse;
        try {
            resp = JSON.parse(line.toString('utf8')) as CUResponse;
        } catch {
            return;
        }
        const pending = this.pending.get(resp.id);
        if (!pending) return;
        clearTimeout(pending.timer);
        this.pending.delete(resp.id);
        if (resp.ok) pending.resolve(resp.data);
        else pending.reject(Object.assign(new Error(resp.error?.message || 'daemon error'), { code: resp.error?.code, hint: resp.error?.hint }));
    }

    private spawnDaemon(binary: string): void {
        try {
            mkdirSync(path.dirname(this.socketPath), { recursive: true });
            const child = spawn(
                binary, // Must match CU_DAEMON_IDLE_SECONDS in computerUseManager.ts: whichever
                // process starts the daemon sets its lifetime for both.
                ['daemon', '--socket', this.socketPath, '--idle-seconds', '900'],
                {
                    stdio: ['ignore', 'pipe', 'pipe'],
                    detached: false,
                }
            );
            // Mirror daemon stderr to ours so errors surface in Alma's MCP logs.
            child.stderr?.on('data', (buf: Buffer) => process.stderr.write(buf));
            child.on('exit', (code, sig) => {
                if (this.child === child) this.child = null;
                if (code !== 0 && code !== null) {
                    process.stderr.write(`[computer-use-mcp] daemon exited code=${code} sig=${sig}\n`);
                }
            });
            this.child = child;
        } catch (e) {
            throw new Error(`Failed to spawn computer-use daemon: ${String(e)}`);
        }
    }
}

// --------------------------------------------------------------------------
// Shared helpers
// --------------------------------------------------------------------------

const daemon = new DaemonClient();

type TargetRef = { bundle?: string; pid?: number; window_id?: number };

/**
 * Coerce the target-ref fields a caller supplied into something the daemon
 * will accept. Trims `pid: 0` and `window_id: 0` (common LLM
 * "I have no value" sentinels) back to `undefined`, and drops empty strings.
 */
function normalizeTarget(args: { bundle?: string; pid?: number; window_id?: number }): TargetRef {
    return {
        bundle: typeof args.bundle === 'string' && args.bundle.length > 0 ? args.bundle : undefined,
        pid: typeof args.pid === 'number' && args.pid > 0 ? Math.floor(args.pid) : undefined,
        window_id: typeof args.window_id === 'number' && args.window_id > 0 ? Math.floor(args.window_id) : undefined,
    };
}

/**
 * After a mutating action, take a fresh screenshot of the target app's
 * window and return it as an MCP image block. Failure-tolerant: if the
 * screenshot fails, we return just the text status with a note.
 */
async function screenshotTarget(
    target: TargetRef | null
): Promise<{ type: 'image'; data: string; mimeType: 'image/jpeg' } | { type: 'text'; text: string } | null> {
    if (!target || (!target.bundle && target.pid === undefined)) return null;
    try {
        const state = (await daemon.call(
            'get_app_state',
            {
                bundle: target.bundle,
                pid: target.pid,
                window_id: target.window_id,
                include_screenshot: true,
                interactive_only: true,
                depth: 0, // we only need the screenshot, skip the AX walk
                screenshot_max_width: 1280,
            },
            30_000
        )) as { screenshot?: { path: string; width: number; height: number } };
        const shotPath = state.screenshot?.path;
        if (!shotPath) return { type: 'text', text: 'Post-action screenshot unavailable.' };
        const buf = await (await import('node:fs/promises')).readFile(shotPath);
        return { type: 'image', data: buf.toString('base64'), mimeType: 'image/jpeg' };
    } catch (e) {
        return { type: 'text', text: `Post-action screenshot failed: ${e instanceof Error ? e.message : String(e)}` };
    }
}

// Discriminated-union content part matching the MCP spec. Keep types tight
// so the SDK's callback return-type inference is satisfied without casts.
type CUContentPart = { type: 'text'; text: string } | { type: 'image'; data: string; mimeType: string };

function textBlock(text: string): CUContentPart {
    return { type: 'text', text };
}

/** Build the MCP response content array: a text line + optional image. */
async function respond(summary: string, target: TargetRef | null): Promise<{ content: CUContentPart[] }> {
    const content: CUContentPart[] = [textBlock(summary)];
    const shot = await screenshotTarget(target);
    if (shot) {
        if (shot.type === 'image') content.push({ type: 'image', data: shot.data, mimeType: shot.mimeType });
        else content.push(textBlock(shot.text));
    }
    return { content };
}

// --------------------------------------------------------------------------
// MCP server + tools
// --------------------------------------------------------------------------

const server = new McpServer(
    { name: 'astra-app-computer-use', version: '1.0.0' },
    {
        instructions: [
            'Drive native macOS apps via the Accessibility API and CGEvent.',
            'Start every turn with `get_app_state <bundle|pid>` — it returns a',
            'screenshot + AX tree. Subsequent action tools automatically return',
            'a fresh post-action screenshot so you can see the effect.',
            'Prefer element refs (e.g. "e7") when the AX tree has them; fall',
            'back to pixel coordinates when elements is empty (Qt/custom apps).',
            "HARD RULE: never take the user's foreground app, key window, or cursor — not even momentarily,",
            'and never by bringing a window forward and putting it back. Every verb works on a background app; nothing here needs the foreground.',
            'Never activate, raise, or otherwise front an app on your own initiative. If an action reports it could not be delivered, tell the user — do not reach for the foreground to force it through.',
        ].join(' '),
    }
);

server.registerTool(
    'launch_app',
    {
        description:
            'Launch an app by bundle id WITHOUT bringing it to the foreground. ' +
            "The user's frontmost app stays put; the launched app opens in the background so Alma can drive it. " +
            'A running app is NEVER touched: there is no way to make this tool bring an app to the foreground, ' +
            "because Alma must never take the foreground away from the user. `activates` only reaches macOS's own " +
            'cold-launch flag, exactly as double-clicking an app would, and does nothing for an app already running. ' +
            '`get_app_state` auto-launches too, so you usually do not need to call this explicitly.',
        inputSchema: {
            bundle: z.string().describe('Bundle id, e.g. com.netease.163music.'),
            activates: z
                .boolean()
                .optional()
                .describe(
                    "macOS's own cold-launch activation flag, and only that. Default false. It has no effect on a running app, " +
                        'and nothing here can move the foreground away from the user — do not reach for it to make an action work.'
                ),
        },
    },
    async (args, _extra) => {
        return gated('launch_app', args, async () => {
            const res = await daemon.call('launch_app', { bundle: args.bundle, activates: args.activates ?? false });
            return { content: [textBlock(JSON.stringify(res, null, 2))] };
        });
    }
);

// Coerce a caller-supplied optional number into a positive integer, or
// fall back to `defaultVal`. Needed because some LLMs pass `0` / `null`
// for optional numeric fields instead of omitting them, which trips
// `.positive()` / `.min(1)` Zod constraints and turns a successful call
// into a `too_small` validation error the model then has to recover from.
const posIntOr = <T extends number | undefined>(v: unknown, defaultVal: T): number | T => {
    return typeof v === 'number' && Number.isFinite(v) && v > 0 ? Math.floor(v) : defaultVal;
};

server.registerTool(
    'list_apps',
    {
        description: 'List running apps plus any used in the last N days (default 14), with usage frequency. ' + 'Use this when picking which app to drive.',
        inputSchema: {
            days: z.number().int().max(90).optional().describe('Lookback window for recency (days). Default 14.'),
        },
    },
    async (args, _extra) => {
        const res = (await daemon.call('list_apps', { days: posIntOr(args.days, 14) })) as { apps: unknown[] };
        return { content: [textBlock(JSON.stringify(res, null, 2))] };
    }
);

const targetShape = {
    bundle: z.string().optional().describe('Bundle id (com.apple.Music). Either bundle or pid is required.'),
    pid: z.number().int().optional().describe('Process id. Either bundle or pid is required.'),
    window_id: z.number().int().optional().describe('Specific CGWindowID (optional).'),
};

server.registerTool(
    'get_app_state',
    {
        description:
            'Snapshot the target app: returns the AX tree + a window screenshot. ' +
            'Call this at the start of every turn before acting. On apps with no AX ' +
            'tree (Qt / custom-drawn) the elements list is empty but the screenshot is ' +
            'still captured so you can click by pixel. ' +
            'AUTO-LAUNCH: if `bundle` is given and the app is not running, it is ' +
            "launched in the BACKGROUND — the user's frontmost app stays put. " +
            'Pass `auto_launch: false` to disable.',
        inputSchema: {
            ...targetShape,
            depth: z.number().int().max(20).optional().describe('AX tree depth. Default 6.'),
            interactive_only: z.boolean().optional().describe('Limit to interactive elements. Default true.'),
            screenshot_max_width: z.number().int().optional().describe('Downsample width for the screenshot (default 1280).'),
            auto_launch: z.boolean().optional().describe('Auto-launch the app in the background if not running. Default true.'),
        },
    },
    async (args, _extra) => {
        const res = (await daemon.call(
            'get_app_state',
            {
                bundle: args.bundle,
                pid: posIntOr(args.pid, undefined),
                window_id: typeof args.window_id === 'number' && args.window_id > 0 ? args.window_id : undefined,
                depth: typeof args.depth === 'number' && args.depth >= 0 ? Math.floor(args.depth) : 6,
                interactive_only: args.interactive_only ?? true,
                include_screenshot: true,
                screenshot_max_width: posIntOr(args.screenshot_max_width, 1280),
                auto_launch: args.auto_launch ?? true,
            },
            30_000
        )) as {
            screenshot?: { path: string; width: number; height: number };
            screenshot_error?: string;
        } & Record<string, unknown>;

        const content: CUContentPart[] = [];

        // If we have a bundled playbook for this app, prepend it so the
        // model gets app-specific guidance every turn without having to
        // Read the file separately. Cheap token-wise (playbooks are ~1-3KB
        // each); huge reliability win for Music / Spotify / Notion / etc.
        const playbook = playbookFor(args.bundle ?? ((res as Record<string, unknown>).app as { bundle?: string } | undefined)?.bundle);
        if (playbook) {
            content.push(textBlock(`## App playbook (auto-injected)\n\n${playbook}`));
        }

        const body = { ...res };
        // Pull screenshot out of the JSON so the model gets it as a real image.
        delete body.screenshot;
        content.push(textBlock(JSON.stringify(body, null, 2)));
        if (res.screenshot?.path) {
            try {
                const buf = await (await import('node:fs/promises')).readFile(res.screenshot.path);
                content.push({ type: 'image', data: buf.toString('base64'), mimeType: 'image/jpeg' });
            } catch (e) {
                content.push(textBlock(`screenshot read failed: ${e instanceof Error ? e.message : String(e)}`));
            }
        } else if (res.screenshot_error) {
            content.push(textBlock(`screenshot error: ${res.screenshot_error}`));
        }
        return { content };
    }
);

const clickInput = {
    ref: z.string().optional().describe('Element ref from get_app_state (e.g. "e7"). Either ref or {x, y} is required.'),
    x: z.number().optional().describe('X coordinate (screenshot pixel by default; see coord_space).'),
    y: z.number().optional().describe('Y coordinate (screenshot pixel by default; see coord_space).'),
    coord_space: z
        .enum(['screenshot', 'screen'])
        .optional()
        .describe('"screenshot" (default) — coords are pixels in the last get_app_state screenshot. "screen" — raw screen points.'),
    button: z.enum(['left', 'right', 'middle']).optional().describe('Mouse button. Default left.'),
    click_count: z.number().int().max(3).optional().describe('1=single, 2=double, 3=triple. Default 1.'),
    strategy: z.enum(['auto', 'physical', 'ax']).optional().describe('auto (default) prefers CGEvent if bounds known.'),
    ...targetShape, // used to pick the app for the post-action screenshot
};

server.registerTool(
    'click',
    {
        description:
            'Click an element by ref (from get_app_state) or at absolute pixel (x, y) coordinates. ' +
            'Returns a post-action screenshot of the target app so you can see the result.',
        inputSchema: clickInput,
    },
    async (args, _extra) =>
        gated('click', args, async () => {
            const target = normalizeTarget(args);
            const payload: Record<string, unknown> = {
                button: args.button ?? 'left',
                click_count: posIntOr(args.click_count, 1),
                strategy: args.strategy ?? 'auto',
                show_cursor: true,
            };
            if (args.ref) payload.ref = args.ref;
            else if (args.x !== undefined && args.y !== undefined) {
                payload.x = args.x;
                payload.y = args.y;
                payload.coord_space = args.coord_space ?? 'screenshot';
                if (target.pid !== undefined) payload.pid = target.pid;
                if (target.bundle !== undefined) payload.bundle = target.bundle;
            } else {
                throw new Error('click requires either `ref` or both `x` and `y`');
            }
            await daemon.call('click', payload);
            return respond(`click ok (${args.ref ?? `${args.x},${args.y}`})`, target);
        })
);

server.registerTool(
    'perform_secondary_action',
    {
        description: 'Right-click / open context menu on an element or at a pixel. Returns a post-action screenshot.',
        inputSchema: {
            ref: z.string().optional(),
            x: z.number().optional().describe('X coordinate (screenshot pixel by default).'),
            y: z.number().optional().describe('Y coordinate (screenshot pixel by default).'),
            coord_space: z.enum(['screenshot', 'screen']).optional(),
            ...targetShape,
        },
    },
    async (args, _extra) =>
        gated('perform_secondary_action', args, async () => {
            const target = normalizeTarget(args);
            const payload: Record<string, unknown> = { show_cursor: true };
            if (args.ref) payload.ref = args.ref;
            else if (args.x !== undefined && args.y !== undefined) {
                payload.x = args.x;
                payload.y = args.y;
                payload.coord_space = args.coord_space ?? 'screenshot';
                if (target.pid !== undefined) payload.pid = target.pid;
                if (target.bundle !== undefined) payload.bundle = target.bundle;
            } else {
                throw new Error('perform_secondary_action requires either `ref` or both `x` and `y`');
            }
            await daemon.call('perform_secondary_action', payload);
            return respond(`secondary click ok`, target);
        })
);

server.registerTool(
    'drag',
    {
        description:
            'Mouse drag from one point to another. Coordinates default to screenshot pixels; pass coord_space="screen" for raw points. Returns a post-action screenshot.',
        inputSchema: {
            start_x: z.number(),
            start_y: z.number(),
            end_x: z.number(),
            end_y: z.number(),
            coord_space: z.enum(['screenshot', 'screen']).optional(),
            button: z.enum(['left', 'right', 'middle']).optional(),
            ...targetShape,
        },
    },
    async (args, _extra) =>
        gated('drag', args, async () => {
            const target = normalizeTarget(args);
            await daemon.call('drag', {
                start_x: args.start_x,
                start_y: args.start_y,
                end_x: args.end_x,
                end_y: args.end_y,
                coord_space: args.coord_space ?? 'screenshot',
                button: args.button ?? 'left',
                pid: target.pid,
                bundle: target.bundle,
                show_cursor: true,
            });
            return respond(`drag ok (${args.start_x},${args.start_y} → ${args.end_x},${args.end_y})`, target);
        })
);

server.registerTool(
    'type_text',
    {
        description:
            'Text entry into the target app. By default this uses AX insertion when ref is provided, ' +
            'physical key events translated from the current keyboard layout, and Unicode CGEvents as fallback. ' +
            'Target must already have keyboard focus — click it first. Returns a post-action screenshot.',
        inputSchema: {
            text: z.string(),
            ref: z.string().optional().describe('Optional text-field ref from get_app_state. When present, auto mode inserts via AX instead of keystrokes.'),
            input_method: z
                .enum(['auto', 'physical', 'unicode', 'ax'])
                .optional()
                .describe('auto (default), physical key events, unicode CGEvents, or AX insertion when ref is provided.'),
            ...targetShape,
        },
    },
    async (args, _extra) =>
        gated('type_text', args, async () => {
            const target = normalizeTarget(args);
            await daemon.call('type_text', {
                text: args.text,
                ref: args.ref,
                input_method: args.input_method ?? 'auto',
                pid: target.pid,
                bundle: target.bundle,
            });
            return respond(`typed ${args.text.length} chars`, target);
        })
);

server.registerTool(
    'press_key',
    {
        description:
            'Press a key or combo in xdotool syntax — cmd+s, ctrl+shift+t, Return, Escape, F1, cmd+opt+esc. ' +
            'Modifiers: cmd|command|meta, ctrl|control, shift, opt|option|alt, fn.',
        inputSchema: {
            key: z.string().describe('xdotool-style key combo, e.g. "cmd+s" or "Return"'),
            ...targetShape,
        },
    },
    async (args, _extra) =>
        gated('press_key', args, async () => {
            const target = normalizeTarget(args);
            const res = (await daemon.call('press_key', { key: args.key, pid: target.pid, bundle: target.bundle })) as {
                delivered?: boolean;
                via?: string;
                delivery_note?: string;
                menu_disabled?: string;
            };
            if (res?.delivered === false && res.menu_disabled) {
                return respond(
                    `NOT delivered: ${args.key} was not sent — its menu item "${res.menu_disabled}" is disabled, so the command is unavailable right now. Do not report success.`,
                    target
                );
            }
            if (res?.delivered === false) {
                const note = res.delivery_note ?? 'the target app did not accept the key event';
                return respond(`NOT delivered: pressed ${args.key} was suppressed — ${note}`, target);
            }
            if (res?.via === 'menu_ax_press') {
                return respond(`pressed ${args.key} (invoked its menu item in the background; the user's focus was untouched)`, target);
            }
            if (res?.menu_disabled) {
                return respond(
                    `pressed ${args.key}, but its menu item "${res.menu_disabled}" is disabled — the app most likely ignored it. Verify the effect (e.g. read the file back) before reporting success.`,
                    target
                );
            }
            return respond(`pressed ${args.key} (key event sent; the app's reaction is not verified)`, target);
        })
);

server.registerTool(
    'scroll',
    {
        description: 'Scroll an element (AX-based). Returns a post-action screenshot.',
        inputSchema: {
            ref: z.string(),
            direction: z.enum(['up', 'down', 'left', 'right']),
            pages: z.number().int().max(20).optional(),
            ...targetShape,
        },
    },
    async (args, _extra) =>
        gated('scroll', args, async () => {
            const target = normalizeTarget(args);
            await daemon.call('scroll', {
                ref: args.ref,
                direction: args.direction,
                pages: posIntOr(args.pages, 1),
                show_cursor: true,
            });
            return respond(`scrolled ${args.direction} ×${posIntOr(args.pages, 1)}`, target);
        })
);

server.registerTool(
    'set_value',
    {
        description:
            'Directly set AXValue on an element (sliders, steppers, text fields). Skips keystroke simulation. ' + 'Value can be a string, number, or boolean.',
        inputSchema: {
            ref: z.string(),
            value: z.union([z.string(), z.number(), z.boolean()]),
            ...targetShape,
        },
    },
    async (args, _extra) =>
        gated('set_value', args, async () => {
            const target = normalizeTarget(args);
            await daemon.call('set_value', { ref: args.ref, value: args.value });
            return respond(`set ${args.ref} = ${JSON.stringify(args.value)}`, target);
        })
);

server.registerTool(
    'select_text',
    {
        description:
            'Select a run of text inside an editable element — or place the cursor immediately before/after it — without touching the rest of the field. ' +
            "Use this instead of set_value when the user's existing text must survive, and instead of faking a selection with key chords. " +
            'Pass prefix/suffix when the same text appears more than once.',
        inputSchema: {
            ref: z.string().describe('Element index/ref from the latest get_app_state.'),
            text: z.string().describe('Text to locate within the editable element.'),
            prefix: z.string().optional().describe('Text immediately before the target, to disambiguate repeats.'),
            suffix: z.string().optional().describe('Text immediately after the target, to disambiguate repeats.'),
            selection_type: z
                .enum(['text', 'cursor_before', 'cursor_after'])
                .optional()
                .describe('Select the text itself (default), or collapse the cursor before/after it.'),
            ...targetShape,
        },
    },
    async (args, _extra) =>
        gated('select_text', args, async () => {
            const target = normalizeTarget(args);
            await daemon.call('select_text', {
                ref: args.ref,
                text: args.text,
                prefix: args.prefix,
                suffix: args.suffix,
                selection_type: args.selection_type ?? 'text',
            });
            return respond(`selected ${JSON.stringify(args.text)} in ${args.ref}`, target);
        })
);

// ---------------------------------------------------------------------------
// Codex-compatible surface ("sky")
//
// The same nine verbs Codex exposes to its model, with ITS parameter names and
// semantics (see sky-compat.ts for where each rule comes from). A model written
// against Codex's Computer Use runs here unchanged: `app` instead of
// bundle/pid, `element_index` instead of `e*` refs, app-window coordinates,
// X keysym chords, and `{app, screenshot, text}` from get_app_state.
//
// These go through the same daemon calls as Alma's native tools, so they
// inherit the identical focus behaviour: no activation, no cursor movement.
// ---------------------------------------------------------------------------

const playbookOnce = new PlaybookOnce();
/** element_index -> Alma ref, per app, from that app's most recent state read. */
const skyIndexMap = new Map<string, string[]>();

function skyRefFor(app: string, index: number): string {
    const refs = skyIndexMap.get(app);
    if (!refs || index < 0 || index >= refs.length) {
        throw new Error(`element_index ${index} is not valid for "${app}" — call sky_get_app_state first, then use an index from its text.`);
    }
    return refs[index];
}

server.registerTool(
    'sky_list_apps',
    {
        description: 'Codex-compatible: list apps that can be targeted by the window API. Returns {id, displayName, isRunning, lastUsedDate, useCount}.',
        inputSchema: {},
    },
    async () => {
        const res = (await daemon.call('list_apps', {})) as { apps?: Array<Record<string, unknown>> };
        const apps = (res.apps ?? []).map(a => ({
            id: (a.bundle as string) || (a.name as string) || 'unknown',
            displayName: a.name,
            isRunning: a.running ?? a.active,
            lastUsedDate: a.last_used_at ?? undefined,
            useCount: a.use_count ?? undefined,
        }));
        return { content: [textBlock(JSON.stringify(apps, null, 2))] };
    }
);

server.registerTool(
    'sky_get_app_state',
    {
        description:
            'Codex-compatible: capture the current state, screenshot and accessibility text for an app window. ' +
            'Returns {app, screenshot:{url}|null, text}; the text numbers each element so you can pass element_index to the other sky_ verbs.',
        inputSchema: {
            app: z.string().describe('App id, display name or process name from sky_list_apps.'),
            disableDiff: z.boolean().optional().describe('Return the full accessibility tree instead of a diff from the previous tree.'),
        },
    },
    async args =>
        gated('sky_get_app_state', { bundle: args.app }, async () => {
            // The daemon's diff baseline is shared by every caller (Alma's own
            // tools, the CLI, this layer), so a first sky read could otherwise
            // arrive as a delta against a tree the MODEL has never seen. Force
            // the full tree whenever we hold no index assignment for this app —
            // the model must always start from a complete picture, and only
            // then start receiving deltas against it.
            const haveIndices = (skyIndexMap.get(args.app)?.length ?? 0) > 0;
            const raw = (await daemon.call('get_app_state', {
                bundle: args.app,
                disable_diff: args.disableDiff === true || !haveIndices,
            })) as Record<string, unknown>;

            const elements = (raw.elements as Array<Record<string, unknown>>) ?? [];
            const bundle = ((raw.app as Record<string, unknown> | undefined)?.bundle as string) || args.app;
            const instructions = playbookOnce.shouldSend(bundle) ? (playbookFor(bundle) ?? undefined) : undefined;
            const diffNote =
                raw.elements_are_diff === true
                    ? `(diff: ${elements.length} changed, ${raw.unchanged_element_count ?? 0} unchanged. Indices below are stable; ` +
                      `elements not listed are unchanged since your last read. Pass disableDiff for the full tree.)`
                    : undefined;

            // Carry the existing index assignment forward so a diffed read never
            // renumbers what the model is already holding.
            const { text, refByIndex } = renderAppStateText(elements, {
                instructions,
                diffNote,
                carryOver: raw.elements_are_diff === true ? skyIndexMap.get(args.app) : undefined,
            });
            skyIndexMap.set(args.app, refByIndex);

            const shot = raw.screenshot as { data_url?: string; url?: string } | undefined;
            const url = shot?.data_url ?? shot?.url;
            return {
                content: [textBlock(JSON.stringify({ app: args.app, screenshot: url ? { url } : null, text }, null, 2))],
            };
        })
);

server.registerTool(
    'sky_click',
    {
        description: 'Codex-compatible: click an indexed element from the latest sky_get_app_state, or a coordinate in the app window.',
        inputSchema: {
            app: z.string(),
            element_index: z.number().int().optional(),
            x: z.number().optional().describe('X coordinate in the app-window screenshot.'),
            y: z.number().optional().describe('Y coordinate in the app-window screenshot.'),
            click_count: z.number().int().optional(),
            mouse_button: z.enum(['left', 'right', 'middle', 'l', 'r', 'm']).optional(),
        },
    },
    async args =>
        gated('sky_click', { bundle: args.app }, async () => {
            const button = normalizeMouseButton(args.mouse_button as SkyMouseButton | undefined);
            if (typeof args.element_index === 'number') {
                await daemon.call('click', { ref: skyRefFor(args.app, args.element_index), button, click_count: args.click_count ?? 1 });
            } else if (typeof args.x === 'number' && typeof args.y === 'number') {
                // Codex coordinates are app-window screenshot space, which is
                // exactly what Alma's "screenshot" coord_space means.
                await daemon.call('click', { x: args.x, y: args.y, bundle: args.app, coord_space: 'screenshot', button, click_count: args.click_count ?? 1 });
            } else {
                throw new Error('sky_click needs element_index, or both x and y.');
            }
            return respond('clicked', normalizeTarget({ bundle: args.app }));
        })
);

server.registerTool(
    'sky_press_key',
    {
        description: 'Codex-compatible: press a `+`-separated keysym chord (Return, Tab, Control_L+a, Super_L+d) in an app window.',
        inputSchema: { app: z.string(), key: z.string() },
    },
    async args =>
        gated('sky_press_key', { bundle: args.app }, async () => {
            const res = (await daemon.call('press_key', { key: normalizeKeyChord(args.key), bundle: args.app })) as {
                delivered?: boolean;
                via?: string;
                delivery_note?: string;
                menu_disabled?: string;
            };
            const target = normalizeTarget({ bundle: args.app });
            if (res?.delivered === false && res.menu_disabled) {
                return respond(
                    `NOT delivered: ${args.key} was not sent — its menu item "${res.menu_disabled}" is disabled, so the command is unavailable right now. Do not report success.`,
                    target
                );
            }
            if (res?.delivered === false) {
                const note = res.delivery_note ?? 'the target app did not accept the key event';
                return respond(`NOT delivered: pressed ${args.key} was suppressed — ${note}`, target);
            }
            if (res?.via === 'menu_ax_press') {
                return respond(`pressed ${args.key} (invoked its menu item in the background; the user's focus was untouched)`, target);
            }
            if (res?.menu_disabled) {
                return respond(
                    `pressed ${args.key}, but its menu item "${res.menu_disabled}" is disabled — the app most likely ignored it. Verify the effect (e.g. read the file back) before reporting success.`,
                    target
                );
            }
            return respond(`pressed ${args.key} (key event sent; the app's reaction is not verified)`, target);
        })
);

server.registerTool(
    'sky_type_text',
    {
        description: 'Codex-compatible: type text into the current focus in an app window.',
        inputSchema: { app: z.string(), text: z.string() },
    },
    async args =>
        gated('sky_type_text', { bundle: args.app }, async () => {
            await daemon.call('type_text', { text: args.text, bundle: args.app });
            return respond(`typed ${args.text.length} chars`, normalizeTarget({ bundle: args.app }));
        })
);

server.registerTool(
    'sky_scroll',
    {
        description: 'Codex-compatible: scroll an indexed element in an app window.',
        inputSchema: {
            app: z.string(),
            element_index: z.number().int(),
            direction: z.enum(['up', 'down', 'left', 'right', 'u', 'd', 'l', 'r']),
            pages: z.number().optional(),
        },
    },
    async args =>
        gated('sky_scroll', { bundle: args.app }, async () => {
            await daemon.call('scroll', {
                ref: skyRefFor(args.app, args.element_index),
                direction: normalizeDirection(args.direction as SkyDirection),
                pages: args.pages ?? 1,
            });
            return respond('scrolled', normalizeTarget({ bundle: args.app }));
        })
);

server.registerTool(
    'sky_set_value',
    {
        description: 'Codex-compatible: replace the value of an indexed editable element.',
        inputSchema: { app: z.string(), element_index: z.number().int(), value: z.string() },
    },
    async args =>
        gated('sky_set_value', { bundle: args.app }, async () => {
            await daemon.call('set_value', { ref: skyRefFor(args.app, args.element_index), value: args.value });
            return respond('set value', normalizeTarget({ bundle: args.app }));
        })
);

server.registerTool(
    'sky_drag',
    {
        description: 'Codex-compatible: drag from one app-window coordinate to another.',
        inputSchema: { app: z.string(), from_x: z.number(), from_y: z.number(), to_x: z.number(), to_y: z.number() },
    },
    async args =>
        gated('sky_drag', { bundle: args.app }, async () => {
            await daemon.call('drag', {
                start_x: args.from_x,
                start_y: args.from_y,
                end_x: args.to_x,
                end_y: args.to_y,
                bundle: args.app,
                coord_space: 'screenshot',
            });
            return respond('dragged', normalizeTarget({ bundle: args.app }));
        })
);

server.registerTool(
    'sky_perform_secondary_action',
    {
        description: 'Codex-compatible: invoke a secondary accessibility action on an indexed element.',
        inputSchema: { app: z.string(), element_index: z.number().int(), action: z.string() },
    },
    async args =>
        gated('sky_perform_secondary_action', { bundle: args.app }, async () => {
            await daemon.call('perform_secondary_action', { ref: skyRefFor(args.app, args.element_index), action: args.action });
            return respond(`performed ${args.action}`, normalizeTarget({ bundle: args.app }));
        })
);

server.registerTool(
    'sky_select_text',
    {
        description: 'Codex-compatible: select matching text in an indexed editable element, or place the cursor before/after it.',
        inputSchema: {
            app: z.string(),
            element_index: z.number().int(),
            text: z.string(),
            prefix: z.string().optional(),
            suffix: z.string().optional(),
            selection_type: z.enum(['text', 'cursor_before', 'cursor_after']).optional(),
        },
    },
    async args =>
        gated('sky_select_text', { bundle: args.app }, async () => {
            await daemon.call('select_text', {
                ref: skyRefFor(args.app, args.element_index),
                text: args.text,
                prefix: args.prefix,
                suffix: args.suffix,
                selection_type: (args.selection_type as SkySelectionType | undefined) ?? 'text',
            });
            return respond(`selected ${JSON.stringify(args.text)}`, normalizeTarget({ bundle: args.app }));
        })
);

server.registerTool(
    'permissions',
    {
        description: 'Check whether Alma Computer Use has Accessibility + Screen Recording permissions.',
        inputSchema: {},
    },
    async (_args, _extra) => {
        const res = await daemon.call('permissions');
        return { content: [textBlock(JSON.stringify(res, null, 2))] };
    }
);

server.registerTool(
    'grant',
    {
        description: 'Trigger the macOS Accessibility permission dialog. Caller should poll `permissions` after.',
        inputSchema: {},
    },
    async (_args, _extra) => {
        const res = await daemon.call('grant');
        return { content: [textBlock(JSON.stringify(res, null, 2))] };
    }
);

// --------------------------------------------------------------------------
// Boot
// --------------------------------------------------------------------------

async function main() {
    const transport = new StdioServerTransport();
    await server.connect(transport);
    // Signal readiness to stderr (visible in Alma's MCP log buffer).
    process.stderr.write('[alma-cu-mcp] ready on stdio\n');
}

main().catch(err => {
    process.stderr.write(`[alma-cu-mcp] fatal: ${err instanceof Error ? err.stack || err.message : String(err)}\n`);
    process.exit(1);
});
