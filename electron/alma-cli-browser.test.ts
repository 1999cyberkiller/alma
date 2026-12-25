import { execFile } from 'node:child_process';
import { readFile, rm } from 'node:fs/promises';
import { createServer } from 'node:http';
import path from 'node:path';
import { promisify } from 'node:util';
import { describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

type Req = { path: string; thread?: string; body: Record<string, unknown> };
type Answer = { status?: number; body: unknown };

/** Runs `astra-app browser …` against a stand-in server; what it asked and said. */
async function browser(args: string[], answer: (r: Req) => Answer | undefined = () => undefined, env: Record<string, string> = {}) {
    const asked: Req[] = [];
    const server = createServer((req, res) => {
        let raw = '';
        req.on('data', d => (raw += d));
        req.on('end', () => {
            const r: Req = { path: req.url || '', thread: req.headers['x-alma-thread-id'] as string | undefined, body: raw ? JSON.parse(raw) : {} };
            asked.push(r);
            const a = answer(r) ?? { body: { content: [{ type: 'text', text: 'done' }] } };
            res.writeHead(a.status ?? 200, { 'Content-Type': 'application/json' });
            res.end(JSON.stringify(a.body));
        });
    });
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
    const address = server.address();
    if (!address || typeof address === 'string') throw new Error('no port');
    const clean = { ...process.env };
    for (const k of ['ALMA_THREAD_ID', 'ALMA_TURN_FILE', 'HERDR_PANE_ID', 'HC_TERMINAL_ID']) delete clean[k];
    try {
        const r = await execFileAsync(process.execPath, [cliPath, 'browser', ...args], { env: { ...clean, ALMA_API_URL: `http://127.0.0.1:${address.port}`, ...env } });
        return { code: 0, stdout: r.stdout, stderr: r.stderr, asked };
    } catch (err) {
        const e = err as { code?: number; stderr?: string; stdout?: string };
        return { code: e.code, stdout: e.stdout ?? '', stderr: e.stderr ?? '', asked };
    } finally {
        await new Promise<void>(resolve => server.close(() => resolve()));
    }
}

describe('astra-app browser CLI', () => {
    // each command → the extension's tool and its arguments
    it.each<[string[], string, Record<string, unknown>]>([
        [['open', 'example.com'], 'tabs', { action: 'new', url: 'example.com', front: false }],
        [['open', 'example.com', '--front'], 'tabs', { action: 'new', url: 'example.com', front: true }],
        [['use', 't12'], 'tabs', { action: 'select', tab: 't12' }],
        [['close', '12'], 'tabs', { action: 'close', tab: '12' }],
        [['goto', 'example.com'], 'navigate', { url: 'example.com' }],
        [['back'], 'navigate', { go: 'back' }],
        [['snapshot', '--interactive', '--tab', 't12'], 'snapshot', { interactive: true, tab: 't12' }],
        [['click', 'e5', '--mod', 'Shift+Alt'], 'click', { ref: 'e5', double: false, modifiers: ['Shift', 'Alt'] }],
        [['type', 'e5', 'hello there', '--enter'], 'type', { ref: 'e5', text: 'hello there', submit: true, clear: true, slowly: false }],
        [['type', 'e5', '--', '--enter'], 'type', { ref: 'e5', text: '--enter', submit: false, clear: true, slowly: false }],
        [['press', '5'], 'press', { key: '5' }],
        [['select', 'e5', 'One', 'Two'], 'select', { ref: 'e5', values: ['One', 'Two'] }],
        [['scroll', 'down', '300'], 'scroll', { direction: 'down', amount: 300 }],
        [['scroll', '--ref', 'e9'], 'scroll', { ref: 'e9' }],
        [['wait', '--gone', 'Loading', '--timeout', '20'], 'wait', { textGone: 'Loading', timeout: 20 }],
        [['dialog', 'accept', 'yes'], 'dialog', { accept: true, promptText: 'yes' }],
        [['console', '--errors'], 'console', { level: 'errors' }],
        // the tab first and a CSS selector, as before 2.0
        [['click', '123', '#go'], 'click', { tab: '123', ref: '#go', double: false }],
        [['type', '123', '#q', 'hi', '--enter'], 'type', { tab: '123', ref: '#q', text: 'hi', submit: true, clear: true, slowly: false }],
        [['eval', '123', 'document.title'], 'evaluate', { tab: '123', script: 'document.title' }],
        [['goto', '123', 'https://example.com'], 'navigate', { tab: '123', url: 'https://example.com' }],
        [['scroll', '123', 'up'], 'scroll', { tab: '123', direction: 'up' }],
    ])('%j', async (args, tool, want) => {
        const { code, stdout, asked } = await browser(args);
        expect(code).toBe(0);
        expect(stdout).toBe('done\n');
        expect(asked).toEqual([{ path: '/api/chrome-relay/call', thread: undefined, body: { tool, args: want } }]);
    });

    it('is one agent per chat, or per terminal', async () => {
        const chat = await browser(['tabs'], undefined, { ALMA_THREAD_ID: 'T1', HC_TERMINAL_ID: 't7' });
        expect(chat.asked[0].thread).toBe('T1');
        expect(chat.asked[0].body.session).toBeUndefined();
        const pane = await browser(['tabs'], undefined, { HC_TERMINAL_ID: 't7' });
        expect(pane.asked[0].body.session).toBe('herdr:hc:t7');
    });

    it('an action that failed exits 1 with its reason', async () => {
        const r = await browser(['click', 'e5'], () => ({ body: { isError: true, content: [{ type: 'text', text: 'STALE_REF: gone' }] } }));
        expect(r.code).toBe(1);
        expect(r.stderr).toBe('STALE_REF: gone\n');
    });

    it('a screenshot is saved to a file', async () => {
        const data = Buffer.from('byte-exact');
        const r = await browser(['screenshot', '--size', '390x844', '--mobile'], () => ({
            body: { content: [{ type: 'image', data: data.toString('base64'), mimeType: 'image/jpeg' }, { type: 'text', text: 'Tab t1: X' }] },
        }));
        expect(r.asked[0].body.args).toEqual({ fullPage: false, png: false, width: 390, height: 844, mobile: true });
        const [file, rest] = r.stdout.trim().split('\n');
        expect(file).toMatch(/alma-browser-.*\.jpg$/);
        expect(rest).toBe('Tab t1: X');
        expect(await readFile(file)).toEqual(data);
        await rm(file, { force: true });
    });

    // The chat's guide (desktop-native, browser_guide.go) shows itself on a
    // line that starts with one of these codes.
    it.each(['EXTENSION_NOT_INSTALLED', 'EXTENSION_AWAY', 'EXTENSION_OUTDATED'])('%s: the chat shows the guide, the agent ends its turn', async code => {
        const r = await browser(['open', 'example.com'], () => ({ status: 409, body: { error: 'x', code } }), { ALMA_THREAD_ID: 'T1' });
        expect(r.code).toBe(1);
        expect(r.stderr).toMatch(new RegExp(`^${code}: `));
        expect(r.stderr).toContain('end your turn');
        expect(r.stderr).not.toContain('chrome://extensions');
    });

    it('in a terminal, where no chat shows the guide, it says the steps', async () => {
        const r = await browser(['open', 'example.com'], q => (q.path.endsWith('/status') ? { body: { connected: false, extensionPath: '/x/chrome-extension' } } : { status: 409, body: { error: 'x', code: 'EXTENSION_NOT_INSTALLED' } }));
        expect(r.stderr).toContain('chrome://extensions');
        expect(r.stderr).toContain('/x/chrome-extension');
    });

    it('setup: the code while it is missing, go on once it is there', async () => {
        const off = await browser(['setup'], () => ({ body: { connected: false } }), { ALMA_THREAD_ID: 'T1' });
        expect(off.code).toBe(0);
        expect(off.stdout).toMatch(/^EXTENSION_NOT_INSTALLED: /);
        const away = await browser(['setup'], () => ({ body: { connected: false, seen: true } }), { ALMA_THREAD_ID: 'T1' });
        expect(away.stdout).toMatch(/^EXTENSION_AWAY: /);
        const on = await browser(['setup'], () => ({ body: { connected: true, version: '2.0.0', browser: 'Google Chrome' } }), { ALMA_THREAD_ID: 'T1' });
        expect(on.stdout).toBe('Connected (Google Chrome): go on.\n');
    });

    it('read, which has a route of its own, says the same when there is no extension', async () => {
        const r = await browser(['read'], q => (q.path.endsWith('/status') ? { body: { connected: false } } : { status: 500, body: { error: 'Chrome extension is not connected' } }), { ALMA_THREAD_ID: 'T1' });
        expect(r.stderr).toMatch(/^EXTENSION_NOT_INSTALLED: /);
    });
});
