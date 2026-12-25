/* eslint-disable @typescript-eslint/no-explicit-any */
/**
 * Lark CLI Manager
 *
 * Manages the official Feishu/Lark CLI (`lark-cli`, github.com/larksuite/cli):
 * - Binary resolution: bundled with the packaged app (extraResources/lark-cli),
 *   then Alma-managed download dir, then PATH — with auto-download fallback
 *   (GitHub releases, npmmirror mirror for CN networks).
 * - QR-scan connection via the CLI's device-flow app registration
 *   (`lark-cli config init --new`): the user scans ONE QR code with the
 *   Feishu/Lark mobile app and an app is auto-provisioned — no app_id/app_secret
 *   ever touches the UI.
 * - Feishu (CN) and Lark (international) are independent connections backed by
 *   separate lark-cli profiles (`--profile`), so both can be connected at once.
 * - Thin `run()` wrapper used by FeishuBot for all OpenAPI traffic, so token
 *   management, refresh and brand/domain routing all live in the CLI.
 */

import * as fs from 'fs';
import * as path from 'path';
import * as os from 'os';
import { spawn, ChildProcess } from 'child_process';

export type FeishuBrand = 'feishu' | 'lark';

export type ConnectPhase = 'idle' | 'installing' | 'pending_scan' | 'finalizing' | 'connected' | 'error';

export interface ConnectState {
    phase: ConnectPhase;
    brand: FeishuBrand;
    /** Device-flow verification URL the user opens by scanning the QR */
    verificationUrl: string | null;
    /** data:image/png;base64 QR for verificationUrl */
    qrDataUrl: string | null;
    /**
     * What the current pending_scan QR is for:
     * - 'app'  → registering the Feishu/Lark app (chat/bot capability)
     * - 'user' → granting the user session (drive/docs/sheets/wiki scopes)
     * Lets the UI explain why a second scan may be required.
     */
    scanPurpose: 'app' | 'user';
    error: string | null;
    /** Whether a lark-cli profile for this brand exists (i.e. connected) */
    configured: boolean;
    /** Raw `config show` payload when configured (shape defined by the CLI) */
    appInfo: any | null;
    cliVersion: string | null;
    cliPath: string | null;
}

interface RunResult {
    code: number;
    stdout: string;
    stderr: string;
}

const FALLBACK_CLI_VERSION = '1.0.51';
const INSTALL_DIR = path.join(os.homedir(), '.config', 'astra-app', 'lark-cli');
const QR_URL_RE = /https?:\/\/[^\s'"]+\/page\/cli\?[^\s'"]+/;

function debugLog(msg: string, ...args: unknown[]) {
    const line = `${new Date().toISOString()} ${msg} ${args.map(a => (typeof a === 'object' ? JSON.stringify(a) : String(a))).join(' ')}\n`;
    try {
        const logDir = path.join(os.tmpdir(), 'astra-app-logs');
        if (!fs.existsSync(logDir)) fs.mkdirSync(logDir, { recursive: true });
        const date = new Date().toISOString().slice(0, 10);
        fs.appendFileSync(path.join(logDir, `lark-cli-${date}.log`), line);
    } catch {
        /* ignore */
    }
    console.log(msg, ...args);
}

function stripAnsi(s: string): string {
    // eslint-disable-next-line no-control-regex
    return s.replace(/\[[0-9;]*[A-Za-z]/g, '');
}

// ── Shared binary resolution & install (brand-independent) ──

let resolvedCliPath: string | null = null;
let cachedCliVersion: string | null = null;
let installPromise: Promise<string> | null = null;

function managedBinaryPath(): string {
    const ext = process.platform === 'win32' ? '.exe' : '';
    return path.join(INSTALL_DIR, 'bin', `lark-cli${ext}`);
}

/** Find lark-cli: bundled with the app first, then Alma-managed install, then PATH. */
export function findLarkCli(): string | null {
    if (resolvedCliPath && fs.existsSync(resolvedCliPath)) return resolvedCliPath;

    const ext = process.platform === 'win32' ? '.exe' : '';
    const candidates: string[] = [];
    // 1. Bundled in packaged app (process.resourcesPath/lark-cli/lark-cli)
    if (process.resourcesPath) {
        candidates.push(path.join(process.resourcesPath, 'lark-cli', `lark-cli${ext}`));
    }
    // 2. Dev: vendor dir checked into the build tree
    candidates.push(path.join(process.cwd(), 'vendor', 'lark-cli', `${process.platform}-${process.arch}`, `lark-cli${ext}`));
    // 3. Alma-managed runtime download
    candidates.push(managedBinaryPath());
    // 4. PATH and common npm prefixes not always on Electron's PATH
    const pathDirs = (process.env.PATH || '').split(path.delimiter);
    for (const dir of pathDirs) {
        if (dir) candidates.push(path.join(dir, `lark-cli${ext}`));
    }
    candidates.push(path.join(os.homedir(), '.hermes', 'node', 'bin', 'lark-cli'), '/usr/local/bin/lark-cli', '/opt/homebrew/bin/lark-cli');

    for (const c of candidates) {
        try {
            if (fs.existsSync(c) && fs.statSync(c).isFile()) {
                resolvedCliPath = c;
                return c;
            }
        } catch {
            /* ignore */
        }
    }
    return null;
}

async function resolveLatestVersion(): Promise<string> {
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 8000);
    try {
        const resp = await fetch('https://registry.npmjs.org/@larksuite/cli/latest', { signal: controller.signal });
        if (resp.ok) {
            const data = await resp.json();
            if (typeof data?.version === 'string') return data.version.replace(/-.*$/, '');
        }
    } catch {
        /* fall through */
    } finally {
        clearTimeout(timeout);
    }
    return FALLBACK_CLI_VERSION;
}

/** Download + extract the lark-cli release binary into the Alma-managed dir (fallback when not bundled). */
export async function ensureLarkCliInstalled(): Promise<string> {
    const existing = findLarkCli();
    if (existing) return existing;
    if (installPromise) return installPromise;

    installPromise = installBinary().finally(() => {
        installPromise = null;
    });
    return installPromise;
}

async function installBinary(): Promise<string> {
    const platformMap: Record<string, string> = { darwin: 'darwin', linux: 'linux', win32: 'windows' };
    const archMap: Record<string, string> = { x64: 'amd64', arm64: 'arm64' };
    const platform = platformMap[process.platform];
    const arch = archMap[process.arch];
    if (!platform || !arch) throw new Error(`Unsupported platform for lark-cli: ${process.platform}/${process.arch}`);

    const version = await resolveLatestVersion();
    const ext = process.platform === 'win32' ? '.zip' : '.tar.gz';
    const archiveName = `lark-cli-${version}-${platform}-${arch}${ext}`;
    const urls = [
        `https://github.com/larksuite/cli/releases/download/v${version}/${archiveName}`,
        `https://registry.npmmirror.com/-/binary/lark-cli/v${version}/${archiveName}`,
    ];

    const binDir = path.join(INSTALL_DIR, 'bin');
    fs.mkdirSync(binDir, { recursive: true });
    const archivePath = path.join(INSTALL_DIR, archiveName);

    let lastErr: Error | null = null;
    for (const url of urls) {
        try {
            debugLog('[LarkCli] Downloading', url);
            const controller = new AbortController();
            const timeout = setTimeout(() => controller.abort(), 120_000);
            const resp = await fetch(url, { signal: controller.signal, redirect: 'follow' });
            clearTimeout(timeout);
            if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
            const buf = Buffer.from(await resp.arrayBuffer());
            await fs.promises.writeFile(archivePath, buf);
            lastErr = null;
            break;
        } catch (err) {
            lastErr = err instanceof Error ? err : new Error(String(err));
            debugLog('[LarkCli] Download failed:', lastErr.message);
        }
    }
    if (lastErr) throw new Error(`Failed to download lark-cli: ${lastErr.message}`);

    // Extract (tar handles both .tar.gz and .zip on win10+ bsdtar)
    await new Promise<void>((resolve, reject) => {
        const tar = spawn('tar', ['-xf', archivePath, '-C', binDir], { stdio: 'ignore' });
        tar.on('error', reject);
        tar.on('exit', code => (code === 0 ? resolve() : reject(new Error(`tar exited with ${code}`))));
    });
    try {
        fs.unlinkSync(archivePath);
    } catch {
        /* ignore */
    }

    const binName = process.platform === 'win32' ? 'lark-cli.exe' : 'lark-cli';
    let binPath = path.join(binDir, binName);
    if (!fs.existsSync(binPath)) {
        const found = findFileRecursive(binDir, binName, 2);
        if (!found) throw new Error('lark-cli binary not found in extracted archive');
        binPath = found;
    }
    if (process.platform !== 'win32') fs.chmodSync(binPath, 0o755);

    resolvedCliPath = binPath;
    cachedCliVersion = version;
    debugLog('[LarkCli] Installed lark-cli', version, 'at', binPath);
    return binPath;
}

function findFileRecursive(dir: string, name: string, depth: number): string | null {
    if (depth < 0) return null;
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
        const p = path.join(dir, entry.name);
        if (entry.isFile() && entry.name === name) return p;
        if (entry.isDirectory()) {
            const found = findFileRecursive(p, name, depth - 1);
            if (found) return found;
        }
    }
    return null;
}

function childEnv(): NodeJS.ProcessEnv {
    const env = { ...process.env };
    // lark-cli refuses `config init` inside agent workspaces flagged by these vars
    delete env.OPENCLAW_HOME;
    delete env.HERMES_HOME;
    return env;
}

function delay(ms: number): Promise<void> {
    return new Promise(resolve => setTimeout(resolve, ms));
}

/** Scopes requested for the user session — covers Drive/docs/sheets/wiki. */
const USER_LOGIN_DOMAINS = 'drive,docs,sheets,wiki';

/** Run a lark-cli command (no profile injection) and capture output. */
export async function runLarkCli(args: string[], opts: { timeoutMs?: number; cwd?: string; stdin?: string } = {}): Promise<RunResult> {
    const cli = findLarkCli();
    if (!cli) throw new Error('lark-cli not installed');
    const timeoutMs = opts.timeoutMs ?? 60_000;

    return new Promise<RunResult>(resolve => {
        const child = spawn(cli, args, {
            cwd: opts.cwd,
            env: childEnv(),
            stdio: ['pipe', 'pipe', 'pipe'],
        });
        let stdout = '';
        let stderr = '';
        let settled = false;
        const timer = setTimeout(() => {
            if (settled) return;
            settled = true;
            try {
                child.kill('SIGKILL');
            } catch {
                /* ignore */
            }
            resolve({ code: -1, stdout, stderr: stderr + '\n[timeout]' });
        }, timeoutMs);

        child.stdout?.on('data', d => (stdout += d.toString()));
        child.stderr?.on('data', d => (stderr += d.toString()));
        if (opts.stdin !== undefined) {
            child.stdin?.write(opts.stdin);
        }
        child.stdin?.end();
        child.on('error', err => {
            if (settled) return;
            settled = true;
            clearTimeout(timer);
            resolve({ code: -1, stdout, stderr: `${stderr}\n${err.message}` });
        });
        child.on('exit', code => {
            if (settled) return;
            settled = true;
            clearTimeout(timer);
            resolve({ code: code ?? -1, stdout, stderr });
        });
    });
}

/** Parse the first JSON value found in CLI output (defensive against banners/log lines). */
export function parseLarkCliJson(output: string): any | null {
    const text = stripAnsi(output).trim();
    try {
        return JSON.parse(text);
    } catch {
        /* try first brace/bracket */
    }
    const starts = [text.indexOf('{'), text.indexOf('[')].filter(i => i >= 0);
    if (starts.length > 0) {
        try {
            return JSON.parse(text.slice(Math.min(...starts)));
        } catch {
            /* give up */
        }
    }
    return null;
}

export async function getLarkCliVersion(): Promise<string | null> {
    if (cachedCliVersion) return cachedCliVersion;
    if (!findLarkCli()) return null;
    const res = await runLarkCli(['--version'], { timeoutMs: 10_000 });
    const m = stripAnsi(res.stdout).match(/(\d+\.\d+\.\d+)/);
    cachedCliVersion = m ? m[1] : null;
    return cachedCliVersion;
}

// ── Brand-scoped connection manager (one per Feishu/Lark tenant) ──

export class LarkCliManager {
    readonly brand: FeishuBrand;
    private phase: ConnectPhase = 'idle';
    private verificationUrl: string | null = null;
    private qrDataUrl: string | null = null;
    private scanPurpose: 'app' | 'user' = 'app';
    private lastError: string | null = null;
    private appInfo: any | null = null;
    private profileName: string | null = null;
    private initProcess: ChildProcess | null = null;
    private loginCancelled = false;
    private onConnected: (() => void) | null = null;

    constructor(brand: FeishuBrand) {
        this.brand = brand;
    }

    /** Called after a connect flow completes so the server can (re)start the bot. */
    setOnConnected(cb: () => void): void {
        this.onConnected = cb;
    }

    findCli(): string | null {
        return findLarkCli();
    }

    /**
     * Run a lark-cli command scoped to this brand's profile.
     * Used by the connection flow and by FeishuBot for all API traffic.
     */
    async run(args: string[], opts: { timeoutMs?: number; cwd?: string; stdin?: string } = {}): Promise<RunResult> {
        const profileArgs = this.profileName ? ['--profile', this.profileName] : [];
        return runLarkCli([...profileArgs, ...args], opts);
    }

    /** CLI args that scope a command to this brand's profile (for long-running spawns). */
    profileArgs(): string[] {
        return this.profileName ? ['--profile', this.profileName] : [];
    }

    parseJson(output: string): any | null {
        return parseLarkCliJson(output);
    }

    // ── State queries ──

    /**
     * A brand is connected when a lark-cli profile with this brand exists.
     * Prefers the Alma-created profile (alma-<brand>) but reuses any existing
     * profile of the same brand (e.g. one created by lark-cli directly).
     */
    async isConfigured(): Promise<boolean> {
        if (!findLarkCli()) return false;
        const res = await runLarkCli(['profile', 'list'], { timeoutMs: 15_000 });
        const parsed = parseLarkCliJson(res.stdout || res.stderr);
        if (!Array.isArray(parsed)) return false;
        const matches = parsed.filter((p: any) => p?.brand === this.brand);
        if (matches.length === 0) {
            this.profileName = null;
            return false;
        }
        const preferred = matches.find((p: any) => p?.name === `alma-${this.brand}`) || matches.find((p: any) => p?.active) || matches[0];
        this.profileName = preferred.name || preferred.appId || null;
        return true;
    }

    private async refreshAppInfo(): Promise<void> {
        try {
            const res = await this.run(['config', 'show'], { timeoutMs: 15_000 });
            const parsed = parseLarkCliJson(res.stdout || res.stderr);
            this.appInfo = parsed && parsed.ok !== false ? parsed : null;
        } catch {
            this.appInfo = null;
        }
    }

    async getState(): Promise<ConnectState> {
        // When idle, reflect on-disk reality (e.g. connected in a previous session)
        if (this.phase === 'idle' || this.phase === 'connected') {
            const configured = await this.isConfigured().catch(() => false);
            if (configured) {
                if (this.phase !== 'connected' || !this.appInfo) await this.refreshAppInfo();
                this.phase = 'connected';
            } else if (this.phase === 'connected') {
                this.phase = 'idle';
                this.appInfo = null;
            }
        }
        return {
            phase: this.phase,
            brand: this.brand,
            verificationUrl: this.verificationUrl,
            qrDataUrl: this.qrDataUrl,
            scanPurpose: this.scanPurpose,
            error: this.lastError,
            configured: this.phase === 'connected',
            appInfo: this.appInfo,
            cliVersion: await getLarkCliVersion().catch(() => null),
            cliPath: findLarkCli(),
        };
    }

    // ── Connect flow (one QR scan) ──

    async startConnect(): Promise<ConnectState> {
        if (this.phase === 'installing' || this.phase === 'pending_scan' || this.phase === 'finalizing') {
            return this.getState();
        }
        this.lastError = null;
        this.verificationUrl = null;
        this.qrDataUrl = null;

        try {
            this.phase = 'installing';
            await ensureLarkCliInstalled();
        } catch (err) {
            this.phase = 'error';
            this.lastError = err instanceof Error ? err.message : String(err);
            return this.getState();
        }

        if (await this.isConfigured()) {
            // App profile already exists — but the user session may be missing
            // (e.g. a previous connect that only ran `config init`). Heal it.
            await this.ensureUserSessionAndConnect();
            return this.getState();
        }

        this.launchConfigInit();
        return this.getState();
    }

    private launchConfigInit(): void {
        const cli = findLarkCli();
        if (!cli) {
            this.phase = 'error';
            this.lastError = 'lark-cli not installed';
            return;
        }

        this.phase = 'pending_scan';
        this.scanPurpose = 'app';
        let buffer = '';
        // A named profile keeps this brand's connection independent from any
        // other profile (e.g. the other brand, or the user's own lark-cli setup)
        const child = spawn(cli, ['config', 'init', '--new', '--brand', this.brand, '--name', `alma-${this.brand}`], {
            env: childEnv(),
            stdio: ['pipe', 'pipe', 'pipe'],
        });
        this.initProcess = child;
        child.stdin?.end();

        // Device-flow codes expire after a few minutes; cap the whole attempt at 10 min.
        const hardTimeout = setTimeout(
            () => {
                try {
                    child.kill('SIGKILL');
                } catch {
                    /* ignore */
                }
            },
            10 * 60 * 1000
        );

        const onData = (d: Buffer) => {
            buffer += d.toString();
            if (!this.verificationUrl) {
                const m = stripAnsi(buffer).match(QR_URL_RE);
                if (m) {
                    this.verificationUrl = m[0];
                    debugLog(`[LarkCli:${this.brand}] Verification URL:`, this.verificationUrl);
                    this.generateQr(this.verificationUrl).catch(err => debugLog(`[LarkCli:${this.brand}] QR generation failed:`, err?.message));
                }
            }
        };
        child.stdout?.on('data', onData);
        child.stderr?.on('data', onData);

        child.on('error', err => {
            clearTimeout(hardTimeout);
            this.initProcess = null;
            this.phase = 'error';
            this.lastError = err.message;
        });

        child.on('exit', code => {
            clearTimeout(hardTimeout);
            this.initProcess = null;
            if (this.phase !== 'pending_scan') return; // cancelled
            this.finalizeConnect(code ?? -1, buffer).catch(err => {
                this.phase = 'error';
                this.lastError = err instanceof Error ? err.message : String(err);
            });
        });

        debugLog(`[LarkCli:${this.brand}] config init --new started`);
    }

    private async finalizeConnect(exitCode: number, output: string): Promise<void> {
        this.phase = 'finalizing';
        this.verificationUrl = null;
        this.qrDataUrl = null;

        if (exitCode !== 0) {
            this.phase = 'error';
            const tail = stripAnsi(output).trim().split('\n').slice(-3).join(' ').slice(0, 300);
            this.lastError = tail || `lark-cli config init exited with code ${exitCode}`;
            debugLog(`[LarkCli:${this.brand}] config init failed:`, this.lastError);
            return;
        }

        if (await this.isConfigured()) {
            // `config init` only registered the APP (bot/app token → chat works).
            // A separate `auth login` device flow is required to persist a USER
            // session (user_access_token) for Drive/docs/sheets/wiki — otherwise
            // those capabilities stay broken. ensureUserSessionAndConnect runs it
            // when missing (may prompt a second scan) before reporting connected.
            if (await this.ensureUserSessionAndConnect()) {
                debugLog(`[LarkCli:${this.brand}] Connected (app + user). Profile:`, this.profileName);
            }
        } else {
            this.phase = 'error';
            this.lastError = '连接验证失败：lark-cli 配置未生效';
        }
    }

    /** True when a user identity (user_access_token) is persisted for this profile. */
    private async hasUserSession(): Promise<boolean> {
        try {
            const res = await this.run(['auth', 'status'], { timeoutMs: 15_000 });
            const parsed = parseLarkCliJson(res.stdout || res.stderr);
            return parsed?.identities?.user?.available === true;
        } catch {
            return false;
        }
    }

    /**
     * Ensure a user session exists (running the `auth login` device flow if not),
     * then transition to `connected`. Returns false and sets phase=error on
     * failure (and leaves the phase untouched if the flow was cancelled).
     */
    private async ensureUserSessionAndConnect(): Promise<boolean> {
        await this.refreshAppInfo();
        if (!(await this.hasUserSession())) {
            this.loginCancelled = false;
            try {
                await this.runUserLogin();
            } catch (err) {
                if (this.loginCancelled) return false; // cancelled elsewhere; phase already reset
                this.phase = 'error';
                this.lastError = err instanceof Error ? err.message : String(err);
                debugLog(`[LarkCli:${this.brand}] user auth login failed:`, this.lastError);
                return false;
            }
        }
        this.verificationUrl = null;
        this.qrDataUrl = null;
        this.phase = 'connected';
        this.lastError = null;
        this.onConnected?.();
        return true;
    }

    /**
     * Drive the `auth login` device flow to obtain a user session:
     * 1. `auth login --no-wait --json` → device_code + verification_url
     * 2. render that URL as a QR (a second scan, surfaced as scanPurpose='user')
     * 3. poll `auth login --device-code` and watch `auth status` until the user
     *    identity lands or the device code expires.
     */
    private async runUserLogin(): Promise<void> {
        const init = await this.run(['auth', 'login', '--no-wait', '--json', '--domain', USER_LOGIN_DOMAINS], { timeoutMs: 30_000 });
        const data = parseLarkCliJson(init.stdout || init.stderr);
        const deviceCode: string | undefined = data?.device_code;
        const verifyUrl: string | undefined = data?.verification_url;
        if (!deviceCode || !verifyUrl) {
            const tail = stripAnsi(init.stderr || init.stdout)
                .trim()
                .slice(0, 200);
            throw new Error(tail || 'auth login 初始化失败');
        }
        const expiresMs = (typeof data.expires_in === 'number' ? data.expires_in : 600) * 1000;

        this.verificationUrl = verifyUrl;
        this.scanPurpose = 'user';
        await this.generateQr(verifyUrl).catch(err => debugLog(`[LarkCli:${this.brand}] user QR generation failed:`, err?.message));
        this.phase = 'pending_scan';
        debugLog(`[LarkCli:${this.brand}] user auth login device flow started`);

        const deadline = Date.now() + expiresMs;
        while (Date.now() < deadline) {
            if (this.loginCancelled) throw new Error('cancelled');
            // Completes the token exchange once the user authorizes; a no-op
            // (fast, empty) while still pending, so we poll auth status after.
            await this.run(['auth', 'login', '--device-code', deviceCode], { timeoutMs: 30_000 }).catch(() => undefined);
            if (this.loginCancelled) throw new Error('cancelled');
            if (await this.hasUserSession()) return;
            await delay(3000);
        }
        throw new Error('用户授权超时，请重试 Drive/文档授权');
    }

    private async generateQr(url: string): Promise<void> {
        const { default: QRCode } = await import('qrcode');
        this.qrDataUrl = await QRCode.toDataURL(url, { width: 320, margin: 2 });
    }

    cancelConnect(): void {
        // Abort an in-flight user auth-login poll loop (no long-lived child).
        this.loginCancelled = true;
        if (this.initProcess) {
            try {
                this.initProcess.kill('SIGKILL');
            } catch {
                /* ignore */
            }
            this.initProcess = null;
        }
        if (this.phase === 'pending_scan' || this.phase === 'installing' || this.phase === 'error') {
            this.phase = 'idle';
            this.verificationUrl = null;
            this.qrDataUrl = null;
            this.lastError = null;
        }
    }

    /** Remove this brand's profile (tokens + app config). Does not touch the other brand. */
    async disconnect(): Promise<void> {
        this.cancelConnect();
        if (!findLarkCli()) {
            this.phase = 'idle';
            return;
        }
        await this.isConfigured().catch(() => false);
        if (this.profileName) {
            await this.run(['auth', 'logout'], { timeoutMs: 20_000, stdin: 'y\n' }).catch(() => undefined);
            await runLarkCli(['profile', 'remove', this.profileName], { timeoutMs: 20_000, stdin: 'y\n' }).catch(() => undefined);
            // If the profile survived (e.g. it was the active default), fall back to config remove
            if (await this.isConfigured().catch(() => false)) {
                await this.run(['config', 'remove'], { timeoutMs: 20_000, stdin: 'y\n' }).catch(() => undefined);
                await this.isConfigured().catch(() => false);
            }
        }
        this.profileName = null;
        this.appInfo = null;
        this.phase = 'idle';
        debugLog(`[LarkCli:${this.brand}] Disconnected (profile removed)`);
    }
}

const managers: Record<FeishuBrand, LarkCliManager> = {
    feishu: new LarkCliManager('feishu'),
    lark: new LarkCliManager('lark'),
};

export function getLarkCliManager(brand: FeishuBrand): LarkCliManager {
    return managers[brand];
}
