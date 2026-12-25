import { app, systemPreferences } from '../headless/electron-shim';
import { spawn, type ChildProcess } from 'node:child_process';
import { createConnection } from 'node:net';
import { existsSync, mkdirSync } from 'node:fs';
import { createHash } from 'node:crypto';
import { computerUseSocketDir } from './appDirs';
import { ComputerUseError, DaemonConnection, type WireEvent } from './computerUseConnection';

export { ComputerUseError, isRetryableComputerUseError } from './computerUseConnection';
export type { CUErrorPayload } from './computerUseConnection';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import os from 'node:os';

// -----------------------------------------------------------------------------
// Types — mirrors computer-use/src/Protocol.swift
// -----------------------------------------------------------------------------

export type AppshotHotkey = 'DoubleCommand' | 'DoubleOption' | 'DoubleShift' | 'BothCommand' | 'BothOption' | 'BothShift';

export interface AppshotMonitorEvent {
    type: 'ready' | 'down' | 'error';
    hotkey?: AppshotHotkey;
    /** Present on 'down' events: the user's frontmost window captured at
     *  the instant the hotkey fired (Swift side, on the monitor thread).
     *  Lets the main process skip a second daemon RPC AND avoids the
     *  race where focus changes between key press and frontmost query. */
    frontmost?: AppshotFrontmostWindow;
    message?: string;
}

/** Late update emitted by the daemon after appshot_capture has already
 *  returned. The screenshot path lands quickly (CGWindowList ~5-20ms);
 *  the AX text outline can take 100-1000ms for big trees (Mail, Outlook),
 *  so we publish it out-of-band so the visual half doesn't wait. The
 *  hidden context map in the renderer is keyed by `imagePath` and gets
 *  the AX text dropped in whenever it resolves — by submit time it's
 *  almost always present. */
export interface AppshotUpdateEvent {
    type: 'axText';
    imagePath: string;
    axText: string;
}

export interface AppshotFrontmostWindow {
    found: boolean;
    bundleIdentifier?: string | null;
    name?: string;
    pid?: number;
    windowId?: number | null;
    windowTitle?: string | null;
    windowFrame?: { x: number; y: number; width: number; height: number } | null;
    iconDataURL?: string | null;
    scaleFactor?: number;
}

export interface AppshotCaptureResult {
    imagePath: string;
    width: number;
    height: number;
    scaleFactor: number;
    axText: string;
    app: AppshotFrontmostWindow & { found: true };
}

// -----------------------------------------------------------------------------
// Path resolution
//
// Dev: ./computer-use/Alma Computer Use.app — built by `pnpm build:computer-use`.
// Packaged: Resources/Alma Computer Use.app — bundled by electron-builder.
// -----------------------------------------------------------------------------

function resolveHelperBinary(): string | null {
    const candidates: string[] = [];

    // Contract tests stand a fake daemon in for the helper.
    if (process.env.ALMA_TEST_COMPUTER_USE_HELPER) candidates.push(process.env.ALMA_TEST_COMPUTER_USE_HELPER);

    // Packaged app (electron-builder copies to Contents/Resources/...)
    if (process.resourcesPath) {
        candidates.push(path.join(process.resourcesPath, 'Alma Computer Use.app', 'Contents', 'MacOS', 'AlmaComputerUse'));
    }

    // Dev — starting from this file's location, walk up to the repo root.
    try {
        const selfDir = path.dirname(fileURLToPath(import.meta.url));
        const devCandidates = [path.join(selfDir, '..', '..', 'computer-use'), path.join(selfDir, '..', '..', '..', 'computer-use')];
        for (const base of devCandidates) {
            candidates.push(path.join(base, 'Alma Computer Use.app', 'Contents', 'MacOS', 'AlmaComputerUse'));
        }
    } catch {
        // fileURLToPath can throw in some bundling scenarios; ignore.
    }

    // Dev fallback via Electron's app root (mirrors skillsManager).
    try {
        const appRoot = app.getAppPath();
        candidates.push(
            path.join(appRoot, 'computer-use', 'Alma Computer Use.app', 'Contents', 'MacOS', 'AlmaComputerUse'),
            path.join(appRoot, '..', 'computer-use', 'Alma Computer Use.app', 'Contents', 'MacOS', 'AlmaComputerUse')
        );
    } catch {
        /* app not ready yet during module import */
    }

    for (const p of candidates) {
        if (existsSync(p)) return p;
    }
    return null;
}

function defaultSocketPath(): string {
    // userData == ~/Library/Application Support/Alma on macOS. Elsewhere there
    // is no helper; the path just must not be a macOS folder in $HOME
    // (alma-releases#122). No mkdir here: constructing the manager must not
    // touch the disk — spawnDaemon creates the folder.
    const base = app.isReady() ? app.getPath('userData') : computerUseSocketDir(process.platform, os.homedir(), () => app.getPath('userData'));

    // One socket per helper BINARY, not one socket per machine.
    //
    // Every build of Alma used to meet at `computer-use.sock`, so whichever
    // daemon got there first answered for all of them. On a developer's machine
    // that means the installed app can end up talking to a dev-built helper —
    // which is ad-hoc signed while the shipped one carries a Developer ID, even
    // though both declare the identifier me.cyberkiller1999.astra.desk.computer-use. TCC keys
    // a grant to the signature, so the installed app's permission checks were
    // answered by a helper that can never hold one: no dialog, nothing in
    // System Settings, two permanent red crosses. Namespacing by binary path
    // makes the two physically unable to meet.
    const helper = resolveHelperBinary();
    if (!helper) return path.join(base, 'computer-use.sock');
    const tag = createHash('sha1').update(helper).digest('hex').slice(0, 8);
    return path.join(base, `computer-use-${tag}.sock`);
}

// -----------------------------------------------------------------------------
// Manager
// -----------------------------------------------------------------------------

/**
 * How long the helper daemon stays alive with no requests.
 *
 * Both spawn sites must pass the same value — the manager in the main process
 * and the MCP server in its own process — because whichever starts the daemon
 * first decides its lifetime for everyone. They previously passed 900 and 1800
 * while the binary defaulted to 600, so the effective idle timeout depended on
 * which one happened to win the race.
 */
export const CU_DAEMON_IDLE_SECONDS = 900;

const CONNECT_TIMEOUT_MS = 4_000;
const REQUEST_TIMEOUT_MS = 20_000;
const SHOT_TIMEOUT_MS = 30_000;

export type RemoteInputArgs =
    | {
          kind: 'pointer';
          action: 'move' | 'down' | 'up' | 'click' | 'double' | 'right' | 'middle';
          x: number;
          y: number;
          button?: 'left' | 'right' | 'middle';
          /** A press that starts a new click sequence (tap-and-drag selects by character). */
          fresh?: boolean;
          display_id?: number;
          window_id?: number;
      }
    | { kind: 'scroll'; x: number; y: number; dx: number; dy: number; display_id?: number; window_id?: number }
    /** The scroll area at x, y to `value` (0 top … 1 bottom): the phone's mirrored scrollbar (macOS). */
    | { kind: 'scroll_to'; x: number; y: number; value: number; display_id?: number; window_id?: number }
    /** `phase`: only the key's down or up half, for a key the phone holds (a game's). */
    | { kind: 'key'; key: string; phase?: 'down' | 'up'; display_id?: number; window_id?: number }
    | { kind: 'text'; text: string; display_id?: number; window_id?: number };

/** The vertical scrollbar of the scroll area under a point (RemoteScroll.swift). */
export interface RemoteScrollInfo {
    /** 0 at the top, 1 at the bottom. */
    value: number;
    /** The share of the content in view (0…1), when the app says. */
    visible?: number;
}

export interface RemoteCursorShape {
    ok: boolean;
    id?: string;
    png?: string;
    width?: number;
    height?: number;
    hot_x?: number;
    hot_y?: number;
    /** Accessibility's pointer size: the Mac draws the cursor this many times its point size (1 when absent). */
    scale?: number;
}

/** A window's frame in the Mac's global points, top-left origin. */
export interface WindowFrame {
    x: number;
    y: number;
    width: number;
    height: number;
}

export interface ScreenWindowRow {
    id: number;
    pid: number;
    app: string;
    bundleId?: string;
    title: string;
    x: number;
    y: number;
    width: number;
    height: number;
    displayId: number;
    focused?: boolean;
    icon?: string;
    thumb?: string;
    thumbWidth?: number;
    thumbHeight?: number;
}

export interface ShotWindowResult {
    path: string;
    width: number;
    height: number;
    /** Base64 JPEG returned in memory when requested with `inline: true` (absent on older helpers). */
    data?: string;
    window: { x: number; y: number; width: number; height: number; app: string; title: string; bundleId?: string; displayId: number };
}

type Cmd =
    | 'ping'
    | 'permissions'
    | 'grant'
    | 'apps'
    | 'list_apps'
    | 'launch_app'
    | 'windows'
    | 'snap'
    | 'get_app_state'
    | 'click'
    | 'perform_secondary_action'
    | 'drag'
    | 'type'
    | 'type_text'
    | 'press'
    | 'press_key'
    | 'set_value'
    | 'select_text'
    | 'scroll'
    | 'raise'
    | 'shot'
    | 'shot_display'
    | 'remote_input'
    | 'remote_scroll_info'
    | 'session_state'
    | 'screen_windows'
    | 'shot_window'
    | 'focus_window'
    | 'close_window'
    | 'fit_window'
    | 'place_window'
    | 'remote_cursor'
    | 'remote_cursor_shape'
    | 'remote_focus'
    | 'lock_screen'
    | 'unlock_screen'
    | 'lens'
    | 'appshot_monitor_start'
    | 'appshot_monitor_stop'
    | 'appshot_frontmost'
    | 'appshot_capture'
    | 'shutdown';

export type MouseButton = 'left' | 'right' | 'middle';
export type ClickStrategy = 'auto' | 'physical' | 'ax';

export interface ClickRefArgs {
    ref: string;
    strategy?: ClickStrategy;
    button?: MouseButton;
    click_count?: number;
    show_cursor?: boolean;
}

export interface ClickPixelArgs {
    x: number;
    y: number;
    pid?: number;
    button?: MouseButton;
    click_count?: number;
    show_cursor?: boolean;
}

export interface GetAppStateArgs {
    bundle?: string;
    pid?: number;
    window_id?: number;
    depth?: number;
    interactive_only?: boolean;
    include_screenshot?: boolean;
    screenshot_max_width?: number;
    screenshot_path?: string;
}

export interface DragArgs {
    start_x: number;
    start_y: number;
    end_x: number;
    end_y: number;
    pid?: number;
    button?: MouseButton;
    show_cursor?: boolean;
}

export interface TypeTextArgs {
    text: string;
    pid?: number;
    bundle?: string;
    ref?: string;
    input_method?: 'auto' | 'physical' | 'unicode' | 'ax';
    show_cursor?: boolean;
}

/** The connections beside the shared one (ComputerUseManager.callLane). */
type Lane = 'input' | 'aside' | 'session' | 'unlock';

class ComputerUseManager {
    private child: ChildProcess | null = null;
    /** The one connection the main process shares; see computerUseConnection.ts. */
    private conn: DaemonConnection | null = null;
    /**
     * Connections apart from the shared one (callLane): 'input' for the
     * phone's pointer and keys, 'aside' for the phone's scrollbar reads (an
     * AX walk that can take seconds, and on the shared connection held up
     * the screenshots behind it: "remote_scroll_info still running after
     * 2000ms", the phone's picture frozen meanwhile), 'session' for fast
     * lock-state polling, and 'unlock' for lock/unlock so neither queues
     * behind captures or blocks them while waiting on loginwindow.
     */
    private lanes = new Map<Lane, { conn: DaemonConnection | null; connecting: Promise<DaemonConnection | null> | null }>();
    private connecting: Promise<void> | null = null;
    private socketPath = defaultSocketPath();
    private appshotMonitorListeners = new Set<(e: AppshotMonitorEvent) => void>();
    private appshotUpdateListeners = new Set<(e: AppshotUpdateEvent) => void>();
    private disconnectListeners = new Set<() => void>();
    /** Alma is quitting: no new daemon may be spawned from a dying process. */
    private quitting = false;

    // -------- Public API --------

    isAvailable(): boolean {
        return process.platform === 'darwin' && resolveHelperBinary() !== null;
    }

    helperPath(): string | null {
        return resolveHelperBinary();
    }

    /**
     * go-bridge(computer-use): connect, spawning the daemon when none answers
     * (the daemon is multi-client), and say where its socket is. The Go
     * server then opens a connection of its own to that socket.
     */
    async ensureDaemon(): Promise<string> {
        await this.ensureConnected();
        return this.socketPath;
    }

    async ping(): Promise<{ version: string; uptime_s: number; pong: boolean }> {
        return this.call('ping') as Promise<{ version: string; uptime_s: number; pong: boolean }>;
    }

    async permissions(): Promise<{ accessibility: boolean; screen_recording: boolean }> {
        return this.call('permissions') as Promise<{ accessibility: boolean; screen_recording: boolean }>;
    }

    /** Triggers the macOS Accessibility permission dialog. Caller should poll
     * permissions() afterwards — the dialog is asynchronous. */
    async grant(): Promise<{ prompted: boolean; accessibility: boolean }> {
        return this.call('grant') as Promise<{ prompted: boolean; accessibility: boolean }>;
    }

    async apps(): Promise<{ apps: Array<{ bundle: string | null; name: string; pid: number; active: boolean }> }> {
        return this.call('apps') as Promise<{
            apps: Array<{ bundle: string | null; name: string; pid: number; active: boolean }>;
        }>;
    }

    async launchApp(bundle: string, activates = false) {
        return this.call('launch_app', { bundle, activates }) as Promise<{
            launched: boolean;
            activates: boolean;
            app: { bundle: string | null; name: string | null; pid: number };
        }>;
    }

    async listApps(args: { days?: number } = {}) {
        return this.call('list_apps', args) as Promise<{
            apps: Array<{
                bundle: string | null;
                name: string;
                pid: number | null;
                active: boolean;
                running: boolean;
                path: string | null;
                use_count: number | null;
                last_used_at: string | null;
            }>;
        }>;
    }

    async windows(args: { bundle?: string; pid?: number }) {
        return this.call('windows', args);
    }

    async snap(args: { bundle?: string; pid?: number; window_id?: number; depth?: number; interactive_only?: boolean }) {
        return this.call('snap', args);
    }

    async getAppState(args: GetAppStateArgs) {
        return this.call('get_app_state', args, SHOT_TIMEOUT_MS);
    }

    /**
     * Click an element by ref OR click at absolute pixel coordinates.
     * The two forms are distinguished by whether `ref` or `{x, y}` is present.
     */
    async click(args: ClickRefArgs | ClickPixelArgs) {
        return this.call('click', args);
    }

    async performSecondaryAction(args: { ref?: string; x?: number; y?: number; pid?: number; show_cursor?: boolean }) {
        return this.call('perform_secondary_action', args);
    }

    async drag(args: DragArgs) {
        return this.call('drag', args);
    }

    async type(ref: string, text: string, replace = true, showCursor = true) {
        return this.call('type', { ref, text, replace, show_cursor: showCursor });
    }

    async typeText(args: TypeTextArgs) {
        return this.call('type_text', args);
    }

    async press(ref: string, key: string, showCursor = true) {
        return this.call('press', { ref, key, show_cursor: showCursor });
    }

    async pressKey(combo: string, pid?: number) {
        return this.call('press_key', { key: combo, pid });
    }

    /** Codex parity: select text (or place the cursor beside it) in an editable element. */
    async selectText(args: { ref: string; text: string; prefix?: string; suffix?: string; selection_type?: 'text' | 'cursor_before' | 'cursor_after' }) {
        return this.call('select_text', args);
    }

    async setValue(ref: string, value: string | number | boolean) {
        return this.call('set_value', { ref, value });
    }

    async scroll(ref: string, direction: 'up' | 'down' | 'left' | 'right', pages = 1, showCursor = true) {
        return this.call('scroll', { ref, direction, pages, show_cursor: showCursor });
    }

    async lens(enabled?: boolean) {
        return this.call('lens', enabled === undefined ? {} : { enabled });
    }

    async raise(args: { bundle?: string; pid?: number; window_id?: number }) {
        return this.call('raise', args);
    }

    /** Window screenshot (by window id, or the first window of a bundle/pid). */
    async shot(args: { window_id?: number; bundle?: string; pid?: number; out: string; max_width?: number }): Promise<{
        path: string;
        width: number;
        height: number;
        /** Agent's last action point as 0…1 fractions of this capture, when it falls inside. */
        cursor?: { x: number; y: number };
    }> {
        return this.call('shot', args, SHOT_TIMEOUT_MS) as Promise<{ path: string; width: number; height: number; cursor?: { x: number; y: number } }>;
    }

    /**
     * Full-display screenshot. Capture + JPEG encode happen inside the daemon
     * process, so the Electron main process never blocks on the screen grab or
     * the encode. Used by the Activity Recorder (see activityRecorderService).
     * `quality` is 0.0–1.0 JPEG compression factor.
     */
    /**
     * Human remote control from the phone (`/ws/screen`): posts through the
     * global HID tap and moves the real cursor on purpose. Coordinates are
     * 0…1 fractions of the display's bounds.
     */
    async remoteInput(args: RemoteInputArgs): Promise<{ ok: boolean; display: { id: number; width: number; height: number }; scroll?: RemoteScrollInfo | null }> {
        // Its own connection: the daemon answers one connection's requests
        // in turn, and on the shared one a scroll step waited out whatever
        // screenshot was being taken (the phone's scrollbar felt sticky).
        return this.callLane('input', 'remote_input', args) as Promise<{
            ok: boolean;
            display: { id: number; width: number; height: number };
            scroll?: RemoteScrollInfo | null;
        }>;
    }

    /**
     * The scrollbar of the scroll area at x, y (0…1 fractions of the display
     * or window), for the phone's own to mirror; null where none is found.
     */
    async remoteScrollInfo(args: { x: number; y: number; display_id?: number; window_id?: number }): Promise<RemoteScrollInfo | null> {
        // Its own connection: a slow AX walk holds up only the next scrollbar read.
        const r = (await this.callLane('aside', 'remote_scroll_info', args, 2000)) as { scroll?: RemoteScrollInfo | null };
        return r?.scroll ?? null;
    }

    /**
     * Hide or show the Mac's own cursor while the phone draws the pointer
     * itself (mouse mode). A hide lapses after a few seconds unless renewed.
     */
    async remoteCursor(hidden: boolean): Promise<{ ok: boolean }> {
        return this.call('remote_cursor', { hidden }, 3000) as Promise<{ ok: boolean }>;
    }

    /**
     * What the Mac's cursor looks like now (I-beam, hand, resize arrow…), for
     * the pointer the phone draws itself. Pass the id already held: the same
     * shape comes back without `png`. Sizes and hotspot are in points; the PNG
     * is drawn at 2×.
     */
    async remoteCursorShape(known?: string): Promise<RemoteCursorShape> {
        return this.call('remote_cursor_shape', known ? { known } : {}, 1500) as Promise<RemoteCursorShape>;
    }

    /** Whether the keyboard focus is in something that takes text (and whether it is a password field). */
    async remoteFocus(): Promise<{ editable: boolean; secure: boolean }> {
        return this.call('remote_focus', {}, 3000) as Promise<{ editable: boolean; secure: boolean }>;
    }

    /** The Dock onto the phone's display (Fit to phone), as a push against its edge would bring it. */
    async remoteDock(displayId: number): Promise<{ ok: boolean; moved?: boolean }> {
        return this.call('remote_dock', { display_id: displayId }, 5000) as Promise<{ ok: boolean; moved?: boolean }>;
    }

    /** Every ordinary on-screen window, front to back, for the phone's window picker. */
    async screenWindows(args: { icons?: boolean; thumb_width?: number } = {}): Promise<{ windows: ScreenWindowRow[] }> {
        return this.call('screen_windows', args, 8000) as Promise<{ windows: ScreenWindowRow[] }>;
    }

    /** One window alone as a JPEG, and where it sits now (remote control of a single window). */
    async shotWindow(
        args: { out: string; window_id: number; max_width?: number; quality?: number; inline?: boolean },
        opts: { signal?: AbortSignal; timeoutMs?: number } = {}
    ): Promise<ShotWindowResult> {
        return this.call('shot_window', args, opts.timeoutMs ?? SHOT_TIMEOUT_MS, opts.signal) as Promise<ShotWindowResult>;
    }

    async focusWindow(windowId: number): Promise<{ ok: boolean }> {
        // Dedicated input lane so switching apps from the phone never queues
        // behind a slow screenshot or AX snapshot on the shared connection.
        return this.callLane('input', 'focus_window', { window_id: windowId }, 5000) as Promise<{ ok: boolean }>;
    }

    /** Presses the window's own close button (the app may ask to save first). */
    async closeWindow(windowId: number): Promise<{ ok: boolean }> {
        return this.call('close_window', { window_id: windowId }, 5000) as Promise<{ ok: boolean }>;
    }

    /**
     * The window at the phone's shape (`width`×`height` points, cut to its
     * screen's room): where it was, and where it is now.
     */
    async fitWindow(windowId: number, width: number, height: number): Promise<{ before: WindowFrame; frame: WindowFrame }> {
        return this.call('fit_window', { window_id: windowId, width, height }, 5000) as Promise<{ before: WindowFrame; frame: WindowFrame }>;
    }

    /** The window back at `frame`, unless it is no longer at `expect` (moved at the Mac since). */
    async placeWindow(windowId: number, frame: WindowFrame, expect?: WindowFrame): Promise<{ placed: boolean }> {
        const flat = (k: string, r: WindowFrame) => ({ [`${k}_x`]: r.x, [`${k}_y`]: r.y, [`${k}_width`]: r.width, [`${k}_height`]: r.height });
        return this.call('place_window', { window_id: windowId, ...flat('frame', frame), ...(expect ? flat('expect', expect) : {}) }, 5000) as Promise<{
            placed: boolean;
        }>;
    }

    /** Whether the Mac's session sits behind the lock screen. */
    async sessionState(wake = false, opts: { signal?: AbortSignal } = {}): Promise<{ locked: boolean }> {
        return this.callLane('session', 'session_state', wake ? { wake: true } : {}, 3000, opts.signal) as Promise<{ locked: boolean }>;
    }

    async lockScreen(): Promise<{ ok: boolean }> {
        return this.callLane('unlock', 'lock_screen', {}, 5000) as Promise<{ ok: boolean }>;
    }

    /**
     * Unlock from the phone: the helper wakes the display and puts the
     * password into loginwindow. The password is passed through, never
     * stored or logged.
     */
    async unlockScreen(password: string): Promise<{ ok: boolean; outcome: 'unlocked' | 'not_locked' | 'still_locked'; locked: boolean }> {
        return this.callLane('unlock', 'unlock_screen', { password }, 25_000) as Promise<{
            ok: boolean;
            outcome: 'unlocked' | 'not_locked' | 'still_locked';
            locked: boolean;
        }>;
    }

    async shotDisplay(
        args: {
            out: string;
            max_width?: number;
            display_id?: number;
            quality?: number;
            /** false leaves the Mac's cursor out of the picture (the phone draws its own pointer). */
            shows_cursor?: boolean;
            /** One WindowServer copy of the display instead of a ScreenCaptureKit stream per picture (no cursor); for the Activity Recorder. */
            one_shot?: boolean;
            /** Return base64 JPEG in `data` without writing `out` to disk (falls back to `out` on older helpers). */
            inline?: boolean;
        },
        opts: { signal?: AbortSignal; timeoutMs?: number } = {}
    ): Promise<{ path: string; width: number; height: number; data?: string; cursor?: { x: number; y: number }; shows_cursor?: boolean }> {
        return this.call('shot_display', args, opts.timeoutMs ?? SHOT_TIMEOUT_MS, opts.signal) as Promise<{
            path: string;
            width: number;
            height: number;
            data?: string;
            cursor?: { x: number; y: number };
            /** Whether the picture has the Mac's cursor in it; absent from a helper that cannot leave it out. */
            shows_cursor?: boolean;
        }>;
    }

    // --- Appshots --------------------------------------------------------
    // Mirror of Codex's "double-modifier hotkey to attach the frontmost
    // window" feature. The Swift daemon owns the CGEventTap and the
    // ScreenCaptureKit shot; the manager exposes a typed JS surface.

    /**
     * Start or switch the bare-modifier hotkey monitor. Pass `null` to
     * disable. Calling subscribes the connection to `appshot.monitor`
     * events — listeners attached via `onAppshotMonitorEvent` fire on
     * each `ready` / `down`. The daemon stops the CGEventTap once no
     * connection is subscribed.
     */
    async appshotMonitorStart(hotkey: AppshotHotkey | null) {
        return this.call('appshot_monitor_start', { hotkey: hotkey ?? '' }) as Promise<{
            started: boolean;
            hotkey: AppshotHotkey | null;
            supported: boolean;
            error: string | null;
        }>;
    }

    async appshotMonitorStop() {
        return this.call('appshot_monitor_stop') as Promise<{ stopped: boolean }>;
    }

    /** One-shot: returns metadata of the user's frontmost (non-Alma) window. */
    async appshotFrontmost(excludeBundleId?: string): Promise<AppshotFrontmostWindow> {
        return this.call('appshot_frontmost', { exclude_bundle_id: excludeBundleId }) as Promise<AppshotFrontmostWindow>;
    }

    /**
     * Capture the target window. Returns the screenshot path + an AX text
     * outline + the app metadata. Defaults to the *current* frontmost
     * window if no bundle/pid/window_id is provided.
     */
    async appshotCapture(args: { bundle?: string; pid?: number; window_id?: number; out_dir?: string; max_width?: number }): Promise<AppshotCaptureResult> {
        return this.call('appshot_capture', args, SHOT_TIMEOUT_MS) as Promise<AppshotCaptureResult>;
    }

    /** Subscribe to monitor events. Returns an unsubscriber. */
    onAppshotMonitorEvent(listener: (e: AppshotMonitorEvent) => void): () => void {
        this.appshotMonitorListeners.add(listener);
        return () => this.appshotMonitorListeners.delete(listener);
    }

    /** Subscribe to late capture updates (axText). Returns an unsubscriber. */
    onAppshotUpdateEvent(listener: (e: AppshotUpdateEvent) => void): () => void {
        this.appshotUpdateListeners.add(listener);
        return () => this.appshotUpdateListeners.delete(listener);
    }

    /**
     * Fires whenever the daemon socket drops (daemon crash, kill, or — once
     * the idle-shutdown guard for an armed monitor is in place — an unexpected
     * exit). Long-lived features like the Appshots hotkey monitor live INSIDE
     * the daemon process, so a drop silently kills them; subscribers use this
     * to re-arm on the next connection. Returns an unsubscriber.
     */
    onDisconnect(listener: () => void): () => void {
        this.disconnectListeners.add(listener);
        return () => this.disconnectListeners.delete(listener);
    }

    markQuitting() {
        this.quitting = true;
    }

    async shutdown(): Promise<void> {
        if (!this.conn && !this.child) return;
        try {
            await this.call('shutdown', {}, 2_000);
        } catch {
            // Expected: server exits mid-request.
        }
        this.teardown();
    }

    // -------- Internal --------

    private async call(cmd: Cmd, args: object = {}, timeoutMs = REQUEST_TIMEOUT_MS, signal?: AbortSignal): Promise<unknown> {
        if (process.platform !== 'darwin') {
            throw new ComputerUseError({
                code: 'unsupported_platform',
                // A web page here (a cloud desktop or video stream drawn in a
                // canvas too) takes the built-in browser's trusted mouse and
                // keys instead (Discord: Hileb).
                message:
                    'computer-use is macOS only (v1). For a web page, including a remote desktop or video stream shown in one, open it in the built-in browser and use its mouse and keys: `alma iab screenshot`, then `alma iab cua click <x> <y>`, `alma iab cua type <text>`, `alma iab cua keypress <key[+key]>` (see the browser skill).',
            });
        }
        await this.ensureConnected();
        return this.send(cmd, args, timeoutMs, signal);
    }

    /**
     * One request on the shared connection. A timeout (or `signal`) cancels
     * this request alone; the connection is rebuilt only when the daemon is
     * wedged on a single request (DaemonConnection's head watchdog).
     */
    private send(cmd: Cmd, args: object, timeoutMs: number, signal?: AbortSignal): Promise<unknown> {
        const conn = this.conn;
        if (!conn || !conn.usable) {
            return Promise.reject(new ComputerUseError({ code: 'connection_reset', message: `computer-use connection was reset before ${cmd} was sent` }));
        }
        return conn.request(cmd, args, { timeoutMs, signal });
    }

    /**
     * A request on a lane: another connection to the same daemon, so the
     * phone's pointer and scroll ('input') and its scrollbar reads ('aside')
     * never queue behind a capture or an AX walk on the shared one, nor
     * behind each other. The shared connection still vets and spawns the
     * daemon; a lane that can't open falls back to it.
     */
    private async callLane(name: Lane, cmd: Cmd, args: object, timeoutMs = REQUEST_TIMEOUT_MS, signal?: AbortSignal): Promise<unknown> {
        if (process.platform !== 'darwin') return this.call(cmd, args, timeoutMs, signal);
        await this.ensureConnected();
        const lane = await this.ensureLane(name).catch(() => null);
        if (!lane) return this.send(cmd, args, timeoutMs, signal);
        return lane.request(cmd, args, { timeoutMs, signal });
    }

    private ensureLane(name: Lane): Promise<DaemonConnection | null> {
        let l = this.lanes.get(name);
        if (!l) {
            l = { conn: null, connecting: null };
            this.lanes.set(name, l);
        }
        const lane = l;
        if (lane.conn?.usable) return Promise.resolve(lane.conn);
        if (lane.connecting) return lane.connecting;
        lane.connecting = new Promise<DaemonConnection | null>(resolve => {
            const s = createConnection({ path: this.socketPath });
            s.once('error', () => {
                s.removeAllListeners();
                s.destroy();
                resolve(null);
            });
            s.once('connect', () => {
                s.removeAllListeners('error');
                const conn: DaemonConnection = new DaemonConnection(s, {
                    onClose: () => {
                        if (lane.conn === conn) lane.conn = null;
                    },
                    log: line => process.stderr.write(line + '\n'),
                });
                lane.conn = conn;
                resolve(conn);
            });
        }).finally(() => {
            lane.connecting = null;
        });
        return lane.connecting;
    }

    private async ensureConnected(): Promise<void> {
        if (this.conn?.usable) return;
        if (this.connecting) return this.connecting;
        if (this.quitting) {
            // A daemon spawned now would outlive this process, and macOS keeps
            // charging its permissions to the dead one (see adoptOrReplace).
            throw new ComputerUseError({ code: 'helper_stopped', message: 'Alma is quitting.' });
        }

        this.connecting = (async () => {
            const helper = resolveHelperBinary();
            if (!helper) {
                throw new ComputerUseError({
                    code: 'helper_missing',
                    message: 'Alma Computer Use helper not found. Run `pnpm build:computer-use` or reinstall Alma.',
                });
            }

            // Try an existing daemon first — another Alma window might have
            // already started one.
            try {
                await this.connectOnce();
                if (await this.adoptOrReplace()) return;
            } catch {
                // Never keep a daemon that could not be vetted: the poll
                // below would otherwise find it still on the socket before
                // ours replaces it, and adopt it after all.
                this.conn?.close();
                this.conn = null;
            }

            this.spawnDaemon(helper);

            // Wait for the socket to appear and accept connections. The helper
            // logs "daemon listening on …" when ready; we just poll the socket.
            const deadline = Date.now() + CONNECT_TIMEOUT_MS;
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
            throw new ComputerUseError({
                code: 'helper_unreachable',
                message: `Failed to connect to computer-use daemon at ${this.socketPath}: ${String(lastErr)}`,
            });
        })().finally(() => {
            this.connecting = null;
        });

        return this.connecting;
    }

    /**
     * A daemon this process did not start may belong to an Alma that has since
     * quit — typically one spawned while the old version was quitting for an
     * update. macOS attributes the helper's Screen Recording and Accessibility
     * to the process that launched it, so such an orphan is refused (or hangs
     * inside ScreenCaptureKit) for good even though Alma itself holds both
     * grants: the phone's remote screen then never gets a frame. Keep a daemon
     * only when it has every permission Alma has; otherwise stop it so the
     * caller spawns one of our own. Returns true to keep the connection.
     */
    private async adoptOrReplace(): Promise<boolean> {
        if (this.child) return true;
        // Each read on its own: one the host lacks (the headless shim had no
        // isTrustedAccessibilityClient) must not skip the check altogether.
        let appScreen = false;
        let appAX = false;
        try {
            appScreen = systemPreferences.getMediaAccessStatus('screen') === 'granted';
        } catch {
            /* unknown: not required of the daemon */
        }
        try {
            appAX = systemPreferences.isTrustedAccessibilityClient(false);
        } catch {
            /* unknown: not required of the daemon */
        }
        if (!appScreen && !appAX) return true;
        let perms: { accessibility?: boolean; screen_recording?: boolean };
        try {
            perms = (await this.send('permissions', {}, 3_000)) as typeof perms;
        } catch {
            perms = {};
        }
        if ((!appScreen || perms.screen_recording) && (!appAX || perms.accessibility)) return true;
        process.stderr.write(`[computer-use] replacing a daemon this process did not start (screen=${perms.screen_recording} ax=${perms.accessibility})\n`);
        try {
            await this.send('shutdown', {}, 2_000);
        } catch {
            // Expected: the daemon exits mid-request.
        }
        this.conn?.close();
        this.conn = null;
        // Let it unlink its socket before ours binds the same path.
        await new Promise(r => setTimeout(r, 300));
        return false;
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
                const conn: DaemonConnection = new DaemonConnection(s, {
                    onEvent: evt => this.dispatchEvent(evt),
                    onClose: () => this.onConnectionClosed(conn),
                    log: line => process.stderr.write(line + '\n'),
                });
                this.conn = conn;
                resolve();
            });
        });
    }

    private onConnectionClosed(conn: DaemonConnection) {
        if (this.conn === conn) this.conn = null;
        // Notify long-lived-feature owners (e.g. Appshots) that the connection
        // — and the daemon-side subscriptions tied to it, like the CGEventTap's
        // events — is gone, so they can re-arm on the next connection.
        for (const listener of this.disconnectListeners) {
            try {
                listener();
            } catch (e) {
                process.stderr.write(`[computer-use] disconnect listener threw: ${String(e)}\n`);
            }
        }
    }

    private dispatchEvent(evt: WireEvent) {
        if (evt.topic === 'appshot.monitor') {
            const payload = evt.payload as AppshotMonitorEvent;
            for (const listener of this.appshotMonitorListeners) {
                try {
                    listener(payload);
                } catch (e) {
                    process.stderr.write(`[computer-use] appshot listener threw: ${String(e)}\n`);
                }
            }
        } else if (evt.topic === 'appshot.update') {
            const payload = evt.payload as AppshotUpdateEvent;
            for (const listener of this.appshotUpdateListeners) {
                try {
                    listener(payload);
                } catch (e) {
                    process.stderr.write(`[computer-use] appshot.update listener threw: ${String(e)}\n`);
                }
            }
        }
    }

    private spawnDaemon(binary: string) {
        try {
            mkdirSync(path.dirname(this.socketPath), { recursive: true });
            const child = spawn(binary, ['daemon', '--socket', this.socketPath, '--idle-seconds', String(CU_DAEMON_IDLE_SECONDS)], {
                stdio: ['ignore', 'pipe', 'pipe'],
                detached: false,
            });
            // Pipe daemon stderr to main log for debugging; keep stdout for future.
            child.stderr?.on('data', (buf: Buffer) => {
                process.stderr.write(buf);
            });
            child.on('exit', (code, sig) => {
                if (this.child === child) this.child = null;
                // A crash ends by signal (code null): log that too, or a dying
                // helper looks exactly like an idle exit.
                if (code !== 0) {
                    process.stderr.write(`[computer-use] daemon exited code=${code} sig=${sig}\n`);
                }
            });
            this.child = child;
        } catch (e) {
            throw new ComputerUseError({
                code: 'spawn_failed',
                message: `Failed to spawn computer-use daemon: ${String(e)}`,
            });
        }
    }

    private teardown() {
        const conn = this.conn;
        this.conn = null;
        conn?.close({ code: 'helper_stopped', message: 'daemon stopped.' });
        for (const lane of this.lanes.values()) {
            const c = lane.conn;
            lane.conn = null;
            c?.close({ code: 'helper_stopped', message: 'daemon stopped.' });
        }
        try {
            this.child?.kill('SIGTERM');
        } catch {
            /* empty */
        }
        this.child = null;
    }
}

export const computerUseManager = new ComputerUseManager();

/**
 * Stops the daemon before this process exits, bounded by `timeoutMs`. The
 * headless server (the native app's backend) calls it on SIGINT/SIGTERM,
 * where the shim's `app` never emits before-quit: without it every quit —
 * an update's above all — left the helper running, attributed by macOS to
 * the Alma that had quit, and the next Alma's remote screen adopted it.
 */
export async function stopComputerUseForExit(timeoutMs = 2_000): Promise<void> {
    computerUseManager.markQuitting();
    let timer: NodeJS.Timeout | undefined;
    await Promise.race([
        computerUseManager.shutdown().catch(() => {}),
        new Promise<void>(resolve => {
            timer = setTimeout(resolve, timeoutMs);
        }),
    ]);
    if (timer) clearTimeout(timer);
}

// Tear down on app quit so we don't leak a daemon when the user closes Alma.
if (app && typeof app.on === 'function') {
    app.on('before-quit', () => {
        computerUseManager.markQuitting();
        computerUseManager.shutdown().catch(() => {});
    });
}
