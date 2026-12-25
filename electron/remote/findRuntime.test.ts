import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { FIND_RUNTIME, PROVISION_RUNTIME } from './findRuntime';

// The machine's own node must not answer for the fake host: these are the
// candidates outside $HOME, which the snippet checks before the user's shell.
const SYSTEM_CANDIDATES = ['/usr/local/bin/node', '/opt/homebrew/bin/node', '/home/linuxbrew/.linuxbrew/bin/node', '/snap/bin/node'];
const systemNode = SYSTEM_CANDIDATES.some(c => fs.existsSync(c));

let root: string;
let home: string;
let bin: string;

function exe(file: string, body: string): string {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, `#!/bin/sh\n${body}\n`, { mode: 0o755 });
    return file;
}

/** Runs the snippet as `sh -c` on the fake host and returns RUNTIME. */
function findRuntime(shell?: string): string {
    return execFileSync('/bin/sh', ['-c', `${FIND_RUNTIME}; printf %s "$RUNTIME"`], {
        env: { HOME: home, PATH: bin, ...(shell ? { SHELL: shell } : {}) },
        encoding: 'utf8',
    });
}

beforeEach(() => {
    root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'alma-findrt-')));
    home = path.join(root, 'home');
    bin = path.join(root, 'bin');
    fs.mkdirSync(home);
    fs.mkdirSync(bin);
    // Only what the snippet itself calls, so no node of the test machine is on PATH.
    for (const tool of ['sed', 'tail']) {
        const where = execFileSync('/bin/sh', ['-c', `command -v ${tool}`], { encoding: 'utf8' }).trim();
        fs.symlinkSync(where, path.join(bin, tool));
    }
});

afterEach(() => {
    fs.rmSync(root, { recursive: true, force: true });
});

describe('FIND_RUNTIME', () => {
    it('takes node from PATH first', () => {
        const node = exe(path.join(bin, 'node'), 'exit 0');
        expect(findRuntime()).toBe(node);
    });

    it("takes Debian's nodejs when there is no node", () => {
        const nodejs = exe(path.join(bin, 'nodejs'), 'exit 0');
        expect(findRuntime()).toBe(nodejs);
    });

    it('finds the newest nvm node in $HOME', () => {
        exe(path.join(home, '.nvm/versions/node/v18.20.0/bin/node'), 'exit 0');
        const newest = exe(path.join(home, '.nvm/versions/node/v22.11.0/bin/node'), 'exit 0');
        expect(findRuntime()).toBe(newest);
    });

    it.skipIf(systemNode)('reports none when there is none', () => {
        const shell = exe(path.join(root, 'shell'), 'eval "$2"');
        expect(findRuntime(shell)).toBe('');
        expect(findRuntime()).toBe('');
    });

    it.skipIf(systemNode)('asks the interactive shell to run node, past what its rc files print', () => {
        const real = exe(path.join(root, 'custom-nvm/versions/node/v20/bin/node'), 'exit 0');
        // A lazy-loading nvm: `node` is a shell function, so `command -v node`
        // says "node"; running it gives the real binary's execPath.
        const shell = exe(path.join(root, 'shell'), `echo "Welcome to the host"; printf 'no newline'; node() { [ "$1" = -p ] && echo ${real}; }; eval "$2"`);
        expect(findRuntime(shell)).toBe(real);
    });

    it.skipIf(systemNode)('falls back to the interactive-login shell for a PATH set in .bash_profile/.zprofile', () => {
        const real = exe(path.join(root, 'linuxbrew/bin/node'), 'exit 0');
        const profileBin = path.join(root, 'profile-bin');
        exe(path.join(profileBin, 'node'), `[ "$1" = -p ] && echo ${real}`);
        const shell = exe(path.join(root, 'shell'), `[ "$1" = -lic ] && PATH="${profileBin}:$PATH"; eval "$2"`);
        expect(findRuntime(shell)).toBe(real);
    });

    it.skipIf(systemNode)('takes bun from the shell when it has no node', () => {
        const real = exe(path.join(root, 'bun-home/bin/bun'), 'exit 0');
        const shell = exe(path.join(root, 'shell'), `bun() { [ "$1" = -p ] && echo ${real}; }; eval "$2"`);
        expect(findRuntime(shell)).toBe(real);
    });

    it.skipIf(systemNode)('refuses a relative or missing path from the shell', () => {
        const shell = exe(path.join(root, 'shell'), `node() { echo node; }; bun() { echo /nowhere/bun; }; eval "$2"`);
        expect(findRuntime(shell)).toBe('');
    });

    it('survives the shq() wrapping a remote login shell parses', () => {
        // The daemon's command is `sh -lc <shq(script)>`; it must stay one
        // argument with no backslash a fish single-quoted string would eat.
        expect(FIND_RUNTIME).not.toContain('\\');
    });
});

describe('PROVISION_RUNTIME', () => {
    /**
     * A fake host: uname says Linux x86_64, and curl serves a node tarball per
     * version whose node runs (exit 0) or not, as `runs` says. Returns the exit
     * code and the URLs curl was asked for.
     */
    function provision(runs: Record<string, boolean>, opts: { arch?: string; offline?: string[] } = {}): { code: number; urls: string[] } {
        const dist = path.join(root, 'dist');
        for (const [v, ok] of Object.entries(runs)) {
            const dir = path.join(dist, v, `node-${v}-linux-x64`);
            exe(path.join(dir, 'bin/node'), ok ? 'echo v' : 'exit 1');
            execFileSync('tar', ['-czf', path.join(dist, `${v}.tar.gz`), '-C', path.join(dist, v), `node-${v}-linux-x64`]);
        }
        const log = path.join(root, 'curl.log');
        const offline = (opts.offline ?? []).map(h => `*${h}*) exit 6 ;;`).join(' ');
        exe(
            path.join(bin, 'curl'),
            `for a; do u=$a; done; echo "$u" >> ${log}; case "$u" in ${offline} *) ;; esac; v=$(echo "$u" | sed -n 's#.*/\\(v[0-9.]*\\)/node-.*#\\1#p'); [ -f ${dist}/$v.tar.gz ] || exit 22; cat ${dist}/$v.tar.gz`
        );
        exe(path.join(bin, 'uname'), `[ "$1" = -s ] && echo Linux || echo ${opts.arch ?? 'x86_64'}`);
        for (const tool of ['tar', 'gzip', 'mkdir', 'rm', 'mv', 'cat']) {
            const where = execFileSync('/bin/sh', ['-c', `command -v ${tool}`], { encoding: 'utf8' }).trim();
            if (!fs.existsSync(path.join(bin, tool))) fs.symlinkSync(where, path.join(bin, tool));
        }
        let code = 0;
        try {
            execFileSync('/bin/sh', ['-c', PROVISION_RUNTIME], { env: { HOME: home, PATH: bin }, stdio: 'ignore' });
        } catch (error) {
            code = (error as { status: number }).status;
        }
        const urls = fs.existsSync(log) ? fs.readFileSync(log, 'utf8').trim().split('\n') : [];
        return { code, urls };
    }
    const privateNode = () => path.join(home, '.cache/astra-app/node/bin/node');

    it('installs Node 22 into ~/.cache/astra-app/node, where FIND_RUNTIME finds it (Discord: Lifesign)', () => {
        const { code, urls } = provision({ 'v22.12.0': true });
        expect(code).toBe(0);
        expect(urls).toEqual(['https://nodejs.org/dist/v22.12.0/node-v22.12.0-linux-x64.tar.gz']);
        expect(fs.existsSync(privateNode())).toBe(true);
        // A node of the machine's own (a CI runner's Homebrew one) still wins over the private copy.
        expect(systemNode ? SYSTEM_CANDIDATES : [privateNode()]).toContain(findRuntime());
        expect(fs.readdirSync(path.join(home, '.cache/astra-app')).filter(f => f.startsWith('node.tmp'))).toEqual([]);
    });

    it('falls back to npmmirror when nodejs.org is unreachable', () => {
        const { code, urls } = provision({ 'v22.12.0': true }, { offline: ['nodejs.org'] });
        expect(code).toBe(0);
        expect(urls[1]).toBe('https://npmmirror.com/mirrors/node/v22.12.0/node-v22.12.0-linux-x64.tar.gz');
        expect(fs.existsSync(privateNode())).toBe(true);
    });

    it('keeps Node 16 when Node 22 does not run (a glibc too old)', () => {
        const { code } = provision({ 'v22.12.0': false, 'v16.20.2': true });
        expect(code).toBe(0);
        expect(fs.existsSync(privateNode())).toBe(true);
    });

    it('leaves nothing behind when no copy runs (musl)', () => {
        const { code } = provision({ 'v22.12.0': false, 'v16.20.2': false });
        expect(code).toBe(97);
        expect(fs.readdirSync(path.join(home, '.cache/astra-app'))).toEqual([]);
    });

    it('does nothing on an architecture Node does not ship', () => {
        const { code, urls } = provision({}, { arch: 'mips' });
        expect(code).toBe(96);
        expect(urls).toEqual([]);
    });

    it('survives the shq() wrapping', () => {
        expect(PROVISION_RUNTIME).not.toContain('\\');
        expect(PROVISION_RUNTIME).not.toContain("'");
    });
});
