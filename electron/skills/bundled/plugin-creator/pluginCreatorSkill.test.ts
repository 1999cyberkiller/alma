import { afterAll, describe, expect, it, vi } from 'vitest';
import * as fs from 'fs';

// Vitest hoists vi.hoisted() above static imports, so node builtins must be imported inside it.
const home = await vi.hoisted(async () => {
    const nodeFs = await import('fs');
    const nodeOs = await import('os');
    const nodePath = await import('path');
    return nodeFs.mkdtempSync(nodePath.join(nodeOs.tmpdir(), 'alma-plugin-creator-skill-'));
});
vi.mock('../../../headless/electron-shim', () => ({ app: { getPath: () => home, getAppPath: () => home, isPackaged: false } }));

import { skillsManager } from '../../skillsManager';

describe('bundled plugin-creator skill', () => {
    afterAll(() => fs.rmSync(home, { recursive: true, force: true }));

    it('is discovered by skillsManager as an enabled bundled skill with authoritative plugin paths and APIs', async () => {
        skillsManager.setDisabledFoldersSource(() => []);
        const skills = await skillsManager.refresh();
        const skill = skills.find(s => s.name === 'plugin-creator');

        expect(skill).toBeDefined();
        expect(skill?.source).toBe('bundled');
        expect(skill?.enabled).toBe(true);
        expect(skill?.content).toContain('~/.config/astra-app/plugins/');
        expect(skill?.content).toContain('tools:register');
        expect(skill?.content).toContain('/api/plugins/refresh');
        expect(skill?.content).toContain('context.tools.register');
        // A picker in the composer is a plugin's to make (Discord: fan).
        expect(skill?.content).toContain("chat composer's tools row");
        expect(skill?.content).toContain('canSelectMany: true');
    });
});
