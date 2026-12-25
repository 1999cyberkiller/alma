/**
 * `astra-app lead spawn "<title>" --file -` takes the brief on stdin. Windows
 * PowerShell pipes text to a program in ASCII unless $OutputEncoding says
 * otherwise, so a lead's Chinese brief reached its thread with every
 * character a '?' (X: @lingran7031). A UTF-8 pipe keeps it; an ASCII one
 * is refused rather than sent.
 */
import { execFile, spawn } from 'node:child_process';
import { createServer, type Server } from 'node:http';
import path from 'node:path';
import { promisify } from 'node:util';
import { afterEach, describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');
const BRIEF = '修复登录页的竞态；别动配置文件。Keep the ASCII too.';

let server: Server | null = null;
afterEach(async () => {
    await new Promise<void>(resolve => (server ? server.close(() => resolve()) : resolve()));
    server = null;
});

async function fakeAlma(): Promise<{ url: string; spawns: { title: string; brief: string }[] }> {
    const spawns: { title: string; brief: string }[] = [];
    server = createServer((req, res) => {
        const chunks: Buffer[] = [];
        req.on('data', c => chunks.push(c));
        req.on('end', () => {
            res.setHeader('Content-Type', 'application/json');
            if (req.url !== '/api/lead/spawn') return res.end(JSON.stringify({ error: 'unexpected' }));
            spawns.push(JSON.parse(Buffer.concat(chunks).toString('utf8')));
            res.end(JSON.stringify({ n: 1, ref: 'alma:t1', title: 'x' }));
        });
    });
    await new Promise<void>(resolve => server!.listen(0, '127.0.0.1', resolve));
    const a = server.address();
    if (!a || typeof a === 'string') throw new Error('no port');
    return { url: `http://127.0.0.1:${a.port}`, spawns };
}

function run(cmd: string, args: string[], env: NodeJS.ProcessEnv, stdin?: Buffer): Promise<{ code: number | null; stderr: string }> {
    return new Promise((resolve, reject) => {
        const p = spawn(cmd, args, { env, stdio: ['pipe', 'pipe', 'pipe'] });
        let stderr = '';
        p.stderr.on('data', d => (stderr += d));
        p.stdout.resume();
        p.on('error', reject);
        p.on('close', code => resolve({ code, stderr }));
        p.stdin.end(stdin ?? Buffer.alloc(0));
    });
}

describe('astra-app lead spawn --file -', () => {
    it('sends a UTF-8 brief as it is, a BOM dropped', async () => {
        const alma = await fakeAlma();
        const env = { ...process.env, ALMA_API_URL: alma.url };
        const r = await run(process.execPath, [cliPath, 'lead', 'spawn', '--lead', 'alma:lead', '复核', '--file', '-'], env, Buffer.from('﻿' + BRIEF, 'utf8'));
        expect(r.code).toBe(0);
        expect(alma.spawns).toEqual([expect.objectContaining({ title: '复核', brief: BRIEF })]);
    });

    it.runIf(process.platform === 'win32')('keeps CJK through a Windows PowerShell pipe with a UTF-8 $OutputEncoding, and refuses an ASCII one', async () => {
        const alma = await fakeAlma();
        const env = { ...process.env, ALMA_API_URL: alma.url };
        // The command a lead runs, here-string and all; the brief is in the
        // script itself (as the lead's tool call has it), not on our stdin.
        const script = (utf8: boolean) =>
            [
                ...(utf8 ? ['$OutputEncoding = [Text.UTF8Encoding]::new($false)'] : []),
                "@'",
                BRIEF,
                "'@ | & '" + process.execPath + "' '" + cliPath + "' lead spawn --lead alma:lead \"复核\" --file -",
            ].join('\r\n');
        const ps = (utf8: boolean) => {
            // -EncodedCommand is UTF-16LE, so the script's CJK reaches
            // PowerShell intact; only the pipe to node can lose it.
            const enc = Buffer.from(script(utf8), 'utf16le').toString('base64');
            return execFileAsync('powershell.exe', ['-NoProfile', '-NonInteractive', '-EncodedCommand', enc], { env }).then(
                () => ({ code: 0, stderr: '' }),
                (e: { code?: number; stderr?: string }) => ({ code: e.code ?? 1, stderr: String(e.stderr ?? '') }),
            );
        };

        const ok = await ps(true);
        expect(ok.stderr).toBe('');
        expect(alma.spawns).toHaveLength(1);
        expect(alma.spawns[0].brief.trim()).toBe(BRIEF);
        expect(alma.spawns[0].title).toBe('复核');

        const bad = await ps(false);
        expect(bad.code).not.toBe(0);
        expect(bad.stderr).toContain('$OutputEncoding');
        expect(alma.spawns).toHaveLength(1);
    }, 60_000);
});
