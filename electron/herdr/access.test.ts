import { describe, expect, it } from 'vitest';
import { followOptions, followRefusal, imagePathAllowed, phoneMayCall } from './index';

describe('phoneMayCall', () => {
    it('allows what the phone uses', () => {
        for (const m of ['agent.prompt', 'agent.start', 'pane.read', 'pane.send_keys', 'pane.send_text', 'tab.create', 'tab.move', 'workspace.create']) {
            expect(phoneMayCall(m)).toBe(true);
        }
    });

    it('allows reads', () => {
        expect(phoneMayCall('workspace.list')).toBe(true);
        expect(phoneMayCall('pane.get')).toBe(true);
    });

    it('refuses the rest, including methods herdr adds later', () => {
        for (const m of ['server.stop', 'server.live_handoff', 'integration.install', 'plugin.link', 'events.subscribe', 'server.wipe', '']) {
            expect(phoneMayCall(m)).toBe(false);
        }
    });
});

describe('imagePathAllowed', () => {
    const home = '/nonexistent-home/me';
    const tmp = '/nonexistent-tmp';

    it('allows the home folder and temporary folders', () => {
        expect(imagePathAllowed('/nonexistent-home/me/proj/shot.png', home, tmp)).toBe(true);
        expect(imagePathAllowed('/nonexistent-tmp/shot.png', home, tmp)).toBe(true);
        expect(imagePathAllowed('/private/tmp/shot.png', home, tmp)).toBe(true);
    });

    it("refuses other apps' data and the rest of the disk", () => {
        expect(imagePathAllowed('/nonexistent-home/me/Library/Messages/Attachments/a.jpg', home, tmp)).toBe(false);
        expect(imagePathAllowed('/nonexistent-home/meow/a.png', home, tmp)).toBe(false);
        expect(imagePathAllowed('/Users/other/a.png', home, tmp)).toBe(false);
        expect(imagePathAllowed('/System/Library/a.png', home, tmp)).toBe(false);
    });

    it("allows Alma's own herdr uploads folder under ~/Library without opening sibling Library folders", () => {
        const uploads = '/nonexistent-home/me/Library/Application Support/astra-app/herdr/uploads';
        expect(imagePathAllowed(`${uploads}/20261206-225725-shot.jpg`, home, tmp, [uploads])).toBe(true);
        expect(imagePathAllowed(`${uploads}-other/shot.jpg`, home, tmp, [uploads])).toBe(false);
        expect(imagePathAllowed('/nonexistent-home/me/Library/Messages/Attachments/a.jpg', home, tmp, [uploads])).toBe(false);
    });
});

describe('followRefusal', () => {
    it('a command with no ALMA_THREAD_ID is told so, not "not_followed"', () => {
        expect(followRefusal('', null)).toEqual({ code: 'missing_thread', message: expect.stringContaining('missing ALMA_THREAD_ID') });
    });

    it('a thread that does not follow chats is named', () => {
        expect(followRefusal('t-1', null)).toEqual({ code: 'not_followed', message: expect.stringContaining('t-1') });
    });

    it('a followed one is not refused', () => {
        expect(followRefusal('t-1', 'main')).toBeNull();
    });
});

describe('followOptions (Discord: lioders)', () => {
    const projects = (v: string) => (v === 'p1' || v.toLowerCase() === 'herdr' ? 'p1' : null);
    it('reads the nudge interval, the most nudges and the project', () => {
        expect(followOptions({})).toEqual({});
        expect(followOptions({ nudge_after: '45', max_nudges: '3', project: 'Herdr' }, projects)).toEqual({
            nudgeMs: 45 * 60_000,
            maxNudges: 3,
            projectId: 'p1',
        });
        expect(followOptions({ max_nudges: 0 })).toEqual({ maxNudges: 0 });
    });
    it('refuses what it cannot use', () => {
        expect(followOptions({ nudge_after: '2' })).toMatchObject({ error: { code: 'bad_request' } });
        expect(followOptions({ nudge_after: 'soon' })).toMatchObject({ error: { code: 'bad_request' } });
        expect(followOptions({ max_nudges: '-1' })).toMatchObject({ error: { code: 'bad_request' } });
        expect(followOptions({ max_nudges: '1.5' })).toMatchObject({ error: { code: 'bad_request' } });
        expect(followOptions({ project: 'nope' }, projects)).toMatchObject({ error: { code: 'project_not_found' } });
    });
});
