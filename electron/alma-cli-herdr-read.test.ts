/**
 * `astra-app herdr read --lines N` prints the pane's last N lines, as tail -n.
 * pane.read's `lines` is history above the whole screen, so `--lines 1`
 * printed a full screen; an agent watching a script that way spent its
 * context on screens (X: @shenggxhz).
 */
import { execFile } from 'node:child_process';
import { createServer, type Server } from 'node:http';
import path from 'node:path';
import { promisify } from 'node:util';
import { afterEach, describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

let server: Server | null = null;
afterEach(async () => {
    await new Promise<void>(resolve => (server ? server.close(() => resolve()) : resolve()));
    server = null;
});

/** 40 rows of screen; a `recent` read adds `lines` rows of history above them, as herdr does. */
async function fakeAlma(): Promise<{ url: string; calls: { method: string; params: Record<string, unknown> }[] }> {
    const calls: { method: string; params: Record<string, unknown> }[] = [];
    server = createServer((req, res) => {
        let body = '';
        req.on('data', c => (body += c));
        req.on('end', () => {
            res.setHeader('Content-Type', 'application/json');
            if (req.url !== '/api/herdr/rpc') return res.end(JSON.stringify({ error: { message: 'unexpected', code: 'x' } }));
            const call = JSON.parse(body) as { method: string; params: Record<string, unknown> };
            calls.push(call);
            const screen = Array.from({ length: 40 }, (_, i) => `screen ${i + 1}`);
            const n = call.params.source === 'recent' ? Number(call.params.lines) : 0;
            const history = Array.from({ length: n }, (_, i) => `history ${i + 1}`);
            res.end(JSON.stringify({ result: { read: { text: [...history, ...screen].join('\n') + '\n\n  \n' } } }));
        });
    });
    await new Promise<void>(resolve => server!.listen(0, '127.0.0.1', resolve));
    const a = server.address();
    if (!a || typeof a === 'string') throw new Error('no port');
    return { url: `http://127.0.0.1:${a.port}`, calls };
}

async function read(url: string, ...args: string[]) {
    const { stdout } = await execFileAsync(process.execPath, [cliPath, 'herdr', 'read', '--pane', 'hc:t3', ...args], {
        env: { ...process.env, ALMA_API_URL: url },
    });
    return stdout.replace(/\n$/, '').split('\n');
}

describe('astra-app herdr read', () => {
    it('--lines 1 prints the last line only', async () => {
        const alma = await fakeAlma();
        expect(await read(alma.url, '--lines', '1')).toEqual(['screen 40']);
        expect(alma.calls[0]).toMatchObject({ method: 'pane.read', params: { pane_id: 'hc:t3', source: 'recent', lines: 1 } });
    });

    it('--lines N reaches into history when the screen is shorter', async () => {
        const alma = await fakeAlma();
        const out = await read(alma.url, '--lines', '45');
        expect(out).toHaveLength(45);
        expect(out[0]).toBe('history 41');
        expect(out.at(-1)).toBe('screen 40');
    });

    it('without --lines prints the screen', async () => {
        const alma = await fakeAlma();
        const out = await read(alma.url);
        expect(out).toHaveLength(40);
        expect(alma.calls[0].params).toMatchObject({ source: 'visible' });
    });
});
