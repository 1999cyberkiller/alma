import * as fs from 'node:fs';
import * as path from 'node:path';
import { app } from '../headless/electron-shim';

/**
 * Ensure the bundled computer-use MCP server is registered in
 * `~/.config/astra-app/mcp.json`. Run once on app startup — if the user has already
 * configured it (same name or a different one pointing at the same script),
 * we leave their config alone.
 *
 * Rationale: skill-first architecture says the skill shouldn't need a custom
 * built-in tool, but it still needs the MCP server plumbed in. The cleanest
 * way to do that without a UI step is to write the config file ourselves on
 * first launch. Users retain full ownership — editing or deleting the entry
 * just works.
 */

const SERVER_NAME = 'computer-use';

interface MCPConfig {
    mcpServers: Record<string, MCPServerEntry>;
}

interface MCPServerEntry {
    command?: string;
    args?: string[];
    env?: Record<string, string>;
    url?: string;
    [k: string]: unknown;
}

function configPath(): string {
    return path.join(app.getPath('home'), '.config', 'astra-app', 'mcp.json');
}

/**
 * Try, in order:
 *   1. `process.resourcesPath/.../bin/alma-computer-use-mcp.mjs` (packaged).
 *   2. Walk up from __dirname to the repo root and look under bin/ (dev).
 * Returns null if nothing is found — we'd rather skip registration than
 * persist a broken path.
 */
function resolveBundledScript(): string | null {
    const rel = path.join('bin', 'alma-computer-use-mcp.mjs');
    const candidates: string[] = [];

    if (process.resourcesPath) {
        // Where electron-builder actually puts it: the CLI scripts are shipped
        // into Resources/cli, not Resources/bin. Looking only under bin/ meant
        // that even once packaging included the file, nothing would find it.
        candidates.push(path.join(process.resourcesPath, 'cli', 'alma-computer-use-mcp.mjs'));
        candidates.push(path.join(process.resourcesPath, rel));
        candidates.push(path.join(process.resourcesPath, 'app.asar.unpacked', rel));
    }

    // Dev: walk up from this file's location toward the repo root.
    try {
        const here = __dirname;
        for (let up = 0; up < 6; up++) {
            const guess = path.join(here, ...Array(up).fill('..'), rel);
            candidates.push(guess);
        }
    } catch {
        /* ignore */
    }

    try {
        const appRoot = app.getAppPath();
        candidates.push(path.join(appRoot, rel));
        candidates.push(path.join(appRoot, '..', rel));
    } catch {
        /* not ready */
    }

    for (const p of candidates) {
        try {
            if (fs.existsSync(p)) return path.resolve(p);
        } catch {
            /* permission issue etc. */
        }
    }
    return null;
}

/**
 * Pick a node-ish executable to run the MCP server. In packaged builds we use
 * Electron with `ELECTRON_RUN_AS_NODE=1` (Electron bundles Node, so no user
 * install required). In dev we fall back to whatever `node` is in PATH,
 * which matches how build:headless is run.
 */
function resolveNodeCommand(): { command: string; prefixArgs: string[]; env?: Record<string, string> } {
    // The native desktop app runs this server on its bundled Node
    // (Contents/Resources/alma-server/runtime): the entry runs the script
    // with it. Electron's entry (its own executable as Node) is replaced.
    if (process.env.ALMA_NATIVE_BUNDLE === '1') {
        return { command: process.execPath, prefixArgs: [] };
    }
    if (app.isPackaged) {
        return {
            command: process.execPath,
            prefixArgs: [],
            env: { ELECTRON_RUN_AS_NODE: '1' },
        };
    }
    return { command: 'node', prefixArgs: [] };
}

export function registerComputerUseMCPServer(): void {
    if (process.platform !== 'darwin') return; // computer-use is macOS-only

    const configFile = configPath();
    let config: MCPConfig = { mcpServers: {} };

    try {
        if (fs.existsSync(configFile)) {
            config = JSON.parse(fs.readFileSync(configFile, 'utf-8'));
            if (!config.mcpServers) config.mcpServers = {};
        }
    } catch (e) {
        console.warn('[computer-use-register] failed to read mcp.json, will recreate:', e);
        config = { mcpServers: {} };
    }

    const scriptPath = resolveBundledScript();
    if (!scriptPath) {
        console.warn('[computer-use-register] MCP server script not found — run `pnpm build:computer-use-mcp`');
        return;
    }
    const { command, prefixArgs, env } = resolveNodeCommand();
    const desired: MCPServerEntry = {
        command,
        args: [...prefixArgs, scriptPath],
        ...(env ? { env } : {}),
    };

    const existing = config.mcpServers[SERVER_NAME];
    if (existing && sameEntry(existing, desired, scriptPath)) {
        return; // already up to date
    }
    if (existing && !pointsAtOurScript(existing, scriptPath)) {
        // User customised it — leave their config alone.
        return;
    }

    config.mcpServers[SERVER_NAME] = desired;

    try {
        fs.mkdirSync(path.dirname(configFile), { recursive: true });
        fs.writeFileSync(configFile, JSON.stringify(config, null, 2));
        console.log(`[computer-use-register] wrote ${SERVER_NAME} entry to ${configFile}`);
    } catch (e) {
        console.error('[computer-use-register] failed to write mcp.json:', e);
    }
}

function pointsAtOurScript(entry: MCPServerEntry, scriptPath: string): boolean {
    const args = Array.isArray(entry.args) ? entry.args : [];
    return args.some(a => typeof a === 'string' && a.endsWith('alma-computer-use-mcp.mjs')) || args.includes(scriptPath);
}

function sameEntry(a: MCPServerEntry, b: MCPServerEntry, scriptPath: string): boolean {
    if (a.command !== b.command) return false;
    const aArgs = a.args || [];
    const bArgs = b.args || [];
    if (aArgs.length !== bArgs.length) return false;
    for (let i = 0; i < aArgs.length; i++) if (aArgs[i] !== bArgs[i]) return false;
    // Also confirm the entry is still pointing at the current, valid script.
    return pointsAtOurScript(a, scriptPath);
}
