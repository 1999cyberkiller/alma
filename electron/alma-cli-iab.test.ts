import { execFile } from 'node:child_process';
import { createServer, type ServerResponse } from 'node:http';
import { readFile, rm } from 'node:fs/promises';
import path from 'node:path';
import { promisify } from 'node:util';
import { afterEach, describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');
const generatedPaths: string[] = [];
const pngBytes = Buffer.from('not-a-real-png-but-byte-exact');

function sendScreenshot(res: ServerResponse): void {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ image_base64: pngBytes.toString('base64'), width: 800, height: 600 }));
}

async function withScreenshotServer(run: (baseUrl: string) => Promise<void>): Promise<void> {
    const server = createServer((_req, res) => sendScreenshot(res));
    await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
    try {
        const address = server.address();
        if (!address || typeof address === 'string') throw new Error('Test server did not bind to TCP');
        await run(`http://127.0.0.1:${address.port}`);
    } finally {
        await new Promise<void>((resolve, reject) => server.close(error => (error ? reject(error) : resolve())));
    }
}

afterEach(async () => {
    await Promise.all(generatedPaths.splice(0).map(file => rm(file, { force: true })));
});

describe('astra-app iab screenshot CLI', () => {
    it('writes a PNG to OS temp and prints only its path by default', async () => {
        await withScreenshotServer(async baseUrl => {
            const { stdout } = await execFileAsync(process.execPath, [cliPath, 'iab', 'screenshot'], {
                env: { ...process.env, ALMA_API_URL: baseUrl },
            });
            const outputPath = stdout.trim();
            generatedPaths.push(outputPath);

            expect(outputPath).toMatch(/alma-iab-.*\.png$/);
            expect(stdout).not.toContain(pngBytes.toString('base64'));
            expect(await readFile(outputPath)).toEqual(pngBytes);
        });
    });

    it('only prints base64 when explicitly requested', async () => {
        await withScreenshotServer(async baseUrl => {
            const { stdout } = await execFileAsync(process.execPath, [cliPath, 'iab', 'screenshot', '--base64'], {
                env: { ...process.env, ALMA_API_URL: baseUrl },
            });
            expect(stdout.trim()).toBe(pngBytes.toString('base64'));
        });
    });
});
