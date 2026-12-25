/**
 * Installs a CosyVoice engine for Read Aloud:
 *
 *   1. a Python 3.12 venv at ~/.config/astra-app/tts/mlx/.venv (uv fetches Python),
 *      packages from requirements-cosyvoice.txt installed --no-deps (no torch);
 *   2. the engine's model repos into ~/.config/astra-app/tts/mlx/hf;
 *   3. a marker file, so a half-finished install never counts as installed.
 *
 * Progress goes out on `events` as `engine-progress` / `engine-ready` /
 * `engine-error`, each carrying `engine`.
 */

import * as fs from 'fs';
import * as path from 'path';
import { spawn } from 'child_process';
import type { EventEmitter } from 'events';
import { resolveUvPath } from '../../tts-python';
import { MLX_ENGINES, engineMarker, mlxHfHome, mlxRoot, mlxSupported, mlxVenvDir, venvMarker, venvPython, type MlxEngineId } from './engines';
import { mlxResourceDir } from './resources';

export interface InstallState {
    phase: 'runtime' | 'download';
    downloaded: number;
    total: number;
}

const installs = new Map<MlxEngineId, { state: InstallState; abort: AbortController; done: Promise<void> }>();

export function installState(id: MlxEngineId): InstallState | null {
    return installs.get(id)?.state ?? null;
}

/** Proxy settings (Settings → Network) as env vars for uv and huggingface_hub. */
export function proxyEnvFromSettings(
    proxy: { enabled?: boolean; host?: string; port?: number | string; username?: string; password?: string; type?: string } | undefined
): NodeJS.ProcessEnv {
    const env: NodeJS.ProcessEnv = { ...process.env };
    if (proxy?.enabled && proxy.host && proxy.port) {
        const auth = proxy.username ? `${proxy.username}:${proxy.password || ''}@` : '';
        const scheme = proxy.type === 'socks5' ? 'socks5' : proxy.type || 'http';
        const url = `${scheme}://${auth}${proxy.host}:${proxy.port}`;
        env.HTTP_PROXY = url;
        env.HTTPS_PROXY = url;
        env.http_proxy = url;
        env.https_proxy = url;
    }
    env.HF_HUB_ENABLE_HF_TRANSFER = '0';
    return env;
}

function run(cmd: string, args: string[], env: NodeJS.ProcessEnv, signal: AbortSignal, onLine?: (line: string) => void): Promise<void> {
    return new Promise((resolve, reject) => {
        const proc = spawn(cmd, args, { env, stdio: ['ignore', 'pipe', 'pipe'] });
        const onAbort = () => proc.kill();
        signal.addEventListener('abort', onAbort, { once: true });
        let tail = '';
        let buf = '';
        proc.stdout.on('data', (d: Buffer) => {
            buf += d.toString();
            const lines = buf.split('\n');
            buf = lines.pop() ?? '';
            for (const l of lines) if (l.trim()) onLine?.(l.trim());
        });
        proc.stderr.on('data', (d: Buffer) => {
            tail = (tail + d.toString()).slice(-1500);
        });
        proc.on('error', reject);
        proc.on('close', code => {
            signal.removeEventListener('abort', onAbort);
            if (signal.aborted) reject(new Error('cancelled'));
            else if (code === 0) resolve();
            else reject(new Error(tail.trim().split('\n').slice(-3).join(' ') || `${path.basename(cmd)} exited ${code}`));
        });
    });
}

async function ensureRuntime(env: NodeJS.ProcessEnv, signal: AbortSignal): Promise<void> {
    const venv = mlxVenvDir();
    const python = venvPython(venv);
    if (fs.existsSync(python) && fs.existsSync(venvMarker())) return;
    const uv = resolveUvPath();
    if (!uv) throw new Error('uv is missing from the app bundle');
    const res = mlxResourceDir();
    if (!res) throw new Error('speech runtime files are missing from the app bundle');
    // UV_NO_CONFIG: the bundled uv must not read the user's uv.toml — a setting
    // it can't parse (a relative exclude-newer like "0 days") fails the install.
    const uvEnv = { ...env, UV_NO_CONFIG: '1', UV_PYTHON_INSTALL_DIR: path.join(mlxRoot(), 'python') };
    fs.mkdirSync(mlxRoot(), { recursive: true });
    if (!fs.existsSync(python)) {
        await run(uv, ['venv', '--python', '3.12', '--python-preference', 'only-managed', venv], uvEnv, signal);
    }
    await run(uv, ['pip', 'install', '--no-deps', '-r', path.join(res, 'requirements-cosyvoice.txt'), '--python', python], uvEnv, signal);
    fs.writeFileSync(venvMarker(), new Date().toISOString());
}

/** Install (or finish installing) an engine. Resolves when it can read. */
export function installEngine(id: MlxEngineId, env: NodeJS.ProcessEnv, events: EventEmitter): Promise<void> {
    const existing = installs.get(id);
    if (existing) return existing.done;
    const spec = MLX_ENGINES[id];
    if (!spec.installable) return Promise.reject(new Error(`${id} can't be installed here`));
    if (!mlxSupported()) return Promise.reject(new Error('needs an Apple Silicon Mac'));

    const abort = new AbortController();
    const state: InstallState = { phase: 'runtime', downloaded: 0, total: spec.approxBytes };
    const emit = () => events.emit('engine-progress', { engine: id, ...state });

    const done = (async () => {
        emit();
        await ensureRuntime(env, abort.signal);
        state.phase = 'download';
        emit();
        const res = mlxResourceDir()!;
        fs.mkdirSync(mlxHfHome(), { recursive: true });
        await run(
            venvPython(mlxVenvDir()),
            [path.join(res, 'download_repos.py'), String(Math.round(spec.approxBytes)), ...spec.repos],
            { ...env, HF_HOME: mlxHfHome(), PYTHONNOUSERSITE: '1' },
            abort.signal,
            line => {
                let msg: { status?: string; downloaded?: number; total?: number; message?: string };
                try {
                    msg = JSON.parse(line);
                } catch {
                    return;
                }
                if (msg.status === 'downloading') {
                    state.downloaded = msg.downloaded ?? state.downloaded;
                    state.total = msg.total || state.total;
                    emit();
                }
            }
        );
        fs.writeFileSync(engineMarker(id), new Date().toISOString());
    })();

    installs.set(id, { state, abort, done });
    done.then(
        () => {
            installs.delete(id);
            events.emit('engine-ready', { engine: id });
        },
        err => {
            installs.delete(id);
            const message = err instanceof Error ? err.message : String(err);
            events.emit(message === 'cancelled' ? 'engine-cancelled' : 'engine-error', { engine: id, message });
        }
    );
    return done;
}

export function cancelInstall(id: MlxEngineId): void {
    installs.get(id)?.abort.abort();
}

/** Remove an engine's models. The shared runtime stays unless nothing uses it. */
export function removeEngine(id: MlxEngineId): void {
    cancelInstall(id);
    fs.rmSync(engineMarker(id), { force: true });
    for (const repo of MLX_ENGINES[id].repos) {
        fs.rmSync(path.join(mlxHfHome(), 'hub', `models--${repo.replace('/', '--')}`), { recursive: true, force: true });
    }
    const anyLeft = installs.size > 0 || (Object.keys(MLX_ENGINES) as MlxEngineId[]).some(e => MLX_ENGINES[e].installable && fs.existsSync(engineMarker(e)));
    if (!anyLeft) fs.rmSync(mlxRoot(), { recursive: true, force: true });
}
