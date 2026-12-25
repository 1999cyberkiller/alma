import fs from 'fs';
import os from 'os';
import path from 'path';
import { describe, expect, it } from 'vitest';
import {
    BUILTIN_SUBAGENT_DEFS,
    buildFileSubagentSystemPrompt,
    discoverFileSubagents,
    findBuiltinSubagent,
    findFileSubagent,
    isSubagentAliasQuery,
    stripAgentMentionPrefix,
} from './fileSubagents';

function writeFile(file: string, content: string) {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, content, 'utf8');
}

describe('fileSubagents', () => {
    it('finds built-in subagent types case-insensitively', () => {
        expect(BUILTIN_SUBAGENT_DEFS.map(b => b.id)).toContain('Explore');
        expect(BUILTIN_SUBAGENT_DEFS.map(b => b.id)).toContain('Plan');
        expect(BUILTIN_SUBAGENT_DEFS.map(b => b.id)).toContain('general-purpose');
        expect(BUILTIN_SUBAGENT_DEFS.map(b => b.id)).toContain('coder');
        expect(findBuiltinSubagent('Explore')?.id).toBe('Explore');
        expect(findBuiltinSubagent('explore')?.id).toBe('Explore');
        expect(findBuiltinSubagent('PLAN')?.id).toBe('Plan');
        expect(findBuiltinSubagent('unknown')).toBeUndefined();
    });

    it('discovers custom file subagents with project > user > plugin precedence and loads body', () => {
        const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-file-subagents-'));
        try {
            const home = path.join(tmp, 'home');
            const repo = path.join(tmp, 'repo');
            const sub = path.join(repo, 'packages', 'app');
            const pluginDir = path.join(tmp, 'plugin-sec');
            fs.mkdirSync(path.join(repo, '.git'), { recursive: true });
            fs.mkdirSync(sub, { recursive: true });

            writeFile(
                path.join(sub, '.alma', 'agents', 'reviewer.md'),
                '---\nname: code-reviewer\ndescription: Project Alma reviewer\n---\nReview PRs carefully.\n'
            );
            writeFile(
                path.join(sub, '.claude', 'agents', 'reviewer.md'),
                '---\nname: code-reviewer\ndescription: Shadowed Claude project reviewer\n---\nShadowed.\n'
            );
            writeFile(
                path.join(repo, '.claude', 'agents', 'top-auditor.md'),
                '---\nname: top-auditor\ndescription: "Repo root auditor\\n\\nExamples: ..."\n---\nAudit everything.\n'
            );
            writeFile(
                path.join(home, '.config', 'astra-app', 'agents', 'writer.md'),
                '---\nname: tech-writer\ndescription: User Alma tech writer\n---\nWrite clear docs.\n'
            );
            writeFile(
                path.join(home, '.claude', 'agents', 'debugger.md'),
                '---\nname: debugger\ndescription: User Claude debugger\n---\nDebug root causes.\n'
            );
            writeFile(path.join(home, '.claude', 'agents', 'invalid.md'), '---\nname: no-desc\n---\nMissing description.\n');
            writeFile(path.join(pluginDir, '.claude-plugin', 'plugin.json'), JSON.stringify({ name: 'sec' }));
            writeFile(
                path.join(pluginDir, 'agents', 'scan.md'),
                '---\nname: scanner\ndescription: Plugin security scanner\n---\nScan dependencies.\n'
            );
            writeFile(
                path.join(home, '.claude', 'plugins', 'installed_plugins.json'),
                JSON.stringify({ plugins: { 'sec@market': [{ installPath: pluginDir }] } })
            );

            const found = discoverFileSubagents({ home, workspacePath: sub, claudeConfigDir: '' });
            expect(found.map(f => [f.name, f.source, f.description])).toEqual([
                ['code-reviewer', 'project', 'Project Alma reviewer'],
                ['top-auditor', 'project', 'Repo root auditor'],
                ['tech-writer', 'user', 'User Alma tech writer'],
                ['debugger', 'user', 'User Claude debugger'],
                ['sec:scanner', 'plugin', 'Plugin security scanner'],
            ]);

            const resolved = findFileSubagent('CODE-REVIEWER', { home, workspacePath: sub, claudeConfigDir: '' });
            expect(resolved?.name).toBe('code-reviewer');
            expect(resolved?.body).toBe('Review PRs carefully.');
            expect(buildFileSubagentSystemPrompt(resolved!)).toContain('You are operating as custom subagent "code-reviewer".');
            expect(buildFileSubagentSystemPrompt(resolved!)).toContain('Review PRs carefully.');
        } finally {
            fs.rmSync(tmp, { recursive: true, force: true });
        }
    });

    it('strips @agent- mention prefix and matches explicit subagent aliases without false positives', () => {
        expect(stripAgentMentionPrefix('agent-Explore')).toEqual({ query: 'Explore', hadPrefix: true });
        expect(stripAgentMentionPrefix('AGENT-')).toEqual({ query: '', hadPrefix: true });
        expect(stripAgentMentionPrefix('Explore')).toEqual({ query: 'Explore', hadPrefix: false });

        expect(isSubagentAliasQuery('sub')).toBe(true);
        expect(isSubagentAliasQuery('subagent')).toBe(true);
        expect(isSubagentAliasQuery('agent')).toBe(true);
        expect(isSubagentAliasQuery('子代')).toBe(true);
        expect(isSubagentAliasQuery('子代理')).toBe(true);
        expect(isSubagentAliasQuery('子agent')).toBe(true);
        expect(isSubagentAliasQuery('サブ')).toBe(true);
        expect(isSubagentAliasQuery('суб')).toBe(true);

        // Ordinary words must never spuriously match all subagents.
        expect(isSubagentAliasQuery('')).toBe(false);
        expect(isSubagentAliasQuery('at')).toBe(false);
        expect(isSubagentAliasQuery('su')).toBe(false);
        expect(isSubagentAliasQuery('ag')).toBe(false);
        expect(isSubagentAliasQuery('subject')).toBe(false);
        expect(isSubagentAliasQuery('subscribe')).toBe(false);
        expect(isSubagentAliasQuery('alice')).toBe(false);
    });
});
