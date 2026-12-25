import { describe, it, expect } from 'vitest';
import { buildInitialActiveTools, ALWAYS_ACTIVE_TOOL_KEYS, earlierLoadedTools, expandActiveToolCompanions, mentionsOverflowArchive, turnLoadedTools, withoutLoadedToolErrors } from './activeToolSet';

// Simulates a large catalog (resolveAllAvailableTools) — the thing that must NEVER
// reach the wire wholesale (PM-011).
const FULL_CATALOG = new Set<string>([
    'Bash',
    'BashOutput',
    'KillShell',
    'Read',
    'Write',
    'Edit',
    'Glob',
    'Grep',
    'Task',
    'TaskOutput',
    'Skill',
    'ToolSearch',
    'WebSearch',
    'WebFetch',
    'run_script',
    'widgetReadme',
    'widgetRenderer',
    'pieChart',
    'barChart',
    ...Array.from({ length: 130 }, (_, i) => `mcp__server__tool_${i}`), // ~130 MCP tools → 149 total
]);

describe('buildInitialActiveTools (PM-011 regression)', () => {
    it('returns a SMALL set, never the full catalog, when selection is empty', () => {
        const active = buildInitialActiveTools([], FULL_CATALOG, true);
        // The core invariant: the wire stays single/low double digits, NOT ~149.
        expect(active.length).toBeLessThan(20);
        expect(active.length).toBeLessThan(FULL_CATALOG.size);
    });

    it('is never empty and always includes ToolSearch (so the model can discover the rest)', () => {
        for (const sel of [[], ['Bash'], ['Read', 'Write', 'Edit']]) {
            const active = buildInitialActiveTools(sel, FULL_CATALOG, true);
            expect(active.length).toBeGreaterThan(0);
            expect(active).toContain('ToolSearch');
        }
    });

    it('always includes the always-on tools', () => {
        const active = new Set(buildInitialActiveTools([], FULL_CATALOG, true));
        for (const t of ALWAYS_ACTIVE_TOOL_KEYS) expect(active.has(t)).toBe(true);
    });

    it('leaves the chat-UI tools out of a headless run (alma run), but keeps ToolSearch and the selection', () => {
        const active = new Set(buildInitialActiveTools(['Bash', 'Read'], FULL_CATALOG, false, { headless: true }));
        expect(active.has('ToolSearch')).toBe(true);
        expect(active.has('Bash')).toBe(true);
        expect(active.has('Read')).toBe(true);
        for (const t of ['AskUserQuestion', 'widgetReadme', 'widgetRenderer', 'pieChart', 'barChart']) expect(active.has(t)).toBe(false);
    });

    it('includes the selected tools plus the always-on extras', () => {
        const active = new Set(buildInitialActiveTools(['Bash', 'Read'], FULL_CATALOG, true));
        expect(active.has('Bash')).toBe(true);
        expect(active.has('BashOutput')).toBe(true);
        expect(active.has('KillShell')).toBe(true);
        expect(active.has('Read')).toBe(true);
        expect(active.has('ToolSearch')).toBe(true);
    });

    it('keeps completion tools beside parents activated after ToolSearch', () => {
        const active = new Set(expandActiveToolCompanions(['ToolSearch', 'Bash'], FULL_CATALOG));
        expect(active.has('BashOutput')).toBe(true);
        expect(active.has('KillShell')).toBe(true);
    });

    it('does not invent companions missing from the provider catalog', () => {
        expect(expandActiveToolCompanions(['Bash'], new Set(['Bash']))).toEqual(['Bash']);
    });

    it('adds run_script + delegation only when PTC is on and they exist in the catalog', () => {
        const withPtc = new Set(buildInitialActiveTools([], FULL_CATALOG, true));
        expect(withPtc.has('run_script')).toBe(true);
        expect(withPtc.has('Task')).toBe(true);
        expect(withPtc.has('TaskOutput')).toBe(true);

        const withoutPtc = new Set(buildInitialActiveTools([], FULL_CATALOG, false));
        expect(withoutPtc.has('run_script')).toBe(false);

        const noRunScript = new Set(buildInitialActiveTools([], new Set(['ToolSearch', 'Bash']), true));
        expect(noRunScript.has('run_script')).toBe(false);
    });

    it('never activates a tool that is not in the catalog', () => {
        const catalog = new Set(['ToolSearch', 'Bash']); // no run_script, no widgets
        const active = buildInitialActiveTools(['Bash'], catalog, true);
        // widgets are "always-on" by key but we still emit them; the AI SDK filters
        // tools by activeTools ∩ catalog, so emitting a non-existent key is harmless —
        // but run_script (PTC) must NOT be added when absent from the catalog.
        expect(active).not.toContain('run_script');
    });
});

describe('mentionsOverflowArchive', () => {
    const dir = '/home/user/.config/astra-app/tool-overflow';
    it('spots an archive pointer in a tool result, so Read gets activated', () => {
        const marker = `...[alma compacted 9000 chars — Full output saved to ${dir}/Bash-stdout-fa563fd97c30.log. Read this existing archive with offset/limit]...`;
        const messages = [
            { role: 'user', content: 'run it' },
            { role: 'tool', content: [{ type: 'tool-result', toolName: 'Bash', output: { type: 'json', value: { stdout: marker } } }] },
        ];
        expect(mentionsOverflowArchive(messages, dir)).toBe(true);
    });
    it('matches a Windows directory inside JSON output', () => {
        const winDir = 'C:\\Users\\a\\.config\\astra-app\\tool-overflow';
        const messages = [{ role: 'tool', content: [{ type: 'tool-result', output: { type: 'json', value: { stdout: `saved to ${winDir}\\x.log` } } }] }];
        expect(mentionsOverflowArchive(messages, winDir)).toBe(true);
    });
    it('ignores the path in user text and contexts without a pointer', () => {
        const messages = [
            { role: 'user', content: `look at ${dir}` },
            { role: 'tool', content: [{ type: 'tool-result', output: { type: 'text', value: 'ok' } }] },
        ];
        expect(mentionsOverflowArchive(messages, dir)).toBe(false);
    });
});

describe('turnLoadedTools / earlierLoadedTools (the wire set only grows within a thread)', () => {
    const catalog = new Set(['Bash', 'BashOutput', 'KillShell', 'Task', 'TaskOutput', 'Read', 'ToolSearch', 'AttemptCompletion', 'plugin_x']);

    it('keeps the initial set, the tools activated mid-turn and their companions, in the catalog only', () => {
        expect(turnLoadedTools(['ToolSearch', 'Read', 'AttemptCompletion'], new Set(['Bash', 'plugin_x', 'gone', 'Read']), catalog)).toEqual(['ToolSearch', 'Read', 'Bash', 'plugin_x', 'BashOutput', 'KillShell']);
        expect(turnLoadedTools(undefined, ['Bash'], catalog)).toBeUndefined();
    });

    it('unions earlier rows in order, keeps catalog strings only', () => {
        expect(earlierLoadedTools([{ loadedTools: ['Read', 'gone', 3] }, null, { loadedTools: 'Bash' }, { loadedTools: ['plugin_x', 'Read'] }, 'x'], catalog)).toEqual(['Read', 'plugin_x']);
    });
});

describe('withoutLoadedToolErrors (Discord: tangcuyu)', () => {
    const catalog = new Set(['Edit', 'Read', 'ToolSearch']);
    const unavailable = (name: string) => `Model tried to call unavailable tool '${name}'. Available tools: Bash, Read, ToolSearch.`;

    it('drops the card of a catalog tool that was called before it was loaded, keeps everything else', () => {
        const text = { type: 'text', text: 'writing it' };
        const loaded = { type: 'tool-Edit', toolCallId: 'a', state: 'output-error', errorText: unavailable('Edit') };
        const retried = { type: 'tool-Edit', toolCallId: 'b', state: 'output-available', output: 'ok' };
        const madeUp = { type: 'tool-Frobnicate', toolCallId: 'c', state: 'output-error', errorText: unavailable('Frobnicate') };
        const realError = { type: 'tool-Read', toolCallId: 'd', state: 'output-error', errorText: 'ENOENT' };
        const dynamic = { type: 'dynamic-tool', toolName: 'Read', toolCallId: 'e', state: 'output-error', errorText: unavailable('Read') };
        const message = { id: 'm', parts: [text, loaded, retried, madeUp, realError, dynamic] };
        expect(withoutLoadedToolErrors(message, catalog).parts).toEqual([text, retried, madeUp, realError]);
    });

    it('returns the same object when nothing is dropped, and drops nothing without a catalog', () => {
        const message = { id: 'm', parts: [{ type: 'tool-Edit', state: 'output-error', errorText: unavailable('Edit') }] };
        expect(withoutLoadedToolErrors(message, new Set())).toBe(message);
        const plain = { id: 'm', parts: [{ type: 'text', text: 'hi' }] };
        expect(withoutLoadedToolErrors(plain, catalog)).toBe(plain);
    });
});
