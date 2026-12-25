/**
 * Tool Hooks Wrapper
 *
 * Wraps AI SDK tools to trigger plugin hooks before and after execution.
 * Uses AsyncLocalStorage to maintain context across async operations,
 * ensuring each request has its own isolated context even with concurrent requests.
 */

import { AsyncLocalStorage } from 'node:async_hooks';
import { afterActive, userWaitState } from '../user-wait';
import { rearview, toolToWaypoint } from '../rearview';
import { pluginHooks, triggerWithCancel, type ToolOnErrorOutput } from '../plugins/hooks';
import { isToolPermissionDeniedError } from './toolErrors';
import { cleanToolResult, redactToolResult } from './toolResultCleaner';
import { adoptGoSecretRefs, restoreSecretRefs } from './secretRedaction';
import { beginDiagnosticOperation } from '../services/responsivenessDiagnostics';
import { getPersonalAgent } from '../personal/personalAgent';
import { hasPendingSteer, STEER_SKIPPED_TOOL_OUTPUT } from './foregroundTaskPromotion';

export interface ToolExecutionContext {
    threadId: string;
    messageId: string;
    sessionId?: string;
    source?: string;
    /** The user message this turn answers, when the turn saved a new one. */
    userMessageId?: string;
    /** The turn's tool catalog (Object.keys(selectedTools)): ToolSearch offers no built-in outside it. */
    toolCatalog?: readonly string[];
    /** The skill ids Skill may load this turn; absent for any enabled skill (turnSkillAllow). */
    skillAllow?: readonly string[];
    /**
     * Programmatic invocation (run_script sandbox / CLI /api/tools/invoke):
     * deliver the FULL tool result — compaction exists to protect model
     * context, but a script parsing JSON must never find an
     * '[alma compacted N chars]' marker spliced into the payload. Secret
     * redaction still applies (that is a security property, not a size one).
     */
    rawToolResults?: boolean;
    /**
     * Explicit image-input capability of the model executing this tool.
     * `undefined` means capabilities are unknown -- treat that as "cannot see",
     * not as "probably can": the cost of guessing wrong is an unrecoverable
     * thread (a text-only model receives an inlined image as raw base64 TEXT,
     * the prompt grows ~10x in one atomic part that no compaction can split,
     * and every later turn dies with 502 / socket hang up), while the cost of
     * being conservative is one text line the agent can act on.
     */
    visionInput?: boolean;
}

/**
 * Tools whose arguments may carry a {{alma-secret:<id>}} token back to the real
 * value. Redaction protects the transcript, not the machine: a shell command or
 * a file edit already runs with the user's credentials, so substituting there
 * changes nothing about what the agent can reach. A network tool is different --
 * a token pasted into a URL or a request body would put the credential somewhere
 * the user never chose -- so those keep the mask.
 */
const SECRET_REF_TOOLS = new Set(['Bash', 'Edit', 'MultiEdit', 'Write', 'NotebookEdit', 'run_script']);

/** The strings restoreSecretRefsInInput would restore. */
function secretRefTexts(toolName: string, input: unknown): string[] {
    const out: string[] = [];
    if (!SECRET_REF_TOOLS.has(toolName)) return out;
    const walk = (value: unknown): void => {
        if (typeof value === 'string') {
            if (value.includes('alma-secret:')) out.push(value);
        } else if (Array.isArray(value)) value.forEach(walk);
        else if (value && typeof value === 'object') Object.values(value as Record<string, unknown>).forEach(walk);
    };
    walk(input);
    return out;
}

function restoreSecretRefsInInput(toolName: string, input: unknown): unknown {
    if (!SECRET_REF_TOOLS.has(toolName)) return input;
    const walk = (value: unknown): unknown => {
        if (typeof value === 'string') return restoreSecretRefs(value);
        if (Array.isArray(value)) return value.map(walk);
        if (value && typeof value === 'object') {
            const out: Record<string, unknown> = {};
            for (const [k, v] of Object.entries(value as Record<string, unknown>)) out[k] = walk(v);
            return out;
        }
        return value;
    };
    return walk(input);
}

// Use AsyncLocalStorage to maintain context across async operations
// This ensures each request has its own isolated context
const asyncLocalStorage = new AsyncLocalStorage<ToolExecutionContext>();

// Context manager for tool hooks - now uses AsyncLocalStorage for isolation
class ToolHooksContextManager {
    /**
     * Run a callback with the given context.
     * All async operations within the callback will have access to this context.
     */
    runWithContext<T>(ctx: ToolExecutionContext, callback: () => T): T {
        return asyncLocalStorage.run(ctx, callback);
    }

    /**
     * Set context for the current async execution flow.
     * Note: For proper isolation, prefer using runWithContext() instead.
     * This method is kept for backward compatibility but uses enterWith()
     * which sets context for the current async resource and its descendants.
     */
    setContext(ctx: ToolExecutionContext): void {
        asyncLocalStorage.enterWith(ctx);
    }

    getContext(): ToolExecutionContext | null {
        return asyncLocalStorage.getStore() ?? null;
    }

    clearContext(): void {
        // enterWith undefined effectively clears the context for current flow
        asyncLocalStorage.enterWith(undefined as unknown as ToolExecutionContext);
    }
}

export const toolHooksContext = new ToolHooksContextManager();

/**
 * The single gate every image-producing tool must pass before emitting an
 * `image-data` / `file` content part.
 *
 * Answering "can the model driving this turn see an image?" in one place matters
 * because the failure is silent and terminal: a text-only model receives an
 * inlined image as raw base64 TEXT, the prompt grows ~10x, the provider starts
 * returning 502s, and no compaction pass can shrink it back because the payload
 * is a single atomic tool-result part. Unknown capabilities answer `false` --
 * being wrong the conservative way costs one line of text the agent can route
 * around, being wrong the other way costs the whole conversation.
 *
 * Gate in `toModelOutput`, not only in `execute`: `toModelOutput` is what
 * actually builds the provider payload, so it also covers an image captured
 * earlier on a vision model and replayed after the user switched models.
 */
export function modelCanSeeImages(): boolean {
    return toolHooksContext.getContext()?.visionInput === true;
}

/**
 * Why an image was withheld, as the model will read it. "Unknown" is not
 * "unsupported": a degrade with no capability in context means the caller
 * forgot to provide one (e.g. history converted outside the turn's context),
 * and saying "no vision capability" there misleads the agent and the user.
 */
export function imageNotLoadedNotice(): string {
    return toolHooksContext.getContext()?.visionInput === false
        ? '[image not loaded: the current model has no vision capability]'
        : '[image not loaded: the current model is not confirmed to support image input]';
}

/**
 * Run `fn` with the turn model's image capability in the tool-hooks context,
 * keeping whatever else is already there. History conversion must go through
 * this: replayed tool results gate their images in `toModelOutput` via
 * modelCanSeeImages(), so converting before the turn's context exists dropped
 * every earlier image even on a vision model.
 */
export function runWithVisionInput<T>(visionInput: boolean | undefined, fn: () => T): T {
    const ctx = toolHooksContext.getContext();
    return toolHooksContext.runWithContext({ threadId: '', messageId: '', ...ctx, visionInput }, fn);
}

/** 倒后镜: chain key for the current execution context (subagent line vs turn line). */
function rearviewKey(ctx: ToolExecutionContext): string {
    if (ctx.sessionId?.startsWith('subagent:')) return `agent:${ctx.sessionId.slice('subagent:'.length)}`;
    return `turn:${ctx.threadId}`;
}

const IMAGE_FILE_RE = /\.(?:avif|bmp|gif|heic|heif|ico|jpe?g|png|svg|tiff?|webp)$/i;

/**
 * Hard capability gate for visual tool output. A text-only model must never be
 * handed screenshot/image bytes and invited to hallucinate about them. This is
 * deliberately enforced below the prompt/skill layer so ToolSearch and model
 * mistakes cannot bypass it.
 */
export function visionToolBlockReason(toolName: string, toolInput: unknown, visionInput: boolean | undefined): string | null {
    // Fail closed. Unknown capability metadata is not evidence that the model
    // can consume image bytes; users/providers can explicitly mark vision=true.
    if (visionInput === true) return null;
    const capability = visionInput === false ? 'does not support' : 'is not confirmed to support';
    if (/screenshot/i.test(toolName)) {
        return `Image inspection is unavailable because the active model ${capability} image input. Use DOM/text reading tools instead and tell the user that visual verification was not performed. Do not retry screenshots.`;
    }
    if (/^read$/i.test(toolName) && toolInput && typeof toolInput === 'object') {
        const input = toolInput as Record<string, unknown>;
        const candidate = typeof input.file_path === 'string' ? input.file_path : typeof input.path === 'string' ? input.path : '';
        if (IMAGE_FILE_RE.test(candidate)) {
            return `Image inspection is unavailable because the active model ${capability} image input. Do not read or retry this image; use a configured vision-capable model or continue with textual evidence.`;
        }
    }
    return null;
}

/**
 * Per-tool wall-clock timeouts. Mirrors Claude Code's resilience model: a hung
 * tool must NEVER stall the whole turn. Each tool execution is raced against a
 * bounded timeout; on expiry the tool's (linked) AbortSignal is aborted and a
 * model-readable error result is RETURNED — not thrown — so the agentic loop
 * continues and the model can re-plan, exactly like Claude Code's tool executor
 * which turns every failure into an `is_error` tool_result.
 *
 * Tools that legitimately run long while streaming output (subagents/Task,
 * backgrounded commands) get a much larger cap and rely on the server's
 * stream-inactivity timer (which their output keeps resetting). Tools that
 * accept an explicit limit (Bash's and run_script's `timeout_ms`, an MCP
 * tool's `timeout`) have it honored.
 */
const num = (v: string | undefined, fallback: number): number => {
    const n = v ? parseInt(v, 10) : NaN;
    return Number.isFinite(n) && n > 0 ? n : fallback;
};
/** Default cap for ordinary (non-streaming) tools. */
const TOOL_TIMEOUT_DEFAULT_MS = num(process.env.ALMA_TOOL_TIMEOUT_MS, 300_000); // 5 min
/** Cap for long-running streaming tools (subagents, backgrounded work). The sprint
 * harness (Task with handoff.harness) runs a whole Planner→Builder→Evaluator pipeline
 * inside ONE Task execute(), so a big multi-sprint build legitimately runs far longer
 * than 30 min — and the harness already self-bounds via its sprint/iteration limits.
 * This wall-clock is only a backstop against a truly-stuck process, so keep it high. */
const TOOL_TIMEOUT_LONG_MS = num(process.env.ALMA_TOOL_TIMEOUT_LONG_MS, 14_400_000); // 4 hours
/** Hard clamp for an explicit per-call `timeout` input. */
const TOOL_TIMEOUT_MAX_MS = num(process.env.ALMA_TOOL_TIMEOUT_MAX_MS, 1_800_000); // 30 min
/** Grace added above a tool's own declared timeout so the wrapper never preempts it. */
const TOOL_TIMEOUT_GRACE_MS = 15_000;

/** Tools that can legitimately run long while streaming — exempted to the long cap. */
export function isLongRunningTool(toolName: string, toolInput: unknown): boolean {
    if (/^task$/i.test(toolName) || /agent|subagent|workflow/i.test(toolName)) return true;
    if (toolInput && typeof toolInput === 'object') {
        const inp = toolInput as Record<string, unknown>;
        if (inp.run_in_background === true) return true;
    }
    return false;
}

/** Resolve the wall-clock timeout (ms) for a single tool execution. */
export function resolveToolTimeoutMs(toolName: string, toolInput: unknown): number {
    // The call's own timeout, with grace so we never fire before the tool does.
    const inp = toolInput && typeof toolInput === 'object' ? (toolInput as Record<string, unknown>) : undefined;
    const own = (ms: number) => Math.min(ms + TOOL_TIMEOUT_GRACE_MS, TOOL_TIMEOUT_MAX_MS);
    const ms = inp?.timeout_ms;
    if (typeof ms === 'number' && ms > 0) return own(ms);
    // An MCP tool's `timeout` has no unit in its name: under 1000 it is
    // seconds, from 10000 milliseconds. Between them it may be either, and
    // this limit is only for a tool that hangs, so the default stands.
    const timeout = inp?.timeout;
    if (typeof timeout === 'number' && timeout > 0) {
        if (timeout < 1_000) return own(timeout * 1_000);
        if (timeout >= 10_000) return own(timeout);
    }
    return isLongRunningTool(toolName, toolInput) ? TOOL_TIMEOUT_LONG_MS : TOOL_TIMEOUT_DEFAULT_MS;
}

function formatDuration(ms: number): string {
    if (ms >= 60_000) return `${Math.round(ms / 6_000) / 10}m`;
    return `${Math.round(ms / 1000)}s`;
}

/** Sentinel returned on timeout so it can be distinguished from a real tool result. */
const TOOL_TIMEOUT_SENTINEL = Symbol('alma.tool.timeout');

/**
 * Run a tool execute with a per-tool timeout and abort propagation. Returns the
 * tool result, or the TOOL_TIMEOUT_SENTINEL if the timeout fired first. A linked
 * child AbortController lets a well-behaved tool actually stop work on timeout.
 */
async function runWithToolTimeout(
    toolName: string,
    toolInput: unknown,
    toolOptions: unknown,
    invoke: (options: unknown) => unknown,
    threadId?: string
): Promise<unknown | typeof TOOL_TIMEOUT_SENTINEL> {
    const timeoutMs = resolveToolTimeoutMs(toolName, toolInput);

    // Link a child AbortController to the inbound signal so aborting on timeout
    // (or on a parent abort) cancels the tool, without mutating the caller's signal.
    const child = new AbortController();
    const opts = toolOptions && typeof toolOptions === 'object' ? (toolOptions as Record<string, unknown>) : undefined;
    const parentSignal = opts?.abortSignal as AbortSignal | undefined;
    if (parentSignal) {
        if (parentSignal.aborted) child.abort(parentSignal.reason);
        else parentSignal.addEventListener('abort', () => child.abort(parentSignal.reason), { once: true });
    }
    const effectiveOptions = opts ? { ...opts, abortSignal: child.signal } : toolOptions;

    // The call's own time: an approval card it waits on does not count
    // (Bash's timeout is the command's, not the user's).
    let stopTimer: (() => void) | undefined;
    const timeoutPromise = new Promise<typeof TOOL_TIMEOUT_SENTINEL>(resolve => {
        stopTimer = afterActive(timeoutMs, threadId ? () => userWaitState(threadId) : undefined, () => {
            // Abort the tool so it stops consuming resources; the model gets a result.
            try {
                child.abort(new Error(`Tool '${toolName}' timed out after ${formatDuration(timeoutMs)}`));
            } catch {
                /* ignore */
            }
            resolve(TOOL_TIMEOUT_SENTINEL);
        });
    });

    try {
        return await Promise.race([Promise.resolve().then(() => invoke(effectiveOptions)), timeoutPromise]);
    } finally {
        stopTimer?.();
    }
}

/**
 * Wrap a single tool's execute function with hook triggers
 *
 * AI SDK tool execute signature: (input: TInput, options: { toolCallId: string, ... }) => TOutput
 * We need to preserve the options parameter for proper tool call tracking.
 */
function wrapToolExecute(toolName: string, originalExecute: (...args: unknown[]) => unknown): (...args: unknown[]) => unknown {
    return (...args: unknown[]): unknown => {
        const context = toolHooksContext.getContext();

        // If no context, just execute without hooks (preserving all original args)
        if (!context) {
            return originalExecute(...args);
        }

        const startTime = performance.now();
        // args[0] is the tool input, args[1] is the options (contains toolCallId, etc.)
        const toolInput = args[0];
        const toolOptions = args[1];

        // Capture context at the time of tool invocation to ensure correct thread association
        const capturedContext = { ...context };
        const finishDiagnostic = beginDiagnosticOperation('tool', toolName);

        // Return a promise that handles the hooks
        const executeWithHooks = async (): Promise<unknown> => {
            // If the user already sent a mid-turn steering message for this
            // top-level thread, skip launching a new tool call (e.g. `astra-app lead wait`)
            // so the step ends right away and the steer folds into the model.
            const isSubagent = capturedContext.sessionId?.startsWith('subagent:') === true;
            const abortSignal = (toolOptions as { abortSignal?: AbortSignal } | undefined)?.abortSignal;
            if (
                !capturedContext.rawToolResults &&
                !isSubagent &&
                toolName !== 'AttemptCompletion' &&
                !abortSignal?.aborted &&
                hasPendingSteer(capturedContext.threadId)
            ) {
                console.log(`[Steering] thread ${capturedContext.threadId}: skipping pending ${toolName} launch due to queued steering message`);
                finishDiagnostic('blocked');
                return STEER_SKIPPED_TOOL_OUTPUT;
            }

            // Trigger tool.willExecute hook
            const { cancelled, output: willExecuteOutput } = await triggerWithCancel('tool.willExecute', {
                tool: toolName,
                args: toolInput as Record<string, unknown>,
                context: capturedContext,
            });
            // Check if hook wants to cancel execution
            if (cancelled) {
                throw new Error(`Tool execution cancelled by plugin hook: ${toolName}`);
            }

            // Use modified args if provided by hook, then put back any redacted
            // credential the model referenced by token (see secretRedaction).
            const rawInput = willExecuteOutput?.args ?? toolInput;
            await adoptGoSecretRefs(secretRefTexts(toolName, rawInput));
            const effectiveInput = restoreSecretRefsInInput(toolName, rawInput);

            const visionBlock = visionToolBlockReason(toolName, effectiveInput, capturedContext.visionInput);
            if (visionBlock) {
                rearview.visit(rearviewKey(capturedContext), toolToWaypoint(toolName), '!');
                finishDiagnostic('blocked');
                return visionBlock;
            }

            // G178: a Go turn's call whose ack and gate Go ran already.
            const goGated = takePersonalGated(toolCallIdOf(toolOptions));

            // The first tool of a user's turn in the personal main
            // conversation: ack their message before the work starts.
            try {
                if (!goGated) getPersonalAgent()?.noteToolCall(capturedContext);
            } catch (err) {
                console.error('[Personal] ack failed:', err);
            }

            // Background runs (routines, dispatched work, routed messages)
            // follow the user's rules: what they may do, what needs an OK
            // first, and the daily budget. Inside the hooks so subagents of
            // a run, which inherit its source, are held to the same rules.
            const personalBlock = goGated
                ? null
                : await getPersonalAgent()
                      ?.gate(toolName, effectiveInput, capturedContext)
                      .catch(err => {
                          console.error('[Personal] gate failed:', err);
                          return null;
                      });
            if (personalBlock) {
                rearview.visit(rearviewKey(capturedContext), toolToWaypoint(toolName), '!');
                finishDiagnostic('blocked');
                return personalBlock;
            }

            try {
                // Execute the tool with both input and options (preserving toolCallId, etc.),
                // bounded by a per-tool wall-clock timeout. On timeout we RETURN a
                // model-readable error result (never throw/hang) so the agentic loop
                // continues and the model can re-plan — mirroring Claude Code's executor.
                const raced = await runWithToolTimeout(toolName, effectiveInput, toolOptions, options => originalExecute(effectiveInput, options), capturedContext.threadId);
                if (raced === TOOL_TIMEOUT_SENTINEL) {
                    const timeoutMs = resolveToolTimeoutMs(toolName, effectiveInput);
                    const duration = performance.now() - startTime;
                    const message = `Error: tool '${toolName}' timed out after ${formatDuration(timeoutMs)} and was terminated. The tool may have hung or the operation is taking too long. Consider a narrower request, a shorter input, or splitting the work — then try again.`;
                    // Surface as a (non-fatal) error to plugin observers, but DO NOT rethrow:
                    // the model receives this as the tool result and decides what to do next.
                    await pluginHooks.trigger(
                        'tool.onError',
                        {
                            tool: toolName,
                            args: effectiveInput as Record<string, unknown>,
                            error: new Error(message),
                            duration,
                            context: capturedContext,
                        },
                        { rethrow: false, result: message } as ToolOnErrorOutput
                    );
                    rearview.visit(rearviewKey(capturedContext), toolToWaypoint(toolName), '!');
                    finishDiagnostic('timeout');
                    return message;
                }
                const result = raced;
                const duration = performance.now() - startTime;

                // Trigger tool.didExecute hook
                const didExecuteOutput = { result };
                await pluginHooks.trigger(
                    'tool.didExecute',
                    {
                        tool: toolName,
                        args: effectiveInput as Record<string, unknown>,
                        result,
                        duration,
                        context: capturedContext,
                    },
                    didExecuteOutput
                );

                rearview.visit(rearviewKey(capturedContext), toolToWaypoint(toolName), '\u2713');

                // Programmatic callers get the un-compacted result (secrets still
                // redacted) — their output stays in the sandbox, not model context.
                if (capturedContext.rawToolResults) {
                    return redactToolResult(didExecuteOutput.result ?? result);
                }
                // RTK-style post-processing: shrink tool output before it re-enters model context.
                return cleanToolResult(toolName, didExecuteOutput.result ?? result, effectiveInput as Record<string, unknown> | undefined);
            } catch (error) {
                const duration = performance.now() - startTime;
                rearview.visit(rearviewKey(capturedContext), toolToWaypoint(toolName), '!');

                if (isToolPermissionDeniedError(error)) {
                    throw error;
                }

                // Trigger tool.onError hook
                const onErrorOutput: ToolOnErrorOutput = { rethrow: true };
                await pluginHooks.trigger(
                    'tool.onError',
                    {
                        tool: toolName,
                        args: effectiveInput as Record<string, unknown>,
                        error: error instanceof Error ? error : new Error(String(error)),
                        duration,
                        context: capturedContext,
                    },
                    onErrorOutput
                );

                // Check if hook wants to suppress the error
                if (onErrorOutput.rethrow === false && onErrorOutput.result !== undefined) {
                    return onErrorOutput.result;
                }

                throw error;
            }
        };

        return executeWithHooks().then(
            result => {
                finishDiagnostic('ok');
                return result;
            },
            error => {
                finishDiagnostic('error');
                throw error;
            }
        );
    };
}

/**
 * go-bridge(turns) B7: whether wrapToolExecute would run an MCP call exactly as
 * the bare execute does, apart from what a Go turn reproduces itself (the vision
 * block, the timeout, the rearview visits, cleanToolResult). That is: no plugin
 * tool hooks, and no personal-agent ack or gate for this turn. When it holds, a
 * Go turn calls the MCP server directly instead of through /turn/tool.
 */
export function mcpDirectAllowed(ctx: Pick<ToolExecutionContext, 'threadId' | 'source'>): boolean {
    if (pluginToolHooks()) return false;
    const personal = getPersonalAgent();
    if (personal) {
        if (ctx.threadId && ctx.threadId === personal.mainThreadId()) return false;
        if (personal.isBackgroundTurn(ctx.threadId, ctx.source)) return false;
    }
    return true;
}

function pluginToolHooks(): boolean {
    for (const hook of ['tool.willExecute', 'tool.didExecute', 'tool.onError'] as const) {
        if (pluginHooks.getHooks(hook).length > 0) return true;
    }
    return false;
}

/**
 * G178: mcpDirectAllowed for a Go turn's own tools (the nativeTools and
 * mcpDirect host functions). With the personal agent Go's, the Go turn runs
 * its ack and gate before each call (personalGate), so the agent's main
 * thread and background runs no longer keep their tools here. A Task's
 * subagent still asks mcpDirectAllowed: Go's subagents are not gated.
 */
export function goTurnToolsAllowed(ctx: Pick<ToolExecutionContext, 'threadId' | 'source'>): boolean {
    if (getPersonalAgent()?.gatesInGoTurns && !pluginToolHooks()) return true;
    return mcpDirectAllowed(ctx);
}

/** G178: the prepare's personalGate, when the Go turn acks and gates its own calls. */
export function goTurnPersonalGate(source: unknown): { source?: string } | null {
    if (!getPersonalAgent()?.gatesInGoTurns || pluginToolHooks()) return null;
    return typeof source === 'string' ? { source } : {};
}

/** G178: tool calls /turn/tool runs whose personal ack and gate Go ran. */
const personalGatedCalls = new Set<string>();

export function markPersonalGated(toolCallId: string): void {
    personalGatedCalls.add(toolCallId);
}

export function clearPersonalGated(toolCallId: string): void {
    personalGatedCalls.delete(toolCallId);
}

/** Once per call: a tool the call runs inside (its own toolCallId reused) is gated here. */
function takePersonalGated(toolCallId: string | undefined): boolean {
    return toolCallId !== undefined && personalGatedCalls.delete(toolCallId);
}

function toolCallIdOf(options: unknown): string | undefined {
    const id = options && typeof options === 'object' ? (options as { toolCallId?: unknown }).toolCallId : undefined;
    return typeof id === 'string' ? id : undefined;
}

/** go-bridge(turns) B7: the timeouts resolveToolTimeoutMs reads (the env as this process saw it). */
export function toolTimeoutSettings(): { timeoutMs: number; longTimeoutMs: number; maxTimeoutMs: number } {
    return { timeoutMs: TOOL_TIMEOUT_DEFAULT_MS, longTimeoutMs: TOOL_TIMEOUT_LONG_MS, maxTimeoutMs: TOOL_TIMEOUT_MAX_MS };
}

/** go-bridge(turns) B7: the rearview visits of a Go turn's direct MCP calls, in the current tool context. */
export function visitRearviewForTools(visits: unknown): void {
    const ctx = toolHooksContext.getContext();
    if (!ctx || !Array.isArray(visits)) return;
    for (const v of visits) {
        if (!v || typeof v !== 'object') continue;
        const { tool, mark } = v as { tool?: unknown; mark?: unknown };
        if (typeof tool !== 'string' || (mark !== '\u2713' && mark !== '!')) continue;
        rearview.visit(rearviewKey(ctx), toolToWaypoint(tool), mark);
    }
}

/**
 * Wrap all tools in a tool set with hook triggers.
 * Call this once when tools are initialized, not per-request.
 * Use toolHooksContext.setContext() to set the context per-request.
 */
export function wrapToolsWithHooks<T extends Record<string, unknown>>(tools: T): T {
    const wrappedTools = {} as T;

    for (const [name, tool] of Object.entries(tools)) {
        const toolObj = tool as Record<string, unknown>;
        if (tool && typeof tool === 'object' && 'execute' in toolObj && typeof toolObj.execute === 'function') {
            wrappedTools[name as keyof T] = {
                ...tool,
                execute: wrapToolExecute(name, toolObj.execute.bind(tool) as (...args: unknown[]) => unknown),
            } as T[keyof T];
        } else {
            wrappedTools[name as keyof T] = tool as T[keyof T];
        }
    }

    return wrappedTools;
}
