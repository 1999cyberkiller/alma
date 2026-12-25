/* eslint-disable @typescript-eslint/no-unused-vars, @typescript-eslint/no-explicit-any, @typescript-eslint/ban-types, prettier/prettier */
/**
 * Electron API shim for headless (non-Electron) environments.
 *
 * When bundled with esbuild, this module replaces `import { ... } from 'electron'`
 * so the server can run under plain Node.js without Electron installed.
 *
 * Only the APIs actually used by the server dependency tree are shimmed.
 */

import os from 'node:os';
import path from 'node:path';
import { listNativeCaptureSources, setNativeKeepAwake } from '../window-capture-native-host';
import { nativeImage } from './native-image';
import { createSafeStorage } from './safe-storage';
import { hardExit } from './hard-exit';

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

function getDefaultUserDataPath(): string {
    if (process.env.ALMA_DATA_DIR) return process.env.ALMA_DATA_DIR;
    switch (process.platform) {
        case 'darwin':
            return path.join(os.homedir(), 'Library', 'Application Support', 'astra-app');
        case 'win32':
            return path.join(process.env.APPDATA || path.join(os.homedir(), 'AppData', 'Roaming'), 'astra-app');
        default:
            // Linux / FreeBSD — follow XDG
            return path.join(process.env.XDG_DATA_HOME || path.join(os.homedir(), '.local', 'share'), 'astra-app');
    }
}

// ---------------------------------------------------------------------------
// app
// ---------------------------------------------------------------------------

export const app = {
    getPath(name: string): string {
        switch (name) {
            case 'userData':
                return getDefaultUserDataPath();
            case 'logs':
                // userData/logs: the folder the app's "Open Log Folder" opens
                // (desktop-native fa6LogDir). Unnamed, it was the server's
                // working directory, so screen-sharing.log was nowhere to find.
                return path.join(getDefaultUserDataPath(), 'logs');
            case 'home':
                return os.homedir();
            case 'appData':
                return process.env.APPDATA || path.join(os.homedir(), '.config');
            case 'exe':
                return process.execPath;
            case 'temp':
                return os.tmpdir();
            case 'documents':
                return path.join(os.homedir(), 'Documents');
            case 'downloads':
                return path.join(os.homedir(), 'Downloads');
            default:
                return process.cwd();
        }
    },
    getAppPath(): string {
        return process.env.ALMA_APP_PATH || process.cwd();
    },
    getName(): string {
        return 'alma';
    },
    getVersion(): string {
        return process.env.ALMA_VERSION || '0.0.0-headless';
    },
    getLocale(): string {
        return Intl.DateTimeFormat().resolvedOptions().locale || 'en-US';
    },
    isPackaged: false,
    isReady(): boolean {
        return true;
    },
    whenReady(): Promise<void> {
        return Promise.resolve();
    },
    quit(): void {
        hardExit(0);
    },
    on(_event: string, _handler: (...args: any[]) => void) {
        return app;
    },
    once(_event: string, _handler: (...args: any[]) => void) {
        return app;
    },
    removeListener(_event: string, _handler: (...args: any[]) => void) {
        return app;
    },
    requestSingleInstanceLock(): boolean {
        return true;
    },
    setLoginItemSettings(): void {},
    getLoginItemSettings() {
        return { openAtLogin: false };
    },
    commandLine: {
        appendSwitch(_key: string, _value?: string) {},
    },
};

// ---------------------------------------------------------------------------
// BrowserWindow
// ---------------------------------------------------------------------------

class BrowserWindowShim {
    static _instances: BrowserWindowShim[] = [];
    id = 0;
    // Nothing loads in a headless window: a caller that reads the page gets
    // an empty one, and a script a clear error rather than "not a function".
    webContents: WebContents = {
        id: 0,
        debugger: {
            attach() {},
            detach() {},
            isAttached() { return false; },
            sendCommand: async () => ({}),
            on() { return this; },
            off() { return this; },
            removeListener() { return this; },
        },
        send(_channel: string, ..._args: unknown[]) {},
        on(_event: string, _handler: (...args: unknown[]) => void) { return this; },
        once(_event: string, _handler: (...args: unknown[]) => void) { return this; },
        removeListener(_event: string, _handler: (...args: unknown[]) => void) { return this; },
        getTitle() { return ''; },
        getURL() { return ''; },
        loadURL: async () => {},
        reload() {},
        goBack() {},
        goForward() {},
        canGoBack() { return false; },
        canGoForward() { return false; },
        capturePage: async () => nativeImage.createEmpty(),
        sendInputEvent() {},
        isDestroyed() { return true; },
        isLoading() { return false; },
        stop() {},
        executeJavaScript(_code: string) {
            return Promise.reject(new Error('No web page can run in the headless server.'));
        },
        session: session.defaultSession,
    };

    constructor(_opts?: any) {
        // Don't throw — some code paths construct BrowserWindow defensively
        console.warn('[headless] BrowserWindow created in headless mode — no GUI available');
    }

    static getAllWindows(): BrowserWindowShim[] {
        return [];
    }

    static getFocusedWindow(): BrowserWindowShim | null {
        return null;
    }

    static fromWebContents(_wc: any): BrowserWindowShim | null {
        return null;
    }

    loadURL(_url: string) { return Promise.resolve(); }
    loadFile(_path: string) { return Promise.resolve(); }
    show() {}
    hide() {}
    close() {}
    destroy() {}
    isDestroyed() { return true; }
    isVisible() { return false; }
    setTitle(_t: string) {}
    getTitle() { return ''; }
    getBounds() { return { x: 0, y: 0, width: 0, height: 0 }; }
    getContentBounds() { return { x: 0, y: 0, width: 0, height: 0 }; }
    setBounds(_b: unknown) {}
    setVisibleOnAllWorkspaces(_visible: boolean, _opts?: unknown) {}
    setAlwaysOnTop(_flag: boolean, _level?: string) {}
    isMinimized() { return false; }
    restore() {}
    showInactive() {}
    getMediaSourceId() { return ''; }
    setIgnoreMouseEvents(_ignore: boolean, _opts?: unknown) {}
    setResizable(_resizable: boolean) {}
    setMinimumSize(_w: number, _h: number) {}
    center() {}
    moveTop() {}
    focus() {}
    setOpacity(_opacity: number) {}
    on(_event: string, _handler: (...args: any[]) => void) { return this; }
    off(_event: string, _handler: (...args: any[]) => void) { return this; }
    once(_event: string, _handler: (...args: any[]) => void) { return this; }
    removeListener(_event: string, _handler: (...args: any[]) => void) { return this; }
}

export type BrowserWindow = BrowserWindowShim;
export const BrowserWindow = BrowserWindowShim as unknown as typeof BrowserWindowShim;

// ---------------------------------------------------------------------------
// ipcMain
// ---------------------------------------------------------------------------

const ipcHandlers = new Map<string, Function>();

export const ipcMain = {
    handle(channel: string, handler: Function) {
        ipcHandlers.set(channel, handler);
    },
    handleOnce(channel: string, handler: Function) {
        ipcHandlers.set(channel, handler);
    },
    removeHandler(channel: string) {
        ipcHandlers.delete(channel);
    },
    on(_channel: string, _handler: Function) {
        return ipcMain;
    },
    once(_channel: string, _handler: Function) {
        return ipcMain;
    },
    removeListener(_channel: string, _handler: Function) {
        return ipcMain;
    },
    removeAllListeners(_channel?: string) {
        return ipcMain;
    },
};

// ---------------------------------------------------------------------------
// safeStorage
// ---------------------------------------------------------------------------

// Stays key-less: the OAuth/MCP/Copilot token stores it serves are also
// read and written by the Go server (server-go mcpoauth, claudesub) in
// their plain form.
export const safeStorage = {
    isEncryptionAvailable(): boolean {
        return false;
    },
    encryptString(plainText: string): Buffer {
        // Fallback: base64 encode (NOT secure — used only when safeStorage unavailable)
        return Buffer.from(plainText, 'utf-8');
    },
    decryptString(encrypted: Buffer): string {
        return encrypted.toString('utf-8');
    },
};

/**
 * Real OS-backed encryption for the secrets table (secretsService): the
 * native app's keychain key, ALMA_SAFE_STORAGE_KEY. See ./safe-storage.ts.
 * Not part of Electron's API; secretsService falls back to safeStorage.
 */
export const keychainSafeStorage = createSafeStorage(process.env);

// ---------------------------------------------------------------------------
// shell
// ---------------------------------------------------------------------------

export const shell = {
    async openExternal(url: string): Promise<void> {
        console.log(`[headless] openExternal: ${url}`);
    },
    async openPath(path: string): Promise<string> {
        console.log(`[headless] openPath: ${path}`);
        return '';
    },
    showItemInFolder(fullPath: string): void {
        console.log(`[headless] showItemInFolder: ${fullPath}`);
    },
    async trashItem(item: string): Promise<void> {
        console.log(`[headless] trashItem: ${item}`);
        // Test-only (the contract suite, ALMA_TEST_AUTH_BASE): the move the
        // Go server's internal/trash makes (a first name in the home trash),
        // so a deleted chat's folder can be checked on both servers; never
        // set in the app.
        if (process.env.ALMA_TEST_AUTH_BASE) {
            const fs = await import('node:fs');
            const xdg = process.env.XDG_DATA_HOME;
            const dir = process.platform === 'darwin'
                ? path.join(os.homedir(), '.Trash')
                : path.join(xdg && path.isAbsolute(xdg) ? xdg : path.join(os.homedir(), '.local', 'share'), 'Trash', 'files');
            fs.mkdirSync(dir, { recursive: true });
            fs.renameSync(item, path.join(dir, path.basename(item)));
        }
    },
};

// ---------------------------------------------------------------------------
// net
// ---------------------------------------------------------------------------

export const net = {
    fetch: globalThis.fetch.bind(globalThis),
    isOnline(): boolean {
        return true;
    },
};

// ---------------------------------------------------------------------------
// session
// ---------------------------------------------------------------------------

const noopWebRequest = {
    onBeforeSendHeaders(_filter: any, _handler?: any) {},
    onHeadersReceived(_filter: any, _handler?: any) {},
    onBeforeRequest(_filter: any, _handler?: any) {},
};

export const session = {
    defaultSession: {
        webRequest: noopWebRequest,
        setProxy: async (_config: any) => {},
        resolveProxy: async (_url: string) => 'DIRECT',
        clearCache: async () => {},
        clearStorageData: async () => {},
        cookies: {
            get: async () => [],
            set: async () => {},
            remove: async () => {},
        },
    },
    fromPartition(_partition: string) {
        return session.defaultSession;
    },
};

// ---------------------------------------------------------------------------
// clipboard
// ---------------------------------------------------------------------------

export const clipboard = {
    readText(): string { return ''; },
    writeText(_text: string): void {},
    readHTML(): string { return ''; },
    writeHTML(_html: string): void {},
    readImage(): any { return null; },
    writeImage(_image: any): void {},
    clear(): void {},
};

// ---------------------------------------------------------------------------
// dialog
// ---------------------------------------------------------------------------

export const dialog = {
    async showOpenDialog(_opts?: any): Promise<{ canceled: boolean; filePaths: string[] }> {
        return { canceled: true, filePaths: [] };
    },
    async showSaveDialog(_opts?: any): Promise<{ canceled: boolean; filePath?: string }> {
        return { canceled: true };
    },
    async showMessageBox(_opts?: any): Promise<{ response: number }> {
        return { response: 0 };
    },
    showErrorBox(title: string, content: string): void {
        console.error(`[headless] Error: ${title}\n${content}`);
    },
};

// ---------------------------------------------------------------------------
// nativeImage
// ---------------------------------------------------------------------------

export { nativeImage };

// ---------------------------------------------------------------------------
// Other no-op exports
// ---------------------------------------------------------------------------

export const globalShortcut = {
    register(_accelerator: string, _callback: () => void): boolean { return false; },
    unregister(_accelerator: string): void {},
    unregisterAll(): void {},
    isRegistered(_accelerator: string): boolean { return false; },
};

export const systemPreferences = {
    // Screen Recording as the native app holds it (its power feed), granted
    // without the app, as before.
    getMediaAccessStatus(mediaType: string): string {
        if (mediaType === 'screen' && nativeScreenAccess !== null) return nativeScreenAccess ? 'granted' : 'denied';
        return 'granted';
    },
    // Accessibility as the native app holds it (its power feed). The app
    // does the asking, so `prompt` only reads; without the feed, false.
    // Missing, every caller threw: computerUseManager's adoptOrReplace among
    // them, which then kept the daemon an Alma that quit for an update left
    // behind, and the phone's remote screen was refused for good.
    isTrustedAccessibilityClient(_prompt?: boolean): boolean {
        return nativeAccessibility === true;
    },
    askForMediaAccess: async (_mediaType: string): Promise<boolean> => true,
    getColor(_color: string): string { return '#000000'; },
    getAccentColor(): string { return '0000ff'; },
};

export const Menu = {
    buildFromTemplate(_template: any[]): any { return {}; },
    setApplicationMenu(_menu: any): void {},
    getApplicationMenu(): any { return null; },
};

export const Tray = class {
    constructor(_image: any) {}
    setToolTip(_tooltip: string) {}
    setContextMenu(_menu: any) {}
    on(_event: string, _handler: (...args: any[]) => void) { return this; }
    destroy() {}
};

// The displays as the native app sees them (its power feed); without the
// app, one made-up 1920x1080 display, as before.
interface ShimRect { x: number; y: number; width: number; height: number }
interface ShimDisplay {
    id: number;
    label: string;
    bounds: ShimRect;
    workArea: ShimRect;
    size: { width: number; height: number };
    workAreaSize: { width: number; height: number };
    scaleFactor: number;
    rotation: number;
    internal: boolean;
}
let nativeDisplays: Array<ShimDisplay & { primary: boolean }> | null = null;
let nativeScreenAccess: boolean | null = null;
let nativeAccessibility: boolean | null = null;

function shimRect(v: unknown): ShimRect | null {
    if (!v || typeof v !== 'object') return null;
    const r = v as Record<string, unknown>;
    const n = (k: string) => (typeof r[k] === 'number' && Number.isFinite(r[k]) ? (r[k] as number) : NaN);
    const out = { x: n('x'), y: n('y'), width: n('width'), height: n('height') };
    return Object.values(out).some(Number.isNaN) ? null : out;
}

function shimDisplays(v: unknown): Array<ShimDisplay & { primary: boolean }> | null {
    if (!Array.isArray(v)) return null;
    const out: Array<ShimDisplay & { primary: boolean }> = [];
    for (const d of v) {
        if (!d || typeof d !== 'object' || typeof d.id !== 'number') return null;
        const bounds = shimRect(d.bounds);
        if (!bounds) return null;
        const workArea = shimRect(d.workArea) ?? bounds;
        out.push({
            id: d.id,
            label: typeof d.label === 'string' ? d.label : '',
            bounds,
            workArea,
            size: { width: bounds.width, height: bounds.height },
            workAreaSize: { width: workArea.width, height: workArea.height },
            scaleFactor: typeof d.scaleFactor === 'number' && d.scaleFactor > 0 ? d.scaleFactor : 1,
            rotation: typeof d.rotation === 'number' ? d.rotation : 0,
            internal: d.internal === true,
            primary: d.primary === true,
        });
    }
    return out.length > 0 ? out : null;
}

const strip = ({ primary: _primary, ...d }: ShimDisplay & { primary: boolean }): ShimDisplay => d;

export const screen = {
    getPrimaryDisplay(): any {
        if (nativeDisplays) return strip(nativeDisplays.find(d => d.primary) ?? nativeDisplays[0]);
        return { workAreaSize: { width: 1920, height: 1080 }, scaleFactor: 1, bounds: { x: 0, y: 0, width: 1920, height: 1080 } };
    },
    getAllDisplays(): any[] {
        if (nativeDisplays) return nativeDisplays.map(strip);
        return [screen.getPrimaryDisplay()];
    },
};

// The native desktop app (desktop-native) feeds the idle time, its
// window's focus and the power events (POST /api/native-power ->
// nativeUpdate). Without it, as before: never idle, no events.
type PowerHandler = (...args: any[]) => void;
const powerHandlers = new Map<string, Set<PowerHandler>>();
const POWER_EVENTS = new Set(['suspend', 'resume', 'lock-screen', 'unlock-screen', 'shutdown']);
let nativeIdle: { seconds: number; at: number } | null = null;
let nativeFocused = false;
let screenLocked = false;

export const powerMonitor = {
    on(event: string, handler: PowerHandler) {
        let set = powerHandlers.get(event);
        if (!set) powerHandlers.set(event, (set = new Set()));
        set.add(handler);
        return powerMonitor;
    },
    addListener(event: string, handler: PowerHandler) { return powerMonitor.on(event, handler); },
    removeListener(event: string, handler: PowerHandler) {
        powerHandlers.get(event)?.delete(handler);
        return powerMonitor;
    },
    off(event: string, handler: PowerHandler) { return powerMonitor.removeListener(event, handler); },
    getSystemIdleTime(): number {
        if (!nativeIdle) return 0;
        // Fed every few seconds; between feeds the idle time keeps growing.
        return Math.floor(nativeIdle.seconds + (Date.now() - nativeIdle.at) / 1000);
    },
    getSystemIdleState(threshold: number): string {
        if (screenLocked) return 'locked';
        return powerMonitor.getSystemIdleTime() >= threshold ? 'idle' : 'active';
    },
    /** Whether the native app's main window has focus (headless only). */
    nativeFocused(): boolean { return nativeFocused; },
    /** The native app's feed (headless only); returns an error message or null. */
    nativeUpdate(update: { idleSeconds?: unknown; focused?: unknown; event?: unknown; displays?: unknown; screenAccess?: unknown; accessibility?: unknown }): string | null {
        const { idleSeconds, focused, event, displays, screenAccess, accessibility } = update || {};
        if (displays !== undefined) {
            const list = shimDisplays(displays);
            if (!list) return 'displays must be a non-empty list of {id, bounds}';
            nativeDisplays = list;
        }
        if (screenAccess !== undefined) nativeScreenAccess = screenAccess === true;
        if (accessibility !== undefined) nativeAccessibility = accessibility === true;
        if (idleSeconds !== undefined) {
            if (typeof idleSeconds !== 'number' || !Number.isFinite(idleSeconds) || idleSeconds < 0) return 'idleSeconds must be a number >= 0';
            nativeIdle = { seconds: idleSeconds, at: Date.now() };
        }
        if (focused !== undefined) nativeFocused = focused === true;
        if (event !== undefined) {
            if (typeof event !== 'string' || !POWER_EVENTS.has(event)) return 'unknown event';
            if (event === 'lock-screen') screenLocked = true;
            if (event === 'unlock-screen') screenLocked = false;
            for (const handler of [...(powerHandlers.get(event) ?? [])]) {
                try {
                    handler();
                } catch (error) {
                    console.error(`[headless] powerMonitor ${event} handler failed:`, error);
                }
            }
        }
        return null;
    },
};

// Blockers are kept by the native app (its capture host's /keep-awake),
// which holds the system, and with prevent-display-sleep the display, awake
// while any is started. Without the app they only count.
const sleepBlockers = new Map<number, boolean>();
let nextSleepBlocker = 1;
const syncSleepBlockers = () => setNativeKeepAwake(Object.fromEntries(sleepBlockers));

export const powerSaveBlocker = {
    start(type: string): number {
        const id = nextSleepBlocker++;
        sleepBlockers.set(id, type === 'prevent-display-sleep');
        syncSleepBlockers();
        return id;
    },
    stop(id: number): void {
        if (sleepBlockers.delete(id)) syncSleepBlockers();
    },
    isStarted(id: number): boolean { return sleepBlockers.has(id); },
};

export const ipcRenderer = {
    on(_channel: string, _handler: Function) { return ipcRenderer; },
    once(_channel: string, _handler: Function) { return ipcRenderer; },
    send(_channel: string, ..._args: any[]) {},
    invoke: async (_channel: string, ..._args: any[]): Promise<any> => undefined,
    removeListener(_channel: string, _handler: Function) { return ipcRenderer; },
    removeAllListeners(_channel: string) { return ipcRenderer; },
};

export const contextBridge = {
    exposeInMainWorld(_apiKey: string, _api: any) {},
};

export const webUtils = {
    getPathForFile(_file: File): string { return ''; },
};

// Headless stubs for modules newer feature code imports. No-ops: the headless
// server has no GUI/renderer, so theme, screen capture, and per-webContents
// APIs are inert.
type Listener = (...args: any[]) => void;
export const nativeTheme = {
    shouldUseDarkColors: false,
    themeSource: 'system' as 'system' | 'light' | 'dark',
    on(_event: string, _listener: Listener) { return this; },
    removeListener(_event: string, _listener: Listener) { return this; },
};

// Screens and windows the native app can capture (its capture host's
// /sources, ids as Electron's: screen:<display>:0, window:<id>:0); the
// native app's WebRTC bridge captures them. None without the app, and
// none for a caller that wants thumbnails (the app makes none).
export const desktopCapturer = {
    async getSources(opts: any): Promise<any[]> {
        const thumb = opts?.thumbnailSize;
        if (!thumb || thumb.width > 0 || thumb.height > 0) return [];
        const types = Array.isArray(opts?.types) ? opts.types.filter((t: unknown): t is string => typeof t === 'string') : ['screen', 'window'];
        return listNativeCaptureSources(types);
    },
};

export const webContents = {
    getAllWebContents(): any[] { return []; },
    fromId(_id: number): any { return null; },
};

// Default export for `import electron from 'electron'` style
export default {
    app,
    BrowserWindow,
    ipcMain,
    ipcRenderer,
    safeStorage,
    keychainSafeStorage,
    shell,
    net,
    session,
    clipboard,
    dialog,
    nativeImage,
    globalShortcut,
    systemPreferences,
    Menu,
    Tray,
    screen,
    powerMonitor,
    powerSaveBlocker,
    contextBridge,
    webUtils,
    nativeTheme,
    desktopCapturer,
    webContents,
};

// ---------------------------------------------------------------------------
// Notification (headless: no desktop notifications)
// ---------------------------------------------------------------------------

export class Notification {
    static isSupported(): boolean {
        return false;
    }
    constructor(_options?: unknown) {}
    show(): void {}
    close(): void {}
    on(): this {
        return this;
    }
}

// Minimal structural types replacing `import type { Debugger, Session, WebContents } from 'electron'`
export type Debugger = {
    attach(protocolVersion?: string): void;
    detach(): void;
    isAttached(): boolean;
    sendCommand(method: string, commandParams?: Record<string, unknown>): Promise<unknown>;
    on(event: string, listener: (...args: unknown[]) => void): Debugger;
    off?(event: string, listener: (...args: unknown[]) => void): Debugger;
    removeListener(event: string, listener: (...args: unknown[]) => void): Debugger;
};
export type Session = typeof session.defaultSession & Record<string, unknown>;
export type WebContents = {
    id: number;
    debugger: Debugger;
    session: Session;
    isDestroyed(): boolean;
    send(channel: string, ...args: unknown[]): void;
    executeJavaScript(code: string, userGesture?: boolean): Promise<unknown>;
    getURL(): string;
    getTitle(): string;
    loadURL(url: string, options?: unknown): Promise<void>;
    reload(): void;
    goBack(): void;
    goForward(): void;
    canGoBack(): boolean;
    canGoForward(): boolean;
    capturePage(rect?: unknown): Promise<unknown>;
    sendInputEvent(event: unknown): void;
    on(event: string, listener: (...args: unknown[]) => void): WebContents;
    once(event: string, listener: (...args: unknown[]) => void): WebContents;
    removeListener(event: string, listener: (...args: unknown[]) => void): WebContents;
    [key: string]: unknown;
};
