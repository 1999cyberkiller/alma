import { describe, expect, it } from 'vitest';
import {
    DEFAULT_REMOTE_LAUNCH,
    clientOnlyRequested,
    decideLaunchTarget,
    keepServerOwnedRemoteLaunch,
    languageFromSettingsJson,
    normalizeRemoteLaunch,
    patchRemoteLaunchJson,
    remoteLaunchFromSettingsJson,
    withTimeout,
    type RemoteLaunchSettings,
} from './remoteLaunch';

const hosts = [
    { id: 'mac', label: 'Office Mac' },
    { id: 'pc', label: 'Home PC' },
];
const settings = (patch: Partial<RemoteLaunchSettings> = {}): RemoteLaunchSettings => ({ ...DEFAULT_REMOTE_LAUNCH, ...patch });

describe('decideLaunchTarget', () => {
    it('reopens the host the user was last in by default', () => {
        expect(decideLaunchTarget(settings({ lastWindow: 'remote', lastHostId: 'pc' }), hosts, false)).toEqual({ kind: 'remote', hostId: 'pc' });
    });

    it('opens this computer when the last window was local', () => {
        expect(decideLaunchTarget(settings({ lastWindow: 'local', lastHostId: 'pc' }), hosts, false)).toEqual({ kind: 'local' });
    });

    it('opens this computer when the last host was forgotten', () => {
        expect(decideLaunchTarget(settings({ lastWindow: 'remote', lastHostId: 'gone' }), hosts, false)).toEqual({ kind: 'local' });
    });

    it('honours "local" even after a host session', () => {
        expect(decideLaunchTarget(settings({ openOnLaunch: 'local', lastWindow: 'remote', lastHostId: 'mac' }), hosts, false)).toEqual({ kind: 'local' });
    });

    it('asks with every remembered host', () => {
        expect(decideLaunchTarget(settings({ openOnLaunch: 'ask' }), hosts, false)).toEqual({ kind: 'ask', hosts });
    });

    it('never asks or goes remote without a remembered host', () => {
        expect(decideLaunchTarget(settings({ openOnLaunch: 'ask' }), [], false)).toEqual({ kind: 'local' });
        expect(decideLaunchTarget(settings({ lastWindow: 'remote', lastHostId: 'mac' }), [], false)).toEqual({ kind: 'local' });
    });

    it('client-only goes to the last host, else the most recent one, regardless of openOnLaunch', () => {
        expect(decideLaunchTarget(settings({ openOnLaunch: 'local', lastHostId: 'pc' }), hosts, true)).toEqual({ kind: 'remote', hostId: 'pc' });
        expect(decideLaunchTarget(settings({ openOnLaunch: 'local' }), hosts, true)).toEqual({ kind: 'remote', hostId: 'mac' });
    });

    it('client-only with no host asks (the dialog that can leave client-only)', () => {
        expect(decideLaunchTarget(settings(), [], true)).toEqual({ kind: 'ask', hosts: [] });
    });
});

describe('settings round trip', () => {
    it('normalizes junk to defaults', () => {
        expect(normalizeRemoteLaunch(undefined)).toEqual(DEFAULT_REMOTE_LAUNCH);
        expect(normalizeRemoteLaunch({ openOnLaunch: 'x', clientOnly: 'yes', lastHostId: 3, lastWindow: 'y' })).toEqual(DEFAULT_REMOTE_LAUNCH);
        expect(remoteLaunchFromSettingsJson('{not json')).toEqual(DEFAULT_REMOTE_LAUNCH);
    });

    it('patches only remoteLaunch and keeps every other section', () => {
        const json = JSON.stringify({ general: { language: 'zh' }, remoteLaunch: { openOnLaunch: 'ask', clientOnly: false } });
        const next = JSON.parse(patchRemoteLaunchJson(json, { lastWindow: 'remote', lastHostId: 'mac' }));
        expect(next).toEqual({
            general: { language: 'zh' },
            remoteLaunch: { openOnLaunch: 'ask', clientOnly: false, lastWindow: 'remote', lastHostId: 'mac' },
        });
        expect(languageFromSettingsJson(json)).toBe('zh');
    });

    it('a renderer save cannot roll back the host the user was last in', () => {
        const stored = { remoteLaunch: { openOnLaunch: 'lastRemote', clientOnly: false, lastWindow: 'remote', lastHostId: 'pc' } };
        const incoming: Record<string, unknown> = { remoteLaunch: { openOnLaunch: 'ask', clientOnly: true, lastWindow: 'local', lastHostId: 'mac' } };
        keepServerOwnedRemoteLaunch(incoming, stored);
        expect(incoming.remoteLaunch).toEqual({ openOnLaunch: 'ask', clientOnly: true, lastWindow: 'remote', lastHostId: 'pc' });

        const fresh: Record<string, unknown> = { remoteLaunch: { openOnLaunch: 'local', clientOnly: false, lastWindow: 'remote' } };
        keepServerOwnedRemoteLaunch(fresh, {});
        expect(fresh.remoteLaunch).toEqual({ openOnLaunch: 'local', clientOnly: false });
    });

    it('--client-only works for one launch without the setting', () => {
        expect(clientOnlyRequested(['/Applications/Astra.app', '--client-only'], settings())).toBe(true);
        expect(clientOnlyRequested(['/Applications/Astra.app'], settings({ clientOnly: true }))).toBe(true);
        expect(clientOnlyRequested(['/Applications/Astra.app'], settings())).toBe(false);
    });
});

describe('withTimeout', () => {
    it('fails a probe that never settles', async () => {
        await expect(withTimeout(new Promise(() => {}), 20)).rejects.toThrow(/Timed out/);
        await expect(withTimeout(Promise.resolve(1), 20)).resolves.toBe(1);
    });
});
