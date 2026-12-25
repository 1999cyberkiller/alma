import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, describe, expect, it } from 'vitest';
import { isManagedWorktreeDir, resolveSpaceFolder, type CoreTerminal } from './herdr/core-snapshot';
import { isTempOrWorktreeDir } from './herdr/task';
import {
    defaultWorktreesDir,
    expandWorktreesDir,
    managedWorktreesDirs,
    resolveWorktreesDir,
    setWorktreesDirSettingSource,
    worktreesDirOverride,
    worktreesDirSetting,
} from './worktrees-dir';

const P = path.posix;
const W = path.win32;
const quiet = { log: () => {}, mkdir: () => {} };

describe('worktreesDirSetting', () => {
    it('reads general.worktreesDir, trimmed', () => {
        expect(worktreesDirSetting(null)).toBe('');
        expect(worktreesDirSetting({})).toBe('');
        expect(worktreesDirSetting({ general: { worktreesDir: 1 } })).toBe('');
        expect(worktreesDirSetting({ general: { worktreesDir: '  ' } })).toBe('');
        expect(worktreesDirSetting({ general: { worktreesDir: ' /x ' } })).toBe('/x');
    });
});

describe('expandWorktreesDir', () => {
    it('makes ~ the home folder and refuses relative folders', () => {
        expect(expandWorktreesDir('', '/home/u', P)).toBe('');
        expect(expandWorktreesDir('~', '/home/u', P)).toBe('/home/u');
        expect(expandWorktreesDir('~/wt', '/home/u', P)).toBe('/home/u/wt');
        expect(expandWorktreesDir('~/wt', '', P)).toBe('');
        expect(expandWorktreesDir('wt', '/home/u', P)).toBe('');
        expect(expandWorktreesDir('/a/../wt/', '/home/u', P)).toBe('/wt');
        expect(expandWorktreesDir('/', '/home/u', P)).toBe('/');
    });

    it('takes Windows folders, either slash', () => {
        expect(expandWorktreesDir('D:\\worktrees\\', 'C:\\Users\\u', W)).toBe('D:\\worktrees');
        expect(expandWorktreesDir('D:/worktrees', 'C:\\Users\\u', W)).toBe('D:\\worktrees');
        expect(expandWorktreesDir('~\\wt', 'C:\\Users\\u', W)).toBe('C:\\Users\\u\\wt');
        expect(expandWorktreesDir('D:\\', 'C:\\Users\\u', W)).toBe('D:\\');
        expect(expandWorktreesDir('wt', 'C:\\Users\\u', W)).toBe('');
    });
});

describe('resolveWorktreesDir', () => {
    it('is ~/astra-app/worktrees with nothing set', () => {
        const made: string[] = [];
        expect(resolveWorktreesDir({ home: '/home/u', env: '', pathImpl: P, mkdir: (d) => void made.push(d), log: () => {} })).toEqual({
            dir: '/home/u/astra-app/worktrees',
            source: 'default',
        });
        expect(made).toEqual([]);
        expect(defaultWorktreesDir('C:\\Users\\u', W)).toBe('C:\\Users\\u\\astra-app\\worktrees');
    });

    it('takes the setting, ~ expanded, and makes it', () => {
        const made: string[] = [];
        expect(resolveWorktreesDir({ setting: '~/big/wt', home: '/home/u', env: '', pathImpl: P, mkdir: (d) => void made.push(d), log: () => {} })).toEqual({
            dir: '/home/u/big/wt',
            source: 'setting',
        });
        expect(made).toEqual(['/home/u/big/wt']);
    });

    it('takes the environment’s with no setting; the setting beats it', () => {
        expect(resolveWorktreesDir({ env: '/env/wt', home: '/home/u', pathImpl: P, ...quiet })).toEqual({ dir: '/env/wt', source: 'env' });
        expect(resolveWorktreesDir({ setting: '/set', env: '/env', home: '/home/u', pathImpl: P, ...quiet })).toEqual({ dir: '/set', source: 'setting' });
        expect(resolveWorktreesDir({ setting: 'D:\\wt', env: '', home: 'C:\\Users\\u', pathImpl: W, ...quiet })).toEqual({ dir: 'D:\\wt', source: 'setting' });
    });

    it('logs and passes over a folder it can’t use', () => {
        const logs: string[] = [];
        const log = (m: string) => void logs.push(m);
        const mkdir = () => {
            throw new Error('read-only');
        };
        expect(resolveWorktreesDir({ setting: '/ro', env: '', home: '/home/u', pathImpl: P, mkdir, log })).toEqual({
            dir: '/home/u/astra-app/worktrees',
            source: 'default',
        });
        expect(resolveWorktreesDir({ setting: 'wt', env: '/env', home: '/home/u', pathImpl: P, mkdir: () => {}, log })).toEqual({ dir: '/env', source: 'env' });
        expect(logs).toEqual([
            "[Worktrees] can't use setting folder /ro: read-only; using the next one",
            '[Worktrees] setting "wt" is not an absolute folder; using the next one',
        ]);
    });
});

describe('worktreesDirOverride on disk', () => {
    let root = '';
    const saved = process.env.ALMA_WORKTREES_DIR;
    afterEach(() => {
        if (root) fs.rmSync(root, { recursive: true, force: true });
        if (saved === undefined) delete process.env.ALMA_WORKTREES_DIR;
        else process.env.ALMA_WORKTREES_DIR = saved;
    });

    it('makes the folder, and is empty for the default', () => {
        root = fs.mkdtempSync(path.join(os.tmpdir(), 'wt-dir-'));
        delete process.env.ALMA_WORKTREES_DIR;
        expect(worktreesDirOverride('', { home: root })).toBe('');
        const want = path.join(root, 'deep', 'wt');
        expect(worktreesDirOverride(want, { home: root })).toBe(want);
        expect(fs.statSync(want).isDirectory()).toBe(true);
        process.env.ALMA_WORKTREES_DIR = path.join(root, 'env');
        expect(worktreesDirOverride('', { home: root })).toBe(path.join(root, 'env'));
        // A file in the way: the default.
        fs.writeFileSync(path.join(root, 'file'), '');
        expect(worktreesDirOverride(path.join(root, 'file', 'wt'), { home: root, env: '', log: () => {} })).toBe('');
    });
});

describe('managedWorktreesDirs', () => {
    afterEach(() => setWorktreesDirSettingSource(null));

    it('is the setting’s folders (read every 5s, earlier ones kept) and the environment’s', () => {
        setWorktreesDirSettingSource(null);
        expect(managedWorktreesDirs({ home: '/home/u', env: '', pathImpl: P })).toEqual([]);
        expect(managedWorktreesDirs({ home: '/home/u', env: '~/envwt', pathImpl: P })).toEqual(['/home/u/envwt']);
        let setting = '~/big/wt';
        let reads = 0;
        setWorktreesDirSettingSource(() => (reads++, setting));
        expect(managedWorktreesDirs({ home: '/home/u', env: '', now: 1000, pathImpl: P })).toEqual(['/home/u/big/wt']);
        setting = '/d/wt';
        managedWorktreesDirs({ home: '/home/u', env: '', now: 2000, pathImpl: P });
        expect(reads).toBe(1);
        expect(managedWorktreesDirs({ home: '/home/u', env: 'relative', now: 7000, pathImpl: P })).toEqual(['/home/u/big/wt', '/d/wt']);
        expect(reads).toBe(2);
        setWorktreesDirSettingSource(() => '');
        expect(managedWorktreesDirs({ home: '/home/u', env: '', pathImpl: P })).toEqual([]);
    });
});

describe.skipIf(process.platform === 'win32')('herdr counts the Worktree folder as worktrees', () => {
    const saved = process.env.ALMA_WORKTREES_DIR;
    afterEach(() => {
        setWorktreesDirSettingSource(null);
        if (saved === undefined) delete process.env.ALMA_WORKTREES_DIR;
        else process.env.ALMA_WORKTREES_DIR = saved;
    });

    it('as it does ~/astra-app/worktrees (X: @lingran7031)', () => {
        delete process.env.ALMA_WORKTREES_DIR;
        setWorktreesDirSettingSource(null);
        const wt = '/Volumes/Big/wt/proj/feat-x';
        const space = { folder: '/Users/me/proj', name: '' };
        const terms = [{ cwd: wt }] as unknown as CoreTerminal[];
        expect(isManagedWorktreeDir('/Users/me/astra-app/worktrees/proj/a-b')).toBe(true);
        expect(isManagedWorktreeDir(wt)).toBe(false);
        expect(isTempOrWorktreeDir(wt, false)).toBe(false);
        expect(resolveSpaceFolder(space, terms, '/Users/me').folder).toBe(wt);

        setWorktreesDirSettingSource(() => '/Volumes/Big/wt/');
        expect(isManagedWorktreeDir(wt)).toBe(true);
        expect(isManagedWorktreeDir('/volumes/big/WT/proj/x')).toBe(true);
        expect(isTempOrWorktreeDir(wt, false)).toBe(true);
        expect(isManagedWorktreeDir('/Volumes/Big/wt')).toBe(false);
        expect(isManagedWorktreeDir('/Volumes/Big/wtx/proj')).toBe(false);
        expect(resolveSpaceFolder(space, terms, '/Users/me').folder).toBe('/Users/me/proj');

        setWorktreesDirSettingSource(null);
        process.env.ALMA_WORKTREES_DIR = '/srv/wt';
        expect(isManagedWorktreeDir('/srv/wt/proj/x')).toBe(true);
        expect(isTempOrWorktreeDir('/srv/wt/proj/x', false)).toBe(true);
        expect(isManagedWorktreeDir(wt)).toBe(false);
    });
});
