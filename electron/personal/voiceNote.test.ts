import { describe, it, expect } from 'vitest';
import {
    downsampleWaveform,
    normalizeVoiceNote,
    voiceMediaType,
    voiceNotePath,
    voiceOf,
    voiceReplyPolicy,
    wavInfo,
    withNormalizedVoice,
    WAVEFORM_BARS,
} from './voiceNote';

/** A mono 16-bit PCM WAV of `seconds` at `rate`, loud in its second half. */
function wav(seconds: number, rate = 16000, extraChunk = false): Uint8Array {
    const frames = Math.round(seconds * rate);
    const list = extraChunk ? 12 : 0;
    const buf = new ArrayBuffer(44 + list + frames * 2);
    const v = new DataView(buf);
    const put = (o: number, s: string) => [...s].forEach((c, i) => v.setUint8(o + i, c.charCodeAt(0)));
    put(0, 'RIFF');
    v.setUint32(4, 36 + list + frames * 2, true);
    put(8, 'WAVE');
    put(12, 'fmt ');
    v.setUint32(16, 16, true);
    v.setUint16(20, 1, true);
    v.setUint16(22, 1, true);
    v.setUint32(24, rate, true);
    v.setUint32(28, rate * 2, true);
    v.setUint16(32, 2, true);
    v.setUint16(34, 16, true);
    let o = 36;
    if (extraChunk) {
        put(o, 'LIST');
        v.setUint32(o + 4, 4, true);
        put(o + 8, 'INFO');
        o += 12;
    }
    put(o, 'data');
    v.setUint32(o + 4, frames * 2, true);
    for (let i = 0; i < frames; i++) {
        const amp = i < frames / 2 ? 0.05 : 0.8;
        v.setInt16(o + 8 + i * 2, Math.round(Math.sin(i / 5) * amp * 32767), true);
    }
    return new Uint8Array(buf);
}

describe('voiceNotePath', () => {
    it('keeps gallery-cache paths, from a localhost URL too', () => {
        expect(voiceNotePath('/api/gallery/cache/attachment-ab12.m4a')).toBe('/api/gallery/cache/attachment-ab12.m4a');
        expect(voiceNotePath('http://localhost:24001/api/gallery/cache/attachment-ab12.m4a?x=1')).toBe('/api/gallery/cache/attachment-ab12.m4a');
    });
    it('refuses anything else', () => {
        for (const bad of [
            '/api/files-abs?path=/etc/passwd',
            '/api/gallery/cache/../secrets.db',
            '/api/gallery/cache/a/b.m4a',
            'https://evil.example/api/gallery/cache/a.m4a',
            '',
            42,
            null,
        ]) {
            expect(voiceNotePath(bad)).toBeNull();
        }
    });
});

describe('normalizeVoiceNote', () => {
    it('clamps and rounds what a client sends', () => {
        const v = normalizeVoiceNote({ url: '/api/gallery/cache/a.m4a', mediaType: 'audio/mp4', durationMs: 4210.6, waveform: [0.5, 2, -1, 'x', 0.33333] });
        expect(v).toEqual({ url: '/api/gallery/cache/a.m4a', mediaType: 'audio/mp4', durationMs: 4211, waveform: [0.5, 1, 0, 0, 0.333] });
    });
    it('downsamples an oversized waveform to the bar count', () => {
        const v = normalizeVoiceNote({
            url: '/api/gallery/cache/a.m4a',
            mediaType: 'audio/mp4',
            durationMs: 1,
            waveform: Array.from({ length: 500 }, (_, i) => i / 500),
        });
        expect(v?.waveform).toHaveLength(WAVEFORM_BARS);
        expect(Math.max(...v!.waveform)).toBe(1);
    });
    it('drops non-audio and bad urls', () => {
        expect(normalizeVoiceNote({ url: '/api/gallery/cache/a.m4a', mediaType: 'image/png', durationMs: 1, waveform: [] })).toBeUndefined();
        expect(normalizeVoiceNote({ url: '/etc/passwd', mediaType: 'audio/mp4' })).toBeUndefined();
        expect(normalizeVoiceNote('x')).toBeUndefined();
    });
    it('withNormalizedVoice keeps the rest of the metadata', () => {
        expect(withNormalizedVoice({ replyTo: 1, voice: { url: 'nope' } })).toEqual({ replyTo: 1 });
        expect(withNormalizedVoice(undefined)).toBeUndefined();
        expect(voiceOf({ voice: { url: '/api/gallery/cache/a.wav', mediaType: 'audio/wav', durationMs: 5, waveform: [] } })?.durationMs).toBe(5);
    });
});

describe('downsampleWaveform', () => {
    it('averages into buckets and scales to the peak', () => {
        expect(downsampleWaveform([0, 0, 1, 1], 2)).toEqual([0, 1]);
        expect(downsampleWaveform([0.2, 0.4], 64)).toEqual([0.5, 1]);
        expect(downsampleWaveform([0, 0, 0], 2)).toEqual([0, 0]);
        expect(downsampleWaveform([], 8)).toEqual([]);
    });
});

describe('wavInfo', () => {
    it('measures duration and draws the loud half louder', () => {
        const info = wavInfo(wav(2))!;
        expect(info.durationMs).toBe(2000);
        expect(info.waveform).toHaveLength(WAVEFORM_BARS);
        const first = info.waveform.slice(0, 20).reduce((a, b) => a + b, 0);
        const last = info.waveform.slice(-20).reduce((a, b) => a + b, 0);
        expect(last).toBeGreaterThan(first * 5);
    });
    it('walks past chunks before data', () => {
        expect(wavInfo(wav(0.5, 22050, true))?.durationMs).toBe(500);
    });
    it('is null for anything that is not PCM WAV', () => {
        expect(wavInfo(new Uint8Array(100))).toBeNull();
        expect(wavInfo(new TextEncoder().encode('ftypM4A '.repeat(10)))).toBeNull();
    });
});

describe('voiceReplyPolicy', () => {
    it('answers a voice message with voice unless switched off', () => {
        expect(voiceReplyPolicy(undefined, true)).toBe(true);
        expect(voiceReplyPolicy('inbound', true)).toBe(true);
        expect(voiceReplyPolicy('smart', true)).toBe(true);
        expect(voiceReplyPolicy('off', true)).toBe(false);
    });
    it('a typed message gets voice only when the user asked for it', () => {
        expect(voiceReplyPolicy(undefined, false)).toBe(false);
        expect(voiceReplyPolicy('inbound', false)).toBe(false);
        expect(voiceReplyPolicy('always', false)).toBe(true);
        expect(voiceReplyPolicy('smart', false)).toBe('ask');
    });
});

describe('voiceMediaType', () => {
    it('maps extensions', () => {
        expect(voiceMediaType('a.M4A')).toBe('audio/mp4');
        expect(voiceMediaType('reply.wav')).toBe('audio/wav');
        expect(voiceMediaType('x.ogg')).toBe('audio/ogg');
        expect(voiceMediaType('x')).toBe('application/octet-stream');
    });
});
