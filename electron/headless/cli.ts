/**
 * `alma-server` command line: argument parsing and the commands that talk to
 * a running server over its loopback API (pairing a phone, status).
 *
 * Kept free of server imports so `alma-server pair` / `status` / `--help`
 * start instantly and never open the database a running server owns.
 */

export const DEFAULT_PORT = 24001;
export const DEFAULT_RELAY_URL = 'https://relay.alma.now';
export const RELAY_TOKEN_PAGE = 'https://community.alma.now/connect-desktop';

export type CliCommand = 'serve' | 'pair' | 'unpair' | 'status' | 'chat' | 'update' | 'help' | 'version';

export interface CliOptions {
    command: CliCommand;
    port: number;
    dataDir?: string;
    token?: string;
    relay?: string;
    e2e: boolean;
    newCode: boolean;
    /** update: only report whether a newer version is out. */
    checkOnly: boolean;
    /** serve: running as a managed background daemon (launchd / systemd). */
    daemon: boolean;
    error?: string;
}

const COMMANDS = new Set<CliCommand>(['serve', 'pair', 'unpair', 'status', 'chat', 'update', 'help', 'version']);

export function parseArgs(argv: string[], env: Record<string, string | undefined> = process.env): CliOptions {
    const envPort = Number.parseInt(env.ALMA_PORT || '', 10);
    const daemonEnv = (env.ALMA_DAEMON || '').trim().toLowerCase();
    const options: CliOptions = {
        command: 'serve',
        port: Number.isFinite(envPort) && envPort > 0 ? envPort : DEFAULT_PORT,
        dataDir: env.ALMA_DATA_DIR || undefined,
        e2e: true,
        newCode: false,
        checkOnly: false,
        daemon: daemonEnv === '1' || daemonEnv === 'true' || daemonEnv === 'yes',
    };
    let commandSeen = false;
    for (let i = 0; i < argv.length; i++) {
        const arg = argv[i];
        const [flag, inline] = arg.startsWith('--') && arg.includes('=') ? [arg.slice(0, arg.indexOf('=')), arg.slice(arg.indexOf('=') + 1)] : [arg, undefined];
        const value = (): string | undefined => {
            if (inline !== undefined) return inline;
            const next = argv[i + 1];
            if (next === undefined || next.startsWith('--')) return undefined;
            i++;
            return next;
        };
        switch (flag) {
            case '-h':
            case '--help':
                options.command = 'help';
                return options;
            case '-v':
            case '--version':
                options.command = 'version';
                return options;
            case '-p':
            case '--port': {
                const port = Number.parseInt(value() || '', 10);
                if (!Number.isFinite(port) || port <= 0 || port > 65535) return { ...options, error: `${flag} needs a port number` };
                options.port = port;
                break;
            }
            case '--data-dir': {
                const dir = value();
                if (!dir) return { ...options, error: '--data-dir needs a directory' };
                options.dataDir = dir;
                break;
            }
            case '--token': {
                const token = value();
                if (!token) return { ...options, error: '--token needs the token from ' + RELAY_TOKEN_PAGE };
                options.token = token;
                break;
            }
            case '--relay': {
                const relay = value();
                if (!relay || !/^https?:\/\//.test(relay)) return { ...options, error: '--relay needs a URL starting with http:// or https://' };
                options.relay = relay.replace(/\/+$/, '');
                break;
            }
            case '--no-e2e':
                options.e2e = false;
                break;
            case '--new-code':
                options.newCode = true;
                break;
            case '--check':
                options.checkOnly = true;
                break;
            case '--daemon':
                options.daemon = true;
                break;
            default:
                if (!arg.startsWith('-') && !commandSeen && COMMANDS.has(arg as CliCommand)) {
                    options.command = arg as CliCommand;
                    commandSeen = true;
                } else {
                    return { ...options, error: `Unknown ${arg.startsWith('-') ? 'option' : 'command'}: ${arg}` };
                }
        }
    }
    return options;
}

export const HELP_TEXT = `Alma server: run Alma without a desktop, and chat with it from your phone,
a browser or a terminal.

Usage:
  alma-server [serve]            Start the server in the foreground
  alma-server pair               Connect the running server to the relay and
                                 print a QR code to scan with the Alma iOS app
  alma-server unpair             Stop accepting phones through the relay
  alma-server status             Show whether the server and relay are up
  alma-server chat               Chat in this terminal
  alma-server update             Update the running server to the latest
                                 release now and restart it into it

Options:
  -p, --port <port>      Loopback port of the API and web UI (default ${DEFAULT_PORT}, env ALMA_PORT)
      --data-dir <dir>   Where threads and settings live (env ALMA_DATA_DIR,
                         default ~/.local/share/duruo)
      --daemon           serve: run as a background OS daemon (env ALMA_DAEMON=1)
      --token <token>    pair: relay token from ${RELAY_TOKEN_PAGE}
      --relay <url>      pair: a self-hosted relay instead of ${DEFAULT_RELAY_URL}
      --no-e2e           pair: turn off end-to-end encryption (not recommended)
      --new-code         pair: issue a new pairing code; phones paired before must scan again
      --check            update: only say whether a newer version is out
  -h, --help             Show this help
  -v, --version          Show the version

The server listens on 127.0.0.1 only. To open the web UI from your own
computer, forward the port over SSH:

  ssh -N -L ${DEFAULT_PORT}:127.0.0.1:${DEFAULT_PORT} you@your-server
  then open http://127.0.0.1:${DEFAULT_PORT}

Environment:
  ALMA_TOOL_APPROVAL     auto (default): run tools without asking;
                         ask: ask the open web UI or the paired phone,
                         deny when neither is connected;
                         deny: refuse tools that need approval
  ALMA_ALLOWED_ORIGINS   web pages that may use the API besides the server's
                         own (https://alma.example.com, comma-separated)
`;

// ---------------------------------------------------------------------------
// Commands against a running server
// ---------------------------------------------------------------------------

export interface RelayStatus {
    enabled: boolean;
    serverUrl: string;
    e2eEncryption: boolean;
    connectUrl: string | null;
    pairingLink: string | null;
    hasToken: boolean;
    accountEmail: string | null;
    state: string;
    lastError: string | null;
    phones?: { connectedNow: boolean; devices: unknown[] };
}

type Print = (line?: string) => void;

class ServerUnreachableError extends Error {}

async function api<T>(port: number, method: 'GET' | 'POST', path: string, body?: unknown, timeoutMs = 15_000): Promise<T> {
    let res: Response;
    try {
        res = await fetch(`http://127.0.0.1:${port}${path}`, {
            method,
            headers: body === undefined ? undefined : { 'content-type': 'application/json' },
            body: body === undefined ? undefined : JSON.stringify(body),
            signal: AbortSignal.timeout(timeoutMs),
        });
    } catch {
        // Connection refused / timed out: nothing is listening there.
        throw new ServerUnreachableError(`No Alma server is answering on 127.0.0.1:${port}.`);
    }
    const text = await res.text();
    let data: unknown = null;
    try {
        data = text ? JSON.parse(text) : null;
    } catch {
        // Not JSON (e.g. another program on this port); report the status below.
    }
    if (!res.ok) {
        const message = (data as { error?: string } | null)?.error || `HTTP ${res.status}`;
        throw new Error(message);
    }
    return data as T;
}

function unreachableHint(port: number): string {
    return `Start it first with \`alma-server\`${port === DEFAULT_PORT ? '' : ` --port ${port}`} (or as a service), then run this again.`;
}

async function waitForRelay(port: number, timeoutMs: number): Promise<RelayStatus> {
    const deadline = Date.now() + timeoutMs;
    let status = await api<RelayStatus>(port, 'GET', '/api/mobile-relay/status');
    while (status.state !== 'connected' && Date.now() < deadline) {
        if (status.state === 'error' && status.lastError && /401|token|unauthori/i.test(status.lastError)) break;
        await new Promise(resolve => setTimeout(resolve, 500));
        status = await api<RelayStatus>(port, 'GET', '/api/mobile-relay/status');
    }
    return status;
}

export async function renderQr(text: string): Promise<string> {
    const QRCode = (await import('qrcode')).default;
    return QRCode.toString(text, { type: 'terminal', small: true, errorCorrectionLevel: 'L' });
}

export async function runPair(options: CliOptions, print: Print = console.log): Promise<number> {
    const { port } = options;
    try {
        let status = await api<RelayStatus>(port, 'GET', '/api/mobile-relay/status');
        const relay = options.relay || status.serverUrl || DEFAULT_RELAY_URL;
        const usesPublicRelay = relay === DEFAULT_RELAY_URL;

        if (options.token) {
            status = await api<RelayStatus>(port, 'POST', '/api/mobile-relay/token', { relayToken: options.token });
        }
        if (usesPublicRelay && !status.hasToken) {
            print('The public relay needs a relay token tied to your Alma account.');
            print();
            print(`  1. Open ${RELAY_TOKEN_PAGE} on any device and sign in.`);
            print('  2. Generate a token and copy it.');
            print('  3. Run:  alma-server pair --token <token>');
            print();
            print(`Running your own relay instead? Use --relay <url> (see https://github.com/yetone/alma-relay).`);
            return 2;
        }

        await api<RelayStatus>(port, 'POST', '/api/mobile-relay/enable', { serverUrl: relay, e2eEncryption: options.e2e });
        if (options.newCode) await api<RelayStatus>(port, 'POST', '/api/mobile-relay/regenerate');

        print(`Connecting to ${relay} …`);
        status = await waitForRelay(port, 20_000);
        if (status.state !== 'connected') {
            print(`The relay did not accept this server (${status.state}${status.lastError ? `: ${status.lastError}` : ''}).`);
            if (usesPublicRelay) print(`If the token expired, get a new one at ${RELAY_TOKEN_PAGE} and run: alma-server pair --token <token>`);
            return 1;
        }
        if (!status.pairingLink) {
            print('The relay is connected but no pairing link was issued; try `alma-server pair --new-code`.');
            return 1;
        }

        print();
        print("Scan this with the Alma iOS app's QR scanner, or with the iPhone Camera:");
        print();
        print(await renderQr(status.pairingLink));
        print('Or paste this link into the app:');
        print();
        print(`  ${status.pairingLink}`);
        print();
        print(
            status.e2eEncryption
                ? 'End-to-end encrypted: the relay only forwards ciphertext. Anyone holding this link can use this server; keep it private.'
                : 'Encryption is OFF: the relay can read this traffic. Anyone holding this link can use this server; keep it private.'
        );
        print('To revoke every paired phone, run: alma-server pair --new-code');
        return 0;
    } catch (error) {
        if (error instanceof ServerUnreachableError) {
            print(error.message);
            print(unreachableHint(port));
            return 1;
        }
        print(`Pairing failed: ${error instanceof Error ? error.message : String(error)}`);
        return 1;
    }
}

export async function runUnpair(options: CliOptions, print: Print = console.log): Promise<number> {
    try {
        await api<RelayStatus>(options.port, 'POST', '/api/mobile-relay/disable');
        print('The relay is off; phones can no longer reach this server. Run `alma-server pair` to turn it back on.');
        return 0;
    } catch (error) {
        print(error instanceof Error ? error.message : String(error));
        if (error instanceof ServerUnreachableError) print(unreachableHint(options.port));
        return 1;
    }
}

export async function runStatus(options: CliOptions, print: Print = console.log): Promise<number> {
    const { port } = options;
    try {
        await api<unknown>(port, 'GET', '/api/health');
    } catch (error) {
        print(error instanceof Error ? error.message : String(error));
        print(unreachableHint(port));
        return 1;
    }
    print(`Server   running on http://127.0.0.1:${port}`);
    try {
        const status = await api<RelayStatus>(port, 'GET', '/api/mobile-relay/status');
        if (!status.enabled) {
            print('Relay    off (run `alma-server pair` to reach this server from your phone)');
        } else {
            const detail = status.state === 'connected' ? 'connected' : `${status.state}${status.lastError ? ` (${status.lastError})` : ''}`;
            print(`Relay    ${detail} via ${status.serverUrl}${status.e2eEncryption ? ', end-to-end encrypted' : ''}`);
            if (status.accountEmail) print(`Account  ${status.accountEmail}`);
            if (status.phones) {
                const count = status.phones.devices.length;
                print(`Phones   ${status.phones.connectedNow ? 'one connected now' : 'none connected now'}; ${count} registered for notifications`);
            }
        }
    } catch (error) {
        print(`Relay    unknown (${error instanceof Error ? error.message : String(error)})`);
    }
    return 0;
}

// ---------------------------------------------------------------------------
// alma-server update (Discord: -。-: "alma-server could use an update command
// too; today only alma has one, and the server is updated by downloading the
// package by hand"). The running server's self-updater (self-update.ts) does
// the work: check, download and verify, then restart into the new copy.
// ---------------------------------------------------------------------------

interface UpdateCheck {
    status: string;
    version?: string;
    message?: string;
}

interface UpdateInfo {
    version?: string;
    autoUpdateSupported?: boolean;
    autoUpdateStatus?: { status?: string; detail?: string };
}

export const MANUAL_UPDATE_HINT =
    'Download alma-server-<version>-linux-<arch>.tar.gz from https://github.com/yetone/alma-releases/releases/latest and unpack it over the old copy.';

export interface UpdateDeps {
    sleep: (ms: number) => Promise<void>;
    /** How long to wait for the server to come back on the new version. */
    restartTimeoutMs: number;
}

const defaultUpdateDeps: UpdateDeps = {
    sleep: ms => new Promise(resolve => setTimeout(resolve, ms)),
    restartTimeoutMs: 120_000,
};

export async function runUpdate(options: CliOptions, print: Print = console.log, deps: UpdateDeps = defaultUpdateDeps): Promise<number> {
    const { port } = options;
    let current: string | undefined;
    try {
        const info = await api<UpdateInfo>(port, 'GET', '/api/update/status');
        current = info?.version;
        if (info && info.autoUpdateSupported === false) {
            print(`This server (${current ? `Alma ${current}` : 'Alma'}) can't update itself: ${info.autoUpdateStatus?.detail || 'it was not started by the alma-server package launcher'}.`);
            print(MANUAL_UPDATE_HINT);
            return 1;
        }
        print(`Checking for updates (now ${current ? `Alma ${current}` : 'unknown version'}) …`);
        const check = await api<UpdateCheck>(port, 'POST', '/api/update/check', undefined, 60_000);
        if (check.status === 'update-not-available') {
            print(`Already up to date${current ? ` (Alma ${current})` : ''}.`);
            return 0;
        }
        if (check.status !== 'update-available' && check.status !== 'update-downloaded') {
            print(`Can't update: ${check.message || check.status}.`);
            if (check.status === 'unsupported' || check.status === 'unavailable') print(MANUAL_UPDATE_HINT);
            return 1;
        }
        const target = check.version;
        if (options.checkOnly) {
            print(`Alma ${target} is available. Run \`alma-server update\` to install it.`);
            return 0;
        }
        if (check.status === 'update-available') {
            print(`Downloading Alma ${target} …`);
            const dl = await api<{ success: boolean; error?: string }>(port, 'POST', '/api/update/download', undefined, 15 * 60_000);
            if (!dl?.success) {
                print(`Download failed: ${dl?.error || 'unknown error'}`);
                return 1;
            }
        }
        print(`Restarting into Alma ${target} …`);
        const install = await api<{ status: string }>(port, 'POST', '/api/update/install');
        if (install?.status !== 'installing') {
            print(`The server did not restart (${install?.status || 'no answer'}). Try again in a moment.`);
            return 1;
        }
        const deadline = Date.now() + deps.restartTimeoutMs;
        while (Date.now() < deadline) {
            await deps.sleep(1000);
            try {
                const now = await api<UpdateInfo>(port, 'GET', '/api/update/status', undefined, 5_000);
                if (now?.version && now.version === target) {
                    print(`Updated to Alma ${target}.`);
                    return 0;
                }
            } catch {
                // Down while it restarts.
            }
        }
        print(`The server has not come back on Alma ${target} yet. Check \`alma-server status\`, and the service's log if it stays down.`);
        return 1;
    } catch (error) {
        print(error instanceof Error ? error.message : String(error));
        if (error instanceof ServerUnreachableError) print(unreachableHint(port));
        return 1;
    }
}
