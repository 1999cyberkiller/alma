import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import { HerdrService } from './index';

// A new workspace (the personal agent's `astra-app herdr new --cwd`, the apps'
// New workspace) goes to Herdr Core whenever it runs, even with the old
// herdr still up: that one is being moved out of, and every workspace
// opened there splits a project in two.

describe('HerdrService: where a new workspace opens', () => {
    const dirs: string[] = [];
    afterEach(() => {
        for (const d of dirs.splice(0)) fs.rmSync(d, { recursive: true, force: true });
    });

    function fake(on: { herdr: boolean; core: boolean }, tuiFirst = false) {
        const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-herdr-route-'));
        dirs.push(dataDir);
        const svc = new HerdrService({ dataDir, newWorkspacesOnTui: () => tuiFirst });
        const s = svc as unknown as Record<string, any>;
        const went: string[] = [];
        s.core = { call: async (m: string) => went.push(`core ${m}`), hasAgent: () => false };
        s.client = { call: async (m: string) => went.push(`old ${m}`) };
        s.hub.backends = () => on;
        return { s, went };
    }

    it('goes to Herdr Core while both run', async () => {
        const { s, went } = fake({ herdr: true, core: true });
        await s.callDirect('workspace.create', { label: 'x', cwd: '/x' });
        await s.callDirect('workspace.create', { label: 'x', cwd: '/x', backend: 'herdr' });
        expect(went).toEqual(['core workspace.create', 'old workspace.create']);
    });

    it('goes to the old herdr when Herdr Core is down', async () => {
        const { s, went } = fake({ herdr: true, core: false });
        await s.callDirect('workspace.create', { label: 'x', cwd: '/x' });
        expect(went).toEqual(['old workspace.create']);
    });

    // Settings → General → New workspaces open in: herdr TUI (Discord: xy).
    it('goes to the herdr TUI while it runs when the setting says so', async () => {
        const { s, went } = fake({ herdr: true, core: true }, true);
        await s.callDirect('workspace.create', { label: 'x', cwd: '/x' });
        await s.callDirect('workspace.create', { label: 'x', cwd: '/x', backend: 'hc' });
        expect(went).toEqual(['old workspace.create', 'core workspace.create']);
    });

    it('goes to Herdr Core when the herdr TUI is down, whatever the setting', async () => {
        const { s, went } = fake({ herdr: false, core: true }, true);
        await s.callDirect('workspace.create', { label: 'x', cwd: '/x' });
        expect(went).toEqual(['core workspace.create']);
    });

    it('leaves the herdr TUI chats where they are with the setting on', async () => {
        const { s } = fake({ herdr: true, core: true }, true);
        s.migrateAuto = true;
        s.hub.isOnline = () => true;
        s.hub.currentSnapshot = () => {
            throw new Error('looked at the chats to move');
        };
        expect(await s.migrateSettled()).toBe(0);
    });
});
