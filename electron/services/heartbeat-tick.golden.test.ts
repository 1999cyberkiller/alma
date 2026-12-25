/**
 * go-bridge(heartbeat) G36: what HeartbeatService.tick() sends, for Go's copy
 * (server-go/internal/heartbeat/g36_tick.go): the message (HEARTBEAT.md, the
 * group patrol, the emotion, diary, travel and task hints), the model, and
 * the state the tick leaves (patrolled groups, cleared chats, the emotion
 * refresh, the reflection hints sent). Recorded in
 * server-go/internal/heartbeat/testdata/g36_tick.json, which the Go test
 * replays; `G36_GOLDEN_UPDATE=1` rewrites it, otherwise Node's live answers
 * must equal it byte for byte.
 */
import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, describe, expect, it, vi } from 'vitest';

type Case = {
    name: string;
    now: string;
    config: Record<string, unknown>;
    files: Record<string, string>;
    links?: Record<string, string>;
    groups: unknown[];
    tasks: unknown[];
    state: { patrol: Array<[number | string, number]>; emotion: number; hints: Array<[string, number[]]> };
    defaultModel: string | null;
    threadModel: string | null;
    toolModel: string | null;
};

const current: { case: Case | null } = { case: null };

vi.mock('../database-sqlite', () => ({
    databaseService: {
        getSettings: () => ({ settingsData: JSON.stringify({ chat: { defaultModel: current.case?.defaultModel ?? undefined } }) }),
        getThreadById: (id: string) => ({ id, model: current.case?.threadModel ?? null }),
    },
}));
vi.mock('../tool-model', () => ({ getEffectiveToolModel: async () => ({ model: current.case?.toolModel ?? null, isAutoDetected: false }) }));
vi.mock('../tools/taskManager', () => ({ listTasks: () => current.case?.tasks ?? [] }));

const { HeartbeatService } = await import('./heartbeatService');

const GOLDEN = path.join(__dirname, '..', '..', 'server-go', 'internal', 'heartbeat', 'testdata', 'g36_tick.json');

const MIN = 60_000;
const at = (iso: string) => Date.parse(iso);

const msgs = (n: number, t0: number) =>
    Array.from({ length: n }, (_, i) => ({
        from: i % 4 === 3 ? 'Alma' : `user${i}`,
        text: i === 2 ? '长消息🔍'.repeat(70) + ' end' : `message ${i} "q"\n\tline`,
        isBot: i % 4 === 3,
        timestamp: t0 + i * MIN,
    }));

const NOW_A = '2026-12-06T14:20:00.000Z';
const CASES: Case[] = [
    {
        name: 'afternoon: patrol, tasks, travel, catch-up',
        now: NOW_A,
        config: { groupPatrol: { maxGroupsPerTick: 2 } },
        files: {
            'HEARTBEAT.md': '# Heartbeat Checklist\n\n- Check the 部署 queue\n<!-- note -->\n',
            '.reflection-dates': '2026-12-04\n',
            'travels/status.json': JSON.stringify({ traveling: true, destination: '京都 Kyoto', day: 3, budget: 812.5, mood: 'curious' }),
        },
        groups: [
            {
                chatId: 'g1',
                platform: 'discord',
                skippedCount: 2,
                recentMessages: msgs(17, at(NOW_A) - 30 * MIN),
                lastBotReply: null,
                minutesSinceLastBotReply: null,
                minutesSinceLastMessage: 3,
            },
            { chatId: 'g2', platform: 'feishu', skippedCount: 0, recentMessages: msgs(2, 0), lastBotReply: 1, minutesSinceLastBotReply: 40, minutesSinceLastMessage: 9 },
            { chatId: 'g3', platform: 'lark', skippedCount: 1, recentMessages: [], lastBotReply: 1, minutesSinceLastBotReply: 5, minutesSinceLastMessage: 50 },
            { chatId: 12345, skippedCount: 1, recentMessages: [{ text: 'no sender', isBot: false, timestamp: 1 }], lastBotReply: 1, minutesSinceLastBotReply: 61.5, minutesSinceLastMessage: null },
            { chatId: 'g5', platform: 'discord', skippedCount: 3, recentMessages: [], lastBotReply: null, minutesSinceLastBotReply: null, minutesSinceLastMessage: 20 },
        ],
        tasks: [
            {
                id: 't1',
                description: 'Index the "docs"',
                subagentType: 'Explore',
                status: 'completed',
                createdAt: '2026-12-06T13:00:00.000Z',
                updatedAt: '2026-12-06T14:10:00.000Z',
                result: { success: true, result: '结果'.repeat(130), completedAt: '2026-12-06T14:10:00.000Z' },
            },
            {
                id: 't2',
                description: 'Build',
                subagentType: 'coder',
                status: 'failed',
                createdAt: '2026-12-06T13:00:00.000Z',
                updatedAt: '2026-12-06T14:00:00.000Z',
                result: { success: false, result: '', error: 'exit 1', completedAt: '2026-12-06T14:00:00.000Z' },
            },
            {
                id: 't3',
                description: 'Old',
                subagentType: 'Plan',
                status: 'completed',
                createdAt: '2026-12-06T10:00:00.000Z',
                updatedAt: '2026-12-06T11:00:00.000Z',
                result: { success: true, result: 'done', completedAt: '2026-12-06T11:00:00.000Z' },
            },
            { id: 't4', description: 'Long run', subagentType: 'general-purpose', status: 'running', createdAt: '2026-12-06T14:07:30.000Z', updatedAt: '2026-12-06T14:07:30.000Z' },
            { id: 't5', description: 'Queued', subagentType: 'Plan', status: 'created', createdAt: '2026-12-06T14:00:00.000Z', updatedAt: '2026-12-06T14:00:00.000Z' },
        ],
        state: { patrol: [['g3', at(NOW_A) - 10 * MIN]], emotion: 0, hints: [] },
        defaultModel: 'def:m',
        threadModel: 'thread:m',
        toolModel: 'tool:m',
    },
    {
        name: 'noon: custom prompt, no HEARTBEAT.md, never traveled',
        now: '2026-12-06T12:00:00.000Z',
        config: { prompt: 'Custom 提示 "check"', model: 'cfg:m', baseEmotionRefreshHours: 0.5 },
        files: { '.reflection-dates': '2026-12-05\n2026-12-04 2026-12-03\n' },
        groups: [],
        tasks: [],
        state: { patrol: [], emotion: at('2026-12-06T11:00:00.000Z'), hints: [] },
        defaultModel: 'def:m',
        threadModel: null,
        toolModel: 'tool:m',
    },
    {
        name: 'morning: comments-only HEARTBEAT.md skips',
        now: '2026-12-06T09:00:00.000Z',
        config: {},
        files: {
            'HEARTBEAT.md': '# Heartbeat\n\n<!-- Alma will update\nthis file -->\n   \n',
            'travels/status.json': '{"traveling":false}',
            'travels/history.json': JSON.stringify({ trips: [{ returnedAt: '2026-12-03T08:00:00.000Z' }] }),
        },
        groups: [],
        tasks: [],
        state: { patrol: [], emotion: at('2026-12-06T08:00:00.000Z'), hints: [] },
        defaultModel: 'def:m',
        threadModel: null,
        toolModel: 'tool:m',
    },
    {
        name: '23:xx: diary, catch-up spent, travel suggestion',
        now: '2026-12-06T23:30:00.000Z',
        config: {},
        files: {
            'HEARTBEAT.md': '- ping\n',
            'travels/status.json': '{"traveling":true}',
            'travels/history.json': JSON.stringify({ trips: [{ returnedAt: '2026-11-01' }, { returnedAt: '2026-11-16T11:00:00.000Z' }] }),
        },
        groups: [{ chatId: 'g1', platform: 'discord', skippedCount: 4, recentMessages: [], lastBotReply: null, minutesSinceLastBotReply: null, minutesSinceLastMessage: 1 }],
        tasks: [],
        state: {
            patrol: [],
            emotion: at('2026-12-06T22:00:00.000Z'),
            hints: [
                ['daily:2026-12-06', [at('2026-12-06T23:00:00.000Z')]],
                ['catchup:2026-12-06', [at('2026-12-06T10:00:00.000Z'), at('2026-12-06T10:30:00.000Z')]],
                ['daily:2026-12-05', [at('2026-12-05T23:00:00.000Z')]],
            ],
        },
        defaultModel: 'def:m',
        threadModel: null,
        toolModel: 'tool:m',
    },
    {
        name: 'midnight in a timezone',
        now: '2026-12-06T16:05:00.000Z',
        config: { timezone: 'Asia/Shanghai' },
        files: { 'HEARTBEAT.md': '- ping\n', '.last-reflection-date': '2026-12-06\n', 'diary/2026-12-05.md': 'x' },
        groups: [{ chatId: 'g1', platform: 'discord', skippedCount: 4, recentMessages: [], lastBotReply: null, minutesSinceLastBotReply: null, minutesSinceLastMessage: 30 }],
        tasks: [],
        state: { patrol: [], emotion: at('2026-12-06T15:00:00.000Z'), hints: [] },
        defaultModel: null,
        threadModel: null,
        toolModel: 'tool:m',
    },
    {
        name: 'no model',
        now: '2026-12-06T09:00:00.000Z',
        config: {},
        files: { 'HEARTBEAT.md': '- ping\n', 'travels/status.json': 'null' },
        groups: [{ chatId: 'g1', platform: 'discord', skippedCount: 1, recentMessages: [], lastBotReply: null, minutesSinceLastBotReply: null, minutesSinceLastMessage: 30 }],
        tasks: [],
        state: { patrol: [], emotion: 0, hints: [] },
        defaultModel: null,
        threadModel: null,
        toolModel: null,
    },
];

type Svc = {
    config: Record<string, unknown>;
    ws: { readyState: number; send(text: string): void } | null;
    getOrCreateHeartbeatThread(): string;
    tick(): Promise<void>;
    lastPatrolReply: Map<number | string, number>;
    lastBaseEmotionRefresh: number;
    reflectionHintsSent: Map<string, number[]>;
    setGetGroupStatus(fn: () => unknown[]): void;
    setClearGroupSkipped(fn: (chatId: number | string) => void): void;
};

async function run(c: Case) {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'hb-g36-'));
    try {
        vi.spyOn(os, 'homedir').mockReturnValue(home);
        const dir = path.join(home, '.config', 'astra-app');
        for (const [rel, body] of Object.entries(c.files)) {
            fs.mkdirSync(path.dirname(path.join(dir, rel)), { recursive: true });
            fs.writeFileSync(path.join(dir, rel), body);
        }
        vi.setSystemTime(at(c.now));
        current.case = c;
        const svc = new HeartbeatService(0) as unknown as Svc;
        svc.config = { ...svc.config, ...c.config };
        svc.getOrCreateHeartbeatThread = () => 'hb';
        const sent: string[] = [];
        svc.ws = { readyState: 1, send: text => sent.push(text) };
        svc.setGetGroupStatus(() => structuredClone(c.groups));
        const cleared: Array<number | string> = [];
        svc.setClearGroupSkipped(id => cleared.push(id));
        svc.lastPatrolReply = new Map(c.state.patrol);
        svc.lastBaseEmotionRefresh = c.state.emotion;
        svc.reflectionHintsSent = new Map(c.state.hints.map(([k, v]) => [k, [...v]]));
        await svc.tick();
        return {
            frame: sent.length ? sent[0] : null,
            sends: sent.length,
            cleared,
            patrol: [...svc.lastPatrolReply.entries()],
            emotion: svc.lastBaseEmotionRefresh,
            hints: [...svc.reflectionHintsSent.entries()],
        };
    } finally {
        vi.restoreAllMocks();
        fs.rmSync(home, { recursive: true, force: true });
    }
}

describe('G36 heartbeat tick golden', () => {
    afterEach(() => {
        vi.useRealTimers();
        current.case = null;
    });

    it('records what each tick sends and leaves', async () => {
        const prevTZ = process.env.TZ;
        process.env.TZ = 'UTC';
        vi.useFakeTimers({ toFake: ['Date'] });
        try {
            const out = [];
            for (const c of CASES) out.push({ ...c, want: await run(c) });
            const text = JSON.stringify({ cases: out }, null, 1) + '\n';
            if (process.env.G36_GOLDEN_UPDATE === '1') {
                fs.mkdirSync(path.dirname(GOLDEN), { recursive: true });
                fs.writeFileSync(GOLDEN, text);
            } else {
                expect(text).toBe(fs.readFileSync(GOLDEN, 'utf-8'));
            }
            // The cases reach what they are for.
            const [a, b, c, d, e, f] = out.map(o => o.want);
            expect(a.frame).toContain('GROUP CHAT PATROL');
            expect(a.frame).toContain('TASK REVIEW');
            expect(a.cleared).toEqual(['g1', 12345]);
            expect(b.frame).not.toContain('HEARTBEAT.md content');
            expect(c.frame).toBeNull();
            expect(d.frame).toContain('DAILY DIARY TIME');
            expect(d.frame).not.toContain('MISSED DIARY');
            expect(e.frame).toBeTruthy();
            expect(f.frame).toBeNull();
            expect(f.cleared).toEqual(['g1']);
        } finally {
            if (prevTZ === undefined) delete process.env.TZ;
            else process.env.TZ = prevTZ;
        }
    });
});

describe('heartbeat reply tracking', () => {
    type WsSvc = {
        activeHeartbeatThreadId: string | null;
        usedToolModel: boolean;
        lastHeartbeatMessage: string;
        ws: { readyState: number; send(text: string): void } | null;
        handleWsMessage(msg: { type: string; data: unknown }): void;
        handleHeartbeatResponse(threadId: string): Promise<void>;
    };

    it('a failed or stopped heartbeat turn no longer blocks later ticks', () => {
        const svc = new HeartbeatService(0) as unknown as WsSvc;
        for (const type of ['generation_error', 'generation_stopped']) {
            svc.activeHeartbeatThreadId = 'hb';
            svc.handleWsMessage({ type, data: { threadId: 'other' } });
            expect(svc.activeHeartbeatThreadId).toBe('hb');
            svc.handleWsMessage({ type, data: { threadId: 'hb' } });
            expect(svc.activeHeartbeatThreadId).toBeNull();
        }
    });

    it("a retry on the main model stays pending after the tool model's reply", () => {
        const svc = new HeartbeatService(0) as unknown as WsSvc;
        svc.activeHeartbeatThreadId = 'hb';
        // The retry sets it again inside handleHeartbeatResponse.
        svc.handleHeartbeatResponse = async (id: string) => {
            svc.activeHeartbeatThreadId = id;
        };
        svc.handleWsMessage({ type: 'generation_completed', data: { threadId: 'hb' } });
        expect(svc.activeHeartbeatThreadId).toBe('hb');
    });
});
