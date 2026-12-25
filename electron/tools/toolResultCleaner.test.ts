import { beforeEach, describe, expect, it, vi } from 'vitest';
import * as overflowStore from './overflowStore';

import {
    cleanToolResult,
    clearToolResultSafetyModeOverrides,
    extractToolResultSafetyDirective,
    getToolResultSafetyMode,
    parseToolResultSafetyMode,
    setToolResultSafetyModeOverride,
} from './toolResultCleaner';

describe('cleanToolResult', () => {
    beforeEach(() => {
        clearToolResultSafetyModeOverrides();
    });

    it('classifies tool result safety modes explicitly', () => {
        expect(getToolResultSafetyMode('Read')).toBe('exact');
        expect(getToolResultSafetyMode('ToolSearch')).toBe('exact');
        expect(getToolResultSafetyMode('Recall')).toBe('exact');
        expect(getToolResultSafetyMode('Skill')).toBe('exact');
        expect(getToolResultSafetyMode('Bash')).toBe('compact');
        expect(getToolResultSafetyMode('WebSearch')).toBe('compact');
        expect(getToolResultSafetyMode('github__search_code')).toBe('compact');
        expect(getToolResultSafetyMode('BrowserScreenshot')).toBe('passthrough');
        expect(getToolResultSafetyMode('plugin--demo--run')).toBe('exact');
    });

    it('parses description directives and allows runtime overrides', () => {
        expect(parseToolResultSafetyMode('compact')).toBe('compact');
        expect(parseToolResultSafetyMode('invalid')).toBeUndefined();

        const directive = extractToolResultSafetyDirective('Search code\n\n[alma-output-safety: exact]');
        expect(directive.mode).toBe('exact');
        expect(directive.text).toBe('Search code');

        setToolResultSafetyModeOverride('plugin--demo--run', 'compact');
        expect(getToolResultSafetyMode('plugin--demo--run')).toBe('compact');

        clearToolResultSafetyModeOverrides();
        expect(getToolResultSafetyMode('plugin--demo--run')).toBe('exact');
    });

    it('compacts bash stdout and stderr while preserving execution metadata', () => {
        // No archive, so the marker carries the rerun hint rather than a path.
        vi.spyOn(overflowStore, 'spillOverflow').mockReturnValue(null);
        const result = cleanToolResult('Bash', {
            stdout: `\u001b[31m${'line\n'.repeat(3_000)}`,
            stderr: 'error\n'.repeat(1_500),
            exitCode: 1,
            timedOut: false,
        }) as {
            stdout: string;
            stderr: string;
            exitCode: number;
            timedOut: boolean;
        };

        expect(result.exitCode).toBe(1);
        expect(result.timedOut).toBe(false);
        expect(result.stdout).not.toContain('\u001b[31m');
        expect(result.stdout).toContain('alma compacted');
        expect(result.stderr).toContain('BashOutput filter');
        expect(result.stdout.length).toBeLessThan(12_200);
        expect(result.stderr.length).toBeLessThan(6_200);
        vi.restoreAllMocks();
    });

    // Field report: a successful command printed 71 lines / 2,388 bytes and came
    // back as a tail plus "INCOMPLETE MODEL-VISIBLE OUTPUT" with
    // stdoutComplete=false — the Bash limit was 1,500 characters per stream.
    it('delivers an ordinary command output whole, with its complete receipt intact', () => {
        const stdout = Array.from({ length: 71 }, (_, i) => `drwxr-xr-x  5 user staff  160 Nov  9 15:01 entry-${String(i).padStart(2, '0')}`).join('\n');
        expect(stdout.length).toBeGreaterThan(2_300);
        const source = { stdout, stderr: '', stdoutComplete: true, stderrComplete: true, exitCode: 0, durationMs: 40, timedOut: false, cwd: '/w', background: false };
        expect(cleanToolResult('Bash', source)).toEqual(source);
        expect(cleanToolResult('BashOutput', { stdout, stderr: '' })).toEqual({ stdout, stderr: '' });
    });

    it('does not squeeze streams that each fit just because together they are long', () => {
        const stdout = 'out line of moderate length\n'.repeat(300);
        const stderr = 'warn: something noteworthy here\n'.repeat(150);
        const source = { stdout, stderr, stdoutComplete: true, stderrComplete: true, exitCode: 0 };
        expect(cleanToolResult('Bash', source)).toEqual(source);
    });

    it('leaves Read output untouched so edit workflows keep exact source text', () => {
        const input = {
            content: Array.from({ length: 600 }, (_, index) => `const line${index} = ${index};`).join('\n'),
        };

        const result = cleanToolResult('Read', input);

        expect(result).toEqual(input);
    });

    it.each([true, false])('never turns a retained source EOF into complete-read coverage (archive=%s)', archived => {
        const spill = vi.spyOn(overflowStore, 'spillOverflow').mockReturnValue(archived ? { path: '/tmp/self-fixture.log', lines: 201, bytes: 9000 } : null);
        try {
            const original = 'self-fixture source line\n'.repeat(1_000) + 'END OF MESSAGE PAGES';
            const result = cleanToolResult('Bash', { stdout: original, exitCode: 0 }) as { stdout: string; exitCode: number };
            expect(result.exitCode).toBe(0);
            expect(result.stdout).toContain('END OF MESSAGE PAGES');
            expect(result.stdout).toContain('INCOMPLETE MODEL-VISIBLE OUTPUT');
            if (archived) {
                expect(result.stdout).toContain('source EOF/page counts are NOT read coverage');
                expect(result.stdout).toContain('grep/sed only establishes excerpt coverage');
                expect(result.stdout).toContain('/tmp/self-fixture.log');
            } else {
                expect(result.stdout).toContain('no complete-read claim');
            }
            // The recovery path remains exact; safety is not implemented by
            // silently clipping the next Read output again.
            expect(cleanToolResult('Read', { content: original })).toEqual({ content: original });
        } finally {
            spill.mockRestore();
        }
    });

    it.each(['Bash', 'BashOutput', 'BrowserEval'])('updates existing stream receipts after final compaction, including nested output (%s)', toolName => {
        const spill = vi.spyOn(overflowStore, 'spillOverflow').mockReturnValue(null);
        try {
            const streams = {
                stdout: 'self fixture original\n'.repeat(1_000),
                stderr: 'self fixture error\n'.repeat(1_000),
                stdoutComplete: true,
                stderrComplete: true,
                stdoutTruncated: false,
                stderrTruncated: false,
                exitCode: 0,
            };
            const result = cleanToolResult(toolName, { result: streams }) as { result: typeof streams };
            expect(result.result).toMatchObject({ stdoutComplete: false, stderrComplete: false, stdoutTruncated: true, stderrTruncated: true, exitCode: 0 });
            expect(result.result.stdout.length).toBeLessThan(streams.stdout.length);
            expect(result.result.stderr.length).toBeLessThan(streams.stderr.length);
        } finally {
            spill.mockRestore();
        }
    });

    it('does not invent stream flags or mark newline/ANSI normalization as clipping, and never repairs an already-incomplete receipt', () => {
        const source = { stdout: '\u001b[31mshort\r\noutput', stderr: '', stdoutComplete: false, stderrTruncated: true };
        expect(cleanToolResult('Bash', source)).toEqual({ ...source, stdout: 'short\noutput' });
        expect(cleanToolResult('Bash', { stdout: 'short', stderr: '' })).toEqual({ stdout: 'short', stderr: '' });
    });

    it('reduces large web search payloads without dropping result structure', () => {
        const input = {
            query: 'alma rtk',
            results: Array.from({ length: 6 }, (_, index) => ({
                title: `Result ${index}`,
                url: `https://example.com/${index}`,
                snippet: 'snippet '.repeat(80),
                summary: 'summary '.repeat(80),
                markdown: `# Title ${index}\n` + 'body '.repeat(500),
            })),
        };

        const cleaned = cleanToolResult('WebSearch', input) as typeof input;

        expect(cleaned.query).toBe(input.query);
        expect(cleaned.results).toHaveLength(input.results.length);
        expect(cleaned.results[0].title).toBe(input.results[0].title);
        expect(cleaned.results[0].url).toBe(input.results[0].url);
        expect(cleaned.results[0].markdown?.length).toBeLessThan(700);
        expect(cleaned.results[0].markdown).toContain('alma compacted');
        expect(JSON.stringify(cleaned).length).toBeLessThan(JSON.stringify(input).length);
    });

    it('preserves binary screenshot payloads', () => {
        const input = {
            success: true,
            image_base64: 'a'.repeat(10_000),
            width: 1200,
            height: 800,
        };

        const cleaned = cleanToolResult('BrowserScreenshot', input);

        expect(cleaned).toEqual(input);
    });

    it("leaves a `file` content block's tagged base64 untouched", () => {
        // The current AI SDK part shape nests the payload one level down. It was
        // missing from the binary-block guard, so a long payload was walked and
        // compacted like ordinary text -- and a rewritten base64 wedges the
        // thread on every later turn (P0 0c1678ef).
        const payload = 'a'.repeat(200_000);
        const input = {
            content: [
                { type: 'text', text: 'here you go' },
                { type: 'file', mediaType: 'image/png', data: { type: 'data', data: payload } },
            ],
        };

        const cleaned = cleanToolResult('some__mcp_tool', input) as typeof input;

        expect(cleaned.content[1]).toEqual(input.content[1]);
    });

    it('still protects payloads stored in the deprecated flat shapes', () => {
        // Old rows keep the old shape and are replayed on every later turn.
        const payload = 'b'.repeat(200_000);
        const input = {
            content: [
                { type: 'image-data', mediaType: 'image/png', data: payload },
                { type: 'file-data', mediaType: 'audio/wav', data: payload },
            ],
        };

        const cleaned = cleanToolResult('some__mcp_tool', input) as typeof input;

        expect(cleaned).toEqual(input);
    });

    it('applies default compaction to long MCP string results', () => {
        const cleaned = cleanToolResult('github__search_code', 'result '.repeat(600)) as string;

        expect(typeof cleaned).toBe('string');
        expect(cleaned.length).toBeLessThan(1_200);
        expect(cleaned).toContain('alma compacted');
    });

    it('caps a runaway run_script stdout instead of sending megabytes to the model', () => {
        // User report: a 2.6M-char single-line stdout reached the model verbatim
        // (~800k context tokens in one turn) because run_script defaulted to
        // 'exact'. It must now truncate with a spill marker, generously but hard.
        const huge = 'x'.repeat(2_600_000);
        const cleaned = cleanToolResult('run_script', { success: true, stdout: huge, exitCode: 0 }) as { stdout: string };

        expect(cleaned.stdout.length).toBeLessThan(20_000);
        expect(cleaned.stdout).toContain('alma compacted');
    });

    it('keeps a normal run_script stdout intact', () => {
        const stdout = 'final answer: 42\n' + 'line\n'.repeat(50);
        const cleaned = cleanToolResult('run_script', { success: true, stdout, exitCode: 0 }) as { stdout: string };

        expect(cleaned.stdout).toContain('final answer: 42');
        expect(cleaned.stdout).not.toContain('alma compacted');
    });

    it('leaves exact structured tool outputs untouched', () => {
        const input = {
            query: 'search tools',
            found: 2,
            tools: [
                { id: 'Read', name: 'Read', type: 'builtin' },
                { id: 'Edit', name: 'Edit', type: 'builtin' },
            ],
            reasoning: 'Need exact tool ids for dynamic activation.',
        };

        const result = cleanToolResult('ToolSearch', input);

        expect(result).toEqual(input);
    });

    it('drops an MCP structuredContent that a text part already echoes (Discord: Wakkana)', () => {
        const echoed = { content: [{ type: 'text', text: '{"b":[1,2],"a":"x"}' }], structuredContent: { a: 'x', b: [1, 2] } };
        expect(cleanToolResult('srv__echo', echoed)).toEqual({ content: echoed.content });
        const prose = { content: [{ type: 'text', text: '2 results' }], structuredContent: { a: 'x' } };
        expect(cleanToolResult('srv__echo', prose)).toEqual(prose);
    });

    it('keeps the whole spill marker when the scaled budget is shorter than it (Discord: Wakkana)', () => {
        const spill = vi.spyOn(overflowStore, 'spillOverflow').mockImplementation(({ content }) => ({ path: `/home/u/.config/astra-app/tool-overflow/srv__echo-text-${content[0]}abcdef.txt`, lines: 1, bytes: content.length }));
        try {
            const content = Array.from({ length: 8 }, (_, i) => ({ type: 'text', text: String.fromCharCode(97 + i).repeat(2500) }));
            const out = JSON.stringify(cleanToolResult('srv__echo', { content }));
            for (let i = 0; i < 8; i++) {
                expect(out).toContain(`srv__echo-text-${String.fromCharCode(97 + i)}abcdef.txt. For full coverage`);
            }
        } finally {
            spill.mockRestore();
        }
    });
});
