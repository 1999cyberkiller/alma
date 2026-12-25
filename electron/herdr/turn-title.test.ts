import fs from 'fs';
import os from 'os';
import path from 'path';
import { describe, expect, it, vi } from 'vitest';
import { HerdrTranscript, type HerdrChatItem } from './transcript';
import {
    askTitle,
    cleanTitle,
    grounded,
    isFollowUpAsk,
    isGenericTurnTitle,
    latestTurn,
    PaneTurnTitles,
    readLatestTurn,
    stripUploadPaths,
    TurnTitles,
} from './turn-title';

const user = (id: string, text: string): HerdrChatItem => ({ id, kind: 'user', text });
const said = (id: string, text: string): HerdrChatItem => ({ id, kind: 'assistant', text });
const tool = (id: string): HerdrChatItem => ({ id, kind: 'tool', tool: { id, name: 'Bash', done: true } });

describe('latestTurn', () => {
    it('takes the last ask and the last words after it, not the first turn', () => {
        const turn = latestTurn([
            user('u1', 'set up the repo'),
            said('a1', 'done'),
            user('u2', '修一下通知标题'),
            tool('t1'),
            said('a2', '看一下'),
            said('a3', '已修好'),
        ]);
        expect(turn).toEqual({ id: 'u2', text: 'User: 修一下通知标题\n\nAgent: 已修好', asked: '修一下通知标题' });
    });

    it('joins messages sent in a row and keys the turn by the first', () => {
        const turn = latestTurn([said('a0', 'hi'), user('u1', 'fix the build'), user('u2', 'and the tests')]);
        expect(turn).toEqual({ id: 'u1', text: 'User: fix the build\n\nand the tests', asked: 'fix the build\n\nand the tests' });
    });

    it("skips Alma's lead-mode notes and reports and the replies to them", () => {
        const turn = latestTurn([
            user('u1', '修一下通知标题'),
            said('a1', '已修好'),
            user('n1', 'Lead mode is on for this conversation. You lead: plan…'),
            said('a2', 'Ready to lead.'),
            user('n2', '<lead-report> A thread of yours stopped.\n</lead-report>'),
            said('a3', 'Thread #1 is done.'),
            user('n3', 'Lead mode is off for this conversation: you can do the work yourself again.'),
            said('a4', 'OK.'),
        ]);
        expect(turn).toEqual({ id: 'u1', text: 'User: 修一下通知标题\n\nAgent: 已修好', asked: '修一下通知标题' });
        expect(latestTurn([user('n1', 'Lead mode is off for this conversation: you can do the work yourself again.'), said('a1', 'OK.')])).toBeNull();
    });

    it('is null without a user message', () => {
        expect(latestTurn([said('a1', 'hello')])).toBeNull();
    });

    it('walks back past short follow-up nudges like 请继续 to the previous real ask', () => {
        const turn = latestTurn([
            user(
                'u1',
                '"/Users/me/Library/Application Support/astra-app/herdr/uploads/20261214-125612-e9b76d3a.png" 这个自动命名规则特别垃圾，我说了句请继续它就命名成请继续'
            ),
            said('a1', '我先查一下 turn-title.ts'),
            user('u2', '请继续'),
            user('u3', '继续'),
            user('u4', '继续啊继续'),
            said('a2', '已修复并补充测试'),
        ]);
        expect(turn).toEqual({
            id: 'u1',
            asked: '这个自动命名规则特别垃圾，我说了句请继续它就命名成请继续',
            text: 'User: 这个自动命名规则特别垃圾，我说了句请继续它就命名成请继续\n\nAgent: 已修复并补充测试',
        });
    });

    it('keeps a substantive ask that starts with 继续', () => {
        const turn = latestTurn([user('u1', '修一下登录页'), said('a1', '修好了'), user('u2', '继续修复 ACP 思考强度选择器'), said('a2', '正在排查')]);
        expect(turn).toEqual({
            id: 'u2',
            asked: '继续修复 ACP 思考强度选择器',
            text: 'User: 继续修复 ACP 思考强度选择器\n\nAgent: 正在排查',
        });
    });

    it('falls back to the agent reply when every user message is a media upload or follow-up', () => {
        const uploadOnly = '"/Users/me/Library/Application Support/astra-app/herdr/uploads/20261214-130947-66ff6ad0.png"';
        expect(latestTurn([user('u1', uploadOnly), user('u2', '继续')])).toBeNull();
        expect(latestTurn([user('u1', uploadOnly), user('u2', '继续'), said('a1', '已修复 macOS .app bundle 预览问题')])).toEqual({
            id: 'u1',
            asked: '',
            text: 'Agent: 已修复 macOS .app bundle 预览问题',
        });
    });

    it('handles Alma lead-mode notes mixed with follow-ups identically to readLatestTurn', () => {
        const itemsNoReply: HerdrChatItem[] = [
            user('u1', '修一下通知标题'),
            said('a1', '已修好'),
            user('n1', 'Lead mode is off for this conversation: you can do the work yourself again.'),
            said('a2', 'OK, lead mode is off.'),
            user('u2', '继续'),
        ];
        const itemsWithReply: HerdrChatItem[] = [...itemsNoReply, said('a3', '继续验证通知标题')];
        expect(latestTurn(itemsNoReply)).toEqual({
            id: 'u1',
            asked: '修一下通知标题',
            text: 'User: 修一下通知标题\n\nAgent: 已修好',
        });
        expect(latestTurn(itemsWithReply)).toEqual({
            id: 'u1',
            asked: '修一下通知标题',
            text: 'User: 修一下通知标题\n\nAgent: 继续验证通知标题',
        });
    });
});

describe('readLatestTurn', () => {
    it('steps backwards across pages when a long turn has no user message in the tail', () => {
        const calls: [number, number][] = [];
        const reader = {
            readBefore(end: number, want: number) {
                calls.push([end, want]);
                if (end === -1) return { items: [tool('t1'), tool('t2'), said('a2', '已修好')], start: 500, end: 1000 };
                return { items: [user('u1', '恢复重命名名称建议'), said('a1', '我先排查'), tool('t0')], start: 0, end: 500 };
            },
        };
        expect(readLatestTurn(reader)).toEqual({
            id: 'u1',
            asked: '恢复重命名名称建议',
            text: 'User: 恢复重命名名称建议\n\nAgent: 已修好',
        });
        expect(calls).toEqual([
            [-1, 60],
            [500, 256],
        ]);
    });

    it('drops a newer page reply when separated by an Alma lead-mode note', () => {
        const reader = {
            readBefore(end: number) {
                if (end === -1) return { items: [tool('t2'), said('a_note', 'OK, lead mode off.')], start: 500, end: 1000 };
                return {
                    items: [
                        user('u1', '修一下通知标题'),
                        said('a1', '真实回复'),
                        user('n1', 'Lead mode is off for this conversation: you can do the work yourself again.'),
                        tool('t1'),
                    ],
                    start: 0,
                    end: 500,
                };
            },
        };
        expect(readLatestTurn(reader)).toEqual({
            id: 'u1',
            asked: '修一下通知标题',
            text: 'User: 修一下通知标题\n\nAgent: 真实回复',
        });
    });

    it('joins consecutive user messages split across a page boundary', () => {
        const reader = {
            readBefore(end: number) {
                if (end === -1) return { items: [user('u2', 'and the tests'), said('a1', 'done')], start: 500, end: 1000 };
                return { items: [said('a0', 'hi'), user('u1', 'fix the build')], start: 0, end: 500 };
            },
        };
        expect(readLatestTurn(reader)).toEqual({
            id: 'u1',
            asked: 'fix the build\n\nand the tests',
            text: 'User: fix the build\n\nand the tests\n\nAgent: done',
        });
    });

    it('finds the user ask in a pi transcript with more than 480 KB of tool calls after it', () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-turn-title-'));
        try {
            const file = path.join(dir, 'session.jsonl');
            const pad = 'x'.repeat(6 * 1024);
            const lines = [
                JSON.stringify({ type: 'session', version: 3, id: 's1' }),
                JSON.stringify({ type: 'message', id: 'u1', message: { role: 'user', content: [{ type: 'text', text: '恢复重命名名称建议' }] } }),
            ];
            for (let i = 0; i < 120; i++) {
                lines.push(
                    JSON.stringify({
                        type: 'message',
                        id: `a${i}`,
                        message: { role: 'assistant', content: [{ type: 'toolCall', id: `c${i}`, name: 'bash', arguments: { command: 'echo hi' } }] },
                    }),
                    JSON.stringify({
                        type: 'message',
                        id: `r${i}`,
                        message: { role: 'toolResult', toolCallId: `c${i}`, toolName: 'bash', content: [{ type: 'text', text: pad }] },
                    })
                );
            }
            lines.push(JSON.stringify({ type: 'message', id: 'af', message: { role: 'assistant', content: [{ type: 'text', text: '已恢复' }] } }));
            fs.writeFileSync(file, `${lines.join('\n')}\n`);
            const transcript = new HerdrTranscript(file, null, false, 'pi');
            expect(latestTurn(transcript.readBefore(-1, 60).items)).toBeNull();
            expect(readLatestTurn(transcript)).toEqual({
                id: 'u1',
                asked: '恢复重命名名称建议',
                text: 'User: 恢复重命名名称建议\n\nAgent: 已恢复',
            });
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    it('falls back to readHead when tail pages hold only tool calls and 请继续 nudges', () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-turn-title-head-'));
        try {
            const file = path.join(dir, 'session.jsonl');
            const pad = 'x'.repeat(12 * 1024);
            const lines = [
                JSON.stringify({ type: 'session', version: 3, id: 's1' }),
                JSON.stringify({
                    type: 'message',
                    id: 'u1',
                    message: { role: 'user', content: [{ type: 'text', text: '/loop 盯一下推特上关于 alma 的反馈并修复上线' }] },
                }),
            ];
            for (let i = 0; i < 40; i++) {
                lines.push(
                    JSON.stringify({
                        type: 'message',
                        id: `a${i}`,
                        message: { role: 'assistant', content: [{ type: 'toolCall', id: `c${i}`, name: 'bash', arguments: { command: 'echo poll' } }] },
                    }),
                    JSON.stringify({
                        type: 'message',
                        id: `r${i}`,
                        message: { role: 'toolResult', toolCallId: `c${i}`, toolName: 'bash', content: [{ type: 'text', text: pad }] },
                    })
                );
            }
            lines.push(
                JSON.stringify({ type: 'message', id: 'u2', message: { role: 'user', content: [{ type: 'text', text: '请继续' }] } }),
                JSON.stringify({ type: 'message', id: 'af', message: { role: 'assistant', content: [{ type: 'text', text: '本轮推特反馈已核查完毕' }] } })
            );
            fs.writeFileSync(file, `${lines.join('\n')}\n`);
            const transcript = new HerdrTranscript(file, null, false, 'pi');
            // Tight page budget forces readHead fallback to the original user request.
            expect(readLatestTurn(transcript, 10, 10, 1)).toEqual({
                id: 'u1',
                asked: '/loop 盯一下推特上关于 alma 的反馈并修复上线',
                text: 'User: /loop 盯一下推特上关于 alma 的反馈并修复上线\n\nAgent: 本轮推特反馈已核查完毕',
            });
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });
});

describe('follow-up & upload helpers', () => {
    it('strips uploaded media paths while leaving non-upload text intact', () => {
        expect(stripUploadPaths('"/Users/me/Library/Application Support/astra-app/herdr/uploads/20261214-125612-e9b76d3a.png" 修复自动命名')).toBe(
            '修复自动命名'
        );
        expect(stripUploadPaths('"/Users/me/Library/Application Support/astra-app/herdr/uploads/20261214-125612-e9b76d3a.png"')).toBe('');
        expect(stripUploadPaths('"/Users/me/Library/Application Support/astra-app/herdr/uploads/20261214/report.md" 看一下')).toBe(
            '"/Users/me/Library/Application Support/astra-app/herdr/uploads/20261214/report.md" 看一下'
        );
        expect(
            stripUploadPaths(
                '/var/folders/xz/6c5sgg_n3sgdlpc209dpp2n80000gn/T/pi-clipboard-8b62607a-6188-42fe-ad32-e52c0e62fb13.png这两个可以删掉，感觉有点烦。'
            )
        ).toBe('这两个可以删掉，感觉有点烦。');
    });

    it('classifies short follow-ups vs real asks accurately', () => {
        for (const s of ['请继续', '继续', '继续啊继续', '好的', 'ok', 'Continue where you left off', '还是不行', '怎么停了', '发版了吗？', '/compact']) {
            expect(isFollowUpAsk(s), s).toBe(true);
        }
        for (const s of [
            '修复自动命名规则',
            '继续修复 ACP 思考强度选择器',
            'Fix login redirect',
            '两个路线可以一起做吗？',
            '/var/folders/xz/6c5sgg_n3sgdlpc209dpp2n80000gn/T/pi-clipboard-8b62607a-6188-42fe-ad32-e52c0e62fb13.png这两个可以删掉，感觉有点烦。',
            '/etc/hosts配置错了',
        ]) {
            expect(isFollowUpAsk(s), s).toBe(false);
        }
    });

    it('flags generic meta titles and preserves concrete titles', () => {
        for (const t of [
            '请继续',
            '用户要求继续',
            '继续当前任务',
            'Continue where you left off',
            'PNG upload path',
            'Uploaded image file path',
            '进度卡住与是否完成',
            '询问是否已发版',
        ]) {
            expect(isGenericTurnTitle(t), t).toBe(true);
        }
        for (const t of ['修复 Chat 自动命名', '继续修复 Chat 自动命名', 'Fix login redirect', 'macOS 隐私屏合入并发版']) {
            expect(isGenericTurnTitle(t), t).toBe(false);
        }
    });
});

describe('askTitle', () => {
    it("names a turn after the user's ask when no model does", () => {
        expect(askTitle('修一下 **通知** 标题\n细节如下')).toBe('修一下 通知 标题');
        expect(askTitle('/compact\nthen fix the login bug')).toBe('then fix the login bug');
        expect(askTitle('/compact')).toBeNull();
        expect(askTitle('请继续')).toBeNull();
        expect(askTitle('"/Users/me/Library/Application Support/astra-app/herdr/uploads/a.png"')).toBeNull();
        expect(askTitle('"/Users/me/Library/Application Support/astra-app/herdr/uploads/a.png" 自动命名规则太垃圾')).toBe('自动命名规则太垃圾');
        expect(askTitle('/var/folders/xz/T/pi-clipboard-abc.png这两个可以删掉')).toBe('这两个可以删掉');
        expect(askTitle('/etc/hosts配置错了')).toBe('/etc/hosts配置错了');
        expect(askTitle('a'.repeat(50))).toBe(`${'a'.repeat(40)}…`);
    });
});

describe('cleanTitle', () => {
    it('strips quotes, labels and trailing punctuation', () => {
        expect(cleanTitle('"Fix notification titles."')).toBe('Fix notification titles');
        expect(cleanTitle('标题：修复通知标题。\nextra')).toBe('修复通知标题');
        expect(cleanTitle('  ')).toBeNull();
        expect(cleanTitle('x'.repeat(200))).toBeNull();
        expect(cleanTitle('行乐<br>')).toBe('行乐');
        expect(cleanTitle('<br>')).toBeNull();
        expect(cleanTitle('用户要求继续')).toBeNull();
        expect(cleanTitle('请继续')).toBeNull();
        expect(cleanTitle('Continue where you left off')).toBeNull();
        expect(cleanTitle('PNG upload path')).toBeNull();
    });
    it('unwraps only a quote pair around the whole title', () => {
        expect(cleanTitle('“修复通知标题”')).toBe('修复通知标题');
        expect(cleanTitle('"Open in" menu ignores Finder')).toBe('"Open in" menu ignores Finder');
        expect(cleanTitle('Rename "foo" to "bar"')).toBe('Rename "foo" to "bar"');
        expect(cleanTitle('Explain `vp check`')).toBe('Explain `vp check`');
    });
});

describe('grounded', () => {
    const turn = 'User: 继续帮我看看后方工作流程优化的进度\n\nAgent: 开好了，One School 那边单独开了个会话';
    it('keeps a title that shares words with the turn', () => {
        expect(grounded('后方工作流程进度', turn)).toBe('后方工作流程进度');
        expect(grounded('One School workflow', turn)).toBe('One School workflow');
        expect(grounded('Fix notifications', 'User: the notification names are wrong')).toBe('Fix notifications');
    });
    it('drops a title made of words the turn never used', () => {
        expect(grounded('行乐', turn)).toBeNull();
        expect(grounded('Holiday plans', turn)).toBeNull();
    });
    it('keeps what it cannot check', () => {
        expect(grounded('UI', turn)).toBe('UI');
        expect(grounded(null, turn)).toBeNull();
    });
});

describe('TurnTitles', () => {
    it('summarizes a turn once', async () => {
        const summarize = vi.fn(async () => 'Notification titles');
        const titles = new TurnTitles(summarize);
        const turn = { id: 'u2', text: 'User: notification titles' };
        expect(await titles.titleOf('s', turn)).toBe('Notification titles');
        expect(await titles.titleOf('s', turn)).toBe('Notification titles');
        expect(summarize).toHaveBeenCalledTimes(1);
        await titles.titleOf('s', { id: 'u3', text: 'User: notification y' });
        expect(summarize).toHaveBeenCalledTimes(2);
    });

    it('gives up on a slow model without failing, and keeps its late answer', async () => {
        let resolve!: (t: string) => void;
        const titles = new TurnTitles(() => new Promise(r => (resolve = r)), 10);
        const turn = { id: 'u1', text: 'User: the late title' };
        expect(await titles.titleOf('s', turn)).toBeNull();
        resolve('Late title');
        await new Promise(r => setTimeout(r, 0));
        expect(await titles.titleOf('s', turn)).toBe('Late title');
    });

    it('is null when the model fails', async () => {
        const titles = new TurnTitles(async () => {
            throw new Error('no model');
        });
        expect(await titles.titleOf('s', { id: 'u1', text: 'User: x' })).toBeNull();
    });

    it('drops a title the turn does not support', async () => {
        const titles = new TurnTitles(async () => '行乐<br>');
        expect(await titles.titleOf('s', { id: 'u1', text: 'User: 继续看看后方工作流程' })).toBeNull();
    });
});

describe('TurnTitles queue and file', () => {
    const tick = () => new Promise(r => setTimeout(r, 0));

    it('summarizes only a few turns at once, however many panes ask', async () => {
        const waiting: ((t: string) => void)[] = [];
        let busy = 0;
        let most = 0;
        const titles = new TurnTitles(
            () =>
                new Promise(r => {
                    most = Math.max(most, ++busy);
                    waiting.push(t => {
                        busy--;
                        r(t);
                    });
                }),
            10,
            null,
            2
        );
        const all = Array.from({ length: 6 }, (_, i) => titles.titleOf('s', { id: `u${i}`, text: `User: pane ${i}` }, Infinity));
        await tick();
        expect(waiting).toHaveLength(2);
        while (waiting.length) {
            waiting.shift()!('Pane');
            await tick();
        }
        expect(await Promise.all(all)).toEqual(Array(6).fill('Pane'));
        expect(most).toBe(2);
    });

    it('puts a notification ahead of the background naming', async () => {
        const order: string[] = [];
        const waiting: (() => void)[] = [];
        const titles = new TurnTitles(
            text =>
                new Promise(r => {
                    order.push(text);
                    waiting.push(() => r(text.replace('User: ', '')));
                }),
            1_000,
            null,
            1
        );
        void titles.titleOf('s', { id: 'a', text: 'User: alpha' }, Infinity);
        void titles.titleOf('s', { id: 'b', text: 'User: bravo' }, Infinity);
        void titles.titleOf('s', { id: 'c', text: 'User: charlie' }, Infinity);
        // A notification for a turn already queued in the background moves it up.
        const alert = titles.titleOf('s', { id: 'c', text: 'User: charlie' });
        await tick();
        while (waiting.length) {
            waiting.shift()!();
            await tick();
        }
        expect(order).toEqual(['User: alpha', 'User: charlie', 'User: bravo']);
        expect(await alert).toBe('charlie');
    });

    it('keeps its titles across a restart', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'turn-titles-'));
        const file = path.join(dir, 'turn-titles.json');
        const first = new TurnTitles(async () => 'Notification titles', 1_000, file);
        expect(await first.titleOf('s', { id: 'u1', text: 'User: notification titles' })).toBe('Notification titles');
        first.save();
        const summarize = vi.fn(async () => 'Other');
        const second = new TurnTitles(summarize, 1_000, file);
        expect(await second.titleOf('s', { id: 'u1', text: 'User: notification titles' })).toBe('Notification titles');
        expect(summarize).not.toHaveBeenCalled();
        fs.rmSync(dir, { recursive: true, force: true });
    });

    it('drops stale generic continuation titles when loading from disk', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'turn-titles-'));
        const file = path.join(dir, 'turn-titles.json');
        fs.writeFileSync(
            file,
            JSON.stringify([
                ['s\u0000u1', '用户要求继续'],
                ['s\u0000u2', '请继续'],
                ['s\u0000u3', 'PNG upload path'],
                ['s\u0000u4', '修复 Chat 自动命名'],
            ])
        );
        const summarize = vi.fn(async () => '修复登录页光标');
        const titles = new TurnTitles(summarize, 1_000, file);
        // Real title stays cached.
        expect(await titles.titleOf('s', { id: 'u4', text: 'User: 自动命名' })).toBe('修复 Chat 自动命名');
        expect(summarize).not.toHaveBeenCalled();
        // Generic cached titles are evicted and regenerated.
        expect(await titles.titleOf('s', { id: 'u1', text: 'User: 修复登录页光标' })).toBe('修复登录页光标');
        expect(summarize).toHaveBeenCalledTimes(1);
        fs.rmSync(dir, { recursive: true, force: true });
    });

    it('starts empty from a missing or broken file', async () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'turn-titles-'));
        const file = path.join(dir, 'turn-titles.json');
        fs.writeFileSync(file, '{not json');
        const titles = new TurnTitles(async () => 'Notification titles', 1_000, file);
        expect(await titles.titleOf('s', { id: 'u1', text: 'User: notification titles' })).toBe('Notification titles');
        fs.rmSync(dir, { recursive: true, force: true });
    });
});

describe('PaneTurnTitles', () => {
    const pi = (session: string | null) => ({ pane_id: 'p1', agent: 'pi', agent_session: session ? { agent: 'pi', kind: 'id', value: session } : null });

    it("drops a pi's title when its pane moves to another session, and names the pane again (X: funnymudpee_1)", () => {
        const t = new PaneTurnTitles();
        expect(t.seen([pi('s1'), { pane_id: 'shell', agent: null, agent_session: null }])).toEqual(['p1']);
        expect(t.set('p1', 's1', 'Fix the login page')).toBe(true);
        expect(t.get('p1', 's1')).toBe('Fix the login page');
        // The same session: nothing to name again.
        expect(t.seen([pi('s1')])).toEqual([]);

        // `/new`: the label goes while pi has written nothing; the old title
        // is not the new session's, and nothing replaces it until it has a turn.
        expect(t.seen([pi(null)])).toEqual(['p1']);
        expect(t.get('p1', undefined)).toBeUndefined();

        // `/resume` of another session (or Alma's guess corrected).
        expect(t.seen([pi('s2')])).toEqual(['p1']);
        expect(t.get('p1', 's2')).toBeUndefined();

        // A naming of s1 still running when the pane moved lands late: s2 doesn't show it.
        t.set('p1', 's1', 'Fix the login page');
        expect(t.get('p1', 's2')).toBeUndefined();
        expect(t.set('p1', 's2', 'Add dark mode')).toBe(true);
        expect(t.get('p1', 's2')).toBe('Add dark mode');
    });

    it('forgets closed panes and keeps no title for a pane it has not seen', () => {
        const t = new PaneTurnTitles();
        expect(t.set('p1', 's1', 'x')).toBe(false);
        t.seen([pi('s1')]);
        t.set('p1', 's1', 'x');
        t.seen([]);
        expect(t.has('p1')).toBe(false);
        expect(t.get('p1', 's1')).toBeUndefined();
        expect(t.seen([pi('s1')])).toEqual(['p1']);
    });
});
