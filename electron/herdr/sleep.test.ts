import fs from 'fs';
import os from 'os';
import path from 'path';
import { describe, expect, it } from 'vitest';

import { AgentExits, backgroundWork, EXIT_GRACE_MS, claimSweep, WOKEN_CARRY_MS, FOLLOWED_AWAKE_MS, followKeepsAwake, herdrSharedDir, HerdrSleep, SWEEP_HOLD_MS, parsePs, pickSleepable, sideFolderMtime, sleepLimit, wakeTarget, type SleepingPane } from './sleep';

const tmp = () => path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'herdr-sleep-')), 'sleeping.json');

const entry = (over: Partial<SleepingPane> = {}): SleepingPane => ({
    pane_id: 'p1',
    tab_id: 't1',
    workspace_id: 'w1',
    agent: 'claude',
    agent_session: { agent: 'claude', kind: 'id', value: 's1' },
    args: ['--model', 'opus'],
    cwd: '/proj',
    terminal_title: 'Fix the bug',
    slept_at: 1,
    asleep: true,
    ...over,
});

describe('HerdrSleep', () => {
    it('shows a sleeping pane as its agent, idle, with its title', () => {
        const s = new HerdrSleep(null);
        s.add(entry());
        expect(s.overlay('p1', { agent: null })).toEqual({
            overlay: {
                agent: 'claude',
                agent_status: 'idle',
                agent_session: { agent: 'claude', kind: 'id', value: 's1' },
                sleeping: true,
                terminal_title_stripped: 'Fix the bug',
            },
            woke: false,
        });
        expect(s.overlay('p2', { agent: null })).toEqual({ overlay: null, woke: false });
    });

    it('says a pane woke once an agent runs in it again', () => {
        const s = new HerdrSleep(null);
        s.add(entry());
        expect(s.overlay('p1', { agent: 'claude' })).toEqual({ overlay: null, woke: true });
    });

    it('leaves a pane going to sleep alone while its agent still runs, and covers it once it quit', () => {
        const s = new HerdrSleep(null);
        s.add(entry({ asleep: false }));
        expect(s.overlay('p1', { agent: 'claude' })).toEqual({ overlay: null, woke: false });
        expect(s.overlay('p1', { agent: null }).overlay?.sleeping).toBe(true);
    });

    it('keeps sleeping panes across restarts, but not one that never finished going to sleep', () => {
        const file = tmp();
        const s = new HerdrSleep(file);
        s.add(entry());
        s.add(entry({ pane_id: 'p2', asleep: false }));
        const again = new HerdrSleep(file);
        expect(again.list().map(p => p.pane_id)).toEqual(['p1']);
        expect(again.get('p1')).toEqual(entry());
        again.prune(new Set());
        expect(new HerdrSleep(file).list()).toEqual([]);
    });
});

describe('pickSleepable', () => {
    const pane = (id: string, over: Record<string, unknown> = {}) => ({
        pane_id: id,
        tab_id: `t-${id}`,
        workspace_id: 'w1',
        agent: 'claude',
        agent_status: 'idle',
        agent_session: { agent: 'claude', kind: 'id', value: `s-${id}` },
        ...over,
    });
    const policy = (over: Partial<Parameters<typeof pickSleepable>[1]> = {}) => ({
        idleMs: 30 * 60_000,
        now: 100 * 60_000,
        perSweep: 10,
        lastActive: (p: { pane_id: string }) => (p.pane_id === 'fresh' ? 90 * 60_000 : p.pane_id === 'older' ? 0 : 10 * 60_000),
        keep: (p: { pane_id: string }) => p.pane_id === 'kept',
        ...over,
    });

    it('picks idle chats, the longest idle first, and leaves the rest awake', () => {
        const snap = {
            panes: [
                pane('a'),
                pane('older', { agent_status: 'done' }),
                pane('fresh'),
                pane('busy', { agent_status: 'working' }),
                pane('asks', { agent_status: 'blocked' }),
                pane('kept'),
                pane('focused', { focused: true }),
                pane('shell', { agent: null }),
                pane('agy', { agent: 'agy', agent_session: { agent: 'agy', value: 'x' } }),
                pane('gemini', { agent: 'gemini', agent_session: { agent: 'gemini', value: 'x' } }),
                pane('nosession', { agent_session: null }),
                pane('asleep', { sleeping: true }),
                pane('split1', { tab_id: 'ts' }),
                pane('split2', { tab_id: 'ts' }),
            ],
        };
        // agy opens its conversation again with --resume (#901); gemini can't.
        expect(pickSleepable(snap, policy()).map(c => c.pane.pane_id)).toEqual(['older', 'a', 'agy']);
        expect(pickSleepable(snap, policy({ perSweep: 1 })).map(c => c.pane.pane_id)).toEqual(['older']);
    });

    it('skips a chat whose last use is unknown', () => {
        expect(pickSleepable({ panes: [pane('a')] }, policy({ lastActive: () => null }))).toEqual([]);
    });

    it('takes each chat by its own idle time, and leaves one with none awake', () => {
        // 'a' idle 90 min, 'fresh' idle 10 min.
        const snap = { panes: [pane('a'), pane('fresh'), pane('never')] };
        const idleMsOf = (p: { pane_id: string }) => (p.pane_id === 'fresh' ? 5 * 60_000 : p.pane_id === 'never' ? null : 120 * 60_000);
        expect(pickSleepable(snap, policy({ idleMsOf })).map(c => c.pane.pane_id)).toEqual(['fresh']);
    });
});

// psiKENT: the Claude Code processes Alma started for tasks stayed up after
// the tasks were done, 98 of them. A chat Alma opened for a task quits its
// agent soon after the task is over; the user's own chats keep the usual wait.
describe('sleepLimit', () => {
    const rule = (over: Partial<Parameters<typeof sleepLimit>[1]> = {}) => ({
        sleepMs: 30 * 60_000,
        reapMs: 10 * 60_000,
        spawned: new Set(['alma', 'followed']),
        followed: (id: string) => id === 'followed',
        ...over,
    });

    it("quits Alma's own chats sooner once nobody follows their task", () => {
        expect(sleepLimit('alma', rule())).toBe(10 * 60_000);
        // The task is still followed (not confirmed over): the usual wait.
        expect(sleepLimit('followed', rule())).toBe(30 * 60_000);
        // The user's own chat: never the shorter one.
        expect(sleepLimit('mine', rule())).toBe(30 * 60_000);
    });

    it('never makes a chat wait longer than the usual sleep', () => {
        expect(sleepLimit('alma', rule({ reapMs: 60 * 60_000 }))).toBe(30 * 60_000);
    });

    it('turns off on its own, and works with sleeping off', () => {
        expect(sleepLimit('alma', rule({ reapMs: null }))).toBe(30 * 60_000);
        expect(sleepLimit('alma', rule({ sleepMs: null }))).toBe(10 * 60_000);
        expect(sleepLimit('mine', rule({ sleepMs: null }))).toBeNull();
        expect(sleepLimit('followed', rule({ sleepMs: null }))).toBeNull();
    });

    it('a follow keeps its chat awake only while the task moves', () => {
        const now = 10 * FOLLOWED_AWAKE_MS;
        expect(followKeepsAwake(undefined, now)).toBe(false);
        expect(followKeepsAwake({ startedAt: now - 1_000 }, now)).toBe(true);
        expect(followKeepsAwake({ startedAt: 0, activeAt: now - FOLLOWED_AWAKE_MS + 1_000 }, now)).toBe(true);
        // A follow never stopped, idle for hours, no longer holds the agent up.
        expect(followKeepsAwake({ startedAt: 0, activeAt: now - FOLLOWED_AWAKE_MS }, now)).toBe(false);
        expect(followKeepsAwake({ startedAt: now - 3 * FOLLOWED_AWAKE_MS }, now)).toBe(false);
    });
});

describe('wakeTarget', () => {
    it('names the pane a call types into', () => {
        expect(wakeTarget('agent.prompt', { target: 'p1', text: 'hi' })).toBe('p1');
        expect(wakeTarget('pane.send_text', { pane_id: 'p2', text: 'x' })).toBe('p2');
        expect(wakeTarget('pane.send_keys', { pane_id: 'p3', keys: ['enter'] })).toBe('p3');
        expect(wakeTarget('pane.get', { pane_id: 'p1' })).toBeNull();
        expect(wakeTarget('pane.read', { pane_id: 'p1' })).toBeNull();
    });
});

describe('background work keeps a chat awake', () => {
    // The agent (100) started 2 h ago with an MCP server and a language
    // server beside it; later it left a dev server and a subagent running.
    const ps = parsePs(
        [
            '  100     50    02:00:05 claude --resume abc',
            '  101    100    02:00:03 node /x/playwright-mcp/cli.js',
            '  102    101       10:00 chrome --headless',
            '  103    100    01:59:50 typescript-language-server --stdio',
            '  104    100    1-00:00:00 older than the agent (clock skew)',
            '  110    100       12:00 /bin/zsh -c pnpm dev',
            '  111    110       11:59 node vite',
            '  120    100       03:00 claude -p review the diff',
            '  200      1       01:00 unrelated',
        ].join('\n')
    );

    it('parses ps etime', () => {
        expect(ps.find(p => p.pid === 100)?.age).toBe(7_205);
        expect(ps.find(p => p.pid === 104)?.age).toBe(86_400);
    });

    it('counts what the agent started after its first half minute, not its helpers', () => {
        const left = backgroundWork(ps, [100]).map(p => p.pid);
        expect(left).toEqual([110, 111, 120]);
    });

    it('an idle agent with only its helpers has none', () => {
        expect(backgroundWork(ps.filter(p => p.pid < 110 || p.pid === 200), [100])).toEqual([]);
    });

    it('a second foreground process is work the agent runs now', () => {
        const fg = parsePs('  100  50  02:00:05 omp\n  130  100  00:05 bash -c make test');
        expect(backgroundWork(fg, [130, 100]).map(p => p.pid)).toEqual([130]);
    });

    it("omp's workers are not work, what runs under them and its subagents are", () => {
        const omp = parsePs(
            [
                '  100  50  02:00:00 bun /x/omp --resume s',
                '  101  100  01:00:00 bun /x/cli.js __omp_worker_js_eval_process',
                '  102  100  01:00:00 bun /x/cli.js __omp_worker_shell_process',
                '  103  102     05:00 python -m http.server',
                '  104  100     01:00 bun /x/cli.js __omp_worker_subagent',
                '  105  104     00:30 bash -c go test ./...',
            ].join('\n')
        );
        expect(backgroundWork(omp, [100]).map(p => p.pid)).toEqual([103, 104]);
        expect(backgroundWork(omp.filter(p => p.pid < 103), [100])).toEqual([]);
    });

    it('unknown pids know nothing', () => {
        expect(backgroundWork(ps, [999])).toEqual([]);
    });

    it("reads the newest write in the session's side folder", () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'herdr-side-'));
        const file = path.join(dir, 's1.jsonl');
        fs.writeFileSync(file, '');
        expect(sideFolderMtime(file)).toBe(0);
        fs.mkdirSync(path.join(dir, 's1', 'subagents'), { recursive: true });
        const sub = path.join(dir, 's1', 'subagents', 'agent-a.jsonl');
        fs.writeFileSync(sub, '{}');
        const t = new Date(Date.now() + 60_000);
        fs.utimesSync(sub, t, t);
        expect(Math.round(sideFolderMtime(file) / 1000)).toBe(Math.round(t.getTime() / 1000));
    });
});

describe('sleeping chats shared by every server on the herdr', () => {
    it("shows a chat another server put to sleep as asleep, and sees it wake", () => {
        const file = tmp();
        const sandbox = new HerdrSleep(file);
        const mine = new HerdrSleep(file);
        expect(mine.overlay('p1', { agent: null }).overlay).toBeNull();
        sandbox.add(entry());
        const real = Date.now;
        const t0 = real();
        try {
            // Past the once-a-second read throttle.
            Date.now = () => t0 + 2_000;
            expect(mine.overlay('p1', { agent: null }).overlay?.sleeping).toBe(true);
            mine.remove('p1');
            Date.now = () => t0 + 4_000;
            expect(sandbox.has('p1')).toBe(false);
        } finally {
            Date.now = real;
        }
    });

    it("never writes over another server's chats", () => {
        const file = tmp();
        const a = new HerdrSleep(file);
        const b = new HerdrSleep(file);
        a.add(entry({ pane_id: 'p1' }));
        b.add(entry({ pane_id: 'p2' }));
        expect(new HerdrSleep(file).list().map(p => p.pane_id).sort()).toEqual(['p1', 'p2']);
    });

    it('keeps a chat this server is still putting to sleep when another writes', () => {
        const file = tmp();
        const a = new HerdrSleep(file);
        const b = new HerdrSleep(file);
        a.add(entry({ pane_id: 'p1', asleep: false }));
        b.add(entry({ pane_id: 'p2' }));
        a.markAsleep('p1');
        expect(new HerdrSleep(file).list().map(p => p.pane_id).sort()).toEqual(['p1', 'p2']);
    });

    it("takes in the data folder's own file once", () => {
        const file = tmp();
        const old = tmp();
        new HerdrSleep(old).add(entry({ pane_id: 'old' }));
        const s = new HerdrSleep(file, [old]);
        expect(s.list().map(p => p.pane_id)).toEqual(['old']);
        expect(fs.existsSync(old)).toBe(false);
        expect(new HerdrSleep(file).list().map(p => p.pane_id)).toEqual(['old']);
    });

    it('lives outside any data folder', () => {
        expect(herdrSharedDir('/Users/me')).toBe('/Users/me/.local/state/astra-app/herdr');
    });
});

describe('claimSweep', () => {
    const file = () => path.join(fs.mkdtempSync(path.join(os.tmpdir(), 'herdr-sweep-')), 'sweep.json');
    const live = () => true;

    it('lets one server sweep: the first while it lives', () => {
        const f = file();
        expect(claimSweep(f, { pid: 10, primary: false }, 1_000, live)).toBe(true);
        expect(claimSweep(f, { pid: 11, primary: false }, 2_000, live)).toBe(false);
        expect(claimSweep(f, { pid: 10, primary: false }, 3_000, live)).toBe(true);
    });

    it("never lets a sandbox sweep while the person's own Alma runs, and the own Alma takes over from a sandbox", () => {
        const f = file();
        expect(claimSweep(f, { pid: 1, primary: true }, 1_000, live)).toBe(true);
        expect(claimSweep(f, { pid: 2, primary: false }, 2_000, live)).toBe(false);
        const g = file();
        expect(claimSweep(g, { pid: 2, primary: false }, 1_000, live)).toBe(true);
        expect(claimSweep(g, { pid: 1, primary: true }, 2_000, live)).toBe(true);
        expect(claimSweep(g, { pid: 2, primary: false }, 3_000, live)).toBe(false);
    });

    it('takes over from a server that is gone or stopped sweeping', () => {
        const f = file();
        expect(claimSweep(f, { pid: 1, primary: true }, 1_000, live)).toBe(true);
        expect(claimSweep(f, { pid: 2, primary: false }, 2_000, pid => pid !== 1)).toBe(true);
        expect(claimSweep(f, { pid: 3, primary: false }, 2_000 + SWEEP_HOLD_MS + 1, live)).toBe(true);
    });
});

describe('AgentExits', () => {
    const pane = (over: Record<string, unknown> = {}) => ({
        pane_id: 'p1',
        tab_id: 't1',
        workspace_id: 'w1',
        agent: 'claude' as string | null,
        agent_session: { agent: 'claude', kind: 'id', value: 's1' } as { agent?: string; kind?: string; value?: string } | null,
        foreground_cwd: '/proj',
        terminal_title_stripped: 'Fix the bug',
        ...over,
    });
    const shell = (over: Record<string, unknown> = {}) => pane({ agent: null, agent_session: null, terminal_title_stripped: 'yetone@hq: ~/proj', ...over });
    const no = () => false;

    it('puts a chat asleep once its agent stays gone past the grace, with what it ran', () => {
        const x = new AgentExits(null);
        expect(x.observe([pane()], 0, no)).toEqual({ exited: [], needLaunch: [{ pane_id: 'p1', session: 's1' }] });
        x.setLaunch('p1', 's1', { flags: ['--model', 'opus'], cwd: '/proj/sub' });
        expect(x.observe([pane()], 1_000, no).needLaunch).toEqual([]);
        expect(x.observe([shell()], 2_000, no).exited).toEqual([]);
        expect(x.observe([shell()], 2_000 + EXIT_GRACE_MS - 1, no).exited).toEqual([]);
        const { exited } = x.observe([shell()], 2_000 + EXIT_GRACE_MS, no);
        expect(exited).toEqual([
            {
                pane_id: 'p1',
                tab_id: 't1',
                workspace_id: 'w1',
                agent: 'claude',
                agent_session: { agent: 'claude', kind: 'id', value: 's1' },
                args: ['--model', 'opus'],
                cwd: '/proj/sub',
                terminal_title: 'Fix the bug',
                slept_at: 2_000 + EXIT_GRACE_MS,
                asleep: true,
            },
        ]);
        // Handed over once: the sleeping record carries it from here.
        expect(x.observe([shell()], 10 * EXIT_GRACE_MS, no).exited).toEqual([]);
    });

    it('leaves the shell to a person who quit the agent at its terminal (Discord: doubl4door)', () => {
        const x = new AgentExits(null);
        x.observe([pane()], 0, no);
        // Typed /quit a moment ago: the shell it leaves is theirs.
        expect(x.observe([shell()], 1_000, no, () => true).exited).toEqual([]);
        expect(x.get('p1')).toBeUndefined();
        expect(x.observe([shell()], 1_000 + 10 * EXIT_GRACE_MS, no).exited).toEqual([]);
        // A quit nobody was at the terminal for still shows the chat asleep.
        const y = new AgentExits(null);
        y.observe([pane()], 0, no);
        y.observe([shell()], 1_000, no, () => false);
        expect(y.observe([shell()], 1_000 + EXIT_GRACE_MS, no, () => false).exited).toHaveLength(1);
    });

    it('leaves an agent restarted within the grace alone', () => {
        const x = new AgentExits(null);
        x.observe([pane()], 0, no);
        x.observe([shell()], 1_000, no);
        x.observe([pane()], 2_000, no);
        expect(x.observe([shell()], 3_000, no).exited).toEqual([]);
        expect(x.observe([shell()], 3_000 + EXIT_GRACE_MS - 1, no).exited).toEqual([]);
    });

    it('never takes a pane another step quits on purpose, nor one already shown asleep', () => {
        const x = new AgentExits(null);
        x.observe([pane()], 0, no);
        x.observe([shell()], 1_000, () => true);
        expect(x.observe([shell()], 1_000 + 2 * EXIT_GRACE_MS, () => true).exited).toEqual([]);
        expect(x.observe([shell({ sleeping: true, agent: 'claude' })], 1_000 + 4 * EXIT_GRACE_MS, no).exited).toEqual([]);
    });

    it('ignores plain shells and agents with no session to open again', () => {
        const x = new AgentExits(null);
        x.observe([shell(), pane({ pane_id: 'p2', agent_session: null }), pane({ pane_id: 'p3', agent: 'gemini', agent_session: { value: 'g' } })], 0, no);
        const later = [shell(), shell({ pane_id: 'p2' }), shell({ pane_id: 'p3' })];
        x.observe(later, 1_000, no);
        expect(x.observe(later, 1_000 + EXIT_GRACE_MS, no).exited).toEqual([]);
    });

    it('remembers running agents across restarts, so one that quit while Alma was closed still sleeps', () => {
        const file = tmp().replace('sleeping.json', 'agents-seen.json');
        const x = new AgentExits(file);
        x.observe([pane()], 0, no);
        x.setLaunch('p1', 's1', { flags: [], cwd: '/proj' });
        const again = new AgentExits(file);
        expect(again.get('p1')?.agent_session.value).toBe('s1');
        again.observe([shell()], 5_000, no);
        expect(again.observe([shell()], 5_000 + EXIT_GRACE_MS, no).exited.map(e => [e.pane_id, e.agent_session.value, e.args])).toEqual([['p1', 's1', []]]);
    });

    it('forgets a pane whose tab closed, but not while herdr shows no panes at all', () => {
        const x = new AgentExits(null);
        x.observe([pane()], 0, no);
        x.observe([], 1_000, no);
        x.observe([], 10 * 60_000, no);
        expect(x.get('p1')).toBeDefined();
        x.observe([pane({ pane_id: 'p2' })], 10 * 60_000, no);
        x.observe([pane({ pane_id: 'p2' })], 16 * 60_000, no);
        expect(x.get('p1')).toBeUndefined();
    });

    it('reads a new session in the same pane as a new launch', () => {
        const x = new AgentExits(null);
        x.observe([pane()], 0, no);
        x.setLaunch('p1', 's1', { flags: ['--x'], cwd: '/a' });
        expect(x.observe([pane({ agent_session: { agent: 'claude', kind: 'id', value: 's2' } })], 1_000, no).needLaunch).toEqual([{ pane_id: 'p1', session: 's2' }]);
        x.setLaunch('p1', 's1', { flags: ['--stale'], cwd: null });
        expect(x.get('p1')?.args).toBeNull();
    });
});

describe('HerdrSleep.carry', () => {
    it('keeps a woken chat on its session and title until its agent reports them', () => {
        const s = new HerdrSleep(null);
        s.add(entry({ agent: 'pi', agent_session: { agent: 'pi', kind: 'path', value: '/s/pi-1.jsonl' }, terminal_title: '中国大陆的备案进度' }));
        s.wake('p1', 1_000);
        expect(s.has('p1')).toBe(false);
        // pi is up but has said nothing yet: the chat stays as it was.
        expect(s.carry('p1', { agent: 'pi', agent_session: null, terminal_title_stripped: 'π - airpods' }, false, 2_000)).toEqual({
            agent_session: { agent: 'pi', kind: 'path', value: '/s/pi-1.jsonl' },
            terminal_title_stripped: '中国大陆的备案进度',
        });
        // herdr's word for a pi isn't trusted until the file it holds is found.
        expect(s.carry('p1', { agent: 'pi', agent_session: { value: '/s/old.jsonl' } }, false, 3_000)?.agent_session?.value).toBe('/s/pi-1.jsonl');
        // Its own session and title, once there, win.
        expect(s.carry('p1', { agent: 'pi', agent_session: { value: '/s/pi-1.jsonl' }, terminal_title_stripped: 'A new topic' }, true, 4_000)).toBeNull();
        expect(s.carry('p1', { agent: 'pi', agent_session: { value: '/s/pi-2.jsonl' } }, true, 5_000)).toEqual({ terminal_title_stripped: '中国大陆的备案进度' });
        // Not for ever.
        expect(s.carry('p1', { agent: 'pi', agent_session: null }, false, 1_000 + WOKEN_CARRY_MS + 1)).toBeNull();
        expect(s.carry('p1', { agent: 'pi', agent_session: null }, false, 2_000)).toBeNull();
    });

    it('ends when the agent goes or another starts, and is nothing for a pane never asleep', () => {
        const s = new HerdrSleep(null);
        expect(s.carry('p1', { agent: 'claude' }, true)).toBeNull();
        s.add(entry());
        s.wake('p1', 0);
        expect(s.carry('p1', { agent: 'codex', agent_session: null }, true, 10)).toBeNull();
        expect(s.carry('p1', { agent: 'claude', agent_session: null }, true, 20)).toBeNull();
    });

    it('wakes from the snapshot too: the overlay says woke, and the chat is carried', () => {
        const s = new HerdrSleep(null);
        s.add(entry());
        const zz = s.overlay('p1', { agent: 'claude' });
        expect(zz).toEqual({ overlay: null, woke: true });
        s.wake('p1');
        expect(s.carry('p1', { agent: 'claude', agent_session: null, terminal_title_stripped: 'claude' }, true)).toEqual({
            agent_session: { agent: 'claude', kind: 'id', value: 's1' },
            terminal_title_stripped: 'Fix the bug',
        });
    });
});
