#!/usr/bin/env node
// alma-remote-daemon — Alma's remote workspace helper.
//
// Uploaded to ~/.cache/astra-app/ on the remote host over the existing SSH channel and
// run as `node alma-remote-daemon.mjs --stdio`. Speaks newline-delimited JSON-RPC
// on stdin/stdout: {id, method, params} -> {id, result} | {id, error:{code,message}}.
// Dependency-free on purpose: the only remote requirement is a Node.js (>=16) or
// Bun runtime. It opens no ports — SSH stdio IS the transport.

import fs from 'node:fs/promises';
import fssync from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import readline from 'node:readline';

const PROTOCOL_VERSION = 1;
const MAX_READ_BYTES = 48 * 1024 * 1024;
const MAX_WALK_ENTRIES = 200_000;

function expandHome(p) {
    if (p === '~') return os.homedir();
    if (p && p.startsWith('~/')) return path.join(os.homedir(), p.slice(2));
    return p;
}

function statInfo(st) {
    return {
        type: st.isDirectory() ? 'directory' : st.isFile() ? 'file' : st.isSymbolicLink() ? 'symlink' : 'other',
        size: st.size,
        mtimeMs: st.mtimeMs,
    };
}

// ---------------------------------------------------------------------------
// Minimal glob → RegExp translator: supports **, *, ?, [...], {a,b} (non-nested).
// Semantics follow fast-glob closely enough for tool use: `*` never crosses `/`,
// `**` crosses directories, a pattern without `/` matches at any depth.
// ---------------------------------------------------------------------------
function globToRegExp(pattern) {
    let pat = pattern.replace(/\\/g, '/');
    if (!pat.includes('/')) pat = `**/${pat}`;
    if (pat.startsWith('./')) pat = pat.slice(2);
    let re = '';
    let i = 0;
    while (i < pat.length) {
        const c = pat[i];
        if (c === '*') {
            if (pat[i + 1] === '*') {
                // `**/` or trailing `**`
                if (pat[i + 2] === '/') {
                    re += '(?:[^/]+/)*';
                    i += 3;
                } else {
                    re += '.*';
                    i += 2;
                }
            } else {
                re += '[^/]*';
                i += 1;
            }
        } else if (c === '?') {
            re += '[^/]';
            i += 1;
        } else if (c === '[') {
            const end = pat.indexOf(']', i + 1);
            if (end === -1) {
                re += '\\[';
                i += 1;
            } else {
                let cls = pat.slice(i + 1, end);
                if (cls.startsWith('!')) cls = `^${cls.slice(1)}`;
                re += `[${cls}]`;
                i = end + 1;
            }
        } else if (c === '{') {
            const end = pat.indexOf('}', i + 1);
            if (end === -1) {
                re += '\\{';
                i += 1;
            } else {
                const alts = pat
                    .slice(i + 1, end)
                    .split(',')
                    .map(a => a.replace(/[.+^$()|\\]/g, '\\$&').replace(/\*/g, '[^/]*').replace(/\?/g, '[^/]'));
                re += `(?:${alts.join('|')})`;
                i = end + 1;
            }
        } else {
            re += c.replace(/[.+^$()|\\]/g, '\\$&');
            i += 1;
        }
    }
    return new RegExp(`^${re}$`);
}

async function walkGlob(cwd, pattern, { limit = 200, dot = true } = {}) {
    const re = globToRegExp(pattern);
    const results = [];
    let visited = 0;
    const stack = [''];
    while (stack.length > 0 && results.length < limit && visited < MAX_WALK_ENTRIES) {
        const rel = stack.pop();
        const abs = rel ? path.join(cwd, rel) : cwd;
        let entries;
        try {
            entries = await fs.readdir(abs, { withFileTypes: true });
        } catch {
            continue;
        }
        for (const entry of entries) {
            if (results.length >= limit || visited >= MAX_WALK_ENTRIES) break;
            visited += 1;
            if (!dot && entry.name.startsWith('.')) continue;
            const childRel = rel ? `${rel}/${entry.name}` : entry.name;
            const isDir = entry.isDirectory();
            if (re.test(childRel)) {
                let size;
                let mtimeMs;
                try {
                    const st = await fs.lstat(path.join(cwd, childRel));
                    size = st.size;
                    mtimeMs = st.mtimeMs;
                } catch {
                    /* race: entry vanished */
                }
                results.push({
                    path: childRel,
                    type: isDir ? 'directory' : entry.isFile() ? 'file' : entry.isSymbolicLink() ? 'symlink' : 'other',
                    size,
                    mtimeMs,
                });
            }
            // Never descend into .git — matches Alma's local tree/watch behavior and
            // keeps walks over big repos sane.
            if (isDir && entry.name !== '.git') stack.push(childRel);
        }
    }
    return results;
}

// Mirrors electron/fileWatcher.ts ignore rules for the artifact sidebar tree.
const TREE_IGNORED = new Set(['.git', 'node_modules', '.DS_Store', '__pycache__', '.venv', 'venv', '.cache', 'dist', 'build', '.next', '.turbo']);

async function buildTree(root, rel, { showHidden = false, depth = 0 } = {}) {
    if (depth > 12) return [];
    const abs = rel ? path.join(root, rel) : root;
    let entries;
    try {
        entries = await fs.readdir(abs, { withFileTypes: true });
    } catch {
        return [];
    }
    const nodes = [];
    for (const entry of entries) {
        if (TREE_IGNORED.has(entry.name)) continue;
        if (!showHidden && entry.name.startsWith('.')) continue;
        const childRel = rel ? `${rel}/${entry.name}` : entry.name;
        if (entry.isDirectory()) {
            nodes.push({
                name: entry.name,
                path: childRel,
                type: 'directory',
                children: await buildTree(root, childRel, { showHidden, depth: depth + 1 }),
            });
        } else if (entry.isFile()) {
            let size;
            try {
                size = (await fs.stat(path.join(root, childRel))).size;
            } catch {
                /* ignore */
            }
            nodes.push({ name: entry.name, path: childRel, type: 'file', size });
        }
    }
    nodes.sort((a, b) => (a.type === b.type ? a.name.localeCompare(b.name) : a.type === 'directory' ? -1 : 1));
    return nodes;
}

const methods = {
    async hello() {
        return {
            version: PROTOCOL_VERSION,
            home: os.homedir(),
            platform: process.platform,
            hostname: os.hostname(),
            runtime: typeof Bun !== 'undefined' ? `bun ${Bun.version}` : `node ${process.version}`,
        };
    },
    async stat({ path: p }) {
        return statInfo(await fs.stat(expandHome(p)));
    },
    async lstat({ path: p }) {
        return statInfo(await fs.lstat(expandHome(p)));
    },
    async readFile({ path: p }) {
        const resolved = expandHome(p);
        const st = await fs.stat(resolved);
        if (st.size > MAX_READ_BYTES) {
            const err = new Error(`File is ${st.size} bytes; exceeds remote read limit of ${MAX_READ_BYTES}`);
            err.code = 'EFBIG';
            throw err;
        }
        const buf = await fs.readFile(resolved);
        return { b64: buf.toString('base64'), size: st.size, mtimeMs: st.mtimeMs };
    },
    async writeFile({ path: p, b64, mkdirp, exclusive }) {
        const resolved = expandHome(p);
        if (mkdirp) await fs.mkdir(path.dirname(resolved), { recursive: true });
        const data = Buffer.from(b64 || '', 'base64');
        if (exclusive) {
            // Create-only (`wx`): never truncates a file that already exists,
            // so a placeholder touch cannot wipe content written a moment
            // earlier by the Write tool. Mirrors the local touchFile path.
            try {
                await fs.writeFile(resolved, data, { flag: 'wx' });
                return { created: true };
            } catch (err) {
                if (err && err.code === 'EEXIST') return { created: false };
                throw err;
            }
        }
        await fs.writeFile(resolved, data);
        return {};
    },
    async mkdir({ path: p, recursive = true }) {
        await fs.mkdir(expandHome(p), { recursive });
        return {};
    },
    async rm({ path: p, recursive = false, force = false }) {
        await fs.rm(expandHome(p), { recursive, force });
        return {};
    },
    async rename({ from, to }) {
        await fs.rename(expandHome(from), expandHome(to));
        return {};
    },
    async readdir({ path: p }) {
        const entries = await fs.readdir(expandHome(p), { withFileTypes: true });
        return entries.map(e => ({
            name: e.name,
            type: e.isDirectory() ? 'directory' : e.isFile() ? 'file' : e.isSymbolicLink() ? 'symlink' : 'other',
        }));
    },
    async glob({ cwd, pattern, limit, dot }) {
        return walkGlob(expandHome(cwd), pattern, { limit, dot });
    },
    async tree({ path: p, showHidden }) {
        return buildTree(expandHome(p), '', { showHidden });
    },
    async exists({ path: p }) {
        return { exists: fssync.existsSync(expandHome(p)) };
    },
};

const rl = readline.createInterface({ input: process.stdin, terminal: false });
const write = obj => process.stdout.write(`${JSON.stringify(obj)}\n`);

rl.on('line', async line => {
    if (!line.trim()) return;
    let req;
    try {
        req = JSON.parse(line);
    } catch {
        return;
    }
    const { id, method, params } = req;
    const fn = methods[method];
    if (!fn) {
        write({ id, error: { code: 'ENOMETHOD', message: `Unknown method: ${method}` } });
        return;
    }
    try {
        const result = await fn(params || {});
        write({ id, result });
    } catch (error) {
        write({ id, error: { code: error?.code || 'EUNKNOWN', message: error?.message || String(error) } });
    }
});

rl.on('close', () => process.exit(0));
process.on('SIGTERM', () => process.exit(0));

// Announce readiness so the client can distinguish "daemon up" from ssh noise.
write({ id: null, event: 'ready', version: PROTOCOL_VERSION });
