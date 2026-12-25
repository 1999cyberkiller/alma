#!/usr/bin/env node
/* eslint-disable @typescript-eslint/no-explicit-any, prettier/prettier */
/**
 * Alma Headless Server Entry Point (`alma-server`, see ./cli.ts for commands)
 *
 * Environment variables:
 *   ALMA_HEADLESS       - Auto-set to '1' (do not change)
 *   ALMA_PORT           - Server listen port (default: 24001)
 *   ALMA_DATA_DIR       - Override user data directory
 *   ALMA_APP_PATH       - Override app path (for finding bundled resources)
 *   ALMA_RESOURCES_PATH - Bundled resources (skills, bun, uv, web UI); the
 *                         release package sets it, and <package>/resources is
 *                         found on its own
 *   ALMA_TOOL_APPROVAL  - auto | ask | deny (see electron/tool-approval.ts)
 */

import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { HELP_TEXT, parseArgs, runPair, runStatus, runUnpair, runUpdate, type CliOptions } from './cli';
import { dropStrayGoGates } from './go-gates';
import { hardExit } from './hard-exit';
import { RELAUNCH_EXIT_CODE, setRelaunchHandler } from './self-update';

// Mark as headless BEFORE any other imports
process.env.ALMA_HEADLESS = '1';

// Run under the Go alma-server, exit when it dies: it holds our stdin open
// for our lifetime, so its end means the parent is gone. (This used to be an
// `--import=data:text/javascript,...` on the command line, which antivirus
// heuristics such as Bitdefender flag as malware.) Removed from the env at
// once, so our own children, whose stdin is not that pipe, don't inherit it.
if (process.env.ALMA_STDIN_WATCHDOG === '1') {
    delete process.env.ALMA_STDIN_WATCHDOG;
    process.stdin.on('end', () => hardExit(0));
    process.stdin.on('error', () => hardExit(0));
    process.stdin.resume();
}

dropStrayGoGates(process.env);

declare const __ALMA_VERSION__: string | undefined;
const version = typeof __ALMA_VERSION__ === 'string' ? __ALMA_VERSION__ : process.env.ALMA_VERSION || '0.0.0-dev';
if (!process.env.ALMA_VERSION) process.env.ALMA_VERSION = version;

/**
 * Point the server at the bundled resources (<package>/resources, laid out
 * like Electron's Resources dir) so skills, the `alma` CLI, bun and uv are
 * found the same way the desktop app finds them.
 */
function locateResources(): void {
    const here = path.dirname(fileURLToPath(import.meta.url));
    const resources = process.env.ALMA_RESOURCES_PATH || path.join(here, '..', 'resources');
    if (!existsSync(resources)) return;
    try {
        (process as any).resourcesPath = resources;
    } catch (error) {
        // Read-only in some runtimes; the dev fallbacks under the app path still apply.
        console.warn('[alma-server] Could not set resourcesPath:', error);
    }
    if (!process.env.ALMA_WEB_DIR && existsSync(path.join(resources, 'web', 'index.html'))) {
        process.env.ALMA_WEB_DIR = path.join(resources, 'web');
    }
}

async function serve(options: CliOptions) {
    let runningServer: { stopChatBotsForExit(timeoutMs: number): Promise<void> } | null = null;
    if (options.daemon) process.env.ALMA_DAEMON = '1';
    if (options.dataDir) process.env.ALMA_DATA_DIR = path.resolve(options.dataDir);
    locateResources();
    // Like the desktop main process, a stray async error must not take the
    // whole server down: e.g. @discordjs/ws destroys a shard while its socket
    // is still CONNECTING and strips its error listener, so the handshake
    // timeout 30s later is an unhandled 'error' event on an orphaned socket.
    process.on('unhandledRejection', reason => console.error('[alma-server] unhandledRejection:', reason));
    process.on('uncaughtException', err => console.error('[alma-server] uncaughtException:', err));
    try {
        const { APIServer } = await import('../server.js');
        // What earlier runs learned about real context windows (a model that
        // already hit its ceiling must not have to hit it again after a
        // restart). The desktop main process loaded it until the Electron shell
        // was retired (c9c4da5c3); since then nothing read or wrote the file.
        const [{ initContextLimits }, { app }] = await Promise.all([import('../contextLimits.js'), import('./electron-shim.js')]);
        initContextLimits(app.getPath('userData'));
        const server = new APIServer(options.port);
        runningServer = server;
        const actualPort = await server.start();
        console.log(`[alma-server] Alma ${version} ready on http://127.0.0.1:${actualPort}`);
        if (actualPort !== options.port) {
            console.warn(
                `[alma-server] Port ${options.port} was taken, so the server is on ${actualPort}. ` +
                `Pass --port ${actualPort} to \`alma-server pair\`, \`status\` and \`chat\`.`
            );
        }
        if (process.env.ALMA_WEB_DIR) {
            console.log(`[alma-server] Web UI: http://127.0.0.1:${actualPort} (over SSH: ssh -N -L ${actualPort}:127.0.0.1:${actualPort} <this host>)`);
        }
        console.log('[alma-server] To chat from your phone, run `alma-server pair` in another shell.');

        // Notify TUI with the ACTUAL port (may differ from requested if port was in use)
        if (process.send) {
            process.send({ type: 'server-ready', port: actualPort });
        }
    } catch (err: any) {
        const msg = err?.message || String(err);
        if (msg.includes('NODE_MODULE_VERSION') || msg.includes('was compiled against a different')) {
            console.error(
                '[alma-server] Native module ABI mismatch!\n' +
                '  Native modules (better-sqlite3, node-pty) are compiled for Electron,\n' +
                '  but headless mode needs them compiled for Node.js.\n\n' +
                '  Fix: run "pnpm rebuild:node" then try again.\n' +
                '  (To switch back to Electron dev: "pnpm postinstall")'
            );
        } else {
            console.error('[alma-server] Failed to start:', err);
        }
        process.exit(1);
    }

    let shuttingDown = false;
    // code: RELAUNCH_EXIT_CODE when the self-updater restarts into a new
    // version (the package's launcher starts it on that code).
    const shutdown = async (code = 0) => {
        if (shuttingDown) return;
        shuttingDown = true;
        console.log(code === RELAUNCH_EXIT_CODE ? '\n[alma-server] Restarting into the new version...' : '\n[alma-server] Shutting down...');
        // Both run side by side: the app kills this process 5 s after asking.
        // The Computer Use helper outlives a plain exit; left running, macOS
        // charges its Screen Recording to this Alma once it is gone (after an
        // update, to the replaced one), and the next Alma's remote screen
        // would be refused through it.
        const computerUse = (async () => {
            try {
                const { stopComputerUseForExit } = await import('../tools/computerUseManager.js');
                await stopComputerUseForExit(2_000);
            } catch (err) {
                console.error('[alma-server] Could not stop the computer-use helper:', err);
            }
        })();
        // Feishu/Lark bots: their lark-cli event bus goes with Alma.
        const chatBots = (async () => {
            try {
                await runningServer?.stopChatBotsForExit(4_000);
            } catch (err) {
                console.error('[alma-server] Could not stop the chat bots:', err);
            }
        })();
        await Promise.all([computerUse, chatBots]);
        hardExit(code);
    };
    process.on('SIGINT', () => void shutdown());
    process.on('SIGTERM', () => void shutdown());
    setRelaunchHandler(() => void shutdown(RELAUNCH_EXIT_CODE));
}

/** Terminal chat: the bundled TUI, attached to the running server. */
function chat(options: CliOptions): Promise<number> {
    const here = path.dirname(fileURLToPath(import.meta.url));
    const tui = path.join(here, 'tui.mjs');
    if (!existsSync(tui)) {
        console.error(`The terminal UI is missing (${tui}).`);
        return Promise.resolve(1);
    }
    return new Promise(resolve => {
        const child = spawn(process.execPath, [tui, '--no-serve'], {
            stdio: 'inherit',
            env: { ...process.env, ALMA_API_URL: `http://127.0.0.1:${options.port}` },
        });
        child.on('exit', code => resolve(code ?? 0));
        child.on('error', error => {
            console.error(`Could not start the terminal UI: ${error.message}`);
            resolve(1);
        });
    });
}

async function main() {
    const options = parseArgs(process.argv.slice(2));
    if (options.error) {
        console.error(`${options.error}\n\nRun \`alma-server --help\` for usage.`);
        process.exit(2);
    }
    switch (options.command) {
        case 'help':
            console.log(HELP_TEXT);
            return;
        case 'version':
            console.log(version);
            return;
        case 'pair':
            process.exit(await runPair(options));
            return;
        case 'unpair':
            process.exit(await runUnpair(options));
            return;
        case 'status':
            process.exit(await runStatus(options));
            return;
        case 'update':
            process.exit(await runUpdate(options));
            return;
        case 'chat':
            process.exit(await chat(options));
            return;
        case 'serve':
            await serve(options);
            return;
    }
}

main();
