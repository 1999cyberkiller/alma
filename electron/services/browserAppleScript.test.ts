import { execFileSync } from 'node:child_process';
import * as fs from 'node:fs';
import * as os from 'node:os';
import * as path from 'node:path';

import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import {
    AppleScriptHelper,
    AppleScriptTimeoutError,
    BROWSER_TAB_SWIFT_SOURCE,
    getBrowserAppleScript,
    helperEnv,
    parseFrontWindow,
    runAppleScript,
} from './browserAppleScript';

const BROWSERS = [
    'com.google.Chrome',
    'com.microsoft.edgemac',
    'company.thebrowser.Browser',
    'company.thebrowser.dia',
    'com.apple.Safari',
    'com.apple.SafariTechnologyPreview',
];

describe('getBrowserAppleScript', () => {
    it('addresses every browser by bundle id, never by name', () => {
        for (const id of BROWSERS) {
            const script = getBrowserAppleScript(id);
            expect(script).toContain(`tell application id "${id}"`);
            expect(script).not.toMatch(/tell application "/);
        }
    });

    // Inside `tell application …` a bare `tab` is the browser's tab class
    // (every Chromium sdef and Safari define one), so `url & tab & title`
    // joins them with the word "tab" instead of a tab character: every
    // recorded URL ended in "tab<title>" and the title was empty (#475).
    it('joins URL and title with a real tab character, not the tab class', () => {
        for (const id of BROWSERS) {
            const script = getBrowserAppleScript(id)!;
            expect(script).not.toMatch(/&\s*tab\s*&/);
            expect(script).toContain('& (character id 9) &');
        }
    });

    it('scripts Dia by its real bundle id', () => {
        expect(getBrowserAppleScript('company.thebrowser.dia')).not.toBeNull();
        expect(getBrowserAppleScript('com.thebrowser.dia')).toBeNull();
    });

    it('returns null for apps it does not script', () => {
        expect(getBrowserAppleScript('com.apple.finder')).toBeNull();
        expect(getBrowserAppleScript('org.mozilla.firefox')).toBeNull();
    });

    // Compiling only (no Apple Events sent, so no consent prompt): a browser's
    // terms resolve through its id, and a missing one fails with -1728 instead
    // of opening a "Where is …?" chooser.
    it.runIf(process.platform === 'darwin')('compiles against installed browsers and fails quietly for missing ones', () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'browser-osa-'));
        const compile = (script: string) => execFileSync('osacompile', ['-o', path.join(dir, 'x.scpt'), '-e', script], { stdio: 'pipe', timeout: 10_000 });
        try {
            expect(() => compile(getBrowserAppleScript('com.apple.Safari')!)).not.toThrow();
            const missing = getBrowserAppleScript('com.google.Chrome')!.replace('com.google.Chrome', 'com.example.no-such-browser');
            expect(() => compile(missing)).toThrow(/-1728/);
            for (const id of BROWSERS) {
                try {
                    compile(getBrowserAppleScript(id)!);
                } catch (err) {
                    expect(String((err as { stderr?: Buffer }).stderr ?? err), id).toMatch(/-1728/);
                }
            }
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });
});

describe.runIf(process.platform === 'darwin')('runAppleScript', () => {
    it('returns the script result', async () => {
        await expect(runAppleScript('return "ok"', 5_000)).resolves.toBe('ok');
    });

    it('reports a timeout as its own error so the caller can stop polling', async () => {
        await expect(runAppleScript('delay 5', 300)).rejects.toBeInstanceOf(AppleScriptTimeoutError);
    });
});

describe('helperEnv', () => {
    it("drops Alma's bundle id so LaunchServices does not register helpers as Alma", () => {
        process.env.__CFBundleIdentifier = 'me.cyberkiller1999.astra.desk';
        try {
            expect(helperEnv().__CFBundleIdentifier).toBeUndefined();
            expect(helperEnv().PATH).toBe(process.env.PATH);
        } finally {
            delete process.env.__CFBundleIdentifier;
        }
    });
});

// #736: Kaze (an Electron browser AppleScript can't read) recorded nothing.
describe('parseFrontWindow', () => {
    const reply = (o: object) => JSON.stringify(o);

    it("reads a browser's page", () => {
        expect(
            parseFrontWindow(
                reply({ bundleId: 'dev.kite.browser', browser: true, windowTitle: 'Kaze', url: 'https://example.com/a', title: 'Example  A\n' }),
                'dev.kite.browser'
            )
        ).toEqual({ windowTitle: 'Kaze', browser: true, url: 'https://example.com/a', title: 'Example A' });
    });

    it("reads any other app's window title", () => {
        expect(parseFrontWindow(reply({ bundleId: 'com.microsoft.VSCode', windowTitle: 'main.go — alma' }), 'com.microsoft.VSCode')).toEqual({
            windowTitle: 'main.go — alma',
            browser: false,
            url: '',
            title: '',
        });
    });

    it('drops a page that is not http(s)', () => {
        expect(parseFrontWindow(reply({ bundleId: 'org.mozilla.firefox', browser: true, url: 'about:blank' }), 'org.mozilla.firefox')?.url).toBe('');
    });

    it('is null once focus moved to another app, or without Accessibility', () => {
        expect(parseFrontWindow(reply({ bundleId: 'com.apple.finder', windowTitle: 'Downloads' }), 'dev.kite.browser')).toBeNull();
        expect(parseFrontWindow(reply({ trusted: false }), 'dev.kite.browser')).toBeNull();
        expect(parseFrontWindow('not json', 'dev.kite.browser')).toBeNull();
    });
});

const hasSwiftc = process.platform === 'darwin' && fs.existsSync('/usr/bin/swiftc');

describe.runIf(hasSwiftc)('AppleScriptHelper', () => {
    let dir = '';
    let binary = '';
    const helpers: AppleScriptHelper[] = [];
    const helper = () => {
        const h = new AppleScriptHelper(binary);
        helpers.push(h);
        return h;
    };

    beforeAll(() => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'browser-tab-'));
        const src = path.join(dir, 'helper.swift');
        binary = path.join(dir, 'helper');
        fs.writeFileSync(src, BROWSER_TAB_SWIFT_SOURCE);
        execFileSync('/usr/bin/swiftc', ['-O', '-o', binary, src, '-framework', 'Cocoa'], { stdio: 'pipe', timeout: 180_000 });
    }, 200_000);

    afterAll(() => {
        for (const h of helpers) h.stop();
        fs.rmSync(dir, { recursive: true, force: true });
    });

    it('runs many scripts in one process', async () => {
        const h = helper();
        await expect(h.run('return "ok" & tab & "title"', 10_000)).resolves.toBe('ok\ttitle');
        await expect(h.run('return 1 + 2', 10_000)).resolves.toBe('3');
        await expect(h.run('return ""', 10_000)).resolves.toBe('');
    });

    it('reports AppleScript errors with their number, like osascript', async () => {
        const h = helper();
        await expect(h.run('error "nope" number -1743', 10_000)).rejects.toThrow(/nope \(-1743\)/);
        // Still usable afterwards.
        await expect(h.run('return "again"', 10_000)).resolves.toBe('again');
    });

    it('times out with its own error and recovers with a fresh process', async () => {
        const h = helper();
        await expect(h.run('delay 5', 500)).rejects.toBeInstanceOf(AppleScriptTimeoutError);
        await expect(h.run('return "fresh"', 10_000)).resolves.toBe('fresh');
    });

    it('answers a front-window request between scripts', async () => {
        const h = helper();
        // Not the frontmost app (or no Accessibility here): nothing to read.
        await expect(h.frontWindow('com.example.not-frontmost', 10_000)).resolves.toBeNull();
        await expect(h.run('return "after"', 10_000)).resolves.toBe('after');
    });

    it('refuses a second script while one is running', async () => {
        const h = helper();
        const first = h.run('delay 0.5\nreturn "first"', 10_000);
        await expect(h.run('return "second"', 10_000)).rejects.toThrow(/busy/);
        await expect(first).resolves.toBe('first');
    });
});
