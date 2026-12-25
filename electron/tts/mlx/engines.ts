/**
 * The Read Aloud speech engines and where each one lives on disk.
 *
 *   sherpa      MeloTTS / Kokoro via sherpa-onnx (bun worker). Every platform,
 *               small, always the last resort.
 *   cosyvoice2  CosyVoice2-0.5B (8-bit MLX), zero-shot from a bundled clip.
 *   cosyvoice3  Fun-CosyVoice3-0.5B (8-bit MLX), same clip.
 *   qwen3       Qwen3-TTS 1.7B CustomVoice in the older "local TTS" venv
 *               (~/.config/astra-app/tts/.venv); only offered where it is installed.
 *
 * The MLX engines run only on Apple Silicon macOS.
 */

import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';

export type SpeechEngineId = 'sherpa' | 'cosyvoice2' | 'cosyvoice3' | 'qwen3';
export type MlxEngineId = Exclude<SpeechEngineId, 'sherpa'>;

export const SPEECH_ENGINE_IDS: SpeechEngineId[] = ['cosyvoice2', 'cosyvoice3', 'qwen3', 'sherpa'];
export const MLX_ENGINE_IDS: MlxEngineId[] = ['cosyvoice2', 'cosyvoice3', 'qwen3'];

/** Unset setting → this engine (sherpa where MLX can't run). */
export const DEFAULT_MLX_ENGINE: MlxEngineId = 'cosyvoice2';

export interface MlxEngineSpec {
    id: MlxEngineId;
    /** Hugging Face repos the engine needs, model first. */
    repos: string[];
    /** Approximate download size, for progress before the server reports one. */
    approxBytes: number;
    /** Installable from Read Aloud settings (qwen3 comes from the older local-TTS setup). */
    installable: boolean;
}

const GB = 1024 * 1024 * 1024;

export const MLX_ENGINES: Record<MlxEngineId, MlxEngineSpec> = {
    cosyvoice2: {
        id: 'cosyvoice2',
        repos: ['mlx-community/CosyVoice2-0.5B-8bit', 'mlx-community/S3TokenizerV2'],
        approxBytes: Math.round(1.45 * GB),
        installable: true,
    },
    cosyvoice3: {
        id: 'cosyvoice3',
        repos: ['mlx-community/Fun-CosyVoice3-0.5B-2512-8bit', 'mlx-community/S3TokenizerV3'],
        approxBytes: Math.round(2.3 * GB),
        installable: true,
    },
    qwen3: {
        id: 'qwen3',
        repos: [],
        approxBytes: Math.round(2.9 * GB),
        installable: false,
    },
};

export function isSpeechEngineId(v: unknown): v is SpeechEngineId {
    return typeof v === 'string' && (SPEECH_ENGINE_IDS as string[]).includes(v);
}

export function isMlxEngineId(v: unknown): v is MlxEngineId {
    return typeof v === 'string' && (MLX_ENGINE_IDS as string[]).includes(v);
}

/** MLX needs Apple Silicon macOS. */
export function mlxSupported(platform: string = process.platform, arch: string = process.arch): boolean {
    return platform === 'darwin' && arch === 'arm64';
}

/**
 * `ALMA_TTS_ENGINE` overrides the `tts.engine` setting: an engine id, or
 * `auto` for the default. Unset or unknown → null (the setting decides).
 */
export function engineOverride(env: NodeJS.ProcessEnv = process.env): SpeechEngineId | 'auto' | null {
    const v = env.ALMA_TTS_ENGINE?.trim().toLowerCase();
    if (!v) return null;
    if (v === 'auto') return 'auto';
    return isSpeechEngineId(v) ? v : null;
}

/** The setting value after the env override. */
export function effectiveEngineSetting(setting: unknown, env: NodeJS.ProcessEnv = process.env): unknown {
    const o = engineOverride(env);
    if (o === 'auto') return undefined;
    return o ?? setting;
}

/** The engine Read Aloud should use for a `tts.engine` setting value. */
export function preferredEngine(setting: unknown, platform: string = process.platform, arch: string = process.arch): SpeechEngineId {
    if (!mlxSupported(platform, arch)) return 'sherpa';
    if (isSpeechEngineId(setting)) return setting;
    return DEFAULT_MLX_ENGINE;
}

// ── Disk layout ───────────────────────────────────────────────────────────────

export function ttsRoot(): string {
    return path.join(os.homedir(), '.config', 'astra-app', 'tts');
}

/** Shared by cosyvoice2 and cosyvoice3: one venv, one HF cache. */
export function mlxRoot(): string {
    return path.join(ttsRoot(), 'mlx');
}

export function mlxVenvDir(): string {
    return path.join(mlxRoot(), '.venv');
}

export function mlxHfHome(): string {
    return path.join(mlxRoot(), 'hf');
}

export function venvPython(venvDir: string): string {
    return path.join(venvDir, 'bin', 'python3');
}

/** Marker written after the engine's model repos finished downloading. */
export function engineMarker(id: MlxEngineId): string {
    return path.join(mlxRoot(), `.${id}-installed`);
}

/** Marker written after the CosyVoice venv's packages installed. */
export function venvMarker(): string {
    return path.join(mlxVenvDir(), '.deps-installed');
}

/** Snapshot dir of a repo in an HF cache (`<hf>/hub/models--org--name/snapshots/<rev>`). */
export function hfSnapshotDir(hfHome: string, repo: string): string | null {
    const snaps = path.join(hfHome, 'hub', `models--${repo.replace('/', '--')}`, 'snapshots');
    try {
        const revs = fs.readdirSync(snaps).filter(f => !f.startsWith('.'));
        return revs.length > 0 ? path.join(snaps, revs[0]) : null;
    } catch {
        return null;
    }
}

/** The older local-TTS (Qwen3) install, set up by POST /api/tts/setup. */
export function qwen3Paths(): { python: string; modelDir: string } {
    const root = ttsRoot();
    return { python: venvPython(path.join(root, '.venv')), modelDir: path.join(root, 'models', 'CustomVoice-1.7B') };
}

function hasWeights(dir: string, depth = 0): boolean {
    if (depth > 4) return false;
    let entries: fs.Dirent[];
    try {
        entries = fs.readdirSync(dir, { withFileTypes: true });
    } catch {
        return false;
    }
    for (const e of entries) {
        if (e.isFile() && /\.(safetensors|npz)$/.test(e.name)) return true;
        if ((e.isDirectory() || e.isSymbolicLink()) && !e.name.startsWith('.') && hasWeights(path.join(dir, e.name), depth + 1)) return true;
    }
    return false;
}

/** The model dir handed to the worker, or null when the model isn't there. */
export function engineModelDir(id: MlxEngineId): string | null {
    if (id === 'qwen3') {
        const { modelDir } = qwen3Paths();
        const snaps = path.join(modelDir, 'snapshots');
        const dir = fs.existsSync(snaps) ? (hfFirstChild(snaps) ?? modelDir) : modelDir;
        return hasWeights(dir) ? dir : null;
    }
    return hfSnapshotDir(mlxHfHome(), MLX_ENGINES[id].repos[0]);
}

function hfFirstChild(dir: string): string | null {
    try {
        const c = fs.readdirSync(dir).filter(f => !f.startsWith('.'));
        return c.length > 0 ? path.join(dir, c[0]) : null;
    } catch {
        return null;
    }
}

/** Everything the engine needs is on disk. */
export function engineInstalled(id: MlxEngineId): boolean {
    if (id === 'qwen3') {
        const { python } = qwen3Paths();
        return fs.existsSync(python) && fs.existsSync(path.join(ttsRoot(), '.venv', '.deps-installed')) && engineModelDir('qwen3') !== null;
    }
    return fs.existsSync(venvPython(mlxVenvDir())) && fs.existsSync(venvMarker()) && fs.existsSync(engineMarker(id)) && engineModelDir(id) !== null;
}
