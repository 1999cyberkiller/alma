/**
 * The reference voice the CosyVoice engines clone.
 *
 *   default  the bundled zh-female clip + its transcript → zero-shot
 *   custom   a clip the user picked (Settings → Read Aloud):
 *              with a transcript    → zero-shot (closest to the clip)
 *              without a transcript → cross-lingual (timbre only)
 *
 * Uploaded clips are copied under ~/.config/astra-app/tts/voices, so the setting never
 * points at a file the user later moves, and removing an engine (which may wipe
 * the MLX root) keeps the clip.
 */

import * as crypto from 'crypto';
import * as fs from 'fs';
import * as path from 'path';
import { ttsRoot } from './engines';

/** What the worker can decode with soundfile (libsndfile), no ffmpeg needed. */
export const REFERENCE_AUDIO_EXTENSIONS = ['wav', 'mp3', 'flac', 'ogg'] as const;
export const MAX_REFERENCE_BYTES = 30 * 1024 * 1024;

export interface ReferenceVoiceSetting {
    refAudioPath?: string;
    refText?: string;
}

export interface ReferenceVoice {
    audioPath: string;
    /** Transcript of the clip, or null → cross-lingual. */
    text: string | null;
    custom: boolean;
}

export function customVoicesDir(): string {
    return path.join(ttsRoot(), 'voices');
}

const bundledText = new Map<string, string>();

export function bundledVoice(resDir: string): ReferenceVoice {
    const audioPath = path.join(resDir, 'voices', 'zh-female.wav');
    let text = bundledText.get(resDir);
    if (text === undefined) {
        text = fs.readFileSync(path.join(resDir, 'voices', 'zh-female.txt'), 'utf-8').trim();
        bundledText.set(resDir, text);
    }
    return { audioPath, text, custom: false };
}

/** The clip to clone: the user's when it is still on disk, else the bundled one. */
export function resolveReferenceVoice(resDir: string, setting: ReferenceVoiceSetting | undefined): ReferenceVoice {
    const custom = setting?.refAudioPath;
    if (custom && fs.existsSync(custom)) {
        const text = setting?.refText?.trim();
        return { audioPath: custom, text: text ? text : null, custom: true };
    }
    return bundledVoice(resDir);
}

/** Worker args for a reference: no transcript → cross-lingual. */
export function voiceArgs(voice: ReferenceVoice): string[] {
    const args = ['--ref-audio', voice.audioPath];
    if (voice.text) args.push('--ref-text', voice.text);
    return args;
}

/** Identity of a voice, to restart a worker loaded with another one. */
export function voiceKey(v: ReferenceVoice): string {
    return `${v.audioPath}\n${v.text ?? ''}`;
}

/** Store an uploaded clip (by content hash) and drop the previous custom clip. */
export function saveReferenceAudio(fileName: string, data: Buffer, dir: string = customVoicesDir()): string {
    const ext = path.extname(fileName).slice(1).toLowerCase();
    if (!(REFERENCE_AUDIO_EXTENSIONS as readonly string[]).includes(ext)) {
        throw new Error(`unsupported audio type: .${ext || '?'} (use ${REFERENCE_AUDIO_EXTENSIONS.join(', ')})`);
    }
    if (data.length === 0) throw new Error('the audio file is empty');
    if (data.length > MAX_REFERENCE_BYTES) throw new Error('the audio file is too large (max 30 MB)');
    fs.mkdirSync(dir, { recursive: true });
    const name = `custom-${crypto.createHash('sha256').update(data).digest('hex').slice(0, 12)}.${ext}`;
    const dest = path.join(dir, name);
    if (!fs.existsSync(dest)) {
        const tmp = `${dest}.part`;
        fs.writeFileSync(tmp, data);
        fs.renameSync(tmp, dest);
    }
    for (const f of fs.readdirSync(dir)) {
        if (f.startsWith('custom-') && f !== name) fs.rmSync(path.join(dir, f), { force: true });
    }
    return dest;
}
