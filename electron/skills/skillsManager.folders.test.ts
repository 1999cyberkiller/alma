import { afterAll, describe, expect, it, vi } from 'vitest';
import * as fs from 'fs';
import * as path from 'path';

const home = await vi.hoisted(async () => {
    const nodeFs = await import('fs');
    const nodeOs = await import('os');
    const nodePath = await import('path');
    return nodeFs.mkdtempSync(nodePath.join(nodeOs.tmpdir(), 'alma-skill-folders-'));
});
vi.mock('../headless/electron-shim', () => ({ app: { getPath: () => home, getAppPath: () => home, isPackaged: false } }));

import { skillsManager, type ExternalSkillFolder } from './skillsManager';

function writeSkill(dir: string, name: string) {
    fs.mkdirSync(path.join(home, dir, name), { recursive: true });
    fs.writeFileSync(path.join(home, dir, name, 'SKILL.md'), `---\nname: ${name}\ndescription: ${name} skill\n---\nbody\n`);
}

describe('external skill folders', () => {
    writeSkill('.claude/skills', 'from-claude');
    writeSkill('.codex/skills', 'from-codex');
    writeSkill('.agents/skills', 'from-agents');
    afterAll(() => fs.rmSync(home, { recursive: true, force: true }));

    let disabled: ExternalSkillFolder[] = [];
    skillsManager.setDisabledFoldersSource(() => disabled);
    const sources = async () => Object.fromEntries((await skillsManager.loadSkills()).map(s => [s.name, s.source]));

    it('labels ~/.agents/skills as agent skills, not Claude Code', async () => {
        expect(await sources()).toMatchObject({ 'from-claude': 'claude-code', 'from-codex': 'codex', 'from-agents': 'agents' });
    });

    it('reads skills grouped in a subfolder, as Codex does (~/.agents/skills/pstack/<skill>)', async () => {
        writeSkill('.agents/skills/pstack', 'grouped-one');
        writeSkill('.agents/skills/pstack/deeper', 'grouped-two');
        writeSkill('.agents/skills/.hidden', 'hidden-one');
        // A skill's own subfolders are not more skills.
        writeSkill('.agents/skills/from-agents/examples', 'inside-a-skill');
        skillsManager.invalidateCache();
        const loaded = await sources();
        expect(loaded).toMatchObject({ 'grouped-one': 'agents', 'grouped-two': 'agents', 'from-agents': 'agents' });
        expect(loaded).not.toHaveProperty('hidden-one');
        expect(loaded).not.toHaveProperty('inside-a-skill');
        fs.rmSync(path.join(home, '.agents/skills/pstack'), { recursive: true });
        fs.rmSync(path.join(home, '.agents/skills/.hidden'), { recursive: true });
        fs.rmSync(path.join(home, '.agents/skills/from-agents/examples'), { recursive: true });
    });

    it("keeps Alma's herdr skill over herdr's own, installed into ~/.codex", async () => {
        writeSkill('.codex/skills', 'herdr');
        const herdr = (await skillsManager.loadSkills()).find(s => s.name === 'herdr');
        expect(herdr?.source).toBe('bundled');
        expect(herdr?.description).toContain('astra-app herdr');
        fs.rmSync(path.join(home, '.codex/skills/herdr'), { recursive: true });
    });

    it('stops reading a folder that is turned off, without waiting for the cache', async () => {
        disabled = ['codex', 'agents'];
        const loaded = await sources();
        expect(loaded['from-claude']).toBe('claude-code');
        expect(loaded).not.toHaveProperty('from-codex');
        expect(loaded).not.toHaveProperty('from-agents');
    });
});

describe('offer gates', () => {
    it('hides a gated skill from the model while its gate is closed', async () => {
        let up = false;
        skillsManager.setOfferGate('herdr', () => up);
        // Boards run in herdr chats: server.ts gates them with herdr.
        skillsManager.setOfferGate('board', () => up);
        skillsManager.setDisabledFoldersSource(() => []);
        await skillsManager.loadSkills();
        expect(skillsManager.getEnabledSkills().map(s => s.name)).not.toContain('herdr');
        expect(skillsManager.getEnabledSkills().map(s => s.name)).not.toContain('board');
        // No herdr entry; another skill may still name herdr in its description (lead).
        expect(skillsManager.buildSkillsContext()).not.toMatch(/^- "herdr":/m);
        // Still listed in settings.
        expect(skillsManager.getAllSkills().map(s => s.name)).toContain('herdr');
        up = true;
        expect(skillsManager.getEnabledSkills().map(s => s.name)).toContain('herdr');
        expect(skillsManager.getEnabledSkills().map(s => s.name)).toContain('board');
    });
});

describe('skills offered to a Task subagent', () => {
    it('leaves out the skills that hand work to other agents', async () => {
        skillsManager.setOfferGate('herdr', () => true);
        skillsManager.setOfferGate('board', () => true);
        skillsManager.setDisabledFoldersSource(() => []);
        await skillsManager.loadSkills();
        const name = (id: string) => skillsManager.getAllSkills().find(s => s.id === id)?.name;
        const chat = skillsManager.offerSplit().enabled.map(name);
        expect(chat).toContain('herdr');
        const split = skillsManager.subagentSplit();
        const sub = split.enabled.map(name);
        for (const n of ['herdr', 'lead', 'legion', 'board']) expect(sub).not.toContain(n);
        expect(split.unoffered.map(name)).toContain('herdr');
        expect(sub.length).toBe(chat.filter(n => !['herdr', 'lead', 'legion', 'board'].includes(n!)).length);
        expect(skillsManager.buildSkillsContext(split.enabled)).not.toMatch(/^- "herdr":/m);
    });
});

describe('skills context for agents without a Skill tool', () => {
    it('lists each SKILL.md absolute path only when asked', async () => {
        skillsManager.setDisabledFoldersSource(() => []);
        await skillsManager.loadSkills();
        const skill = skillsManager.getEnabledSkills()[0];
        expect(skillsManager.buildSkillsContext([skill.id])).toBe(`- "${skill.name}": ${skill.description}`);
        const withPaths = skillsManager.buildSkillsContext([skill.id], { withPaths: true });
        expect(withPaths).toBe(`- "${skill.name}": ${skill.description} (read: ${path.join(skill.path, 'SKILL.md')})`);
        expect(fs.existsSync(path.join(skill.path, 'SKILL.md'))).toBe(true);
        expect(path.isAbsolute(withPaths.match(/read: (.*)\)$/)![1])).toBe(true);
    });
});
