import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterAll, beforeEach, describe, expect, it, vi } from 'vitest';
import { streamText } from 'ai';
import type { ModelMessage, UIMessage } from 'ai';

// The archive hangs off the home directory; keep it in a temp dir.
const home = vi.hoisted(() => {
    const dir = `${process.env.TMPDIR ?? '/tmp'}/alma-compaction-archive-home-${process.pid}`;
    process.env.HOME = dir;
    return dir;
});

vi.mock('ai', async importOriginal => {
    const actual = await importOriginal<typeof import('ai')>();
    return { ...actual, streamText: vi.fn() };
});

vi.mock('./remote/workspaceFs', () => ({
    wfsReadFile: vi.fn(async () => {
        throw Object.assign(new Error('ENOENT'), { code: 'ENOENT' });
    }),
    assertWorkspaceFileExists: vi.fn(async () => {
        throw new Error('File does not exist.');
    }),
}));

import { compactContext, compactModelMessages, fallbackCompaction } from './context-compactor';
import { buildEffectiveMessages } from './compaction-view';
import {
    compactionArchiveRoot,
    localCompactionArchivePath,
    MAX_ARCHIVE_VALUE_CHARS,
    MAX_RENDERED_ARCHIVE_REFS,
    parseArchiveRefs,
    renderArchiveBlock,
    renderCompactionArchive,
    withArchiveBlock,
} from './compaction-archive';
import { readTool } from './tools/read';
import { runWithWorkspace } from './tools/utils';

const streamTextMock = vi.mocked(streamText);
const mockSummary = (text: string) =>
    ({ text: Promise.resolve(text), finishReason: Promise.resolve('stop'), consumeStream: async () => {} }) as unknown as ReturnType<typeof streamText>;
const mockSummaryFailure = (error: Error) => ({ text: Promise.reject(error), consumeStream: async () => {} }) as unknown as ReturnType<typeof streamText>;

const user = (id: string, text: string): UIMessage => ({ id, role: 'user', parts: [{ type: 'text', text }] });
const assistant = (id: string, text: string): UIMessage => ({ id, role: 'assistant', parts: [{ type: 'text', text }] });

// A tool output far beyond the summarizer's 8,000-char clip, with a unique tail.
const HUGE_OUTPUT = `${'build log line\n'.repeat(5_000)}FATAL: ld: symbol _alma_needle not found`;
const toolTurn = (id: string): UIMessage =>
    ({
        id,
        role: 'assistant',
        parts: [
            { type: 'step-start' },
            { type: 'tool-Bash', toolCallId: 'call-1', state: 'output-available', input: { command: 'make -j8' }, output: { stdout: HUGE_OUTPUT } },
            { type: 'text', text: 'The build failed.' },
        ],
    }) as unknown as UIMessage;

function conversation(prefix: string): UIMessage[] {
    return [
        user(`${prefix}u1`, `${prefix} first ask: build /Users/me/proj`),
        toolTurn(`${prefix}a1`),
        user(`${prefix}u2`, `${prefix} second ask`),
        assistant(`${prefix}a2`, 'second answer'),
        user(`${prefix}u3`, `${prefix} third ask`),
        assistant(`${prefix}a3`, 'third answer'),
    ];
}

const options = { targetTokenLimit: 200_000, keepRecentMessages: 1, model: {} as never, archiveThreadId: 'thread-abc' };

describe('compaction archive', () => {
    beforeEach(() => {
        fs.rmSync(home, { recursive: true, force: true });
        streamTextMock.mockReset();
        streamTextMock.mockImplementation(() => mockSummary('<analysis>x</analysis>\n## Conversation Summary\nBuilt the project.'));
    });
    afterAll(() => fs.rmSync(home, { recursive: true, force: true }));

    it('dumps the folded messages in full and points at the file from the summary block', async () => {
        const result = await compactContext(conversation('A'), '', options);
        expect(result.success).toBe(true);
        expect(result.compactedMessageIds).toEqual(['Au1', 'Aa1', 'Au2', 'Aa2']);

        const refs = parseArchiveRefs(result.summary);
        expect(refs).toHaveLength(1);
        expect(refs[0].messageCount).toBe(4);
        expect(path.dirname(refs[0].path)).toBe(path.join(os.homedir(), '.config', 'astra-app', 'compaction-archive', 'thread-abc'));
        expect(path.basename(refs[0].path)).toMatch(/^0001-.*\.md$/);

        const dump = fs.readFileSync(refs[0].path, 'utf8');
        // Full, unclipped tool output (the summarizer only saw 8,000 chars of it).
        expect(dump).toContain(HUGE_OUTPUT);
        expect(dump).toContain('make -j8');
        expect(dump).toContain('id `Aa1`');
        expect(dump).toContain('A first ask: build /Users/me/proj');
        expect(dump).not.toContain('A third ask'); // kept live, not archived

        // The summarizer never saw the archive block; the stored summary + its wire form carry it.
        const prompt = String(streamTextMock.mock.calls[0][0].prompt);
        expect(prompt).not.toContain('compaction_archives');
        expect(result.summary).not.toContain('<analysis>');
        const carrier = buildEffectiveMessages([
            { id: 'ind', message: assistant('ind', 'divider'), metadata: { isCompactionIndicator: true, compactionSummary: result.summary } },
        ])[0];
        const text = (carrier.parts[0] as { text: string }).text;
        expect(text).toMatch(/^<context_from_earlier_conversation>/);
        expect(text).toContain(refs[0].path);
        expect(text).toMatch(/grep these files or Read them with offset\/limit/);
    });

    it('keeps the first archive path when the thread is compacted again', async () => {
        const first = await compactContext(conversation('A'), '', options);
        const firstPath = parseArchiveRefs(first.summary)[0].path;

        // Second round: the stored view, as the server rebuilds it, plus new activity.
        const effective = buildEffectiveMessages([
            { id: 'ind1', message: assistant('ind1', 'divider'), metadata: { isCompactionIndicator: true, compactionSummary: first.summary } },
            { id: 'Au3', message: user('Au3', 'A third ask') },
            { id: 'Aa3', message: assistant('Aa3', 'third answer') },
            ...conversation('B').map(m => ({ id: m.id, message: m })),
        ]);
        streamTextMock.mockImplementation(() => mockSummary('## Conversation Summary\nMerged.'));
        const second = await compactContext(effective, '', options);
        expect(second.success).toBe(true);

        const refs = parseArchiveRefs(second.summary);
        expect(refs.map(r => r.path)).toEqual([firstPath, expect.stringMatching(/0002-.*\.md$/)]);
        // Exactly one block, and the merge request's previous summary had it stripped.
        expect(second.summary.match(/<compaction_archives>/g)).toHaveLength(1);
        expect(String(streamTextMock.mock.calls[0][0].prompt)).not.toContain(firstPath);
        // The new archive names its predecessor too.
        expect(fs.readFileSync(refs[1].path, 'utf8')).toContain(firstPath);

        // And a third time through the mid-turn ModelMessage path.
        const model: ModelMessage[] = [
            { role: 'user', content: `<context_summary>\n${second.summary}\n</context_summary>` },
            { role: 'user', content: 'C ask' },
            { role: 'assistant', content: [{ type: 'tool-call', toolCallId: 'c1', toolName: 'Bash', input: { command: 'ls' } }] },
            { role: 'tool', content: [{ type: 'tool-result', toolCallId: 'c1', toolName: 'Bash', output: { type: 'text', value: HUGE_OUTPUT } }] },
            { role: 'user', content: 'C next ask' },
            { role: 'assistant', content: 'ok' },
        ];
        const third = await compactModelMessages(model, '', options);
        const thirdRefs = parseArchiveRefs(third!.summary);
        expect(thirdRefs.map(r => r.path)).toEqual([firstPath, refs[1].path, expect.stringMatching(/0003-.*\.md$/)]);
        expect(fs.readFileSync(thirdRefs[2].path, 'utf8')).toContain(HUGE_OUTPUT);
        expect(String(third!.messages[0].content)).toContain(thirdRefs[2].path);
    });

    it('still compacts when the archive cannot be written', async () => {
        const warn = vi.spyOn(console, 'warn').mockImplementation(() => {});
        // A plain file where the archive directory should be: mkdir fails.
        fs.mkdirSync(path.dirname(compactionArchiveRoot()), { recursive: true });
        fs.writeFileSync(compactionArchiveRoot(), 'not a directory');

        const result = await compactContext(conversation('A'), '', options);
        expect(result.success).toBe(true);
        expect(result.compactedMessageCount).toBe(4);
        expect(result.summary).toContain('Built the project.');
        expect(result.summary).not.toContain('compaction_archives');
        expect(warn.mock.calls.some(c => String(c[0]).includes('[CompactionArchive]'))).toBe(true);
        warn.mockRestore();
    });

    it('archives when the summarizer fails (mid-turn safety fallback and truncation fallback)', async () => {
        vi.spyOn(console, 'error').mockImplementation(() => {});
        streamTextMock.mockImplementation(() => mockSummaryFailure(new Error('upstream 500')));
        const model: ModelMessage[] = [
            { role: 'user', content: 'old ask' },
            { role: 'assistant', content: `old answer ${'detail '.repeat(4_000)}` },
            { role: 'user', content: 'new ask' },
            { role: 'assistant', content: 'new answer' },
        ];
        const mid = await compactModelMessages(model, '', { ...options, targetTokenLimit: 100_000 });
        expect(mid?.summary).toContain('Automatic AI summarization failed');
        expect(parseArchiveRefs(mid!.summary)).toHaveLength(1);

        const truncated = fallbackCompaction(conversation('A'), '', 1, 'thread-abc');
        const refs = parseArchiveRefs(truncated.summary);
        expect(refs).toHaveLength(1);
        expect(fs.readFileSync(refs[0].path, 'utf8')).toContain(HUGE_OUTPUT);
        expect((truncated.compactedMessages[0].parts[0] as { text: string }).text).toContain(refs[0].path);
        vi.mocked(console.error).mockRestore();
    });

    it('marks values cut by the per-value cap instead of dropping them silently', () => {
        const big = 'x'.repeat(MAX_ARCHIVE_VALUE_CHARS + 10);
        const { text, truncated } = renderCompactionArchive([user('u', big)], { threadId: 't', seq: 1, createdAt: new Date(0), previous: [] });
        expect(truncated).toBe(true);
        expect(text).toContain('ARCHIVE TRUNCATED: 10 more chars of this text were not archived');
        expect(text).toContain('parts of this archive were cut by size caps');
    });

    it('Read opens a compaction archive locally even for a remote workspace', async () => {
        const result = await compactContext(conversation('A'), '', options);
        const archivePath = parseArchiveRefs(result.summary)[0].path;
        expect(localCompactionArchivePath(archivePath)).toBe(archivePath);
        expect(localCompactionArchivePath('/etc/passwd')).toBeNull();

        const read = (await runWithWorkspace(
            '/home/remote/project',
            () => readTool.execute!({ file_path: archivePath, offset: 1, limit: 5 }, { toolCallId: 't', messages: [] } as never),
            'ssh-host'
        )) as { content?: string };
        expect(JSON.stringify(read)).toContain('Compaction archive #1');
    });

    it('caps rendered archive refs to the latest MAX_RENDERED_ARCHIVE_REFS entries', () => {
        const makeRef = (n: number) => ({ path: `/tmp/archives/thread-1/${String(n).padStart(4, '0')}-t.md`, messageCount: n + 1 });
        const exact = Array.from({ length: MAX_RENDERED_ARCHIVE_REFS }, (_, i) => makeRef(i + 1));
        const exactBlock = renderArchiveBlock(exact);
        expect(exactBlock).toContain(`(${MAX_RENDERED_ARCHIVE_REFS} files, oldest first; each covers one compaction)`);
        expect(parseArchiveRefs(exactBlock)).toEqual(exact);

        const many = Array.from({ length: MAX_RENDERED_ARCHIVE_REFS + 4 }, (_, i) => makeRef(i + 1));
        const capped = withArchiveBlock('## Active work\n- **Original request:** keep going', many);
        const shown = many.slice(-MAX_RENDERED_ARCHIVE_REFS);
        expect(capped).toContain(
            `showing the latest ${MAX_RENDERED_ARCHIVE_REFS} files, oldest first; earlier archives live in \`/tmp/archives/thread-1\` and are linked from \`${shown[0].path}\``
        );
        expect(capped).not.toContain(many[0].path);
        expect(capped).toContain(`- \`${shown[shown.length - 1].path}\` (${shown[shown.length - 1].messageCount} messages) — latest`);
        expect(capped).toContain(`Start with \`${shown[shown.length - 1].path}\`.`);
        expect(parseArchiveRefs(capped)).toEqual(shown);
    });
});
