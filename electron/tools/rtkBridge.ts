/**
 * RTK Bridge — transparently prefix Bash commands with the bundled `rtk` CLI
 * so that tool output is compressed at execution time by RTK itself, rather
 * than by a bespoke TypeScript re-implementation.
 *
 * The bridge:
 *   1. Resolves the platform-specific RTK binary (vendor/ in dev, Resources/ in packaged app).
 *   2. Detects whether a command is a simple, single invocation of an RTK-supported tool.
 *   3. Returns the prefixed command string (e.g. "git status" → "/path/to/rtk git status").
 *
 * A command that is not one simple invocation (pipes, chains, `cd x && …`)
 * goes to `rtk rewrite`, which rewrites just the parts RTK has a filter for
 * (applyRtk); everything else runs unchanged.
 */

import { execFile, spawnSync } from 'node:child_process';
import { existsSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { getShellInfo } from '../shellDetector';
import { getWorkspaceHostId } from './utils';
import { shellQuote } from './runningCli';

// ---------------------------------------------------------------------------
// RTK database path for Alma-specific tracking
// ---------------------------------------------------------------------------

/**
 * Return the path where Alma stores its own RTK tracking database.
 * This keeps Alma's RTK stats separate from other RTK consumers (e.g. Claude Code).
 */
export function getRtkDbPath(): string {
    const platform = process.platform;
    let dataDir: string;
    if (platform === 'darwin') {
        dataDir = path.join(os.homedir(), 'Library', 'Application Support', 'astra-app');
    } else if (platform === 'win32') {
        dataDir = path.join(process.env.APPDATA || path.join(os.homedir(), 'AppData', 'Roaming'), 'astra-app');
    } else {
        dataDir = path.join(process.env.XDG_DATA_HOME || path.join(os.homedir(), '.local', 'share'), 'astra-app');
    }
    return path.join(dataDir, 'rtk-tracking.db');
}

// ---------------------------------------------------------------------------
// RTK binary resolution
// ---------------------------------------------------------------------------

let resolvedRtkPath: string | null | undefined; // undefined = not yet resolved

function getRtkBinaryDir(): string | null {
    if (resolvedRtkPath !== undefined) return resolvedRtkPath;

    const isWin = process.platform === 'win32';
    const platformPath = isWin ? path.win32 : path;
    const binaryName = isWin ? 'rtk.exe' : 'rtk';

    // 1. Packaged app: resources/rtk/rtk
    const resourceDir = process.resourcesPath ? platformPath.join(process.resourcesPath, 'rtk') : null;
    if (resourceDir && existsSync(platformPath.join(resourceDir, binaryName))) {
        resolvedRtkPath = resourceDir;
        return resolvedRtkPath;
    }

    // 2. Development mode: vendor/rtk/<platform>-<arch>/rtk
    const platform = process.platform; // darwin, linux, win32
    const arch = process.arch; // arm64, x64
    const __dirname = path.dirname(fileURLToPath(import.meta.url));
    const vendorDir = path.resolve(__dirname, '..', '..', 'vendor', 'rtk', `${platform}-${arch}`);
    if (existsSync(path.join(vendorDir, binaryName))) {
        resolvedRtkPath = vendorDir;
        return resolvedRtkPath;
    }

    // 3. System-installed RTK (e.g. via brew/cargo)
    const systemDirs = isWin
        ? [path.join(os.homedir(), '.cargo', 'bin')]
        : [path.join(os.homedir(), '.local', 'bin'), path.join(os.homedir(), '.cargo', 'bin'), '/usr/local/bin', '/opt/homebrew/bin'];

    for (const dir of systemDirs) {
        if (existsSync(path.join(dir, binaryName))) {
            resolvedRtkPath = dir;
            return resolvedRtkPath;
        }
    }

    resolvedRtkPath = null;
    return null;
}

/**
 * Return the directory containing the RTK binary (for adding to PATH),
 * or null if RTK is not available.
 */
export function getRtkDir(): string | null {
    return getRtkBinaryDir();
}

// ---------------------------------------------------------------------------
// Command detection
// ---------------------------------------------------------------------------

/**
 * Top-level binaries that RTK can wrap.
 * The set is intentionally conservative — only commands where RTK is known
 * to produce strictly better (smaller) output for LLM consumption.
 */
const RTK_SUPPORTED_BINARIES = new Set([
    'git',
    'npm',
    'pnpm',
    'yarn',
    'bun',
    'cargo',
    'grep',
    'rg',
    'find',
    'fd',
    'ls',
    'tree',
    'cat',
    'tsc',
    'eslint',
    'vitest',
    'jest',
    'pytest',
    'curl',
    'wget',
    'docker',
    'pip',
]);

/** Characters that indicate a compound/chained command. */
const COMPOUND_CHARS = /[|&;`$(){}]/;

/** Scan only assignments and the first word, not every argument in a huge tool input. */
function firstInvocationWord(command: string): RegExpExecArray | null {
    const words = /\S+/g;
    let word = words.exec(command);
    while (word && /^[A-Za-z_]\w*=/.test(word[0])) {
        if (/["'\\]/.test(word[0])) return null;
        word = words.exec(command);
    }
    return word;
}

/**
 * Extract the leading binary name from a simple command string.
 * Returns null for compound commands that RTK cannot wrap.
 */
function extractLeadingInvocation(command: string): { binary: string; envPrefix: string; invocation: string } | null {
    const trimmed = command.trim();

    // Reject compound commands outright
    if (COMPOUND_CHARS.test(trimmed)) return null;

    // Handle env-variable prefixes like "FOO=bar git status"
    // Quoted assignments cannot be safely split by a partial shell parser.
    const word = firstInvocationWord(trimmed);
    const binary = word?.[0];
    if (!binary) return null;
    // RTK accepts subcommand names, not arbitrary executable paths. Dropping
    // an explicitly chosen path would change which program the user executes.
    if (binary.includes('/') || binary.includes('\\')) return null;
    const start = word!.index;
    return { binary, envPrefix: trimmed.slice(0, start), invocation: trimmed.slice(start) };
}

function rtkBinaryPath(rtkDir: string): string {
    const isWin = process.platform === 'win32';
    return (isWin ? path.win32 : path).join(rtkDir, isWin ? 'rtk.exe' : 'rtk');
}

function getRtkInvocationPrefix(rtkDir: string): string | null {
    const isWin = process.platform === 'win32';
    const binary = (isWin ? path.win32 : path).join(rtkDir, isWin ? 'rtk.exe' : 'rtk');
    const shell = getShellInfo().type;
    if (shell === 'powershell') return `& '${binary.split("'").join("''")}' `;
    // cmd is not selected by getShellInfo; do not invent an invocation grammar
    // for a legacy shell. The unchanged command remains executable normally.
    if (shell === 'cmd') return null;
    return `${shellQuote(isWin ? binary.split('\\').join('/') : binary)} `;
}

// ---------------------------------------------------------------------------
// Public API
// ---------------------------------------------------------------------------

/**
 * Whether RTK is on: Settings → Token Savings → RTK
 * (settings.advanced.rtkEnabled, default on). server.ts installs the check
 * that reads the stored settings; off, no command is rewritten and a Go
 * turn's native Bash gets no RTK config.
 */
let rtkEnabledCheck: () => boolean = () => true;

export function setRtkEnabledCheck(check: () => boolean): void {
    rtkEnabledCheck = check;
}

function rtkEnabled(): boolean {
    try {
        return rtkEnabledCheck();
    } catch {
        return true;
    }
}

/**
 * If the command is a simple invocation of an RTK-supported tool and the RTK
 * binary is available, return the command prefixed with `rtk`.
 * Otherwise return the command unchanged.
 */
export function maybeApplyRtk(command: string): string {
    if (getWorkspaceHostId() !== null || !rtkEnabled()) return command;
    const rtkDir = getRtkBinaryDir();
    if (!rtkDir) return command;

    const parsed = extractLeadingInvocation(command);
    if (!parsed || !RTK_SUPPORTED_BINARIES.has(parsed.binary)) return command;
    if (parsed.envPrefix && getShellInfo().type !== 'bash') return command;
    const prefix = getRtkInvocationPrefix(rtkDir);
    return prefix ? `${parsed.envPrefix}${prefix}${parsed.invocation}` : command;
}

// ---------------------------------------------------------------------------
// rtk rewrite: compound commands
// ---------------------------------------------------------------------------

/** Longer commands are left alone: argv limits, and nothing to gain. */
const RTK_REWRITE_MAX_CHARS = 8000;
const RTK_REWRITE_CACHE_MAX = 256;
const rtkRewriteCache = new Map<string, string | null>();
const rtkRewriteInFlight = new Map<string, Promise<string | null>>();

type RtkRewriteRunner = (binary: string, command: string) => { status: number | null; stdout: string };
type RtkRewriteAsyncRunner = (binary: string, command: string) => Promise<{ status: number | null; stdout: string }>;

const defaultSyncRunner: RtkRewriteRunner = (binary, command) => {
    const r = spawnSync(binary, ['rewrite', '--', command], { encoding: 'utf8', timeout: 2000, windowsHide: true });
    return { status: r.status, stdout: typeof r.stdout === 'string' ? r.stdout : '' };
};

const defaultAsyncRunner: RtkRewriteAsyncRunner = (binary, command) =>
    new Promise(resolve => {
        execFile(binary, ['rewrite', '--', command], { encoding: 'utf8', timeout: 2000, windowsHide: true, maxBuffer: 1024 * 1024 }, (err, stdout) => {
            let status: number | null = 0;
            if (err) {
                const code = (err as NodeJS.ErrnoException & { code?: number | string }).code;
                status = typeof code === 'number' ? code : null;
            }
            resolve({ status, stdout: typeof stdout === 'string' ? stdout : '' });
        });
    });

let rtkRewriteRunner: RtkRewriteRunner = defaultSyncRunner;
let rtkRewriteAsyncRunner: RtkRewriteAsyncRunner | null = null;

/** Tests: stand in for the rtk binary's `rewrite`. Returns the previous runner. */
export function setRtkRewriteRunnerForTest(runner: RtkRewriteRunner): RtkRewriteRunner {
    const prev = rtkRewriteRunner;
    rtkRewriteRunner = runner;
    rtkRewriteCache.clear();
    rtkRewriteInFlight.clear();
    return prev;
}

/** Tests: stand in for async `rtk rewrite`. Pass null to restore default. */
export function setRtkRewriteAsyncRunnerForTest(runner: RtkRewriteAsyncRunner | null): RtkRewriteAsyncRunner | null {
    const prev = rtkRewriteAsyncRunner;
    rtkRewriteAsyncRunner = runner;
    rtkRewriteCache.clear();
    rtkRewriteInFlight.clear();
    return prev;
}

function parseRtkRewriteResult(command: string, r: { status: number | null; stdout: string }): string | null {
    const text = r.stdout.replace(/\r?\n$/, '');
    if ((r.status === 0 || r.status === 3) && text.trim() && text !== command && /(^|[\s;&|(])rtk\s/.test(text)) {
        return text;
    }
    return null;
}

function rtkCacheGet(command: string): string | null | undefined {
    const hit = rtkRewriteCache.get(command);
    if (hit !== undefined) {
        // Refresh LRU recency.
        rtkRewriteCache.delete(command);
        rtkRewriteCache.set(command, hit);
    }
    return hit;
}

function rtkCacheSet(command: string, out: string | null): void {
    if (rtkRewriteCache.has(command)) {
        rtkRewriteCache.delete(command);
    } else if (rtkRewriteCache.size >= RTK_REWRITE_CACHE_MAX) {
        const first = rtkRewriteCache.keys().next().value;
        if (first !== undefined) rtkRewriteCache.delete(first);
    }
    rtkRewriteCache.set(command, out);
}

/**
 * `rtk rewrite -- <command>`: the command with each part RTK has a filter
 * for turned into `rtk …`. It prints the rewrite and exits 0 (allow) or
 * 3 (ask, the default); 1 is no rewrite and 2 a deny rule, and both keep the
 * command as it is.
 */
function rtkRewrite(binary: string, command: string): string | null {
    const hit = rtkCacheGet(command);
    if (hit !== undefined) return hit;
    let out: string | null = null;
    try {
        out = parseRtkRewriteResult(command, rtkRewriteRunner(binary, command));
    } catch {
        out = null;
    }
    rtkCacheSet(command, out);
    return out;
}

async function rtkRewriteAsync(binary: string, command: string): Promise<string | null> {
    const hit = rtkCacheGet(command);
    if (hit !== undefined) return hit;
    const pending = rtkRewriteInFlight.get(command);
    if (pending) return pending;
    const p = (async () => {
        let out: string | null = null;
        try {
            const r = rtkRewriteAsyncRunner
                ? await rtkRewriteAsyncRunner(binary, command)
                : rtkRewriteRunner !== defaultSyncRunner
                  ? rtkRewriteRunner(binary, command)
                  : await defaultAsyncRunner(binary, command);
            out = parseRtkRewriteResult(command, r);
        } catch {
            out = null;
        }
        rtkCacheSet(command, out);
        return out;
    })().finally(() => {
        if (rtkRewriteInFlight.get(command) === p) rtkRewriteInFlight.delete(command);
    });
    rtkRewriteInFlight.set(command, p);
    return p;
}

/**
 * The command Bash runs: maybeApplyRtk's prefix for one simple invocation;
 * otherwise, in a bash shell, `rtk rewrite`'s version of it, after a shell
 * function that points the bare `rtk` it writes at Alma's binary. Unchanged
 * when RTK is off, remote, missing or has nothing for the command.
 *
 * Only a whole-command prefix (maybeApplyRtk) skips the result cleaner: a
 * rewrite may leave a part RTK does not filter, so its output is still
 * trimmed as usual.
 */
export function applyRtk(command: string): string {
    const simple = maybeApplyRtk(command);
    if (simple !== command) return simple;
    if (getWorkspaceHostId() !== null || !rtkEnabled()) return command;
    if (!command.trim() || command.length > RTK_REWRITE_MAX_CHARS) return command;
    if (getShellInfo().type !== 'bash') return command;
    const rtkDir = getRtkBinaryDir();
    if (!rtkDir) return command;
    const prefix = getRtkInvocationPrefix(rtkDir);
    if (!prefix) return command;
    const rewritten = rtkRewrite(rtkBinaryPath(rtkDir), command);
    return rewritten ? `${rtkFunctionPrelude(prefix)}${rewritten}` : command;
}

/**
 * Non-blocking `applyRtk` for async callers (`bash.ts`): runs `rtk rewrite` via
 * `execFile` with in-flight deduplication so compound commands never block the
 * Node event loop (rollback: `ALMA_SYNC_RTK_REWRITE=1`).
 */
export async function applyRtkAsync(command: string): Promise<string> {
    if (process.env.ALMA_SYNC_RTK_REWRITE === '1') return applyRtk(command);
    const simple = maybeApplyRtk(command);
    if (simple !== command) return simple;
    if (getWorkspaceHostId() !== null || !rtkEnabled()) return command;
    if (!command.trim() || command.length > RTK_REWRITE_MAX_CHARS) return command;
    if (getShellInfo().type !== 'bash') return command;
    const rtkDir = getRtkBinaryDir();
    if (!rtkDir) return command;
    const prefix = getRtkInvocationPrefix(rtkDir);
    if (!prefix) return command;
    const rewritten = await rtkRewriteAsync(rtkBinaryPath(rtkDir), command);
    return rewritten ? `${rtkFunctionPrelude(prefix)}${rewritten}` : command;
}

/** Defines `rtk` as Alma's binary for the rest of the command. */
export function rtkFunctionPrelude(prefix: string): string {
    return `rtk() { ${prefix}"$@"; }\n`;
}

/**
 * Check if a command was RTK-prefixed (used by toolResultCleaner to skip
 * redundant post-processing).
 */
export function isRtkPrefixed(command: string): boolean {
    if (getWorkspaceHostId() !== null) return false;
    const rtkDir = getRtkBinaryDir();
    if (!rtkDir) return false;
    const prefix = getRtkInvocationPrefix(rtkDir);
    if (!prefix) return false;
    const trimmed = command.trim();
    if (trimmed.startsWith(prefix)) return true;
    const word = firstInvocationWord(trimmed);
    return getShellInfo().type === 'bash' && !!word && trimmed.slice(word.index).startsWith(prefix);
}

/**
 * What a Go turn's native Bash needs to apply RTK itself
 * (go-bridge(turns): native_bash.go): the bash invocation prefix and the
 * tracking database. Null when RTK is off for this turn (remote workspace,
 * no binary, a non-bash shell); Go then never rewrites a command.
 */
export function rtkNativeConfig(): { prefix: string; dbPath: string; binary: string } | null {
    if (getWorkspaceHostId() !== null || !rtkEnabled()) return null;
    if (getShellInfo().type !== 'bash') return null;
    const rtkDir = getRtkBinaryDir();
    if (!rtkDir) return null;
    const prefix = getRtkInvocationPrefix(rtkDir);
    return prefix ? { prefix, dbPath: getRtkDbPath(), binary: rtkBinaryPath(rtkDir) } : null;
}
