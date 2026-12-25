/**
 * The real error of a failed ACP tool call, not "Unknown tool error".
 *
 * acp-ai-provider turns a failed `tool_call_update` into
 * `new Error(formatToolError(rawOutput ?? content))`, and formatToolError only
 * reads an ARRAY of `{type:'content', content:{type:'text'}}` blocks. codex-acp
 * sends `rawOutput: {formatted_output, exit_code}` (an object: "not iterable",
 * the update is lost) or nothing it can read (empty → "Unknown tool error"),
 * so a failing `astra-app herdr follow` showed "Unknown tool error" instead of the
 * stderr that said why (Discord: jplay0647).
 *
 * Before a failed update reaches the provider, its rawOutput is replaced by
 * that one text block, built from whatever the agent did send. Alma's own
 * tool-result bookkeeping keeps the original update.
 */

type Rec = Record<string, unknown>;

const isRec = (v: unknown): v is Rec => typeof v === 'object' && v !== null && !Array.isArray(v);
const str = (v: unknown): string => (typeof v === 'string' ? v : '');

/** Text of ACP content blocks (`{type:'content', content:{type:'text'}}`) or MCP ones (`{type:'text'}`). */
function blocksText(blocks: unknown): string {
    if (!Array.isArray(blocks)) return '';
    const parts: string[] = [];
    for (const b of blocks) {
        if (!isRec(b)) continue;
        if (b.type === 'text') parts.push(str(b.text));
        else if (b.type === 'content' && isRec(b.content) && b.content.type === 'text') parts.push(str(b.content.text));
        else if (b.type === 'diff' && typeof b.path === 'string') parts.push(`(diff of ${b.path})`);
    }
    return parts.filter(Boolean).join('\n').trim();
}

/** The readable part of a rawOutput object (codex's exec / MCP results, Claude Code's tool errors). */
function objectText(o: Rec): string {
    for (const key of ['formatted_output', 'aggregated_output', 'output']) {
        const v = o[key];
        if (typeof v === 'string' && v.trim()) return v.trim();
        if (Array.isArray(v)) {
            const t = blocksText(v);
            if (t) return t;
        }
    }
    const streams = [str(o.stderr).trim(), str(o.stdout).trim()].filter(Boolean);
    if (streams.length) return streams.join('\n');
    const content = blocksText(o.content);
    if (content) return content;
    const err = o.error;
    if (typeof err === 'string' && err.trim()) return err.trim();
    if (isRec(err) && typeof err.message === 'string' && err.message.trim()) return err.message.trim();
    if (typeof o.message === 'string' && o.message.trim()) return o.message.trim();
    return '';
}

function exitCodeOf(o: unknown): number | null {
    if (!isRec(o)) return null;
    const v = o.exit_code ?? o.exitCode;
    return typeof v === 'number' && Number.isFinite(v) ? v : null;
}

/** The failure text for a failed `tool_call_update`, or null when it is not one. */
export function acpToolErrorText(update: unknown): string | null {
    if (!isRec(update) || (update.sessionUpdate !== 'tool_call_update' && update.sessionUpdate !== 'tool_call') || update.status !== 'failed') return null;
    const raw = update.rawOutput;
    let text = '';
    if (typeof raw === 'string') text = raw.trim();
    else if (Array.isArray(raw)) text = blocksText(raw);
    else if (isRec(raw)) text = objectText(raw);
    if (!text) text = blocksText(update.content);
    if (!text && isRec(update._meta)) {
        const out = update._meta.terminal_output;
        if (isRec(out)) text = str(out.data).trim();
    }
    const code = exitCodeOf(raw) ?? (isRec(update._meta) && isRec(update._meta.terminal_exit) ? exitCodeOf(update._meta.terminal_exit) : null);
    const exit = code !== null && code !== 0 ? `exit code ${code}` : '';
    if (!text) return exit ? `Command failed (${exit}) with no output` : 'Tool failed with no output';
    return exit && !text.includes(`exit code ${code}`) && !/exit code:?\s*\d/i.test(text) ? `${text}\n(${exit})` : text;
}

/**
 * The notification the provider should see: a failed tool_call_update whose
 * rawOutput is the readable error as one text block. Anything else is
 * returned unchanged (the same object).
 */
export function withReadableToolError<T extends { update?: unknown }>(notification: T): T {
    const text = acpToolErrorText(notification?.update);
    if (text === null) return notification;
    const update = notification.update as Rec;
    return { ...notification, update: { ...update, rawOutput: [{ type: 'content', content: { type: 'text', text } }] } };
}
