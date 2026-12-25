import { describe, expect, it, vi } from 'vitest';

vi.mock('./headless/electron-shim', () => ({ BrowserWindow: class {} }));

import { EventEmitter } from 'node:events';
import type { WebSocket } from 'ws';
import { bridgeCanvasOptions, iabRtcBridge } from './iab-rtc-bridge';

/** The native app's /ws/iab-host socket, as attachNativeHost sees it. */
class FakeHostSocket extends EventEmitter {
    readonly OPEN = 1;
    readyState = 1;
    sent: Array<{ type: string; m: Record<string, unknown> }> = [];
    send(data: string): void {
        this.sent.push(JSON.parse(data));
    }
    /** host -> server */
    bridge(m: Record<string, unknown>): void {
        this.emit('message', Buffer.from(JSON.stringify({ type: 'rtc_bridge', m })));
    }
}

describe('native bridge (the desktop app over /ws/iab-host)', () => {
    it('takes sessions once ready, relays both ways, and fails them when the host goes', async () => {
        iabRtcBridge.configure(24001);
        const host = new FakeHostSocket();
        iabRtcBridge.attachNativeHost(host as unknown as WebSocket);
        // Other host traffic (live_*, responses) is not the bridge's.
        host.emit('message', Buffer.from(JSON.stringify({ type: 'response', id: 'x', status: 200 })));
        host.bridge({ t: 'ready', codecs: ['video/H264'] });
        expect(iabRtcBridge.videoCodecs).toEqual(['video/H264']);

        const seen: string[] = [];
        const session = await iabRtcBridge.createSession({
            iceServers: [],
            source: { kind: 'display', id: 'screen:1:0', maxWidth: 2560, maxHeight: 2560 },
            audio: true,
            maxBitrate: 12_000_000,
            startBitrate: 4_000_000,
            minBitrate: 1_000_000,
            handlers: {
                onOffer: sdp => seen.push(`offer ${sdp}`),
                onIce: c => seen.push(`ice ${JSON.stringify(c)}`),
                onState: st => seen.push(`state ${st}`),
                onInput: msg => seen.push(`input ${msg}`),
                onSource: (kind, w, h, audio) => seen.push(`source ${kind} ${w}x${h} ${audio}`),
                onStats: l => seen.push(`stats ${l.width}`),
            },
        } as Parameters<typeof iabRtcBridge.createSession>[0]);
        const create = host.sent[0];
        expect(create.type).toBe('rtc_bridge');
        expect(create.m).toMatchObject({
            t: 'create',
            id: session.id,
            source: { kind: 'display', id: 'screen:1:0' },
            audio: true,
            maxBitrate: 12_000_000,
        });

        const id = session.id;
        host.bridge({ t: 'source', id, kind: 'display', width: 2560, height: 1662, audio: true });
        host.bridge({ t: 'offer', id, sdp: 'v=0' });
        host.bridge({ t: 'ice', id, candidate: { candidate: 'c' } });
        host.bridge({ t: 'state', id, state: 'connected' });
        host.bridge({ t: 'input', id, msg: '{"type":"tap"}' });
        host.bridge({ t: 'stats', id, live: { width: 2560 } });
        host.bridge({ t: 'offer', id: 'someone-else', sdp: 'nope' });
        expect(seen).toEqual(['source display 2560x1662 true', 'offer v=0', 'ice {"candidate":"c"}', 'state connected', 'input {"type":"tap"}', 'stats 2560']);

        session.answer('v=0 answer');
        session.addIce({ candidate: 'p' });
        session.sendFrame({ data: 'AAAA', width: 1, height: 1 } as Parameters<typeof session.sendFrame>[0]);
        expect(host.sent.slice(1).map(s => s.m.t)).toEqual(['answer', 'ice', 'frame']);

        // A second session, then the host goes: it fails, the closed one stays quiet.
        session.close();
        expect(host.sent.at(-1)?.m).toEqual({ t: 'close', id });
        const states: string[] = [];
        await iabRtcBridge.createSession({
            iceServers: [],
            handlers: { onOffer() {}, onIce() {}, onInput() {}, onState: st => states.push(st) },
        } as Parameters<typeof iabRtcBridge.createSession>[0]);
        host.readyState = 3;
        host.emit('close');
        expect(states).toEqual(['failed']);
        expect(seen.filter(s => s.startsWith('state'))).toEqual(['state connected']);
        expect(iabRtcBridge.videoCodecs).toEqual([]);
    });
});

describe('virtual display (Fit to phone screen) over the native bridge', () => {
    it('asks for it, hears where it is, takes it away, and refuses where the bridge cannot', async () => {
        iabRtcBridge.configure(24001);
        const host = new FakeHostSocket();
        iabRtcBridge.attachNativeHost(host as unknown as WebSocket);
        host.bridge({ t: 'ready', codecs: ['video/H264'] });
        expect(iabRtcBridge.virtualDisplays).toBe(false);
        await expect(iabRtcBridge.virtualDisplay('k', 393, 852)).rejects.toThrow(/unsupported/);

        host.bridge({ t: 'ready', codecs: ['video/H264'], virtualDisplay: true });
        expect(iabRtcBridge.virtualDisplays).toBe(true);
        const made = iabRtcBridge.virtualDisplay('k', 393, 852);
        expect(host.sent.at(-1)?.m).toEqual({ t: 'vdisplay', id: 'k', width: 393, height: 852 });
        host.bridge({ t: 'vdisplay', id: 'k', displayId: 7, x: 1512, y: -1704, width: 786, height: 1704, scale: 2 });
        await expect(made).resolves.toMatchObject({ id: 7, x: 1512, y: -1704, width: 786, height: 1704, scale: 2 });

        const failed = iabRtcBridge.virtualDisplay('k', 393, 852);
        host.bridge({ t: 'vdisplay', id: 'k', error: 'headless: no monitor' });
        await expect(failed).rejects.toThrow('headless: no monitor');

        const gone = iabRtcBridge.virtualDisplay('k', 0, 0);
        host.bridge({ t: 'vdisplay', id: 'k', removed: true });
        await expect(gone).resolves.toBeNull();

        // The app goes: an ask still waiting fails.
        const waiting = iabRtcBridge.virtualDisplay('k', 393, 852);
        host.readyState = 3;
        host.emit('close');
        await expect(waiting).rejects.toThrow(/closed/);
        expect(iabRtcBridge.virtualDisplays).toBe(false);
    });

    it('passes a capture that could not move displays to the session', async () => {
        iabRtcBridge.configure(24001);
        const host = new FakeHostSocket();
        iabRtcBridge.attachNativeHost(host as unknown as WebSocket);
        host.bridge({ t: 'ready', codecs: ['video/H264'], virtualDisplay: true });
        const failed: string[] = [];
        const session = await iabRtcBridge.createSession({
            iceServers: [],
            source: { kind: 'display', id: 'screen:1:0' },
            handlers: { onOffer() {}, onIce() {}, onInput() {}, onState() {}, onRetargetFailed: e => failed.push(e) },
        } as Parameters<typeof iabRtcBridge.createSession>[0]);
        session.update({ display: 7, maxWidth: 3408, maxHeight: 3408 });
        expect(host.sent.at(-1)?.m).toEqual({ t: 'update', id: session.id, display: 7, maxWidth: 3408, maxHeight: 3408 });
        host.bridge({ t: 'retarget', id: session.id, error: 'display 7 not found' });
        expect(failed).toEqual(['display 7 not found']);
        session.close();
        host.readyState = 3;
        host.emit('close');
    });
});

describe('bridgeCanvasOptions', () => {
    it('keeps the Linux bridge canvas off the GPU, where NVIDIA/Wayland feeds the encoder blank (green) frames', () => {
        expect(bridgeCanvasOptions('linux')).toEqual({ alpha: false, willReadFrequently: true });
    });

    it('keeps the low-latency accelerated canvas elsewhere', () => {
        expect(bridgeCanvasOptions('darwin')).toEqual({ alpha: false, desynchronized: true });
        expect(bridgeCanvasOptions('win32')).toEqual({ alpha: false, desynchronized: true });
    });
});

// alma-server has no Chromium: the shim's window never loads, so a session
// that waits for it fails 15 s later with "bridge did not come up in time",
// which the phone showed over its picture (X: @shenggxhz). Headless, only
// the native app's bridge makes video available.
describe('alma-server without the native app', () => {
    it('has no bridge until the native app says it is ready, and says so when it does', async () => {
        const was = process.env.ALMA_HEADLESS;
        process.env.ALMA_HEADLESS = '1';
        try {
            iabRtcBridge.configure(24001);
            const old = new FakeHostSocket();
            iabRtcBridge.attachNativeHost(old as unknown as WebSocket);
            old.bridge({ t: 'ready', codecs: [] });
            old.readyState = 3;
            old.emit('close');
            expect(iabRtcBridge.available).toBe(false);
            await expect(iabRtcBridge.whenAvailable(20)).resolves.toBe(false);
            const waiting = iabRtcBridge.whenAvailable(60_000);
            const host = new FakeHostSocket();
            iabRtcBridge.attachNativeHost(host as unknown as WebSocket);
            host.bridge({ t: 'ready', codecs: ['video/H264'] });
            await expect(waiting).resolves.toBe(true);
            expect(iabRtcBridge.available).toBe(true);
            host.readyState = 3;
            host.emit('close');
            expect(iabRtcBridge.available).toBe(false);
            // The Electron app hosts the bridge page itself.
            delete process.env.ALMA_HEADLESS;
            expect(iabRtcBridge.available).toBe(true);
        } finally {
            if (was === undefined) delete process.env.ALMA_HEADLESS;
            else process.env.ALMA_HEADLESS = was;
        }
    });
});
