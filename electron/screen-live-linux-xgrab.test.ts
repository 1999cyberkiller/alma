import { EventEmitter } from 'node:events';
import jpegJs from 'jpeg-js';
import { afterAll, afterEach, beforeEach, describe, expect, it, type MockInstance, vi } from 'vitest';
import type { WebSocket } from 'ws';

// The phone's /ws/screen?ack=1&bin=1 against a standalone alma-server on a
// Linux desktop, from the X server's pixels to the bytes the phone decodes:
// the real x11-grab client (talking to a fake X server over a socket), the
// real openX11Screen, the real screen-live pump and the real WebRTC bridge
// as alma-server has it (no Chromium; the shim's window never loads).
// X: @shenggxhz (alma-server on Linux aarch64, Ubuntu GNOME): the phone's
// mirror stayed black on 0.4.2051.

const realPlatform = process.platform;
const h = vi.hoisted(() => {
    Object.defineProperty(process, 'platform', { value: 'linux' });
    process.env.ALMA_HEADLESS = '1';
    const display = { id: 1, label: 'Display 1', internal: true, bounds: { x: 0, y: 0, width: 1920, height: 1080 }, scaleFactor: 1 };
    return { display, open: null as null | (() => Promise<unknown>) };
});

vi.mock('./headless/electron-shim', () => {
    // As the shim's: loads nothing, and is gone at once.
    class BrowserWindow {
        webContents = { on() {}, once() {}, setWindowOpenHandler() {}, session: { setPermissionRequestHandler() {} } };
        loadURL() {
            return Promise.resolve();
        }
        on() {}
        once() {}
        isDestroyed() {
            return true;
        }
        destroy() {}
        close() {}
    }
    return {
        BrowserWindow,
        desktopCapturer: { getSources: async () => [] },
        nativeImage: {},
        powerMonitor: { getSystemIdleState: () => 'active', on() {}, removeListener() {} },
        powerSaveBlocker: { start: () => 1, isStarted: () => false, stop() {} },
        screen: { getAllDisplays: () => [h.display], getPrimaryDisplay: () => h.display },
        systemPreferences: { getMediaAccessStatus: () => 'granted' },
    };
});

vi.mock('./screen-linux', async importActual => ({
    ...(await importActual<typeof import('./screen-linux')>()),
    openLinuxScreen: () => h.open!(),
    linuxSessionLocked: async () => false,
}));
vi.mock('./tools/computerUseManager', () => {
    class ComputerUseError extends Error {}
    const computerUseManager = new Proxy(
        {},
        {
            get: (_t, prop) => {
                if (prop === 'isAvailable') return () => false;
                return async () => {
                    throw new Error('computer-use is macOS only (v1).');
                };
            },
        }
    );
    return { computerUseManager, ComputerUseError, isRetryableComputerUseError: () => false };
});
vi.mock('./system-clipboard', () => ({
    clipboardIsTransient: () => false,
    readClipboardText: async () => '',
    writeClipboardText: async () => undefined,
}));
vi.mock('./screenLockSetting', () => ({ readScreenLockSetting: async () => 'unknown' }));
vi.mock('./pip/computerUseActivityClock', () => ({ msSinceLastComputerUseAction: () => 1e9 }));

const { attachScreenLiveSocket } = await import('./screen-live');
const { openX11Screen, x11BlackMessage } = await import('./screen-linux');
const { iabRtcBridge } = await import('./iab-rtc-bridge');
const { openX11Grabber } = await import('./x11-grab');
const { closeFakeXServers, COOKIE, serve } = await import('./x11-fake-server');

/** The phone's socket: binary frames decoded as ScreenLiveModel does, each one acked. */
class PhoneWs extends EventEmitter {
    readonly OPEN = 1;
    readyState = 1;
    bufferedAmount = 0;
    out: Record<string, any>[] = [];
    pictures: Array<{ seq: number; width: number; height: number; jpeg: Buffer }> = [];
    send(data: string | Buffer) {
        if (Buffer.isBuffer(data)) {
            expect(data[0]).toBe(0x01);
            const seq = data.readUInt32BE(1);
            this.pictures.push({ seq, width: data.readUInt16BE(5), height: data.readUInt16BE(7), jpeg: data.subarray(9) });
            this.phone({ type: 'frame_ack', frame: seq });
            return;
        }
        this.out.push(JSON.parse(data));
    }
    phone(m: Record<string, unknown>) {
        this.emit('message', Buffer.from(JSON.stringify(m)));
    }
    close() {
        this.readyState = 3;
        this.emit('close');
    }
    errors() {
        return this.out.filter(m => m.type === 'error').map(m => m.message as string);
    }
    rtc() {
        return this.out.filter(m => m.type === 'rtc').map(m => m.state as string);
    }
}

const until = async (what: () => boolean, ms = 5_000) => {
    const end = Date.now() + ms;
    while (!what()) {
        if (Date.now() > end) throw new Error('timed out');
        await new Promise(r => setTimeout(r, 25));
    }
};

/** The share of a JPEG's pixels with any channel above 24. */
function litShare(jpeg: Buffer): number {
    const img = jpegJs.decode(jpeg, { useTArray: true });
    let lit = 0;
    for (let i = 0; i < img.data.length; i += 4) if (Math.max(img.data[i], img.data[i + 1], img.data[i + 2]) > 24) lit++;
    return lit / (img.width * img.height);
}

const phoneOpens = () => {
    const ws = new PhoneWs();
    attachScreenLiveSocket(ws as unknown as WebSocket, { ack: true, bin: true });
    ws.phone({ type: 'rtc_quality', view: { w: 1179, h: 2556 }, quality: { maxShort: 1080 } });
    return ws;
};

let warn: MockInstance<typeof console.warn>;
let log: MockInstance<typeof console.log>;
beforeEach(() => {
    process.env.DISPLAY = ':987';
    warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined);
    log = vi.spyOn(console, 'log').mockImplementation(() => undefined);
    iabRtcBridge.configure(24001);
});

afterEach(() => {
    warn.mockRestore();
    log.mockRestore();
    closeFakeXServers();
});

afterAll(() => {
    Object.defineProperty(process, 'platform', { value: realPlatform });
});

const xScreen = async (o: Parameters<typeof serve>[0]) => {
    const { opts } = await serve(o);
    h.open = () => openX11Screen(() => openX11Grabber(opts), async () => false);
    return o;
};

describe('Linux desktop to the phone, alma-server on its own', () => {
    it("the X display's own pixels reach the phone as a lit picture", async () => {
        await xScreen({ width: 1280, height: 720, cookie: COOKIE });
        const ws = phoneOpens();
        await until(() => ws.pictures.length >= 1);
        const first = ws.pictures[0];
        expect(first.width).toBeGreaterThan(0);
        expect(Math.abs(first.width / first.height - 16 / 9)).toBeLessThan(0.02);
        expect(litShare(first.jpeg)).toBeGreaterThan(0.9);
        expect(ws.errors()).toEqual([]);
        expect(log.mock.calls.flat().join('\n')).toMatch(/grabbing X display :987 directly: Fake 0, 1280x720, depth 24, 32 bpp LE/);
        ws.close();
    });

    it('a black X display never reaches the phone as its screen: the phone is told why, and the log says so', async () => {
        const o = await xScreen({ width: 1280, height: 720, cookie: COOKIE, black: true });
        const ws = phoneOpens();
        await until(() => ws.errors().length > 0);
        expect(ws.pictures).toEqual([]);
        expect(ws.errors()).toEqual([x11BlackMessage(':987')]);
        expect(warn.mock.calls.some(c => c[0] === '[screen-live] capture failed:' && String(c[1]).includes('gives only a black picture'))).toBe(true);
        // The screen lights up (woken, unblanked): the picture comes by itself.
        o.black = false;
        await until(() => ws.pictures.length >= 1, 8_000);
        expect(litShare(ws.pictures[0].jpeg)).toBeGreaterThan(0.9);
        ws.close();
    }, 15_000);

    it('an Xwayland DISPLAY is said to be one instead of showing black', async () => {
        await xScreen({ width: 1280, height: 720, cookie: COOKIE, xwayland: true });
        const ws = phoneOpens();
        await until(() => ws.out.some(m => m.type === 'status' && m.error));
        expect(ws.pictures).toEqual([]);
        expect(ws.out.filter(m => m.type === 'status' && m.error).at(-1)?.error).toMatch(/^The X display :987 is Xwayland/);
        ws.close();
    });

    // The phone asks for video first. alma-server has no Chromium to carry it:
    // on 0.4.2051 that asking ended 15 s later in "WebRTC bridge unavailable:
    // bridge did not come up in time" over the picture. Now: no video, said
    // plainly, and the pictures keep coming.
    it('says there is no video, without an error, and keeps the pictures coming', async () => {
        const o = await xScreen({ width: 1280, height: 720, cookie: COOKIE });
        const ws = phoneOpens();
        ws.phone({ type: 'rtc_start', view: { w: 1179, h: 2556 } });
        await until(() => ws.rtc().length > 0, 6_000);
        expect(ws.rtc()).toEqual(['unavailable']);
        expect(ws.errors()).toEqual([]);
        await until(() => ws.pictures.length >= 1);
        const seen = ws.pictures.length;
        o.shift = 40;
        await until(() => ws.pictures.length > seen);
        expect(litShare(ws.pictures.at(-1)!.jpeg)).toBeGreaterThan(0.9);
        ws.close();
    }, 15_000);
});
