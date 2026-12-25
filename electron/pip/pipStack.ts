/**
 * PIP Stack — the floating "watch the agent work" window.
 *
 * Modeled on the reverse-engineered ChatGPT/Codex desktop PIP (native
 * `PIPStackWindow`/`PIPStackController`/`PIPStackItem` in sky.node, driven from
 * the Electron main process). The concepts we mirror, and how:
 *
 *  - **A STACK of presentations, not one window.** Codex keys a presentation per
 *    browser tab (`browser:[threadID,browserId,tabId]`) and per Computer-Use
 *    session, then stacks them in a single panel. We keep the same registry
 *    shape (`upsertPresentation`/`invalidatePresentation`) and render the active
 *    item full-surface with a switcher for the rest.
 *  - **Two content kinds.** Codex publishes browser frames as per-action
 *    screenshots and Computer Use as a live remote CALayer. Alma has no layer
 *    hosting, so both kinds are frame streams: the browser via the CDP
 *    screencast already buffered by iabManager, the desktop via the Swift
 *    computer-use daemon's `shot_display` (the same capture path the Activity
 *    Recorder uses), pumped only while an agent session is live.
 *  - **Anchored, not parented.** Codex attaches the panel to the owner window
 *    for positioning (`attachToOwnerWindowForPositioning`) while keeping it
 *    floating. A real OS child window would inherit Alma's Space and z-order,
 *    which defeats "watch it while you work elsewhere" — so we follow the main
 *    window's moves manually and keep the panel `visibleOnAllWorkspaces`.
 *  - **Movable anywhere / resizable / remembered.** Drag the surface, drag the
 *    edges; bounds persist per display and are validated on restore.
 *  - **Quiet chrome.** Content-first: no title bar. Controls ("control fog" in
 *    Codex) fade in on hover only.
 *  - **Completion effect.** When a session ends, its item plays a scale+fade
 *    out (Codex's `PIPStackItemCompletionEffect`) before leaving the stack.
 */

import { BrowserWindow, screen, app } from '../headless/electron-shim';
import * as fs from 'node:fs';
import * as path from 'node:path';
import { pipStackHtml } from './pipStackHtml';

export type PipItemKind = 'browser' | 'computer';

export interface PipItem {
    id: string;
    kind: PipItemKind;
    /** Thread that owns this presentation — lets a finished/hidden thread drop its items. */
    threadId?: string;
    /** Short label shown in the switcher (page title, app name). */
    label: string;
    /** iabManager workspace id (browser kind) — selects the frame source. */
    workspace?: string;
    /** Display to capture (computer kind) when no app is targeted. Undefined = main display. */
    displayId?: number;
    /**
     * The app the agent is currently driving (computer kind). When set, the panel
     * mirrors THAT APP'S WINDOW instead of the whole screen — the presentation is
     * scoped to the operated unit, the way Codex scopes a browser presentation to
     * the operated tab. Also keeps the rest of the user's desktop out of the mirror.
     */
    targetBundle?: string;
    targetPid?: number;
    createdAt: number;
    updatedAt: number;
}

type PipBounds = { x: number; y: number; width: number; height: number; displayId?: number };

const DEFAULT_W = 380;
const DEFAULT_H = 250;
const MARGIN = 16;
/** Space between the panel's bottom edge and the composer. */
const COMPOSER_GAP = 12;
/** Composer height (plus its bottom inset) assumed when it cannot be measured. */
const FALLBACK_COMPOSER_H = 140;
const STATE_FILE = () => path.join(app.getPath('userData'), 'pip-stack-state.json');

let win: BrowserWindow | null = null;
const items = new Map<string, PipItem>();
let activeItemId: string | null = null;
/** Item whose aspect the panel is currently shaped to (see fitPipToContent). */
let fittedAspectFor: string | null = null;
/** Items whose session ended: kept one render pass so the completion effect can play. */
const completing = new Set<string>();

/**
 * Presentations the USER closed (× on the panel or on a stacked item), keyed
 * by item + owning thread. An agent's next action must not pop the panel right
 * back up — every navigation/click re-upserts its presentation, so without this
 * closing the PIP lasted until the next tool call. Only automatic upserts are
 * suppressed; asking for the PIP by hand clears the record. A dismissal lapses
 * once that presentation has gone quiet for DISMISS_LAPSE_MS, so a later,
 * separate browsing session is watchable again.
 */
const dismissed = new Map<string, number>();
const DISMISS_LAPSE_MS = 10 * 60_000;
/** Set while WE close the window, so the 'closed' handler can tell it apart from the user's ×. */
let closingProgrammatically = false;
const dismissKey = (item: { id: string; threadId?: string }): string => `${item.id}\u0000${item.threadId ?? ''}`;

function noteUserDismissed(item: PipItem | undefined): void {
    if (item) dismissed.set(dismissKey(item), Date.now());
}

/** True (and the quiet window refreshed) when an automatic upsert must stay hidden. */
function isDismissed(args: { id: string; threadId?: string }): boolean {
    const key = dismissKey(args);
    const last = dismissed.get(key);
    if (last === undefined) return false;
    const now = Date.now();
    if (now - last > DISMISS_LAPSE_MS) {
        dismissed.delete(key);
        return false;
    }
    dismissed.set(key, now);
    return true;
}

// ---------------------------------------------------------------- placement

/** The main Alma window (largest visible window that isn't the PIP itself). */
function findMainWindow(): BrowserWindow | null {
    let best: BrowserWindow | null = null;
    let bestArea = 0;
    for (const wd of BrowserWindow.getAllWindows()) {
        if (wd === win || wd.isDestroyed() || !wd.isVisible()) continue;
        const b = wd.getBounds();
        const area = b.width * b.height;
        if (area > bestArea) {
            bestArea = area;
            best = wd;
        }
    }
    return best;
}

/**
 * The size the user left the panel at. Only the size: a remembered screen
 * position goes stale as soon as the Alma window moves, so every new panel is
 * placed by `defaultBounds` instead.
 */
function loadSavedSize(): { width: number; height: number } | null {
    try {
        const saved = JSON.parse(fs.readFileSync(STATE_FILE(), 'utf8')) as PipBounds;
        if (!saved || typeof saved.width !== 'number' || typeof saved.height !== 'number') return null;
        return { width: saved.width, height: saved.height };
    } catch {
        return null;
    }
}

function saveBounds(): void {
    if (!win || win.isDestroyed()) return;
    try {
        const b = win.getBounds();
        fs.writeFileSync(STATE_FILE(), JSON.stringify({ ...b, displayId: screen.getDisplayMatching(b).id }));
    } catch {
        // best effort
    }
}

/** The Alma main window the panel belongs to. */
function mainWindowForPip(): BrowserWindow | null {
    return findMainWindow();
}

/**
 * Bottom-right of the Alma window, resting just above the composer (so it
 * covers neither what the user types nor the send button), clamped to that
 * display's work area. `composerTop` is the composer's screen y; without it
 * the composer's usual height is assumed.
 */
function defaultBounds(size: { width: number; height: number }, composerTop?: number | null): PipBounds {
    const { width, height } = size;
    const main = mainWindowForPip();
    if (main && !main.isDestroyed()) {
        const b = main.getBounds();
        const wa = screen.getDisplayMatching(b).workArea;
        const bottom = composerTop ?? b.y + b.height - FALLBACK_COMPOSER_H;
        let x = b.x + b.width - width - MARGIN;
        let y = bottom - COMPOSER_GAP - height;
        x = Math.max(wa.x + MARGIN, Math.min(x, wa.x + wa.width - width - MARGIN));
        y = Math.max(wa.y + MARGIN, Math.min(y, wa.y + wa.height - height - MARGIN));
        return { x, y, width, height };
    }
    const wa = screen.getDisplayNearestPoint(screen.getCursorScreenPoint()).workArea;
    return { x: wa.x + wa.width - width - MARGIN, y: wa.y + wa.height - height - MARGIN, width, height };
}

/**
 * Screen y of the main window's composer top: the rightmost visible prompt
 * input (the right pane's in a split). Null when there is none (settings,
 * home page without one) or the renderer does not answer promptly.
 */
async function composerTopOnScreen(main: BrowserWindow): Promise<number | null> {
    try {
        const top = await Promise.race([
            main.webContents.executeJavaScript(
                `(() => { let best = null; for (const f of document.querySelectorAll('form[data-slot="prompt-input"]')) { const r = f.getBoundingClientRect(); if (!r.width || !r.height) continue; if (!best || r.right > best.right) best = r; } return best ? best.top : null; })()`,
                true
            ) as Promise<number | null>,
            new Promise<null>(r => setTimeout(() => r(null), 500)),
        ]);
        if (typeof top !== 'number' || main.isDestroyed()) return null;
        return main.getContentBounds().y + Math.round(top);
    } catch {
        return null;
    }
}

// ------------------------------------------------------------- anchoring

let anchoredMain: BrowserWindow | null = null;
let mainMoveHandler: (() => void) | null = null;
let lastMainBounds: Electron.Rectangle | null = null;

function attachToMainWindow(): void {
    detachFromMainWindow();
    const main = mainWindowForPip();
    if (!main || main.isDestroyed()) return;
    anchoredMain = main;
    lastMainBounds = main.getBounds();
    mainMoveHandler = () => {
        if (!win || win.isDestroyed() || !anchoredMain || anchoredMain.isDestroyed() || !lastMainBounds) return;
        const nb = anchoredMain.getBounds();
        const dx = nb.x - lastMainBounds.x;
        const dy = nb.y - lastMainBounds.y;
        lastMainBounds = nb;
        if (dx === 0 && dy === 0) return;
        const pb = win.getBounds();
        win.setBounds({ x: pb.x + dx, y: pb.y + dy, width: pb.width, height: pb.height });
        saveBounds();
    };
    anchoredMain.on('move', mainMoveHandler);
    anchoredMain.on('moved', mainMoveHandler);
}

function detachFromMainWindow(): void {
    if (anchoredMain && !anchoredMain.isDestroyed() && mainMoveHandler) {
        anchoredMain.off('move', mainMoveHandler);
        anchoredMain.off('moved', mainMoveHandler);
    }
    anchoredMain = null;
    mainMoveHandler = null;
    lastMainBounds = null;
}

// ------------------------------------------------------------ the window

const FOCUS_SENTINEL = 'https://alma.pip.local/focus-main';
const SELECT_SENTINEL = 'https://alma.pip.local/select/';
const CLOSE_ITEM_SENTINEL = 'https://alma.pip.local/close-item/';

/**
 * The PIP's "expand" affordance: bring the main Alma window to the front, on
 * the thread the shown mirror belongs to. It must be the MAIN window — the app
 * keeps hidden helper windows (tool browsers, overlays, menus), and "the first
 * other window" was often one of those, so expand appeared to do nothing.
 */
function focusMainWindow(): void {
    // Native desktop (MyGo) manages focus natively via bp_pip.go.
}

function ensureWindow(): BrowserWindow {
    if (win && !win.isDestroyed()) return win;
    const size = loadSavedSize() ?? { width: DEFAULT_W, height: DEFAULT_H };
    const bounds = defaultBounds(size);
    win = new BrowserWindow({
        width: bounds.width,
        height: bounds.height,
        minWidth: 220,
        minHeight: 150,
        x: bounds.x,
        y: bounds.y,
        frame: false,
        resizable: true,
        alwaysOnTop: true,
        skipTaskbar: true,
        hasShadow: true,
        roundedCorners: true,
        // Native frosted material behind the letterboxed frame (Codex uses a
        // vibrancy panel). Ignored off macOS.
        vibrancy: 'hud',
        visualEffectState: 'active',
        show: false,
        backgroundColor: '#1c1c1e',
        title: 'Alma Picture in Picture',
        webPreferences: { nodeIntegration: false, contextIsolation: true },
    });
    // Follow the user across Spaces and over full-screen apps — the whole point
    // of a PIP is watching the agent while you work in another app.
    //
    // `skipTransformProcessType` is load-bearing: without it Electron's
    // `visibleOnFullScreen` calls TransformProcessType(UIElement) on the whole
    // app — Alma's Dock tile disappears — and the next thing that transforms it
    // back (`app.dock.show()`, a `setVisibleOnAllWorkspaces(false)`) makes the
    // Dock grow a NEW tile while the old one lingers. Each round trip leaves a
    // ghost tile that survives quit and even a reboot (Electron #24407 — VS
    // Code's answer was "never call any dock related API"). A user reported
    // fifteen Alma icons in their Dock. The collection behaviour alone
    // (CanJoinAllSpaces + FullScreenAuxiliary) is what lets the panel float
    // over other apps' full-screen Spaces; the process transform was never
    // needed for it.
    win.setVisibleOnAllWorkspaces(true, { visibleOnFullScreen: true, skipTransformProcessType: true });
    win.setAlwaysOnTop(true, 'floating');
    // The renderer stays preload-free: its controls "navigate" to sentinel URLs
    // that we intercept here.
    win.webContents.on('will-navigate', (e, url) => {
        if (url.startsWith(FOCUS_SENTINEL)) {
            e.preventDefault();
            focusMainWindow();
        } else if (url.startsWith(SELECT_SENTINEL)) {
            e.preventDefault();
            const id = decodeURIComponent(url.slice(SELECT_SENTINEL.length));
            if (items.has(id)) {
                activeItemId = id;
                fittedAspectFor = null; // the newly selected source refits the panel
                render();
            }
        } else if (url.startsWith(CLOSE_ITEM_SENTINEL)) {
            e.preventDefault();
            const id = decodeURIComponent(url.slice(CLOSE_ITEM_SENTINEL.length));
            noteUserDismissed(items.get(id));
            invalidatePresentation(id);
        }
    });
    win.on('moved', saveBounds);
    win.on('resized', saveBounds);
    win.on('closed', () => {
        detachFromMainWindow();
        win = null;
        if (!closingProgrammatically) items.forEach(noteUserDismissed);
        closingProgrammatically = false;
        // A user-closed PIP drops the stack: re-showing starts from whatever is
        // live then (matching Codex, where closing hides the thread's items).
        items.clear();
        completing.clear();
        activeItemId = null;
        onCloseHooks.forEach(h => {
            try {
                h();
            } catch {
                // best effort
            }
        });
    });
    attachToMainWindow();
    // Refine the estimate with the composer's real top. Skipped once the panel
    // moved (the user dragged it, or it was fitted to its content — the fit
    // keeps the bottom edge, so re-derive from that).
    const created = win;
    const main = mainWindowForPip();
    if (main) {
        void composerTopOnScreen(main).then(composerTop => {
            if (composerTop === null || created.isDestroyed() || win !== created) return;
            const b = created.getBounds();
            if (b.x !== bounds.x || b.y + b.height !== bounds.y + bounds.height) return;
            const placed = defaultBounds({ width: b.width, height: b.height }, composerTop);
            if (placed.y !== b.y) created.setBounds(placed);
        });
    }
    return win;
}

const onCloseHooks = new Set<() => void>();
/** Register a teardown hook (e.g. stop a capture pump) for when the PIP closes. */
export function onPipClosed(hook: () => void): () => void {
    onCloseHooks.add(hook);
    return () => onCloseHooks.delete(hook);
}

function render(): void {
    if (!win || win.isDestroyed()) return;
    const list = [...items.values()].sort((a, b) => a.createdAt - b.createdAt);
    if (!activeItemId || !items.has(activeItemId)) activeItemId = list[list.length - 1]?.id ?? null;
    const html = pipStackHtml({
        items: list.map(i => ({ id: i.id, kind: i.kind, label: i.label, completing: completing.has(i.id) })),
        activeId: activeItemId,
        apiBase: `http://localhost:${process.env.API_SERVER_PORT || 24001}`,
        focusSentinel: FOCUS_SENTINEL,
        selectSentinel: SELECT_SENTINEL,
        closeItemSentinel: CLOSE_ITEM_SENTINEL,
    });
    win.loadURL('data:text/html;charset=utf-8,' + encodeURIComponent(html));
}

// ------------------------------------------------------- presentation API

export interface UpsertPresentationArgs {
    id: string;
    kind: PipItemKind;
    label: string;
    threadId?: string;
    workspace?: string;
    displayId?: number;
    targetBundle?: string;
    targetPid?: number;
    /**
     * Raised by the agent's own activity rather than asked for by the user.
     * Automatic upserts respect a user's close; manual ones override it.
     */
    auto?: boolean;
}

/**
 * Create or refresh a presentation and make sure the panel is up. Mirrors
 * Codex's `upsertBrowserPresentationWithID:` / `publishPresentationWithID:` —
 * the caller (a tool, a session start) owns the lifecycle, not the window.
 */
export function upsertPresentation({ auto, ...args }: UpsertPresentationArgs): void {
    if (auto) {
        if (!items.has(args.id) && isDismissed(args)) return;
    } else {
        // Asked for by hand: this presentation is wanted again, whichever thread closed it.
        for (const key of [...dismissed.keys()]) if (key.startsWith(`${args.id}\u0000`)) dismissed.delete(key);
    }
    const now = Date.now();
    const existing = items.get(args.id);
    if (existing) {
        existing.label = args.label || existing.label;
        existing.threadId = args.threadId ?? existing.threadId;
        existing.workspace = args.workspace ?? existing.workspace;
        existing.displayId = args.displayId ?? existing.displayId;
        // Switching to a different app re-scopes the mirror AND refits the panel:
        // a Terminal window and a browser window are nothing like the same shape.
        if (args.targetBundle !== undefined || args.targetPid !== undefined) {
            const changed = existing.targetBundle !== args.targetBundle || existing.targetPid !== args.targetPid;
            existing.targetBundle = args.targetBundle;
            existing.targetPid = args.targetPid;
            if (changed) fittedAspectFor = null;
        }
        existing.updatedAt = now;
    } else {
        items.set(args.id, { ...args, createdAt: now, updatedAt: now });
        // A brand-new presentation becomes the visible one (newest wins, like a
        // dealt card landing on the stack).
        activeItemId = args.id;
        // A new source reshapes the panel for its own aspect.
        fittedAspectFor = null;
    }
    completing.delete(args.id);
    // The headless server has no windows (the shim's has no isMinimized or
    // setVisibleOnAllWorkspaces, so the request failed with a 500): the native
    // app draws its own picture in picture.
    if (process.env.ALMA_HEADLESS === '1') return;
    const w = ensureWindow();
    render();
    // A hidden dev instance (ALMA_START_HIDDEN=1) keeps the panel off screen too.
    // A minimized window reports !isVisible(), so showing it whenever it was not
    // visible popped a minimized panel straight back up on every navigation/click
    // (Discord: 8ugMak1r — "最小化了，它还会一直弹").
    if (w.isMinimized()) {
        // Asked for by hand: bring it back; the agent's own activity leaves it be.
        if (!auto) w.restore();
    } else if (!w.isVisible() && (app.isPackaged || process.env.ALMA_START_HIDDEN !== '1')) {
        // showInactive: never steal focus from what the user is doing.
        w.once('ready-to-show', () => w.showInactive());
        w.showInactive();
    }
}

/**
 * Retire a presentation. The item lingers one render pass with `completing` set
 * so the renderer can play the completion effect (Codex's
 * PIPStackItemCompletionEffect), then it is dropped; an empty stack closes the
 * panel.
 */
export function invalidatePresentation(id: string): void {
    if (!items.has(id)) return;
    completing.add(id);
    render();
    setTimeout(() => {
        items.delete(id);
        completing.delete(id);
        if (items.size === 0) {
            hidePipStack();
        } else {
            if (activeItemId === id) activeItemId = null;
            render();
        }
    }, 420);
}

/** Drop every presentation owned by a thread (turn ended / thread archived). */
export function invalidateThreadPresentations(threadId: string): void {
    for (const item of [...items.values()]) {
        if (item.threadId === threadId) invalidatePresentation(item.id);
    }
}

export function hidePipStack(): void {
    detachFromMainWindow();
    if (win && !win.isDestroyed()) {
        closingProgrammatically = true;
        win.close();
    }
    win = null;
    items.clear();
    completing.clear();
    activeItemId = null;
}

export function isPipStackOpen(): boolean {
    return !!(win && !win.isDestroyed());
}

export function listPipItems(): PipItem[] {
    return [...items.values()].sort((a, b) => a.createdAt - b.createdAt);
}

export function getPipItem(id: string): PipItem | undefined {
    return items.get(id);
}

export function getActivePipItemId(): string | null {
    return activeItemId;
}

/**
 * Fit the panel to the aspect ratio of what it is showing.
 *
 * A desktop mirror is ultrawide and a page is portrait-ish; a fixed 380×250 box
 * letterboxes one of them into a useless strip. The source reports its real
 * dimensions with the first frame, so the panel reshapes once per source (width
 * is preserved — the user's chosen size stays meaningful — and the height is
 * clamped so an extreme ratio can't produce a sliver or a wall).
 */
export function fitPipToContent(itemId: string, contentWidth: number, contentHeight: number): void {
    if (!win || win.isDestroyed() || !contentWidth || !contentHeight) return;
    if (itemId !== activeItemId || fittedAspectFor === itemId) return;
    fittedAspectFor = itemId;
    const b = win.getBounds();
    const wa = screen.getDisplayMatching(b).workArea;
    const target = Math.round(b.width * (contentHeight / contentWidth));
    const height = Math.max(120, Math.min(target, Math.round(wa.height * 0.5)));
    if (Math.abs(height - b.height) < 4) return;
    // Grow upward from the current bottom edge so a panel parked near the bottom
    // of the screen doesn't walk off it.
    let y = b.y + b.height - height;
    y = Math.max(wa.y + 8, Math.min(y, wa.y + wa.height - height - 8));
    win.setBounds({ x: b.x, y, width: b.width, height });
    saveBounds();
}

/** Forget the fit so the next presentation reshapes the panel for its own content. */
export function resetPipFit(): void {
    fittedAspectFor = null;
}

/** Move the panel to an absolute position (used by tests and "reset position"). */
export function movePipStack(x: number, y: number): boolean {
    if (!win || win.isDestroyed()) return false;
    const b = win.getBounds();
    win.setBounds({ x: Math.round(x), y: Math.round(y), width: b.width, height: b.height });
    saveBounds();
    return true;
}

export function getPipStackBounds(): Electron.Rectangle | null {
    return win && !win.isDestroyed() ? win.getBounds() : null;
}
