import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('../database-sqlite', () => ({ databaseService: { getSettings: () => null, getThreadById: () => null } }));

const { HeartbeatService } = await import('./heartbeatService');

// The self-reflection skill writes diaries into ~/.config/astra-app/memory/<date>.md,
// next to the day's notes, and records each reflected date in .reflection-dates.
describe('heartbeat diary reflection checks', () => {
    let home: string;
    // The checks under test are private; reach them through a narrow view.
    let svc: {
        config: { timezone?: string };
        getDateStr(daysAgo: number): string;
        getMissedDiaryDates(n: number): string[];
        isDiaryRecorded(date: string): boolean;
        mayHintReflection(key: string): boolean;
        recordReflectionHint(key: string): void;
    };
    const dir = () => path.join(home, '.config', 'astra-app');
    const write = (rel: string, body = 'x') => {
        const p = path.join(dir(), rel);
        fs.mkdirSync(path.dirname(p), { recursive: true });
        fs.writeFileSync(p, body);
    };

    beforeEach(() => {
        home = fs.mkdtempSync(path.join(os.tmpdir(), 'hb-reflect-'));
        vi.spyOn(os, 'homedir').mockReturnValue(home);
        svc = new HeartbeatService(0) as unknown as typeof svc;
        svc.config = { timezone: 'Asia/Shanghai' };
    });
    afterEach(() => {
        vi.restoreAllMocks();
        fs.rmSync(home, { recursive: true, force: true });
    });

    it("a day's notes in memory/ don't count as its diary — past days get a catch-up", () => {
        for (const i of [0, 1, 2]) write(`memory/${svc.getDateStr(i)}.md`, 'daytime notes');
        expect(svc.isDiaryRecorded(svc.getDateStr(0))).toBe(false);
        expect(svc.getMissedDiaryDates(2)).toEqual([svc.getDateStr(1), svc.getDateStr(2)]);
    });

    it('every date the skill appends counts, so a catch-up never erases tonight', () => {
        const [today, d1, d2] = [0, 1, 2].map(i => svc.getDateStr(i));
        write('.reflection-dates', `${today}\n${d2}\n`);
        expect(svc.isDiaryRecorded(today)).toBe(true);
        expect(svc.getMissedDiaryDates(2)).toEqual([d1]);
    });

    it('still reads the single-date marker from 0.4.150-151', () => {
        write('.last-reflection-date', `${svc.getDateStr(1)}\n`);
        expect(svc.isDiaryRecorded(svc.getDateStr(0))).toBe(false);
        expect(svc.getMissedDiaryDates(1)).toEqual([]);
    });

    it('accepts legacy diary/ entries, but not through a diary -> memory link', () => {
        const d1 = svc.getDateStr(1);
        write(`diary/${d1}.md`);
        expect(svc.isDiaryRecorded(d1)).toBe(true);
        fs.rmSync(path.join(dir(), 'diary'), { recursive: true });
        write(`memory/${d1}.md`, 'daytime notes');
        fs.symlinkSync(path.join(dir(), 'memory'), path.join(dir(), 'diary'));
        expect(svc.isDiaryRecorded(d1)).toBe(false);
    });

    it('a sent hint gets one retry after the retry window, then stops', () => {
        vi.useFakeTimers();
        try {
            const key = `daily:${svc.getDateStr(0)}`;
            expect(svc.mayHintReflection(key)).toBe(true);
            svc.recordReflectionHint(key);
            expect(svc.mayHintReflection(key)).toBe(false);
            vi.advanceTimersByTime(30 * 60 * 1000);
            expect(svc.mayHintReflection(key)).toBe(true);
            svc.recordReflectionHint(key);
            vi.advanceTimersByTime(60 * 60 * 1000);
            expect(svc.mayHintReflection(key)).toBe(false);
            // The catch-up hint has its own budget
            expect(svc.mayHintReflection(`catchup:${svc.getDateStr(0)}`)).toBe(true);
        } finally {
            vi.useRealTimers();
        }
    });

    it("at 23:00 a tick sends tonight's diary and catch-ups together, and only a sent tick spends a try", async () => {
        const tickSvc = svc as unknown as {
            config: { timezone?: string; model?: string };
            ws: { readyState: number; send(text: string): void } | null;
            getCurrentHour(): number;
            getOrCreateHeartbeatThread(): string;
            tick(): Promise<void>;
            activeHeartbeatThreadId: string | null;
        };
        tickSvc.config = { timezone: 'Asia/Shanghai', model: 'p:m' };
        tickSvc.getCurrentHour = () => 23;
        tickSvc.getOrCreateHeartbeatThread = () => 'hb';
        const sent: string[] = [];
        tickSvc.ws = { readyState: 3 /* CLOSED */, send: text => sent.push(text) };
        await tickSvc.tick();
        expect(sent).toEqual([]);
        expect(svc.mayHintReflection(`daily:${svc.getDateStr(0)}`)).toBe(true);

        tickSvc.ws.readyState = 1; // OPEN
        await tickSvc.tick();
        const text = JSON.parse(sent[0]).data.userMessage.parts[0].text as string;
        expect(text).toContain('DAILY DIARY TIME');
        expect(text).toContain('MISSED DIARY CATCH-UP');
        expect(svc.mayHintReflection(`daily:${svc.getDateStr(0)}`)).toBe(false);
    });

    it('formats dates in the configured timezone', () => {
        expect(svc.getDateStr(0)).toMatch(/^\d{4}-\d{2}-\d{2}$/);
        svc.config = { timezone: 'Pacific/Kiritimati' };
        const kiri = svc.getDateStr(0);
        svc.config = { timezone: 'Pacific/Pago_Pago' };
        // UTC+14 vs UTC-11 are always on different calendar days
        expect(svc.getDateStr(0)).not.toBe(kiri);
    });
});
