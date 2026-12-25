/**
 * The folder Alma's worktrees go in on this computer: the auto worktrees of
 * a project's chats (server.ts getWorktreeBaseDir) and herdr's (the
 * worktree script's ALMA_WORKTREES_DIR, herdr/worktree.ts). Settings →
 * Projects → Advanced → "Worktree folder" (general.worktreesDir) comes
 * first, then an ALMA_WORKTREES_DIR already in the environment, then
 * ~/astra-app/worktrees; a folder that can't be made is logged and the next one
 * is taken (X: @lingran7031, whose C drive filled up on Windows).
 * server-go/internal/worktreedir is the same.
 */
import fs from 'fs';
import os from 'os';
import path from 'path';

export const WORKTREES_DIR_SETTING = 'general.worktreesDir';
export const WORKTREES_DIR_ENV = 'ALMA_WORKTREES_DIR';

export type WorktreesDirSource = 'setting' | 'env' | 'default';

/** general.worktreesDir of a settings object, trimmed ('' unset). */
export function worktreesDirSetting(settings: unknown): string {
    const v = (settings as { general?: { worktreesDir?: unknown } } | null | undefined)?.general?.worktreesDir;
    return typeof v === 'string' ? v.trim() : '';
}

/** ~/astra-app/worktrees. */
export function defaultWorktreesDir(home: string, pathImpl: path.PlatformPath = path): string {
    return pathImpl.join(home, 'astra-app', 'worktrees');
}

/**
 * p with a leading ~ made home, normalized; '' when p is empty or not
 * absolute after that (a relative folder has no fixed place).
 */
export function expandWorktreesDir(p: string, home: string, pathImpl: path.PlatformPath = path): string {
    let s = p.trim();
    if (!s) return '';
    if (s === '~') s = home;
    else if (s.startsWith('~/') || s.startsWith('~\\')) {
        if (!home) return '';
        s = pathImpl.join(home, s.slice(2));
    }
    if (!s || !pathImpl.isAbsolute(s)) return '';
    const n = pathImpl.normalize(s);
    return n === pathImpl.parse(n).root ? n : n.replace(/[\\/]+$/, '');
}

export interface ResolveWorktreesDirOptions {
    setting?: string | null;
    env?: string | null;
    home?: string;
    pathImpl?: path.PlatformPath;
    /** Makes the folder (default: fs.mkdirSync recursive); a throw passes it over. */
    mkdir?: (dir: string) => void;
    log?: (msg: string) => void;
}

/**
 * The first usable folder of the setting, the environment's and the
 * default; one that can't be made, or isn't an absolute path, is logged and
 * passed over. The default is taken as it is.
 */
export function resolveWorktreesDir(opts: ResolveWorktreesDirOptions = {}): { dir: string; source: WorktreesDirSource } {
    const home = opts.home ?? os.homedir();
    const pathImpl = opts.pathImpl ?? path;
    const mkdir = opts.mkdir ?? ((d: string) => void fs.mkdirSync(d, { recursive: true }));
    const log = opts.log ?? ((m: string) => console.warn(m));
    const tries: Array<[WorktreesDirSource, string]> = [];
    const setting = (opts.setting ?? '').trim();
    const env = (opts.env === undefined ? (process.env[WORKTREES_DIR_ENV] ?? '') : (opts.env ?? '')).trim();
    if (setting) tries.push(['setting', setting]);
    if (env) tries.push(['env', env]);
    for (const [source, raw] of tries) {
        const dir = expandWorktreesDir(raw, home, pathImpl);
        if (!dir) {
            log(`[Worktrees] ${source} "${raw}" is not an absolute folder; using the next one`);
            continue;
        }
        try {
            mkdir(dir);
        } catch (err) {
            log(`[Worktrees] can't use ${source} folder ${dir}: ${err instanceof Error ? err.message : String(err)}; using the next one`);
            continue;
        }
        return { dir, source };
    }
    return { dir: defaultWorktreesDir(home, pathImpl), source: 'default' };
}

/**
 * resolveWorktreesDir for a script that has its own default
 * ($HOME/astra-app/worktrees, which Git for Windows' sh names /c/Users/…): ''
 * when the default is what it came to.
 */
export function worktreesDirOverride(setting: string | null | undefined, opts: Omit<ResolveWorktreesDirOptions, 'setting'> = {}): string {
    const r = resolveWorktreesDir({ ...opts, setting });
    return r.source === 'default' ? '' : r.dir;
}

const SETTING_TTL_MS = 5_000;
let settingSource: (() => string) | null = null;
let settingCache: { at: number; home: string; dir: string } | null = null;
const settingDirs: string[] = [];

/**
 * Where managedWorktreesDirs reads general.worktreesDir from (the server's
 * settings; null: nowhere). Resets the folders remembered so far.
 */
export function setWorktreesDirSettingSource(fn: (() => string) | null): void {
    settingSource = fn;
    settingCache = null;
    settingDirs.length = 0;
}

/**
 * The folders besides ~/astra-app/worktrees that Alma's worktrees are in on this
 * computer, for herdr's "is this a worktree folder" checks: the Worktree
 * folder setting (read at most every 5s, and every folder it has been since
 * the server started, so worktrees made before a change still count) and
 * $ALMA_WORKTREES_DIR; ~ expanded, absolute folders only.
 */
export function managedWorktreesDirs(opts: { home?: string; env?: string; now?: number; pathImpl?: path.PlatformPath } = {}): string[] {
    const home = opts.home ?? os.homedir();
    const pathImpl = opts.pathImpl ?? path;
    const now = opts.now ?? Date.now();
    if (settingSource && (!settingCache || settingCache.home !== home || now - settingCache.at >= SETTING_TTL_MS)) {
        let raw = '';
        try {
            raw = settingSource() ?? '';
        } catch {}
        const dir = expandWorktreesDir(raw, home, pathImpl);
        settingCache = { at: now, home, dir };
        if (dir && !settingDirs.includes(dir)) settingDirs.push(dir);
    }
    const out = [...settingDirs];
    const env = expandWorktreesDir(opts.env ?? process.env[WORKTREES_DIR_ENV] ?? '', home, pathImpl);
    if (env && !out.includes(env)) out.push(env);
    return out;
}
