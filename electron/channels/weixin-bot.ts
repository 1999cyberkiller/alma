/* eslint-disable @typescript-eslint/no-explicit-any */
/**
 * WeChat (微信) Bot Adapter for Alma
 *
 * Direct iLink Bot API integration — no SDK dependency.
 * Based on the wails-gui WeChat integration pattern.
 */

import * as fs from 'fs';
import * as path from 'path';
import * as os from 'os';
import * as crypto from 'crypto';
import { execFile } from 'child_process';
import { promisify } from 'util';
import { BoundedSeenSet } from './inbound-dedupe';
import { RecentTextStore, idsOf, parseWeixinJson, quoteContext } from './weixin-ref';
import { app } from '../headless/electron-shim';
import { authEndpoint } from '../auth-endpoint';

const execFileAsync = promisify(execFile);

// ── Types ──

export interface WeixinSettings {
    enabled: boolean;
    defaultModel?: string;
}

export interface MediaAttachment {
    type: 'image' | 'audio' | 'video' | 'file';
    buffer: Buffer;
    mimeType: string;
    fileName?: string;
}

export interface WeixinReply {
    text?: string;
    /** File paths of media to send back (image/video/file) */
    mediaFiles?: string[];
    /** Audio buffer to send as MP3 file attachment (voice bubbles not supported by iLink Bot API) */
    voiceBuffer?: Buffer;
}

export interface WeixinMessageHandler {
    (conversationId: string, text: string, contextToken: string, media?: MediaAttachment[]): Promise<WeixinReply>;
}

interface WeixinCredentials {
    bot_token: string;
    base_url: string;
    bot_id: string;
    user_id: string;
}

interface QrCodeResponse {
    ret: number;
    qrcode: string;
    qrcode_img_content: string;
}

interface QrStatusResponse {
    errcode: number;
    errmsg: string;
    status: string; // "wait" | "scaned" | "confirmed" | "expired"
    bot_token?: string;
    ilink_bot_id?: string;
    baseurl?: string;
    ilink_user_id?: string;
}

/** getupdates errcode for a stale/expired bot token (see openclaw-weixin session-guard.ts). */
const STALE_TOKEN_ERRCODE = -14;
const STALE_TOKEN_PAUSE_MS = 60 * 60 * 1000;
/** How often a stale-token pause checks whether a re-login replaced the token. */
const STALE_TOKEN_RECHECK_MS = 5000;
/** Floor for an empty poll that returned without long-polling. */
const MIN_EMPTY_POLL_MS = 1000;

interface GetUpdatesResponse {
    ret?: number;
    errcode: number;
    errmsg: string;
    get_updates_buf: string;
    sync_buf: string;
    msgs: WeixinMessage[];
}

interface WeixinMessage {
    seq: number;
    message_id: string; // uint64, kept exact by parseWeixinJson
    message_type: number; // 1=USER, 2=SYSTEM
    from_user_id: string;
    to_user_id: string;
    client_id: string;
    create_time_ms: number;
    item_list: WeixinMessageItem[];
    context_token: string;
}

interface CDNMedia {
    encrypt_query_param?: string;
    aes_key?: string;
    full_url?: string;
}

interface RefMessage {
    message_item?: WeixinMessageItem;
    title?: string;
    // Quotes may carry only the quoted message's server id (svrid and the
    // like) instead of the message itself; see weixin-ref.ts.
    [key: string]: unknown;
}

interface WeixinMessageItem {
    type: number; // 1=TEXT, 2=IMAGE, 3=VOICE, 4=VIDEO, 5=FILE
    text_item?: { text: string };
    image_item?: {
        media?: CDNMedia;
        aeskey?: string; // hex string, preferred over media.aes_key
    };
    voice_item?: { media?: CDNMedia; text?: string };
    file_item?: { media?: CDNMedia; file_name?: string };
    video_item?: { media?: CDNMedia };
    ref_msg?: RefMessage;
    file_name?: string;
    file_size?: number;
}

// ── Constants ──

const WEIXIN_API_BASE = 'https://ilinkai.weixin.qq.com';
const CDN_BASE_URL = 'https://novac2c.cdn.weixin.qq.com/c2c';
const BASE_INFO = { channel_version: '0.1.0' };
const MSG_TYPE_USER = 1;
const ITEM_TYPE_TEXT = 1;
const ITEM_TYPE_IMAGE = 2;
const ITEM_TYPE_VOICE = 3;
const ITEM_TYPE_FILE = 4;
const ITEM_TYPE_VIDEO = 5;
const QR_FETCH_TIMEOUT_MS = 15_000;
// get_qrcode_status is a long poll that holds the request for about 30s, so
// its timeout must outlast that, and a timeout means "no scan yet" (Discord: yuancjun).
const QR_STATUS_TIMEOUT_MS = 45_000;

// ── Logging ──

function debugLog(msg: string, ...args: unknown[]) {
    const line = `${new Date().toISOString()} ${msg} ${args.map(a => (typeof a === 'object' ? JSON.stringify(a) : String(a))).join(' ')}\n`;
    try {
        const logDir = path.join(os.tmpdir(), 'astra-app-logs');
        if (!fs.existsSync(logDir)) fs.mkdirSync(logDir, { recursive: true });
        const date = new Date().toISOString().slice(0, 10);
        fs.appendFileSync(path.join(logDir, `weixin-bot-${date}.log`), line);
    } catch {
        /* ignore */
    }
    console.log(msg, ...args);
}

// ── Helpers ──

function randomWechatUIN(): string {
    const buf = crypto.randomBytes(4);
    const n = buf.readUInt32LE(0);
    return Buffer.from(String(n), 'utf-8').toString('base64');
}

function stateDir(): string {
    try {
        return path.join(app.getPath('userData'), 'weixin-state');
    } catch {
        return path.join(os.homedir(), '.config', 'astra-app', 'weixin-state');
    }
}

// ── Credential persistence ──

function saveCredentials(creds: WeixinCredentials): void {
    const dir = stateDir();
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(path.join(dir, 'credentials.json'), JSON.stringify(creds, null, 2), 'utf-8');
    try {
        fs.chmodSync(path.join(dir, 'credentials.json'), 0o600);
    } catch {
        /* ignore */
    }
}

function loadCredentials(): WeixinCredentials | null {
    try {
        const data = fs.readFileSync(path.join(stateDir(), 'credentials.json'), 'utf-8');
        const creds = JSON.parse(data) as WeixinCredentials;
        return creds.bot_token ? creds : null;
    } catch {
        return null;
    }
}

function clearCredentials(): void {
    for (const name of ['credentials.json', 'cursor.json', CONTEXT_TOKENS_FILE]) {
        try {
            fs.unlinkSync(path.join(stateDir(), name));
        } catch {
            /* ignore */
        }
    }
}

// ── Context tokens ──
// sendmessage must carry the context_token of the user's latest message.
// Kept only in memory, a restart sent every reply with an empty token until
// that user wrote again, and WeChat drops such a send without an error the
// old code looked at: replies (and routines' results) after a restart never
// arrived. They are kept next to the cursor.

export const CONTEXT_TOKENS_FILE = 'context-tokens.json';

export function loadContextTokens(dir = stateDir()): Map<string, string> {
    try {
        const data = JSON.parse(fs.readFileSync(path.join(dir, CONTEXT_TOKENS_FILE), 'utf-8'));
        const out = new Map<string, string>();
        if (data && typeof data === 'object') {
            for (const [user, token] of Object.entries(data)) {
                if (typeof token === 'string' && token) out.set(user, token);
            }
        }
        return out;
    } catch {
        return new Map();
    }
}

export function saveContextTokens(tokens: Map<string, string>, dir = stateDir()): void {
    try {
        fs.mkdirSync(dir, { recursive: true });
        const file = path.join(dir, CONTEXT_TOKENS_FILE);
        fs.writeFileSync(file, JSON.stringify(Object.fromEntries(tokens)), 'utf-8');
        fs.chmodSync(file, 0o600);
    } catch (err) {
        debugLog('[WeixinBot] Saving context tokens failed:', err instanceof Error ? err.message : err);
    }
}

/**
 * The error a sendmessage answer carries (ret / errcode not 0), or null. The
 * API answers a refused send with HTTP 200, so an unchecked answer hid every
 * failed reply.
 */
/** Ends the error of a send WeChat refuses for an expired session. */
export const WEIXIN_EXPIRED_HINT = 'WeChat needs a new message from this user before the bot can write to them again / 微信会话已过期，请先给机器人发一条消息';

/**
 * WeChat refused the send for its context — ret -2 ("prepare failed") or
 * -14 (session timeout), which an expired context_token answers.
 */
export function weixinStaleContext(resp: unknown): boolean {
    if (!resp || typeof resp !== 'object') return false;
    const r = resp as Record<string, unknown>;
    return r.ret === -2 || r.ret === -14 || r.errcode === -14;
}

export function weixinSendError(resp: unknown): string | null {
    if (!resp || typeof resp !== 'object') return null;
    const r = resp as Record<string, unknown>;
    const ret = typeof r.ret === 'number' ? r.ret : 0;
    const errcode = typeof r.errcode === 'number' ? r.errcode : 0;
    if (ret === 0 && errcode === 0) return null;
    return `sendmessage failed: ret=${ret} errcode=${errcode}${r.errmsg ? ` ${String(r.errmsg)}` : ''}`;
}

function saveCursor(cursor: string): void {
    const dir = stateDir();
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(path.join(dir, 'cursor.json'), JSON.stringify({ cursor }), 'utf-8');
}

function loadCursor(): string {
    try {
        const data = fs.readFileSync(path.join(stateDir(), 'cursor.json'), 'utf-8');
        return JSON.parse(data).cursor || '';
    } catch {
        return '';
    }
}

// ── API Client ──

async function apiGet(url: string, headers?: Record<string, string>, timeoutMs = QR_FETCH_TIMEOUT_MS): Promise<any> {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), timeoutMs);
    try {
        // The QR login endpoints; contract tests point them at a mock (B95).
        const res = await fetch(authEndpoint(url), {
            method: 'GET',
            headers: { 'X-WECHAT-UIN': randomWechatUIN(), ...headers },
            signal: controller.signal,
        });
        const text = await res.text();
        if (!res.ok) throw new Error(`HTTP ${res.status}: ${text}`);
        return JSON.parse(text);
    } finally {
        clearTimeout(timer);
    }
}

async function apiPost(baseUrl: string, endpoint: string, body: any, token: string): Promise<any> {
    const bodyStr = JSON.stringify(body);
    const url = `${baseUrl}${endpoint}`;
    const verbose = !endpoint.includes('getupdates');
    if (verbose) debugLog('[WeixinAPI] POST', endpoint);
    const res = await fetch(url, {
        method: 'POST',
        headers: {
            Authorization: `Bearer ${token}`,
            AuthorizationType: 'ilink_bot_token',
            'X-WECHAT-UIN': randomWechatUIN(),
            'Content-Type': 'application/json',
        },
        body: bodyStr,
    });
    const text = await res.text();
    if (verbose) debugLog('[WeixinAPI] POST', endpoint, '->', res.status, text.substring(0, 300));
    if (!res.ok) throw new Error(`HTTP ${res.status}: ${text}`);
    return parseWeixinJson(text);
}

// ── CDN media download (images are AES-128-ECB encrypted) ──

function parseAesKey(aesKeyRaw: string): Buffer {
    // Direct hex string (32 hex chars = 16 bytes) — most common for image_item.aeskey
    if (/^[0-9a-fA-F]{32}$/.test(aesKeyRaw)) {
        return Buffer.from(aesKeyRaw, 'hex');
    }
    // base64-encoded raw 16 bytes
    const decoded = Buffer.from(aesKeyRaw, 'base64');
    if (decoded.length === 16) return decoded;
    // base64(hex string of 16 bytes)
    if (decoded.length === 32 && /^[0-9a-fA-F]{32}$/.test(decoded.toString('ascii'))) {
        return Buffer.from(decoded.toString('ascii'), 'hex');
    }
    throw new Error(`Invalid AES key: ${aesKeyRaw}`);
}

function encryptAesEcb(plaintext: Buffer, key: Buffer): Buffer {
    const cipher = crypto.createCipheriv('aes-128-ecb', key, null);
    return Buffer.concat([cipher.update(plaintext), cipher.final()]);
}

function decryptAesEcb(ciphertext: Buffer, key: Buffer): Buffer {
    const decipher = crypto.createDecipheriv('aes-128-ecb', key, null);
    return Buffer.concat([decipher.update(ciphertext), decipher.final()]);
}

/**
 * Download and decrypt an image from WeChat CDN.
 * Matches the SDK's downloadMediaFromItem logic for IMAGE type.
 */
async function downloadCdnMedia(media: CDNMedia | undefined, hexAesKey?: string): Promise<Buffer | null> {
    if (!media) return null;
    if (!media.encrypt_query_param && !media.full_url) return null;

    try {
        // Build download URL: prefer full_url, fallback to CDN base + encrypt_query_param
        const url = media.full_url || `${CDN_BASE_URL}/download?encrypted_query_param=${encodeURIComponent(media.encrypt_query_param!)}`;

        // Resolve AES key: prefer hex aeskey from image_item, fallback to media.aes_key (base64)
        const aesKeyBase64 = hexAesKey ? Buffer.from(hexAesKey, 'hex').toString('base64') : media.aes_key;

        debugLog('[WeixinBot] CDN downloading:', url.substring(0, 120));
        const res = await fetch(url);
        if (!res.ok) {
            const body = await res.text().catch(() => '');
            debugLog('[WeixinBot] CDN download failed:', res.status, body.substring(0, 200));
            return null;
        }
        const encrypted = Buffer.from(await res.arrayBuffer());
        debugLog('[WeixinBot] CDN downloaded:', encrypted.length, 'bytes');

        if (aesKeyBase64) {
            const key = parseAesKey(aesKeyBase64);
            const decrypted = decryptAesEcb(encrypted, key);
            debugLog('[WeixinBot] CDN decrypted:', decrypted.length, 'bytes, magic:', decrypted.slice(0, 4).toString('hex'));
            return decrypted;
        }
        return encrypted;
    } catch (err) {
        debugLog('[WeixinBot] CDN error:', err instanceof Error ? err.message : err);
        return null;
    }
}

// ── MIME helpers ──

function getMimeFromFilename(filename?: string): string {
    if (!filename) return 'application/octet-stream';
    const ext = filename.split('.').pop()?.toLowerCase();
    const mimeMap: Record<string, string> = {
        jpg: 'image/jpeg',
        jpeg: 'image/jpeg',
        png: 'image/png',
        gif: 'image/gif',
        webp: 'image/webp',
        mp4: 'video/mp4',
        mov: 'video/quicktime',
        avi: 'video/x-msvideo',
        webm: 'video/webm',
        mp3: 'audio/mpeg',
        wav: 'audio/wav',
        ogg: 'audio/ogg',
        m4a: 'audio/mp4',
        pdf: 'application/pdf',
        doc: 'application/msword',
        docx: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
        xls: 'application/vnd.ms-excel',
        xlsx: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
        ppt: 'application/vnd.ms-powerpoint',
        pptx: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
        txt: 'text/plain',
        csv: 'text/csv',
        json: 'application/json',
        xml: 'application/xml',
        zip: 'application/zip',
        rar: 'application/x-rar-compressed',
        '7z': 'application/x-7z-compressed',
    };
    return mimeMap[ext || ''] || 'application/octet-stream';
}

// ── Markdown → plain text (WeChat can't render markdown) ──

function markdownToPlainText(md: string): string {
    let s = md;
    s = s.replace(/^```[a-zA-Z]*\s*$/gm, '');
    s = s.replace(/^#{1,6}\s+(.+)$/gm, '$1');
    s = s.replace(/\*{1,3}([^*]+)\*{1,3}/g, '$1');
    s = s.replace(/_{1,3}([^_]+)_{1,3}/g, '$1');
    s = s.replace(/`([^`]+)`/g, '$1');
    s = s.replace(/\[([^\]]+)\]\(([^)]+)\)/g, '$1 ($2)');
    s = s.replace(/!\[([^\]]*)\]\([^)]+\)/g, '$1');
    s = s.replace(/\n{3,}/g, '\n\n');
    return s.trim();
}

// ── WeixinBot ──

export class WeixinBot {
    private running = false;
    private seenMessages = new BoundedSeenSet();
    // Text of recent messages by id, so a quote that carries only an id can be restored.
    private recentTexts = new RecentTextStore(2000, path.join(stateDir(), 'recent-texts.json'));
    private loggedIn = false;
    /** Set when getupdates answers -14 until a poll succeeds or a new login lands. */
    private tokenStale = false;
    private startedAt: number | null = null;
    private lastEventTime: number | null = null;
    private abortController: AbortController | null = null;
    private loginInProgress = false;
    private qrUrl: string | null = null;
    private qrToken: string | null = null;
    private qrExpired = false;
    private credentials: WeixinCredentials | null = null;
    private contextTokens = new Map<string, string>(); // userID → contextToken
    private onMessage: WeixinMessageHandler;
    // Message merging: buffer consecutive messages from the same user
    private pendingMessages = new Map<string, { msgs: WeixinMessage[]; timer: ReturnType<typeof setTimeout>; hasMedia: boolean; hasText: boolean }>();
    private static readonly DEBOUNCE_MS = 1500; // base debounce for rapid messages
    private static readonly MEDIA_WAIT_MS = 15_000; // longer wait when media has no text yet

    constructor(onMessage: WeixinMessageHandler) {
        this.onMessage = onMessage;
        this.credentials = loadCredentials();
        if (this.credentials) {
            this.loggedIn = true;
            this.contextTokens = loadContextTokens();
        }
    }

    // ── Login flow ──

    async startLogin(): Promise<void> {
        if (this.loginInProgress) {
            debugLog('[WeixinBot] Login already in progress');
            return;
        }

        this.qrUrl = null;
        this.qrToken = null;
        this.qrExpired = false;
        this.loginInProgress = true;

        try {
            debugLog('[WeixinBot] Fetching QR code...');
            const resp: QrCodeResponse = await apiGet(`${WEIXIN_API_BASE}/ilink/bot/get_bot_qrcode?bot_type=3`);
            if (resp.ret !== 0) throw new Error(`QR fetch ret=${resp.ret}`);
            this.qrUrl = resp.qrcode_img_content;
            this.qrToken = resp.qrcode;
            debugLog('[WeixinBot] QR fetched:', this.qrUrl);
        } catch (err) {
            this.loginInProgress = false;
            this.qrExpired = true;
            debugLog('[WeixinBot] QR fetch failed:', err);
            throw err;
        }
    }

    async pollLoginStatus(): Promise<QrStatusResponse> {
        if (!this.qrToken) throw new Error('No QR token');
        let resp: QrStatusResponse;
        try {
            resp = await apiGet(
                `${WEIXIN_API_BASE}/ilink/bot/get_qrcode_status?qrcode=${encodeURIComponent(this.qrToken)}`,
                { 'iLink-App-ClientVersion': '1' },
                QR_STATUS_TIMEOUT_MS
            );
        } catch (err) {
            if ((err as Error)?.name === 'AbortError') return { errcode: 0, errmsg: '', status: 'wait' };
            throw err;
        }

        if (resp.status === 'confirmed') {
            const creds: WeixinCredentials = {
                bot_token: resp.bot_token || '',
                base_url: resp.baseurl || WEIXIN_API_BASE,
                bot_id: resp.ilink_bot_id || '',
                user_id: resp.ilink_user_id || '',
            };
            saveCredentials(creds);
            this.credentials = creds;
            this.loggedIn = true;
            this.tokenStale = false;
            this.loginInProgress = false;
            debugLog('[WeixinBot] Login confirmed, bot:', creds.bot_id);
        } else if (resp.status === 'expired') {
            // Try to refresh QR
            try {
                const qr: QrCodeResponse = await apiGet(`${WEIXIN_API_BASE}/ilink/bot/get_bot_qrcode?bot_type=3`);
                if (qr.ret === 0) {
                    this.qrUrl = qr.qrcode_img_content;
                    this.qrToken = qr.qrcode;
                    debugLog('[WeixinBot] QR refreshed');
                }
            } catch {
                this.qrExpired = true;
                this.loginInProgress = false;
            }
        }

        return resp;
    }

    // ── Message loop ──

    async start(): Promise<void> {
        if (this.running) return;
        if (!this.credentials) {
            debugLog('[WeixinBot] No credentials, cannot start');
            return;
        }

        this.running = true;
        this.startedAt = Date.now();
        this.abortController = new AbortController();

        let cursor = loadCursor();
        let consecutiveErrors = 0;

        debugLog('[WeixinBot] Starting poll loop, base:', this.credentials.base_url);

        const loop = async () => {
            while (this.running && !this.abortController?.signal.aborted) {
                const pollStartedAt = Date.now();
                // Read the credentials every poll: a QR re-login replaces them while
                // this loop keeps running (start() is a no-op when already running).
                if (!this.credentials) break;
                const { base_url, bot_token } = this.credentials;
                try {
                    const resp: GetUpdatesResponse = await apiPost(
                        base_url,
                        '/ilink/bot/getupdates',
                        { get_updates_buf: cursor, base_info: BASE_INFO },
                        bot_token
                    );
                    consecutiveErrors = 0;

                    // -14 is a stale/expired bot token, not a long-poll timeout: the
                    // server answers it at once, so retrying immediately spun this
                    // loop at ~2 requests/s for as long as the app ran. The official
                    // plugin (session-guard.ts) pauses the account for an hour.
                    if (resp.errcode === STALE_TOKEN_ERRCODE || resp.ret === STALE_TOKEN_ERRCODE) {
                        if (!this.tokenStale) {
                            debugLog('[WeixinBot] Bot token is stale (errcode -14), pausing polls for 1h; scan the QR again to resume sooner');
                        }
                        this.tokenStale = true;
                        const pauseUntil = Date.now() + STALE_TOKEN_PAUSE_MS;
                        while (this.running && !this.abortController?.signal.aborted && Date.now() < pauseUntil && this.credentials?.bot_token === bot_token) {
                            await this.sleep(STALE_TOKEN_RECHECK_MS);
                        }
                        continue;
                    }

                    // Log responses that have messages (skip empty polls)
                    if (resp.msgs?.length > 0) {
                        debugLog('[WeixinBot] getUpdates:', resp.msgs.length, 'msgs, raw:', JSON.stringify(resp.msgs).substring(0, 1000));
                    }

                    // errcode undefined or 0 = success; non-zero = error
                    const errcode = resp.errcode ?? 0;
                    if (errcode !== 0) {
                        debugLog('[WeixinBot] getUpdates errcode:', errcode, resp.errmsg);
                        await this.sleep(5000);
                        continue;
                    }

                    if (resp.get_updates_buf) {
                        cursor = resp.get_updates_buf;
                        saveCursor(cursor);
                    }

                    this.tokenStale = false;
                    const msgs = resp.msgs ?? [];
                    // A healthy empty poll is held open by the server (~35s). One
                    // that comes back at once means the server is refusing to long-poll
                    // for a reason we don't recognise; never let that become a hot loop.
                    if (msgs.length === 0 && Date.now() - pollStartedAt < MIN_EMPTY_POLL_MS) {
                        await this.sleep(MIN_EMPTY_POLL_MS);
                    }

                    for (const msg of msgs) {
                        if (msg.message_type !== MSG_TYPE_USER) continue;
                        // getupdates is at-least-once: cursor races redeliver the same
                        // message on the next poll, which used to persist it twice
                        // (two user rows, consecutive depths, identical message_id).
                        if (this.seenMessages.checkAndMark(`${msg.from_user_id}:${msg.message_id}`)) {
                            debugLog('[WeixinBot] Duplicate delivery ignored:', msg.message_id);
                            continue;
                        }
                        this.lastEventTime = Date.now();
                        this.rememberInbound(msg);
                        this.enqueueMessage(msg);
                    }
                } catch (err: any) {
                    consecutiveErrors++;
                    if (consecutiveErrors >= 3) {
                        debugLog('[WeixinBot] 3 consecutive errors, pausing 30s:', err?.message);
                        await this.sleep(30_000);
                        consecutiveErrors = 0;
                    } else {
                        debugLog('[WeixinBot] getUpdates error:', err?.message);
                        await this.sleep(2000);
                    }
                }
            }
            debugLog('[WeixinBot] Poll loop ended');
            this.running = false;
        };

        loop();
    }

    /**
     * Smart message merging:
     * - Rapid consecutive messages (within 1.5s) are always merged.
     * - Media-only messages (image/video/file with no text) wait up to 15s for follow-up text.
     * - Once text arrives alongside media, flush immediately (no need to wait more).
     */
    private enqueueMessage(msg: WeixinMessage): void {
        const userId = msg.from_user_id;
        const msgHasText = msg.item_list.some(
            i => (i.type === ITEM_TYPE_TEXT && i.text_item?.text?.trim()) || (i.type === ITEM_TYPE_VOICE && i.voice_item?.text?.trim())
        );
        const msgHasMedia = msg.item_list.some(
            i => i.type === ITEM_TYPE_IMAGE || i.type === ITEM_TYPE_VIDEO || i.type === ITEM_TYPE_FILE || (i.type === ITEM_TYPE_VOICE && !i.voice_item?.text)
        );

        const pending = this.pendingMessages.get(userId);

        if (pending) {
            clearTimeout(pending.timer);
            pending.msgs.push(msg);
            if (msgHasText) pending.hasText = true;
            if (msgHasMedia) pending.hasMedia = true;

            if (pending.hasMedia && pending.hasText) {
                // Got both media and text — flush now, the user is done composing
                this.flushMessages(userId);
            } else {
                // Still waiting — use appropriate timeout
                const waitMs = pending.hasMedia && !pending.hasText ? WeixinBot.MEDIA_WAIT_MS : WeixinBot.DEBOUNCE_MS;
                pending.timer = setTimeout(() => this.flushMessages(userId), waitMs);
            }
        } else {
            // First message from this user
            const waitMs = msgHasMedia && !msgHasText ? WeixinBot.MEDIA_WAIT_MS : WeixinBot.DEBOUNCE_MS;
            const timer = setTimeout(() => this.flushMessages(userId), waitMs);
            this.pendingMessages.set(userId, { msgs: [msg], timer, hasMedia: msgHasMedia, hasText: msgHasText });
        }
    }

    /** Flush all buffered messages from a user and process them as one combined message. */
    private flushMessages(userId: string): void {
        const pending = this.pendingMessages.get(userId);
        if (!pending) return;
        this.pendingMessages.delete(userId);

        this.processMessages(userId, pending.msgs).catch(err => {
            debugLog('[WeixinBot] processMessages error:', err);
        });
    }

    /** Process one or more messages from the same user as a single combined request. */
    private async processMessages(userId: string, msgs: WeixinMessage[]): Promise<void> {
        // Merge all items from all messages, cache latest context token
        let latestContextToken = '';
        const allItems: WeixinMessageItem[] = [];
        for (const msg of msgs) {
            if (msg.context_token) {
                latestContextToken = msg.context_token;
            }
            allItems.push(...msg.item_list);
        }
        if (latestContextToken && this.contextTokens.get(userId) !== latestContextToken) {
            this.contextTokens.set(userId, latestContextToken);
            saveContextTokens(this.contextTokens);
        }

        // Extract text (including voice transcription and quoted message context)
        let text = '';
        for (const item of allItems) {
            if (item.type === ITEM_TYPE_TEXT && item.text_item?.text) {
                let itemText = item.text_item.text;
                // Handle quoted/replied message (ref_msg)
                const ref = item.ref_msg;
                // Quoted media is attached below; quoted text (inline, or looked up by
                // id when the quote carries only svrid) is prepended as context. A
                // quote that can't be restored is still reported, never dropped.
                if (ref && !(ref.message_item && this.isMediaItem(ref.message_item))) {
                    const ctx = quoteContext(ref, this.recentTexts);
                    if (ctx?.includes('无法还原')) debugLog('[WeixinBot] unrestorable ref_msg:', JSON.stringify(ref).substring(0, 500));
                    if (ctx) itemText = `${ctx}\n${itemText}`;
                }
                text += itemText;
            } else if (item.type === ITEM_TYPE_VOICE && item.voice_item?.text) {
                text += item.voice_item.text;
            }
        }

        // Find all downloadable media items (including quoted media from ref_msg)
        const hasDownloadable = (m?: CDNMedia) => m?.encrypt_query_param || m?.full_url;
        const mediaItems: WeixinMessageItem[] = [];
        for (const item of allItems) {
            // Direct media
            if (
                (item.type === ITEM_TYPE_IMAGE && hasDownloadable(item.image_item?.media)) ||
                (item.type === ITEM_TYPE_VIDEO && hasDownloadable(item.video_item?.media)) ||
                (item.type === ITEM_TYPE_FILE && hasDownloadable(item.file_item?.media)) ||
                (item.type === ITEM_TYPE_VOICE && hasDownloadable(item.voice_item?.media) && !item.voice_item?.text)
            ) {
                mediaItems.push(item);
            }
            // Quoted media: if user quotes an image/video/file and says something about it
            if (item.type === ITEM_TYPE_TEXT && item.ref_msg?.message_item && this.isMediaItem(item.ref_msg.message_item)) {
                mediaItems.push(item.ref_msg.message_item);
            }
        }

        if (!text.trim() && mediaItems.length === 0) return;

        // Download all media from CDN
        const mediaAttachments: MediaAttachment[] = [];
        for (const item of mediaItems) {
            const attachment = await this.downloadMediaItem(item);
            if (attachment) mediaAttachments.push(attachment);
        }

        debugLog(
            '[WeixinBot] Message from',
            userId,
            ':',
            text.substring(0, 100),
            `media: ${mediaAttachments.length}`,
            `(merged ${msgs.length} msgs)`,
            mediaAttachments.map(m => `${m.type}/${m.mimeType}`).join(',')
        );

        // Start continuous typing indicator
        const stopTyping = this.startTypingLoop(userId);

        // Route to handler (bridge), get response
        try {
            const reply = await this.onMessage(userId, text, latestContextToken, mediaAttachments.length > 0 ? mediaAttachments : undefined);

            stopTyping();
            await this.sendReply(userId, reply);
        } catch (err: any) {
            stopTyping();
            const errMsg = err instanceof Error ? err.stack || err.message : String(err);
            debugLog('[WeixinBot] Handler error:', errMsg);
            await this.sendTextMessage(userId, `⚠️ Error:\n${errMsg}`);
        }
    }

    /** Remember an inbound message's text under every id it carries. */
    private rememberInbound(msg: WeixinMessage): void {
        const text = msg.item_list
            .map(i => (i.type === ITEM_TYPE_TEXT ? (i.text_item?.text ?? '') : i.type === ITEM_TYPE_VOICE ? (i.voice_item?.text ?? '') : ''))
            .join('');
        const ids = [...idsOf(msg as unknown as Record<string, unknown>), ...msg.item_list.flatMap(i => idsOf(i as unknown as Record<string, unknown>))];
        this.recentTexts.remember(ids, text);
    }

    // ── Media helpers ──

    private isMediaItem(item: WeixinMessageItem): boolean {
        return item.type === ITEM_TYPE_IMAGE || item.type === ITEM_TYPE_VIDEO || item.type === ITEM_TYPE_FILE || item.type === ITEM_TYPE_VOICE;
    }

    /** Download and decrypt a media item from CDN */
    private async downloadMediaItem(item: WeixinMessageItem): Promise<MediaAttachment | null> {
        try {
            if (item.type === ITEM_TYPE_IMAGE) {
                const img = item.image_item!;
                const buf = await downloadCdnMedia(img.media, img.aeskey);
                if (buf) return { type: 'image', buffer: buf, mimeType: 'image/jpeg' };
            } else if (item.type === ITEM_TYPE_VIDEO) {
                const vid = item.video_item!;
                const buf = await downloadCdnMedia(vid.media, undefined);
                if (buf) return { type: 'video', buffer: buf, mimeType: 'video/mp4' };
            } else if (item.type === ITEM_TYPE_FILE) {
                const file = item.file_item!;
                const buf = await downloadCdnMedia(file.media, undefined);
                if (buf) return { type: 'file', buffer: buf, mimeType: getMimeFromFilename(file.file_name), fileName: file.file_name };
            } else if (item.type === ITEM_TYPE_VOICE) {
                const voice = item.voice_item!;
                const buf = await downloadCdnMedia(voice.media, undefined);
                if (buf) return { type: 'audio', buffer: buf, mimeType: 'audio/silk' };
            }
        } catch (err) {
            debugLog('[WeixinBot] Media download failed:', err instanceof Error ? err.message : err);
        }
        return null;
    }

    // ── Sending ──

    /**
     * Deliver a reply: text, then voice, then media. Public so the bridge can
     * deliver a reply that finished after the handler stopped waiting for it.
     */
    async sendReply(userId: string, reply: WeixinReply): Promise<void> {
        if (reply.text) {
            await this.sendTextMessage(userId, reply.text);
        }

        // Send voice as audio file
        if (reply.voiceBuffer) {
            try {
                await this.sendVoiceMessage(userId, reply.voiceBuffer);
            } catch (err) {
                debugLog('[WeixinBot] sendVoiceMessage failed:', err instanceof Error ? err.message : err);
            }
        }

        // Send media files (images/videos/files via CDN upload)
        if (reply.mediaFiles) {
            for (const filePath of reply.mediaFiles) {
                try {
                    await this.sendMediaMessage(userId, filePath);
                } catch (err) {
                    debugLog('[WeixinBot] sendMediaMessage failed:', filePath, err instanceof Error ? err.message : err);
                }
            }
        }
    }

    /** Logged in: sends reach WeChat (without credentials they are dropped silently). */
    isLoggedIn(): boolean {
        return !!this.credentials;
    }

    async sendTextMessage(toUserID: string, text: string): Promise<void> {
        if (!this.credentials) return;
        const contextToken = this.contextTokens.get(toUserID) || '';
        const plain = markdownToPlainText(text);

        debugLog('[WeixinBot] Sending text to', toUserID, ':', plain.substring(0, 100));

        await this.sendMessageItem(toUserID, contextToken, {
            type: ITEM_TYPE_TEXT,
            text_item: { text: plain },
        });
    }

    /**
     * Send a media file (image/video/file) to a WeChat user.
     * Flow: AES-128-ECB encrypt → getUploadUrl → POST to CDN → sendMessage with CDN reference.
     */
    async sendMediaMessage(toUserID: string, filePath: string, text?: string): Promise<void> {
        if (!this.credentials) return;
        const contextToken = this.contextTokens.get(toUserID) || '';
        const mime = getMimeFromFilename(filePath);
        const fileName = path.basename(filePath);

        // Determine upload media type (1=IMAGE, 2=VIDEO, 3=FILE)
        let mediaType: number;
        if (mime.startsWith('image/')) mediaType = 1;
        else if (mime.startsWith('video/')) mediaType = 2;
        else mediaType = 3;

        debugLog('[WeixinBot] Uploading media:', fileName, 'type:', mediaType, 'mime:', mime);

        try {
            const uploaded = await this.uploadToCdn(filePath, toUserID, mediaType);

            // Send text caption first (if any)
            if (text) {
                const plain = markdownToPlainText(text);
                if (plain.trim()) {
                    await this.sendMessageItem(toUserID, contextToken, {
                        type: ITEM_TYPE_TEXT,
                        text_item: { text: plain },
                    });
                }
            }

            // Build media item based on type
            // SDK uses Buffer.from(hexStr).toString('base64') — base64 of the hex STRING bytes,
            // NOT base64 of the parsed hex bytes. WeChat expects this format for decryption.
            const aesKeyBase64 = Buffer.from(uploaded.aeskey).toString('base64');
            const cdnMedia = {
                encrypt_query_param: uploaded.downloadParam,
                aes_key: aesKeyBase64,
                encrypt_type: 1,
            };

            let mediaItem: any;
            if (mediaType === 1) {
                // IMAGE
                mediaItem = { type: ITEM_TYPE_IMAGE, image_item: { media: cdnMedia, mid_size: uploaded.ciphertextSize } };
            } else if (mediaType === 2) {
                // VIDEO
                mediaItem = { type: ITEM_TYPE_VIDEO, video_item: { media: cdnMedia, video_size: uploaded.ciphertextSize } };
            } else {
                // FILE
                mediaItem = { type: ITEM_TYPE_FILE, file_item: { media: cdnMedia, file_name: fileName, len: String(uploaded.plaintextSize) } };
            }

            await this.sendMessageItem(toUserID, contextToken, mediaItem);
            debugLog('[WeixinBot] Media sent:', fileName);
        } catch (err) {
            debugLog('[WeixinBot] sendMediaMessage failed:', err instanceof Error ? err.message : err);
            throw err;
        }
    }

    /**
     * Send a voice message to a WeChat user.
     * iLink Bot API does not support outbound VOICE type (silently dropped),
     * so we convert to MP3 and send as a playable file attachment.
     */
    async sendVoiceMessage(toUserID: string, audioBuffer: Buffer): Promise<void> {
        if (!this.credentials) return;

        // Try converting to MP3 for better compatibility
        const ts = Date.now();
        const tmpInput = path.join(os.tmpdir(), `alma-voice-in-${ts}`);
        const tmpMp3 = path.join(os.tmpdir(), `alma-voice-${ts}.mp3`);

        await fs.promises.writeFile(tmpInput, audioBuffer);
        try {
            await execFileAsync('ffmpeg', ['-i', tmpInput, '-c:a', 'libmp3lame', '-b:a', '128k', '-y', tmpMp3], {
                timeout: 30_000,
                windowsHide: true,
            });
            await this.sendMediaMessage(toUserID, tmpMp3);
            debugLog('[WeixinBot] Voice MP3 sent to', toUserID);
        } catch {
            // ffmpeg unavailable — send original audio as-is
            const tmpOgg = path.join(os.tmpdir(), `alma-voice-${ts}.ogg`);
            await fs.promises.writeFile(tmpOgg, audioBuffer);
            try {
                await this.sendMediaMessage(toUserID, tmpOgg);
                debugLog('[WeixinBot] Voice file sent to', toUserID);
            } finally {
                await fs.promises.rm(tmpOgg, { force: true });
            }
        } finally {
            await Promise.all([fs.promises.rm(tmpInput, { force: true }), fs.promises.rm(tmpMp3, { force: true })]);
        }
    }

    /** Drops a user's expired token, unless a newer message replaced it. */
    private forgetContextToken(userID: string, token: string): void {
        if (this.contextTokens.get(userID) !== token) return;
        this.contextTokens.delete(userID);
        saveContextTokens(this.contextTokens);
    }

    /** Low-level: send a single message item */
    private async sendMessageItem(toUserID: string, contextToken: string, item: any): Promise<void> {
        if (!this.credentials) return;
        const clientId = crypto.randomUUID();
        const resp = await apiPost(
            this.credentials.base_url,
            '/ilink/bot/sendmessage',
            {
                msg: {
                    to_user_id: toUserID,
                    from_user_id: '',
                    client_id: clientId,
                    message_type: 2,
                    message_state: 2,
                    context_token: contextToken,
                    item_list: [item],
                },
                base_info: BASE_INFO,
            },
            this.credentials.bot_token
        );
        const sendError = weixinSendError(resp);
        if (sendError) {
            debugLog('[WeixinBot]', sendError, 'to', toUserID, contextToken ? '' : '(no context token)');
            if (weixinStaleContext(resp)) {
                if (contextToken) {
                    // The user's last message's token has expired (a routine's
                    // push long after it): WeChat takes a send without one, so
                    // drop it and send once more (Discord: 南京最清纯).
                    this.forgetContextToken(toUserID, contextToken);
                    debugLog('[WeixinBot] Context token for', toUserID, 'expired; sending again without it');
                    return this.sendMessageItem(toUserID, '', item);
                }
                throw new Error(`${sendError} — ${WEIXIN_EXPIRED_HINT}`);
            }
            throw new Error(sendError);
        }
        // Users mostly quote Alma's own replies: remember what we sent under the
        // client id and whatever ids the server hands back.
        const sentText = item?.type === ITEM_TYPE_TEXT ? (item.text_item?.text ?? '') : '';
        if (sentText) {
            const r = resp && typeof resp === 'object' ? (resp as Record<string, unknown>) : {};
            const msg = r.msg && typeof r.msg === 'object' ? (r.msg as Record<string, unknown>) : {};
            this.recentTexts.remember([clientId, ...idsOf(r), ...idsOf(msg)], sentText);
        }
    }

    /**
     * Upload a file to WeChat CDN.
     * Flow: read file → MD5 → gen AES key → getUploadUrl → encrypt + POST to CDN → return download param.
     */
    private async uploadToCdn(
        filePath: string,
        toUserID: string,
        mediaType: number
    ): Promise<{
        downloadParam: string;
        aeskey: string;
        plaintextSize: number;
        ciphertextSize: number;
    }> {
        if (!this.credentials) throw new Error('No credentials');

        const plaintext = await fs.promises.readFile(filePath);
        const rawsize = plaintext.length;
        const rawfilemd5 = crypto.createHash('md5').update(plaintext).digest('hex');
        const ciphertextSize = Math.ceil((rawsize + 1) / 16) * 16; // AES-128-ECB PKCS7 padded size
        const filekey = crypto.randomBytes(16).toString('hex');
        const aeskey = crypto.randomBytes(16);

        debugLog('[WeixinBot] CDN upload: rawsize=', rawsize, 'cipherSize=', ciphertextSize);

        // Step 1: Get upload URL
        const uploadResp = await apiPost(
            this.credentials.base_url,
            '/ilink/bot/getuploadurl',
            {
                filekey,
                media_type: mediaType,
                to_user_id: toUserID,
                rawsize,
                rawfilemd5,
                filesize: ciphertextSize,
                no_need_thumb: true,
                aeskey: aeskey.toString('hex'),
                base_info: BASE_INFO,
            },
            this.credentials.bot_token
        );

        const uploadFullUrl = uploadResp.upload_full_url?.trim();
        const uploadParam = uploadResp.upload_param;
        if (!uploadFullUrl && !uploadParam) {
            throw new Error('getUploadUrl returned no upload URL');
        }

        // Step 2: Encrypt and upload to CDN
        const ciphertext = encryptAesEcb(plaintext, aeskey);
        const cdnUrl =
            uploadFullUrl || `${CDN_BASE_URL}/upload?encrypted_query_param=${encodeURIComponent(uploadParam)}&filekey=${encodeURIComponent(filekey)}`;

        debugLog('[WeixinBot] CDN uploading to:', cdnUrl.substring(0, 120));

        let downloadParam: string | undefined;
        for (let attempt = 1; attempt <= 3; attempt++) {
            const res = await fetch(cdnUrl, {
                method: 'POST',
                headers: { 'Content-Type': 'application/octet-stream' },
                body: new Uint8Array(ciphertext),
            });
            if (res.status >= 400 && res.status < 500) {
                const err = res.headers.get('x-error-message') || (await res.text());
                throw new Error(`CDN upload client error ${res.status}: ${err}`);
            }
            if (res.status === 200) {
                downloadParam = res.headers.get('x-encrypted-param') || undefined;
                if (downloadParam) break;
                throw new Error('CDN response missing x-encrypted-param header');
            }
            debugLog('[WeixinBot] CDN upload attempt', attempt, 'failed:', res.status);
        }

        if (!downloadParam) throw new Error('CDN upload failed after 3 attempts');

        return {
            downloadParam,
            aeskey: aeskey.toString('hex'),
            plaintextSize: rawsize,
            ciphertextSize,
        };
    }

    private async sendTyping(userID: string): Promise<void> {
        if (!this.credentials) return;
        const contextToken = this.contextTokens.get(userID) || '';
        if (!contextToken) return;

        try {
            const cfg = await apiPost(
                this.credentials.base_url,
                '/ilink/bot/getconfig',
                {
                    ilink_user_id: userID,
                    context_token: contextToken,
                    base_info: BASE_INFO,
                },
                this.credentials.bot_token
            );

            if (cfg.typing_ticket) {
                await apiPost(
                    this.credentials.base_url,
                    '/ilink/bot/sendtyping',
                    {
                        ilink_user_id: userID,
                        typing_ticket: cfg.typing_ticket,
                        status: 1,
                        base_info: BASE_INFO,
                    },
                    this.credentials.bot_token
                );
            }
        } catch {
            /* ignore typing errors */
        }
    }

    /** Start a repeating typing indicator. Returns a stop function. */
    startTypingLoop(userID: string, intervalMs = 10_000): () => void {
        let stopped = false;
        const startTime = Date.now();
        const MAX_MS = 10 * 60 * 1000; // 10 min safety cap
        const send = () => {
            if (stopped || Date.now() - startTime > MAX_MS) {
                stopped = true;
                clearInterval(timer);
                return;
            }
            this.sendTyping(userID).catch(() => {});
        };
        send();
        const timer = setInterval(send, intervalMs);
        return () => {
            stopped = true;
            clearInterval(timer);
        };
    }

    // ── Lifecycle ──

    async stop(): Promise<void> {
        debugLog('[WeixinBot] Stopping...');
        this.running = false;
        this.recentTexts.flush();
        this.abortController?.abort();
        this.abortController = null;
        this.startedAt = null;
    }

    async doLogout(): Promise<void> {
        await this.stop();
        clearCredentials();
        this.credentials = null;
        this.loggedIn = false;
        this.qrUrl = null;
        this.qrToken = null;
        this.contextTokens.clear();
    }

    /**
     * go-bridge(b95): the Go server ran the QR login and saved credentials.json;
     * take them up as pollLoginStatus's confirm would, then run the loop.
     */
    async adoptGoLogin(): Promise<void> {
        const creds = loadCredentials();
        if (!creds) return;
        this.credentials = creds;
        this.loggedIn = true;
        this.tokenStale = false;
        this.loginInProgress = false;
        await this.start();
    }

    /** go-bridge(b95): doLogout's in-memory half; the Go server removes the files. */
    async forgetLoginForGo(): Promise<void> {
        await this.stop();
        this.credentials = null;
        this.loggedIn = false;
        this.qrUrl = null;
        this.qrToken = null;
        this.contextTokens.clear();
    }

    // ── State queries ──

    isRunning(): boolean {
        return this.running;
    }

    isUserLoggedIn(): boolean {
        if (this.loggedIn) return true;
        const creds = loadCredentials();
        if (creds) {
            this.credentials = creds;
            this.loggedIn = true;
            return true;
        }
        return false;
    }

    getCapturedQrUrl(): string | null {
        return this.qrUrl;
    }
    isQrExpired(): boolean {
        return this.qrExpired;
    }
    /** The saved bot token was rejected as stale (-14); a new QR login is needed. */
    isTokenStale(): boolean {
        return this.tokenStale;
    }

    isLoginInProgress(): boolean {
        return this.loginInProgress;
    }

    /** Give up on the current QR, so the next connect starts a fresh login. */
    cancelLogin(): void {
        this.loginInProgress = false;
        this.qrExpired = true;
    }

    getStatus() {
        const date = new Date().toISOString().slice(0, 10);
        return {
            running: this.running,
            // A stale token still has credentials on disk but cannot receive
            // anything; report it as logged out so Settings offers the QR again.
            loggedIn: this.isUserLoggedIn() && !this.tokenStale,
            startedAt: this.startedAt,
            lastEventTime: this.lastEventTime,
            logFile: path.join(os.tmpdir(), 'astra-app-logs', `weixin-bot-${date}.log`),
        };
    }

    private sleep(ms: number): Promise<void> {
        return new Promise(resolve => {
            const timer = setTimeout(resolve, ms);
            this.abortController?.signal.addEventListener(
                'abort',
                () => {
                    clearTimeout(timer);
                    resolve();
                },
                { once: true }
            );
        });
    }
}
