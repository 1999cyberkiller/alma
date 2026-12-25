import { spawn, type ChildProcessWithoutNullStreams } from 'node:child_process';
import { createHash } from 'node:crypto';
import readline from 'node:readline';
import daemonSource from './alma-remote-daemon.mjs?raw';
import { buildSshArgs, sshBin, getRemoteHost, classifySshError, execOnHost, reportHostStatus, resetControlMaster } from './remoteHostService';
import { shq } from './sshConfig';
import { FIND_RUNTIME, PROVISION_RUNTIME } from './findRuntime';

/**
 * Per-host lifecycle of the alma-remote daemon: a dependency-free Node script
 * bootstrapped over the SSH channel itself (no ports, nothing installed
 * system-wide) that serves filesystem RPC over ssh stdio. One persistent
 * process per host, started lazily on first file operation and restarted on
 * demand after a drop.
 */

const DAEMON_VERSION = createHash('sha256').update(daemonSource).digest('hex').slice(0, 12);
const REMOTE_DAEMON_PATH = `"$HOME"/.cache/astra-app/alma-remote-daemon-${DAEMON_VERSION}.mjs`;
const CALL_TIMEOUT_MS = 60_000;

export interface DaemonError extends Error {
    code?: string;
}

interface PendingCall {
    resolve: (value: unknown) => void;
    reject: (error: Error) => void;
    timer: NodeJS.Timeout;
}

class RemoteDaemon {
    private child: ChildProcessWithoutNullStreams | null = null;
    private pending = new Map<number, PendingCall>();
    private nextId = 1;
    private starting: Promise<void> | null = null;
    private stderrTail = '';
    home = '';
    platform = '';

    constructor(private hostId: string) {}

    async call<T = unknown>(method: string, params?: Record<string, unknown>, timeoutMs = CALL_TIMEOUT_MS): Promise<T> {
        await this.ensureStarted();
        const child = this.child;
        if (!child) throw new Error('Remote daemon is not running');
        const id = this.nextId++;
        return new Promise<T>((resolve, reject) => {
            const timer = setTimeout(() => {
                this.pending.delete(id);
                // A timed-out call means the channel is gone (the daemon replies
                // in milliseconds when alive). Kill the zombie child so the next
                // call restarts the daemon, and reset the ControlMaster so that
                // restart doesn't re-attach to the same dead master — without
                // this, every retry rides the corpse and the session can never
                // heal itself.
                this.child?.kill('SIGKILL');
                this.child = null;
                void resetControlMaster(this.hostId);
                reject(new Error(`Remote file operation timed out (${method}) — the SSH connection may have dropped.`));
            }, timeoutMs);
            this.pending.set(id, { resolve: resolve as (v: unknown) => void, reject, timer });
            child.stdin.write(`${JSON.stringify({ id, method, params })}\n`, err => {
                if (err) {
                    const pending = this.pending.get(id);
                    if (pending) {
                        this.pending.delete(id);
                        clearTimeout(pending.timer);
                        reject(err);
                    }
                }
            });
        });
    }

    private async ensureStarted(): Promise<void> {
        if (this.child && this.child.exitCode === null) return;
        if (!this.starting) {
            this.starting = this.start().finally(() => {
                this.starting = null;
            });
        }
        return this.starting;
    }

    private async start(): Promise<void> {
        try {
            await this.startOnce();
        } catch (error) {
            // A missing runtime is a host-configuration problem — retrying with a
            // fresh connection cannot change it. Everything else (timeouts, drops,
            // exec failures) is most often a wedged ControlMaster: reset it and
            // give the whole sequence one fresh-handshake retry.
            // A host with no runtime gets a private Node in ~/.cache/astra-app
            // (PROVISION_RUNTIME) and one more start; when that cannot be done
            // the no-runtime message stands.
            if (error instanceof Error && error.message.includes('no Node.js or Bun runtime')) {
                if (!(await this.provisionRuntime())) throw error;
                this.child = null;
                await this.startOnce();
                return;
            }
            this.child?.kill('SIGKILL');
            this.child = null;
            await resetControlMaster(this.hostId);
            console.log(`[Remote] Daemon start failed (${error instanceof Error ? error.message : error}) — retrying with a fresh SSH connection`);
            await this.startOnce();
        }
    }

    private async startOnce(): Promise<void> {
        await this.ensureUploaded();
        const host = getRemoteHost(this.hostId);
        const runScript = `${FIND_RUNTIME}; [ -n "$RUNTIME" ] || { echo __ALMA_NO_RUNTIME__ >&2; exit 95; }; exec "$RUNTIME" ${REMOTE_DAEMON_PATH} --stdio`;
        const child = spawn(sshBin(), [...buildSshArgs(host), host.sshTarget, `sh -lc ${shq(runScript)}`], {
            stdio: ['pipe', 'pipe', 'pipe'],
            windowsHide: true,
        });
        this.child = child;
        this.stderrTail = '';

        child.stderr.on('data', chunk => {
            this.stderrTail = (this.stderrTail + chunk.toString()).slice(-2000);
        });

        const rl = readline.createInterface({ input: child.stdout, terminal: false });
        rl.on('line', line => this.handleLine(line));

        child.on('close', () => {
            // A superseded child (killed before a retry installed its
            // replacement) must not touch shared state: the pending map and the
            // child slot belong to the NEW connection by the time this fires.
            if (this.child !== child) return;
            const reason = this.stderrTail.includes('__ALMA_NO_RUNTIME__')
                ? `Remote host "${host.name}" has no Node.js or Bun runtime — file tools need one (Bash commands still work). Install node on the host to enable file editing.`
                : `SSH connection to "${host.name}" dropped${this.stderrTail.trim() ? `: ${classifySshError(this.stderrTail.trim())}` : ''}`;
            // A drop with calls in flight is a real disconnect — surface it live.
            if (this.pending.size > 0) {
                reportHostStatus(this.hostId, 'error', reason);
            }
            for (const pending of this.pending.values()) {
                clearTimeout(pending.timer);
                pending.reject(new Error(reason));
            }
            this.pending.clear();
            this.child = null;
        });

        // Wait for the ready event (or early exit) before declaring the daemon up.
        await new Promise<void>((resolve, reject) => {
            const onReady = () => {
                cleanup();
                resolve();
            };
            const onClose = (code: number | null) => {
                cleanup();
                const noRuntime = this.stderrTail.includes('__ALMA_NO_RUNTIME__') || code === 95;
                reject(
                    new Error(
                        noRuntime
                            ? `Remote host "${host.name}" has no Node.js or Bun runtime — file tools need one (Bash commands still work). Install node on the host to enable file editing.`
                            : `Failed to start remote helper on "${host.name}": ${classifySshError(this.stderrTail.trim() || `ssh exited with code ${code}`)}`
                    )
                );
            };
            const timer = setTimeout(() => {
                cleanup();
                child.kill('SIGKILL');
                reject(new Error(`Timed out starting the remote helper on "${host.name}".`));
            }, 30_000);
            const cleanup = () => {
                clearTimeout(timer);
                this.readyResolve = null;
                child.off('close', onClose);
            };
            this.readyResolve = onReady;
            child.on('close', onClose);
        });

        const hello = await this.call<{ home: string; platform: string }>('hello', {}, 15_000);
        this.home = hello.home;
        this.platform = hello.platform;
        reportHostStatus(this.hostId, 'connected');
    }

    private readyResolve: (() => void) | null = null;

    private handleLine(line: string): void {
        if (!line.trim()) return;
        let msg: { id?: number | null; event?: string; result?: unknown; error?: { code?: string; message?: string } };
        try {
            msg = JSON.parse(line);
        } catch {
            return;
        }
        if (msg.event === 'ready') {
            this.readyResolve?.();
            return;
        }
        if (typeof msg.id !== 'number') return;
        const pending = this.pending.get(msg.id);
        if (!pending) return;
        this.pending.delete(msg.id);
        clearTimeout(pending.timer);
        if (msg.error) {
            const error = new Error(msg.error.message || 'Remote file operation failed') as DaemonError;
            error.code = msg.error.code;
            pending.reject(error);
        } else {
            pending.resolve(msg.result);
        }
    }

    private async provisionRuntime(): Promise<boolean> {
        const host = getRemoteHost(this.hostId);
        console.log(`[Remote] "${host.name}" has no Node.js or Bun — installing a private Node into ~/.cache/astra-app/node`);
        try {
            const result = await execOnHost(this.hostId, PROVISION_RUNTIME, { timeoutMs: 600_000 });
            if (result.exitCode === 0) return true;
            console.log(`[Remote] Could not install Node on "${host.name}" (exit ${result.exitCode})`);
        } catch (error) {
            console.log(`[Remote] Could not install Node on "${host.name}": ${error instanceof Error ? error.message : error}`);
        }
        return false;
    }

    private async ensureUploaded(): Promise<void> {
        const check = await execOnHost(this.hostId, `[ -f ${REMOTE_DAEMON_PATH} ] && echo __ALMA_PRESENT__ || echo __ALMA_MISSING__`, { timeoutMs: 20_000 });
        if (check.stdout.includes('__ALMA_PRESENT__')) return;
        const upload = await execOnHost(
            this.hostId,
            `mkdir -p "$HOME"/.cache/astra-app && cat > ${REMOTE_DAEMON_PATH}.tmp && mv ${REMOTE_DAEMON_PATH}.tmp ${REMOTE_DAEMON_PATH}`,
            {
                stdin: daemonSource,
                timeoutMs: 30_000,
            }
        );
        if (upload.exitCode !== 0) {
            throw new Error(`Failed to upload the remote helper: ${upload.stderr.trim() || `exit ${upload.exitCode}`}`);
        }
    }

    dispose(): void {
        this.child?.kill('SIGTERM');
        this.child = null;
        // Disconnect in settings is the user's "unplug and replug" — make it
        // actually drop the multiplexed connection, not just our daemon.
        void resetControlMaster(this.hostId);
    }
}

const daemons = new Map<string, RemoteDaemon>();

export function getRemoteDaemon(hostId: string): RemoteDaemon {
    let daemon = daemons.get(hostId);
    if (!daemon) {
        daemon = new RemoteDaemon(hostId);
        daemons.set(hostId, daemon);
    }
    return daemon;
}

export function disposeRemoteDaemon(hostId: string): void {
    daemons.get(hostId)?.dispose();
    daemons.delete(hostId);
}
