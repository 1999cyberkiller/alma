import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import { RemoteMachine, lookScript, machineOf, mirrorPath, parseLook, remoteAddress, syncCopy, type MachineExec } from './core-machine';
import { HerdrImageStore, HerdrTranscript } from './transcript';

const SID = '019a5e2c-1111-7222-8333-944455556666';

/** A remote machine's files, and an exec that answers the lines core-machine sends the way sh would. */
function fakeMachine(files: Map<string, string>, look: () => string): { exec: MachineExec; lines: string[] } {
    const lines: string[] = [];
    const exec: MachineExec = async (_machine, line) => {
        lines.push(line);
        const ok = (text: string | Buffer) => ({ code: 0, stdout: Buffer.isBuffer(text) ? text : Buffer.from(text) });
        if (line.includes('pgrep codex')) return ok(look());
        const head = /^head -n 1 '(.+)'$/.exec(line);
        if (head) {
            const text = files.get(head[1]);
            return text === undefined ? { code: 1, stdout: Buffer.alloc(0) } : ok(text.slice(0, text.indexOf('\n') + 1));
        }
        if (line.includes('.pi/agent/sessions') && line.includes('ls -t')) {
            const id = /-name '\*_(.+?)\.jsonl'/.exec(line)?.[1];
            const hit = [...files.keys()].find(f => (f.includes('/.pi/') || f.includes('/.omp/')) && f.endsWith(`_${id}.jsonl`));
            return ok(hit ? `N ${hit}\n` : '');
        }
        if (line.includes('.codex/sessions') && line.includes('ls -t')) {
            const hit = [...files.keys()].find(f => f.endsWith(`-${SID}.jsonl`));
            return ok(hit ? `N ${hit}\n` : '');
        }
        if (line.includes('/.system_generated/logs/transcript.jsonl') && line.includes('ls -t')) {
            const hit = [...files.keys()].find(f => f.endsWith('/transcript.jsonl'));
            return ok(hit ? `N ${hit}\n` : '');
        }
        const copy = /^f='(.+?)'; .*tail -c \+(\d+) "\$f" \| head -c (\d+)$/.exec(line);
        if (copy) {
            const text = files.get(copy[1]);
            if (text === undefined) return { code: 3, stdout: Buffer.alloc(0) };
            const buf = Buffer.from(text);
            const from = Number(copy[2]) - 1;
            return ok(Buffer.concat([Buffer.from(`${buf.length}\n`), buf.subarray(from, from + Number(copy[3]))]));
        }
        return { code: 127, stdout: Buffer.alloc(0) };
    };
    return { exec, lines };
}

const pad = (n: number) => String(n).padStart(2, '0');

describe('herdr-core machines', () => {
    let dir: string;
    beforeEach(() => {
        dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-hc-machine-'));
    });
    afterEach(() => fs.rmSync(dir, { recursive: true, force: true }));

    it("knows another machine's terminals by their address", () => {
        expect(machineOf('t7')).toBeNull();
        expect(machineOf('box/t7')).toBe('box');
        expect(remoteAddress('box', 't7')).toBe('box/t7');
        expect(remoteAddress('box', 'box/t7')).toBe('box/t7');
    });

    it('asks after the Claude processes it is given, and nothing a pid could smuggle in', () => {
        const script = lookScript([42, -1, 1.5, 77]);
        expect(script).toContain('for p in 42 77; do');
    });

    it("reads a look: Codex processes on the machine's clock, as this hc addresses their panes", () => {
        const localNow = 1_800_000_000_000;
        const rollout = '/home/u/.codex/sessions/2026/11/09/rollout-2026-11-09T10-00-00-' + SID + '.jsonl';
        const text = [
            'now 1800000100', // the machine is 100 s ahead
            'home /home/u',
            'P   501 01:05 /usr/bin/codex HOME=/home/u HC_TERMINAL_ID=t7',
            'P   502 1-00:00:00 /usr/bin/codex app-server --managed-daemon HC_TERMINAL_ID=t3',
            'P   503 00:10 /usr/bin/codex resume ' + SID + ' HC_TERMINAL_ID=t8',
            'L p501',
            'L f5',
            `L n${rollout}`,
            `F 1800000090 2048 ${rollout}`,
            'C\t900\t/home/u/.claude\t{ "sessionId": "abcdef12-3456", "cwd": "/home/u/proj" }',
            'C\t901\t/home/u/.claude\tnot json',
            'noise',
        ].join('\n');
        const look = parseLook(text, 'box', localNow);
        expect(look.skew).toBe(100_000);
        expect(look.home).toBe('/home/u');
        expect(look.codex).toEqual([
            { paneId: 'box/t7', started: 1_800_000_100_000 - 65_000, rollout },
            { paneId: 'box/t8', resume: SID, started: 1_800_000_100_000 - 10_000 },
        ]);
        expect(look.files.get(rollout)).toEqual({ mtimeMs: 1_800_000_090_000, size: 2048 });
        expect([...look.claude]).toEqual([[900, { id: 'abcdef12-3456', cwd: '/home/u/proj', dir: '/home/u/.claude' }]]);
    });

    it("takes a rollout lsof names by its real path for the one listed under the machine's home", () => {
        const listed = `/home/u/.codex/sessions/2026/11/09/rollout-2026-11-09T10-00-00-${SID}.jsonl`;
        const real = `/private${listed}`;
        const text = ['now 1800000000', 'home /home/u', 'P 501 00:10 codex HC_TERMINAL_ID=t7', 'L p501', `L n${real}`, `F 1800000000 10 ${listed}`].join('\n');
        expect(parseLook(text, 'box', 1_800_000_000_000).codex).toEqual([{ paneId: 'box/t7', started: 1_800_000_000_000 - 10_000, rollout: listed }]);
    });

    it('copies whole lines only, goes on from where the copy ends, and starts over when the file is replaced', async () => {
        const remote = '/home/u/.codex/sessions/r.jsonl';
        const files = new Map([[remote, '{"a":1}\n{"b":']]);
        const { exec } = fakeMachine(files, () => '');
        const local = mirrorPath(dir, 'box', remote);
        await syncCopy(exec, 'box', remote, local);
        expect(fs.readFileSync(local, 'utf8')).toBe('{"a":1}\n');
        files.set(remote, '{"a":1}\n{"b":2}\n{"c":3}\n');
        await syncCopy(exec, 'box', remote, local);
        expect(fs.readFileSync(local, 'utf8')).toBe('{"a":1}\n{"b":2}\n{"c":3}\n');
        files.set(remote, '{"z":0}\n');
        await syncCopy(exec, 'box', remote, local);
        expect(fs.readFileSync(local, 'utf8')).toBe('{"z":0}\n');
    });

    it("finds the thread a remote Codex is in from that machine's processes and rollouts, and copies its transcript here", async () => {
        const now = Date.now();
        const d = new Date(now);
        const day = `${d.getFullYear()}/${pad(d.getMonth() + 1)}/${pad(d.getDate())}`;
        const rollout = `/home/u/.codex/sessions/${day}/rollout-2026-11-09T10-00-00-${SID}.jsonl`;
        const meta = {
            type: 'session_meta',
            payload: { id: SID, cwd: '/home/u/proj', timestamp: new Date(now - 20_000).toISOString(), originator: 'codex-tui' },
        };
        const body = `${JSON.stringify(meta)}\n${JSON.stringify({ type: 'response_item', payload: { type: 'message', role: 'user', content: [] } })}\n`;
        const files = new Map([[rollout, body]]);
        const look = () =>
            [
                `now ${Math.floor(Date.now() / 1000)}`,
                'home /home/u',
                'P 501 00:30 codex HC_TERMINAL_ID=t7',
                'L p501',
                `L n${rollout}`,
                `F ${Math.floor(now / 1000)} ${body.length} ${rollout}`,
            ].join('\n');
        const { exec } = fakeMachine(files, look);
        const machine = new RemoteMachine('box', exec, dir);
        const pane = { pane_id: 'box/t7', cwd: '/home/u/proj', agent: 'codex', agent_session: null };
        await machine.refresh();
        expect(machine.home).toBe('/home/u');
        expect(machine.codex.find([pane])).toEqual([{ paneId: 'box/t7', sessionId: SID }]);

        const file = await machine.mirror('codex', SID);
        expect(file).toBe(mirrorPath(dir, 'box', rollout));
        expect(fs.readFileSync(file!, 'utf8')).toBe(body);
    });

    it("reads a look's agy processes: the terminal each runs in and the conversation whose lock it wrote last (X: @Orz_C)", () => {
        const A = '6f1c2a9e-3b4d-4e5f-8a7b-0c1d2e3f4a5b';
        const B = '7a2b3c4d-5e6f-4a1b-9c8d-7e6f5a4b3c2d';
        expect(lookScript([])).not.toContain('presence');
        expect(lookScript([], [], true)).toContain("pgrep -f '(^|/)(agy|antigravity|antigravity-cli)( |$)'");
        const text = [
            'now 1800000000',
            'home /home/u',
            'A 700 /usr/bin/agy HOME=/home/u HC_TERMINAL_ID=t1n',
            `K 700 1799999000 /home/u/.gemini/antigravity-cli/presence/${A}.lock`,
            `K 700 1799999500 /home/u/.gemini/antigravity-cli/presence/${B}.lock`,
            'A 701 /usr/bin/agy HC_TERMINAL_ID=t2',
            'A 702 /usr/bin/agy',
            `K 702 1799999900 /home/u/.gemini/antigravity-cli/presence/${A}.lock`,
            `K 703  /home/u/.gemini/x/presence/${A}.lock`,
        ].join('\n');
        const look = parseLook(text, '192.168.234.17', 1_800_000_000_000);
        expect([...look.agy]).toEqual([['192.168.234.17/t1n', { id: B, root: '/home/u/.gemini/antigravity-cli' }]]);
        expect([...look.agyPanes]).toEqual(['192.168.234.17/t1n', '192.168.234.17/t2']);
    });

    it('asks after pi and omp processes and their session files only when there are some', () => {
        expect(lookScript([])).not.toContain('.pi/agent/sessions');
        const script = lookScript([], [31, -2, 32]);
        expect(script).toContain('ps -o pid=,etime= -p 31,32');
        expect(script).toContain('"$HOME/.omp/agent/sessions"');
    });

    it("finds the session a remote pi or omp is in from that machine's session files, and copies its transcript here", async () => {
        const at = (ms: number) => new Date(ms).toISOString().replace(/[:.]/g, '-');
        let t = 1_800_000_000_000;
        const now = () => t;
        const old = '01a1dd56-0000-7000-8000-000000000001';
        const begun = '01a1dd56-0000-7000-8000-000000000002';
        const omp = '01a1dd56-0000-7000-8000-000000000003';
        const piDir = '/home/u/.pi/agent/sessions/--srv-app--';
        // omp names a folder under home for its path from home; home is a symlink to /data/u.
        const ompDir = '/home/u/.omp/agent/sessions/-proj';
        const piFiles: string[] = [`S ${(t - 3_600_000) / 1000} 10 ${piDir}/${at(t - 3_600_000)}_${old}.jsonl`];
        const look = () => ['now ' + t / 1000, 'home /home/u', 'real /data/u', 'tmp /tmp', 'E 41 00:20', 'E 42 01:00', ...piFiles].join('\n');
        const files = new Map<string, string>([[`${ompDir}/${at(t - 50_000)}_${omp}.jsonl`, '{"type":"session"}\n']]);
        const { exec } = fakeMachine(files, look);
        const machine = new RemoteMachine('box', exec, dir, now);
        const pi = { pane_id: 'box/t1', agent: 'pi', cwd: '/srv/app', pid: 41, argv: ['pi'], agent_session: null };
        const ompPane = { pane_id: 'box/t2', agent: 'omp', cwd: '/data/u/proj', pid: 42, argv: ['omp'], agent_session: null };
        await machine.refresh([], [41, 42]);
        // A pi just run has said nothing yet: the old session in its folder is not its.
        expect(machine.piFind([pi])).toEqual([]);

        // It begins one; omp's, begun as it started, is found in omp's own folder.
        piFiles.push(`S ${t / 1000} 10 ${piDir}/${at(t - 15_000)}_${begun}.jsonl`);
        piFiles.push(`S ${t / 1000} 20 ${ompDir}/${at(t - 50_000)}_${omp}.jsonl`);
        t += 6_000;
        await machine.refresh([], [41, 42]);
        expect(machine.piFind([pi, ompPane])).toEqual([
            { paneId: 'box/t1', value: `pi:id:${begun}` },
            { paneId: 'box/t2', value: `omp:id:${omp}` },
        ]);
        // Only changes are given.
        expect(machine.piFind([{ ...pi, agent_session: { value: begun } }])).toEqual([]);
        // `pi -c` takes up the last one, however old.
        expect(machine.piFind([{ ...pi, argv: ['pi', '-c'], cwd: '/srv/app' }])[0].value).toBe(`pi:id:${begun}`);

        const file = await machine.mirror('pi', omp);
        expect(fs.readFileSync(file!, 'utf8')).toBe('{"type":"session"}\n');
    });

    it('gives two pis in one folder each the session begun as it started', async () => {
        const at = (ms: number) => new Date(ms).toISOString().replace(/[:.]/g, '-');
        const t = 1_800_000_000_000;
        const dir2 = '/home/u/.pi/agent/sessions/--w--';
        const a = '01a1dd56-0000-7000-8000-00000000000a';
        const b = '01a1dd56-0000-7000-8000-00000000000b';
        const look = () =>
            [
                'now ' + t / 1000,
                'home /home/u',
                'real /home/u',
                'tmp /tmp',
                'E 51 05:00',
                'E 52 01:00',
                `S ${t / 1000} 10 ${dir2}/${at(t - 299_000)}_${a}.jsonl`,
                `S ${(t - 1000) / 1000} 10 ${dir2}/${at(t - 59_000)}_${b}.jsonl`,
            ].join('\n');
        const { exec } = fakeMachine(new Map(), look);
        const machine = new RemoteMachine('box', exec, dir, () => t);
        await machine.refresh([], [51, 52]);
        const p1 = { pane_id: 'box/t1', agent: 'pi', cwd: '/w', pid: 51, argv: ['pi'], agent_session: null };
        const p2 = { pane_id: 'box/t2', agent: 'pi', cwd: '/w', pid: 52, argv: ['pi'], agent_session: null };
        expect(machine.piFind([p1, p2])).toEqual([
            { paneId: 'box/t1', value: `pi:id:${a}` },
            { paneId: 'box/t2', value: `pi:id:${b}` },
        ]);
    });

    for (const agent of ['pi', 'omp'] as const)
        it(`doesn't move an idle remote ${agent} onto the session the other one in its folder began later and keeps writing (X: @Orz_C)`, async () => {
            const at = (ms: number) => new Date(ms).toISOString().replace(/[:.]/g, '-');
            let t = 1_800_000_000_000;
            const dir2 = `/home/u/.${agent}/agent/sessions/--w--`;
            const one = '01a1dd56-0000-7000-8000-0000000000f1';
            const two = '01a1dd56-0000-7000-8000-0000000000f2';
            const next = '01a1dd56-0000-7000-8000-0000000000f3';
            const files = [
                `S ${(t - 300_000) / 1000} 10 ${dir2}/${at(t - 599_000)}_${one}.jsonl`,
                `S ${(t - 110_000) / 1000} 10 ${dir2}/${at(t - 119_000)}_${two}.jsonl`,
            ];
            // The processes started 10 and 2 minutes before the first look.
            const t0 = t;
            const etime = (ago: number) => `${Math.floor(ago / 60_000)}:${String(Math.floor(ago / 1000) % 60).padStart(2, '0')}`;
            const look = () =>
                [
                    'now ' + t / 1000,
                    'home /home/u',
                    'real /home/u',
                    'tmp /tmp',
                    `E 51 ${etime(t - t0 + 600_000)}`,
                    `E 52 ${etime(t - t0 + 120_000)}`,
                    ...files,
                ].join('\n');
            const machine = new RemoteMachine('box', fakeMachine(new Map(), look).exec, dir, () => t);
            await machine.refresh([], [51, 52]);
            const p1 = { pane_id: 'box/t1', agent, cwd: '/w', pid: 51, argv: [agent], agent_session: { value: one } };
            const p2 = { pane_id: 'box/t2', agent, cwd: '/w', pid: 52, argv: [agent], agent_session: { value: two } };
            expect(machine.piFind([p1, p2])).toEqual([]);
            // p1 begins another (/new) and goes on writing it; p2 sits idle.
            const begun = t - 20_000;
            for (let i = 0; i < 3; i++) {
                t += 6_000;
                files[2] = `S ${(t - 1_000) / 1000} 10 ${dir2}/${at(begun)}_${next}.jsonl`;
                await machine.refresh([], [51, 52]);
                for (const panes of [
                    [p1, p2],
                    [p2, p1],
                ])
                    expect(machine.piFind(panes).filter(f => f.paneId === 'box/t2')).toEqual([]);
                // Unlabelled, it gets back the one it began as it started, not p1's.
                expect(machine.piFind([p1, { ...p2, agent_session: null }]).filter(f => f.paneId === 'box/t2')).toEqual([
                    { paneId: 'box/t2', value: `${agent}:id:${two}` },
                ]);
            }
        });

    it("keeps a remote pi in its session when another pi in its folder closes, not taking that one's talk", async () => {
        const at = (ms: number) => new Date(ms).toISOString().replace(/[:.]/g, '-');
        const t = 1_800_000_000_000;
        const dir2 = '/home/u/.pi/agent/sessions/--w--';
        const a = '01a1dd56-0000-7000-8000-00000000000a';
        const b = '01a1dd56-0000-7000-8000-00000000000b';
        const look = () =>
            [
                'now ' + t / 1000,
                'home /home/u',
                'real /home/u',
                'tmp /tmp',
                'E 51 05:00',
                `S ${(t - 120_000) / 1000} 10 ${dir2}/${at(t - 299_000)}_${a}.jsonl`,
                `S ${(t - 1000) / 1000} 10 ${dir2}/${at(t - 59_000)}_${b}.jsonl`,
            ].join('\n');
        const { exec } = fakeMachine(new Map(), look);
        const machine = new RemoteMachine('box', exec, dir, () => t);
        await machine.refresh([], [51]);
        const p1 = { pane_id: 'box/t1', agent: 'pi', cwd: '/w', pid: 51, argv: ['pi'], agent_session: { value: a } };
        // b was the session of box/t2, closed since: written to last, it is still not p1's.
        const held = new Map([
            [a, 'box/t1'],
            [b, 'box/t2'],
        ]);
        expect(machine.piFind([p1], (kind, id) => (kind === 'pi' ? held.get(id) : undefined))).toEqual([]);
    });

    it('keeps a woken remote pi in the session Alma started it on, written since or not, until it begins a later one', async () => {
        const at = (ms: number) => new Date(ms).toISOString().replace(/[:.]/g, '-');
        let t = 1_800_000_000_000;
        const piDir = '/home/u/.pi/agent/sessions/--srv-app--';
        const slept = '01a1dd56-0000-7000-8000-0000000000c1';
        const later = '01a1dd56-0000-7000-8000-0000000000c2';
        // Last written an hour ago; the pi woken on it came up 20 s ago.
        const piFiles = [`S ${(t - 3_600_000) / 1000} 10 ${piDir}/${at(t - 7_200_000)}_${slept}.jsonl`];
        const look = () => ['now ' + t / 1000, 'home /home/u', 'real /home/u', 'tmp /tmp', 'E 41 00:20', ...piFiles].join('\n');
        const { exec } = fakeMachine(new Map(), look);
        const machine = new RemoteMachine('box', exec, dir, () => t);
        await machine.refresh([], [41]);
        const pi = { pane_id: 'box/t1', agent: 'pi', cwd: '/srv/app', pid: 41, argv: ['pi'], agent_session: { value: slept }, launched: slept };
        expect(machine.piFind([pi])).toEqual([]);
        // Without it the label went.
        expect(machine.piFind([{ ...pi, launched: null }])).toEqual([{ paneId: 'box/t1', value: '' }]);
        expect(machine.piFind([{ ...pi, agent_session: null }])).toEqual([{ paneId: 'box/t1', value: `pi:id:${slept}` }]);
        // `/new`, and a message in it.
        piFiles.push(`S ${t / 1000} 10 ${piDir}/${at(t - 5_000)}_${later}.jsonl`);
        t += 6_000;
        await machine.refresh([], [41]);
        expect(machine.piFind([pi])).toEqual([{ paneId: 'box/t1', value: `pi:id:${later}` }]);
    });

    it('reads remote pi-sessions/<pid>.json via lookScript and self-heals a stolen remote session', async () => {
        const script = lookScript([], [41, 42]);
        expect(script).toContain('.cache/astra-app/pi-sessions/$p.json');
        const at = (ms: number) => new Date(ms).toISOString().replace(/[:.]/g, '-');
        const t = 1_800_000_000_000;
        const piDir = '/home/u/.pi/agent/sessions/--srv-app--';
        const s1 = '01a1dd56-0000-7000-8000-0000000000e1';
        const s2 = '01a1dd56-0000-7000-8000-0000000000e2';
        const look = [
            `now ${t / 1000}`,
            'home /home/u',
            'real /home/u',
            'tmp /tmp',
            'E 41 01:00:00',
            'E 42 00:10',
            `I\t41\t${JSON.stringify({ v: 1, pid: 41, sessionId: s1, terminalId: 't1', at: t - 3_500_000 })}`,
            `S ${(t - 5_000) / 1000} 10 ${piDir}/${at(t - 86_400_000)}_${s1}.jsonl`,
            `S ${(t - 2_000) / 1000} 10 ${piDir}/${at(t - 9_000)}_${s2}.jsonl`,
        ].join('\n');
        const { exec } = fakeMachine(new Map(), () => look);
        const machine = new RemoteMachine('box', exec, dir, () => t);
        await machine.refresh([], [41, 42]);
        expect(machine.piSession(41, 't1')).toBe(s1);
        expect(machine.piSession(41, 't9')).toBeNull();
        const p1 = { pane_id: 'box/t1', agent: 'pi', cwd: '/srv/app', pid: 41, argv: ['pi'], agent_session: { value: s2 } };
        const p2 = { pane_id: 'box/t2', agent: 'pi', cwd: '/srv/app', pid: 42, argv: ['pi'], agent_session: null };
        expect(machine.piFind([p1, p2])).toEqual([
            { paneId: 'box/t1', value: `pi:id:${s1}`, by: 'pi-ext:41' },
            { paneId: 'box/t2', value: `pi:id:${s2}` },
        ]);
        // Without extension on pid 41, stolen label s2 (owned by pid 42's boot) is still yielded to p2.
        const lookNoExt = look
            .split('\n')
            .filter(l => !l.startsWith('I\t'))
            .join('\n');
        const m2 = new RemoteMachine('box', fakeMachine(new Map(), () => lookNoExt).exec, dir, () => t);
        await m2.refresh([], [41, 42]);
        expect(m2.piFind([p1, p2])).toEqual([
            { paneId: 'box/t1', value: '' },
            { paneId: 'box/t2', value: `pi:id:${s2}` },
        ]);
    });

    it('says so when hc cannot run anything on the machine', async () => {
        const machine = new RemoteMachine('win', async () => ({ code: 1, stdout: Buffer.from("'export' is not recognized") }), dir);
        await machine.refresh();
        expect(machine.unreadable).toBe(true);
        expect(machine.codex.find([{ pane_id: 'win/t1', cwd: 'C:\\x', agent: 'codex', agent_session: null }])).toEqual([]);
    });

    it('mirrors both transcript.jsonl and transcript_full.jsonl for remote agy sessions', async () => {
        const agySid = '7d1c3b52-6a0e-4c4f-9a51-2f3e8d9b0a11';
        const remoteDir = `/home/u/.gemini/antigravity-cli/brain/${agySid}/.system_generated/logs`;
        const remoteCompact = `${remoteDir}/transcript.jsonl`;
        const remoteFull = `${remoteDir}/transcript_full.jsonl`;
        const fullText = `_spool\n${'remote full line\n'.repeat(120)}tail`;
        const files = new Map([
            [
                remoteCompact,
                `${JSON.stringify({
                    step_index: 1,
                    source: 'MODEL',
                    type: 'PLANNER_RESPONSE',
                    status: 'DONE',
                    created_at: '2026-12-15T10:00:01Z',
                    content: '_spool\n<truncated 2040 bytes>\ntail',
                    truncated_fields: ['content'],
                })}\n`,
            ],
            [
                remoteFull,
                `${JSON.stringify({
                    step_index: 1,
                    source: 'MODEL',
                    type: 'PLANNER_RESPONSE',
                    status: 'DONE',
                    created_at: '2026-12-15T10:00:01Z',
                    content: fullText,
                })}\n`,
            ],
        ]);
        const { exec } = fakeMachine(files, () => '');
        const machine = new RemoteMachine('box', exec, dir, () => 1_800_000_000_000);
        const local = await machine.mirror('agy', agySid);
        expect(local).not.toBeNull();
        expect(fs.existsSync(path.join(path.dirname(local!), 'transcript_full.jsonl'))).toBe(true);
        const items = new HerdrTranscript(local!, new HerdrImageStore(dir), false, 'agy').readBefore(-1, 20).items;
        expect(items[0]?.text).toBe(fullText);
    });
});
