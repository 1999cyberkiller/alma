// A link opened on this computer for someone watching from another one
// (POST /api/herdr/open-url): the page needs what only this computer has,
// its browser's sign-ins or a server on its localhost. The link opens in
// this computer's default browser, and on macOS the browser window it
// landed in comes back, so the viewer's Remote Screen can show that window
// alone (/ws/screen?window=<id>) and it reads like a browser of their own.

import { execFile } from 'node:child_process';
import type { ScreenWindowRow } from '../tools/computerUseManager';

export interface OpenedWindow {
    id: number;
    app: string;
    title: string;
    bundleId?: string;
}

export interface OpenUrlDeps {
    platform: NodeJS.Platform;
    /** Hands the URL to the system's opener (open, xdg-open, rundll32). */
    launch(url: string): Promise<void>;
    /** This computer's windows, front first, with focus marked; null without the screen helper. */
    windows(): Promise<ScreenWindowRow[] | null>;
    sleep(ms: number): Promise<void>;
    now(): number;
}

/** How long a browser gets to show the page (a cold start of Chrome takes seconds). */
export const OPEN_URL_WAIT_MS = 6_000;
const POLL_MS = 150;
/** After this, a focused browser window whose title never changed is taken anyway. */
const SETTLE_MS = 1_500;

/** Alma's own windows are never the browser. */
const OWN_BUNDLES = /^me\.cyberkiller1999\.astra\.desk/i;

/** An http(s) URL, normalised, or null: nothing else is handed to the system opener. */
export function openableUrl(raw: unknown): string | null {
    if (typeof raw !== 'string' || raw.length > 8_192) return null;
    let u: URL;
    try {
        u = new URL(raw.trim());
    } catch {
        return null;
    }
    if (u.protocol !== 'http:' && u.protocol !== 'https:') return null;
    return u.toString();
}

function run(file: string, args: string[]): Promise<void> {
    return new Promise((resolve, reject) => {
        execFile(file, args, { timeout: 10_000, windowsHide: true }, err => (err ? reject(err) : resolve()));
    });
}

/** The system opener for a URL: argv only, never a shell. */
export function launchUrl(url: string, platform: NodeJS.Platform = process.platform): Promise<void> {
    if (platform === 'darwin') return run('open', [url]);
    if (platform === 'win32') return run('rundll32', ['url.dll,FileProtocolHandler', url]);
    return run('xdg-open', [url]);
}

const isOwn = (w: ScreenWindowRow) => (w.bundleId ? OWN_BUNDLES.test(w.bundleId) : /^astra$/i.test(w.app));

/**
 * Opens url and, on macOS, finds the window it showed in: the focused
 * window once it is new or its title changed (a new tab retitles the
 * window it opens in), else whatever window is focused when the browser
 * has had a moment. No window when the screen helper is missing or the
 * browser never came forward; the viewer then sees the whole screen.
 */
export async function openUrlHere(url: string, deps: OpenUrlDeps): Promise<{ window?: OpenedWindow }> {
    const before = new Map<number, string>();
    const watch = deps.platform === 'darwin';
    if (watch) {
        const rows = await deps.windows().catch(() => null);
        for (const w of rows ?? []) before.set(w.id, w.title);
    }
    await deps.launch(url);
    if (!watch) return {};
    const started = deps.now();
    for (;;) {
        const rows = await deps.windows().catch(() => null);
        if (rows === null) return {};
        const focused = rows.find(w => w.focused && !isOwn(w));
        if (focused) {
            const changed = !before.has(focused.id) || before.get(focused.id) !== focused.title;
            if (changed || deps.now() - started >= SETTLE_MS) {
                return { window: { id: focused.id, app: focused.app, title: focused.title, ...(focused.bundleId ? { bundleId: focused.bundleId } : {}) } };
            }
        }
        if (deps.now() - started >= OPEN_URL_WAIT_MS) return {};
        await deps.sleep(POLL_MS);
    }
}
