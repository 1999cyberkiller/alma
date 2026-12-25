import { describe, expect, it } from 'vitest';
import type { ScreenWindowRow } from '../tools/computerUseManager';
import { openableUrl, openUrlHere, OPEN_URL_WAIT_MS, type OpenUrlDeps } from './open-url';

const row = (id: number, app: string, title: string, focused = false, bundleId?: string): ScreenWindowRow => ({
    id,
    pid: id,
    app,
    title,
    bundleId,
    focused,
    x: 0,
    y: 0,
    width: 1200,
    height: 800,
    displayId: 1,
});

/** A computer whose window list goes through `frames` (the last repeats), one per look. */
function deps(frames: (ScreenWindowRow[] | null)[], platform: NodeJS.Platform = 'darwin') {
    let t = 0;
    let i = 0;
    const launched: string[] = [];
    const d: OpenUrlDeps = {
        platform,
        launch: async u => {
            launched.push(u);
        },
        windows: async () => frames[Math.min(i++, frames.length - 1)],
        sleep: async ms => {
            t += ms;
        },
        now: () => t,
    };
    return { d, launched };
}

describe('openableUrl', () => {
    it('takes http(s) and nothing else', () => {
        expect(openableUrl('https://claude.ai/artifact/x')).toBe('https://claude.ai/artifact/x');
        expect(openableUrl(' http://localhost:3000 ')).toBe('http://localhost:3000/');
        expect(openableUrl('file:///etc/passwd')).toBeNull();
        expect(openableUrl('javascript:alert(1)')).toBeNull();
        expect(openableUrl('-a Calculator')).toBeNull();
        expect(openableUrl(42)).toBeNull();
    });
});

describe('openUrlHere', () => {
    it('returns the focused window once a new tab retitles it', async () => {
        const chrome = (title: string, focused: boolean) => row(7, 'Google Chrome', title, focused, 'com.google.Chrome');
        const { d, launched } = deps([
            [row(1, 'Alma', 'Alma', true, 'me.cyberkiller1999.astra.desk'), chrome('GitHub', false)],
            [row(1, 'Alma', 'Alma', true, 'me.cyberkiller1999.astra.desk'), chrome('GitHub', false)],
            [chrome('GitHub', true), row(1, 'Alma', 'Alma', false, 'me.cyberkiller1999.astra.desk')],
            [chrome('Artifact', true), row(1, 'Alma', 'Alma', false, 'me.cyberkiller1999.astra.desk')],
        ]);
        const r = await openUrlHere('https://claude.ai/artifact/x', d);
        expect(launched).toEqual(['https://claude.ai/artifact/x']);
        expect(r.window).toEqual({ id: 7, app: 'Google Chrome', title: 'Artifact', bundleId: 'com.google.Chrome' });
    });

    it('takes a brand-new window at once', async () => {
        const { d } = deps([[row(1, 'Alma', 'Alma', true, 'me.cyberkiller1999.astra.desk')], [row(9, 'Safari', 'Start Page', true, 'com.apple.Safari')]]);
        expect((await openUrlHere('https://a.b', d)).window?.id).toBe(9);
    });

    it('settles on a focused browser whose title never changed (the page was already open)', async () => {
        const safari = row(9, 'Safari', 'Same', true, 'com.apple.Safari');
        const { d } = deps([[safari], [safari]]);
        expect((await openUrlHere('https://a.b', d)).window?.id).toBe(9);
    });

    it('never picks Alma, and gives up after the wait', async () => {
        const { d } = deps([[row(1, 'Alma', 'Alma', true, 'me.cyberkiller1999.astra.desk')]]);
        const r = await openUrlHere('https://a.b', d);
        expect(r.window).toBeUndefined();
        expect(d.now()).toBeGreaterThanOrEqual(OPEN_URL_WAIT_MS);
    });

    it('opens without a window where it cannot see windows', async () => {
        const mac = deps([null]);
        expect(await openUrlHere('https://a.b', mac.d)).toEqual({});
        expect(mac.launched).toHaveLength(1);
        const linux = deps([[row(3, 'firefox', 'x', true)]], 'linux');
        expect(await openUrlHere('https://a.b', linux.d)).toEqual({});
        expect(linux.launched).toHaveLength(1);
    });
});
