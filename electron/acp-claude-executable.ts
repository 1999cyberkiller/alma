/**
 * Which Claude Code binary the Claude ACP adapter runs.
 *
 * `acp-extension-claude` drives Claude Code through @anthropic-ai/claude-agent-sdk,
 * and the SDK ships its own native Claude Code binary as an optional dependency.
 * The adapter pins the SDK, so the binary it runs lags the release train: the
 * 0.54.3 adapter bundles SDK 0.3.197 → Claude Code 2.1.197, while users keep their
 * own `claude` CLI current (2.1.318 in the Discord report from ferock4669). A
 * Claude Code chat in Alma then misses months of fixes, models and features the
 * user already has in their terminal.
 *
 * The adapter honours `CLAUDE_CODE_EXECUTABLE` (`claudeCliPath()` and
 * `pathToClaudeCodeExecutable: process.env.CLAUDE_CODE_EXECUTABLE ?? …`), so when
 * the user's `claude` on the agent's PATH is at least as new as the bundled one we
 * point the adapter at it. Never older: the SDK speaks the stream-json protocol of
 * its bundled CLI, and a newer CLI keeps accepting it while an older one may not.
 *
 * How the SDK spawns the path (sdk.mjs): a path ending in .js/.mjs/.ts/… runs as
 * `node <path>`; anything else is spawned directly with child_process.spawn and no
 * shell. So the path must be a real executable — on Windows a `.cmd` npm shim
 * cannot be spawned that way, and we hand over the native `claude.exe` (or the
 * `cli.js`) the shim points at instead.
 */

import { execFile } from 'node:child_process';
import { accessSync, constants as fsConstants, existsSync, readdirSync, readFileSync, realpathSync, statSync, lstatSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { ACP_NPM_CACHE_DIR, augmentedAcpPath } from './acp-launch';

export const CLAUDE_ADAPTER_PACKAGE = 'acp-extension-claude';

/**
 * Claude Code version bundled by the adapter when it can't be read from an install
 * (e.g. the npx cache is empty because the first launch is still downloading).
 * acp-extension-claude@0.54.3 → @anthropic-ai/claude-agent-sdk@0.3.197, whose
 * package.json `claudeCodeVersion` is 2.1.197. Bump with the adapter.
 */
export const FALLBACK_BUNDLED_CLAUDE_CODE_VERSION = '2.1.197';

/** Parse the first `X.Y.Z` out of `claude --version` output ("2.1.318 (Claude Code)"). */
export function parseClaudeVersion(output: string | null | undefined): string | null {
    const match = /(\d+)\.(\d+)\.(\d+)/.exec(output ?? '');
    return match ? `${match[1]}.${match[2]}.${match[3]}` : null;
}

/** Numeric X.Y.Z compare (pre-release suffixes ignored). <0 when a<b, 0 equal, >0 when a>b. */
export function compareClaudeVersions(a: string, b: string): number {
    const pa = (parseClaudeVersion(a) ?? '0.0.0').split('.').map(Number);
    const pb = (parseClaudeVersion(b) ?? '0.0.0').split('.').map(Number);
    for (let i = 0; i < 3; i++) {
        if (pa[i] !== pb[i]) return pa[i] - pb[i];
    }
    return 0;
}

export interface ClaudeCliProbe {
    /** Path the SDK will be given (directly spawnable, or a .js run via node). */
    path: string;
    /** Version reported by `--version`, or null when it couldn't be read. */
    version: string | null;
}

export type ClaudeExecutableDecision =
    | { executable: string; reason: 'cli-newer' | 'cli-same' }
    | { executable?: undefined; reason: 'user-override' | 'no-cli' | 'cli-version-unknown' | 'cli-older' };

/** Pure decision: run the user's CLI only when nothing is set already and it isn't older than the bundled one. */
export function decideClaudeCodeExecutable(input: {
    userOverride?: string | null;
    cli: ClaudeCliProbe | null;
    bundledVersion: string;
}): ClaudeExecutableDecision {
    if (input.userOverride) return { reason: 'user-override' };
    if (!input.cli) return { reason: 'no-cli' };
    if (!input.cli.version) return { reason: 'cli-version-unknown' };
    const cmp = compareClaudeVersions(input.cli.version, input.bundledVersion);
    if (cmp < 0) return { reason: 'cli-older' };
    return { executable: input.cli.path, reason: cmp > 0 ? 'cli-newer' : 'cli-same' };
}

function baseNameNoExt(p: string): string {
    return (p.split(/[\\/]/).pop() ?? '').replace(/\.(cmd|exe|ps1|bat)$/i, '').toLowerCase();
}

function isNpxArg(p: string): boolean {
    return baseNameNoExt(p) === 'npx';
}

function isAdapterSpec(arg: string): boolean {
    return arg === CLAUDE_ADAPTER_PACKAGE || arg.startsWith(`${CLAUDE_ADAPTER_PACKAGE}@`);
}

/**
 * How a resolved launch runs the Claude adapter, or null when it doesn't. Handles
 * Unix (`/…/acp-extension-claude`, `npx -y acp-extension-claude`) and Windows
 * (`cmd.exe /d /s /c …\acp-extension-claude.cmd`, `cmd.exe /d /s /c npx.cmd -y acp-extension-claude`).
 */
export function claudeAdapterLaunch(command: string, args: string[] = []): { kind: 'local'; bin: string } | { kind: 'npx' } | null {
    const all = [command, ...args];
    const local = all.find(p => baseNameNoExt(p) === CLAUDE_ADAPTER_PACKAGE && (path.isAbsolute(p) || /^[a-z]:[\\/]/i.test(p)));
    if (local) return { kind: 'local', bin: local };
    if (all.some(isNpxArg) && args.some(isAdapterSpec)) return { kind: 'npx' };
    return null;
}

function readJson(file: string): Record<string, unknown> | null {
    try {
        return JSON.parse(readFileSync(file, 'utf8')) as Record<string, unknown>;
    } catch {
        return null;
    }
}

/** `claudeCodeVersion` of the claude-agent-sdk that `fromDir` would resolve (node_modules walk-up). */
function sdkClaudeCodeVersionFrom(fromDir: string): string | null {
    let dir = fromDir;
    for (let i = 0; i < 12; i++) {
        const pkg = readJson(path.join(dir, 'node_modules', '@anthropic-ai', 'claude-agent-sdk', 'package.json'));
        if (pkg) return parseClaudeVersion(typeof pkg.claudeCodeVersion === 'string' ? pkg.claudeCodeVersion : null);
        const parent = path.dirname(dir);
        if (parent === dir) break;
        dir = parent;
    }
    return null;
}

/** The installed adapter package dir for a local bin (npm/pnpm symlink, or a Windows .cmd shim beside node_modules). */
function adapterPackageDir(bin: string): string | null {
    if (/\.(cmd|ps1|bat)$/i.test(bin) || process.platform === 'win32') {
        const beside = path.join(path.dirname(bin), 'node_modules', CLAUDE_ADAPTER_PACKAGE);
        if (existsSync(path.join(beside, 'package.json'))) return beside;
    }
    let dir: string;
    try {
        dir = path.dirname(realpathSync(bin));
    } catch {
        return null;
    }
    for (let i = 0; i < 6; i++) {
        const pkg = readJson(path.join(dir, 'package.json'));
        if (pkg?.name === CLAUDE_ADAPTER_PACKAGE) return dir;
        const parent = path.dirname(dir);
        if (parent === dir) break;
        dir = parent;
    }
    return null;
}

/**
 * Claude Code version the adapter would run on its own. Local install: read from
 * its SDK. npx: the newest across Alma's isolated npx cache (npx may have fetched
 * a newer adapter than an older cached one — taking the max never undercuts it).
 */
export function bundledClaudeCodeVersion(
    launch: { kind: 'local'; bin: string } | { kind: 'npx' },
    npxCacheDir: string = ACP_NPM_CACHE_DIR
): { version: string; source: string } {
    if (launch.kind === 'local') {
        const dir = adapterPackageDir(launch.bin);
        const version = dir ? sdkClaudeCodeVersionFrom(dir) : null;
        if (version) return { version, source: dir! };
    } else {
        let best: string | null = null;
        const npxRoot = path.join(npxCacheDir, '_npx');
        let entries: string[] = [];
        try {
            entries = readdirSync(npxRoot);
        } catch {
            // no cache yet
        }
        for (const entry of entries) {
            const pkgDir = path.join(npxRoot, entry, 'node_modules', CLAUDE_ADAPTER_PACKAGE);
            if (!existsSync(path.join(pkgDir, 'package.json'))) continue;
            const version = sdkClaudeCodeVersionFrom(pkgDir);
            if (version && (!best || compareClaudeVersions(version, best) > 0)) best = version;
        }
        if (best) return { version: best, source: npxRoot };
    }
    return { version: FALLBACK_BUNDLED_CLAUDE_CODE_VERSION, source: 'fallback' };
}

/**
 * The executable an npm `.cmd` shim runs: cmd-shim writes `"%dp0%\node_modules\…\claude.exe"`
 * (current @anthropic-ai/claude-code) or `"%_prog%" "%dp0%\node_modules\…\cli.js"` (older).
 */
export function npmCmdShimTarget(shimFile: string, content: string): string | null {
    const targets = [...content.matchAll(/%~?dp0%?\\([^"\r\n]+?\.(?:exe|js|mjs|cjs))"/gi)].map(m => m[1]).filter(t => !/(^|\\)node\.exe$/i.test(t));
    const target = targets.pop();
    return target ? path.join(path.dirname(shimFile), target) : null;
}

/** Paths that are Alma's own (app bundle, ~/.astra-app), or another SDK's bundled binary — never the user's CLI. */
function isNotUsersClaude(file: string): boolean {
    let real = file;
    try {
        real = realpathSync(file);
    } catch {
        // keep as-is
    }
    const norm = (p: string) => path.resolve(p).toLowerCase() + path.sep;
    const r = norm(real);
    const owned = [path.join(os.homedir(), '.astra-app')];
    const resourcesPath = (process as NodeJS.Process & { resourcesPath?: string }).resourcesPath;
    if (resourcesPath) owned.push(resourcesPath);
    // Both sides resolved: a home under a symlink (macOS /var is /private/var) still owns its ~/.astra-app.
    const resolved = (dir: string) => {
        try {
            return realpathSync(dir);
        } catch {
            return dir;
        }
    };
    if (owned.some(dir => r.startsWith(norm(dir)) || r.startsWith(norm(resolved(dir))))) return true;
    return /[\\/]@anthropic-ai[\\/]claude-agent-sdk[^\\/]*[\\/]/i.test(real);
}

function isExecutableFile(file: string): boolean {
    try {
        if (!statSync(file).isFile()) return false;
        if (process.platform !== 'win32') accessSync(file, fsConstants.X_OK);
        return true;
    } catch {
        return false;
    }
}

/** First user `claude` on `pathValue` (shell order), as a path the SDK can spawn without a shell. */
export function findUserClaudeCli(pathValue: string): string | null {
    const names = process.platform === 'win32' ? ['claude.exe', 'claude.cmd'] : ['claude'];
    for (const dir of pathValue.split(path.delimiter).filter(Boolean)) {
        for (const name of names) {
            const candidate = path.join(dir, name);
            if (!isExecutableFile(candidate)) continue;
            let target: string | null = candidate;
            if (name.endsWith('.cmd')) {
                try {
                    target = npmCmdShimTarget(candidate, readFileSync(candidate, 'utf8'));
                } catch {
                    target = null;
                }
                if (!target || !existsSync(target)) continue;
            }
            if (isNotUsersClaude(target)) continue;
            return target;
        }
    }
    return null;
}

interface VersionCacheEntry {
    version: string | null;
    at: number;
}

const VERSION_PROBE_TIMEOUT_MS = 5_000;
/** mise/asdf shims don't change when the tool behind them upgrades, so the cache also expires. */
const VERSION_CACHE_TTL_MS = 10 * 60_000;
const versionCache = new Map<string, VersionCacheEntry>();
const versionInflight = new Map<string, Promise<string | null>>();

/** Test seam. */
export function clearClaudeVersionCache(): void {
    versionCache.clear();
    versionInflight.clear();
}

function fileFingerprint(file: string): string {
    const parts = [file];
    for (const s of [() => statSync(file), () => lstatSync(file)]) {
        try {
            const st = s();
            parts.push(`${st.mtimeMs}:${st.size}`);
        } catch {
            parts.push('-');
        }
    }
    return parts.join('|');
}

function runVersion(file: string, pathValue: string): Promise<string | null> {
    const isScript = /\.(m?js|cjs)$/i.test(file);
    const command = isScript ? 'node' : file;
    const args = isScript ? [file, '--version'] : ['--version'];
    const env: Record<string, string | undefined> = { ...process.env, PATH: pathValue, CLAUDECODE: '', CLAUDE_CODE_ENTRYPOINT: '' };
    if (process.platform === 'win32') {
        for (const k of Object.keys(env)) if (k !== 'PATH' && k.toLowerCase() === 'path') delete env[k];
    }
    return new Promise(resolve => {
        execFile(command, args, { timeout: VERSION_PROBE_TIMEOUT_MS, windowsHide: true, env: env as NodeJS.ProcessEnv, encoding: 'utf8' }, (error, stdout) => {
            resolve(error ? null : parseClaudeVersion(stdout));
        });
    });
}

/** `claude --version`, async, cached per path + mtime (deduped while in flight). */
export async function probeClaudeCliVersion(file: string, pathValue: string): Promise<string | null> {
    const key = fileFingerprint(file);
    const cached = versionCache.get(key);
    if (cached && Date.now() - cached.at < VERSION_CACHE_TTL_MS) return cached.version;
    const inflight = versionInflight.get(key);
    if (inflight) return inflight;
    const promise = runVersion(file, pathValue).then(version => {
        versionCache.set(key, { version, at: Date.now() });
        versionInflight.delete(key);
        return version;
    });
    versionInflight.set(key, promise);
    return promise;
}

/**
 * Env overrides that make the Claude ACP adapter run the user's installed Claude
 * Code when it is at least as new as the adapter's bundled one. Returns `{}` for
 * any other agent, when the user already set CLAUDE_CODE_EXECUTABLE (in Alma's
 * environment or the provider's env), or on any failure — the adapter then falls
 * back to its bundled binary exactly as before.
 */
export async function claudeCodeExecutableOverrides(
    command: string,
    args: string[] = [],
    opts: {
        env?: Record<string, string | undefined>;
        pathValue?: string;
        npxCacheDir?: string;
        probeVersion?: (file: string, pathValue: string) => Promise<string | null>;
    } = {}
): Promise<Record<string, string>> {
    try {
        const launch = claudeAdapterLaunch(command, args);
        if (!launch) return {};
        const userOverride = opts.env?.CLAUDE_CODE_EXECUTABLE || process.env.CLAUDE_CODE_EXECUTABLE;
        if (userOverride) {
            console.log(`[ACP] Claude Code executable: user-set CLAUDE_CODE_EXECUTABLE=${userOverride}`);
            return {};
        }
        const pathValue = opts.pathValue ?? augmentedAcpPath().value;
        const cliPath = findUserClaudeCli(pathValue);
        const version = cliPath ? await (opts.probeVersion ?? probeClaudeCliVersion)(cliPath, pathValue) : null;
        const bundled = bundledClaudeCodeVersion(launch, opts.npxCacheDir);
        const decision = decideClaudeCodeExecutable({
            cli: cliPath ? { path: cliPath, version } : null,
            bundledVersion: bundled.version,
        });
        console.log(
            `[ACP] Claude Code executable: ${decision.executable ?? 'adapter-bundled'} (${decision.reason}; cli=${cliPath ?? 'none'}@${version ?? '?'}, bundled=${bundled.version} from ${bundled.source})`
        );
        return decision.executable ? { CLAUDE_CODE_EXECUTABLE: decision.executable } : {};
    } catch (error) {
        console.warn('[ACP] Could not choose a Claude Code executable, using the adapter-bundled one:', error instanceof Error ? error.message : error);
        return {};
    }
}
