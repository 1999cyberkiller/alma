import { spawn, type ChildProcessWithoutNullStreams } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { performance } from 'node:perf_hooks';
import { fileURLToPath } from 'node:url';
import { getWorkspaceRoot, getWorkspaceHostId } from './utils';
import { getShellInfo } from '../shellDetector';
import { buildRemoteShellArgs } from '../remote/remoteHostService';
import { notifyBackgroundTaskComplete } from '../services/backgroundTaskResume';
import { secretsService } from '../services/secretsService';
import { bindRunningCli, runningCliWrappers } from './runningCli';
import { registerForegroundPromoter } from './foregroundTaskPromotion';

let runningCliDirectory: string | null | undefined;
export function getRunningCliDirectory(): string | null {
    if (runningCliDirectory !== undefined) return runningCliDirectory;
    runningCliDirectory = null;
    const devSource = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'bin', 'alma');
    const resources = process.resourcesPath;
    const bundledSource = resources ? path.join(resources, 'cli', 'alma') : '';
    const bundledRuntime = resources ? path.join(resources, 'bun', process.platform === 'win32' ? 'bun.exe' : 'bun') : '';
    const packaged = Boolean(bundledSource && bundledRuntime && fs.existsSync(bundledSource) && fs.existsSync(bundledRuntime));
    const source = packaged ? bundledSource : devSource;
    if (!fs.existsSync(source)) return null;
    try {
        const directory = path.join(almaScratchDir(), `cli-${process.pid}`);
        fs.mkdirSync(directory, { recursive: true });
        const wrappers = runningCliWrappers(packaged ? bundledRuntime : process.execPath, source, !packaged);
        // `astra-app` is the installed command's name, `alma` the one the skills use.
        for (const name of ['alma', 'astra-app']) {
            fs.writeFileSync(path.join(directory, name), wrappers.posix, { mode: 0o700 });
            if (process.platform === 'win32') fs.writeFileSync(path.join(directory, `${name}.cmd`), wrappers.windows);
        }
        runningCliDirectory = directory;
    } catch (error) {
        console.warn('[Shell] Could not bind running Alma CLI:', error instanceof Error ? error.message : 'unknown error');
    }
    return runningCliDirectory;
}

/**
 * Detect common developer tool directories that might contain `node` and other CLIs.
 * In packaged Electron apps, process.env.PATH is minimal and fixPath() may fail silently,
 * so we proactively add well-known paths as a fallback.
 */
function getCommonDevToolDirs(): string[] {
    if (process.platform === 'win32') return [];

    const home = os.homedir();
    const dirs: string[] = [];

    // Homebrew (Apple Silicon + Intel)
    dirs.push('/opt/homebrew/bin', '/opt/homebrew/sbin');
    dirs.push('/usr/local/bin', '/usr/local/sbin');

    // nvm: detect the default or current node version
    const nvmDir = process.env.NVM_DIR || path.join(home, '.nvm');
    try {
        const versionsDir = path.join(nvmDir, 'versions', 'node');
        if (fs.existsSync(versionsDir)) {
            // Try to read the default alias to find the preferred version
            let targetPrefix: string | undefined;
            try {
                const alias = fs.readFileSync(path.join(nvmDir, 'alias', 'default'), 'utf8').trim();
                // alias could be "20", "lts/*", "v20.11.0", etc. — use numeric prefix for matching
                const numMatch = alias.match(/(\d+)/);
                if (numMatch) targetPrefix = `v${numMatch[1]}`;
            } catch {
                // no default alias
            }

            const versions = fs
                .readdirSync(versionsDir)
                .filter(v => v.startsWith('v'))
                .sort();
            if (versions.length > 0) {
                let chosen: string | undefined;
                if (targetPrefix) {
                    // Find latest version matching the alias prefix (e.g. v20 → v20.19.0)
                    chosen = versions.filter(v => v.startsWith(targetPrefix!)).pop();
                }
                // Fall back to latest installed version
                if (!chosen) chosen = versions[versions.length - 1];
                dirs.push(path.join(versionsDir, chosen, 'bin'));
            }
        }
    } catch {
        // nvm not installed or unreadable
    }

    // fnm
    dirs.push(
        path.join(home, 'Library', 'Application Support', 'fnm', 'aliases', 'default', 'bin'),
        path.join(home, '.local', 'share', 'fnm', 'aliases', 'default', 'bin')
    );

    // volta
    dirs.push(path.join(home, '.volta', 'bin'));

    // asdf
    dirs.push(path.join(home, '.asdf', 'shims'));

    // mise (formerly rtx)
    dirs.push(path.join(home, '.local', 'share', 'mise', 'shims'));

    // proto
    dirs.push(path.join(home, '.proto', 'shims'), path.join(home, '.proto', 'bin'));

    // cargo / rust
    dirs.push(path.join(home, '.cargo', 'bin'));

    // go
    dirs.push(path.join(home, 'go', 'bin'), '/usr/local/go/bin');

    return dirs;
}

// Ensure alma CLI and common dev tools are in PATH
export function getEnhancedEnv(extra?: Record<string, string>): NodeJS.ProcessEnv {
    const isWin = process.platform === 'win32';
    const sep = isWin ? ';' : ':';

    // Directories where alma CLI might live
    const almaDirs = isWin
        ? [path.join(process.env.LOCALAPPDATA || path.join(os.homedir(), 'AppData', 'Local'), 'Astra', 'bin')]
        : [
              path.join(os.homedir(), '.local', 'bin'), // installed wrapper
              '/usr/local/bin', // symlink (common on macOS)
          ];

    // Also add the alma bin dir from the running app (dev mode or packaged)
    const appBinDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..', 'bin');

    // Common developer tool directories (homebrew, nvm, volta, fnm, etc.)
    const devToolDirs = getCommonDevToolDirs();

    const envPath = process.env.PATH || '';
    const currentCli = getRunningCliDirectory();
    const dirsToAdd = [...(currentCli ? [currentCli] : []), ...almaDirs, appBinDir, ...devToolDirs].filter(d => !envPath.split(sep).includes(d));
    const enhancedPath = dirsToAdd.length > 0 ? `${dirsToAdd.join(sep)}${sep}${envPath}` : envPath;
    // Point children at a temp dir Alma owns and sweeps.
    //
    // Children were inheriting whatever temp dir Alma happened to have, which
    // on macOS means each one decides for itself where to write — and a
    // Python child with no usable TMPDIR falls back to its cwd. Naming the
    // directory here means every child's scratch lands in one place that can
    // be cleaned up, whichever runtime misbehaves.
    const scratch = almaScratchDir();
    sweepScratchOnce(scratch);

    const baseEnv: NodeJS.ProcessEnv = { ...process.env };
    // Drop Alma's macOS LaunchServices bundle id so Bash child processes
    // (osascript, scripts, etc.) do not register as extra Alma Dock icons.
    delete baseEnv.__CFBundleIdentifier;

    return {
        ...baseEnv,
        PATH: enhancedPath,
        TMPDIR: scratch,
        TMP: scratch,
        TEMP: scratch,
        // Pass API port to alma CLI so it can find the server
        ...(process.env.API_SERVER_PORT ? { ALMA_API_URL: `http://localhost:${process.env.API_SERVER_PORT}` } : {}),
        ...extra,
    };
}

/**
 * A scratch directory Alma owns, for children that need somewhere to write.
 *
 * The point is ownership: anything under here can be swept, and nothing under
 * here is the user's. It exists because a child process's droppings have to
 * land SOMEWHERE, and the two places they must never land are the user's home
 * directory and their workspace.
 */
export function almaScratchDir(): string {
    const base = process.env.ALMA_USER_DATA_DIR || path.join(os.homedir(), '.config', 'astra-app');
    const dir = path.join(base, 'scratch');
    try {
        fs.mkdirSync(dir, { recursive: true });
        return dir;
    } catch {
        return os.tmpdir();
    }
}

/**
 * Sweep scratch entries older than a week, once per app run.
 *
 * Cheap insurance: children die in ways that skip their own cleanup, and a
 * directory nobody ever empties is how 204 stale bundles accumulate.
 */
let sweptScratch = false;
function sweepScratchOnce(dir: string): void {
    if (sweptScratch) return;
    sweptScratch = true;
    const weekAgo = Date.now() - 7 * 24 * 60 * 60 * 1000;
    try {
        for (const entry of fs.readdirSync(dir)) {
            const full = path.join(dir, entry);
            try {
                if (fs.statSync(full).mtimeMs < weekAgo) fs.rmSync(full, { recursive: true, force: true });
            } catch {
                /* one stubborn entry must not stop the sweep */
            }
        }
    } catch {
        /* the sweep is housekeeping — never let it break a shell launch */
    }
}

/**
 * Resolve a guaranteed-existing working directory for spawned shells.
 *
 * On Windows, `child_process.spawn` reports a MISLEADING `spawn <shell> ENOENT`
 * when the `cwd` doesn't exist (the error names the executable, not the missing
 * directory) — this is the "bash unusable" symptom Windows users hit. Ensure the
 * workspace dir exists (create it), and fall back to a directory Alma owns if
 * that fails, so the real shell can always start.
 *
 * NOT the home directory, which this used to use. A child's cwd is where its
 * relative paths and its temp files go — and a Python child that cannot find a
 * writable temp dir falls back to `os.getcwd()`, which is how a user ended up
 * with 204 stale `~/tmpXXXXXXXX` directories in the one place macOS never
 * garbage-collects and Time Machine and iCloud both replicate.
 */
function resolveSpawnCwd(): string {
    const cwd = getWorkspaceRoot();
    try {
        if (fs.existsSync(cwd)) return cwd;
        fs.mkdirSync(cwd, { recursive: true });
        if (fs.existsSync(cwd)) return cwd;
    } catch (error) {
        console.warn(`[shellManager] Workspace cwd "${cwd}" is missing and could not be created:`, error instanceof Error ? error.message : error);
    }
    const fallback = almaScratchDir();
    console.warn(`[shellManager] Workspace cwd unavailable; falling back to Alma's scratch dir: ${fallback}`);
    return fallback;
}

/**
 * Set once a login-shell probe has hung: later tool shells skip `-l`.
 * Discord (Lifesign): Bash wedged until SIGTERM for every command, even
 * /bin/echo hello, while the terminal panel worked — the command never ran
 * because the login profile (`-l -c`) never returned.
 */
let loginProfileHung = false;

/** Test hook. */
export function _resetLoginProfileHung(): void {
    loginProfileHung = false;
}

/**
 * After a command produced no output at all and was killed, check whether the
 * login profile alone hangs (`$SHELL -l -c 'exit 0'`). Resolves true — and
 * switches later commands to a non-login shell — when it does.
 */
export function probeLoginProfile(timeoutMs = 8_000): Promise<boolean> {
    const shellInfo = getShellInfo();
    if (loginProfileHung || getWorkspaceHostId() || !shellInfo.args.includes('-l')) return Promise.resolve(false);
    return new Promise(resolve => {
        let done = false;
        const child = spawn(shellInfo.path, ['-l', '-c', 'exit 0'], {
            cwd: resolveSpawnCwd(),
            env: { ...getEnhancedEnv(), CI: '1', DEBIAN_FRONTEND: 'noninteractive' },
            stdio: 'ignore',
            windowsHide: true,
            detached: SPAWN_DETACHED,
        });
        const finish = (hung: boolean) => {
            if (done) return;
            done = true;
            clearTimeout(timer);
            if (hung) {
                loginProfileHung = true;
                killTree(child, 'SIGKILL');
                console.warn(`[shellManager] ${shellInfo.path} -l hangs in the login profile; tool shells now run without -l`);
            }
            resolve(hung);
        };
        const timer = setTimeout(() => finish(true), timeoutMs);
        child.on('exit', () => finish(false));
        child.on('error', () => finish(false));
    });
}

/**
 * Resolve what to spawn for a tool shell command. Local workspaces run the
 * user's shell directly (unchanged behavior). Remote workspaces spawn the
 * system `ssh` binary with the command wrapped to run on the host — the child
 * is still a LOCAL process, so every downstream mechanism (streaming, kill
 * trees, timeouts, background promotion) works identically for both.
 */
function buildShellSpawn(
    command: string,
    extraEnv?: Record<string, string>
): { file: string; args: string[]; cwd: string; env: NodeJS.ProcessEnv; label: string } {
    const hostId = getWorkspaceHostId();
    if (hostId) {
        const remote = buildRemoteShellArgs(hostId, getWorkspaceRoot(), command);
        // ALMA_* env extras are deliberately NOT forwarded: they exist to let the
        // alma CLI call back into the app, and that CLI does not exist on the host.
        return { file: remote.file, args: remote.args, cwd: almaScratchDir(), env: process.env, label: `ssh (remote workspace)` };
    }
    const shellInfo = getShellInfo();
    // A login profile that hangs wedges every command, /bin/echo included;
    // once probeLoginProfile has seen that, run without it (PATH comes from
    // getEnhancedEnv either way).
    const shellArgs = loginProfileHung ? shellInfo.args.filter(a => a !== '-l') : shellInfo.args;
    return {
        file: shellInfo.path,
        args: [...shellArgs, bindRunningCli(command, getRunningCliDirectory(), shellInfo.type)],
        cwd: resolveSpawnCwd(),
        env: {
            // User-stored secrets, decrypted here in the main process only.
            // LOCAL shells only — the remote branch above deliberately
            // forwards nothing. Output is redacted before the model sees it
            // (see redactChunk), so injection, not retrieval, is the one way
            // agents consume secrets.
            ...secretsService.getEnvSecrets(),
            ...getEnhancedEnv(extraEnv),
            // Signal non-interactive mode to well-behaved CLIs
            CI: '1',
            DEBIAN_FRONTEND: 'noninteractive',
        },
        label: `${shellInfo.path} (type: ${shellInfo.type})`,
    };
}

/**
 * Per-stream shell buffer. Deliberately much larger than what any single tool
 * result hands the model (see outputBudget.ts): BashOutput pages through this
 * buffer for a long-running job, so history is worth keeping even though the
 * model never reads all of it at once.
 */
export const OUTPUT_LIMIT = 200_000;

/**
 * Every byte of shell output passes through here before it is accumulated or
 * streamed: stored secret values must never reach the model's context, the
 * DB or the UI (`echo $TOKEN`, verbose curl, .env dumps…).
 */
function redactChunk(chunk: Buffer | string): string {
    try {
        return secretsService.redactSecretValues(chunk.toString());
    } catch {
        return chunk.toString();
    }
}
const backgroundShells = new Map<string, BackgroundShell>();

export type BackgroundShellMeta = {
    id: string;
    command: string;
    description?: string;
    startTime: number;
};

export function listBackgroundShells(): BackgroundShellMeta[] {
    return Array.from(backgroundShells.values()).map(s => ({
        id: s.id,
        command: s.command,
        description: s.description,
        startTime: s.startTime,
    }));
}

/**
 * Background shells a thread started that are still running. Their exit
 * resumes the thread, so `alma thread wait` counts the thread as busy.
 */
export function countRunningBackgroundShells(threadId: string): number {
    let n = 0;
    for (const s of backgroundShells.values()) if (s.originThreadId === threadId && s.endTime === undefined) n++;
    for (const owner of goBackgroundShells.values()) if (owner === threadId) n++;
    return n;
}

/** Running background shells the Go server's native Bash owns: shell id -> thread id. */
const goBackgroundShells = new Map<string, string>();

/** go-bridge(turns): native_bash.go's "shell-start" / "shell-end". */
export function trackGoBackgroundShell(id: string, threadId: string, running: boolean): void {
    if (!id) return;
    if (running && threadId) goBackgroundShells.set(id, threadId);
    else goBackgroundShells.delete(id);
}

/**
 * go-bridge(turns): the background shells a Go turn's native Bash started
 * live in the Go server (native_bash.go), not here. A later Node turn — the
 * background resume (flushBgResume) above all — must still read and kill
 * them: before, BashOutput answered "not found" for the very task whose
 * completion woke the thread, and the model ran the command again
 * (X: @JonahFu). Go answers on /__alma_go/bash/shell (shell_node.go).
 */
let goShells: { base: string; secret: string } | null = null;

export function useGoShells(base: string, secret: string): void {
    goShells = base && secret ? { base: base.replace(/\/+$/, ''), secret } : null;
}

async function goShellCall<T>(body: Record<string, unknown>, timeoutMs: number, abortSignal?: AbortSignal): Promise<T | undefined> {
    if (!goShells) return undefined;
    const deadline = AbortSignal.timeout(timeoutMs);
    const signal = abortSignal ? AbortSignal.any([abortSignal, deadline]) : deadline;
    try {
        const res = await fetch(`${goShells.base}/__alma_go/bash/shell`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-Alma-Go-Secret': goShells.secret },
            body: JSON.stringify(body),
            signal,
        });
        if (!res.ok) return undefined;
        return (await res.json()) as T;
    } catch (error) {
        // A cancelled turn stops the read as a local wait would; anything else
        // (Go gone, a timeout) is "not here".
        if (abortSignal?.aborted) throw abortSignal.reason ?? error;
        return undefined;
    }
}

/** waitForShellSnapshot for a shell Go started; undefined when Go has none by that id. */
export async function readGoShell(id: string, timeoutMs: number, abortSignal?: AbortSignal): Promise<BackgroundShellSnapshot | undefined> {
    abortSignal?.throwIfAborted();
    const res = await goShellCall<{ found?: boolean; shell?: BackgroundShellSnapshot }>({ op: 'output', id, waitMs: timeoutMs }, timeoutMs + 10_000, abortSignal);
    return res?.found && res.shell ? res.shell : undefined;
}

/** killShell for a shell Go started; undefined when Go has none by that id. */
export async function killGoShell(id: string): Promise<{ killed: boolean; signal?: NodeJS.Signals } | undefined> {
    const res = await goShellCall<{ found?: boolean; killed?: boolean; signal?: NodeJS.Signals | null }>({ op: 'kill', id }, 10_000);
    if (!res?.found) return undefined;
    return { killed: res.killed === true, signal: res.signal ?? undefined };
}

export type BackgroundShellSnapshot = {
    id: string;
    command: string;
    description?: string;
    stdout: string;
    stderr: string;
    stdoutTruncated: boolean;
    stderrTruncated: boolean;
    running: boolean;
    exitCode?: number;
    signal?: NodeJS.Signals;
    startedAt: string;
    finishedAt?: string;
    timedOut: boolean;
};

type BackgroundShell = {
    id: string;
    command: string;
    description?: string;
    process: ChildProcessWithoutNullStreams;
    stdout: string;
    stderr: string;
    stdoutTruncated: boolean;
    stderrTruncated: boolean;
    startTime: number;
    endTime?: number;
    exitCode?: number;
    signal?: NodeJS.Signals;
    timedOut: boolean;
    timeoutHandle?: NodeJS.Timeout;
    forceKillHandle?: NodeJS.Timeout;
    /** Thread that launched this shell — set so its completion can resume that turn. */
    originThreadId?: string;
    /** Output lengths at the model's last BashOutput read (read watermark). */
    readStdoutLen?: number;
    readStderrLen?: number;
    /** Set when killShell() has already sent a signal — the next call escalates. */
    killRequestedAt?: number;
};

const appendWithLimit = (text: string, chunk: string): { value: string; truncated: boolean } => {
    const combined = `${text}${chunk}`;
    if (combined.length <= OUTPUT_LIMIT) {
        return { value: combined, truncated: false };
    }
    return { value: combined.slice(combined.length - OUTPUT_LIMIT), truncated: true };
};

const finalizeShell = (shell: BackgroundShell, exitCode: number | null, signal: NodeJS.Signals | null) => {
    shell.exitCode = exitCode ?? undefined;
    shell.signal = signal ?? undefined;
    shell.endTime = Date.now();
    if (shell.timeoutHandle) {
        clearTimeout(shell.timeoutHandle);
        shell.timeoutHandle = undefined;
    }
    if (shell.forceKillHandle) {
        clearTimeout(shell.forceKillHandle);
        shell.forceKillHandle = undefined;
    }
    // If this shell was launched by a thread, signal completion so a turn that
    // already ended can be resumed to consume the output (background-task resume).
    // A shell the model killed itself (KillShell) was deliberately abandoned in
    // that turn — its exit is not news, and resuming would only wake an idle
    // thread to inspect a process it already gave up on.
    if (shell.originThreadId && shell.killRequestedAt !== undefined) {
        console.log(`[BGResume] not resuming for explicitly killed shell ${shell.id}`);
    } else if (shell.originThreadId) {
        const ok = exitCode === 0 && !signal && !shell.timedOut;
        const tail = (shell.stdout || shell.stderr || '').trim().slice(-200);
        // The model may have polled BashOutput an instant before exit and seen
        // everything the task will ever print — tell the resume bridge, so a
        // successful completion with nothing new doesn't wake the thread.
        const fullyRead = shell.readStdoutLen === shell.stdout.length && shell.readStderrLen === shell.stderr.length;
        notifyBackgroundTaskComplete({
            threadId: shell.originThreadId,
            kind: 'shell',
            id: shell.id,
            label: shell.command.slice(0, 80),
            ok,
            summary: tail || undefined,
            fullyRead,
            killed: Boolean(signal) || shell.timedOut === true,
        });
    }
};

/**
 * Record that the model has read this shell's output up to its CURRENT length
 * (BashOutput call). Used by finalizeShell to decide whether the eventual
 * completion still carries unseen output.
 */
export function markShellOutputRead(id: string): void {
    const shell = backgroundShells.get(id);
    if (!shell) return;
    shell.readStdoutLen = shell.stdout.length;
    shell.readStderrLen = shell.stderr.length;
}

const toSnapshot = (shell: BackgroundShell): BackgroundShellSnapshot => ({
    id: shell.id,
    command: shell.command,
    description: shell.description,
    stdout: shell.stdout,
    stderr: shell.stderr,
    stdoutTruncated: shell.stdoutTruncated,
    stderrTruncated: shell.stderrTruncated,
    running: shell.endTime === undefined,
    exitCode: shell.exitCode,
    signal: shell.signal,
    startedAt: new Date(shell.startTime).toISOString(),
    finishedAt: shell.endTime ? new Date(shell.endTime).toISOString() : undefined,
    timedOut: shell.timedOut,
});

export type RunResult = {
    stdout: string;
    stderr: string;
    exitCode: number;
    durationMs: number;
    timedOut: boolean;
};

export type PromotedResult = {
    promoted: true;
    promotedBySteer?: boolean;
    snapshot: BackgroundShellSnapshot;
};

export type StreamCallback = (chunk: { stdout?: string; stderr?: string }) => void;

export interface RunCommandOptions {
    env?: Record<string, string>;
    /** Auto-promote to background shell after this many ms. Undefined = no auto-promotion. */
    autoPromoteMs?: number;
    /** Thread that launched the command — propagated to the shell if it auto-promotes to background. */
    originThreadId?: string;
    /** Top-level thread id for immediate background promotion when a mid-turn steering message arrives. */
    steerThreadId?: string;
    /**
     * Abort = the caller is gone (generation stopped, or the run_script sandbox
     * that requested this command hit its timeout and was killed). Kills the
     * whole process tree — otherwise the command keeps running orphaned in the
     * main process and its side effects land after the UI reported failure.
     */
    abortSignal?: AbortSignal;
    /**
     * When the command auto-promotes to a background shell, do NOT carry the
     * remaining foreground timeout over. Set when the caller's timeout was a
     * default rather than an explicit request — a promoted command is
     * long-running by definition, and inheriting the default deadline killed
     * (or on Windows: mislabelled) legitimate long tasks at ~120s.
     */
    dropTimeoutOnPromote?: boolean;
    /** Total run time (from the start, not the promotion) a promoted command gets when its own deadline is dropped. */
    promotedMaxMs?: number;
    /**
     * Disable the 90s no-output stall guard.
     *
     * The guard was written to catch a command blocked on an interactive
     * prompt, but stdin is closed the moment the shell spawns, so such a prompt
     * already gets EOF and fails fast. What "no output for 90s" actually
     * describes now is quiet work — a long solver, a sleep, a compile with
     * quiet flags — and killing that reports `Process killed: no output for
     * 90s (likely waiting for interactive input)`, which is both wrong and
     * unactionable. The guard stays as a last-resort bound for commands nobody
     * bounded; when the caller named a deadline, that deadline is the bound and
     * the guard must not undercut it.
     */
    disableStallGuard?: boolean;
}

/**
 * Shells are spawned detached on POSIX so they lead their own process group.
 * Without this they share Alma's PGID, and a bare child.kill() signals only the
 * shell itself — grandchildren (sleep, servers, deploy steps) survive and keep
 * producing side effects after a timeout/abort (the run_script leak family).
 */
const SPAWN_DETACHED = process.platform !== 'win32';

/** Kill a spawned shell and its ENTIRE process tree. */
function killTree(child: import('child_process').ChildProcess, signal: NodeJS.Signals): void {
    if (process.platform === 'win32') {
        // Windows has no graceful cross-tree signal: child.kill() terminates only
        // the direct child (the shell). Its exit then fires 'close' → finalizeShell
        // CANCELS the queued SIGKILL escalation — while the shell's grandchildren
        // keep running (user report, 0.4.13: a 150s task "killed" at its timeout
        // ran to completion and wrote its DONE marker). taskkill /T /F is the only
        // call that actually stops the tree, so BOTH passes use it.
        if (child.pid) {
            try {
                spawn('taskkill', ['/pid', String(child.pid), '/T', '/F'], { windowsHide: true });
                return;
            } catch {
                /* fall through to child.kill */
            }
        }
        try {
            child.kill(signal);
        } catch {
            /* already dead */
        }
        return;
    }
    try {
        if (SPAWN_DETACHED && child.pid) {
            process.kill(-child.pid, signal);
        } else {
            child.kill(signal);
        }
    } catch (err) {
        console.warn(`[shellManager] group ${signal} for pid ${child.pid} failed (${err instanceof Error ? err.message : err}) — falling back to direct kill`);
        try {
            child.kill(signal);
        } catch {
            /* already dead */
        }
    }
}

// Track active foreground processes so they can be killed on generation stop,
// with the thread that ran each one (undefined when it isn't known).
const activeForegroundProcesses = new Map<import('child_process').ChildProcess, string | undefined>();

/**
 * Kill the active foreground bash processes (called when generation is stopped).
 * Given a thread, only that thread's commands and those of no known thread:
 * stopping one conversation must not kill the commands another is running —
 * the main conversation stopping a background run used to kill its own
 * `alma personal stop` and every other run's command with it.
 */
export function killAllForegroundProcesses(threadId?: string): void {
    for (const [child, owner] of activeForegroundProcesses) {
        if (threadId && owner && owner !== threadId) continue;
        activeForegroundProcesses.delete(child);
        try {
            killTree(child, 'SIGTERM');
            setTimeout(() => {
                killTree(child, 'SIGKILL');
            }, 3000);
        } catch {
            /* already dead */
        }
    }
}

/**
 * Register an already-running child process as a background shell.
 * Used when auto-promoting a foreground command that exceeded the promotion threshold.
 */
function registerAsBackground(
    child: ChildProcessWithoutNullStreams,
    command: string,
    startWallTime: number,
    accStdout: string,
    accStderr: string,
    remainingTimeoutMs?: number,
    originThreadId?: string
): BackgroundShellSnapshot {
    const shell: BackgroundShell = {
        id: randomUUID(),
        command,
        description: `[auto-promoted to background after ${Math.round((Date.now() - startWallTime) / 1000)}s]`,
        process: child,
        stdout: accStdout,
        stderr: accStderr,
        stdoutTruncated: accStdout.length >= OUTPUT_LIMIT,
        stderrTruncated: accStderr.length >= OUTPUT_LIMIT,
        startTime: startWallTime,
        timedOut: false,
        originThreadId,
    };

    child.stdout?.on('data', (chunk: Buffer | string) => {
        const { value, truncated } = appendWithLimit(shell.stdout, redactChunk(chunk));
        shell.stdout = value;
        shell.stdoutTruncated ||= truncated;
    });
    child.stderr?.on('data', (chunk: Buffer | string) => {
        const { value, truncated } = appendWithLimit(shell.stderr, redactChunk(chunk));
        shell.stderr = value;
        shell.stderrTruncated ||= truncated;
    });

    child.on('error', (error: Error) => {
        shell.stderr = `${shell.stderr}\n${error.message}`;
    });

    child.on('close', (code: number | null, signal: NodeJS.Signals | null) => {
        finalizeShell(shell, code, signal);
    });

    if (remainingTimeoutMs && remainingTimeoutMs > 0) {
        shell.timeoutHandle = setTimeout(() => {
            shell.timedOut = true;
            killTree(child, 'SIGTERM');
            shell.forceKillHandle = setTimeout(() => {
                killTree(child, 'SIGKILL');
            }, 5_000);
        }, remainingTimeoutMs);
    }

    backgroundShells.set(shell.id, shell);
    return toSnapshot(shell);
}

export async function runForegroundCommand(
    command: string,
    timeoutMs: number,
    onStream?: StreamCallback,
    options?: RunCommandOptions
): Promise<RunResult | PromotedResult> {
    const start = performance.now();
    const startWallTime = Date.now();
    const spawnPlan = buildShellSpawn(command, options?.env);

    const child = spawn(spawnPlan.file, spawnPlan.args, {
        cwd: spawnPlan.cwd,
        env: spawnPlan.env,
        stdio: ['pipe', 'pipe', 'pipe'],
        windowsHide: true,
        // Own process group so timeout/abort can kill the WHOLE tree (see killTree).
        detached: SPAWN_DETACHED,
    });
    // Immediately close stdin so interactive prompts get EOF and fail fast
    child.stdin?.end();
    activeForegroundProcesses.set(child, options?.env?.ALMA_THREAD_ID || options?.originThreadId || undefined);
    const stdoutChunks: string[] = [];
    const stderrChunks: string[] = [];
    let timedOut = false;
    let stalled = false;
    let aborted = false;
    let streamingStopped = false;
    let forceKillTimeout: NodeJS.Timeout | undefined;
    const timeoutHandle = timeoutMs
        ? setTimeout(() => {
              timedOut = true;
              killTree(child, 'SIGTERM');
              forceKillTimeout = setTimeout(() => {
                  killTree(child, 'SIGKILL');
              }, 5_000);
          }, timeoutMs)
        : undefined;

    // Stall detection: kill if no output for 90s (likely waiting for interactive input)
    const STALL_TIMEOUT_MS = 90_000;
    let lastOutputTime = Date.now();
    const stallCheck = setInterval(() => {
        if (options?.disableStallGuard) return;
        if (Date.now() - lastOutputTime > STALL_TIMEOUT_MS) {
            stalled = true;
            killTree(child, 'SIGTERM');
            forceKillTimeout = setTimeout(() => {
                killTree(child, 'SIGKILL');
            }, 5_000);
            clearInterval(stallCheck);
        }
    }, 10_000);

    // Abort: the caller vanished (Stop pressed, or the run_script sandbox that
    // issued this command was killed at its timeout). Kill the tree NOW — the
    // result no longer matters, but the side effects must stop.
    const abortSignal = options?.abortSignal;
    const onAbort = () => {
        if (aborted) return;
        aborted = true;
        killTree(child, 'SIGTERM');
        forceKillTimeout = setTimeout(() => {
            killTree(child, 'SIGKILL');
        }, 5_000);
    };
    if (abortSignal?.aborted) onAbort();
    else abortSignal?.addEventListener('abort', onAbort, { once: true });

    return new Promise<RunResult | PromotedResult>((resolve, reject) => {
        let settled = false;
        let exitGraceTimeout: NodeJS.Timeout | undefined;
        let unregisterSteer: (() => void) | undefined;
        const cleanup = () => {
            unregisterSteer?.();
            unregisterSteer = undefined;
            activeForegroundProcesses.delete(child);
            clearInterval(stallCheck);
            abortSignal?.removeEventListener('abort', onAbort);
            clearTimeout(timeoutHandle);
            clearTimeout(forceKillTimeout);
            clearTimeout(exitGraceTimeout);
            clearTimeout(autoPromoteTimeout);
        };
        const doResolve = (code: number | null) => {
            if (settled) return;
            settled = true;
            cleanup();

            // Destroy stdio streams to ensure no lingering fd references
            // (e.g. from background processes started by shell init scripts)
            child.stdout?.destroy();
            child.stderr?.destroy();

            let stderr = stderrChunks.join('');
            const silentKill = (stalled || timedOut) && stdoutChunks.length === 0 && stderrChunks.length === 0;
            if (stalled) {
                stderr += '\n[alma] Process killed: no output for 90s (likely waiting for interactive input that cannot be provided)';
            }
            if (aborted) {
                stderr += '\n[alma] Process killed: the caller aborted (generation stopped or the requesting sandbox timed out)';
            }

            const finish = (note: string) =>
                resolve({
                    stdout: stdoutChunks.join(''),
                    stderr: stderr + note,
                    exitCode: code ?? (timedOut ? 124 : stalled || aborted ? 125 : 1),
                    durationMs: Math.round(performance.now() - start),
                    timedOut: timedOut || stalled || aborted,
                });
            if (!silentKill) return finish('');
            void probeLoginProfile().then(hung =>
                finish(
                    hung
                        ? `\n[alma] Your shell's login profile hangs (${spawnPlan.file} -l -c 'exit 0' never returned), so no command could start. Later commands run without it — retry this one.`
                        : ''
                )
            );
        };

        const promoteToBackground = (bySteer: boolean): boolean => {
            if (settled) return false;
            // A kill is already in flight — let the exit path resolve; promoting
            // a process we just signalled would resurrect it as "running".
            if (aborted || timedOut || stalled) return false;
            settled = true;
            streamingStopped = true;

            // Clean up foreground resources but do NOT kill the process
            cleanup();

            const accStdout = stdoutChunks.join('');
            const accStderr = stderrChunks.join('');
            const elapsed = performance.now() - start;
            const remainingTimeout = options?.dropTimeoutOnPromote
                ? options.promotedMaxMs
                    ? Math.max(1, options.promotedMaxMs - elapsed)
                    : undefined
                : timeoutMs
                  ? Math.max(0, timeoutMs - elapsed)
                  : undefined;

            console.log(
                `[shellManager] ${bySteer ? 'Steer-promoting' : 'Auto-promoting'} command to background after ${Math.round(elapsed)}ms: ${command.substring(0, 100)}`
            );

            const snapshot = registerAsBackground(child, command, startWallTime, accStdout, accStderr, remainingTimeout, options?.originThreadId);
            resolve({ promoted: true, promotedBySteer: bySteer, snapshot });
            return true;
        };

        // Auto-promotion: if the command runs longer than autoPromoteMs,
        // move it to a background shell instead of blocking the AI.
        const autoPromoteTimeout = options?.autoPromoteMs
            ? setTimeout(() => {
                  promoteToBackground(false);
              }, options.autoPromoteMs)
            : undefined;

        if (options?.steerThreadId) {
            unregisterSteer = registerForegroundPromoter(options.steerThreadId, `Bash:${randomUUID()}`, reason =>
                reason === 'steer' ? promoteToBackground(true) : false
            );
        }
        child.stdout?.on('data', chunk => {
            lastOutputTime = Date.now();
            const text = redactChunk(chunk);
            stdoutChunks.push(text);
            if (!streamingStopped) onStream?.({ stdout: text });
        });
        child.stderr?.on('data', chunk => {
            lastOutputTime = Date.now();
            const text = redactChunk(chunk);
            stderrChunks.push(text);
            if (!streamingStopped) onStream?.({ stderr: text });
        });
        child.on('error', error => {
            if (settled) return;
            settled = true;
            cleanup();
            // Annotate spawn failures with the shell + cwd — on Windows a missing
            // cwd surfaces as a misleading "spawn <shell> ENOENT" against the shell.
            const annotated =
                (error as NodeJS.ErrnoException).code === 'ENOENT'
                    ? new Error(`Failed to start shell "${spawnPlan.label}" (cwd: ${spawnPlan.cwd}): ${error.message}`)
                    : error;
            reject(annotated);
        });
        // The 'close' event fires when all stdio streams are closed.
        // This is the ideal resolution point since all output has been collected.
        child.on('close', (code: number | null) => {
            doResolve(code);
        });
        // The 'exit' event fires when the process exits, but stdio streams
        // may still be open (e.g. if background processes started by shell
        // init scripts inherited the file descriptors). Use a grace period
        // to let 'close' fire naturally, then force-resolve to avoid hanging.
        child.on('exit', (code: number | null) => {
            if (settled) return;
            exitGraceTimeout = setTimeout(() => {
                if (!settled) {
                    console.warn(
                        '[shellManager] Process exited but "close" event did not fire within grace period — force-resolving (likely background process holding stdio fds)'
                    );
                    doResolve(code);
                }
            }, 2_000);
        });
    });
}

export async function startBackgroundCommand(
    command: string,
    description?: string,
    timeoutMs?: number,
    originThreadId?: string,
    extraEnv?: Record<string, string>
): Promise<BackgroundShellSnapshot> {
    const spawnPlan = buildShellSpawn(command, extraEnv);

    const child = spawn(spawnPlan.file, spawnPlan.args, {
        cwd: spawnPlan.cwd,
        env: spawnPlan.env,
        stdio: ['pipe', 'pipe', 'pipe'],
        windowsHide: true,
        // Own process group so KillShell/timeout can kill the WHOLE tree (see killTree).
        detached: SPAWN_DETACHED,
    });
    // Immediately close stdin so interactive prompts get EOF and fail fast
    child.stdin?.end();
    const shell: BackgroundShell = {
        id: randomUUID(),
        command,
        description,
        process: child,
        stdout: '',
        stderr: '',
        stdoutTruncated: false,
        stderrTruncated: false,
        startTime: Date.now(),
        timedOut: false,
        originThreadId,
    };

    child.stdout?.setEncoding('utf8');
    child.stdout?.on('data', (chunk: Buffer | string) => {
        const { value, truncated } = appendWithLimit(shell.stdout, redactChunk(chunk));
        shell.stdout = value;
        shell.stdoutTruncated ||= truncated;
    });
    child.stderr?.setEncoding('utf8');
    child.stderr?.on('data', (chunk: Buffer | string) => {
        const { value, truncated } = appendWithLimit(shell.stderr, redactChunk(chunk));
        shell.stderr = value;
        shell.stderrTruncated ||= truncated;
    });

    child.on('error', (error: Error) => {
        shell.stderr = `${shell.stderr}\n${error.message}`;
    });

    child.on('close', (code: number | null, signal: NodeJS.Signals | null) => {
        finalizeShell(shell, code, signal);
    });

    if (timeoutMs) {
        shell.timeoutHandle = setTimeout(() => {
            shell.timedOut = true;
            killTree(child, 'SIGTERM');
            shell.forceKillHandle = setTimeout(() => {
                killTree(child, 'SIGKILL');
            }, 5_000);
        }, timeoutMs);
    }

    backgroundShells.set(shell.id, shell);
    return toSnapshot(shell);
}

export function getShellSnapshot(id: string): BackgroundShellSnapshot | undefined {
    const shell = backgroundShells.get(id);
    if (!shell) return undefined;
    return toSnapshot(shell);
}

/** Wait for this shell's actual close, not for another model round to poll it.
 * A read deadline or cancelled turn only stops observation; the background
 * process remains owned by its originating thread until explicitly killed.
 */
export async function waitForShellSnapshot(id: string, timeoutMs: number, abortSignal?: AbortSignal): Promise<BackgroundShellSnapshot | undefined> {
    if (!Number.isSafeInteger(timeoutMs) || timeoutMs < 0 || timeoutMs > 60_000) {
        throw new Error('Shell output wait must be between 0 and 60000 milliseconds');
    }
    abortSignal?.throwIfAborted();
    const shell = backgroundShells.get(id);
    if (!shell || shell.endTime !== undefined || timeoutMs === 0) return shell ? toSnapshot(shell) : undefined;
    return new Promise((resolve, reject) => {
        const cleanup = () => {
            clearTimeout(timer);
            shell.process.removeListener('close', onClose);
            abortSignal?.removeEventListener('abort', onAbort);
        };
        const onClose = () => {
            cleanup();
            resolve(toSnapshot(shell));
        };
        const onAbort = () => {
            cleanup();
            reject(abortSignal?.reason ?? new DOMException('Shell output wait cancelled', 'AbortError'));
        };
        const timer = setTimeout(onClose, timeoutMs);
        shell.process.once('close', onClose);
        abortSignal?.addEventListener('abort', onAbort, { once: true });
        // Both checks precede registration. Close/abort racing that boundary
        // must settle too, with no leftover timer or listener.
        if (abortSignal?.aborted) onAbort();
        else if (shell.endTime !== undefined) onClose();
    });
}

export function killShell(id: string): { killed: boolean; signal?: NodeJS.Signals } {
    const shell = backgroundShells.get(id);
    if (!shell) {
        return { killed: false };
    }
    const finished = shell.exitCode !== undefined || shell.signal !== undefined;
    if (finished) {
        return { killed: false, signal: shell.signal };
    }
    // A signal may already have been sent with the tree still alive — a
    // survived Windows soft pass, or an ignored SIGTERM. Refusing to act then
    // (the old behaviour, keyed on process.killed) left the caller with
    // killed:false and a process that never dies; escalate to the hard kill
    // instead. Tracked on the shell because the POSIX group kill
    // (process.kill(-pid)) never sets child.killed.
    const escalate = shell.killRequestedAt !== undefined || shell.process.killed;
    shell.killRequestedAt = Date.now();
    const signal: NodeJS.Signals = escalate ? 'SIGKILL' : 'SIGTERM';
    killTree(shell.process, signal);
    shell.forceKillHandle = setTimeout(() => {
        if (shell.exitCode === undefined && shell.signal === undefined) {
            killTree(shell.process, 'SIGKILL');
        }
    }, 5_000);
    return { killed: true, signal };
}
