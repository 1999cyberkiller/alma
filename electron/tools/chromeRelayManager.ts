import { AsyncLocalStorage } from 'node:async_hooks';
import { app } from '../headless/electron-shim';
import { WebSocket } from 'ws';
import { createRequire } from 'node:module';
import { readFileSync, existsSync, mkdirSync, copyFileSync, writeFileSync, readdirSync } from 'node:fs';
import path from 'node:path';
import os from 'node:os';
import { randomBytes } from 'node:crypto';
import { execFile } from 'node:child_process';
import { databaseService } from '../database-sqlite';
import { currentLlmSession } from '../llm-session';
import { chromeExtensionDir } from './appDirs';
import { htmlToMarkdown } from './htmlToMarkdown';

const _require = createRequire(import.meta.url);

const MAX_MARKDOWN_CHARS = 60_000;
const REQUEST_TIMEOUT_MS = 30_000;
const DEFAULT_HEARTBEAT_INTERVAL_MS = 15_000;
const DEFAULT_PONG_TIMEOUT_MS = 10_000;
const DEFAULT_LIVENESS_TIMEOUT_MS = 45_000;
const DEFAULT_PROBE_TIMEOUT_MS = 5_000;

export interface ChromeRelayManagerOptions {
    requestTimeoutMs?: number;
    heartbeatIntervalMs?: number;
    pongTimeoutMs?: number;
    livenessTimeoutMs?: number;
    probeTimeoutMs?: number;
    now?: () => number;
}

const agentSession = new AsyncLocalStorage<string>();

/**
 * Runs an agent's use of the browser: the Go server and the extension are
 * told whose it is, and keep it to that chat's own tab group. A request made
 * outside of this is a person's (Remote Browser, a link opened for them)
 * and acts on the tab it names, the user's own included.
 */
export function asBrowserAgent<T>(fn: () => T): T {
    return agentSession.run(currentLlmSession() || 'alma', fn);
}

/** Readability.js's source (the Go server's read injects it too, B71). */
export const readabilitySource = (): string => readFileSync(_require.resolve('@mozilla/readability/Readability.js'), 'utf8');

let readabilityBundle: string | null = null;
const getReadabilityBundle = (): string => {
    if (readabilityBundle) return readabilityBundle;
    const source = readabilitySource();
    readabilityBundle = `(() => { const module = { exports: {} }; const exports = module.exports; ${source} window.Readability = module.exports || exports; })();`;
    return readabilityBundle;
};

export { htmlToMarkdown };

// --- Token management ---
let authToken: string | null = null;

interface ChromeTab {
    id: number;
    url: string;
    title: string;
    active: boolean;
    windowId: number;
}

interface PendingRequest {
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    resolve: (value: any) => void;
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    reject: (reason: any) => void;
    timer: ReturnType<typeof setTimeout>;
    method: string;
    tabId?: unknown;
}

// eslint-disable-next-line @typescript-eslint/no-explicit-any
type CDPEventListener = (params: any, tabId?: number) => void;

/**
 * Where a `ref` from the last readDom points. Refs are the only handle the
 * model is given for an element, so they have to survive the trip from
 * readDom to click/type — previously they did not, and a ref passed back as a
 * selector was parsed as a tag name and matched nothing.
 */
interface RefEntry {
    backendNodeId: number;
    role: string;
    name: string;
    /** Best-effort CSS selector, for error messages and for the model to reuse. */
    selector?: string;
}

interface RefSnapshot {
    url: string;
    capturedAt: number;
    refs: Map<string, RefEntry>;
}

/** What a click/type actually touched — the part the old `{success:true}` left out. */
interface ElementFacts {
    tag: string;
    id?: string;
    text?: string;
    href?: string;
    type?: string;
    name?: string;
    visible: boolean;
    hiddenReason?: string;
    disabled?: boolean;
    readOnly?: boolean;
    editable?: boolean;
}

/**
 * Injected into the page to describe an element. Kept as a string so both the
 * selector path (querySelectorAll) and the ref path (callFunctionOn with a
 * resolved node) can share one definition of "what is true about this thing".
 */
const ELEMENT_FACTS_FN = `function (el) {
    const cs = getComputedStyle(el);
    const rect = el.getBoundingClientRect();
    let hiddenReason;
    // A node the page has replaced still answers questions, but it is no
    // longer part of the document — clicking it does nothing a user would
    // ever see. Say that, rather than reporting the incidental "opacity:0"
    // a detached node happens to compute to.
    if (el.isConnected === false) hiddenReason = 'detached: the page replaced or removed this element after it was read';
    else if (cs.display === 'none') hiddenReason = 'display:none';
    else if (cs.visibility === 'hidden' || cs.visibility === 'collapse') hiddenReason = 'visibility:' + cs.visibility;
    else if (Number(cs.opacity) === 0) hiddenReason = 'opacity:0';
    else if (rect.width === 0 || rect.height === 0) hiddenReason = 'zero-size';
    else if (el.hidden) hiddenReason = 'hidden attribute';
    else if (typeof el.checkVisibility === 'function' && !el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) hiddenReason = 'not rendered';
    if (!hiddenReason) {
        // The element's own styles say it is visible. That is not the same as
        // the user being able to reach it, and the difference needs the page,
        // not the element: something may be painted on top of it, or it may be
        // parked outside the document where no amount of scrolling helps.
        const docRight = rect.right + scrollX;
        const docBottom = rect.bottom + scrollY;
        if (docRight <= 0 || docBottom <= 0) {
            // Negative document coordinates cannot be scrolled to (the classic
            // left:-9999px screen-reader parking spot). Off the RIGHT or BOTTOM
            // is just "further down the page" and stays clickable.
            hiddenReason = 'parked outside the document at (' + Math.round(rect.left + scrollX) + ', ' + Math.round(rect.top + scrollY) + '), where scrolling cannot reach it';
        } else {
            // Hit test the click point — but only when the answer means
            // something. An element below the fold, or scrolled out of its
            // own container, is not under anything: it just needs the
            // scrollIntoView that clicking performs anyway.
            const cx = rect.left + rect.width / 2;
            const cy = rect.top + rect.height / 2;
            const inViewport = cx >= 0 && cy >= 0 && cx <= innerWidth && cy <= innerHeight;
            let clippedByScroller = false;
            for (let p = el.parentElement; p && !clippedByScroller; p = p.parentElement) {
                const ps = getComputedStyle(p);
                if (/(auto|scroll|hidden|clip)/.test(ps.overflow + ps.overflowX + ps.overflowY)) {
                    const pr = p.getBoundingClientRect();
                    if (rect.bottom <= pr.top || rect.top >= pr.bottom || rect.right <= pr.left || rect.left >= pr.right) clippedByScroller = true;
                }
            }
            if (inViewport && !clippedByScroller) {
                const onTop = document.elementFromPoint(cx, cy);
                if (onTop && onTop !== el && !el.contains(onTop) && !onTop.contains(el)) {
                    const who = onTop.tagName.toLowerCase() + (onTop.id ? '#' + onTop.id : onTop.className && typeof onTop.className === 'string' ? '.' + onTop.className.trim().split(/\\s+/)[0] : '');
                    hiddenReason = 'covered at its click point by <' + who + '>';
                }
            }
        }
    }
    const tag = el.tagName ? el.tagName.toLowerCase() : '?';
    const editable = tag === 'input' || tag === 'textarea' || el.isContentEditable === true
        || el.getAttribute('contenteditable') === 'true' || el.getAttribute('role') === 'textbox';
    const facts = {
        tag: tag,
        visible: !hiddenReason,
        editable: editable,
    };
    if (hiddenReason) facts.hiddenReason = hiddenReason;
    if (el.id) facts.id = el.id;
    const text = (el.textContent || el.value || el.getAttribute('aria-label') || '').trim();
    if (text) facts.text = text.slice(0, 120);
    if (el.getAttribute && el.getAttribute('href')) facts.href = el.getAttribute('href');
    if (el.getAttribute && el.getAttribute('type')) facts.type = el.getAttribute('type');
    if (el.getAttribute && el.getAttribute('name')) facts.name = el.getAttribute('name');
    if (el.disabled === true) facts.disabled = true;
    if (el.readOnly === true) facts.readOnly = true;
    return facts;
}`;

/** The same description, applied to a node resolved from a ref. */
const FACTS_ON_THIS = `function () { return (${ELEMENT_FACTS_FN})(this); }`;

/** Escape an id for use in a `#id` selector (ids may contain CSS-special chars). */
const CSS_ident = (raw: string): string => raw.replace(/([^\w-])/g, '\\$1');

/** One-line description of an element for summaries and errors. */
const describeElement = (f: ElementFacts | undefined): string => {
    if (!f) return 'unknown element';
    let s = `<${f.tag}`;
    if (f.id) s += `#${f.id}`;
    s += '>';
    if (f.text) s += ` "${f.text.slice(0, 60)}"`;
    if (f.href) s += ` href=${f.href}`;
    return s;
};

export class ChromeRelayManager {
    private ws: WebSocket | null = null;
    private pendingRequests: Map<string, PendingRequest> = new Map();
    private requestIdCounter = 0;
    private cdpEventListeners: Map<string, Set<CDPEventListener>> = new Map();
    private attachedTabs: number[] = [];
    /** Per-tab ref → element map from the most recent readDom. */
    private refSnapshots: Map<number, RefSnapshot> = new Map();
    private lastActivityAt = 0;
    private pingSentAt = 0;
    private pingDeadlineAt = 0;
    private heartbeatTimer: ReturnType<typeof setInterval> | null = null;
    private readonly requestTimeoutMs: number;
    private readonly heartbeatIntervalMs: number;
    private readonly pongTimeoutMs: number;
    private readonly livenessTimeoutMs: number;
    private readonly probeTimeoutMs: number;
    private readonly nowFn: () => number;

    constructor(options: ChromeRelayManagerOptions = {}) {
        this.requestTimeoutMs = options.requestTimeoutMs ?? REQUEST_TIMEOUT_MS;
        this.heartbeatIntervalMs = options.heartbeatIntervalMs ?? DEFAULT_HEARTBEAT_INTERVAL_MS;
        this.pongTimeoutMs = options.pongTimeoutMs ?? DEFAULT_PONG_TIMEOUT_MS;
        this.livenessTimeoutMs = options.livenessTimeoutMs ?? DEFAULT_LIVENESS_TIMEOUT_MS;
        this.probeTimeoutMs = options.probeTimeoutMs ?? DEFAULT_PROBE_TIMEOUT_MS;
        this.nowFn = options.now ?? (() => Date.now());
    }
    /**
     * Go mode (server-go/PLAN.md "B37"): the Go server owns the extension's
     * socket, the token and the extension folder. Requests go to it through
     * this post, and the connection state is a mirror of what it pushes.
     */
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    private goPost: ((body: unknown) => Promise<any>) | null = null;
    private goState = { seq: -1, connected: false, attachedTabs: [] as number[] };

    /** Hands the socket, the token and the extension folder to the Go server. */
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    useGoServer(post: (body: unknown) => Promise<any>): void {
        this.goPost = post;
        post({ op: 'state' })
            .then(state => this.applyGoState(state))
            .catch(error => console.error('[ChromeRelay] Go bridge state failed:', error));
    }

    get goMode(): boolean {
        return this.goPost !== null;
    }

    /** Go's {seq, connected, attachedTabs}; an older push than the mirror's is dropped. */
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    applyGoState(state: any): void {
        if (!state || typeof state.seq !== 'number' || state.seq < this.goState.seq) return;
        this.goState = {
            seq: state.seq,
            connected: state.connected === true,
            attachedTabs: Array.isArray(state.attachedTabs) ? state.attachedTabs : [],
        };
    }

    /** getToken() in go mode: the Go server's token. */
    async getTokenAsync(): Promise<string> {
        if (!this.goPost) return this.getToken();
        const r = await this.goPost({ op: 'token' });
        return r?.token;
    }

    /**
     * Go mode: one of the routes that do not read the body (status, token,
     * regenerate, launch, extension-path), answered by the Go server for a
     * request its own route handed back here.
     */
    async goRoute(name: string): Promise<{ status: number; body: unknown }> {
        if (!this.goPost) throw new Error('Chrome Relay is not in go mode');
        const r = await this.goPost({ op: 'route', name });
        return { status: r?.status, body: r?.body };
    }

    /**
     * Go mode (B71): click, type, read and read-dom run in the Go server,
     * which owns readDom's refs, so a ref minted by either side's readDom
     * resolves for both. click and type always answer a result.
     */
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    private async goElement(name: string, args: Record<string, unknown>): Promise<any> {
        const r = await this.goPost!({ op: 'element', name, ...args, session: agentSession.getStore() });
        if (r && typeof r.error === 'string') throw new Error(r.error);
        return r?.result;
    }

    private notInGoMode(what: string): void {
        if (this.goPost) throw new Error(`Chrome Relay ${what} belongs to the Go server`);
    }

    // -------------------------
    // WebSocket connection management
    // -------------------------

    private touchActivity(): void {
        this.lastActivityAt = this.nowFn();
        this.pingSentAt = 0;
        this.pingDeadlineAt = 0;
    }

    private isStale(now = this.nowFn()): boolean {
        if (!this.ws) return false;
        if (this.livenessTimeoutMs > 0 && this.lastActivityAt > 0 && now - this.lastActivityAt >= this.livenessTimeoutMs) {
            return true;
        }
        if (this.pingSentAt > 0 && this.pingDeadlineAt > 0 && now >= this.pingDeadlineAt) {
            return true;
        }
        return false;
    }

    private heartbeatTickMs(): number {
        let tick = 5_000;
        for (const d of [this.heartbeatIntervalMs, this.pongTimeoutMs, this.probeTimeoutMs, this.livenessTimeoutMs]) {
            if (d > 0 && d / 2 < tick) {
                tick = d / 2;
            }
        }
        return Math.max(5, Math.floor(tick));
    }

    private startHeartbeat(): void {
        this.stopHeartbeat();
        if (this.heartbeatIntervalMs <= 0 && this.livenessTimeoutMs <= 0 && this.pongTimeoutMs <= 0) {
            return;
        }
        this.heartbeatTimer = setInterval(() => {
            this.checkLiveness();
        }, this.heartbeatTickMs());
        this.heartbeatTimer.unref?.();
    }

    private stopHeartbeat(): void {
        if (this.heartbeatTimer) {
            clearInterval(this.heartbeatTimer);
            this.heartbeatTimer = null;
        }
    }

    private safeSendFrame(socket: WebSocket, payload: string, onFailure?: () => void): boolean {
        if (socket.readyState !== WebSocket.OPEN) {
            onFailure?.();
            return false;
        }
        let failed = false;
        const handleFail = () => {
            if (failed) return;
            failed = true;
            onFailure?.();
        };
        try {
            socket.send(payload, err => {
                if (err) handleFail();
            });
            return !failed;
        } catch {
            handleFail();
            return false;
        }
    }

    private evictDeadSocket(socket: WebSocket | null, reason: string): void {
        if (!socket || socket !== this.ws) return;
        this.ws = null;
        this.attachedTabs = [];
        this.lastActivityAt = 0;
        this.pingSentAt = 0;
        this.pingDeadlineAt = 0;
        this.stopHeartbeat();
        this.rejectPending(reason);
        try {
            if (typeof socket.terminate === 'function') {
                socket.terminate();
            } else {
                socket.close();
            }
        } catch {
            // ignore close errors on an already-broken socket
        }
    }

    private checkLiveness(): void {
        const socket = this.ws;
        if (!socket) {
            this.stopHeartbeat();
            return;
        }
        const now = this.nowFn();
        if (socket.readyState !== WebSocket.OPEN || this.isStale(now)) {
            this.evictDeadSocket(socket, 'Chrome extension connection lost (unresponsive)');
            return;
        }
        if (this.heartbeatIntervalMs > 0 && this.pingSentAt === 0 && now - this.lastActivityAt >= this.heartbeatIntervalMs) {
            this.pingSentAt = now;
            this.pingDeadlineAt = this.pongTimeoutMs > 0 ? now + this.pongTimeoutMs : 0;
            this.safeSendFrame(socket, JSON.stringify({ type: 'ping' }), () => {
                this.evictDeadSocket(socket, 'Chrome extension disconnected');
            });
        }
    }

    private triggerProbe(socket: WebSocket): void {
        if (socket !== this.ws) return;
        const now = this.nowFn();
        if (socket.readyState !== WebSocket.OPEN || this.isStale(now)) {
            this.evictDeadSocket(socket, 'Chrome extension connection lost (unresponsive)');
            return;
        }
        if (this.probeTimeoutMs <= 0) return;
        const deadline = now + this.probeTimeoutMs;
        if (this.pingSentAt === 0) {
            this.pingSentAt = now;
            this.pingDeadlineAt = deadline;
            this.safeSendFrame(socket, JSON.stringify({ type: 'ping' }), () => {
                this.evictDeadSocket(socket, 'Chrome extension disconnected');
            });
        } else if (this.pingDeadlineAt === 0 || deadline < this.pingDeadlineAt) {
            this.pingDeadlineAt = deadline;
        }
    }

    private pruneAttachedTab(tabId: unknown): void {
        if (typeof tabId !== 'number') return;
        if (this.goPost) {
            if (this.goState.attachedTabs.includes(tabId)) {
                this.goState = {
                    ...this.goState,
                    attachedTabs: this.goState.attachedTabs.filter(id => id !== tabId),
                };
            }
            return;
        }
        if (this.attachedTabs.includes(tabId)) {
            this.attachedTabs = this.attachedTabs.filter(id => id !== tabId);
        }
        this.refSnapshots.delete(tabId);
    }

    dispose(): void {
        this.stopHeartbeat();
        this.evictDeadSocket(this.ws, 'Chrome extension disconnected');
    }

    handleConnection(ws: WebSocket): void {
        this.notInGoMode('socket');
        // If there is an existing connection, close it. Requests in flight
        // went out on that socket and can no longer be answered.
        const previous = this.ws;
        if (previous && previous !== ws) {
            this.rejectPending('Chrome extension reconnected');
            if (previous.readyState === WebSocket.OPEN || previous.readyState === WebSocket.CONNECTING) {
                try {
                    previous.close();
                } catch {
                    // ignore close errors on an already-broken socket
                }
            }
        }
        this.ws = ws;
        this.attachedTabs = [];
        this.touchActivity();
        this.startHeartbeat();
    }

    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    handleMessage(data: any, from?: WebSocket): void {
        // A replaced socket's late messages (status, pong) describe a
        // connection that is gone.
        if (from && from !== this.ws) return;
        if (data && typeof data === 'object') {
            this.touchActivity();
        }
        // Response to a pending request
        if (data.id && this.pendingRequests.has(data.id)) {
            const pending = this.pendingRequests.get(data.id)!;
            this.pendingRequests.delete(data.id);
            clearTimeout(pending.timer);

            if (data.error) {
                const msg = typeof data.error === 'string' ? data.error : data.error.message || JSON.stringify(data.error);
                pending.reject(new Error(msg));
            } else {
                if (pending.method === 'tabs.close') {
                    this.pruneAttachedTab(pending.tabId);
                }
                pending.resolve(data.result);
            }
            return;
        }

        // Status update from extension
        if (data.type === 'status' && Array.isArray(data.attachedTabs)) {
            this.attachedTabs = data.attachedTabs;
            return;
        }

        // Ping/pong
        if (data.type === 'ping') {
            const socket = this.ws;
            if (socket && socket.readyState === WebSocket.OPEN) {
                this.safeSendFrame(socket, JSON.stringify({ type: 'pong' }), () => {
                    this.evictDeadSocket(socket, 'Chrome extension disconnected');
                });
            }
            return;
        }

        if (data.type === 'pong') {
            return;
        }

        // CDP event forwarding
        if (data.type === 'cdp_event' && data.method) {
            const listeners = this.cdpEventListeners.get(data.method);
            if (listeners) {
                for (const listener of listeners) {
                    try {
                        listener(data.params, typeof data.tabId === 'number' ? data.tabId : undefined);
                    } catch {
                        // Ignore listener errors
                    }
                }
            }
        }
    }

    /**
     * `ws` is the socket that closed. A socket that was already replaced by
     * a newer connection closes late (handleConnection closes it), and its
     * close must not clear the connection that replaced it.
     */
    handleDisconnect(ws?: WebSocket): void {
        if (ws && ws !== this.ws) return;
        this.ws = null;
        this.attachedTabs = [];
        this.lastActivityAt = 0;
        this.pingSentAt = 0;
        this.pingDeadlineAt = 0;
        this.stopHeartbeat();
        this.rejectPending('Chrome extension disconnected');
    }

    private rejectPending(reason: string): void {
        for (const [id, pending] of this.pendingRequests) {
            clearTimeout(pending.timer);
            pending.reject(new Error(reason));
            this.pendingRequests.delete(id);
        }
    }

    isConnected(): boolean {
        if (this.goPost) return this.goState.connected;
        const socket = this.ws;
        if (!socket) return false;
        if (socket.readyState !== WebSocket.OPEN) {
            if (socket.readyState === WebSocket.CLOSING || socket.readyState === WebSocket.CLOSED) {
                this.evictDeadSocket(socket, 'Chrome extension disconnected');
            }
            return false;
        }
        if (this.isStale()) {
            this.evictDeadSocket(socket, 'Chrome extension connection lost (unresponsive)');
            return false;
        }
        return true;
    }

    getAttachedTabs(): number[] {
        if (this.goPost) return this.goState.attachedTabs;
        if (!this.isConnected()) return [];
        return this.attachedTabs;
    }

    // -------------------------
    // Request/response tracking
    // -------------------------

    private generateRequestId(): string {
        this.requestIdCounter++;
        return `req_${this.requestIdCounter}_${Date.now()}`;
    }

    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    sendRequest(method: string, params?: any): Promise<any> {
        if (this.goPost) {
            const post = this.goPost;
            return post({ op: 'request', method, params: params || {}, session: agentSession.getStore() }).then(r => {
                if (typeof r?.error === 'string') throw new Error(r.error);
                if (method === 'tabs.close') {
                    this.pruneAttachedTab(params?.tabId);
                }
                return r?.result;
            });
        }
        return new Promise((resolve, reject) => {
            if (!this.isConnected() || !this.ws) {
                reject(new Error('Chrome extension is not connected'));
                return;
            }
            const socket = this.ws;
            const id = this.generateRequestId();

            const timer = setTimeout(() => {
                this.pendingRequests.delete(id);
                reject(new Error(`Request timed out after ${this.requestTimeoutMs}ms: ${method}`));
                this.triggerProbe(socket);
            }, this.requestTimeoutMs);

            this.pendingRequests.set(id, { resolve, reject, timer, method, tabId: params?.tabId });

            const message = JSON.stringify({ id, method, params: params || {} });
            this.safeSendFrame(socket, message, () => {
                if (this.pendingRequests.delete(id)) {
                    clearTimeout(timer);
                    reject(new Error('Chrome extension is not connected'));
                }
                this.evictDeadSocket(socket, 'Chrome extension disconnected');
            });
        });
    }

    // -------------------------
    // Tab operations
    // -------------------------

    async listTabs(): Promise<ChromeTab[]> {
        return this.sendRequest('tabs.list');
    }

    /** A new tab, behind the one the person is looking at unless `front` asks for it. */
    async createTab(url?: string, front = false): Promise<ChromeTab> {
        const tab: ChromeTab = await this.sendRequest('tabs.create', { ...(url ? { url } : {}), active: front });
        if (!front && typeof tab?.id === 'number') await this.actInFront(tab.id);
        // chrome.tabs.create answers before the navigation commits, so url and
        // title are empty at that moment. Reporting those empties as the
        // result is the same "success with no content" problem: the caller
        // cannot tell whether the page loaded. Settle, then read the truth.
        if (tab?.id !== undefined) {
            const settled = await this.waitForTabMetadata(tab.id);
            if (settled) return { ...tab, url: settled.url || tab.url, title: settled.title || tab.title };
        }
        return tab;
    }

    /**
     * Make a tab behave as the one in front, wherever it is: a page behind
     * others draws no frames (nothing lazy loads) and drops the keys sent to
     * it. A page that can't be debugged stays as it is.
     */
    private async actInFront(tabId: number): Promise<void> {
        await this.sendCDP(tabId, 'Emulation.setFocusEmulationEnabled', { enabled: true }).catch(() => {});
    }

    /** Poll a tab's url/title until it stops being empty (or we run out of patience). */
    private async waitForTabMetadata(tabId: number, timeoutMs = 5000): Promise<{ url: string; title: string } | null> {
        const deadline = Date.now() + timeoutMs;
        let last: { url: string; title: string } | null = null;
        while (Date.now() < deadline) {
            try {
                const tabs = await this.listTabs();
                const t = tabs.find(x => x.id === tabId);
                if (t) {
                    last = { url: t.url || '', title: t.title || '' };
                    const settled = last.url && last.url !== 'about:blank' && !/^chrome:\/\/newtab/.test(last.url);
                    if (settled && last.title) return last;
                }
            } catch {
                return last;
            }
            await new Promise(r => setTimeout(r, 250));
        }
        return last;
    }

    async closeTab(tabId: number): Promise<{ success: boolean; tabId: number }> {
        const result = await this.sendRequest('tabs.close', { tabId });
        this.pruneAttachedTab(tabId);
        return result;
    }

    async navigate(tabId: number, url: string): Promise<{ url: string; title: string }> {
        return this.sendRequest('tabs.navigate', { tabId, url });
    }

    async screenshot(tabId?: number): Promise<{
        success: boolean;
        image_base64?: string;
        width?: number;
        height?: number;
        url?: string;
        title?: string;
        error?: string;
    }> {
        return this.sendRequest('tabs.screenshot', tabId !== undefined ? { tabId } : {});
    }

    // -------------------------
    // CDP passthrough
    // -------------------------

    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    async sendCDP(tabId: number, method: string, params?: any): Promise<any> {
        return this.sendRequest('cdp.send', { tabId, method, params: params || {} });
    }

    // -------------------------
    // CDP event forwarding
    // -------------------------

    onCDPEvent(method: string, listener: CDPEventListener): void {
        if (!this.cdpEventListeners.has(method)) {
            this.cdpEventListeners.set(method, new Set());
        }
        this.cdpEventListeners.get(method)!.add(listener);
    }

    offCDPEvent(method: string, listener: CDPEventListener): void {
        const listeners = this.cdpEventListeners.get(method);
        if (listeners) {
            listeners.delete(listener);
            if (listeners.size === 0) {
                this.cdpEventListeners.delete(method);
            }
        }
    }

    // -------------------------
    // High-level operations
    // -------------------------

    /**
     * Is this a ref from the last readDom (`e12`) rather than a CSS selector?
     * `e12` is also a valid tag selector, so a plain querySelector would match
     * nothing and report "element not found" — the confusion this resolves.
     */
    private isRef(selector: string): boolean {
        return /^e\d+$/.test(selector.trim());
    }

    /** Resolve a ref to a CDP objectId via the snapshot that minted it. */
    private async resolveRef(tabId: number, ref: string): Promise<{ objectId?: string; error?: string; entry?: RefEntry }> {
        const snap = this.refSnapshots.get(tabId);
        if (!snap) {
            return { error: `Ref "${ref}" is not known for this tab — call ChromeRelayReadDom first, then pass a ref it printed.` };
        }
        const entry = snap.refs.get(ref.trim());
        if (!entry) {
            return {
                error: `Ref "${ref}" was not in the last ChromeRelayReadDom of this tab (it listed ${snap.refs.size} refs). Re-read the DOM and use a ref from that output.`,
            };
        }
        try {
            const resolved = await this.sendCDP(tabId, 'DOM.resolveNode', { backendNodeId: entry.backendNodeId });
            const objectId = resolved?.object?.objectId;
            if (!objectId) {
                return {
                    entry,
                    error: `Ref "${ref}" (${entry.role} "${entry.name}") no longer exists in the page — it was captured ${Math.round((Date.now() - snap.capturedAt) / 1000)}s ago and the DOM has changed since. Re-run ChromeRelayReadDom.`,
                };
            }
            return { objectId, entry };
        } catch (e) {
            return { entry, error: `Ref "${ref}" could not be resolved: ${e instanceof Error ? e.message : String(e)}` };
        }
    }

    /** Call a function on a resolved node and return its by-value result. */
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    private async callOnNode(tabId: number, objectId: string, fnDecl: string, args: any[] = []): Promise<any> {
        const res = await this.sendCDP(tabId, 'Runtime.callFunctionOn', {
            objectId,
            functionDeclaration: fnDecl,
            arguments: args.map(v => ({ value: v })),
            returnByValue: true,
            awaitPromise: true,
        });
        return res?.result?.value;
    }

    private async currentUrl(tabId: number): Promise<string> {
        try {
            const r = await this.sendCDP(tabId, 'Runtime.evaluate', { expression: 'window.location.href', returnByValue: true });
            return r?.result?.value ?? '';
        } catch {
            return '';
        }
    }

    private async tabIdSet(): Promise<Map<number, ChromeTab>> {
        try {
            const tabs = await this.listTabs();
            return new Map(tabs.map(t => [t.id, t]));
        } catch {
            return new Map();
        }
    }

    /**
     * Click an element, and report what was actually clicked.
     *
     * `{success: true}` on its own is a receipt with no content: it cannot tell
     * a model that the selector matched four elements and it got the first,
     * that the element was invisible to the user, that the page swapped the
     * element out since the last read, or that the click opened a tab nobody
     * is attached to. All of that is reported here.
     */
    async click(
        tabId: number,
        selector: string,
        opts: { allowHidden?: boolean; index?: number } = {}
    ): Promise<{
        success: boolean;
        error?: string;
        element?: ElementFacts;
        selector?: string;
        matchCount?: number;
        matchedIndex?: number;
        navigated?: { from: string; to: string };
        openedTabs?: { id: number; url: string; title: string }[];
        note?: string;
    }> {
        if (this.goPost) return this.goElement('click', { tabId, selector, index: opts.index, allowHidden: opts.allowHidden });
        try {
            const urlBefore = await this.currentUrl(tabId);
            const tabsBefore = await this.tabIdSet();

            let facts: ElementFacts | undefined;
            let matchCount: number | undefined;
            let matchedIndex: number | undefined;
            let objectId: string | undefined;

            if (this.isRef(selector)) {
                const resolved = await this.resolveRef(tabId, selector);
                if (resolved.error) return { success: false, error: resolved.error, selector };
                objectId = resolved.objectId!;
                facts = await this.callOnNode(tabId, objectId, FACTS_ON_THIS);
                matchCount = 1;
                matchedIndex = 0;
            } else {
                const index = opts.index ?? 0;
                const probe = await this.sendCDP(tabId, 'Runtime.evaluate', {
                    expression: `(function() {
                        const facts = ${ELEMENT_FACTS_FN};
                        const all = Array.from(document.querySelectorAll(${JSON.stringify(selector)}));
                        if (!all.length) return { matchCount: 0 };
                        const idx = ${index};
                        const el = all[idx];
                        if (!el) return { matchCount: all.length, outOfRange: true };
                        return { matchCount: all.length, matchedIndex: idx, facts: facts(el) };
                    })()`,
                    returnByValue: true,
                });
                const p = probe?.result?.value;
                if (!p) return { success: false, error: 'The page did not answer the element query.', selector };
                matchCount = p.matchCount;
                if (!p.matchCount) {
                    return {
                        success: false,
                        selector,
                        matchCount: 0,
                        error: `No element matches ${selector}. If this came from ChromeRelayReadDom, pass the ref itself (e.g. "e4") — refs are accepted here.`,
                    };
                }
                if (p.outOfRange) {
                    return { success: false, selector, matchCount, error: `index ${index} is out of range: ${selector} matches ${matchCount} element(s).` };
                }
                facts = p.facts;
                matchedIndex = p.matchedIndex;
            }

            if (facts && !facts.visible && !opts.allowHidden) {
                const detached = facts.hiddenReason?.startsWith('detached');
                return {
                    success: false,
                    selector,
                    matchCount,
                    matchedIndex,
                    element: facts,
                    error: detached
                        ? `${describeElement(facts)} is no longer in the page — it was replaced or removed after ChromeRelayReadDom captured it. Read the DOM again and use a fresh ref; clicking this would have had no effect on anything the user can see.`
                        : `Refusing to click ${describeElement(facts)}: it is not visible to the user (${facts.hiddenReason}). ` +
                          `A person could not click this. If the page really does drive this element from script, retry with allowHidden: true.`,
                };
            }

            // userGesture matters: without it Chrome treats a programmatic
            // click on target="_blank" as an unsolicited popup and blocks it,
            // so the link silently does nothing — indistinguishable, from the
            // outside, from a click that worked.
            const clickFn = `function () {
                this.scrollIntoView({ behavior: 'instant', block: 'center' });
                this.click();
                return true;
            }`;
            if (objectId) {
                await this.sendCDP(tabId, 'Runtime.callFunctionOn', {
                    objectId,
                    functionDeclaration: clickFn,
                    returnByValue: true,
                    awaitPromise: true,
                    userGesture: true,
                });
            } else {
                await this.sendCDP(tabId, 'Runtime.evaluate', {
                    expression: `(function() {
                        const el = document.querySelectorAll(${JSON.stringify(selector)})[${matchedIndex ?? 0}];
                        if (!el) return false;
                        el.scrollIntoView({ behavior: 'instant', block: 'center' });
                        el.click();
                        return true;
                    })()`,
                    returnByValue: true,
                    userGesture: true,
                });
            }

            // Let the consequences settle. A target=_blank tab does not exist
            // the instant click() returns, and a tab that has just been
            // created reports an empty url until it commits — poll instead of
            // sampling once, or "opened a new tab" is silently lost.
            const opened: { id: number; url: string; title: string }[] = [];
            const seenNew = new Set<number>();
            const deadline = Date.now() + 2500;
            let tabListReadable = tabsBefore.size > 0;
            while (Date.now() < deadline) {
                await new Promise(r => setTimeout(r, 400));
                const snapshot = await this.tabIdSet();
                if (!snapshot.size) continue;
                tabListReadable = true;
                for (const t of snapshot.values()) {
                    if (tabsBefore.has(t.id) || seenNew.has(t.id)) continue;
                    seenNew.add(t.id);
                    opened.push({ id: t.id, url: t.url || '(loading)', title: t.title || '' });
                }
                // Fill in metadata for tabs caught mid-load.
                for (const rec of opened) {
                    const live = snapshot.get(rec.id);
                    if (live?.url) rec.url = live.url;
                    if (live?.title) rec.title = live.title;
                }
                if (opened.length && opened.every(o => o.url !== '(loading)' && o.title)) break;
            }
            const urlAfter = await this.currentUrl(tabId);

            const out: Awaited<ReturnType<ChromeRelayManager['click']>> = {
                success: true,
                selector,
                element: facts,
                matchCount,
                matchedIndex,
            };
            if (urlAfter && urlBefore && urlAfter !== urlBefore) out.navigated = { from: urlBefore, to: urlAfter };
            if (opened.length) {
                out.openedTabs = opened;
                out.note =
                    `This click opened ${opened.length} new tab(s). They are NOT attached to Alma — ` +
                    `ask the user to attach one via the Alma extension before trying to read or drive it.`;
            } else if (!tabListReadable) {
                out.note = 'Could not read the tab list, so it is unknown whether this click opened a new tab.';
            } else if (facts?.href && /^https?:/i.test(facts.href) && !out.navigated) {
                // A link that goes somewhere but changed nothing visible here
                // is worth flagging: it usually means the page opened it in a
                // tab, or handled the click itself.
                out.note = `The page did not navigate and no new tab appeared, even though this element links to ${facts.href}. The page likely handled the click in script.`;
            }
            if (facts && !facts.visible) {
                out.note = `${out.note ? out.note + ' ' : ''}Clicked an element the user cannot see (${facts.hiddenReason}), because allowHidden was set.`;
            }
            if (matchCount && matchCount > 1) {
                out.note = `${out.note ? out.note + ' ' : ''}${selector} matched ${matchCount} elements; clicked index ${matchedIndex ?? 0}. Pass index to choose another, or use a ref from ChromeRelayReadDom.`;
            }
            return out;
        } catch (e) {
            return { success: false, selector, error: e instanceof Error ? e.message : String(e) };
        }
    }

    /**
     * Type into an element, and say exactly why when it doesn't work.
     *
     * "No result" told a caller nothing: missing element, wrong kind of
     * element, disabled and readonly fields all produced the same string —
     * and a readonly field reported success while silently discarding the
     * text. Each of those is now a distinct, named outcome, and success is
     * confirmed by reading the value back.
     */
    async type(
        tabId: number,
        selector: string,
        text: string,
        pressEnter = false
    ): Promise<{ success: boolean; error?: string; reason?: string; target?: ElementFacts; value?: string; note?: string }> {
        if (this.goPost) return this.goElement('type', { tabId, selector, text, pressEnter });
        try {
            let refObjectId: string | undefined;
            if (this.isRef(selector)) {
                const resolved = await this.resolveRef(tabId, selector);
                if (resolved.error) return { success: false, reason: 'ref_unresolved', error: resolved.error };
                refObjectId = resolved.objectId!;
            }

            // Step 1: describe the target and decide whether it can take text at all.
            const facts: ElementFacts | undefined = refObjectId
                ? await this.callOnNode(tabId, refObjectId, FACTS_ON_THIS)
                : (
                      await this.sendCDP(tabId, 'Runtime.evaluate', {
                          expression: `(function() {
                            const el = document.querySelector(${JSON.stringify(selector)});
                            return el ? (${ELEMENT_FACTS_FN})(el) : null;
                        })()`,
                          returnByValue: true,
                      })
                  )?.result?.value;

            if (!facts) {
                return {
                    success: false,
                    reason: 'not_found',
                    error: `No element matches ${selector}. If this came from ChromeRelayReadDom, pass its ref (e.g. "e10") — refs are accepted here.`,
                };
            }
            if (!facts.editable) {
                return {
                    success: false,
                    reason: 'not_editable',
                    target: facts,
                    error: `${describeElement(facts)} cannot accept typing: it is a <${facts.tag}>, not an input, textarea, or contenteditable element. Find the actual field with ChromeRelayReadDom (look for role "textbox").`,
                };
            }
            if (facts.disabled) {
                return { success: false, reason: 'disabled', target: facts, error: `${describeElement(facts)} is disabled, so it cannot receive text.` };
            }
            if (facts.readOnly) {
                return {
                    success: false,
                    reason: 'readonly',
                    target: facts,
                    error: `${describeElement(facts)} is readonly — text written here is discarded by the page, which is why this used to look like success.`,
                };
            }
            if (!facts.visible) {
                return {
                    success: false,
                    reason: 'not_visible',
                    target: facts,
                    error: `${describeElement(facts)} is not visible to the user (${facts.hiddenReason}); a person could not type into it.`,
                };
            }

            const focusResult = await this.sendCDP(tabId, 'Runtime.evaluate', {
                expression: `(function() {
                    const el = document.querySelector(${JSON.stringify(selector)});
                    if (!el) return { success: false, error: 'Element not found: ' + ${JSON.stringify(selector)} };
                    el.focus();
                    el.scrollIntoView({ behavior: 'smooth', block: 'center' });
                    const isContentEditable = el.isContentEditable || el.getAttribute('contenteditable') === 'true' || el.getAttribute('role') === 'textbox';
                    const isInput = el.tagName === 'INPUT' || el.tagName === 'TEXTAREA';
                    return { success: true, isContentEditable, isInput };
                })()`,
                returnByValue: true,
            });

            const focusEval = refObjectId
                ? {
                      success: true,
                      isContentEditable: !!(facts.tag !== 'input' && facts.tag !== 'textarea'),
                      isInput: facts.tag === 'input' || facts.tag === 'textarea',
                  }
                : (focusResult?.result?.value ?? { success: false, error: 'The page did not answer the focus call.' });
            if (!focusEval.success) return { success: false, reason: 'focus_failed', target: facts, error: focusEval.error };
            if (refObjectId) {
                await this.callOnNode(
                    tabId,
                    refObjectId,
                    `function () { this.focus(); this.scrollIntoView({ behavior: 'instant', block: 'center' }); return true; }`
                );
            }

            if (focusEval.isContentEditable) {
                // For contenteditable elements (React apps like Twitter/X):
                // Use CDP Input.insertText which triggers proper input events
                // that React's synthetic event system can pick up
                await this.actInFront(tabId);
                await this.sendCDP(tabId, 'Input.insertText', { text });
            } else if (refObjectId) {
                // Ref path: write through the resolved node. Re-querying by
                // `selector` here would look up "e10" as a CSS tag name and
                // fail — the same confusion refs exist to remove.
                const wrote = await this.callOnNode(
                    tabId,
                    refObjectId,
                    `function (text) {
                        const proto = this.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
                        const nativeSetter = Object.getOwnPropertyDescriptor(proto, 'value')?.set;
                        if (nativeSetter) nativeSetter.call(this, text);
                        else this.value = text;
                        this.dispatchEvent(new Event('input', { bubbles: true }));
                        this.dispatchEvent(new Event('change', { bubbles: true }));
                        return true;
                    }`,
                    [text]
                );
                if (!wrote) return { success: false, reason: 'write_failed', target: facts, error: 'The page did not accept the write.' };
            } else {
                // For regular input/textarea elements: set value + dispatch events
                const result = await this.sendCDP(tabId, 'Runtime.evaluate', {
                    expression: `(function() {
                        const el = document.querySelector(${JSON.stringify(selector)});
                        if (!el) return { success: false, error: 'Element vanished between the check and the write' };
                        // Use native setter to bypass React's controlled component override
                        const nativeSetter = Object.getOwnPropertyDescriptor(
                            el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype,
                            'value'
                        )?.set;
                        if (nativeSetter) {
                            nativeSetter.call(el, ${JSON.stringify(text)});
                        } else {
                            el.value = ${JSON.stringify(text)};
                        }
                        el.dispatchEvent(new Event('input', { bubbles: true }));
                        el.dispatchEvent(new Event('change', { bubbles: true }));
                        return { success: true };
                    })()`,
                    returnByValue: true,
                });
                const inputResult = result?.result?.value ?? { success: false, error: 'The page did not answer the write call.' };
                if (!inputResult.success) return { success: false, reason: 'write_failed', target: facts, error: inputResult.error };
            }

            if (pressEnter) {
                // Send Enter key via CDP Input.dispatchKeyEvent. Without its
                // text no keypress follows, and a form is not sent.
                await this.actInFront(tabId);
                await this.sendCDP(tabId, 'Input.dispatchKeyEvent', {
                    type: 'keyDown',
                    key: 'Enter',
                    code: 'Enter',
                    windowsVirtualKeyCode: 13,
                    nativeVirtualKeyCode: 13,
                    text: '\r',
                });
                await this.sendCDP(tabId, 'Input.dispatchKeyEvent', {
                    type: 'keyUp',
                    key: 'Enter',
                    code: 'Enter',
                    windowsVirtualKeyCode: 13,
                    nativeVirtualKeyCode: 13,
                });
            }

            // Read the value back. A controlled component can reject or rewrite
            // what was typed, and pressing Enter may have submitted and cleared
            // the field — either way the caller should see what is actually
            // there rather than a bare success.
            const after = refObjectId
                ? await this.callOnNode(tabId, refObjectId, `function () { return this.value !== undefined ? this.value : this.textContent; }`)
                : (
                      await this.sendCDP(tabId, 'Runtime.evaluate', {
                          expression: `(function() {
                            const el = document.querySelector(${JSON.stringify(selector)});
                            if (!el) return null;
                            return el.value !== undefined ? el.value : el.textContent;
                        })()`,
                          returnByValue: true,
                      })
                  )?.result?.value;

            const value = typeof after === 'string' ? after : undefined;
            const out: { success: boolean; target?: ElementFacts; value?: string; note?: string } = { success: true, target: facts, value };
            if (value !== undefined && value !== text && !pressEnter) {
                out.note = value.includes(text)
                    ? `The field now reads "${value.slice(0, 120)}" — the text was appended to existing content rather than replacing it.`
                    : `The field now reads "${value.slice(0, 120)}", which is not what was typed. The page may be reformatting or rejecting the input.`;
            }
            if (pressEnter) out.note = `${out.note ? out.note + ' ' : ''}Enter was pressed; the field may have been submitted and cleared.`;
            return out;
        } catch (e) {
            return { success: false, reason: 'exception', error: e instanceof Error ? e.message : String(e) };
        }
    }

    async readContent(tabId: number): Promise<{ url: string; title: string; markdown: string; truncated: boolean }> {
        if (this.goPost) return this.goElement('read', { tabId });
        // Inject Readability bundle
        await this.sendCDP(tabId, 'Runtime.evaluate', {
            expression: getReadabilityBundle(),
            returnByValue: true,
        });

        // Parse page with Readability.
        //
        // Prune invisible content BEFORE parsing: a cloned document has no
        // computed styles, so Readability would happily include a collapsed
        // menu or a display:none block, and the model would read links that
        // ChromeRelayReadDom (which filters by visibility) never listed. Two
        // tools describing the same page differently is how an agent ends up
        // confidently acting on something that is not on screen.
        const articleResult = await this.sendCDP(tabId, 'Runtime.evaluate', {
            expression: `(function() {
                const Readability = window.Readability;
                if (typeof Readability !== 'function') return null;
                const MARK = 'data-alma-invisible';
                const marked = [];
                for (const el of document.body ? document.body.querySelectorAll('*') : []) {
                    const cs = getComputedStyle(el);
                    if (cs.display === 'none' || cs.visibility === 'hidden' || cs.visibility === 'collapse' || el.hidden) {
                        el.setAttribute(MARK, '1');
                        marked.push(el);
                    }
                }
                const clone = document.cloneNode(true);
                let pruned = 0;
                for (const el of clone.querySelectorAll('[' + MARK + ']')) {
                    el.remove();
                    pruned++;
                }
                for (const el of marked) el.removeAttribute(MARK);
                const reader = new Readability(clone);
                const parsed = reader.parse();
                if (!parsed) return null;
                return { title: parsed.title, content: parsed.content, prunedHiddenNodes: pruned };
            })()`,
            returnByValue: true,
        });

        const article = articleResult?.result?.value ?? null;

        let html: string;
        if (article?.content) {
            html = article.content;
        } else {
            // Same visibility rule on the fallback path — otherwise a page
            // Readability cannot parse silently goes back to leaking hidden
            // content.
            const fallbackResult = await this.sendCDP(tabId, 'Runtime.evaluate', {
                expression: `(function() {
                    const pick = () => {
                        const selectors = ['main', 'article', '[role="main"]', '.content', '#content', '.post', '.article'];
                        for (const sel of selectors) {
                            const el = document.querySelector(sel);
                            if (el && el.innerHTML.length > 500) return el;
                        }
                        return document.body;
                    };
                    const src = pick();
                    if (!src) return '';
                    const clone = src.cloneNode(true);
                    const live = src.querySelectorAll('*');
                    const copies = clone.querySelectorAll('*');
                    for (let i = live.length - 1; i >= 0; i--) {
                        const cs = getComputedStyle(live[i]);
                        if (cs.display === 'none' || cs.visibility === 'hidden' || cs.visibility === 'collapse' || live[i].hidden) {
                            copies[i] && copies[i].remove();
                        }
                    }
                    return clone.innerHTML;
                })()`,
                returnByValue: true,
            });
            html = fallbackResult?.result?.value ?? '';
        }

        const markdown = htmlToMarkdown(html);
        const truncated = markdown.length > MAX_MARKDOWN_CHARS;
        const sliced = truncated ? markdown.slice(0, MAX_MARKDOWN_CHARS) + '\n...' : markdown;

        // Get title and URL
        const titleResult = await this.sendCDP(tabId, 'Runtime.evaluate', {
            expression: 'document.title',
            returnByValue: true,
        });
        const urlResult = await this.sendCDP(tabId, 'Runtime.evaluate', {
            expression: 'window.location.href',
            returnByValue: true,
        });

        const title = article?.title ?? titleResult?.result?.value ?? '';
        const url = urlResult?.result?.value ?? '';

        return { url, title, markdown: sliced, truncated };
    }

    async readDom(tabId: number, filter: 'all' | 'interactive' = 'interactive'): Promise<{ url: string; title: string; elements: string; usage?: string }> {
        if (this.goPost && filter === 'interactive') return this.goElement('read-dom', { tabId });
        // Use CDP Accessibility.getFullAXTree for a compact, token-efficient DOM representation
        // Inspired by actionbook/pinchtab approach
        const SKIP_ROLES = new Set(['none', 'generic', 'InlineTextBox', 'ignored']);
        const INTERACTIVE_ROLES = new Set([
            'button',
            'link',
            'textbox',
            'searchbox',
            'combobox',
            'listbox',
            'option',
            'checkbox',
            'radio',
            'switch',
            'slider',
            'spinbutton',
            'menuitem',
            'menuitemcheckbox',
            'menuitemradio',
            'tab',
            'treeitem',
        ]);
        const STRUCTURAL_ROLES = new Set([
            'generic',
            'group',
            'list',
            'table',
            'row',
            'rowgroup',
            'grid',
            'treegrid',
            'menu',
            'menubar',
            'toolbar',
            'tablist',
            'tree',
            'directory',
            'document',
            'application',
            'presentation',
            'none',
        ]);

        try {
            const axTree = await this.sendCDP(tabId, 'Accessibility.getFullAXTree', {});
            const nodes = axTree?.nodes || [];

            // Build parent→depth map
            const parentMap = new Map<string, string>();
            for (const node of nodes) {
                const nid = node.nodeId;
                if (node.childIds) {
                    for (const cid of node.childIds) {
                        parentMap.set(cid, nid);
                    }
                }
            }
            const depthCache = new Map<string, number>();
            const getDepth = (nodeId: string): number => {
                if (depthCache.has(nodeId)) return depthCache.get(nodeId)!;
                const parent = parentMap.get(nodeId);
                const d = parent ? getDepth(parent) + 1 : 0;
                depthCache.set(nodeId, d);
                return d;
            };

            // Extract and format nodes
            type A11yEntry = {
                ref: string;
                role: string;
                name: string;
                value?: string;
                depth: number;
                focused?: boolean;
                disabled?: boolean;
                backendNodeId: number;
            };
            const entries: A11yEntry[] = [];
            let refCounter = 0;

            for (const node of nodes) {
                if (node.ignored?.value) continue;
                const role = node.role?.value || '';
                const name = node.name?.value || '';
                if (SKIP_ROLES.has(role)) continue;
                if (role === 'StaticText' && !name) continue;
                if (filter === 'interactive' && !INTERACTIVE_ROLES.has(role)) continue;

                const depth = getDepth(node.nodeId || '');
                if (depth > 15) continue; // Safety depth limit

                const backendNodeId = node.backendDOMNodeId || 0;
                const value = node.value?.value;
                let focused = false;
                let disabled = false;
                if (node.properties) {
                    for (const prop of node.properties) {
                        if (prop.name === 'focused') focused = !!prop.value?.value;
                        if (prop.name === 'disabled') disabled = !!prop.value?.value;
                    }
                }

                entries.push({
                    ref: `e${refCounter++}`,
                    role,
                    name,
                    value: value || undefined,
                    depth,
                    focused: focused || undefined,
                    disabled: disabled || undefined,
                    backendNodeId,
                });
            }

            // Attach the DOM-side facts a caller needs in order to act: tag,
            // id, href, form-control name/type, and a selector that actually
            // works. Without them the model was handed refs it could not use
            // and identical link texts it could not tell apart, and had to
            // dump outerHTML through Eval just to find an id.
            //
            // ONE DOM.getDocument for the whole page — per-node resolution
            // would mean hundreds of round trips over the relay WebSocket.
            const domFacts = new Map<number, { tag: string; attrs: Record<string, string>; path?: string }>();
            try {
                const doc = await this.sendCDP(tabId, 'DOM.getDocument', { depth: -1, pierce: true });
                // Each node carries a self-describing CSS path built from the
                // same tree. Correlating by document-order index instead looked
                // cheaper and was wrong on any real page: <template> contents
                // and pierced shadow roots are in this tree but not in
                // querySelectorAll('*'), so every element after the first one
                // shifted — GitHub's visible search button came back marked
                // display:none. A path either resolves to the right element or
                // to nothing; it cannot resolve to someone else's.
                //
                // `null` marks a subtree no document-level querySelector can
                // reach (shadow roots, iframe documents); it propagates down so
                // those nodes stay unannotated instead of being mistaken for
                // roots of their own.
                // eslint-disable-next-line @typescript-eslint/no-explicit-any
                const walkDom = (node: any, parentPath: string | null | undefined, nthChild: number) => {
                    if (!node) return;
                    let ownPath: string | null | undefined;
                    if (node.nodeType === 1 && node.nodeName) {
                        const tag = String(node.nodeName).toLowerCase();
                        ownPath = parentPath === null ? null : parentPath === undefined ? tag : `${parentPath} > ${tag}:nth-child(${nthChild})`;
                        if (node.backendNodeId) {
                            const attrs: Record<string, string> = {};
                            const flat: string[] = node.attributes || [];
                            for (let i = 0; i + 1 < flat.length; i += 2) attrs[flat[i]] = flat[i + 1];
                            domFacts.set(node.backendNodeId, { tag, attrs, path: ownPath ?? undefined });
                        }
                    } else if (node.nodeType === 9) {
                        ownPath = parentPath === null ? null : undefined; // document: its element child is the root
                    } else {
                        ownPath = parentPath;
                    }
                    let nth = 0;
                    for (const child of node.children || []) {
                        if (child.nodeType === 1) nth++;
                        walkDom(child, ownPath, nth);
                    }
                    if (node.contentDocument) walkDom(node.contentDocument, null, 0);
                    for (const root of node.shadowRoots || []) walkDom(root, null, 0);
                };
                walkDom(doc?.root, undefined, 0);
            } catch {
                /* enrichment only — the tree is still usable without it */
            }

            // Which of those elements the user cannot actually reach. The AX
            // tree drops display:none on its own but happily lists an
            // opacity:0, scaled-away, or covered element, so ReadDom used to
            // advertise things Click then refused. One page pass over the
            // paths we care about; sparse answer, only the unreachable ones.
            const hiddenByPath = new Map<string, string>();
            const paths = [...new Set(entries.map(e => domFacts.get(e.backendNodeId)?.path).filter((p): p is string => !!p))];
            if (paths.length) {
                try {
                    const probe = await this.sendCDP(tabId, 'Runtime.evaluate', {
                        expression: `(function() {
                        const facts = ${ELEMENT_FACTS_FN};
                        const paths = ${JSON.stringify(paths)};
                        const out = {};
                        for (const p of paths) {
                            let el = null;
                            try { el = document.querySelector(p); } catch (e) { continue; }
                            if (!el) continue;
                            const f = facts(el);
                            if (!f.visible) out[p] = f.hiddenReason || 'not visible';
                        }
                        return out;
                    })()`,
                        returnByValue: true,
                    });
                    for (const [k, v] of Object.entries(probe?.result?.value ?? {})) hiddenByPath.set(k, String(v));
                } catch {
                    /* without this the lines simply carry no hidden marker */
                }
            }

            // Compact tree: remove empty structural nodes without meaningful descendants
            const hasDescendant = new Array(entries.length).fill(false);
            for (let i = entries.length - 1; i >= 0; i--) {
                const d = entries[i].depth;
                for (let j = i + 1; j < entries.length; j++) {
                    if (entries[j].depth <= d) break;
                    if (INTERACTIVE_ROLES.has(entries[j].role) || entries[j].name || hasDescendant[j]) {
                        hasDescendant[i] = true;
                        break;
                    }
                }
            }
            const compacted = entries.filter((e, i) => {
                if (!STRUCTURAL_ROLES.has(e.role)) return true;
                if (INTERACTIVE_ROLES.has(e.role)) return true;
                if (e.name) return true;
                return hasDescendant[i];
            });

            // Format as compact one-line-per-node (60-70% fewer tokens than JSON)
            // Max 4000 chars output
            const MAX_CHARS = 6000;
            let output = '';
            const refs = new Map<string, RefEntry>();

            for (const e of compacted) {
                const dom = domFacts.get(e.backendNodeId);
                const attrs = dom?.attrs ?? {};
                // A selector the caller can reuse verbatim. id wins; then a
                // distinguishing attribute; tag alone is a last resort and is
                // marked as such by being omitted when it cannot disambiguate.
                let selector: string | undefined;
                if (attrs.id) selector = `#${CSS_ident(attrs.id)}`;
                else if (dom && attrs.name) selector = `${dom.tag}[name="${attrs.name}"]`;
                else if (dom && attrs['aria-label']) selector = `${dom.tag}[aria-label="${attrs['aria-label']}"]`;
                else if (dom && attrs['data-testid']) selector = `${dom.tag}[data-testid="${attrs['data-testid']}"]`;

                refs.set(e.ref, { backendNodeId: e.backendNodeId, role: e.role, name: e.name, selector });

                let line = `${'  '.repeat(Math.min(e.depth, 6))}${e.ref} ${e.role}`;
                if (e.name) line += ` "${e.name.substring(0, 80)}"`;
                if (e.value) line += ` val="${e.value.substring(0, 40)}"`;
                if (dom) {
                    line += ` <${dom.tag}`;
                    if (attrs.id) line += `#${attrs.id}`;
                    line += '>';
                    if (attrs.href) line += ` href=${attrs.href.substring(0, 60)}`;
                    if (attrs.type) line += ` type=${attrs.type}`;
                    if (attrs.name) line += ` name=${attrs.name}`;
                    if (attrs.target) line += ` target=${attrs.target}`;
                }
                if (selector) line += ` sel=${selector}`;
                const flags: string[] = [];
                if (e.focused) flags.push('focused');
                if (e.disabled) flags.push('disabled');
                const hiddenReason = dom?.path ? hiddenByPath.get(dom.path) : undefined;
                if (hiddenReason) flags.push(`hidden: ${hiddenReason}`);
                if (flags.length) line += ` [${flags.join(',')}]`;
                line += '\n';
                if (output.length + line.length > MAX_CHARS) {
                    output += `... (truncated — ${compacted.length} elements found, ${refs.size} shown)\n`;
                    break;
                }
                output += line;
            }

            // Get title and URL
            const titleResult = await this.sendCDP(tabId, 'Runtime.evaluate', { expression: 'document.title', returnByValue: true });
            const urlResult = await this.sendCDP(tabId, 'Runtime.evaluate', { expression: 'window.location.href', returnByValue: true });

            const title = titleResult?.result?.value ?? '';
            const url = urlResult?.result?.value ?? '';

            this.refSnapshots.set(tabId, { url, capturedAt: Date.now(), refs });

            return {
                url,
                title,
                elements: output || '(no interactive elements found)',
                usage:
                    'Pass a ref (e.g. "e4") straight to ChromeRelayClick/ChromeRelayType as the selector — no need to build CSS. ' +
                    'Refs belong to THIS snapshot: after the page navigates or re-renders, read the DOM again rather than reusing them ' +
                    '(a stale ref is reported as such instead of silently hitting the wrong element). ' +
                    'Anything the user cannot actually reach — transparent, scaled away, covered by another element, or parked off the ' +
                    'document — is marked [hidden: …] on its line, and Click refuses it unless you pass allowHidden. Elements that are ' +
                    'merely scrolled out of view are not marked: clicking scrolls to them.',
            };
        } catch (err) {
            // Fallback: use simple JS extraction if AX tree fails
            console.warn('[ChromeRelay] AX tree failed, falling back to JS extraction:', err);
            const result = await this.sendCDP(tabId, 'Runtime.evaluate', {
                expression: `(function() {
                    const results = [];
                    const els = document.querySelectorAll('a, button, input, textarea, select, [role="button"], [role="link"], [onclick], [tabindex]');
                    els.forEach((el, i) => {
                        if (i >= 100) return;
                        const rect = el.getBoundingClientRect();
                        if (rect.width === 0 || rect.height === 0) return;
                        const text = (el.textContent || '').trim().substring(0, 60);
                        const tag = el.tagName.toLowerCase();
                        let sel = el.id ? '#' + el.id : (el.getAttribute('aria-label') ? tag + '[aria-label="' + el.getAttribute('aria-label') + '"]' : tag);
                        results.push(sel + (text ? ' "' + text + '"' : ''));
                    });
                    return results.join('\\n');
                })()`,
                returnByValue: true,
            });
            const titleResult = await this.sendCDP(tabId, 'Runtime.evaluate', { expression: 'document.title', returnByValue: true });
            const urlResult = await this.sendCDP(tabId, 'Runtime.evaluate', { expression: 'window.location.href', returnByValue: true });
            return {
                url: urlResult?.result?.value ?? '',
                title: titleResult?.result?.value ?? '',
                elements: result?.result?.value ?? '(empty)',
            };
        }
    }

    /**
     * Evaluate code in the page and wait for the answer.
     *
     * `awaitPromise` is the whole point: without it a Promise serialises to
     * `{}` and the caller gets an empty object instead of the value —
     * `await fetch(...)` silently produced nothing. Top-level `await` is
     * wrapped in an async IIFE so it parses, and the JS type of the result is
     * reported so `{}` can be told apart from "an object with no own
     * enumerable properties".
     */
    async evaluate(tabId: number, code: string): Promise<{ result: string; type?: string; error?: string }> {
        try {
            // replMode gives DevTools-console semantics: top-level `await`
            // parses, and the value of the last expression comes back even
            // when the snippet is a series of statements. Without it,
            // `const r = await fetch(...); await r.text()` evaluated to
            // undefined and the caller saw nothing.
            //
            // Evaluate by reference first: in replMode the `awaitPromise` flag
            // does not settle a promise the snippet *returns*, so a bare
            // `new Promise(...)` would serialise to `{}` — the exact bug this
            // is fixing. Settle it explicitly when we see one.
            let evalResult = await this.sendCDP(tabId, 'Runtime.evaluate', {
                expression: code,
                returnByValue: false,
                awaitPromise: true,
                replMode: true,
                userGesture: true,
            });

            if (evalResult?.exceptionDetails) {
                const errorText = evalResult.exceptionDetails.exception?.description || evalResult.exceptionDetails.text || 'Unknown evaluation error';
                return { result: '', error: errorText };
            }

            const objectId = evalResult?.result?.objectId;
            if (evalResult?.result?.subtype === 'promise' && objectId) {
                const settled = await this.sendCDP(tabId, 'Runtime.awaitPromise', { promiseObjectId: objectId, returnByValue: true });
                if (settled?.exceptionDetails) {
                    const errorText = settled.exceptionDetails.exception?.description || settled.exceptionDetails.text || 'The promise rejected';
                    return { result: '', error: errorText };
                }
                evalResult = settled;
            } else if (objectId) {
                // Non-promise object: fetch it by value in one more hop.
                const byValue = await this.sendCDP(tabId, 'Runtime.callFunctionOn', {
                    objectId,
                    functionDeclaration: 'function () { return this; }',
                    returnByValue: true,
                });
                if (byValue?.result) evalResult = byValue;
            }

            const value = evalResult?.result?.value;
            const type = evalResult?.result?.subtype || evalResult?.result?.type;
            if (value === undefined && type === 'undefined') {
                return {
                    result: '',
                    type,
                    error: 'The code ran and evaluated to undefined — end the snippet with the expression whose value you want back.',
                };
            }
            const resultStr = typeof value === 'string' ? value : JSON.stringify(value, null, 2);
            return { result: resultStr ?? '', type };
        } catch (e) {
            return { result: '', error: e instanceof Error ? e.message : String(e) };
        }
    }

    async scroll(tabId: number, direction: 'up' | 'down', amount = 500): Promise<{ success: boolean }> {
        const pixels = direction === 'up' ? -amount : amount;
        await this.sendCDP(tabId, 'Runtime.evaluate', {
            expression: `window.scrollBy(0, ${pixels})`,
            returnByValue: true,
        });
        return { success: true };
    }

    async uploadFile(tabId: number, selector: string, filePath: string): Promise<{ success: boolean; error?: string }> {
        try {
            // Find the file input element using DOM.querySelector
            const docResult = await this.sendCDP(tabId, 'DOM.getDocument', { depth: 0 });
            const rootNodeId = docResult?.root?.nodeId;
            if (!rootNodeId) {
                return { success: false, error: 'Could not get document root' };
            }

            const queryResult = await this.sendCDP(tabId, 'DOM.querySelector', {
                nodeId: rootNodeId,
                selector,
            });
            const nodeId = queryResult?.nodeId;
            if (!nodeId || nodeId === 0) {
                // Try creating a file input if selector not found (for drag-drop style uploads)
                const createResult = await this.sendCDP(tabId, 'Runtime.evaluate', {
                    expression: `(() => {
                        let input = document.querySelector('${selector.replace(/'/g, "\\'")}');
                        if (!input) {
                            // Look for any file input on the page
                            input = document.querySelector('input[type="file"]');
                        }
                        if (input) {
                            input.style.display = 'block';
                            input.style.opacity = '1';
                            return true;
                        }
                        return false;
                    })()`,
                    returnByValue: true,
                });
                if (!createResult?.result?.value) {
                    return { success: false, error: `Element not found: ${selector}` };
                }
                // Re-query after making visible
                const retryResult = await this.sendCDP(tabId, 'DOM.querySelector', {
                    nodeId: rootNodeId,
                    selector: selector === 'input[type="file"]' ? selector : 'input[type="file"]',
                });
                if (!retryResult?.nodeId || retryResult.nodeId === 0) {
                    return { success: false, error: 'File input not found even after retry' };
                }
                await this.sendCDP(tabId, 'DOM.setFileInputFiles', {
                    nodeId: retryResult.nodeId,
                    files: [filePath],
                });
                return { success: true };
            }

            // Set the file on the input element
            await this.sendCDP(tabId, 'DOM.setFileInputFiles', {
                nodeId,
                files: [filePath],
            });
            return { success: true };
        } catch (err) {
            return { success: false, error: err instanceof Error ? err.message : String(err) };
        }
    }

    async goBack(tabId: number): Promise<{ success: boolean }> {
        await this.sendCDP(tabId, 'Runtime.evaluate', {
            expression: 'history.back()',
            returnByValue: true,
        });
        return { success: true };
    }

    async goForward(tabId: number): Promise<{ success: boolean }> {
        await this.sendCDP(tabId, 'Runtime.evaluate', {
            expression: 'history.forward()',
            returnByValue: true,
        });
        return { success: true };
    }

    // -------------------------
    // Token management
    // -------------------------

    generateToken(): string {
        this.notInGoMode('token');
        authToken = randomBytes(32).toString('hex');
        this.persistToken(authToken);
        return authToken;
    }

    validateToken(token: string): boolean {
        if (this.goPost) return false;
        if (!authToken) {
            this.loadToken();
        }
        if (!authToken) return false;
        return token === authToken;
    }

    getToken(): string {
        this.notInGoMode('token');
        if (!authToken) {
            this.loadToken();
        }
        if (!authToken) {
            this.generateToken();
        }
        return authToken!;
    }

    private loadToken(): void {
        try {
            const settings = databaseService.getSettings();
            if (settings) {
                const data = JSON.parse(settings.settingsData);
                if (data.chromeRelayAuthToken) {
                    authToken = data.chromeRelayAuthToken;
                }
            }
        } catch {
            // Ignore errors during load
        }
    }

    private persistToken(token: string): void {
        try {
            const settings = databaseService.getSettings();
            const data = settings ? JSON.parse(settings.settingsData) : {};
            data.chromeRelayAuthToken = token;
            databaseService.saveSettings(JSON.stringify(data));
        } catch {
            // Ignore errors during persist
        }
    }

    // -------------------------
    // Extension path management
    // -------------------------

    /** Where this install keeps the extension (the Go server copies it from here). */
    bundledExtensionPath(): string {
        return this.getBundledExtensionPath();
    }

    private getBundledExtensionPath(): string {
        if (app.isPackaged) {
            return path.join(process.resourcesPath, 'chrome-extension');
        }
        // In dev mode, __dirname is out/main/ (compiled output), but source files
        // are at electron/chrome-extension/ relative to the project root.
        // alma-server isn't "packaged" but lays its resources out the same
        // way (Discord: yuancjun).
        const candidates = [
            ...(process.resourcesPath ? [path.join(process.resourcesPath, 'chrome-extension')] : []),
            path.join(app.getAppPath(), 'electron', 'chrome-extension'),
            path.join(app.getAppPath(), '..', 'electron', 'chrome-extension'),
        ];
        for (const candidate of candidates) {
            if (existsSync(path.join(candidate, 'manifest.json'))) {
                return candidate;
            }
        }
        return candidates[0];
    }

    private getStablePath(): string {
        // ~/astra-app/chrome-extension on macOS/Windows; Alma's data dir on Linux,
        // not a folder in $HOME (alma-releases#122). See appDirs.ts.
        return chromeExtensionDir(process.platform, os.homedir(), () => app.getPath('userData'), existsSync);
    }

    getExtensionPath(): string {
        this.notInGoMode('extension folder');
        // Always return the stable path (see getStablePath)
        // Auto-copy from bundled path if not yet copied
        const stablePath = this.getStablePath();
        if (!existsSync(path.join(stablePath, 'manifest.json'))) {
            this.copyExtensionToStablePath(24001);
        }
        return stablePath;
    }

    copyExtensionToStablePath(port: number): string {
        this.notInGoMode('extension folder');
        const stablePath = this.getStablePath();

        const sourcePath = this.getBundledExtensionPath();
        // Without the extension there is nothing to load: leaving a lone
        // config.json made the folder look installed (Discord: yuancjun).
        if (!existsSync(path.join(sourcePath, 'manifest.json'))) {
            throw new Error(`The Chrome extension is missing from this install (looked in ${sourcePath})`);
        }
        mkdirSync(stablePath, { recursive: true });

        // Copy all files from source to stable path
        const copyRecursive = (src: string, dest: string): void => {
            if (!existsSync(dest)) {
                mkdirSync(dest, { recursive: true });
            }
            const entries = readdirSync(src, { withFileTypes: true });
            for (const entry of entries) {
                const srcPath = path.join(src, entry.name);
                const destPath = path.join(dest, entry.name);
                if (entry.isDirectory()) {
                    copyRecursive(srcPath, destPath);
                } else {
                    copyFileSync(srcPath, destPath);
                }
            }
        };
        copyRecursive(sourcePath, stablePath);

        // Write config.json with connection details
        const config = {
            port,
            token: this.getToken(),
        };
        writeFileSync(path.join(stablePath, 'config.json'), JSON.stringify(config, null, 2));

        return stablePath;
    }

    /**
     * Launch a browser with the relay extension preloaded. Branded Google
     * Chrome ignores `--load-extension` since Chrome 137, and a Chrome that
     * is already running hands the launch to the open instance without its
     * flags, so the old "launch Chrome" silently did nothing (Discord:
     * ydzh, '点击"launch chrome with extensions"没有任何反应'). Only builds
     * that still honor the switch are launched — Chromium and Chrome for
     * Testing. With only branded Chrome installed, fail with
     * LOAD_EXTENSION_UNSUPPORTED so settings can steer to Load unpacked.
     */
    launchChromeWithExtension(): Promise<void> {
        this.notInGoMode('launch');
        return new Promise((resolve, reject) => {
            const home = os.homedir();
            let loadable: string[] = [];
            let branded: string[] = [];
            if (process.platform === 'darwin') {
                loadable = [
                    '/Applications/Chromium.app/Contents/MacOS/Chromium',
                    path.join(home, 'Applications', 'Chromium.app', 'Contents', 'MacOS', 'Chromium'),
                    '/Applications/Google Chrome for Testing.app/Contents/MacOS/Google Chrome for Testing',
                    path.join(home, 'Applications', 'Google Chrome for Testing.app', 'Contents', 'MacOS', 'Google Chrome for Testing'),
                ];
                branded = [
                    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
                    '/Applications/Google Chrome Canary.app/Contents/MacOS/Google Chrome Canary',
                    path.join(home, 'Applications', 'Google Chrome.app', 'Contents', 'MacOS', 'Google Chrome'),
                ];
            } else if (process.platform === 'win32') {
                const local = process.env['LOCALAPPDATA'] || '';
                loadable = [path.join(local, 'Chromium', 'Application', 'chrome.exe')];
                branded = [
                    path.join(process.env['PROGRAMFILES'] || 'C:\\Program Files', 'Google', 'Chrome', 'Application', 'chrome.exe'),
                    path.join(process.env['PROGRAMFILES(X86)'] || 'C:\\Program Files (x86)', 'Google', 'Chrome', 'Application', 'chrome.exe'),
                    path.join(local, 'Google', 'Chrome', 'Application', 'chrome.exe'),
                ];
            } else {
                loadable = ['/usr/bin/chromium', '/usr/bin/chromium-browser', '/snap/bin/chromium'];
                branded = ['/usr/bin/google-chrome', '/usr/bin/google-chrome-stable'];
            }

            const browserPath = loadable.find(candidate => existsSync(candidate));
            if (!browserPath) {
                const error = new Error(
                    branded.some(candidate => existsSync(candidate))
                        ? 'Google Chrome no longer loads extensions from the command line; install it with Load unpacked'
                        : 'Could not find Chrome installation'
                ) as Error & { code?: string };
                error.code = branded.some(candidate => existsSync(candidate)) ? 'LOAD_EXTENSION_UNSUPPORTED' : 'CHROME_NOT_FOUND';
                reject(error);
                return;
            }

            const extensionPath = this.copyExtensionToStablePath(24001);
            const child = execFile(browserPath, [`--load-extension=${extensionPath}`], () => {
                // The browser runs on its own; its exit is not ours to handle.
            });
            child.unref?.();
            resolve();
        });
    }
}

export const chromeRelayManager = new ChromeRelayManager();
