/**
 * A failed ACP tool call shows its real error, not "Unknown tool error"
 * (Discord: jplay0647, codex-acp).
 */
import { describe, expect, it } from 'vitest';
import { acpToolErrorText, withReadableToolError } from './acp-tool-error';

const failed = (extra: Record<string, unknown>) => ({ sessionUpdate: 'tool_call_update', toolCallId: 'call_1', status: 'failed', ...extra });

describe('acpToolErrorText', () => {
    it("codex-acp's exec failure: formatted_output and the exit code", () => {
        const update = failed({
            rawOutput: { formatted_output: "Error: only the personal agent's conversations follow herdr chats (not_followed)\n", exit_code: 1 },
            _meta: { terminal_exit: { exit_code: 1 } },
        });
        expect(acpToolErrorText(update)).toBe("Error: only the personal agent's conversations follow herdr chats (not_followed)\n(exit code 1)");
    });

    it('stderr and stdout when there is no formatted output', () => {
        expect(acpToolErrorText(failed({ rawOutput: { stderr: 'boom', stdout: 'partial', exit_code: 2 } }))).toBe('boom\npartial\n(exit code 2)');
    });

    it('the terminal output codex streams in _meta', () => {
        const update = failed({ rawOutput: null, _meta: { terminal_output: { data: 'zsh: command not found: almaa\n' }, terminal_exit: { exit_code: 127 } } });
        expect(acpToolErrorText(update)).toBe('zsh: command not found: almaa\n(exit code 127)');
    });

    it('content blocks, as Claude Code sends them', () => {
        const update = failed({ content: [{ type: 'content', content: { type: 'text', text: 'Permission denied' } }] });
        expect(acpToolErrorText(update)).toBe('Permission denied');
    });

    it('error objects and strings', () => {
        expect(acpToolErrorText(failed({ rawOutput: { error: { message: 'MCP server gone' } } }))).toBe('MCP server gone');
        expect(acpToolErrorText(failed({ rawOutput: 'plain failure' }))).toBe('plain failure');
    });

    it('nothing at all is still not "Unknown tool error"', () => {
        expect(acpToolErrorText(failed({ rawOutput: { exit_code: 3 } }))).toBe('Command failed (exit code 3) with no output');
        expect(acpToolErrorText(failed({}))).toBe('Tool failed with no output');
    });

    it('does not repeat an exit code the text already gives', () => {
        expect(acpToolErrorText(failed({ rawOutput: { formatted_output: 'Exit code: 1\nWall time: 0.1s\nOutput:\nnope', exit_code: 1 } }))).toBe(
            'Exit code: 1\nWall time: 0.1s\nOutput:\nnope'
        );
    });

    it('is null for anything but a failed tool_call_update', () => {
        expect(acpToolErrorText({ sessionUpdate: 'tool_call_update', status: 'completed', rawOutput: {} })).toBeNull();
        expect(acpToolErrorText({ sessionUpdate: 'agent_message_chunk' })).toBeNull();
        expect(acpToolErrorText(undefined)).toBeNull();
    });
});

describe('withReadableToolError', () => {
    it('gives the provider one text block it can read; the rest is kept', () => {
        const notification = { sessionId: 's', update: failed({ rawOutput: { formatted_output: 'bad', exit_code: 1 }, title: 'astra-app herdr follow' }) };
        const out = withReadableToolError(notification);
        expect(out.update).toMatchObject({
            toolCallId: 'call_1',
            status: 'failed',
            title: 'astra-app herdr follow',
            rawOutput: [{ type: 'content', content: { type: 'text', text: 'bad\n(exit code 1)' } }],
        });
        // The original is untouched (Alma's own tool-result bookkeeping reads it).
        expect((notification.update as { rawOutput?: unknown }).rawOutput).toEqual({ formatted_output: 'bad', exit_code: 1 });
    });

    it('returns anything else as the same object', () => {
        const n = { sessionId: 's', update: { sessionUpdate: 'tool_call_update', status: 'completed', rawOutput: { formatted_output: 'ok' } } };
        expect(withReadableToolError(n)).toBe(n);
    });

    it('extracts failure text from an initial failed tool_call packet (Discord: wankeycheng)', () => {
        const n = { sessionId: 's', update: { sessionUpdate: 'tool_call', toolCallId: 'c1', status: 'failed', rawOutput: { formatted_output: 'boom', exit_code: 2 } } };
        expect(acpToolErrorText(n.update)).toBe('boom\n(exit code 2)');
        expect(withReadableToolError(n).update).toMatchObject({
            sessionUpdate: 'tool_call',
            status: 'failed',
            rawOutput: [{ type: 'content', content: { type: 'text', text: 'boom\n(exit code 2)' } }],
        });
    });
});
