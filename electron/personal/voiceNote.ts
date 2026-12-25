/**
 * Voice capsules: Telegram-style voice messages in the personal conversation.
 *
 * Any message may carry `metadata.voice`. On a user message the audio is what
 * they said and the message text is its transcript (the model reads the
 * text). On an assistant message the audio is the reply read aloud, attached
 * after the turn ends, or a voice note Alma sent on purpose
 * (`astra-app send voice`).
 *
 * The audio itself lives in the gallery cache and is fetched by its
 * server-relative URL, through the relay on the phone, like images.
 */

export interface VoiceNote {
    /** `/api/gallery/cache/<file>`: server-relative. */
    url: string;
    /** `audio/mp4` (AAC) normally; `audio/wav` or `audio/mpeg` possible. */
    mediaType: string;
    durationMs: number;
    /** 0…1 amplitudes, at most WAVEFORM_BARS. */
    waveform: number[];
}

export const WAVEFORM_BARS = 64;
/** A voice message longer than this is not a voice message. */
export const MAX_VOICE_MS = 30 * 60 * 1000;

const GALLERY_PREFIX = '/api/gallery/cache/';
const AUDIO_TYPES = new Set([
    'audio/mp4',
    'audio/m4a',
    'audio/x-m4a',
    'audio/aac',
    'audio/wav',
    'audio/x-wav',
    'audio/wave',
    'audio/mpeg',
    'audio/mp3',
    'audio/ogg',
    'audio/webm',
]);

/** The server-relative gallery path of `url` (also from a `http://localhost:<port>/…` URL), or null when it isn't one. */
export function voiceNotePath(url: unknown): string | null {
    if (typeof url !== 'string' || url.length > 512) return null;
    let p = url;
    const m = /^https?:\/\/(?:localhost|127\.0\.0\.1)(?::\d+)?(\/.*)$/i.exec(url);
    if (m) p = m[1];
    p = p.split(/[?#]/)[0];
    if (!p.startsWith(GALLERY_PREFIX)) return null;
    const name = p.slice(GALLERY_PREFIX.length);
    // One plain file name: no directories, no traversal.
    if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,159}$/.test(name) || name.includes('..')) return null;
    return GALLERY_PREFIX + name;
}

/** The cache file name a voice note's URL names. */
export function voiceNoteFileName(url: string): string | null {
    const p = voiceNotePath(url);
    return p ? p.slice(GALLERY_PREFIX.length) : null;
}

/** `values` averaged into at most `bars` buckets, scaled so the loudest is 1. */
export function downsampleWaveform(values: ArrayLike<number>, bars = WAVEFORM_BARS): number[] {
    const n = values.length;
    if (n === 0 || bars <= 0) return [];
    const count = Math.min(bars, n);
    const out: number[] = [];
    for (let i = 0; i < count; i++) {
        const from = Math.floor((i * n) / count);
        const to = Math.max(from + 1, Math.floor(((i + 1) * n) / count));
        let sum = 0;
        for (let j = from; j < to; j++) sum += Math.abs(values[j] || 0);
        out.push(sum / (to - from));
    }
    const peak = Math.max(...out);
    if (!(peak > 0)) return out.map(() => 0);
    return out.map(v => Math.round((v / peak) * 1000) / 1000);
}

/**
 * A well-formed voice note from untrusted input (a client's metadata, an old
 * row), or undefined. Clips the waveform and rounds what needs rounding.
 */
export function normalizeVoiceNote(raw: unknown): VoiceNote | undefined {
    if (!raw || typeof raw !== 'object') return undefined;
    const r = raw as Record<string, unknown>;
    const url = voiceNotePath(r.url);
    if (!url) return undefined;
    const mediaType = typeof r.mediaType === 'string' ? r.mediaType.toLowerCase().split(';')[0].trim() : '';
    if (!AUDIO_TYPES.has(mediaType)) return undefined;
    const d = typeof r.durationMs === 'number' && Number.isFinite(r.durationMs) ? Math.round(r.durationMs) : 0;
    const durationMs = Math.min(MAX_VOICE_MS, Math.max(0, d));
    const wf = Array.isArray(r.waveform) ? r.waveform.slice(0, 4096) : [];
    const nums = wf.map(v => (typeof v === 'number' && Number.isFinite(v) ? Math.min(1, Math.max(0, v)) : 0));
    const waveform = nums.length > WAVEFORM_BARS ? downsampleWaveform(nums) : nums.map(v => Math.round(v * 1000) / 1000);
    return { url, mediaType, durationMs, waveform };
}

/** `metadata` with its `voice` validated (dropped when malformed). */
export function withNormalizedVoice<T extends Record<string, unknown> | undefined>(metadata: T): T {
    if (!metadata || !('voice' in metadata)) return metadata;
    const { voice, ...rest } = metadata;
    const normalized = normalizeVoiceNote(voice);
    return (normalized ? { ...rest, voice: normalized } : rest) as T;
}

/** The voice note on a stored message's metadata, if any. */
export function voiceOf(metadata: unknown): VoiceNote | undefined {
    if (!metadata || typeof metadata !== 'object') return undefined;
    return normalizeVoiceNote((metadata as Record<string, unknown>).voice);
}

export type TtsAuto = 'always' | 'inbound' | 'smart' | 'off' | undefined;

/**
 * Whether a reply in the personal conversation is also sent as voice, from
 * Settings `tts.auto` (the same switch Telegram replies follow):
 * `always` → every reply; `off` → never; `inbound`, unset → only an answer to
 * a voice message; `smart` → a voice message always, otherwise ask.
 */
export function voiceReplyPolicy(ttsAuto: unknown, answersVoice: boolean): boolean | 'ask' {
    if (ttsAuto === 'off') return false;
    if (ttsAuto === 'always') return true;
    if (answersVoice) return true;
    return ttsAuto === 'smart' ? 'ask' : false;
}

export interface PcmInfo {
    durationMs: number;
    waveform: number[];
}

/**
 * Duration and waveform of a PCM WAV file (8/16/24/32-bit integer or 32-bit
 * float), or null when the bytes are not one. Walks the RIFF chunks, so a
 * LIST chunk before `data` is fine.
 */
export function wavInfo(bytes: Uint8Array): PcmInfo | null {
    if (bytes.length < 44) return null;
    const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
    const tag = (o: number) => String.fromCharCode(bytes[o], bytes[o + 1], bytes[o + 2], bytes[o + 3]);
    if (tag(0) !== 'RIFF' || tag(8) !== 'WAVE') return null;
    let format = 0;
    let channels = 0;
    let rate = 0;
    let bits = 0;
    let dataAt = -1;
    let dataLen = 0;
    for (let o = 12; o + 8 <= bytes.length; ) {
        const id = tag(o);
        const len = view.getUint32(o + 4, true);
        const body = o + 8;
        if (id === 'fmt ' && body + 16 <= bytes.length) {
            format = view.getUint16(body, true);
            channels = view.getUint16(body + 2, true);
            rate = view.getUint32(body + 4, true);
            bits = view.getUint16(body + 14, true);
            // WAVE_FORMAT_EXTENSIBLE: the real format is the sub-format GUID's first two bytes.
            if (format === 0xfffe && len >= 26 && body + 26 <= bytes.length) format = view.getUint16(body + 24, true);
        } else if (id === 'data') {
            dataAt = body;
            // A streamed WAV may say 0 or 0xFFFFFFFF here: take what is there.
            dataLen = len === 0 || len === 0xffffffff ? bytes.length - body : Math.min(len, bytes.length - body);
            break;
        }
        o = body + len + (len % 2);
    }
    if (dataAt < 0 || !channels || !rate || !bits) return null;
    if (!(format === 1 || (format === 3 && bits === 32))) return null;
    const frameBytes = (bits / 8) * channels;
    const frames = Math.floor(dataLen / frameBytes);
    const durationMs = Math.round((frames / rate) * 1000);
    // One RMS level per ~20 ms window, then down to the bars.
    const win = Math.max(1, Math.round(rate / 50));
    const levels: number[] = [];
    const sample = (at: number): number => {
        if (format === 3) return view.getFloat32(at, true);
        if (bits === 8) return (bytes[at] - 128) / 128;
        if (bits === 16) return view.getInt16(at, true) / 32768;
        if (bits === 24) {
            const v = bytes[at] | (bytes[at + 1] << 8) | (bytes[at + 2] << 16);
            return ((v << 8) >> 8) / 8388608;
        }
        return view.getInt32(at, true) / 2147483648;
    };
    for (let f = 0; f < frames; f += win) {
        const end = Math.min(frames, f + win);
        let sum = 0;
        for (let i = f; i < end; i++) {
            const s = sample(dataAt + i * frameBytes);
            sum += s * s;
        }
        levels.push(Math.sqrt(sum / (end - f)));
    }
    return { durationMs, waveform: downsampleWaveform(levels) };
}

/** The media type a voice file's extension stands for. */
export function voiceMediaType(fileName: string): string {
    const ext = fileName.toLowerCase().split('.').pop() ?? '';
    switch (ext) {
        case 'm4a':
        case 'mp4':
        case 'aac':
            return 'audio/mp4';
        case 'wav':
            return 'audio/wav';
        case 'mp3':
            return 'audio/mpeg';
        case 'ogg':
        case 'oga':
        case 'opus':
            return 'audio/ogg';
        case 'webm':
            return 'audio/webm';
        default:
            return 'application/octet-stream';
    }
}
