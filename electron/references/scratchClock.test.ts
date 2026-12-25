import { afterEach, describe, expect, it, vi } from 'vitest';
import { startScratchClock } from './scratchClock';

describe('startScratchClock', () => {
    afterEach(() => {
        startScratchClock(async () => {}, 'http://go'); // stops any running clock
        vi.useRealTimers();
    });

    it('sweeps now and once a minute when Node owns the tray', () => {
        vi.useFakeTimers();
        const sweep = vi.fn(async () => {});
        expect(startScratchClock(sweep, '')).toBe(true);
        expect(sweep).toHaveBeenCalledTimes(1);
        vi.advanceTimersByTime(60_000);
        expect(sweep).toHaveBeenCalledTimes(2);
        vi.advanceTimersByTime(120_000);
        expect(sweep).toHaveBeenCalledTimes(4);
    });

    it('never sweeps when the Go server owns the tray', () => {
        vi.useFakeTimers();
        const sweep = vi.fn(async () => {});
        expect(startScratchClock(sweep, 'http://127.0.0.1:24001')).toBe(false);
        vi.advanceTimersByTime(10 * 60_000);
        expect(sweep).not.toHaveBeenCalled();
    });

    it('a restart replaces the running clock instead of adding one', () => {
        vi.useFakeTimers();
        const first = vi.fn(async () => {});
        const second = vi.fn(async () => {});
        startScratchClock(first, '');
        startScratchClock(second, '');
        vi.advanceTimersByTime(60_000);
        expect(first).toHaveBeenCalledTimes(1);
        expect(second).toHaveBeenCalledTimes(2);
        startScratchClock(second, 'http://go');
        vi.advanceTimersByTime(60_000);
        expect(second).toHaveBeenCalledTimes(2);
    });
});
