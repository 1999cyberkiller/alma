import { afterAll, describe, expect, it, vi } from 'vitest';
import * as fs from 'fs';
import * as path from 'path';

const home = await vi.hoisted(async () => {
    const nodeFs = await import('fs');
    const nodeOs = await import('os');
    const nodePath = await import('path');
    return nodeFs.mkdtempSync(nodePath.join(nodeOs.tmpdir(), 'alma-herdr-skill-off-'));
});
vi.mock('../headless/electron-shim', () => ({ app: { getPath: () => home, getAppPath: () => home, isPackaged: false } }));

import { skillsManager, type SkillDBState } from '../skills/skillsManager';
import { PersonalAgent, type PersonalHost } from './personalAgent';
import { builtinCoderChosen, codingGoesToHerdr } from './policy';

// The main conversation's host, as server.ts builds it: herdr answers here.
function hostFor(herdrAvailable: () => boolean): PersonalHost {
    return {
        herdrAvailable,
        threadExists: id => id === 'main',
        threadMetadata: id => (id === 'main' ? { title: 'Alma' } : null),
        threadModel: () => 'p:model',
        defaultModel: () => 'p:model',
        isGenerating: () => false,
        postNotice: () => null,
        updateNoticeMeta: () => {},
        createThread: () => 't1',
        startTurn: async () => {},
        messageText: () => '',
        pushPhone: () => {},
        costOf: () => 0,
        smallText: async () => null,
        recentThreads: () => [],
        broadcast: () => {},
    } as PersonalHost;
}

describe('herdr skill turned off (Discord: tangcuyu)', () => {
    afterAll(() => fs.rmSync(home, { recursive: true, force: true }));

    it('keeps coding work in the main conversation instead of handing it to herdr', async () => {
        const states = new Map<string, SkillDBState>();
        skillsManager.setDisabledFoldersSource(() => []);
        skillsManager.setDBCallbacks(
            async () => [...states.values()],
            async state => {
                states.set(state.id, { ...state });
            }
        );
        const herdr = (await skillsManager.refresh()).find(s => s.name === 'herdr')!;
        expect(herdr.source).toBe('bundled');
        // Settings → Skills: herdr off, saved, read back on the next load.
        await skillsManager.updateSkillEnabled(herdr.id, false);
        await skillsManager.refresh();

        const route = () => codingGoesToHerdr(() => true, () => skillsManager.isTurnedOff('herdr'));
        expect(route()).toBe(false);

        const dir = fs.mkdtempSync(path.join(home, 'personal-'));
        const agent = new PersonalAgent(dir);
        agent.attach(hostFor(route));
        agent.setMainThread('main');
        // No hand-off rules in the prompt, no "goes to herdr" refusal of the work.
        const context = agent.contextFor('main', undefined) ?? '';
        expect(context).not.toMatch(/astra-app herdr new|Coding work always goes to herdr/);
        expect(context).toMatch(/do it yourself/);
        expect(await agent.gate('Bash', { command: 'git commit -am "fix"' }, { threadId: 'main', source: undefined })).toBeNull();

        // Turned back on, coding goes to herdr again.
        await skillsManager.updateSkillEnabled(herdr.id, true);
        expect(route()).toBe(true);
        expect(agent.contextFor('main', undefined)).toMatch(/Coding work always goes to herdr/);
        expect(await agent.gate('Bash', { command: 'git commit -am "fix"' }, { threadId: 'main', source: undefined })).toMatch(/goes to herdr/);
    });

    it('keeps coding work here when the user picked the built-in coding agent (Discord: humorce)', async () => {
        let coder: string | undefined = '__builtin__';
        const route = () => codingGoesToHerdr(() => true, () => false, () => builtinCoderChosen(coder));
        expect(route()).toBe(false);
        const dir = fs.mkdtempSync(path.join(home, 'personal-'));
        const agent = new PersonalAgent(dir);
        agent.attach(hostFor(route));
        agent.setMainThread('main');
        expect(agent.contextFor('main', undefined)).not.toMatch(/Coding work always goes to herdr/);
        expect(await agent.gate('Bash', { command: 'git commit -am "fix"' }, { threadId: 'main', source: undefined })).toBeNull();
        // Auto (or unset) is not a choice against herdr.
        for (coder of ['__auto__', undefined, '__claude_code__']) expect(route()).toBe(true);
    });

    it('a skill that is not loaded is not off', () => {
        expect(skillsManager.isTurnedOff('no-such-skill')).toBe(false);
    });
});
