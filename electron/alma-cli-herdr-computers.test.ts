/**
 * Work goes to the computer that has the project. `astra-app herdr computers
 * --workspaces` shows every computer (this one and the user's others), online
 * or not, with the workspaces open in herdr on each; `--computer auto` on
 * `astra-app herdr new` / `astra-app lead spawn` picks the one that has the project and
 * says why, or refuses with the reason — it never quietly runs here when the
 * project is elsewhere (Ari_Yin_ on X: the agent should choose the machine).
 */
import { execFile } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync } from 'node:fs';
import { createServer, type Server } from 'node:http';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { promisify } from 'node:util';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';

const execFileAsync = promisify(execFile);
const cliPath = path.resolve(process.cwd(), 'bin/alma');

const HOME_PC = 'a1b2c3d4e5f60718';
const BUILD_BOX = 'ffffeeeeddddcccc';

let server: Server | null = null;
let home = '';
beforeEach(() => {
    home = mkdtempSync(path.join(tmpdir(), 'alma-fleet-'));
});
afterEach(async () => {
    await new Promise<void>(resolve => (server ? server.close(() => resolve()) : resolve()));
    server = null;
    rmSync(home, { recursive: true, force: true });
});

type Call = { method: string; url: string; body: Record<string, unknown> | null };

const ws = (id: string, label: string, folder: string, statuses: string[] = ['idle']) => ({
    workspace_id: id,
    label,
    folder,
    chats: statuses.map((status, i) => ({ pane_id: `${id}:p${i + 1}`, agent: 'claude', status, tab: `t${i + 1}` })),
});

/** This computer has "alma"; Home PC has "game"; Build box is down unless `buildBoxUp`. */
async function fakeAlma(opts: { buildBoxUp?: boolean; buildBoxGame?: boolean } = {}) {
    const calls: Call[] = [];
    server = createServer((req, res) => {
        let raw = '';
        req.on('data', c => (raw += c));
        req.on('end', () => {
            const body = raw ? (JSON.parse(raw) as Record<string, unknown>) : null;
            calls.push({ method: req.method!, url: req.url!, body });
            res.setHeader('Content-Type', 'application/json');
            const send = (status: number, v: unknown) => {
                res.statusCode = status;
                res.end(JSON.stringify(v));
            };
            const u = req.url!;
            if (u === '/api/herdr/workspaces') return send(200, { workspaces: [ws('w1', 'alma', path.join(home, 'projects/alma'), ['idle', 'working'])] });
            if (u === '/api/herdr/computers')
                return send(200, {
                    computers: [
                        { id: HOME_PC, label: 'Home PC', state: 'idle' },
                        { id: BUILD_BOX, label: 'Build box', state: 'error' },
                    ],
                });
            if (u === `/api/herdr/computers/${HOME_PC}/workspaces`) return send(200, { workspaces: [ws('w7', 'game', '/home/me/code/game')] });
            if (u === `/api/herdr/computers/${BUILD_BOX}/workspaces`) {
                if (!opts.buildBoxUp) return send(502, { error: { code: 'host_unreachable', message: 'dial tcp: i/o timeout' } });
                return send(200, { workspaces: opts.buildBoxGame ? [ws('w2', 'game', '/Users/ci/code/game')] : [ws('w2', 'ci', '/Users/ci/ci')] });
            }
            if (req.method === 'POST' && (u === '/api/herdr/task' || /^\/api\/herdr\/computers\/[a-f0-9]{16}\/task$/.test(u)))
                return send(200, { line: `Herdr chat: w7:p9 [claude] in "${String(body?.workspace)}" — Build`, result: { cwd: '/somewhere' }, followed: false });
            if (req.method === 'POST' && u === '/api/lead/spawn') {
                const c = body?.computer ? { id: String(body.computer), label: 'Home PC' } : null;
                return send(200, { n: 1, title: body?.title, agent: 'claude', computer: c, ref: c ? `herdr:${c.id}/w7:p9` : 'herdr:w1:p9', state: 'starting' });
            }
            send(404, { error: { code: 'not_found', message: `unexpected ${req.method} ${u}` } });
        });
    });
    await new Promise<void>(resolve => server!.listen(0, '127.0.0.1', resolve));
    const a = server.address();
    if (!a || typeof a === 'string') throw new Error('no port');
    return { url: `http://127.0.0.1:${a.port}`, calls };
}

async function alma(url: string, args: string[], env: Record<string, string> = {}) {
    try {
        const { stdout, stderr } = await execFileAsync(process.execPath, [cliPath, ...args], {
            env: { ...process.env, ALMA_API_URL: url, HOME: home, ALMA_THREAD_ID: '', ALMA_MESSAGE_ID: '', HERDR_PANE_ID: '', HC_TERMINAL_ID: '', ALMA_HERDR_FLEET_TIMEOUT_MS: '3000', ...env },
            cwd: home,
        });
        return { code: 0, stdout, stderr };
    } catch (e) {
        const err = e as { code: number; stdout: string; stderr: string };
        return { code: err.code, stdout: err.stdout, stderr: err.stderr };
    }
}

const taskCalls = (calls: Call[]) => calls.filter(c => c.method === 'POST' && c.url.endsWith('/task'));

describe('astra-app herdr computers --workspaces', () => {
    it('lists this computer and the others, online or not, each with its workspaces', async () => {
        const f = await fakeAlma();
        const r = await alma(f.url, ['herdr', 'computers', '--workspaces']);
        expect(r.code).toBe(0);
        const lines = r.stdout.split('\n');
        expect(lines[0]).toMatch(/^this computer {2}".+" {2}online$/);
        expect(lines[1]).toMatch(/w1\s+"alma"\s+~\/projects\/alma\s+2 chats \(1 free\)/);
        expect(r.stdout).toContain(`${HOME_PC}  "Home PC"  connected`);
        expect(r.stdout).toMatch(/w7\s+"game"\s+\/home\/me\/code\/game\s+1 chat \(1 free\)/);
        expect(r.stdout).toContain(`${BUILD_BOX}  "Build box"  unreachable: dial tcp: i/o timeout`);
        expect(r.stdout).toContain('--computer auto');
    });

    it('--json gives the same as data', async () => {
        const f = await fakeAlma();
        const r = await alma(f.url, ['herdr', 'computers', '--json']);
        const o = JSON.parse(r.stdout) as { computers: { id: string | null; local: boolean; online: boolean; workspaces: { id: string; label: string }[] | null; error?: string }[] };
        expect(o.computers.map(c => [c.id, c.local, c.online])).toEqual([
            [null, true, true],
            [HOME_PC, false, true],
            [BUILD_BOX, false, false],
        ]);
        expect(o.computers[1].workspaces).toEqual([{ id: 'w7', label: 'game', folder: '/home/me/code/game', chats: 1, free: 1 }]);
        expect(o.computers[2]).toMatchObject({ workspaces: null, error: 'dial tcp: i/o timeout' });
    });

    it('plain `computers` points at --workspaces', async () => {
        const f = await fakeAlma();
        const r = await alma(f.url, ['herdr', 'computers']);
        expect(r.stdout).toContain('astra-app herdr computers --workspaces');
    });
});

describe('astra-app herdr new --computer auto', () => {
    it('sends the task to the computer that has the project open, by its workspace id there', async () => {
        const f = await fakeAlma();
        const r = await alma(f.url, ['herdr', 'new', '--computer', 'auto', '--workspace', 'game', '--title', 'Build', 'Bake the lightmaps']);
        expect(r.code).toBe(0);
        expect(r.stdout).toMatch(/^Computer: "Home PC" \(a1b2c3d4e5f60718\) — workspace "game" is open in herdr on "Home PC"/);
        expect(r.stdout).toContain('not reachable, so not checked: "Build box"');
        expect(r.stdout).toContain(`on "Home PC" (${HOME_PC})`);
        const t = taskCalls(f.calls);
        expect(t).toHaveLength(1);
        expect(t[0].url).toBe(`/api/herdr/computers/${HOME_PC}/task`);
        expect(t[0].body).toMatchObject({ workspace: 'w7', text: 'Bake the lightmaps' });
    });

    it('stays on this computer when the project is open here', async () => {
        const f = await fakeAlma();
        const r = await alma(f.url, ['herdr', 'new', '--computer', 'auto', '--workspace', 'alma', 'Fix it']);
        expect(r.code).toBe(0);
        expect(r.stdout).toMatch(/^Computer: this computer \(.+\) — workspace "alma" is open in herdr on this computer/);
        const t = taskCalls(f.calls);
        expect(t.map(c => c.url)).toEqual(['/api/herdr/task']);
        expect(t[0].body).toMatchObject({ workspace: 'alma' });
    });

    it('a folder that is not here matches the same place under the other computer\'s home', async () => {
        const f = await fakeAlma();
        const r = await alma(f.url, ['herdr', 'new', '--computer', 'auto', '--cwd', '~/code/game', 'Fix it']);
        expect(r.code).toBe(0);
        const t = taskCalls(f.calls);
        expect(t[0].url).toBe(`/api/herdr/computers/${HOME_PC}/task`);
        // That computer's workspace, not this computer's path.
        expect(t[0].body).toMatchObject({ workspace: 'w7' });
        expect(t[0].body?.cwd).toBeUndefined();
    });

    it('a folder on this disk that no workspace has open stays here', async () => {
        mkdirSync(path.join(home, 'code/blog'), { recursive: true });
        const f = await fakeAlma();
        const r = await alma(f.url, ['herdr', 'new', '--computer', 'auto', '--cwd', path.join(home, 'code/blog'), '--new-workspace', 'RSS']);
        expect(r.code).toBe(0);
        expect(r.stdout).toContain("is on this computer's disk");
        expect(taskCalls(f.calls).map(c => c.url)).toEqual(['/api/herdr/task']);
    });

    it('refuses, with what it found, when two other computers both have it', async () => {
        const f = await fakeAlma({ buildBoxUp: true, buildBoxGame: true });
        const r = await alma(f.url, ['herdr', 'new', '--computer', 'auto', '--workspace', 'game', 'Fix it']);
        expect(r.code).not.toBe(0);
        expect(r.stderr).toMatch(/can't pick a computer: workspace "game" is open on more than one computer: "Home PC" .*"Build box" .*Pass --computer <name>.*\(ambiguous\)/);
        expect(taskCalls(f.calls)).toHaveLength(0);
    });

    it("refuses when no computer has it, naming the ones it couldn't check — never this computer by default", async () => {
        const f = await fakeAlma();
        const r = await alma(f.url, ['herdr', 'new', '--computer', 'auto', '--workspace', 'nothere', 'Fix it']);
        expect(r.code).not.toBe(0);
        expect(r.stderr).toMatch(/no herdr workspace matches workspace "nothere" on this computer \(.+\), "Home PC"; not reachable, so not checked: "Build box" \(dial tcp: i\/o timeout\).*\(not_found\)/);
        expect(taskCalls(f.calls)).toHaveLength(0);
    });

    it('is only for new: a chat already has its computer', async () => {
        const f = await fakeAlma();
        const r = await alma(f.url, ['herdr', 'send', '--computer', 'auto', '--pane', 'w7:p1', 'hi']);
        expect(r.code).not.toBe(0);
        expect(r.stderr).toContain('--computer auto is for astra-app herdr new');
    });
});

describe('astra-app herdr where', () => {
    it('says which computer and the flags to use', async () => {
        const f = await fakeAlma();
        const r = await alma(f.url, ['herdr', 'where', 'game']);
        expect(r.code).toBe(0);
        expect(r.stdout).toContain(`"Home PC" (${HOME_PC}) — workspace "game" is open in herdr on "Home PC"`);
        expect(r.stdout).toContain(`Use: --computer ${HOME_PC} --workspace w7`);
    });
});

describe('astra-app lead spawn --computer auto', () => {
    it("starts the thread on the project's computer", async () => {
        const f = await fakeAlma();
        const r = await alma(f.url, ['lead', 'spawn', '--computer', 'auto', '--workspace', 'game', 'Build', 'Pull main and run the release build'], { ALMA_THREAD_ID: 'th1' });
        expect(r.code).toBe(0);
        expect(r.stdout).toContain('Computer: "Home PC"');
        const spawn = f.calls.find(c => c.url === '/api/lead/spawn');
        expect(spawn?.body).toMatchObject({ lead: 'alma:th1', computer: HOME_PC, workspace: 'w7' });
        expect(spawn?.body?.cwd).toBeUndefined();
    });

    it('leaves --computer out when the project is here', async () => {
        const f = await fakeAlma();
        const r = await alma(f.url, ['lead', 'spawn', '--computer', 'auto', '--workspace', 'alma', 'Edit', 'Change the code'], { ALMA_THREAD_ID: 'th1' });
        expect(r.code).toBe(0);
        const spawn = f.calls.find(c => c.url === '/api/lead/spawn');
        expect(spawn?.body?.computer).toBeUndefined();
        expect(spawn?.body).toMatchObject({ workspace: 'alma' });
    });
});
