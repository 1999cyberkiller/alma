import { spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import type {
    JSONValue,
    LanguageModelV3,
    LanguageModelV3CallOptions,
    LanguageModelV3Content,
    LanguageModelV3FinishReason,
    LanguageModelV3Prompt,
    LanguageModelV3StreamPart,
    LanguageModelV3Usage,
    SharedV3Warning,
} from '@ai-sdk/provider';
import { MCP_SERVER_NAME, writeMcpBridgeScript } from './claude-mcp-bridge';
import { sniffImageMediaTypeFromBase64 } from './image-utils';
import { unwrapFilePartData } from './file-part-data';

/**
 * Claude Subscription provider backed by the local `claude` CLI binary, driven
 * via `claude -p --output-format stream-json` over PIPES.
 *
 * Why a CLI driver instead of HTTP: as of 2026-04-04 Anthropic deployed
 * client-identity checks that reject any request not coming from the genuine
 * Claude Code binary, billing HTTP "cloaking" proxies against the pay-as-you-go
 * bucket ("You're out of extra usage"). Driving the real binary is the only path
 * that bills against a Claude plan at all.
 *
 * Why pipes (child_process) and not a PTY: `claude -p --input-format stream-json`
 * REQUIRES piped stdin — under a TTY it errors, and the PTY line discipline
 * echoes stdin back into stdout, corrupting the JSONL stream. An earlier
 * iteration drove the INTERACTIVE TUI in a PTY (scraping the Ink render) to keep
 * billing on the main Pro/Max quota — from 2026-06-15 `-p` draws a separate
 * "dedicated monthly credit for programmatic usage" instead. That trade-off was
 * reverted by user choice: the TUI scrape was too fragile in practice, while `-p`
 * gives true token streaming (`--include-partial-messages`), raw markdown text,
 * native multimodal content blocks, live structured tool events, and fast startup.
 *
 * Tool calling: the caller's function tools are exposed as a stdio MCP server
 * (see claude-mcp-bridge.ts) wired via `--mcp-config`. claude invokes them
 * natively (`mcp__alma__<tool>`) and runs the whole tool loop inside one `-p`
 * run; the bridge proxies `tools/call` to Alma's loopback POST /api/tools/invoke.
 * The stream-json output reports each `tool_use` (assistant event) and
 * `tool_result` (user event) LIVE, which we translate into V3 `tool-call`
 * (providerExecuted: true — the AI SDK must NOT re-execute) and `tool-result`
 * parts interleaved with the streamed text.
 *
 * The CLI is otherwise run fully isolated (no user settings/hooks, built-in
 * tools disabled, a replaced system prompt, a throwaway cwd) so it behaves as a
 * conversational model and never inherits the user's project CLAUDE.md or skills.
 */

const PROVIDER = 'claude-subscription';

/**
 * Liveness keepalive. Unlike the HTTP providers, this provider drives a `claude -p`
 * SUBPROCESS and never flows through network.ts's fetch wrapper, so it never calls
 * that layer's `setOnSSEActivity` keepalive. Without an equivalent signal, the
 * server's 60s inactivity timer (which only resets when the AI SDK yields a visible
 * UIMessage part) counts down unguarded during windows when `claude` is alive and
 * streaming raw stdout but not producing a visible part — slow time-to-first-token
 * (subprocess boot + MCP init + extended thinking), Anthropic `ping` stream-events,
 * or partial deltas that map to no UI part. That spuriously aborts healthy turns
 * (observed: 0 steps / 0 tokens / ~98s, then abort). server.ts registers a callback
 * here so ANY raw output from a live subprocess resets that timer; a genuinely hung
 * subprocess (zero stdout for the timeout, e.g. blocked on an auth prompt) is still
 * caught. Mirrors network.ts `_onSSEActivity` exactly.
 */
let _onCliActivity: (() => void) | null = null;
export function setOnClaudeCliActivity(cb: (() => void) | null): void {
    _onCliActivity = cb;
}

/**
 * Minimal default system prompt. We ALWAYS pass `--system-prompt` because that
 * REPLACES the CLI's heavyweight default Claude Code persona (agentic tooling,
 * memory, skills framing). Without it an empty system prompt falls back to that
 * default, which both changes behaviour and balloons the input token count.
 */
const DEFAULT_SYSTEM_PROMPT = 'You are Claude, a helpful AI assistant.';

/** Locate the `claude` binary. Inlined (not imported from agentExecutor) to avoid a circular import via ai-model. */
export function findClaudeBinary(): string | null {
    const candidates = [
        path.join(os.homedir(), '.local/bin/claude'),
        '/usr/local/bin/claude',
        '/opt/homebrew/bin/claude',
        path.join(os.homedir(), '.local/share/mise/installs/node/22.22.0/bin/claude'),
    ];
    for (const c of candidates) {
        try {
            if (fs.existsSync(c)) return c;
        } catch {
            /* skip */
        }
    }
    for (const directory of (process.env.PATH || '').split(path.delimiter).filter(Boolean)) {
        const candidate = path.join(directory, process.platform === 'win32' ? 'claude.exe' : 'claude');
        if (fs.existsSync(candidate)) return candidate;
    }
    return null;
}

/** Augment PATH so the spawned `claude` (and its node runtime) resolve under a stripped GUI Electron environment. */
function buildEnv(): NodeJS.ProcessEnv {
    const extraDirs = [
        path.join(os.homedir(), '.local', 'bin'),
        '/usr/local/bin',
        '/opt/homebrew/bin',
        '/opt/homebrew/sbin',
        path.join(os.homedir(), '.bun', 'bin'),
        path.join(os.homedir(), '.cargo', 'bin'),
    ];
    const current = process.env.PATH || '';
    const toAdd = extraDirs.filter(d => !current.split(path.delimiter).includes(d));
    return {
        ...process.env,
        PATH: toAdd.length ? `${toAdd.join(path.delimiter)}${path.delimiter}${current}` : current,
    };
}

/** Anthropic Messages content block (the shape the CLI's stream-json input accepts). */
type ContentBlock =
    | { type: 'text'; text: string }
    | { type: 'image'; source: { type: 'base64'; media_type: string; data: string } | { type: 'url'; url: string } }
    | { type: 'document'; source: { type: 'base64'; media_type: string; data: string } | { type: 'url'; url: string } };

interface RenderedPrompt {
    system: string;
    content: ContentBlock[];
    warnings: SharedV3Warning[];
}

/** Convert an AI SDK file part's data into a base64 or URL content-block source. */
function fileToBlock(part: { data: unknown; mediaType: string; filename?: string }, warnings: SharedV3Warning[]): ContentBlock | null {
    const mediaType = part.mediaType || '';
    const isImage = mediaType.startsWith('image/');
    const isPdf = mediaType === 'application/pdf';
    if (!isImage && !isPdf) {
        // text-like files are inlined as text upstream (processFilePartsToText); anything
        // else (audio, archives, …) cannot be embedded for a text/vision chat model.
        warnings.push({
            type: 'unsupported',
            feature: 'attachment',
            details: `Attachment ${part.filename ? `"${part.filename}" ` : ''}(${mediaType || 'unknown type'}) is not supported and was skipped.`,
        });
        return null;
    }

    let source: { type: 'base64'; media_type: string; data: string } | { type: 'url'; url: string } | null = null;
    let data: unknown;
    try {
        data = unwrapFilePartData(part.data);
    } catch {
        // Unknown data shape — fall through to the "could not read" warning below.
        data = undefined;
    }
    if (data instanceof URL) {
        source = { type: 'url', url: data.toString() };
    } else if (typeof data === 'string') {
        if (data.startsWith('data:')) {
            const comma = data.indexOf(',');
            const header = data.slice(0, comma);
            const b64 = data.slice(comma + 1);
            const mt = header.slice(5, header.indexOf(';') >= 0 ? header.indexOf(';') : header.length) || mediaType;
            source = { type: 'base64', media_type: mt, data: b64 };
        } else if (/^https?:\/\//i.test(data)) {
            source = { type: 'url', url: data };
        } else {
            // assume already base64-encoded
            source = { type: 'base64', media_type: mediaType, data };
        }
    } else if (data instanceof Uint8Array) {
        source = { type: 'base64', media_type: mediaType, data: Buffer.from(data).toString('base64') };
    }

    if (!source) {
        warnings.push({
            type: 'unsupported',
            feature: 'attachment',
            details: `Could not read attachment data (${mediaType}); it was skipped.`,
        });
        return null;
    }

    // The declared media type comes from a file extension / data-URL header and
    // is not guaranteed to match the actual bytes. Anthropic sniffs the bytes
    // and rejects a mismatch ("specified image/png but appears to be
    // image/jpeg"), so sniff the magic bytes and correct the label ourselves.
    if (isImage && source.type === 'base64') {
        const sniffed = sniffImageMediaTypeFromBase64(source.data);
        if (sniffed && sniffed !== source.media_type) {
            source.media_type = sniffed;
        }
    }

    return isImage ? { type: 'image', source } : { type: 'document', source };
}

/**
 * Render the AI SDK prompt into the single-message form the CLI expects.
 *
 * `claude -p --input-format stream-json` treats EACH `user` line as a new turn
 * (making one API call per line) and ignores replayed `assistant` lines, so the
 * full conversation history is flattened into ONE user message whose `content`
 * is an ordered array of text + image/document blocks (verified to use exactly
 * one API call while preserving context). System blocks go to `--system-prompt`.
 */
function renderPrompt(prompt: LanguageModelV3Prompt): RenderedPrompt {
    const systemParts: string[] = [];
    const warnings: SharedV3Warning[] = [];

    const conv = prompt.filter(m => m.role !== 'system');
    for (const m of prompt) {
        if (m.role === 'system' && m.content) systemParts.push(m.content);
    }
    const multiTurn = conv.length > 1;

    const blocks: ContentBlock[] = [];
    let textAccum = '';
    const pushText = (s: string) => {
        textAccum += s;
    };
    const flushText = () => {
        if (textAccum) {
            blocks.push({ type: 'text', text: textAccum });
            textAccum = '';
        }
    };

    let firstTurn = true;
    for (const msg of conv) {
        const label = msg.role === 'assistant' ? 'Assistant' : 'Human';
        if (multiTurn) {
            if (!firstTurn) pushText('\n\n');
            pushText(`${label}: `);
        }
        firstTurn = false;

        if (msg.role === 'tool') {
            const text = msg.content
                .filter(p => p.type === 'tool-result')
                .map(p => {
                    const output = p.output as { type?: string; value?: unknown } | undefined;
                    const value = output && typeof output === 'object' && 'value' in output ? output.value : output;
                    return typeof value === 'string' ? value : JSON.stringify(value);
                })
                .join('\n');
            pushText(`[tool result] ${text}`);
            continue;
        }

        for (const part of msg.content) {
            if (part.type === 'text' && typeof part.text === 'string') {
                pushText(part.text);
            } else if (part.type === 'reasoning' && typeof part.text === 'string') {
                pushText(part.text);
            } else if (part.type === 'file') {
                const block = fileToBlock(part, warnings);
                if (block) {
                    flushText();
                    blocks.push(block);
                }
            }
            // assistant tool-call parts carry no user-visible content — skip
        }
    }
    flushText();

    if (blocks.length === 0) blocks.push({ type: 'text', text: '' });

    return { system: systemParts.join('\n\n'), content: blocks, warnings };
}

function mapFinishReason(stopReason: string | null | undefined, subtype?: string): LanguageModelV3FinishReason {
    let unified: LanguageModelV3FinishReason['unified'];
    if (subtype && subtype.startsWith('error')) {
        unified = subtype.includes('max_turns') ? 'length' : 'error';
    } else {
        switch (stopReason) {
            case 'max_tokens':
                unified = 'length';
                break;
            case 'tool_use':
                unified = 'tool-calls';
                break;
            case 'refusal':
                unified = 'content-filter';
                break;
            case 'end_turn':
            case 'stop_sequence':
            default:
                unified = 'stop';
                break;
        }
    }
    return { unified, raw: stopReason ?? subtype ?? undefined };
}

interface ClaudeUsage {
    input_tokens?: number;
    output_tokens?: number;
    cache_read_input_tokens?: number;
    cache_creation_input_tokens?: number;
}

function mapUsage(u: ClaudeUsage | undefined): LanguageModelV3Usage {
    const noCache = u?.input_tokens ?? 0;
    const cacheRead = u?.cache_read_input_tokens ?? 0;
    const cacheWrite = u?.cache_creation_input_tokens ?? 0;
    const output = u?.output_tokens ?? 0;
    return {
        inputTokens: { total: noCache + cacheRead + cacheWrite, noCache, cacheRead, cacheWrite },
        outputTokens: { total: output, text: output, reasoning: undefined },
    };
}

/** Best-effort: parse a JSON string back to a value, else return the raw string. */
function coerceJson(s: string): JSONValue {
    try {
        return JSON.parse(s) as JSONValue;
    } catch {
        return s;
    }
}

/** Extract a tool_result's payload (string or `[{type:'text',text}]`) into a JSONValue. */
function extractToolResult(content: unknown): NonNullable<JSONValue> {
    if (typeof content === 'string') return content ? (coerceJson(content) ?? content) : '';
    if (Array.isArray(content)) {
        const text = content
            .filter(
                (c): c is { type: string; text: string } =>
                    !!c && (c as { type?: string }).type === 'text' && typeof (c as { text?: unknown }).text === 'string'
            )
            .map(c => c.text)
            .join('');
        const v = coerceJson(text);
        return v ?? '';
    }
    return (content as JSONValue) ?? '';
}

interface ToolBridge {
    scriptPath: string; // the stdio MCP server script (writeMcpBridgeScript)
    toolsFile: string; // JSON file with [{name, description, inputSchema}]
    threadId: string; // loopback execution context
}

/** Build the CLI argv that isolates the run and emits partial-message stream-json. */
function buildArgs(modelId: string, system: string, toolBridge: ToolBridge | null): string[] {
    let mcpConfig = '{"mcpServers":{}}';
    if (toolBridge) {
        // Expose Alma's selected tools as a stdio MCP server. claude calls them
        // natively (`mcp__alma__<tool>`); the bridge proxies to Alma's loopback.
        // Verified: `--tools ''` disables only the BUILT-IN tools, MCP tools still work.
        mcpConfig = JSON.stringify({
            mcpServers: {
                [MCP_SERVER_NAME]: {
                    command: process.execPath,
                    args: [toolBridge.scriptPath],
                    env: {
                        // Run the Electron binary as plain Node so it executes the script.
                        ELECTRON_RUN_AS_NODE: '1',
                        ALMA_API_URL: `http://127.0.0.1:${process.env.ALMA_API_PORT || '24001'}`,
                        ALMA_TOOLS_FILE: toolBridge.toolsFile,
                        ALMA_THREAD_ID: toolBridge.threadId,
                    },
                },
            },
        });
    }
    const args = [
        '-p',
        '--output-format',
        'stream-json',
        '--input-format',
        'stream-json',
        '--include-partial-messages',
        '--verbose',
        '--model',
        modelId,
        // pure chat: disable all of the CLI's agentic built-in tools
        '--tools',
        '',
        // isolation: no user/project settings or hooks, no per-machine prompt sections
        '--strict-mcp-config',
        '--mcp-config',
        mcpConfig,
        '--setting-sources',
        '',
        '--exclude-dynamic-system-prompt-sections',
        // Always replace the default Claude Code persona with our own (or a minimal default).
        '--system-prompt',
        system || DEFAULT_SYSTEM_PROMPT,
    ];
    if (toolBridge) {
        args.push('--allowedTools', `mcp__${MCP_SERVER_NAME}`, '--dangerously-skip-permissions');
    }
    return args;
}

interface ClaudeContentBlock {
    type?: string;
    text?: string;
    thinking?: string;
    // tool_use
    id?: string;
    name?: string;
    input?: unknown;
    // tool_result
    tool_use_id?: string;
    content?: unknown;
    is_error?: boolean;
}

interface ClaudeEvent {
    type: string;
    subtype?: string;
    // result event
    result?: string;
    is_error?: boolean;
    stop_reason?: string | null;
    usage?: ClaudeUsage;
    total_cost_usd?: number;
    // stream_event
    event?: {
        type: string;
        index?: number;
        content_block?: { type?: string };
        delta?: { type?: string; text?: string; thinking?: string; stop_reason?: string | null };
        usage?: ClaudeUsage;
        message?: { stop_reason?: string | null };
    };
    // assistant / user (full message) events
    message?: { content?: ClaudeContentBlock[]; stop_reason?: string | null; usage?: ClaudeUsage };
}

/**
 * Spawn `claude -p` and translate its stream-json output into AI SDK stream parts.
 * Shared by doStream (live) and doGenerate (buffered).
 */
function runClaude(modelId: string, options: LanguageModelV3CallOptions, cliOpts: { threadId?: string } = {}): ReadableStream<LanguageModelV3StreamPart> {
    const { system, content, warnings } = renderPrompt(options.prompt);

    const functionTools = (options.tools || []).filter((t): t is Extract<typeof t, { type: 'function' }> => t.type === 'function');
    const toolNames = new Set(functionTools.map(t => t.name));
    const MCP_PREFIX = `mcp__${MCP_SERVER_NAME}__`;

    return new ReadableStream<LanguageModelV3StreamPart>({
        start(controller) {
            const claudePath = findClaudeBinary();
            if (!claudePath) {
                controller.enqueue({ type: 'stream-start', warnings });
                controller.enqueue({
                    type: 'error',
                    error: new Error('The `claude` CLI was not found. Install Claude Code and log in (run `claude`) to use the Claude Subscription provider.'),
                });
                controller.close();
                return;
            }

            const tmpCwd = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-claude-'));

            // Tool calling: write the bridge + tool defs into the throwaway cwd.
            let toolBridge: ToolBridge | null = null;
            if (functionTools.length > 0) {
                try {
                    const toolsFile = path.join(tmpCwd, 'tools.json');
                    fs.writeFileSync(
                        toolsFile,
                        JSON.stringify(
                            functionTools.map(t => ({
                                name: t.name,
                                description: t.description || '',
                                inputSchema: t.inputSchema && (t.inputSchema as { type?: string }).type ? t.inputSchema : { type: 'object', properties: {} },
                            }))
                        )
                    );
                    const scriptPath = writeMcpBridgeScript(tmpCwd);
                    toolBridge = { scriptPath, toolsFile, threadId: cliOpts.threadId || 'claude-subscription' };
                } catch (e) {
                    warnings.push({
                        type: 'unsupported',
                        feature: 'tools',
                        details: `Failed to set up the Alma tool bridge: ${e instanceof Error ? e.message : String(e)}. Tools will be unavailable for this turn.`,
                    });
                    toolBridge = null;
                }
            }

            const child = spawn(claudePath, buildArgs(modelId, system, toolBridge), {
                cwd: tmpCwd,
                env: buildEnv(),
                stdio: ['pipe', 'pipe', 'pipe'],
            });

            let stdoutBuf = '';
            let stderrTail = '';
            let finished = false; // a `result` or error already terminated the stream
            let blockSeq = 0; // segments get fresh ids so tool cards interleave cleanly
            let textId: string | null = null;
            let reasoningId: string | null = null;
            let emittedAnyText = false;
            let turnText = ''; // text streamed via partial deltas since the last assistant event
            // Usage of the LAST API call of this run. A `-p` run drives the whole
            // tool loop, so the `result` event's usage is the SUM over every API
            // call it made (verified: cache_read 79,991 = 18,531 + 29,576 + 31,884
            // across three calls) — the cost, not the context. Alma feeds usage into
            // the context gauge and the compaction trigger, which need the size of
            // the last request; summing them inflates a 32k context to 94k and
            // triggers compaction on a thread that is nowhere near its window.
            let finalUsage: LanguageModelV3Usage | undefined;
            let finalStop: string | null | undefined;
            const pendingTools = new Map<string, { name: string; dynamic: boolean }>();

            const cleanup = () => {
                try {
                    fs.rmSync(tmpCwd, { recursive: true, force: true });
                } catch {
                    /* ignore */
                }
            };

            const onAbort = () => {
                try {
                    child.kill('SIGTERM');
                } catch {
                    /* ignore */
                }
            };
            if (options.abortSignal) {
                if (options.abortSignal.aborted) onAbort();
                else options.abortSignal.addEventListener('abort', onAbort, { once: true });
            }

            controller.enqueue({ type: 'stream-start', warnings });

            const closeReasoning = () => {
                if (reasoningId) {
                    controller.enqueue({ type: 'reasoning-end', id: reasoningId });
                    reasoningId = null;
                }
            };
            const closeText = () => {
                if (textId) {
                    controller.enqueue({ type: 'text-end', id: textId });
                    textId = null;
                }
            };
            const ensureBlocksClosed = () => {
                closeReasoning();
                closeText();
            };

            const openText = () => {
                closeReasoning();
                if (!textId) {
                    textId = `txt-${blockSeq++}`;
                    controller.enqueue({ type: 'text-start', id: textId });
                }
                return textId;
            };

            const openReasoning = () => {
                closeText();
                if (!reasoningId) {
                    reasoningId = `reason-${blockSeq++}`;
                    controller.enqueue({ type: 'reasoning-start', id: reasoningId });
                }
                return reasoningId;
            };

            const finishWith = (reason: LanguageModelV3FinishReason, usage: LanguageModelV3Usage) => {
                if (finished) return;
                finished = true;
                ensureBlocksClosed();
                controller.enqueue({ type: 'finish', finishReason: reason, usage });
                controller.close();
            };

            const handleEvent = (evt: ClaudeEvent) => {
                if (finished) return;
                switch (evt.type) {
                    case 'stream_event': {
                        const e = evt.event;
                        if (!e) return;
                        if (e.type === 'content_block_delta') {
                            const d = e.delta;
                            if (d?.type === 'text_delta' && d.text) {
                                const id = openText();
                                emittedAnyText = true;
                                turnText += d.text;
                                controller.enqueue({ type: 'text-delta', id, delta: d.text });
                            } else if (d?.type === 'thinking_delta' && d.thinking) {
                                const id = openReasoning();
                                controller.enqueue({ type: 'reasoning-delta', id, delta: d.thinking });
                            }
                        } else if (e.type === 'message_delta') {
                            if (e.delta?.stop_reason) finalStop = e.delta.stop_reason;
                            if (e.usage) finalUsage = mapUsage(e.usage);
                        }
                        return;
                    }
                    case 'assistant': {
                        // Per-call usage (output_tokens still partial here); message_delta
                        // refines it when partial streaming is on.
                        if (evt.message?.usage) finalUsage = mapUsage(evt.message.usage);
                        for (const block of evt.message?.content || []) {
                            if (block.type === 'text' && block.text && !turnText) {
                                // Fallback if partial streaming produced no deltas for this turn.
                                const id = openText();
                                emittedAnyText = true;
                                controller.enqueue({ type: 'text-delta', id, delta: block.text });
                            } else if (block.type === 'tool_use' && block.id && typeof block.name === 'string' && block.name.startsWith(MCP_PREFIX)) {
                                // claude invoked an Alma tool via the MCP bridge — surface it as a
                                // provider-executed tool call (the AI SDK must NOT re-execute it).
                                const toolName = block.name.slice(MCP_PREFIX.length);
                                const dynamic = !toolNames.has(toolName);
                                ensureBlocksClosed();
                                controller.enqueue({
                                    type: 'tool-call',
                                    toolCallId: block.id,
                                    toolName,
                                    input: JSON.stringify(block.input ?? {}),
                                    providerExecuted: true,
                                    dynamic,
                                });
                                pendingTools.set(block.id, { name: toolName, dynamic });
                            }
                        }
                        turnText = ''; // turn boundary
                        return;
                    }
                    case 'user': {
                        // Tool results echo back as user messages inside the same `-p` run.
                        const blocks = evt.message?.content;
                        if (!Array.isArray(blocks)) return;
                        for (const block of blocks) {
                            if (block.type === 'tool_result' && block.tool_use_id) {
                                const pending = pendingTools.get(block.tool_use_id);
                                if (!pending) continue;
                                pendingTools.delete(block.tool_use_id);
                                controller.enqueue({
                                    type: 'tool-result',
                                    toolCallId: block.tool_use_id,
                                    toolName: pending.name,
                                    result: extractToolResult(block.content),
                                    isError: block.is_error || undefined,
                                    dynamic: pending.dynamic,
                                });
                            }
                        }
                        return;
                    }
                    case 'result': {
                        if (!emittedAnyText && typeof evt.result === 'string' && evt.result) {
                            const id = openText();
                            controller.enqueue({ type: 'text-delta', id, delta: evt.result });
                        }
                        // Prefer the last call's usage over the run-cumulative result usage.
                        const usage = finalUsage ?? (evt.usage ? mapUsage(evt.usage) : mapUsage(undefined));
                        finishWith(mapFinishReason(evt.stop_reason ?? finalStop, evt.subtype), usage);
                        return;
                    }
                    default:
                        // system/init, status, rate_limit_event — ignore
                        return;
                }
            };

            const processLine = (line: string) => {
                const trimmed = line.replace(/\r$/, '').trim();
                if (!trimmed) return;
                let evt: ClaudeEvent;
                try {
                    evt = JSON.parse(trimmed) as ClaudeEvent;
                } catch {
                    return; // non-JSON noise
                }
                handleEvent(evt);
            };

            child.stdout.on('data', (chunk: Buffer) => {
                // The subprocess is demonstrably alive — keep the server's inactivity
                // timer from killing the turn during gaps with no visible UI part
                // (ping events, partial deltas, slow TTFT). See setOnClaudeCliActivity.
                _onCliActivity?.();
                stdoutBuf += chunk.toString('utf8');
                const lines = stdoutBuf.split('\n');
                stdoutBuf = lines.pop() || '';
                for (const line of lines) processLine(line);
            });

            child.stderr.on('data', (chunk: Buffer) => {
                _onCliActivity?.();
                stderrTail = (stderrTail + chunk.toString('utf8')).slice(-2000);
            });

            child.on('error', err => {
                if (finished) return;
                finished = true;
                ensureBlocksClosed();
                controller.enqueue({ type: 'error', error: err });
                controller.close();
                cleanup();
            });

            child.on('close', code => {
                if (stdoutBuf.trim()) processLine(stdoutBuf);
                if (!finished) {
                    if (code === 0 || emittedAnyText) {
                        finishWith(mapFinishReason(finalStop), finalUsage ?? mapUsage(undefined));
                    } else {
                        finished = true;
                        ensureBlocksClosed();
                        controller.enqueue({
                            type: 'error',
                            error: new Error(`claude CLI exited with code ${code}.${stderrTail ? ` ${stderrTail.trim()}` : ''}`),
                        });
                        controller.close();
                    }
                }
                if (options.abortSignal) options.abortSignal.removeEventListener('abort', onAbort);
                cleanup();
            });

            // Feed the single rendered user message, then close stdin. The tool loop
            // (if any) still runs to completion inside this one `-p` invocation.
            const inputLine = JSON.stringify({ type: 'user', message: { role: 'user', content } }) + '\n';
            child.stdin.write(inputLine);
            child.stdin.end();
        },
    });
}

/**
 * Create an AI SDK LanguageModelV3 backed by the local `claude` CLI (`claude -p`).
 * Returned by getAIModel()'s `claude-subscription` case; downstream
 * streamText/generateText consume it unchanged.
 */
export function createClaudeCliModel(modelId: string, opts: { threadId?: string } = {}): LanguageModelV3 {
    return {
        specificationVersion: 'v3',
        provider: PROVIDER,
        modelId,
        supportedUrls: {},

        async doStream(options: LanguageModelV3CallOptions) {
            return { stream: runClaude(modelId, options, opts) };
        },

        async doGenerate(options: LanguageModelV3CallOptions) {
            const stream = runClaude(modelId, options, opts);
            const reader = stream.getReader();

            let text = '';
            let reasoning = '';
            const warnings: SharedV3Warning[] = [];
            const toolParts: LanguageModelV3Content[] = [];
            let finishReason: LanguageModelV3FinishReason = mapFinishReason('end_turn');
            let usage: LanguageModelV3Usage = mapUsage(undefined);
            let streamError: unknown;

            for (;;) {
                const { done, value } = await reader.read();
                if (done) break;
                switch (value.type) {
                    case 'stream-start':
                        warnings.push(...value.warnings);
                        break;
                    case 'text-delta':
                        text += value.delta;
                        break;
                    case 'reasoning-delta':
                        reasoning += value.delta;
                        break;
                    case 'tool-call':
                        toolParts.push({
                            type: 'tool-call',
                            toolCallId: value.toolCallId,
                            toolName: value.toolName,
                            input: value.input,
                            providerExecuted: value.providerExecuted,
                            dynamic: value.dynamic,
                        });
                        break;
                    case 'tool-result':
                        toolParts.push({
                            type: 'tool-result',
                            toolCallId: value.toolCallId,
                            toolName: value.toolName,
                            result: value.result,
                            isError: value.isError,
                            dynamic: value.dynamic,
                        });
                        break;
                    case 'finish':
                        finishReason = value.finishReason;
                        usage = value.usage;
                        break;
                    case 'error':
                        streamError = value.error;
                        break;
                    default:
                        break;
                }
            }

            if (streamError) throw streamError;

            const content: LanguageModelV3Content[] = [];
            if (reasoning) content.push({ type: 'reasoning', text: reasoning });
            content.push(...toolParts);
            content.push({ type: 'text', text });

            return { content, finishReason, usage, warnings };
        },
    };
}
