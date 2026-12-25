/**
 * go-bridge(turns): the Node side of stage B2 of moving generation to Go
 * (server-go/PLAN.md, "Design decision: how generation moves", "B1 result" ->
 * "The B2 contract" and "B2 result").
 *
 * The Go server drives one thread turn's stream; this process keeps what only
 * it can do: prepareTurn / prepareTurnRequest (context, memories, skills,
 * system prompt, compaction, model messages), executing tools, and
 * finalizeTurn / finalizeTurnError. Four endpoints, all behind the Go
 * server's per-launch secret (X-Alma-Go-Secret), like every /__alma_go/ route:
 *
 *   POST /__alma_go/turn/prepare                 {threadId, model, userMessage, opts}
 *   POST /__alma_go/turn/tool                    {turnId, toolCallId, toolName, input, messages}
 *   POST /__alma_go/turn/finish                  {turnId, outcome} | {turnId, error}
 *   POST /__alma_go/turn/broadcast-side-effects  {threadId, payload: {type, data}}
 *   POST /__alma_go/turn/row                     {turnId, op, message?, reasoningEnded?}   (B3)
 *   POST /__alma_go/turn/steering                {turnId, take}                            (B3)
 *   POST /__alma_go/turn/validate                {turnId, toolName, input}                 (B4)
 *   POST /__alma_go/turn/trace                   {turnId, step?, error?}                   (B4)
 *   POST /__alma_go/turn/abort                   {turnId, reason}                          (B4)
 *   POST /__alma_go/turn/persist-image           {turnId, base64, mediaType}               (B5)
 *   POST /__alma_go/turn/compact                 {turnId, state, input}                    (B6)
 *   POST /__alma_go/turn/tool-result             {turnId, toolCallId, toolName, input, ...} (B7)
 *   POST /__alma_go/turn/resolve-proxy           {url} -> {uri|null}                       (B10)
 *
 * B3 (PLAN.md "B3 design"): a real turn reaches Go through the /ws/threads
 * bridge socket. Node runs `begin()` in-process where it would have called
 * generateChatResponse, and sends the `go` body to Go as `turn_run`; Go then
 * streams, writes the assistant row through /turn/row (Node's addMessage keeps
 * its tree / image / truncation rules), folds steering through /turn/steering
 * and ends with /turn/finish.
 *
 * Ownership (ledger rule: one process owns a thread's turn from prepare to
 * finish). `prepare` answers with one of
 *
 *   {kind:'node', reason}                 nothing happened; Go must delegate the
 *                                         WHOLE turn to Node (generate_response)
 *   {kind:'node', reason, adopted:true}   Node already started the turn (user message
 *                                         saved, generation registered) and now runs it
 *                                         to the end itself; Go must do nothing more
 *   {kind:'done'}                         the image-generation shortcut ran the turn
 *   {kind:'go', turnId, ...}              Go owns the stream; it must end the turn with
 *                                         exactly one /turn/finish
 *
 * Stop and steer keep working unchanged: prepareTurn registered the turn's
 * AbortController in activeGenerations, so stopGeneration() aborts it (and with
 * it every in-flight /turn/tool), and steering queues into
 * pendingSteeringMessages as for any live turn. An aborted turn answers
 * `aborted:true` on /turn/tool and /turn/finish (finalize does not run: the stop
 * path already settled the rows and broadcast) and is dropped after a grace
 * period. A turn Go never finishes is stopped and dropped after an idle timeout.
 *
 * No credentials ever leave this process: the provider config is reduced to an
 * allow-list of non-secret fields (Go reads the keys from the DB itself).
 */
/* eslint-disable @typescript-eslint/no-explicit-any -- tool sets, model messages and provider options are `any`-typed upstream */
import crypto from 'node:crypto';
import { compareGoFinishState, compareGoStepState, goFinishStateFromWire } from './go-prepare';
import { hashSystemPrompt } from './thinkingBinding';
import { NotifyingMap } from './go-turn-entry';
import { getErrorMessage } from '@ai-sdk/provider';
import { asSchema, safeValidateTypes } from '@ai-sdk/provider-utils';
import type { ModelMessage, UIMessage } from 'ai';
import type {
    AdoptedRetryState,
    AdoptedTurn,
    GenerateChatResponseOptions,
    PreparedTurnRequest,
    StepCompactionInput,
    StepCompactionResult,
    StepCompactionState,
    StreamTurnOutcome,
    TurnAttempt,
    TurnCompletionByGo,
    TurnContext,
    TurnContextUsage,
    TurnErrorEndByGo,
} from './chat-turn-context';
import { countCjkChars, estimateTokensFromText } from './token-counter';
import type { ThinkingLedgerEntries } from './thinkingBinding';
import { compactionArchiveEnabled, compactionArchiveRoot } from './compaction-archive';
import { sendsNativeToolResultImages } from './context-compactor';
import { generationId, isGoGid } from './generation-registry';
import { runInLlmSession } from './llm-session';
import { withBashCallEnv } from './tools/bashCallEnv';
import { promoteForegroundTasks } from './tools/foregroundTaskPromotion';
import { getTask } from './tools/taskManager';

/** What the bridge needs from APIServer (server.ts implements it with closures over its private methods). */
export interface GoTurnHost {
    /**
     * Side-effect-free check run BEFORE prepareTurn: a reason the turn must run
     * wholly in Node (ACP / CLI agents, plugin providers, Copilot, any provider
     * type the Go stream does not serve, MCP or plugin tools), or null.
     */
    classifyTurn(threadId: string, model: string, opts: GenerateChatResponseOptions | undefined): string | null;
    prepareTurn(
        threadId: string,
        model: string,
        userMessage: { role: UIMessage['role']; parts: UIMessage['parts'] } | null,
        opts: GenerateChatResponseOptions | undefined
    ): Promise<TurnContext>;
    prepareTurnRequest(turn: TurnContext, attempt: TurnAttempt): Promise<PreparedTurnRequest | null>;
    /** Second check, once the request is built (the tool set, the effective SDK family). */
    classifyPrepared(turn: TurnContext, prepared: PreparedTurnRequest): string | null | Promise<string | null>;
    /** The stream's watchdog timeouts and the extra request headers (B3). */
    streamSettings?(turn: TurnContext, prepared: PreparedTurnRequest): GoStreamSettings;
    /** One assistant-row operation of a Go-driven turn (B3, /turn/row). */
    writeRow?(turn: TurnContext, attempt: TurnAttempt, req: GoRowRequest): Record<string, unknown> | Promise<Record<string, unknown>>;
    /** How many steering messages wait for this thread. */
    pendingSteering?(threadId: string): number;
    /**
     * Takes the thread's steering messages for the running turn: settles the
     * current bubble, moves the in-flight registration to a fresh assistant row
     * and answers the steers as model messages. Null = nothing to take.
     */
    /** B30: `go` is Go's queue and the bodies it holds (the take's), when it sent them. */
    takeSteering?(
        turn: TurnContext,
        attempt: TurnAttempt,
        prepared: PreparedTurnRequest,
        go?: { queue: string[]; bodies: unknown[] }
    ): Promise<GoSteeringTake | null>;
    /** G4b: a steering fold Go ran (steer_folded): Node's memory of it. */
    steerFolded?(turn: TurnContext, attempt: TurnAttempt, fold: GoSteerFold): void;
    /**
     * B31: the async half of prepareTurn's registry set — resolves once Go
     * has acked it (bounded; never rejects). Started when prepareTurn
     * returns, awaited before the stream begins.
     */
    genSetAcked?(turn: TurnContext): Promise<void>;
    /** B28: Go's steering queue (`site`: take / turn end) against Node's; logs and returns the verdict. */
    steerMirrorCompare?(site: string, threadId: string, goIds: string[]): boolean;
    /** Out-of-band parts queued for the in-flight assistant row (`astra-app send photo`). */
    injectedParts?(attempt: TurnAttempt): unknown[];
    /**
     * Whether the thread's turn waits on its user now (an approval card
     * left open): that silence is not a stuck Go stream, so the idle timer
     * waits on with it.
     */
    waitsOnUser?(threadId: string): Promise<boolean>;
    /** Hands a started turn to Node's own retry shell (generateChatResponse with `adopted`). */
    adoptTurn(adopted: AdoptedTurn): Promise<void>;
    /**
     * Lifecycle slice D1: the retry shell's Node half for a Go turn whose
     * finalizeTurnError rethrew (Go keeps the counts, the budget and the
     * wait). Without it every such turn goes to adoptTurn.
     */
    retry?: GoRetryHost;
    /**
     * What streamTurn does before its first request: the assistant row id, the
     * in-flight registration, tracing start, and the per-thread subagent / bash
     * streaming contexts (their events reach Go as broadcasts on the bridge
     * socket). Bash approval decisions go to `onApprovalDecision` instead of
     * the row (Go owns the row).
     */
    beginStream(
        turn: TurnContext,
        attempt: TurnAttempt,
        prepared: PreparedTurnRequest,
        hooks: {
            onApprovalDecision: (toolCallId: string, decision: Record<string, unknown>) => void;
            /** Bash output / subagent events: the turn is alive (B3: resets Go's watchdog). */
            onActivity?: () => void;
        }
    ): { uiMessageId: string; messageStorageId: string; traceByGo?: boolean };
    /**
     * G7 step 4: the /turn/tool shell of a turn Go entered (no BridgedTurn):
     * prepareTurnRequest's tool half alone (turn-tool-set.ts), with no user
     * row, no supersede and no activeGenerations entry. Null: no such thread.
     */
    toolShell?(req: GoToolShellRequest): Promise<{ turn: TurnContext; attempt: TurnAttempt; prepared: PreparedTurnRequest } | null>;
    /** Runs fn with the turn's tool context (tool hooks context, workspace, todo thread). */
    runInTurnContext<T>(turn: TurnContext, attempt: TurnAttempt, prepared: PreparedTurnRequest | null, fn: () => Promise<T>): Promise<T>;
    finalizeTurn(turn: TurnContext, attempt: TurnAttempt, prepared: PreparedTurnRequest, outcome: StreamTurnOutcome): void;
    /** Lifecycle slice D4: errorEnd — the terminal end (end state, generation_error) may be Go's. */
    finalizeTurnError(turn: TurnContext, attempt: TurnAttempt, error: unknown, errorEnd?: TurnErrorEndByGo): void;
    /** B3: streamTurn's onStepEnd trace capture (agentTracingService.recordStep), for a Go turn's steps. */
    recordTraceSteps?(messageStorageId: string, steps: unknown[]): void;
    /**
     * B4: the rest of streamTurn's onStepEnd for one live step: the thinking
     * signatures it produced, bound to this turn's system prompt (R5:
     * `systemHash` is Go's hash of the prompt it sent, when Go appended its tail).
     */
    recordStepSignatures?(prepared: PreparedTurnRequest, signatures: string[], systemHash?: string): void;
    /**
     * B4: streamTurn's onError bookkeeping (recordRejection, agentTracingService.recordError).
     * `error` is what streamTurn's onError saw: the rebuilt Error, or a provider's
     * plain error object as is. `errorTraced`: Go owns the op and already wrote
     * its error name/message.
     */
    recordStreamError?(messageStorageId: string, prepared: PreparedTurnRequest, error: unknown, errorTraced?: boolean): void;
    /**
     * G4a: the rejection half of recordStreamError for a stream error Go
     * traced itself: the smallest context-window size the turn's errors named,
     * on its finish frame.
     */
    recordContextRejection?(prepared: PreparedTurnRequest, rejected: number): void;
    /** Sync a mid-turn compaction thrash state update from Go into Node's thread map. */
    recordCompactionThrash?(threadId: string, phase: 'suspended' | 'delete', suspendedAtTokens?: number): void;
    /** B4: streamText's onAbort for a watchdog abort: the trace ends aborted, naming the cause. */
    finalizeTraceAborted?(messageStorageId: string, reason: string): void;
    /**
     * go-bridge(turn-finalize): what finalizeTurn's row update needs that only
     * Node holds — its performance.now() base for the turn, the postGenMetadata
     * selections (autoSelectedTools, autoSelectedSkills, autoSelectedSkillNames,
     * usedMemories, in that order) and getSideChannelToolResult per tool call id.
     */
    finalizeIngredients?(
        turn: TurnContext,
        prepared: PreparedTurnRequest,
        toolCallIds: string[]
    ): { generationRequestedAt: number; selections: Record<string, unknown>; sideChannel: Record<string, unknown> };
    /**
     * Lifecycle slice C: Go holds the finalize window (server-go
     * turns/finwindow.go). Asked before a stop of these live Go turns:
     * turnId → 'claimed' (the window will not open; stop now), 'waited' (the
     * turn finished in its window) or 'gone'. Unset = Node holds the window
     * (ALMA_NODE_TURN_FINALIZE_WINDOW=1 on the Go side).
     */
    stopGate?(turnIds: string[]): Promise<Record<string, string>>;
    /** G6a: the thread's finish tail opened or closed (go-turn-entry.ts). */
    stopHoldChanged?(threadId: string): void;
    /**
     * B10: the system proxy (network.proxy type 'system') Node's dispatcher
     * would use for this URL — a proxy URL, or null to go direct.
     */
    resolveSystemProxy?(target: string): Promise<string | null>;
    /** B5: withHostedProviderTools' persistImage (persistInlineDataUrlToCache) for a Go turn's hosted image result. */
    persistHostedImage?(base64: string, mediaType: string): string | undefined;
    /** B6: streamTurn's prepareStep compaction (prepareStepCompaction), for a Go turn's step. */
    prepareStepCompaction?(
        ctx: {
            prepared: PreparedTurnRequest;
            threadId: string;
            turnHistoryModelCount: number;
            heartbeat: () => void;
            summarize?: (formattedMessages: string, previousSummary: string | null, source?: string) => Promise<string | null>;
        },
        state: StepCompactionState,
        input: StepCompactionInput
    ): Promise<StepCompactionResult>;
    /**
     * go-bridge(compaction) C4: what is still Node's when a Go turn compacted a
     * step itself — the thinking-binding ledger, and (persist) the rows
     * persistCompactionResult marks and the indicator it adds.
     */
    applyStepCompaction?(
        ctx: { prepared: PreparedTurnRequest; threadId: string },
        apply: {
            staleSignatures: string[];
            persist?: { summary: string; compactedMessageIds: string[]; originalTokenCount: number; compactedTokenCount: number; toolOutputsClearedThrough?: string };
        }
    ): void | Promise<void>;
    /**
     * B7: the settings of Go's direct MCP calls for this turn (timeouts, overflow),
     * or null when MCP tools must go through /turn/tool (plugin tool hooks, the
     * personal agent's turns, MCP connections not on the Go server).
     */
    mcpDirect?(turn: TurnContext, prepared: PreparedTurnRequest): Record<string, unknown> | null;
    /**
     * The settings of Go's native built-in tools (Read/Write/Edit/Grep) for this
     * turn, or null when they must go through /turn/tool (a remote or Windows
     * workspace, plugin tool hooks, the personal agent's turns).
     */
    nativeTools?(turn: TurnContext, prepared: PreparedTurnRequest): Record<string, unknown> | null;
    /**
     * G178: the prepare's personalGate ({source?}) when the Go turn acks and
     * gates its own tool calls on Go's personal agent, else null.
     */
    personalGate?(turn: TurnContext): Record<string, unknown> | null;
    /** G178: a /turn/tool call Go gated (on) and its end (off): wrapToolExecute skips the personal hooks. */
    personalGated?(toolCallId: string, on: boolean): void;
    /**
     * Whether Go may run this tagged built-in (Read and EditHashline in hashline mode: with a `hashline` config; the
     * shell tools only when nativeTools carries a `bash` config).
     */
    nativeToolAllowed?(kind: string, nativeTools: Record<string, unknown>): boolean;
    /**
     * go-bridge(turntools): the Go catalog key of a tool that is Node's own
     * built-in (Go fills in its definition), or undefined to send the tool's
     * definition. Unset: every definition is sent.
     */
    builtinToolKey?(name: string, tool: unknown): Promise<string | undefined>;
    /**
     * Native Bash (go-bridge(turns): native_bash.go): the permission gate,
     * run in the turn's tool context (bash streaming, approvals). Throws
     * ToolPermissionDeniedError on a denial.
     */
    bashGate?(command: string, cwd: string, toolCallId: string, abortSignal?: AbortSignal): Promise<void>;
    /** Native Bash: a throttled stdout/stderr chunk for the tool part, in the turn's tool context. */
    bashStream?(toolCallId: string, chunk: { stdout?: string; stderr?: string }): void;
    /**
     * Go's Bash gate (bash_gate.go): one of bashApprovalGate's part updates,
     * then its stderr line, in the turn's tool context.
     */
    bashPart?(toolCallId: string, updates: Record<string, unknown>, stderr?: string): void;
    /**
     * Native Bash ops that outlive the turn: `done` (a background shell's
     * completion), `consumed`, `pr` (PR detection), `filter` (BashOutput's JS
     * RegExp line filter).
     */
    bashOp?(op: string, body: Record<string, unknown>): Promise<Record<string, unknown>>;
    /** Native Task (native_task.go, go-task-bridge.ts): `begin` and `run`, in the turn's tool context. */
    taskOp?(op: string, body: Record<string, unknown>): Promise<Record<string, unknown>>;
    /** A Task subagent run Go drives (task_run.go, go-task-run.ts): its ops, in the run's own context. */
    taskRunOp?(body: Record<string, unknown>): Promise<Record<string, unknown>>;
    /** G3c step 3: run-setup's per-turn half (go-task-run.ts goTaskSetupTemplate), in the turn's tool context; null: none. */
    taskSetup?(threadId: string): Promise<Record<string, unknown> | null>;
    /** G3c step 3: a pushed `setup` event (goTaskSetupPushed); inTurn runs in the turn's tool context, null when the turn is gone. */
    taskSetupPushed?(
        taskId: string,
        event: Record<string, unknown>,
        inTurn: ((fn: () => Promise<Record<string, unknown>>) => Promise<Record<string, unknown>>) | null
    ): void;
    /**
     * Native run_script (native_runscript.go): `open` reads the
     * turn's run_script closure (`state`, ptcExecutorTool.ts PTC_EXECUTOR) in
     * the turn's tool context; `close` ends the sandbox's session and
     * `discard` one whose run failed.
     */
    ptcOp?(op: string, state: unknown, body: Record<string, unknown>): Record<string, unknown> | Promise<Record<string, unknown>>;
    /** B7: getToolResultSafetyMode (the MCP `_meta` / description override included). */
    toolSafetyMode?(toolName: string): string;
    /** B7: cleanToolResult, for a direct MCP result Go cannot clean exactly (a possible secret). */
    cleanToolResult?(toolName: string, result: unknown, input: unknown): unknown;
    /** B7: the rearview visits of Go's direct MCP calls (run in the turn's tool context). */
    visitRearview?(visits: unknown): void;
    /**
     * generateChatResponse's `finally`: late-steering follow-up and the
     * still-generating safety net. B28: `go.steerQueue` is Go's steering queue
     * at the finish (after a fence), for the mirror compare.
     */
    settleTurnEnd(turn: TurnContext, go?: { steerQueue?: string[] }): void;
    /**
     * Lifecycle slice D5: settleTurnEnd as Go decided it (server-go
     * turns/settle.go) for a turn whose end state Go wrote. Node's reads must
     * agree with Go's; it then makes only its in-memory part (the late steers
     * off its queue, the safety net's cleanup) and answers the follow-up's
     * model, which Go starts. Null: Node's reads differ — the caller settles
     * the turn in Node. Without it settleTurnEnd stays Node's.
     */
    settleTurnEndByGo?(turn: TurnContext, go: GoTurnSettle): Promise<{ followUpModel?: string } | null>;
    /**
     * Lifecycle slice D2: finalizeTurn's end-state writes (isGenerating:false,
     * the bare thread_generating:false) for a finish Go was to write and did
     * not. Without it a Go turn's end state stays Node's.
     */
    writeEndState?(threadId: string): void;
    /** The per-thread contexts a stopped turn leaves behind (only when no newer turn owns the thread). `reason` names a watchdog abort (B4). */
    releaseStoppedTurn(turn: TurnContext, attempt: TurnAttempt, reason?: string): void;
    /** Whether this turn still owns its thread (activeGenerations points at its controller). */
    ownsThread(turn: TurnContext): boolean;
    stopGeneration(threadId: string): void;
    /** Sends a turn_activity heartbeat to Go for a running bridged turn or tool shell. */
    notifyActivity?(turnId: string): void;
    /**
     * B24: the per-thread tool contexts beginStream opens (subagent events, bash
     * streaming) — /turn/tool-context/open.
     */
    openToolContext?(
        turn: TurnContext,
        attempt: TurnAttempt,
        hooks: { onApprovalDecision: (toolCallId: string, decision: Record<string, unknown>) => void; onActivity?: () => void }
    ): void;
    /**
     * B24: stopGeneration's first phase (abort the controller, drop the registry
     * entry, the per-thread turn state, the foreground processes, the hooks) —
     * /turn/tool-context/close. False when nothing was registered.
     */
    closeToolContext?(threadId: string): boolean;
    /**
     * G31: a tool shell's contexts, opened at its first tool: openToolContext's
     * (subagent events, bash streaming) and the model a Task subagent runs on,
     * which a bridged turn's prepare registers. The answer lets go of them,
     * leaving any a later turn of the thread has set.
     */
    openShellContext?(
        turn: TurnContext,
        attempt: TurnAttempt,
        prepared: PreparedTurnRequest,
        hooks: { onApprovalDecision: (toolCallId: string, decision: Record<string, unknown>) => void; onActivity?: () => void }
    ): () => void;
    /** Called when a steer arrives on a Node-less Go turn while its tool shell has an active tool call. */
    onShellSteer?(threadId: string): void;
    /**
     * Lifecycle endgame F2: the bridge socket handles Go's gen abort / settle
     * frames (genFrame), so a Go turn's stop or supersede needs no
     * /turn/tool-context/close call (begin's `genFrames`).
     */
    genFrames?: boolean;
    /**
     * Lifecycle endgame F3: Go deletes a Go turn's generation at its end
     * (the bridge socket's gen delete frame → deleteGenerationFromGo);
     * finalizeTurn leaves a Go-minted controller for it.
     */
    genDelete?: boolean;
    /** Lifecycle endgame F3: the turn's controller, still registered at its end state (Go's frame did not come), deleted by Node. */
    endGeneration?(turn: TurnContext): boolean;
    /**
     * Lifecycle endgame F4: the bridge socket takes Go's finish and end
     * state as pushes (pushedCall, answered by a turn_reply frame), so a Go
     * turn's end needs no /turn/finish or /turn/end-state call (begin's
     * `finishPush`).
     */
    finishPush?: boolean;
    /**
     * Lifecycle endgame F5: the bridge socket takes Go's row ops as pushes
     * (pushedCall 'row', answered by a turn_reply frame), so a Go turn's rows
     * need no /turn/row call (begin's `rowPush`).
     */
    rowPush?: boolean;
    /**
     * Lifecycle endgame F8: the bridge socket takes the steps of a retry Go
     * runs as pushes (pushedCall 'retry', answered by a turn_reply frame), so
     * a Go retry needs no /turn/retry call (begin's `retryPush`).
     */
    retryPush?: boolean;
    /** B24: stopGeneration's row phase (markPartsStopped + message_updated), after Go's stop broadcasts. */
    settleStoppedRows?(threadId: string): void;
    /** B27: inflightAssistantMessages' row for the thread (regenerateRetryTarget's target), for a Go-executed supersede. */
    inflightMessageStorageId?(threadId: string): string | null;
    /**
     * B24: a steer Go routed for a live Go turn — steerActiveGeneration, unless
     * Node's own path would do something else (the personal main conversation's
     * fork, a generate_response on a background-resume turn): then queued:false
     * and Go hands the frame to Node unchanged.
     */
    steerAdd?(
        turn: TurnContext,
        type: string,
        userMessage: { role: UIMessage['role']; parts: UIMessage['parts'] },
        metadata: Record<string, unknown> | undefined
    ): { queued: boolean; reason?: string } | Promise<{ queued: boolean; reason?: string }>;
    /** broadcastThreadSync's side effects without the socket sends; false = the broadcast is suppressed. */
    threadSyncSideEffects(type: string, data: unknown): boolean;
    /**
     * B102: an ACP turn's permission-denial continuation (streamTurn's ACP
     * AUTO-CONTINUATION): the 'continue' user row at the active path's tail
     * and the next assistant row's ids and position — /turn/acp-continue.
     */
    acpContinue?(turn: TurnContext, attempt: TurnAttempt): { uiMessageId: string; messageStorageId: string; insertOptions: Record<string, unknown> };
    /** B102: what the Go server's ACP agents ask this process (dialogs, stored tool parts) — /acp-hooks. */
    acpHook?(op: string, body: unknown): unknown;
}

export interface GoStreamSettings {
    streamTimeoutMs: number;
    toolTimeoutMs: number;
    /** The shorter timeout once the transport has shown activity; null = none. */
    chattyTimeoutMs: number | null;
    requestHeaders: Record<string, string>;
    /** OVERFLOW_DIR: a pointer to it in context activates Read. */
    overflowDir: string;
    /** B4: history signatures thinkingBindingLedger calls stale for this turn's system prompt. */
    staleThinkingSignatures?: string[];
    /**
     * R5: with the system prompt's tail Go's, the ledger's entries for the
     * history's signatures; Go hashes the final prompt and picks the stale ones.
     */
    thinkingLedger?: ThinkingLedgerEntries;
    /** B4: turn.thinkingDisabledForGeneration at handoff. */
    thinkingDisabled?: boolean;
}

export type GoRowOp = 'first' | 'stream' | 'stopped' | 'read' | 'reindex';
/** /turn/row ops: the GoRowOps, and `touch` (go-bridge(turn-row): the abort gate and injected parts of a streaming row Go writes itself). */
type GoRowWireOp = GoRowOp | 'touch';

export interface GoRowRequest {
    op: GoRowOp;
    message?: UIMessage;
    insertOptions: Record<string, unknown> | undefined;
    reasoningEnded?: boolean;
}

/** G4b: the steer_folded frame's fold (server-go turns/steerfold.go). */
export interface GoSteerFold {
    ids: string[];
    settle: boolean;
    messageStorageId: string;
    uiMessageId: string;
}

export interface GoSteeringTake {
    steers: ModelMessage[];
    uiMessageId: string;
    messageStorageId: string;
    insertOptions: Record<string, unknown>;
}

export interface GoTurnBridgeOptions {
    /** A turn with no bridge call for this long is stopped and dropped. */
    idleTimeoutMs?: number;
    /** How long an aborted turn stays known (so Go gets `aborted`, not `unknown turn`). */
    abortedGraceMs?: number;
}

/**
 * G7 step 4: what Go sends with a /turn/tool call of a turn it entered: the
 * turn's keys, from which Node builds the tool set and the turn context.
 */
export interface GoToolShellRequest {
    threadId: string;
    model: string;
    /** The turn's tool keys as the request had them (absent / Auto / picked by hand). */
    toolKeys?: string[];
    effectiveSkillIds: string[];
    skillRequiredTools: string[];
    effectiveToolKeys: string[];
    activeTools?: string[];
    workspacePath: string | null;
    workspaceHostId: string | null;
    source?: string;
    messageStorageId: string;
    userMessageId?: string;
    visionInput?: boolean;
    /** Go's tool names for the turn, compared with the shell's catalog (logged when they differ). */
    tools?: string[];
}

export function goToolShellRequestFromWire(v: unknown): GoToolShellRequest | null {
    if (!isRecord(v) || typeof v.threadId !== 'string' || typeof v.model !== 'string' || typeof v.messageStorageId !== 'string') return null;
    const strings = (x: unknown): string[] | undefined => (Array.isArray(x) && x.every(e => typeof e === 'string') ? (x as string[]) : undefined);
    const toolKeys = strings(v.toolKeys);
    const activeTools = strings(v.activeTools);
    const tools = strings(v.tools);
    return {
        threadId: v.threadId,
        model: v.model,
        ...(toolKeys ? { toolKeys } : {}),
        effectiveSkillIds: strings(v.effectiveSkillIds) ?? [],
        skillRequiredTools: strings(v.skillRequiredTools) ?? [],
        effectiveToolKeys: strings(v.effectiveToolKeys) ?? [],
        ...(activeTools ? { activeTools } : {}),
        workspacePath: typeof v.workspacePath === 'string' ? v.workspacePath : null,
        workspaceHostId: typeof v.workspaceHostId === 'string' ? v.workspaceHostId : null,
        ...(typeof v.source === 'string' ? { source: v.source } : {}),
        messageStorageId: v.messageStorageId,
        ...(typeof v.userMessageId === 'string' ? { userMessageId: v.userMessageId } : {}),
        ...(typeof v.visionInput === 'boolean' ? { visionInput: v.visionInput } : {}),
        ...(tools ? { tools } : {}),
    };
}

/** G7 step 4: a Go-entered turn's /turn/tool shell (kept until /turn/shell/close or idle). */
interface ToolShell {
    id: string;
    turn: TurnContext;
    attempt: TurnAttempt;
    prepared: PreparedTurnRequest;
    controller: AbortController;
    aborted: boolean;
    approvalDecisions: Map<string, Record<string, unknown>>;
    timer: ReturnType<typeof setTimeout> | null;
    lastActivityAt: number;
    /** G31: lets go of the tool contexts the first tool opened (host.openShellContext). */
    release: (() => void) | null;
    /** Tool calls currently executing on this shell (keyed by toolCallId). */
    activeCalls: Set<string>;
    /** Active tool calls that have received a steer promotion notice from Go. */
    steeredCalls: Set<string>;
}

/** What /turn/tool runs a tool against: a bridged turn or a shell. */
type ToolTarget = Pick<BridgedTurn, 'turn' | 'attempt' | 'prepared' | 'controller' | 'aborted' | 'approvalDecisions'>;

function isToolShell(v: ToolShell | BridgeResponse): v is ToolShell {
    return 'prepared' in v;
}

/** An idle shell is dropped after this long (Go closes it at the turn's end). */
const TOOL_SHELL_IDLE_MS = 30 * 60_000;

interface BridgedTurn {
    id: string;
    turn: TurnContext;
    attempt: TurnAttempt;
    prepared: PreparedTurnRequest;
    /** The controller registered for this turn (turn.abortController may be replaced later only by Node's retry shell). */
    controller: AbortController;
    /** G5a: finalizeTurn left the completion-pass title to Go (the finish answers titleDue). */
    titleDue?: boolean;
    /** G5c: the after-turn steps finalizeTurn left to Go (the finish answers afterTurn). */
    afterTurnDue?: { messageId: string; steps: string[]; hostZone?: string; timeSamples?: string[] };
    aborted: boolean;
    approvalDecisions: Map<string, Record<string, unknown>>;
    /** Date.now() - performance.now() at prepare: converts Go's epoch timestamps into finalizeTurn's performance.now() base. */
    perfOffsetMs: number;
    idleTimer: ReturnType<typeof setTimeout> | null;
    onAbort: () => void;
    /** Where the assistant row goes (the steering fold moves it to a fresh row). */
    insertOptions: Record<string, unknown> | undefined;
    /** B3: tells Go the turn was stopped (the bridge socket's turn_aborted). */
    notifyAborted?: (turnId: string) => void;
    /** B3: tells Go a tool is producing output (the bridge socket's turn_activity). */
    notifyActivity?: (turnId: string) => void;
    /** go-bridge(turn-touch): tells Go parts were queued for the turn's row (turn_injected). */
    notifyInjected?: (turnId: string) => void;
    lastActivityAt: number;
    /** B4: why Go aborted the turn (Node's streamAbortReasonRef): 'max_generation_time'. */
    abortReason?: string;
    /** B24: beginStream's tool-context hooks (tool-context/open reuses them). */
    contextHooks?: { onApprovalDecision: (toolCallId: string, decision: Record<string, unknown>) => void; onActivity?: () => void };
    /** B26: the per-thread tool contexts are open (tool-context/open, or the first tool). */
    contextOpen?: boolean;
    /** B24: Go is serving this turn's stop: the release waits for tool-context/close settle. */
    stopHeld?: ReturnType<typeof setTimeout> | null;
    /** B27: Go superseded this turn: the release waits for the new turn (releaseSuperseded). */
    superseded?: boolean;
    /** C3: the compaction waiting on Go's summary call (compact's "summarize"). */
    pendingSummary?: PendingSummary;
    /** go-bridge(turn-finalize): Go is writing finalizeTurn's row; stops wait for the finish. */
    finalizing?: Promise<void>;
    /** Ends the finalize window (after the finish, or FINALIZE_HOLD_MS). */
    endFinalizing?: () => void;
    /** Lifecycle slice C: Go answered a stop gate for this turn (or Go itself is serving its stop). */
    stopClaimed?: boolean;
    /** Lifecycle slice C: the stop gate in flight; later stops wait on the same answer, in order. */
    stopGateP?: Promise<void>;
    /** Lifecycle slice D1: begin's hooks (a retry's next attempt starts with them). */
    hooks: GoTurnBeginHooks;
    /** Lifecycle slice D2: the finish's tail stays open until Go's /turn/end-state. */
    endHeld?: boolean;
}

/** Lifecycle slice D2: a finish whose end state Go writes (/turn/end-state). */
interface PendingEnd {
    id: string;
    bt: BridgedTurn;
    steerQueue: string[] | undefined;
    timer: ReturnType<typeof setTimeout> | null;
    /** Lifecycle slice D3: the completion finalizeTurn left to Go. */
    completion?: TurnCompletionByGo;
    /** Lifecycle slice D3: the context usage the finish handed Go (Node broadcasts it when Go did not). */
    contextUsage?: TurnContextUsage;
    /** Lifecycle slice D3: the context usage resolved too late for the finish — Node's, after the end state. */
    usageToNode?: boolean;
    /** Lifecycle slice D4: the terminal generation_error finalizeTurnError left to Go. */
    errorEnd?: TurnErrorEndByGo;
    /** Lifecycle endgame F3: finalize left the controller registered for Go's delete frame. */
    genLeft?: boolean;
}

/** What Go reports it broadcast for a pending end (/turn/end-state). */
interface EndReport {
    written: boolean;
    completed: boolean;
    contextUsage: boolean;
    errorSent: boolean;
}

/** Lifecycle slice D5: settleTurnEnd's decision, made in Go (/turn/end-state `settle`). */
export interface GoTurnSettle {
    aborted: boolean;
    takenOver: boolean;
    steers: string[];
    /** Go found the thread still marked generating and reset it (isGenerating false, the bare thread_generating false). */
    safetyNet: boolean;
    /** Go starts the steering follow-up (under a claim it takes once Node agrees). */
    followUp: boolean;
}

function goTurnSettleFromWire(v: unknown): GoTurnSettle | null {
    if (!isRecord(v) || !Array.isArray(v.steers)) return null;
    return {
        aborted: v.aborted === true,
        takenOver: v.takenOver === true,
        steers: v.steers.filter((x): x is string => typeof x === 'string'),
        safetyNet: v.safetyNet === true,
        followUp: v.followUp === true,
    };
}

const NOTHING_BY_GO: EndReport = { written: false, completed: false, contextUsage: false, errorSent: false };

/**
 * Lifecycle slice D3: how long a finish whose completion Go broadcasts waits
 * for the turn-end context usage (the model's capabilities); past it, Node
 * broadcasts the usage itself once it resolves, as before.
 */
const CONTEXT_USAGE_WAIT_MS = 1_000;

/** Lifecycle slice D3: Node broadcasts the completion finalizeTurn left to a Go turn that will not make it. */
function releaseCompletion(c: TurnCompletionByGo | undefined): void {
    if (!c) return;
    c.emitCompleted?.();
    void c.contextUsage
        ?.then(cu => {
            if (cu) c.emitContextUsage?.(cu);
        })
        .catch(err => console.error('[ContextUsage] Failed to broadcast context usage:', err));
}

/** Lifecycle slice D2: how long a finish waits for Go's end state before Node writes it (under FINALIZE_HOLD_MS). */
const END_STATE_HOLD_MS = 10_000;

/** C3: a compaction parked on the summary call Go makes. */
interface PendingSummary {
    id: string;
    resolve: (summary: string | null) => void;
    reject: (error: Error) => void;
    /** The compaction's final /turn/compact response, once the summary is in. */
    final: () => Promise<BridgeResponse>;
}

/** C3: the summary model is the turn's own DB-provider model, which Go builds as getAIModel does. */
function compactSummaryInGo(prepared: PreparedTurnRequest): boolean {
    return prepared.summaryIsTurnModel === true && !!prepared.summaryAiModel && !prepared.isAcpProvider && !prepared.plugin && !prepared.acp;
}

/** C3: Go strings cannot carry lone UTF-16 surrogates; such text stays with Node's own call. */
function wellFormed(s: string): boolean {
    return !/[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/.test(s);
}

/** B24: how long a Go-served stop may hold the release before Node settles it alone. */
const STOP_HOLD_MS = 15_000;

/** go-bridge(turn-finalize): how long a finalize window may defer stops without its finish. */
const FINALIZE_HOLD_MS = 15_000;

/** B4: the watchdog reasons Go reports (streamAbortReasonRef's values). */
const ABORT_REASONS: ReadonlySet<string> = new Set(['inactivity_timeout', 'tool_execution_timeout', 'max_generation_time']);

/** In-process callers of begin() (B3). */
/**
 * Lifecycle slice D1: what generateChatResponse's retry shell (executeWithRetry)
 * does in Node for a retry Go runs. Go keeps the empty-stream count, the
 * GenerationRetryBudget and the backoff; each of these is one of the shell's
 * steps, as it runs them.
 */
export interface GoRetryHost {
    /**
     * The shell's branch for this rethrow: Go's empty-stream or retryable
     * retry, or null = Node's shell takes it (token-limit compaction, the
     * image / thinking-binding rejection retries, anything rethrown as is).
     * `retryAfterMs` is getRetryAfterMs's; `errorType` the [RETRY] log's.
     */
    classify(error: unknown): { kind: 'empty' } | { kind: 'retryable'; retryAfterMs: number | null; errorType: string; isTimeout: boolean } | null;
    /** The shell's head: false = stopped or superseded (logged, and the stop's cleanup done). */
    holds(turn: TurnContext): boolean;
    /** finalizeOpenOpsForThread for the attempt that threw. */
    finalizeOpenOps(turn: TurnContext, error: unknown): void;
    /** The give-up: the cleanup, thread_generating false, generation_error, the automated turn's notice. */
    giveUp(turn: TurnContext, error: unknown, kind: 'empty' | 'retryable', streak: number, goError?: Record<string, unknown>): void;
    /**
     * The controller reset before a backoff; resolves with Go's ack of its set
     * (genSetAcked 'retry'). gid (lifecycle endgame F1): the generation Go
     * reserved for the new controller.
     */
    resetController(turn: TurnContext, gid?: number): Promise<boolean>;
    /**
     * Called when a retryable failure will retry (after `holds`, before the
     * backoff): discards an unfulfilled partial assistant row with no executed
     * or finished tool steps so retries do not stack duplicate preamble bubbles.
     */
    discardPartialOnRetry?: (turn: TurnContext, attempt: TurnAttempt, error: unknown) => boolean;
    /** After the backoff: false = stopped or superseded during it (logged). */
    holdsAfterBackoff(turn: TurnContext): boolean;
}

/**
 * G7 (c) part 2 (server-go turns/retryshell.go): Go's build of a payload
 * Node sends, compared with Node's own; Go's goes out when they agree. A
 * resetAt in `details` reads each side's clock: within 5 s is the same.
 */
export function adoptGoPayload(threadId: string, part: string, node: Record<string, unknown>, go: Record<string, unknown> | undefined): Record<string, unknown> {
    if (!go) return node;
    const nodeJson = JSON.stringify(node);
    let cmp: Record<string, unknown> = go;
    const gd = isRecord(go.details) ? go.details : undefined;
    const nd = isRecord(node.details) ? node.details : undefined;
    if (gd && nd && typeof gd.resetAt === 'string' && typeof nd.resetAt === 'string' && Math.abs(Date.parse(gd.resetAt) - Date.parse(nd.resetAt)) <= 5000) {
        cmp = { ...go, details: { ...gd, resetAt: nd.resetAt } };
    }
    const goJson = JSON.stringify(cmp);
    if (goJson === nodeJson) {
        console.log(`[GoRetry] thread ${threadId}: ${part} agrees with Go`);
        return go;
    }
    let i = 0;
    while (i < nodeJson.length && i < goJson.length && nodeJson[i] === goJson[i]) i++;
    console.warn(`[GoRetry] mismatch ${part}, thread ${threadId}: at ${i}: go ${JSON.stringify(goJson.slice(i, i + 80))}, node ${JSON.stringify(nodeJson.slice(i, i + 80))}`);
    return node;
}

/** Lifecycle slice D1: the retry counts Go sends (Go's names). */
export interface GoRetryState {
    empty: number;
    attempt: number;
    failures: number;
}

/** Lifecycle slice D1: a Go retry waiting for Go's next call (/turn/retry). */
interface PendingRetry {
    id: string;
    turn: TurnContext;
    attempt: TurnAttempt;
    error: unknown;
    kind: 'empty' | 'retryable';
    hooks: GoTurnBeginHooks;
    /** The controller reset's ack (retryable, once reset). */
    setAcked?: Promise<boolean>;
    timer: ReturnType<typeof setTimeout> | null;
}

/** Lifecycle slice D1: how long a Go retry may wait for Go's next call (the longest backoff is 60 s). */
const RETRY_HOLD_MS = 120_000;

function retryStateFromWire(v: unknown): GoRetryState {
    const n = (x: unknown) => (typeof x === 'number' && Number.isFinite(x) && x >= 0 ? Math.floor(x) : 0);
    return isRecord(v) ? { empty: n(v.empty), attempt: n(v.attempt), failures: n(v.failures) } : { empty: 0, attempt: 0, failures: 0 };
}

function adoptedRetry(state: GoRetryState): AdoptedRetryState | undefined {
    if (state.empty === 0 && state.attempt === 0 && state.failures === 0) return undefined;
    return { emptyStreamRetryCount: state.empty, consecutive: state.attempt, total: state.failures };
}

export interface GoTurnBeginHooks {
    notifyAborted?: (turnId: string) => void;
    /** Throttled to one call a second per turn. */
    notifyActivity?: (turnId: string) => void;
    /**
     * go-bridge(turn-touch): parts were queued for the turn's row. With it and
     * notifyAborted, Go skips the per-row touch (touchPush in the answer).
     */
    notifyInjected?: (turnId: string) => void;
    /**
     * Lifecycle slice D1: starts a retry attempt's Go turn (turn_run).
     * `acked` = Go has applied the set of the generation it runs on.
     */
    runTurn?: (body: Record<string, unknown>, acked: boolean) => void;
}

/** Bash / subagent activity reaches Go at most this often per turn. */
const ACTIVITY_NOTIFY_MS = 1_000;

const ROW_OPS: ReadonlySet<string> = new Set(['first', 'stream', 'stopped', 'read', 'reindex', 'touch']);
/** Row ops a stopped turn may still run (its settle and its reads). */
const ROW_OPS_AFTER_ABORT: ReadonlySet<string> = new Set(['stopped', 'read', 'reindex']);

export interface BridgeResponse {
    status: number;
    body: unknown;
}

const DEFAULT_IDLE_TIMEOUT_MS = 30 * 60_000;
const DEFAULT_ABORTED_GRACE_MS = 60_000;

/** Provider fields Go may see. Everything else (apiKey, customHeaders, account ids, ACP env) stays here. */
const PROVIDER_PUBLIC_FIELDS = ['id', 'name', 'type', 'baseURL', 'apiVersion', 'isResponseAPI', 'useMaxCompletionTokens', 'apiFormat', 'enabled'] as const;

const HTTP_TOKEN_RE = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/;

/**
 * go-bridge(turns) B5: whether Go reproduces getAIModel's customHeaders for
 * a custom provider. Go parses the same JSON and passes it as the SDK's
 * headers; it handles nothing (empty, unparsable, null — no headers) and a
 * plain object of string values with valid header names and values. Any
 * other shape (JS coercion of numbers / arrays, a fetch TypeError on a bad
 * name) keeps the turn in Node.
 */
/**
 * go-bridge(turns) B26: whether what Node's handler did with a send agrees
 * with the decision the Go server took before forwarding it. `fold` (a user
 * message while a turn ran) may also fork (the personal main conversation)
 * or fall through to a turn (the generation had just ended, or a
 * background-resume turn gives way).
 */
export function goClaimAgrees(decision: string, outcome: string): boolean {
    if (outcome === 'error' || outcome === 'none' || outcome === 'duplicate') return true;
    switch (decision) {
        case 'turn':
            return outcome === 'turn';
        case 'supersede':
            return outcome === 'supersede';
        case 'fold':
            return outcome === 'fold' || outcome === 'fork' || outcome === 'turn';
    }
    return false;
}

export function goTurnCustomHeadersPortable(raw: unknown): boolean {
    if (raw == null || raw === '') return true;
    if (typeof raw !== 'string') return false;
    let parsed: unknown;
    try {
        parsed = JSON.parse(raw);
    } catch {
        return true;
    }
    if (parsed === null) return true;
    if (typeof parsed !== 'object' || Array.isArray(parsed)) return false;
    for (const [name, value] of Object.entries(parsed as Record<string, unknown>)) {
        if (typeof value !== 'string' || !HTTP_TOKEN_RE.test(name) || name === '__proto__' || /[\r\n\0]/.test(value)) return false;
    }
    return true;
}

/**
 * go-bridge(turns) #7: whether a custom provider's customHeaders keep a turn
 * in Node. Go builds the SDK's headers as withUserAgentSuffix does
 * (normalizeHeaders, then `new Headers()`), so non-string values, top-level
 * arrays and strings, invalid names and values with CR/LF/NUL stream in Go,
 * failing with the same TypeError or sending the same latin1 bytes. Node
 * keeps what Go would not send the same way: names that are not ASCII
 * (toLowerCase), `__proto__` (dropped by normalizeHeaders, sent by the
 * useMaxCompletionTokens spread), objects with an own toString/valueOf
 * (String() throws), strings with a lone surrogate, and values with other
 * control characters (undici refuses them at dispatch).
 * ALMA_NODE_CUSTOM_HEADERS=1 keeps every non-plain shape in Node again.
 */
export function goTurnCustomHeadersBlocks(raw: unknown): boolean {
    if (process.env.ALMA_NODE_CUSTOM_HEADERS === '1') return !goTurnCustomHeadersPortable(raw);
    if (raw == null || raw === '') return false;
    if (typeof raw !== 'string') return true;
    let parsed: unknown;
    try {
        parsed = JSON.parse(raw);
    } catch {
        return false;
    }
    const unportable = (v: unknown): boolean => {
        if (typeof v === 'string') return /[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/.test(v);
        if (Array.isArray(v)) return v.some(unportable);
        if (v && typeof v === 'object') {
            if (Object.hasOwn(v, 'toString') || Object.hasOwn(v, 'valueOf')) return true;
            return Object.entries(v).some(([k, x]) => unportable(k) || unportable(x));
        }
        return false;
    };
    if (unportable(parsed)) return true;
    for (const [name, value] of Object.entries({ ...(parsed as Record<string, unknown>) })) {
        if (/[^\x00-\x7f]/.test(name) || name === '__proto__') return true;
        const s = String(value).replace(/^[\t\n\r ]+|[\t\n\r ]+$/g, '');
        if (/[\x01-\x08\x0b\x0c\x0e-\x1f\x7f]/.test(s)) return true;
    }
    return false;
}

/**
 * go-bridge(turns) #7: whether a custom provider with no baseURL keeps a turn
 * in Node. It streams in Go: server.ts getAIModel's openai-chat model
 * (createOpenAICompatible) throws TypeError "Invalid URL" from its url()
 * before any fetch, and Go's turn returns the same error; the anthropic and
 * openai-responses formats ask the SDK's default host (ANTHROPIC_BASE_URL /
 * OPENAI_BASE_URL, then api.anthropic.com / api.openai.com) in both (a ''
 * row with openai-responses throws in Node's prepare, before Go).
 * ALMA_NODE_CUSTOM_NO_BASE_URL=1 keeps them in Node.
 */
export function goTurnNoBaseURLBlocks(provider: { type?: string; baseURL?: string | null }): boolean {
    return provider.type === 'custom' && !provider.baseURL && process.env.ALMA_NODE_CUSTOM_NO_BASE_URL === '1';
}

/**
 * go-bridge(turns) #7: whether a manual proxy whose port is not an integer
 * (8080.5 survives normalizeProxySettings) keeps a turn in Node. An http(s)
 * proxy streams in Go: undici's ProxyAgent cannot parse http://host:8080.5,
 * so networkFetch throws TypeError "Invalid URL" (ERR_INVALID_URL) before any
 * request, and Go's LLMFetch fails the same way (errInvalidProxyURL); a
 * loopback provider never takes the proxy in either. A socks5 proxy takes
 * the port as a number and fails in net.connect, inside undici's retries, so
 * it stays in Node, and so does everything with ALMA_NODE_PROXY_PORT=1.
 */
export function goTurnProxyPortBlocks(proxy: { enabled?: boolean; type?: string; host?: string; port?: number }): boolean {
    if (!proxy.enabled || !proxy.host || Number.isInteger(proxy.port)) return false;
    if (process.env.ALMA_NODE_PROXY_PORT === '1') return true;
    return proxy.type === 'socks5';
}

export function publicProviderConfig(provider: unknown): Record<string, unknown> | null {
    if (!provider || typeof provider !== 'object') return null;
    const p = provider as Record<string, unknown>;
    const out: Record<string, unknown> = {};
    for (const key of PROVIDER_PUBLIC_FIELDS) {
        if (p[key] !== undefined) out[key] = p[key];
    }
    out.hasCustomHeaders = typeof p.customHeaders === 'string' && p.customHeaders.trim() !== '';
    return out;
}

/**
 * Deep copy into plain JSON: bytes become base64 strings (what the AI SDK
 * accepts as DataContent), URLs strings, Maps objects, Sets arrays; functions
 * are dropped, cycles cut. An undefined field is null, or left out with
 * `asJson` (what JSON.stringify does: a tool's output, which Node mode
 * persists and shows the model as JSON).
 */
export function toWire(value: unknown, seen: WeakSet<object> = new WeakSet(), asJson = false): unknown {
    if (value === null || value === undefined) return value ?? null;
    const t = typeof value;
    if (t === 'string' || t === 'boolean') return value;
    if (t === 'number') return Number.isFinite(value) ? value : null;
    if (t === 'bigint') return String(value);
    if (t === 'function' || t === 'symbol') return undefined;
    if (value instanceof Uint8Array) return Buffer.from(value.buffer, value.byteOffset, value.byteLength).toString('base64');
    if (value instanceof ArrayBuffer) return Buffer.from(value).toString('base64');
    if (value instanceof URL) return value.href;
    if (value instanceof Date) return value.toISOString();
    const obj = value as object;
    if (seen.has(obj)) return undefined;
    seen.add(obj);
    try {
        if (Array.isArray(obj)) return obj.map(v => toWire(v, seen, asJson) ?? null);
        if (obj instanceof Map) {
            const out: Record<string, unknown> = {};
            for (const [k, v] of obj) {
                if (asJson && v === undefined) continue;
                const w = toWire(v, seen, asJson);
                if (w !== undefined) out[String(k)] = w;
            }
            return out;
        }
        if (obj instanceof Set) return [...obj].map(v => toWire(v, seen, asJson) ?? null);
        if (obj instanceof Error) return serializeError(obj);
        const out: Record<string, unknown> = {};
        for (const [k, v] of Object.entries(obj)) {
            if (asJson && v === undefined) continue;
            const w = toWire(v, seen, asJson);
            if (w !== undefined) out[k] = w;
        }
        return out;
    } finally {
        seen.delete(obj);
    }
}

function serializeError(error: unknown): { message: string; name?: string } {
    if (error instanceof Error) return { message: error.message, name: error.name };
    return { message: String(error) };
}

/**
 * Rebuilds the error Go reports (`{message, name?, statusCode?, ..., originalError?}`) as an Error the error paths classify by message.
 * A RetryError's lastError is an Error as the AI SDK's is: formatGenerationError formats it as one
 * (a plain object came out as its JSON), and isTokenLimitError reads only its narrow fields, never the
 * requestBodyValues Go now sends with it. ALMA_NODE_TURN_ERROR_DETAIL=1 leaves it a plain object again.
 */
export function deserializeError(raw: unknown): Error {
    if (raw instanceof Error) return raw;
    if (typeof raw === 'string') return new Error(raw);
    const r = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>;
    const err = new Error(typeof r.message === 'string' ? r.message : 'Generation failed');
    const lastErrorAsError = process.env.ALMA_NODE_TURN_ERROR_DETAIL !== '1';
    for (const [k, v] of Object.entries(r)) {
        if (k === 'message' || k === 'stack') continue;
        if (k === 'name' && typeof v === 'string') err.name = v;
        else if (k === 'originalError' || k === 'cause' || (k === 'lastError' && lastErrorAsError && v && typeof v === 'object')) (err as any)[k] = deserializeError(v);
        else (err as any)[k] = v;
    }
    return err;
}

/** The plain value Go marks on a captured stream error that was not an Error. */
export function capturedPlainValue(raw: unknown): Record<string, unknown> | undefined {
    if (!raw || typeof raw !== 'object') return undefined;
    const value = (raw as Record<string, unknown>).value;
    return value && typeof value === 'object' && !Array.isArray(value) ? (value as Record<string, unknown>) : undefined;
}

function plainNumberMap(raw: unknown): Map<string, number> {
    const out = new Map<string, number>();
    if (!raw || typeof raw !== 'object') return out;
    for (const [k, v] of Object.entries(raw as Record<string, unknown>)) {
        if (typeof v === 'number' && Number.isFinite(v)) out.set(k, v);
    }
    return out;
}

/**
 * Go's outcome -> StreamTurnOutcome. Timestamps arrive as epoch ms and go back
 * to the performance.now() base finalizeTurn measures against.
 */
export function deserializeOutcome(raw: Record<string, unknown>, perfOffsetMs: number): StreamTurnOutcome {
    const toPerf = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v - perfOffsetMs : null);
    const tracker = (raw.toolTimingTracker && typeof raw.toolTimingTracker === 'object' ? raw.toolTimingTracker : {}) as Record<string, unknown>;
    const startTimestamps = plainNumberMap(tracker.startTimestamps);
    const startTimes = new Map<string, number>();
    for (const [id, ts] of startTimestamps) startTimes.set(id, ts - perfOffsetMs);
    return {
        messageStorageId: String(raw.messageStorageId ?? ''),
        uiMessageId: String(raw.uiMessageId ?? ''),
        liveCompaction: (raw.liveCompaction as StreamTurnOutcome['liveCompaction']) ?? null,
        toolTimingTracker: { startTimes, startTimestamps, durations: plainNumberMap(tracker.durations) },
        firstTokenTimestamp: toPerf(raw.firstTokenAtMs),
        lastStreamTimestamp: toPerf(raw.lastStreamAtMs),
        almaNotificationOverview: typeof raw.almaNotificationOverview === 'string' ? raw.almaNotificationOverview : undefined,
        totalUsage: (raw.totalUsage as StreamTurnOutcome['totalUsage']) ?? undefined,
        allSteps: Array.isArray(raw.allSteps) ? raw.allSteps : [],
        ...(typeof raw.peakTokensPerSecond === 'number' && Number.isFinite(raw.peakTokensPerSecond) && raw.peakTokensPerSecond > 0
            ? { peakTokensPerSecond: raw.peakTokensPerSecond }
            : {}),
        cacheWriteInputTokens: typeof raw.cacheWriteInputTokens === 'number' ? raw.cacheWriteInputTokens : undefined,
        ...(Array.isArray(raw.loadedTools) ? { loadedTools: raw.loadedTools.filter((s): s is string => typeof s === 'string') } : {}),
        ...(raw.usageRecordByGo === true ? { usageRecordByGo: true } : {}),
        ...(raw.archiveByGo === true ? { archiveByGo: true } : {}),
        ...(raw.titleByGo === true ? { titleByGo: { due: false } } : {}),
        ...(Array.isArray(raw.afterTurnByGo)
            ? { afterTurnByGo: { offered: raw.afterTurnByGo.filter((s): s is string => typeof s === 'string'), due: [] } }
            : {}),
        ...(raw.finalizeByGo && typeof raw.finalizeByGo === 'object'
            ? { finalizeByGo: { written: (raw.finalizeByGo as Record<string, unknown>).written === true } }
            : {}),
        ...(raw.endStateByGo === true ? { endStateByGo: { deferred: false } } : {}),
        ...(raw.completedByGo === true ? { completedByGo: {} } : {}),
        ...(raw.traceByGo === true
            ? {
                  traceByGo: true,
                  ...(typeof raw.turnEndReason === 'string' ? { turnEndReason: raw.turnEndReason } : {}),
                  ...(raw.turnEndReasonTraced === true ? { turnEndReasonTraced: true } : {}),
              }
            : {}),
    };
}

/** B7: mcp-client.ts MCP_TOOL_META (Symbol.for, so this module needs no MCP import). */
const MCP_TOOL_META = Symbol.for('alma.mcpTool');
/** tools/nativeTool.ts NATIVE_TOOL. */
const NATIVE_TOOL = Symbol.for('alma.nativeTool');
/** tools/ptcExecutorTool.ts PTC_EXECUTOR. */
const PTC_EXECUTOR = Symbol.for('alma.ptcExecutor');
/** B10: pluginTools.ts PLUGIN_TOOL_META (Symbol.for, likewise). */
const PLUGIN_TOOL_META = Symbol.for('alma.pluginTool');
// G7 4.3 step 3 part 3: a turnId Go minted (crypto.randomUUID's form).
const GO_TURN_ID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;

/**
 * go-bridge(turns) B10: the first selected tool a Go turn cannot run, as the
 * `tool:<name>` reason, or null. Built-in tools and run_script run in Node
 * through /turn/tool; MCP tools (B7) run in Go or through /turn/tool; plugin
 * tools (B10) run through /turn/tool, i.e. the same wrapToolsWithHooks
 * wrapper a Node turn's SDK calls. Anything else (an unknown tool object)
 * keeps the turn in Node.
 */
export function goTurnToolBlocker(tools: Record<string, any> | undefined, builtInNames: ReadonlySet<string> | Record<string, unknown>): string | null {
    const isBuiltIn = (name: string) => (builtInNames instanceof Set ? builtInNames.has(name) : Object.prototype.hasOwnProperty.call(builtInNames, name));
    for (const name of Object.keys(tools ?? {})) {
        if (name === 'run_script') continue;
        const t = tools?.[name];
        if (t && typeof t === 'object' && (t[MCP_TOOL_META] || t[PLUGIN_TOOL_META])) continue;
        if (!isBuiltIn(name)) return `tool:${name}`;
    }
    return null;
}

/**
 * go-bridge(turns) b3: whether a JSON schema uses "patternProperties"
 * anywhere. The hermes middleware's input coercion runs those keys as JS
 * regexes, which Go's RE2 may not express, so such turns stay in Node.
 */
export function goTurnSchemaDeclaresPatternProperties(schema: unknown, depth = 0): boolean {
    if (depth > 64 || !schema || typeof schema !== 'object') return false;
    if (Array.isArray(schema)) return schema.some((v) => goTurnSchemaDeclaresPatternProperties(v, depth + 1));
    for (const [k, v] of Object.entries(schema as Record<string, unknown>)) {
        if (k === 'patternProperties') return true;
        if (goTurnSchemaDeclaresPatternProperties(v, depth + 1)) return true;
    }
    return false;
}

/**
 * go-bridge(turns) b3: what keeps a hermes-wrapped turn (tools, no native
 * function calling) in Node: a tool schema that cannot be converted, or one
 * with patternProperties.
 */
export async function goTurnHermesBlocker(tools: Record<string, any>): Promise<string | null> {
    for (const t of Object.values(tools)) {
        let schema: unknown;
        try {
            schema = await asSchema(t?.inputSchema).jsonSchema;
        } catch {
            return 'b3:no-function-calling';
        }
        if (goTurnSchemaDeclaresPatternProperties(schema)) return 'b3:no-function-calling:pattern-properties';
    }
    return null;
}

/**
 * One tool's definition as the model sees it (no execute closure). B7: with
 * `safetyMode` (Go calls MCP directly this turn), an MCP tool carries
 * `mcp: {server, tool | resource, safetyMode}`.
 */
export async function toolSchemas(
    tools: Record<string, any> | undefined,
    safetyMode?: (toolName: string) => string,
    native?: { safetyMode: (toolName: string) => string; allowed: (kind: string) => boolean },
    builtinKey?: (name: string, tool: unknown) => Promise<string | undefined>
): Promise<Array<Record<string, unknown>>> {
    if (!tools) return [];
    const out: Array<Record<string, unknown>> = [];
    for (const [name, t] of Object.entries(tools)) {
        if (!t || typeof t !== 'object') continue;
        // go-bridge(turntools): Go fills in a catalog built-in's definition.
        const key = builtinKey ? await builtinKey(name, t) : undefined;
        const entry: Record<string, unknown> = key ? { name, builtin: key } : { name, type: typeof t.type === 'string' ? t.type : 'function' };
        if (!key) {
            if (typeof t.description === 'string') entry.description = t.description;
            try {
                entry.inputSchema = toWire(await asSchema(t.inputSchema).jsonSchema);
            } catch (err) {
                entry.inputSchema = { type: 'object', properties: {} };
                console.warn(`[GoTurn] tool ${name}: input schema could not be converted:`, err);
            }
            if (t.type === 'provider') {
                if (typeof t.id === 'string') entry.id = t.id;
                if (t.args !== undefined) entry.args = toWire(t.args);
            }
            if (typeof t.strict === 'boolean') entry.strict = t.strict;
            if (t.providerOptions !== undefined) entry.providerOptions = toWire(t.providerOptions);
        }
        const mcp = safetyMode ? t[MCP_TOOL_META] : undefined;
        if (isRecord(mcp)) entry.mcp = { ...mcp, safetyMode: safetyMode!(name) };
        const kind = native ? t[NATIVE_TOOL] : undefined;
        // Hashline mode's Edit is tagged EditHashline (edit.ts).
        if (typeof kind === 'string' && (kind === name || (kind === 'EditHashline' && name === 'Edit')) && native!.allowed(kind))
            entry.native = { kind, safetyMode: native!.safetyMode(name) };
        out.push(entry);
    }
    return out;
}

/** The serializable PreparedTurnRequest fields (B1 result), with the provider reduced to public config. */
function preparedForWire(prepared: PreparedTurnRequest, perfOffsetMs: number, applyCompaction = false): Record<string, unknown> {
    return {
        providerId: prepared.providerId,
        modelId: prepared.modelId,
        provider: publicProviderConfig(prepared.provider),
        effectiveProviderType: prepared.effectiveProviderType,
        effectiveToolKeys: prepared.effectiveToolKeys,
        initialActiveTools: prepared.initialActiveTools ?? null,
        usedMemories: toWire(prepared.usedMemories),
        systemPrompt: prepared.systemPrompt,
        systemWithCache: toWire(prepared.systemWithCache),
        effectiveSkillIds: prepared.effectiveSkillIds,
        turnStartedAtMs: prepared.turnStartedAtMs,
        autoCompactSettings: toWire(prepared.autoCompactSettings),
        contextWindow: prepared.contextWindow ?? null,
        uiMessagesForCompaction: toWire(prepared.uiMessagesForCompaction),
        turnVisionInput: prepared.turnVisionInput ?? null,
        // As JSON: the provider request JSON.stringifies these, so a tool
        // output's undefined field is left out, never sent as null.
        modelMessages: toWire(prepared.modelMessages, undefined, true),
        insertOptions: toWire(prepared.insertOptions),
        modelSupportsReasoning: prepared.modelSupportsReasoning,
        modelServiceTiers: prepared.modelServiceTiers ?? null,
        providerOptions: toWire(prepared.providerOptions),
        usesNativeContextManagement: prepared.usesNativeContextManagement,
        useWireSafeBinaryCompactionEstimate: prepared.useWireSafeBinaryCompactionEstimate,
        compactOutputLimit: prepared.compactOutputLimit ?? null,
        compactOverhead: compactOverheadForWire(prepared),
        // go-bridge(compaction) C3: Go may make the mid-turn summary call (the turn's own DB-provider model).
        compactSummaryInGo: compactSummaryInGo(prepared),
        // go-bridge(compaction) C4: Go may apply a mid-turn compaction itself
        // (it archives to this store, then calls /turn/compact with "apply").
        ...(applyCompaction ? { compactionArchive: { root: compactionArchiveRoot(), enabled: compactionArchiveEnabled() } } : {}),
        isGeminiTextModel: prepared.isGeminiTextModel,
        promptCacheInGo: prepared.promptCacheInGo === true,
        thoughtSignaturesInGo: prepared.thoughtSignaturesInGo === true,
        // go-bridge(turncontexts), request build R1: Go places (and saves) the turn contexts.
        ...(prepared.turnContextsInGo ? { turnContexts: toWire(prepared.turnContextsInGo) } : {}),
        aiModelInGo: prepared.aiModelInGo === true,
        hasCalledOtherToolsInSession: prepared.hasCalledOtherToolsInSession,
        isAcpProvider: prepared.isAcpProvider,
        maxOutputTokens: prepared.maxOutputTokens ?? null,
        // go-bridge(turnmaxout), request build R2: Go works maxOutputTokens out from these.
        ...(prepared.maxOutputTokensInGo ? { maxOutputTokensInGo: prepared.maxOutputTokensInGo } : {}),
        ...(prepared.providerOptionsInGo ? { providerOptionsInGo: prepared.providerOptionsInGo } : {}),
        // go-bridge(turnhistory), request build R4: Go converts the history from
        // turn-history.ts's bridge body (modelMessages is [] until then).
        ...(prepared.historyInGo ? { historyInGo: prepared.historyInGo } : {}),
        // G7c: the prepareId Go built its own request under, and Node's edits since.
        ...(prepared.goPrepare ? { goPrepare: prepared.goPrepare } : {}),
        // go-bridge(turnpresend), request build R7a: Go compacts before the send (turns/presend.go).
        ...(prepared.presendInGo ? { presendInGo: prepared.presendInGo } : {}),
        // go-bridge(turnsystemtail), request build R5: Go appends the system prompt's tail.
        ...(prepared.systemTailInGo ? { systemTailInGo: prepared.systemTailInGo } : {}),
        // go-bridge(turntoolcatalog), request build R6: Go decides Gemini's AttemptCompletion.
        ...(prepared.attemptCompletionInGo ? { attemptCompletionInGo: prepared.attemptCompletionInGo } : {}),
        // go-bridge(turns) B6: the openrouter model setting and whether mid-turn compaction can run.
        disableParallelToolCalls: prepared.disableParallelToolCalls === true,
        hasSummaryModel: !!prepared.summaryAiModel,
        aihubmixResponses: prepared.aihubmixResponses === true,
        hermesToolMiddleware: prepared.hermesToolMiddleware === true,
        // B102: an ACP turn's agent (the Go server spawns it).
        ...(prepared.acp ? { acp: toWire(prepared.acp) } : {}),
        ...(prepared.plugin ? { plugin: toWire(prepared.plugin) } : {}),
        /** performance.now() base turned into epoch ms (time-to-first-token is measured from it). */
        generationRequestedAtMs: prepared.generationRequestedAt + perfOffsetMs,
    };
}

/**
 * What prepareStepCompaction's fixed overhead is made of, so a Go turn prices
 * it for any active tool set without asking: the system prompt's estimate, the
 * overhead prepare remembered for the thread, and each selectedTools entry as
 * `[name, length of "name":<JSON>, CJK characters in it]` (length -1: an entry
 * JSON.stringify leaves out). `tools` is null without selectedTools; the whole
 * thing is null when a tool cannot be stringified (Node then decides).
 */
export function compactOverheadForWire(prepared: PreparedTurnRequest): Record<string, unknown> | null {
    let tools: Array<[string, number, number]> | null = null;
    if (prepared.selectedTools) {
        tools = [];
        try {
            for (const [name, tool] of Object.entries(prepared.selectedTools)) {
                const json = JSON.stringify(tool);
                if (json === undefined) {
                    tools.push([name, -1, 0]);
                    continue;
                }
                const entry = `${JSON.stringify(name)}:${json}`;
                tools.push([name, entry.length, countCjkChars(entry)]);
            }
        } catch {
            return null;
        }
    }
    return {
        systemPromptTokens: estimateTokensFromText(prepared.systemPrompt),
        remembered: typeof prepared.fixedOverheadAtPrepare === 'number' ? prepared.fixedOverheadAtPrepare : null,
        tools,
    };
}

function isRecord(v: unknown): v is Record<string, unknown> {
    return !!v && typeof v === 'object' && !Array.isArray(v);
}

/** Options as JSON can carry them (sourceClient is a socket and never crosses). */
function optsFromWire(raw: unknown): GenerateChatResponseOptions | undefined {
    if (!isRecord(raw)) return undefined;
    const { sourceClient: _drop, ...rest } = raw;
    return rest as GenerateChatResponseOptions;
}

function toWireRecord(v: unknown): Record<string, unknown> {
    const w = toWire(v);
    return isRecord(w) ? w : {};
}

/** The Node loop's Recall bookkeeping: memories a Recall returned are the turn's used memories. */
function recordRecalledMemories(prepared: PreparedTurnRequest, output: unknown): void {
    const memories = isRecord(output) && Array.isArray(output.memories) ? output.memories : null;
    if (!memories) return;
    for (const m of memories) {
        if (!isRecord(m) || typeof m.id !== 'string') continue;
        if (!prepared.usedMemories.some(u => u.id === m.id)) {
            prepared.usedMemories.push({ id: m.id, content: typeof m.content === 'string' ? m.content : String(m.content ?? '') });
        }
    }
}

function isAsyncIterable(v: unknown): v is AsyncIterable<unknown> {
    return !!v && typeof (v as any)[Symbol.asyncIterator] === 'function';
}

export class GoTurnBridge {
    private readonly turns = new Map<string, BridgedTurn>();
    /** G7 step 4: Go-entered turns' tool shells, by Go's turn id (the build in flight shared). */
    private readonly shells = new Map<string, Promise<ToolShell | null>>();
    /** Resolved live tool shells (for synchronous thread activity heartbeats). */
    private readonly liveShells = new Map<string, ToolShell>();
    /** B28: every controller a bridged turn ran on (the mirror readers' "is this a Go turn"). */
    private readonly bridgedControllers = new WeakSet<object>();

    /** B28: whether this controller is (or was) a Go-bridged turn's. */
    isBridgedController(controller: object | undefined): boolean {
        return !!controller && this.bridgedControllers.has(controller);
    }
    /** B24: turns whose stop the Go server serves, held until its tool-context/close settle. */
    private readonly held = new Map<string, BridgedTurn>();
    /** go-bridge(turn-finalize): threads whose Go turn is in its finalize window. */
    // G6a: each open / close reaches Go (stop_hold), which leaves the thread's stops to Node meanwhile.
    private readonly finalizingThreads = new NotifyingMap<string, Promise<void>>(threadId => this.host.stopHoldChanged?.(threadId));
    /** Lifecycle slice D1: Go retries between a failed attempt's finish and the next attempt. */
    private readonly retries = new Map<string, PendingRetry>();
    /** Lifecycle slice D2: finishes waiting for Go's end state. */
    private readonly ends = new Map<string, PendingEnd>();
    private readonly idleTimeoutMs: number;
    private readonly abortedGraceMs: number;

    constructor(
        private readonly host: GoTurnHost,
        options: GoTurnBridgeOptions = {}
    ) {
        this.idleTimeoutMs = options.idleTimeoutMs ?? DEFAULT_IDLE_TIMEOUT_MS;
        this.abortedGraceMs = options.abortedGraceMs ?? DEFAULT_ABORTED_GRACE_MS;
    }

    /** Live bridged turns (tests, diagnostics). */
    get size(): number {
        return this.turns.size;
    }

    has(turnId: string): boolean {
        return this.turns.has(turnId);
    }

    /**
     * B27: the bridged turn that owns this thread's live generation (not
     * aborted, activeGenerations points at its controller), or null.
     */
    liveTurnId(threadId: string): string | null {
        for (const bt of this.turns.values()) {
            if (bt.turn.threadId === threadId && !bt.aborted && this.host.ownsThread(bt.turn)) return bt.id;
        }
        return null;
    }

    async prepare(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.threadId !== 'string' || !body.threadId || typeof body.model !== 'string' || !body.model) {
            return { status: 400, body: { error: 'threadId and model are required' } };
        }
        const { threadId, model } = body;
        let userMessage: { role: UIMessage['role']; parts: UIMessage['parts'] } | null = null;
        if (body.userMessage != null) {
            const um = body.userMessage;
            if (!isRecord(um) || typeof um.role !== 'string' || !Array.isArray(um.parts)) {
                return { status: 400, body: { error: 'userMessage must be {role, parts}' } };
            }
            userMessage = { role: um.role as UIMessage['role'], parts: um.parts as UIMessage['parts'] };
        }
        return this.begin(threadId, model, userMessage, optsFromWire(body.opts));
    }

    /**
     * Starts a turn for Go (B3: called in-process where Node would call
     * generateChatResponse; `prepare` is the HTTP form). The answer is
     * prepare's.
     */
    async begin(
        threadId: string,
        model: string,
        userMessage: { role: UIMessage['role']; parts: UIMessage['parts'] } | null,
        opts: GenerateChatResponseOptions | undefined,
        hooks: GoTurnBeginHooks = {}
    ): Promise<BridgeResponse> {
        const reason = this.host.classifyTurn(threadId, model, opts);
        if (reason) return { status: 200, body: { kind: 'node', reason } };

        const turn = await this.host.prepareTurn(threadId, model, userMessage, opts);
        // B31: Go's ack of prepareTurn's set, in parallel with the request prep.
        const setAcked = (this.host.genSetAcked?.(turn) ?? Promise.resolve()).catch(err => console.warn('[GoTurn] gen set ack failed:', err));
        return this.beginAttempt(turn, hooks, setAcked);
    }

    /**
     * begin's second half: one attempt of a prepared turn (the first, or
     * Lifecycle slice D1: a retry Go runs). `retry` = the retry counts the
     * attempt goes on from: an adopted turn's shell starts from them, and the
     * go body carries them back to Go.
     */
    private async beginAttempt(
        turn: TurnContext,
        hooks: GoTurnBeginHooks,
        setAcked: Promise<unknown>,
        retry?: { state: GoRetryState; progressed: boolean }
    ): Promise<BridgeResponse> {
        const { threadId } = turn;
        const adoptRetry = retry ? adoptedRetry({ ...retry.state, attempt: retry.progressed ? 0 : retry.state.attempt }) : undefined;
        // executeGeneration's per-attempt resets.
        turn.capturedStreamError = null;
        turn.perf.phaseMark = Date.now();
        const attempt: TurnAttempt = {
            sentImages: false,
            messageStorageId: undefined,
            retryReplacementStorageId: null,
            activeProviderId: undefined,
            goDriven: true,
        };

        let prepared: PreparedTurnRequest | null;
        try {
            prepared = await this.host.runInTurnContext(turn, attempt, null, () => this.host.prepareTurnRequest(turn, attempt));
        } catch (error) {
            // Node's error path (finalizeTurnError + the retry shell) owns it from here.
            this.adopt({ turn, attempt, first: { error }, retry: adoptRetry });
            return { status: 200, body: { kind: 'node', reason: 'prepare-error', adopted: true } };
        }
        if (prepared === null) {
            // The image shortcut ran the attempt; the shell's `finally` still has to run.
            await this.host
                .adoptTurn({ turn, attempt, first: { prepared: null }, retry: adoptRetry })
                .catch(err => console.error('[GoTurn] image turn settle failed:', err));
            return { status: 200, body: { kind: 'done', threadId, savedUserMessageId: turn.savedUserMessageId ?? null } };
        }
        let lateReason: string | null;
        try {
            lateReason = await this.host.classifyPrepared(turn, prepared);
        } catch (error) {
            console.warn('[GoTurn] classifyPrepared failed, the turn stays in Node:', error);
            lateReason = 'classify-error';
        }
        if (lateReason) {
            this.adopt({ turn, attempt, first: { prepared }, retry: adoptRetry });
            return { status: 200, body: { kind: 'node', reason: lateReason, adopted: true } };
        }

        // B31: the stream starts on a generation Go has applied.
        await setAcked;
        // G7 4.3 step 3 part 3: the turn runs on the id Go minted at
        // turn_prompt (once: a later begin of this prepare mints its own).
        const goTurnId = prepared.goTurnId;
        prepared.goTurnId = undefined;
        const id = typeof goTurnId === 'string' && GO_TURN_ID_RE.test(goTurnId) && !this.turns.has(goTurnId) ? goTurnId : crypto.randomUUID();
        const controller = turn.abortController;
        this.bridgedControllers.add(controller);
        const bt: BridgedTurn = {
            id,
            turn,
            attempt,
            prepared,
            controller,
            aborted: false,
            approvalDecisions: new Map(),
            perfOffsetMs: Date.now() - performance.now(),
            idleTimer: null,
            onAbort: () => this.onTurnAborted(bt),
            insertOptions: prepared.insertOptions as Record<string, unknown> | undefined,
            notifyAborted: hooks.notifyAborted,
            notifyActivity: hooks.notifyActivity,
            notifyInjected: hooks.notifyInjected,
            lastActivityAt: 0,
            hooks,
        };
        bt.contextHooks = {
            // As JSON keeps it: toWire would send reason: undefined as null, and
            // the Node loop's part has no reason key then.
            onApprovalDecision: (toolCallId, decision) => bt.approvalDecisions.set(toolCallId, JSON.parse(JSON.stringify(decision))),
            onActivity: () => this.onTurnActivity(bt),
        };
        const started = this.host.beginStream(turn, attempt, prepared, bt.contextHooks);
        // B26: a host with openToolContext leaves the contexts to Go's
        // tool-context/open (or the first tool); one without opened them above.
        bt.contextOpen = !this.host.openToolContext;
        this.turns.set(id, bt);
        controller.signal.addEventListener('abort', bt.onAbort, { once: true });
        this.touch(bt);
        if (controller.signal.aborted) this.onTurnAborted(bt);
        const mcpDirect = this.host.mcpDirect?.(turn, prepared) ?? null;
        const nativeTools = this.host.nativeTools?.(turn, prepared) ?? null;
        // G178: the Go turn acks and gates each call on Go's personal agent.
        const personalGate = this.host.personalGate?.(turn) ?? null;
        // G3c step 3: with Go answering the Task's begin, run-setup's per-turn half goes along.
        const nativeTask = nativeTools && isRecord(nativeTools.task) ? nativeTools.task : null;
        if (nativeTask && isRecord(nativeTask.begin) && nativeTask.run === true && this.host.taskSetup && prepared.selectedTools?.Task) {
            try {
                const setup = await this.host.runInTurnContext(turn, attempt, prepared, () => this.host.taskSetup!(threadId));
                if (setup) nativeTask.setup = toWire(setup);
            } catch (err) {
                console.warn('[GoTurn] task setup template failed; run-setup answers each run:', err);
            }
        } else if (process.env.ALMA_GO_BRIDGE_TRACE === '1' && prepared.selectedTools?.Task) {
            console.log(`[GoTaskRun] no task setup: begin=${isRecord(nativeTask?.begin)} run=${nativeTask?.run === true} host=${!!this.host.taskSetup}`);
        }

        return {
            status: 200,
            body: {
                kind: 'go',
                turnId: id,
                threadId,
                savedUserMessageId: turn.savedUserMessageId ?? null,
                messageStorageId: started.messageStorageId,
                uiMessageId: started.uiMessageId,
                // G4b: a plain generate_response does not fold into a background-resume turn.
                ...(turn.opts?.source === 'background-resume' ? { bgResume: true } : {}),
                // go-bridge(turn-trace): Go starts, steps and finalizes the op itself.
                ...(started.traceByGo ? { traceByGo: true } : {}),
                // go-bridge(turn-touch): aborts and injected parts reach Go by push.
                ...(hooks.notifyAborted && hooks.notifyInjected ? { touchPush: true } : {}),
                // go-bridge(tool-context-lazy): every Node tool entry opens the
                // contexts at its first call (openContexts), so Go need not open them.
                ...(this.host.openToolContext ? { lazyContexts: true } : {}),
                // Lifecycle endgame F2: Go stops / supersedes this turn by frame (genFrame).
                ...(this.host.genFrames && this.host.closeToolContext ? { genFrames: true } : {}),
                // Lifecycle endgame F3: Go deletes this turn's generation at its end.
                ...(this.host.genDelete && this.host.endGeneration ? { genDelete: true } : {}),
                // Lifecycle endgame F4: Go pushes this turn's finish and end state.
                ...(this.host.finishPush ? { finishPush: true } : {}),
                // Lifecycle endgame F5: Go pushes this turn's row ops.
                ...(this.host.rowPush && this.host.writeRow ? { rowPush: true } : {}),
                // Lifecycle endgame F8: Go pushes the steps of this turn's retry.
                ...(this.host.retryPush && this.host.retry ? { retryPush: true } : {}),
                // Lifecycle slice C: the finalize window is Go's; finalizeTurn's
                // ingredients as of now (Go asks /turn/finalize only for a
                // side-channel result or selections a tool changed).
                ...(this.host.stopGate && this.host.finalizeIngredients ? { finalizeWindow: this.beginIngredients(bt) } : {}),
                retryReplacementStorageId: attempt.retryReplacementStorageId,
                // Auto tool selection: Go reports the tools the turn ended with
                // active (outcome.loadedTools, activeToolSet.ts turnLoadedTools).
                ...(turn.opts?.toolKeys?.includes('__auto__') ? { stickyTools: true } : {}),
                // Lifecycle slice D1: the counts this retry attempt goes on from.
                ...(retry ? { retry: { ...retry.state, ...(retry.progressed ? { progressed: true } : {}) } } : {}),
                workspacePath: turn.workspacePath,
                workspaceHostId: turn.workspaceHostId,
                ...preparedForWire(prepared, bt.perfOffsetMs, !!this.host.applyStepCompaction),
                // R7a: a turn stopped during prepare sends nothing, so it
                // compacts nothing; and the stop already wrote the thread idle,
                // which the runner's isGenerating write must not undo.
                ...(prepared.presendInGo && controller.signal.aborted ? { presendInGo: undefined } : {}),
                ...(this.host.streamSettings?.(turn, prepared) ?? {}),
                ...(mcpDirect ? { mcpDirect } : {}),
                ...(nativeTools ? { nativeTools } : {}),
                ...(personalGate ? { personalGate } : {}),
                tools: await toolSchemas(
                    prepared.selectedTools,
                    mcpDirect ? name => this.host.toolSafetyMode?.(name) ?? 'exact' : undefined,
                    nativeTools
                        ? {
                              safetyMode: name => this.host.toolSafetyMode?.(name) ?? 'exact',
                              allowed: kind => this.host.nativeToolAllowed?.(kind, nativeTools) ?? true,
                          }
                        : undefined,
                    this.host.builtinToolKey ? (name, tool) => this.host.builtinToolKey!(name, tool) : undefined
                ),
            },
        };
    }

    /** The chat a bridge call works for: its threadId, else its turn's. */
    sessionOf(body: unknown): string | undefined {
        if (!isRecord(body)) return undefined;
        if (typeof body.threadId === 'string' && body.threadId) return body.threadId;
        return typeof body.turnId === 'string' ? (this.turns.get(body.turnId)?.turn.threadId ?? this.liveShells.get(body.turnId)?.turn.threadId) : undefined;
    }

    async tool(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.turnId !== 'string' || typeof body.toolCallId !== 'string' || typeof body.toolName !== 'string') {
            return { status: 400, body: { error: 'turnId, toolCallId and toolName are required' } };
        }
        const call = body as Record<string, unknown> & { turnId: string; toolCallId: string; toolName: string };
        const bt = this.turns.get(call.turnId);
        if (!bt) {
            if (call.shell !== undefined) return this.shellTool(call);
            return { status: 404, body: { error: 'unknown turn' } };
        }
        await this.visitRearview(bt, call.rearview);
        if (bt.aborted) return { status: 200, body: { aborted: true, error: 'Generation stopped' } };
        this.touch(bt);
        return this.execTool(
            bt,
            call,
            () => this.touch(bt),
            () => {
                this.openContexts(bt, 'at first tool');
            }
        );
    }

    /**
     * G7 step 4: /turn/tool for a turn Go entered: the first call builds the
     * shell from the keys Go sent (host.toolShell); later calls reuse it.
     */
    private async shellTool(call: Record<string, unknown> & { turnId: string; toolCallId: string; toolName: string }): Promise<BridgeResponse> {
        const shell = await this.shellOf(call);
        if (!isToolShell(shell)) return shell;
        await this.visitRearview(shell, call.rearview);
        if (shell.aborted) return { status: 200, body: { aborted: true, error: 'Generation stopped' } };
        const touch = () => this.touchShell(shell);
        touch();
        shell.activeCalls.add(call.toolCallId);
        try {
            return await this.execTool(shell, call, touch, () => this.openShellContext(shell));
        } finally {
            shell.activeCalls.delete(call.toolCallId);
            shell.steeredCalls.delete(call.toolCallId);
        }
    }

    /**
     * G31: the shell's tool contexts, as a bridged turn's at its first tool:
     * a Task subagent needs the model and the subagent events (a Node-less
     * turn's Task runs whole here), a Bash call its streaming.
     */
    private openShellContext(shell: ToolShell): void {
        if (shell.release || shell.aborted || !this.host.openShellContext) return;
        shell.release = this.host.openShellContext(shell.turn, shell.attempt, shell.prepared, {
            // As JSON keeps it (bt.contextHooks).
            onApprovalDecision: (toolCallId, decision) => shell.approvalDecisions.set(toolCallId, JSON.parse(JSON.stringify(decision))),
            onActivity: () => this.onShellActivity(shell),
        });
        console.log(`[GoTurn] turn ${shell.id}: tool shell contexts opened`);
    }

    /**
     * G7 (d) step 5: the shell a call of a turn Go entered runs against (built
     * from the call's `shell` keys on the first call: a validate or a raw MCP
     * result may come before any /turn/tool), or the answer when there is none.
     */
    private async shellOf(call: Record<string, unknown> & { turnId: string }): Promise<ToolShell | BridgeResponse> {
        let shellP = this.shells.get(call.turnId);
        if (!shellP) {
            const req = goToolShellRequestFromWire(call.shell);
            if (!req) return { status: 400, body: { error: 'shell needs threadId, model and messageStorageId' } };
            if (!this.host.toolShell) return { status: 404, body: { error: 'unknown turn' } };
            shellP = this.buildShell(call.turnId, req);
            this.shells.set(call.turnId, shellP);
        }
        const shell = await shellP;
        if (!shell) {
            if (this.shells.get(call.turnId) === shellP) this.shells.delete(call.turnId);
            return { status: 404, body: { error: 'unknown turn' } };
        }
        return shell;
    }

    private async buildShell(id: string, req: GoToolShellRequest): Promise<ToolShell | null> {
        const built = await this.host.toolShell!(req);
        if (!built) return null;
        const shell: ToolShell = {
            id,
            ...built,
            controller: built.turn.abortController,
            aborted: false,
            approvalDecisions: new Map(),
            timer: null,
            lastActivityAt: 0,
            release: null,
            activeCalls: new Set(),
            steeredCalls: new Set(),
        };
        this.liveShells.set(id, shell);
        const names = Object.keys(built.prepared.selectedTools ?? {});
        if (req.tools) {
            if (names.join('\n') === req.tools.join('\n')) console.log(`[GoPrepare] thread ${req.threadId}: tool shell agrees with Go`);
            else console.warn(`[GoPrepare] mismatch tool shell, thread ${req.threadId}: go ${JSON.stringify(req.tools)}, node ${JSON.stringify(names)}`);
        }
        console.log(`[GoTurn] turn ${id} (thread ${req.threadId}): tool shell built (${names.length} tools)`);
        return shell;
    }

    private touchShell(shell: ToolShell): void {
        if (shell.timer) clearTimeout(shell.timer);
        shell.timer = setTimeout(() => void this.dropShell(shell.id, 'idle'), TOOL_SHELL_IDLE_MS);
        shell.timer.unref?.();
    }

    /**
     * Tool / subagent activity inside a Node-less Go turn's ToolShell: keeps
     * both Node's shell idle timer and Go's stream inactivity watchdog alive.
     */
    private onShellActivity(shell: ToolShell): void {
        if (shell.aborted || this.liveShells.get(shell.id) !== shell) return;
        const now = Date.now();
        if (now - shell.lastActivityAt < ACTIVITY_NOTIFY_MS) return;
        shell.lastActivityAt = now;
        this.touchShell(shell);
        try {
            this.host.notifyActivity?.(shell.id);
        } catch (err) {
            console.warn('[GoTurn] shell turn_activity notify failed:', err);
        }
    }

    /** Forward subagent/bash activity for a thread to its live Go turn or tool shell. */
    notifyThreadActivity(threadId: string): void {
        if (!threadId) return;
        for (const bt of this.turns.values()) {
            if (bt.turn.threadId === threadId && !bt.aborted) this.onTurnActivity(bt);
        }
        for (const shell of this.liveShells.values()) {
            if (shell.turn.threadId === threadId && !shell.aborted) this.onShellActivity(shell);
        }
    }

    /** True when a live Node-less Go turn's tool shell has an active steered tool call. */
    hasSteeredShell(threadId: string): boolean {
        if (!threadId) return false;
        for (const shell of this.liveShells.values()) {
            if (shell.turn.threadId === threadId && !shell.aborted && shell.steeredCalls.size > 0) return true;
        }
        return false;
    }

    /**
     * /turn/shell/steer {turnId, toolCallId?} — a steer landed on a Node-less Go
     * turn while a tool call executes on Node's tool shell (Discord: SongRenShuo).
     * Promotes foreground waits (Task, Bash, etc.) to the background and marks
     * toolCallId steered until it finishes so promoters registered just after
     * this call (or hasPendingSteer) also see it.
     */
    async shellSteer(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.turnId !== 'string') return { status: 400, body: { error: 'turnId is required' } };
        const toolCallId = typeof body.toolCallId === 'string' ? body.toolCallId : '';
        const shellP = this.shells.get(body.turnId);
        const shell = shellP ? await shellP : null;
        if (!shell || shell.aborted) return { status: 200, body: { active: false, promoted: 0 } };
        const active = toolCallId ? shell.activeCalls.has(toolCallId) : shell.activeCalls.size > 0;
        if (toolCallId && active) shell.steeredCalls.add(toolCallId);
        if (active) this.host.onShellSteer?.(shell.turn.threadId);
        const promoted = promoteForegroundTasks(shell.turn.threadId, 'steer').length;
        return { status: 200, body: { active, promoted } };
    }

    /** G7 step 4: /turn/shell/close {turnId, aborted?} — the Go-entered turn ended (an abort stops its running tools). */
    async shellClose(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.turnId !== 'string') return { status: 400, body: { error: 'turnId is required' } };
        const closed = await this.dropShell(body.turnId, body.aborted === true ? 'aborted' : 'closed');
        return { status: 200, body: { closed } };
    }

    private async dropShell(id: string, why: string): Promise<boolean> {
        const shellP = this.shells.get(id);
        if (!shellP) return false;
        this.shells.delete(id);
        this.liveShells.delete(id);
        const shell = await shellP;
        if (!shell) return false;
        if (shell.timer) clearTimeout(shell.timer);
        if (why !== 'closed') {
            shell.aborted = true;
            shell.controller.abort();
        } else {
            // If the Go turn ended (e.g. stream inactivity timeout) while a
            // foreground Task on this shell is still running, promote it to
            // background so TaskOutput can await it and completion notifies the thread.
            promoteForegroundTasks(shell.turn.threadId, 'timeout');
        }
        shell.activeCalls.clear();
        shell.steeredCalls.clear();
        shell.release?.();
        shell.release = null;
        console.log(`[GoTurn] turn ${id}: tool shell dropped (${why})`);
        return true;
    }

    /** /turn/tool's run of one tool against a bridged turn or a shell. */
    private async execTool(
        bt: ToolTarget,
        body: Record<string, unknown> & { toolCallId: string; toolName: string },
        touch: () => void,
        open: () => void
    ): Promise<BridgeResponse> {
        const { toolCallId, toolName } = body;
        const tool = bt.prepared.selectedTools?.[toolName];
        if (!tool || typeof tool.execute !== 'function') {
            return { status: 200, body: { error: `Tool ${toolName} is not available in this turn`, errorKind: 'no-such-tool' } };
        }
        // The AI SDK validates (and applies schema defaults / transforms) before execute.
        // B4: Go validated it already through /turn/validate, in the SDK's parse position.
        let input: unknown = body.input;
        if (body.validated !== true) {
            const validated = await safeValidateTypes({ value: body.input, schema: tool.inputSchema });
            if (!validated.success) {
                return { status: 200, body: { error: validated.error.message, errorKind: 'invalid-input' } };
            }
            input = validated.value;
        }
        const messages = (Array.isArray(body.messages) ? body.messages : []) as ModelMessage[];
        const abortSignal = bt.controller.signal;
        open();
        // G178: Go ran the personal ack and gate for this call.
        const gated = body.gated === true;
        if (gated) this.host.personalGated?.(toolCallId, true);
        try {
            const output = await this.host.runInTurnContext(bt.turn, bt.attempt, bt.prepared, async () => {
                const result = withBashCallEnv(body.bashEnv, () => tool.execute(input, { toolCallId, messages, abortSignal, context: undefined }));
                if (isAsyncIterable(result)) {
                    // Streaming tool: preliminary results, the last one is final.
                    let last: unknown;
                    for await (const v of result) last = v;
                    return last;
                }
                return await result;
            });
            if (bt.aborted) return { status: 200, body: { aborted: true, error: 'Generation stopped' } };
            touch();
            const answer: Record<string, unknown> = { output: toWire(output, undefined, true) ?? null };
            const toModelOutput = tool.toModelOutput;
            if (typeof toModelOutput === 'function') {
                try {
                    // In the turn's context, as streamText runs it: an image
                    // tool's gate (modelCanSeeImages) reads the turn's vision.
                    answer.modelOutput = toWire(
                        await this.host.runInTurnContext(bt.turn, bt.attempt, bt.prepared, async () => toModelOutput({ toolCallId, input, output }))
                    );
                } catch (err) {
                    console.warn(`[GoTurn] ${toolName}.toModelOutput failed:`, err);
                }
            }
            const decision = bt.approvalDecisions.get(toolCallId);
            if (decision) answer.approvalDecision = toWire(decision);
            if (toolName === 'Recall') {
                const before = bt.prepared.usedMemories.length;
                recordRecalledMemories(bt.prepared, output);
                // Lifecycle slice C: the begin's selections are stale now.
                if (bt.prepared.usedMemories.length !== before) answer.selectionsChanged = true;
            }
            const injected = this.host.injectedParts?.(bt.attempt);
            if (injected && injected.length > 0) answer.injectedParts = toWire(injected);
            return { status: 200, body: answer };
        } catch (error) {
            if (bt.aborted || abortSignal.aborted) return { status: 200, body: { aborted: true, error: 'Generation stopped' } };
            touch();
            // errorString: the model's text in node mode (a ZodError's toString is its bare message).
            return { status: 200, body: { error: error instanceof Error ? error.message : String(error), errorString: getErrorMessage(error), errorKind: 'execution' } };
        } finally {
            if (gated) this.host.personalGated?.(toolCallId, false);
        }
    }

    /**
     * go-bridge(turns): native_bash.go — what Go's native Bash cannot do alone.
     * `gate`, `stream` and `end` (the parts the command queued, e.g. `astra-app send
     * photo`) belong to a turn; the rest outlive it.
     */
    async bash(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.op !== 'string') return { status: 400, body: { error: 'op is required' } };
        const { op } = body;
        if (op !== 'gate' && op !== 'stream' && op !== 'end' && op !== 'part') {
            if (!this.host.bashOp) return { status: 404, body: { error: 'native bash is not available' } };
            return { status: 200, body: await this.host.bashOp(op, body) };
        }
        if (typeof body.turnId !== 'string' || typeof body.toolCallId !== 'string') {
            return { status: 400, body: { error: 'turnId and toolCallId are required' } };
        }
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        if (op === 'part') {
            // Go's Bash gate: bashApprovalGate broadcasts its denial after a stop too.
            if (!isRecord(body.updates) || !this.host.bashPart) return { status: 400, body: { error: 'updates are required' } };
            const { toolCallId, updates } = body;
            const stderr = typeof body.stderr === 'string' && body.stderr ? body.stderr : undefined;
            this.openContexts(bt, 'at first tool');
            this.touch(bt);
            await this.host.runInTurnContext(bt.turn, bt.attempt, bt.prepared, async () => this.host.bashPart!(toolCallId, updates, stderr));
            return { status: 200, body: {} };
        }
        if (bt.aborted) return { status: 200, body: { aborted: true, error: 'Generation stopped' } };
        const { toolCallId } = body;
        this.openContexts(bt, 'at first tool');
        if (op === 'end') {
            this.touch(bt);
            const injected = this.host.injectedParts?.(bt.attempt);
            return { status: 200, body: injected && injected.length > 0 ? { injectedParts: toWire(injected) } : {} };
        }
        if (op === 'stream') {
            const chunk = {
                ...(typeof body.stdout === 'string' && body.stdout ? { stdout: body.stdout } : {}),
                ...(typeof body.stderr === 'string' && body.stderr ? { stderr: body.stderr } : {}),
            };
            await this.host.runInTurnContext(bt.turn, bt.attempt, bt.prepared, async () => this.host.bashStream?.(toolCallId, chunk));
            return { status: 200, body: {} };
        }
        if (typeof body.command !== 'string' || typeof body.cwd !== 'string' || !this.host.bashGate) {
            return { status: 400, body: { error: 'command and cwd are required' } };
        }
        this.touch(bt);
        const { command, cwd } = body;
        try {
            await this.host.runInTurnContext(bt.turn, bt.attempt, bt.prepared, () => this.host.bashGate!(command, cwd, toolCallId, bt.controller.signal));
        } catch (error) {
            if (bt.aborted || bt.controller.signal.aborted) return { status: 200, body: { aborted: true, error: 'Generation stopped' } };
            this.touch(bt);
            const decision = bt.approvalDecisions.get(toolCallId);
            return {
                status: 200,
                body: { error: error instanceof Error ? error.message : String(error), ...(decision ? { approvalDecision: toWire(decision) } : {}) },
            };
        }
        if (bt.aborted) return { status: 200, body: { aborted: true, error: 'Generation stopped' } };
        this.touch(bt);
        const decision = bt.approvalDecisions.get(toolCallId);
        return { status: 200, body: { allowed: true, ...(decision ? { approvalDecision: toWire(decision) } : {}) } };
    }

    /** go-bridge(task): native_task.go's ops, in the turn's tool context. */
    async task(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.op !== 'string' || typeof body.turnId !== 'string' || typeof body.toolCallId !== 'string') {
            return { status: 400, body: { error: 'op, turnId and toolCallId are required' } };
        }
        if (!this.host.taskOp) return { status: 404, body: { error: 'native task is not available' } };
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        if (bt.aborted) return { status: 200, body: { aborted: true, error: 'Generation stopped' } };
        this.openContexts(bt, 'at first tool');
        this.touch(bt);
        const { op } = body;
        const answer = await this.host.runInTurnContext(bt.turn, bt.attempt, bt.prepared, () => this.host.taskOp!(op, body));
        if (bt.aborted || bt.controller.signal.aborted) return { status: 200, body: { aborted: true, error: 'Generation stopped' } };
        this.touch(bt);
        return { status: 200, body: toWire(answer) ?? {} };
    }

    /**
     * G3c step 4: the run_script closure (ptcExecutorTool.ts PTC_EXECUTOR)
     * of a turn whose session Go holds (server-go/internal/ptchost), for
     * the sandbox's calls Go forwards (invokePtcTool's X-Alma-Go-Ptc).
     * Opens the turn's tool contexts and keeps it alive, as `open` did;
     * null when the turn is gone.
     */
    ptcState(turnId: string): unknown {
        const bt = this.turns.get(turnId);
        if (!bt) return null;
        const state = (bt.prepared.selectedTools?.run_script as any)?.[PTC_EXECUTOR];
        if (!state) return null;
        this.openContexts(bt, 'at first tool');
        this.touch(bt);
        return state;
    }

    /**
     * go-bridge(turns): native_runscript.go — the run_script session Node
     * keeps for the sandbox's almaTool() calls. `close` also runs after the
     * turn ended or stopped: the sandbox it closes ran to its end.
     */
    async ptc(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.op !== 'string') return { status: 400, body: { error: 'op is required' } };
        if (!this.host.ptcOp) return { status: 404, body: { error: 'native run_script is not available' } };
        const { op } = body;
        // JSON's view (an undefined field is left out, not null): Go puts
        // the close answer's toolCalls in the tool result as they come.
        const json = (v: unknown) => (v === undefined ? {} : JSON.parse(JSON.stringify(v)));
        if (op === 'close' || op === 'discard') return { status: 200, body: json(await this.host.ptcOp(op, undefined, body)) };
        if (typeof body.turnId !== 'string' || typeof body.toolCallId !== 'string') {
            return { status: 400, body: { error: 'turnId and toolCallId are required' } };
        }
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        if (bt.aborted) return { status: 200, body: { aborted: true, error: 'Generation stopped' } };
        const state = (bt.prepared.selectedTools?.run_script as any)?.[PTC_EXECUTOR];
        if (!state) return { status: 200, body: { error: 'run_script is not available in this turn' } };
        this.openContexts(bt, 'at first tool');
        this.touch(bt);
        const answer = await this.host.runInTurnContext(bt.turn, bt.attempt, bt.prepared, async () => this.host.ptcOp!(op, state, body));
        return { status: 200, body: json(answer) };
    }

    /**
     * go-bridge(task run): one op of a Task subagent run Go drives. The run
     * keeps its own context (go-task-run.ts) and outlives the turn (a
     * background run), so the turn is only kept alive while it is there.
     */
    async taskRun(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.op !== 'string' || typeof body.taskId !== 'string') {
            return { status: 400, body: { error: 'op and taskId are required' } };
        }
        if (!this.host.taskRunOp) return { status: 404, body: { error: 'native task runs are not available' } };
        const bt = typeof body.turnId === 'string' ? this.turns.get(body.turnId) : undefined;
        if (bt && !bt.aborted) {
            this.touch(bt);
            if (!getTask(body.taskId)?.runInBackground) this.onTurnActivity(bt);
        }
        const answer = await this.host.taskRunOp(body);
        if (bt && this.turns.get(bt.id) === bt && !bt.aborted) this.touch(bt);
        return { status: 200, body: toWire(answer) ?? {} };
    }

    /**
     * G4b: a steering fold Go ran for its turn, pushed in socket order before
     * the new row's first write: Node's memory of it, and the new row's
     * insert options (Go read them from the active path).
     */
    steerFoldedPushed(body: Record<string, unknown>): void {
        const bt = typeof body.turnId === 'string' ? this.turns.get(body.turnId) : undefined;
        if (!bt || !this.host.steerFolded || typeof body.messageStorageId !== 'string' || typeof body.uiMessageId !== 'string') {
            console.warn(`[GoTurn] turn ${String(body.turnId)}: steer_folded for no live turn`);
            return;
        }
        this.touch(bt);
        const ids = Array.isArray(body.ids) ? body.ids.filter((x): x is string => typeof x === 'string') : [];
        this.host.steerFolded(bt.turn, bt.attempt, {
            ids,
            settle: body.settle === true,
            messageStorageId: body.messageStorageId,
            uiMessageId: body.uiMessageId,
        });
        bt.insertOptions = isRecord(body.insertOptions) ? body.insertOptions : bt.insertOptions;
    }

    /**
     * go-bridge(task-event): one progress event of a Task subagent run Go
     * drives, pushed on the bridge socket in place of a task-run "event"
     * call (unanswered; handled in socket order). It keeps the turn alive as
     * the call did.
     */
    taskEventPushed(body: Record<string, unknown>): void {
        if (typeof body.taskId !== 'string' || !this.host.taskRunOp) return;
        const bt = typeof body.turnId === 'string' ? this.turns.get(body.turnId) : undefined;
        if (bt && !bt.aborted) {
            this.touch(bt);
            if (!getTask(body.taskId)?.runInBackground) this.onTurnActivity(bt);
        }
        if (isRecord(body.event) && body.event.type === 'setup' && this.host.taskSetupPushed) {
            const live = bt && !bt.aborted ? bt : null;
            if (live) this.openContexts(live, 'at first tool');
            this.host.taskSetupPushed(
                body.taskId,
                body.event,
                live ? fn => this.host.runInTurnContext(live.turn, live.attempt, live.prepared, fn) as Promise<Record<string, unknown>> : null
            );
            return;
        }
        this.host.taskRunOp({ taskId: body.taskId, turnId: body.turnId, op: 'event', event: body.event }).then(
            answer => {
                if (typeof answer?.error === 'string') console.warn('[GoTaskRun] pushed event:', answer.error);
            },
            err => console.warn('[GoTaskRun] pushed event failed:', err)
        );
    }

    /** B7: the rearview visits Go queued for its direct MCP calls, before anything else of this call. */
    private async visitRearview(bt: ToolTarget, visits: unknown): Promise<void> {
        if (!Array.isArray(visits) || visits.length === 0 || !this.host.visitRearview) return;
        try {
            await this.host.runInTurnContext(bt.turn, bt.attempt, bt.prepared, async () => this.host.visitRearview!(visits));
        } catch (err) {
            console.warn('[GoTurn] rearview visits failed:', err);
        }
    }

    /**
     * B7: a direct MCP call's raw result that Go cannot clean exactly (it may
     * hold a secret: the masks register this process's secret refs). Runs
     * wrapToolExecute's cleanToolResult and the tool's toModelOutput in the
     * turn's context; answers like /turn/tool.
     */
    async toolResult(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.turnId !== 'string' || typeof body.toolCallId !== 'string' || typeof body.toolName !== 'string') {
            return { status: 400, body: { error: 'turnId, toolCallId and toolName are required' } };
        }
        const turnId = body.turnId;
        const live = this.turns.get(turnId);
        let bt: ToolTarget;
        if (live) {
            await this.visitRearview(live, body.rearview);
            if (live.aborted) return { status: 200, body: { aborted: true, error: 'Generation stopped' } };
            this.touch(live);
            bt = live;
        } else {
            // G7 (d) step 5: a direct MCP call of a turn Go entered.
            if (body.shell === undefined) return { status: 404, body: { error: 'unknown turn' } };
            const shell = await this.shellOf({ ...body, turnId });
            if (!isToolShell(shell)) return shell;
            await this.visitRearview(shell, body.rearview);
            if (shell.aborted) return { status: 200, body: { aborted: true, error: 'Generation stopped' } };
            this.touchShell(shell);
            bt = shell;
        }
        const { toolCallId, toolName } = body;
        const tool = bt.prepared.selectedTools?.[toolName];
        if (!tool || !this.host.cleanToolResult) {
            return { status: 200, body: { error: `Tool ${toolName} is not available in this turn`, errorKind: 'no-such-tool' } };
        }
        const input = body.input;
        return this.host.runInTurnContext(bt.turn, bt.attempt, bt.prepared, async () => {
            const output = this.host.cleanToolResult!(toolName, body.result, input);
            const answer: Record<string, unknown> = { output: toWire(output, undefined, true) ?? null };
            if (typeof tool.toModelOutput === 'function') {
                try {
                    answer.modelOutput = toWire(await tool.toModelOutput({ toolCallId, input, output }));
                } catch (err) {
                    console.warn(`[GoTurn] ${toolName}.toModelOutput failed:`, err);
                }
            }
            return { status: 200, body: answer };
        });
    }

    /**
     * B4: the AI SDK's tool-input validation (parseToolCall's safeValidateTypes
     * against the tool's real schema). A failure answers the validator's cause;
     * Go wraps it as the SDK's TypeValidationError / InvalidToolInputError and
     * tries repairToolCall, as the SDK does.
     */
    async validate(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.turnId !== 'string' || typeof body.toolName !== 'string') {
            return { status: 400, body: { error: 'turnId and toolName are required' } };
        }
        let bt: ToolTarget | undefined = this.turns.get(body.turnId);
        if (!bt) {
            // G7 (d) step 5: a call of a turn Go entered validates on its shell.
            if (body.shell === undefined) return { status: 404, body: { error: 'unknown turn' } };
            const shell = await this.shellOf({ ...body, turnId: body.turnId });
            if (!isToolShell(shell)) return shell;
            this.touchShell(shell);
            bt = shell;
        }
        const tool = bt.prepared.selectedTools?.[body.toolName];
        if (!tool) return { status: 200, body: { success: true, value: toWire(body.input) } };
        const validated = await safeValidateTypes({ value: body.input, schema: tool.inputSchema });
        if (!validated.success) return { status: 200, body: { success: false, cause: getErrorMessage(validated.error.cause) } };
        return { status: 200, body: { success: true, value: toWire(validated.value) } };
    }

    /**
     * B5: a Go turn's hosted image result (withHostedProviderTools), written to
     * the gallery cache by Node's persistInlineDataUrlToCache like a Node
     * turn's. Accepted while the turn is known, aborted or not (the stream may
     * still be draining).
     */
    persistImage(body: unknown): BridgeResponse {
        if (!isRecord(body) || typeof body.turnId !== 'string' || typeof body.base64 !== 'string' || typeof body.mediaType !== 'string') {
            return { status: 400, body: { error: 'turnId, base64 and mediaType are required' } };
        }
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        if (!bt.aborted) this.touch(bt);
        const url = this.host.persistHostedImage?.(body.base64, body.mediaType);
        return { status: 200, body: url ? { url } : {} };
    }

    /**
     * B10: a Go turn's provider fetch under network.proxy type 'system' asks
     * which proxy Chromium reports for the request's URL (resolveSystemProxyFor:
     * the per-host cache Node's SystemProxyDispatcher uses). `{uri: null}` is
     * direct. Not tied to a turn: the fetch does not know which turn it serves.
     */
    async resolveProxy(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.url !== 'string') {
            return { status: 400, body: { error: 'url is required' } };
        }
        const uri = (await this.host.resolveSystemProxy?.(body.url)) ?? null;
        return { status: 200, body: { uri } };
    }

    /**
     * B6: prepareStep's mid-turn compaction for a Go turn's step. Go holds the
     * per-turn compaction state (StepCompactionState) and sends it each time;
     * Node runs the same prepareStepCompaction as its own stream loop — the
     * summary call, the broadcasts and persistCompactionResult — so it stays
     * the only writer. `lastCompactionStep: null` is -Infinity on the wire.
     */
    /**
     * go-bridge(compaction) C4: a Go turn compacted a step itself (it sent the
     * broadcasts and holds the new state); Node unbinds the thinking it dropped
     * and, unless the compaction is live-only, persists it as its own
     * prepareStepCompaction does.
     */
    async compactApply(turnId: string, apply: Record<string, unknown>): Promise<BridgeResponse> {
        const bt = this.turns.get(turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        if (!this.host.applyStepCompaction) return { status: 501, body: { error: 'apply is not supported' } };
        const staleSignatures = Array.isArray(apply.staleSignatures) ? apply.staleSignatures.filter((s): s is string => typeof s === 'string') : [];
        const p = apply.persist;
        const persist =
            isRecord(p) &&
            typeof p.summary === 'string' &&
            Array.isArray(p.compactedMessageIds) &&
            typeof p.originalTokenCount === 'number' &&
            typeof p.compactedTokenCount === 'number'
                ? {
                      summary: p.summary,
                      compactedMessageIds: p.compactedMessageIds.filter((id): id is string => typeof id === 'string'),
                      originalTokenCount: p.originalTokenCount,
                      compactedTokenCount: p.compactedTokenCount,
                      ...(typeof p.toolOutputsClearedThrough === 'string' && p.toolOutputsClearedThrough ? { toolOutputsClearedThrough: p.toolOutputsClearedThrough } : {}),
                  }
                : undefined;
        await this.host.applyStepCompaction({ prepared: bt.prepared, threadId: bt.turn.threadId }, { staleSignatures, ...(persist ? { persist } : {}) });
        return { status: 200, body: { kind: 'applied' } };
    }

    /**
     * go-bridge(turnhistory), request build R4: a history Go's runner could
     * not convert exactly (turn-history.ts's fallbacks) — prepare's own
     * conversion, run now.
     */
    async historyNode(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.turnId !== 'string') return { status: 400, body: { error: 'turnId is required' } };
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        const presendRefused = this.applyPresend(bt, body);
        if (presendRefused) return presendRefused;
        const convert = bt.prepared.convertHistoryInNode;
        if (!convert) return { status: 409, body: { error: 'no deferred history' } };
        this.touch(bt);
        const modelMessages = await convert();
        bt.prepared.modelMessages = modelMessages;
        return { status: 200, body: { modelMessages: toWire(modelMessages, undefined, true) } };
    }

    async compact(body: unknown): Promise<BridgeResponse> {
        if (isRecord(body) && typeof body.turnId === 'string' && isRecord(body.summary)) return this.compactSummary(body.turnId, body.summary);
        if (isRecord(body) && typeof body.turnId === 'string' && isRecord(body.apply)) return this.compactApply(body.turnId, body.apply);
        if (!isRecord(body) || typeof body.turnId !== 'string' || !isRecord(body.state) || !isRecord(body.input)) {
            return { status: 400, body: { error: 'turnId, state and input are required' } };
        }
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        if (bt.aborted || !this.host.prepareStepCompaction) return { status: 200, body: { kind: 'none', state: body.state } };
        this.touch(bt);
        // go-bridge(turnaimodel): the wire-safe estimate the Go runner worked out
        // for a prepare that left the model to it (Node's own model otherwise).
        if (bt.prepared.aiModelInGo) {
            if (typeof body.wireSafe === 'boolean') bt.prepared.useWireSafeBinaryCompactionEstimate = body.wireSafe;
            else if (bt.prepared.resolveAiModel) bt.prepared.useWireSafeBinaryCompactionEstimate = !sendsNativeToolResultImages(await bt.prepared.resolveAiModel());
        }
        // R5: the system prompt Go sends, the tail it appended included.
        if (bt.prepared.systemTailInGo && typeof body.systemPrompt === 'string') {
            bt.prepared.systemPrompt = body.systemPrompt;
            bt.prepared.systemTailInGo = undefined;
        }
        const w = body.state;
        const state: StepCompactionState = {
            lastCompactionStep: typeof w.lastCompactionStep === 'number' ? w.lastCompactionStep : -Infinity,
            allowOneExtraStep: w.allowOneExtraStep === true,
            rewroteModelList: w.rewroteModelList === true,
            liveCompaction: isRecord(w.liveCompaction) ? (w.liveCompaction as unknown as StreamTurnOutcome['liveCompaction']) : null,
            turnStepsBeforeThisCall: typeof w.turnStepsBeforeThisCall === 'number' ? w.turnStepsBeforeThisCall : 0,
            streamCallIndex: typeof w.streamCallIndex === 'number' ? w.streamCallIndex : 0,
            ...(w.verifyAfterCompaction === true ? { verifyAfterCompaction: true } : {}),
            ...(w.suspended === true ? { suspended: true } : {}),
            ...(typeof w.suspendedAtTokens === 'number' && Number.isFinite(w.suspendedAtTokens) && w.suspendedAtTokens > 0
                ? { suspendedAtTokens: w.suspendedAtTokens }
                : {}),
        };
        const i = body.input;
        const input: StepCompactionInput = {
            stepNumber: typeof i.stepNumber === 'number' ? i.stepNumber : 0,
            stepCount: typeof i.stepCount === 'number' ? i.stepCount : 0,
            usage: isRecord(i.usage) ? (i.usage as StepCompactionInput['usage']) : undefined,
            lastStepToolMessages: (Array.isArray(i.lastStepToolMessages) ? i.lastStepToolMessages : []) as ModelMessage[],
            messages: Array.isArray(i.messages) ? (i.messages as ModelMessage[]) : undefined,
            activeToolNames: Array.isArray(i.activeToolNames) ? i.activeToolNames.filter((n): n is string => typeof n === 'string') : undefined,
            quiet: i.quiet === true,
            rememberOverhead: i.rememberOverhead === true,
        };
        const wireState = () =>
            toWire({
                ...state,
                lastCompactionStep: Number.isFinite(state.lastCompactionStep) ? state.lastCompactionStep : null,
            });
        const respond = (result: StepCompactionResult): BridgeResponse => ({
            status: 200,
            body: { ...(toWireRecord(result) as Record<string, unknown>), state: wireState() },
        });
        // C3: Go makes the summary call. compactModelMessages parks on it and
        // this call answers "summarize"; Go's next call (compactSummary)
        // brings the summary and gets the compaction's own response.
        let ask: ((q: { id: string; formattedMessages: string; previousSummary: string | null; source?: string }) => void) | undefined;
        const asked = new Promise<{ id: string; formattedMessages: string; previousSummary: string | null; source?: string }>(resolve => (ask = resolve));
        let final: Promise<BridgeResponse> | undefined;
        const goSummary = body.goSummary === true && compactSummaryInGo(bt.prepared);
        const summarize = goSummary
            ? (formattedMessages: string, previousSummary: string | null, source?: string): Promise<string | null> => {
                  if (bt.pendingSummary || this.turns.get(bt.id) !== bt) return Promise.resolve(null);
                  if (!wellFormed(formattedMessages) || (previousSummary !== null && !wellFormed(previousSummary)) || (source !== undefined && !wellFormed(source)))
                      return Promise.resolve(null);
                  return new Promise<string | null>((resolve, reject) => {
                      const id = crypto.randomUUID();
                      bt.pendingSummary = { id, resolve, reject, final: () => final! };
                      ask!({ id, formattedMessages, previousSummary, ...(source !== undefined ? { source } : {}) });
                  });
              }
            : undefined;
        const run = this.host.prepareStepCompaction(
            {
                prepared: bt.prepared,
                threadId: bt.turn.threadId,
                // R4: a history Go converted is counted by Go.
                turnHistoryModelCount: typeof body.turnHistoryModelCount === 'number' ? body.turnHistoryModelCount : bt.prepared.modelMessages.length,
                heartbeat: () => {
                    if (this.turns.get(bt.id) === bt && !bt.aborted) this.touch(bt);
                },
                ...(summarize ? { summarize } : {}),
            },
            state,
            input
        );
        if (!summarize) return respond(await run);
        final = run.then(respond, (error: unknown) => ({
            status: 500,
            body: { error: error instanceof Error ? error.message : String(error) },
        }));
        const first = await Promise.race([run.then(result => ({ result }) as const), asked.then(q => ({ q }) as const)]);
        if ('result' in first) return respond(first.result);
        return {
            status: 200,
            body: {
                kind: 'summarize',
                summaryId: first.q.id,
                formattedMessages: first.q.formattedMessages,
                ...(first.q.previousSummary !== null ? { previousSummary: first.q.previousSummary } : {}),
                ...(first.q.source !== undefined ? { source: first.q.source } : {}),
                state: wireState(),
            },
        };
    }

    /**
     * C3: Go's summary call for the compaction compact() parked: `text` is the
     * summary, `node: true` has Node make the call after all, anything else
     * fails it (compactModelMessages' fallback summary). Answers with the
     * compaction's own response.
     */
    private async compactSummary(turnId: string, summary: Record<string, unknown>): Promise<BridgeResponse> {
        const bt = this.turns.get(turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        const pending = bt.pendingSummary;
        if (!pending || pending.id !== summary.id) return { status: 409, body: { error: 'no compaction is waiting on this summary' } };
        bt.pendingSummary = undefined;
        this.touch(bt);
        if (typeof summary.text === 'string') pending.resolve(summary.text);
        else if (summary.node === true) pending.resolve(null);
        else pending.reject(new Error(typeof summary.error === 'string' && summary.error ? summary.error : 'summary call failed'));
        return pending.final();
    }

    /**
     * go-bridge(turnpresend), request build R7a: what Go's pre-send
     * compaction left — Node's tables (the wire ratio, the thrash phase, the
     * unbound thinking) and the prepared request — on the turn's first frame
     * after it (a row op, a trace, the history conversion, the finish),
     * before that frame is handled: nothing of the turn reads them earlier.
     */
    private applyPresend(bt: BridgedTurn, body: Record<string, unknown>): BridgeResponse | undefined {
        if (!isRecord(body.presend)) return undefined;
        if (!bt.prepared.applyPresendFromGo) return { status: 409, body: { error: 'the turn has no pre-send compaction in Go' } };
        bt.prepared.applyPresendFromGo(bt.prepared, body.presend);
        bt.insertOptions = bt.prepared.insertOptions as Record<string, unknown> | undefined;
        return undefined;
    }

    /**
     * B4: streamTurn's onStepEnd / onError for one Go step or stream error, as it
     * happens, so a stopped or timed-out turn keeps its steps. Accepted after an
     * abort while the turn is still known (Node's own steps also land before
     * its abort finalize).
     */
    trace(body: unknown): BridgeResponse {
        if (!isRecord(body) || typeof body.turnId !== 'string') return { status: 400, body: { error: 'turnId is required' } };
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        const presendRefused = this.applyPresend(bt, body);
        if (presendRefused) return presendRefused;
        const storageId = (typeof body.messageStorageId === 'string' && body.messageStorageId) || bt.attempt.messageStorageId;
        if (!storageId) return { status: 200, body: { ok: false } };
        // G7 step 5, group 3: the model and binding hash this step's
        // bookkeeping reads, from Go's turn state (compared; both are the
        // prepared request's values when they agree).
        if (body.state !== undefined) {
            const { modelId, systemPrompt } = bt.prepared;
            compareGoStepState(bt.turn.threadId, body.state, { modelId, systemHash: () => hashSystemPrompt(systemPrompt) });
        }
        if (isRecord(body.step)) {
            try {
                this.host.recordTraceSteps?.(storageId, [body.step]);
            } catch (error) {
                console.error('[GoTurn] recording a trace step failed:', error);
            }
        }
        if (Array.isArray(body.signatures)) {
            const signatures = body.signatures.filter((s): s is string => typeof s === 'string' && s !== '');
            const systemHash = typeof body.systemHash === 'string' && body.systemHash ? body.systemHash : undefined;
            if (signatures.length > 0) this.host.recordStepSignatures?.(bt.prepared, signatures, systemHash);
        }
        if (body.error != null) {
            try {
                const error = isRecord(body.rawError) ? body.rawError : deserializeError(body.error);
                this.host.recordStreamError?.(storageId, bt.prepared, error, body.errorTraced === true);
            } catch (error) {
                console.error('[GoTurn] recording a stream error failed:', error);
            }
        }
        return { status: 200, body: { ok: true } };
    }

    /**
     * B4: Go's 4 h cap fired. Node's watchdog sets the reason and aborts the
     * turn's controller: running tools, bash and subagents stop, and the turn
     * settles as a stopped one (onTurnAborted), its trace naming the reason.
     */
    abort(body: unknown): BridgeResponse {
        if (!isRecord(body) || typeof body.turnId !== 'string') return { status: 400, body: { error: 'turnId is required' } };
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        if (bt.aborted) return { status: 200, body: { ok: true, aborted: true } };
        const reason = typeof body.reason === 'string' && ABORT_REASONS.has(body.reason) ? body.reason : undefined;
        bt.abortReason = reason;
        if (reason) console.error(`[Watchdog] Generation for thread ${bt.turn.threadId} exceeded its limit (${reason}), aborting`);
        bt.controller.abort();
        return { status: 200, body: { ok: true, aborted: true } };
    }

    async finish(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.turnId !== 'string') return { status: 400, body: { error: 'turnId is required' } };
        if (!isRecord(body.outcome) && body.error === undefined) return { status: 400, body: { error: 'outcome or error is required' } };
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        const presendRefused = this.applyPresend(bt, body);
        if (presendRefused) return presendRefused;
        // G7 step 5: finish and finalize read the prepared request's fields
        // from Go's turn state where they agree (ALMA_NODE_GEN_FINISH_STATE=1:
        // compared only).
        this.adoptFinishState(bt, body.state);
        // G4a: a context-window rejection Go read off the turn's stream errors.
        if (typeof body.contextRejection === 'number' && body.contextRejection > 0) this.host.recordContextRejection?.(bt.prepared, body.contextRejection);
        // Keep Node's compactionThrashState in sync with Go's mid-turn suspend/re-arm updates.
        if (isRecord(body.compactionThrash) && (body.compactionThrash.phase === 'suspended' || body.compactionThrash.phase === 'delete')) {
            const at =
                typeof body.compactionThrash.suspendedAtTokens === 'number' &&
                Number.isFinite(body.compactionThrash.suspendedAtTokens) &&
                body.compactionThrash.suspendedAtTokens > 0
                    ? body.compactionThrash.suspendedAtTokens
                    : undefined;
            this.host.recordCompactionThrash?.(bt.turn.threadId, body.compactionThrash.phase, at);
        }
        // Lifecycle slice C: Go wrote the finalize and held its window until
        // now; from here to the end of finalizeTurn's broadcasts the window's
        // tail is Node's (finishTurn drops the turn, so no stop gate would ask).
        if (this.host.stopGate && isRecord(body.outcome) && isRecord(body.outcome.finalizeByGo) && !bt.endFinalizing) this.openFinishTail(bt);
        try {
            const answer = await this.finishTurn(bt, body);
            // G5a: every answer after finalizeTurn ran (an adopted or retried turn's too).
            if (bt.titleDue && isRecord(answer.body)) answer.body.titleDue = true;
            bt.titleDue = false;
            // G5c: likewise.
            if (bt.afterTurnDue && isRecord(answer.body)) answer.body.afterTurn = bt.afterTurnDue;
            bt.afterTurnDue = undefined;
            return answer;
        } finally {
            // A stop the finalize window deferred lands now, as one just after the finish
            // (lifecycle slice D2: after Go's end state, when Go writes it).
            if (!bt.endHeld) bt.endFinalizing?.();
        }
    }

    /**
     * go-bridge(turn-finalize): /turn/finalize {turnId, toolCallIds} — Go writes
     * finalizeTurn's row update before /turn/finish. A stopped turn answers
     * aborted (Go writes nothing; the finish answers aborted too). Otherwise the
     * window opens: every stop of the thread waits until the finish returns
     * (toolContextClose, stopGeneration, prepareTurn's supersede), so none lands
     * between Go's write and finalizeTurn's broadcasts — it lands where a stop
     * just after the finish would.
     */
    finalize(body: unknown): BridgeResponse {
        if (!isRecord(body) || typeof body.turnId !== 'string') return { status: 400, body: { error: 'turnId is required' } };
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        if (!this.host.finalizeIngredients) return { status: 404, body: { error: 'finalize is not supported' } };
        if (bt.aborted || bt.controller.signal.aborted || bt.finalizing) return { status: 200, body: { aborted: true } };
        const toolCallIds = Array.isArray(body.toolCallIds) ? body.toolCallIds.filter((x): x is string => typeof x === 'string') : [];
        // G7 step 5, group 3: the ingredients read Go's state where it agrees.
        this.adoptFinishState(bt, body.state, 'finalize state');
        const ingredients = this.host.finalizeIngredients(bt.turn, bt.prepared, toolCallIds);
        this.touch(bt);
        // Lifecycle slice C: Go holds the window; only the ingredients.
        if (body.ingredientsOnly === true) return { status: 200, body: { perfOffsetMs: bt.perfOffsetMs, ...ingredients } };
        this.openFinishTail(bt);
        return { status: 200, body: { perfOffsetMs: bt.perfOffsetMs, ...ingredients } };
    }

    /**
     * Opens Node's finalize window for bt (until the finish has returned, or
     * FINALIZE_HOLD_MS): every stop of the thread waits for it. Lifecycle
     * slice C opens only its tail here, at the finish.
     */
    private openFinishTail(bt: BridgedTurn): void {
        const threadId = bt.turn.threadId;
        let resolve!: () => void;
        const finalizing = new Promise<void>(r => (resolve = r));
        const timer = setTimeout(() => {
            console.warn(`[GoTurn] turn ${bt.id} (thread ${threadId}): finalize window had no finish in ${FINALIZE_HOLD_MS}ms — releasing its stops`);
            end();
        }, FINALIZE_HOLD_MS);
        timer.unref?.();
        const end = () => {
            if (bt.endFinalizing !== end) return;
            clearTimeout(timer);
            bt.endFinalizing = undefined;
            bt.finalizing = undefined;
            if (this.finalizingThreads.get(threadId) === finalizing) this.finalizingThreads.delete(threadId);
            // After the finish's own tick (and finalizeTurn's setImmediate work).
            setImmediate(resolve);
        };
        bt.finalizing = finalizing;
        bt.endFinalizing = end;
        this.finalizingThreads.set(threadId, finalizing);
    }

    /** G6a: the threads whose Go turn's finish tail is open (the stop_hold sync at connect). */
    finalizingThreadIds(): string[] {
        return Array.from(this.finalizingThreads.keys());
    }

    /** go-bridge(turn-finalize): the finalize window of the thread's Go turn, if one is open. */
    finalizingFor(threadId: string): Promise<void> | undefined {
        return this.finalizingThreads.get(threadId);
    }

    /** Lifecycle slice C: finalizeTurn's ingredients for the begin body (no side channel). */
    private beginIngredients(bt: BridgedTurn): Record<string, unknown> {
        const { generationRequestedAt, selections } = this.host.finalizeIngredients!(bt.turn, bt.prepared, []);
        return { perfOffsetMs: bt.perfOffsetMs, generationRequestedAt, selections };
    }

    /**
     * What a stop of the thread (or a turn that would supersede or steer into
     * its generation) waits for first; undefined = go ahead now.
     *
     * Lifecycle slice C: Go decides. Each live Go turn of the thread not yet
     * claimed is asked once (/turn/stop-gate): Go either claims it (its
     * finalize window never opens, so its finalize stays Node's one tick) or
     * answers once the turn, already in its window, has finished — the stop
     * then lands where one just after the finish would, as before. Every
     * caller in the meantime waits on the same answer, so stops keep their
     * order; after it they find the turn claimed (or gone) and run in their
     * own tick. A finish whose finalize Go wrote keeps stops off until its
     * broadcasts are out (the tail of the window, finalizingThreads).
     * Without the host's stopGate (the kill switch) Node's window is this.
     */
    stopGate(threadId: string): Promise<void> | undefined {
        const tail = this.finalizingThreads.get(threadId);
        if (!this.host.stopGate) return tail;
        const pending: Promise<void>[] = tail ? [tail] : [];
        const ask: BridgedTurn[] = [];
        for (const bt of this.turns.values()) {
            // A turn in its finish tail is covered by `tail`.
            if (bt.turn.threadId !== threadId || bt.aborted || bt.controller.signal.aborted || bt.finalizing) continue;
            if (bt.stopGateP) pending.push(bt.stopGateP);
            else if (!bt.stopClaimed) ask.push(bt);
        }
        if (ask.length > 0) {
            const gate = this.host
                .stopGate(ask.map(bt => bt.id))
                .then(
                    results => {
                        for (const bt of ask) {
                            if (results[bt.id] === 'waited') console.log(`[Stop] thread ${threadId}: Go turn ${bt.id} finished in its finalize window — stop lands after it`);
                        }
                    },
                    err => console.warn(`[GoTurn] stop gate (thread ${threadId}) failed — stopping now:`, err)
                )
                .then(() => {
                    for (const bt of ask) {
                        bt.stopClaimed = true;
                        bt.stopGateP = undefined;
                    }
                });
            for (const bt of ask) bt.stopGateP = gate;
            pending.push(gate);
        }
        if (pending.length === 0) return undefined;
        return pending.length === 1 ? pending[0] : Promise.all(pending).then(() => undefined);
    }

    private adoptFinishState(bt: BridgedTurn, wire: unknown, what = 'finish state'): void {
        if (wire === undefined) return;
        const go = goFinishStateFromWire(wire);
        if (!go) {
            console.warn(`[GoPrepare] mismatch ${what} wire, thread ${bt.turn.threadId}: unreadable`);
            return;
        }
        const { agree } = compareGoFinishState(bt.turn.threadId, go, bt.prepared, bt.perfOffsetMs, what);
        if (process.env.ALMA_NODE_GEN_FINISH_STATE === '1') return;
        Object.assign(bt.prepared, agree);
    }

    private async finishTurn(bt: BridgedTurn, body: Record<string, unknown>): Promise<BridgeResponse> {
        await this.visitRearview(bt, body.rearview);
        this.drop(bt);
        if (bt.aborted) return { status: 200, body: { ok: true, aborted: true } };
        const { turn, attempt, prepared } = bt;

        // B4: Go's inactivity watchdog ended the turn. Node's withInactivityTimeout
        // aborts the turn's controller (its tools, bash, subagents stop; drop() took
        // the stop listener off first, so this is not a user stop) and streamText's
        // onAbort ends the trace naming the cause; then the timeout error goes to
        // the error path / retry shell as below.
        if (typeof body.abortReason === 'string' && ABORT_REASONS.has(body.abortReason)) {
            const storageId = attempt.messageStorageId;
            if (storageId) {
                try {
                    this.host.finalizeTraceAborted?.(storageId, body.abortReason);
                } catch (error) {
                    console.error('[GoTurn] finalizing the aborted trace failed:', error);
                }
            }
            if (body.abortReason === 'tool_execution_timeout') {
                // Promote running foreground subagents before aborting the
                // attempt controller so they stay alive and notify on completion.
                promoteForegroundTasks(turn.threadId, 'timeout');
                if (!bt.controller.signal.aborted) bt.controller.abort('tool_execution_timeout');
            } else if (!bt.controller.signal.aborted) {
                bt.controller.abort();
            }
        }

        let failure: unknown = undefined;
        let failed = false;
        // B3: the steps Go finished, recorded before finalize stamps the op.
        if (Array.isArray(body.traceSteps) && body.traceSteps.length > 0) {
            const storageId =
                (isRecord(body.outcome) && typeof body.outcome.messageStorageId === 'string' && body.outcome.messageStorageId) || attempt.messageStorageId;
            if (storageId) {
                try {
                    this.host.recordTraceSteps?.(storageId, body.traceSteps);
                } catch (error) {
                    console.error('[GoTurn] recording trace steps failed:', error);
                }
            }
        }
        // The turn's last stream error (B3): finalize reads it (an error that
        // ended a turn with output still ends as generation_error).
        // A captured value that was not an Error (a stream's error chunk) stays
        // the plain value, as Node's onError keeps it.
        if (body.capturedError != null) turn.capturedStreamError = capturedPlainValue(body.capturedError) ?? deserializeError(body.capturedError);
        // B4: a Go step sent an image (prepareStep's attempt.sentImages update) —
        // the retry shell's image-rejection retry reads it.
        if (body.sentImages === true) attempt.sentImages = true;
        // B4: prepareStep's thinking-binding state (thinkingBindingRejectionError reads both).
        if (body.thinkingDisabled === true) turn.thinkingDisabledForGeneration = true;
        if (Array.isArray(body.lastSentModelMessages)) turn.lastSentModelMessages = body.lastSentModelMessages as ModelMessage[];
        let endDeferred = false;
        let completion: TurnCompletionByGo | undefined;
        // Lifecycle endgame F3: Go deletes the generation (its frame, before its end state).
        const genDelete = body.genDeleteByGo === true && this.host.genDelete === true && Boolean(this.host.endGeneration);
        let genLeft = false;
        if (isRecord(body.outcome)) {
            const outcome = deserializeOutcome(body.outcome, bt.perfOffsetMs);
            if (outcome.messageStorageId) attempt.messageStorageId = outcome.messageStorageId;
            else outcome.messageStorageId = attempt.messageStorageId ?? '';
            // Lifecycle slice D2: only with Node's own write to fall back on.
            if (!this.host.writeEndState) delete outcome.endStateByGo;
            // Lifecycle slice D3: the completion comes before the end state, so it is Go's only with it.
            // With the end state alone, the turn-end context usage still waits for it (Node's order).
            if (!outcome.endStateByGo) delete outcome.completedByGo;
            else if (!outcome.completedByGo) outcome.completedByGo = { usageOnly: true };
            if (outcome.endStateByGo && genDelete) outcome.endStateByGo.genDelete = true;
            try {
                await this.host.runInTurnContext(turn, attempt, prepared, async () => this.host.finalizeTurn(turn, attempt, prepared, outcome));
                endDeferred = outcome.endStateByGo?.deferred === true;
                if (endDeferred && outcome.endStateByGo?.genLeft) genLeft = true;
            } catch (error) {
                // executeGeneration: a throw from finalize goes to the error path.
                failure = error;
                failed = true;
            }
            // G5a: scheduled before anything finalize threw after it, as Node's call was.
            if (outcome.titleByGo?.due) bt.titleDue = true;
            // G5c: likewise (the steps finalizeTurn reached before any throw).
            const after = outcome.afterTurnByGo;
            if (after?.messageId && after.due.length) {
                bt.afterTurnDue = { messageId: after.messageId, steps: [...after.due] };
                // G5c-3: the memory step's clock. Go formats the cleanup
                // prompt's local times itself only where these tell it how
                // this process's toLocaleTimeString() writes them.
                if (after.due.includes('memory')) {
                    bt.afterTurnDue.hostZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
                    bt.afterTurnDue.timeSamples = [new Date(2001, 0, 2, 4, 5, 6).toLocaleTimeString(), new Date(2001, 0, 2, 15, 4, 5).toLocaleTimeString()];
                }
            }
            // A turn another generation took over, or a finalize that threw: Node
            // broadcasts what it built, where finalizeTurn would have.
            if (endDeferred) completion = outcome.completedByGo;
            else releaseCompletion(outcome.completedByGo);
        } else {
            failure = deserializeError(body.error);
            failed = true;
        }
        let errorEnd: TurnErrorEndByGo | undefined;
        if (failed) {
            // Lifecycle slice D4: only with Node's own end-state write to fall back on.
            errorEnd = body.errorEndByGo === true && this.host.writeEndState ? { deferred: false, ...(genDelete ? { genDelete: true } : {}) } : undefined;
            try {
                await this.host.runInTurnContext(turn, attempt, prepared, async () => this.host.finalizeTurnError(turn, attempt, failure, errorEnd));
                if (errorEnd?.deferred) {
                    endDeferred = true;
                    if (errorEnd.genLeft) genLeft = true;
                }
                else errorEnd = undefined;
            } catch (rethrown) {
                const state = retryStateFromWire(body.retryState);
                // Lifecycle slice D1: an empty stream or a retryable error Go retries
                // (its counts, budget and backoff); Node runs the shell's steps.
                if (body.retryByGo === true) {
                    const answer = this.startRetry(bt, rethrown);
                    if (answer) return answer;
                }
                // A retryable / recoverable error: Node's retry shell takes the turn over
                // (empty-stream, backoff, token-limit compaction), as it would for its own attempt.
                this.adopt({ turn, attempt, first: { thrown: rethrown }, retry: adoptedRetry(state) });
                return { status: 200, body: { ok: true, adopted: true } };
            }
        }
        const steerQueue = Array.isArray(body.steerQueue) ? body.steerQueue.filter((x): x is string => typeof x === 'string') : undefined;
        if (endDeferred) return this.deferEndState(bt, steerQueue, completion, errorEnd, genLeft);
        this.host.settleTurnEnd(turn, steerQueue ? { steerQueue } : undefined);
        return { status: 200, body: { ok: true } };
    }

    /**
     * Lifecycle slice D2: finalizeTurn found the turn still owning its thread
     * and made Node's in-memory cleanup; the end state's writes are Go's. Until
     * Go's /turn/end-state the finish's tail stays open: every stop of the
     * thread, and every new turn or steer on it (prepareTurn and
     * generate_response wait on stopGate), lands after the end state, as after
     * Node's one tick. settleTurnEnd runs then (its safety net reads the
     * thread's isGenerating). Go not calling in END_STATE_HOLD_MS: Node writes it.
     */
    private async deferEndState(
        bt: BridgedTurn,
        steerQueue: string[] | undefined,
        completion?: TurnCompletionByGo,
        errorEnd?: TurnErrorEndByGo,
        genLeft = false
    ): Promise<BridgeResponse> {
        if (!bt.endFinalizing) this.openFinishTail(bt);
        bt.endHeld = true;
        const rec: PendingEnd = { id: crypto.randomUUID(), bt, steerQueue, timer: null, completion, errorEnd, ...(genLeft ? { genLeft } : {}) };
        rec.timer = setTimeout(() => {
            if (this.ends.get(rec.id) !== rec) return;
            console.warn(`[GoTurn] turn ${bt.id} (thread ${bt.turn.threadId}): no end state from Go in ${END_STATE_HOLD_MS}ms — Node writes it`);
            this.settleEnd(rec, NOTHING_BY_GO);
        }, END_STATE_HOLD_MS);
        rec.timer.unref?.();
        this.ends.set(rec.id, rec);
        const body: Record<string, unknown> = { ok: true, endState: rec.id };
        // Lifecycle slice D4: generation_error goes after the end state.
        if (errorEnd?.generationError) body.generationError = errorEnd.generationError;
        if (!completion) return { status: 200, body };
        // Lifecycle slice D3: generation_completed goes before the end state, the
        // context usage after it (as Node's async one did) — when the model's
        // capabilities resolve in time; else Node broadcasts it once they do.
        if (completion.completed) body.completed = completion.completed;
        const usage = completion.contextUsage;
        if (completion.usageOnly) {
            // D3 off: Node broadcasts the usage once it resolves, after Go's end state.
            rec.usageToNode = Boolean(usage);
        } else if (usage) {
            let late = false;
            let timer: ReturnType<typeof setTimeout> | undefined;
            const cu = await Promise.race([
                usage,
                new Promise<null>(resolve => {
                    timer = setTimeout(() => {
                        late = true;
                        resolve(null);
                    }, CONTEXT_USAGE_WAIT_MS);
                }),
            ]);
            clearTimeout(timer);
            if (this.ends.get(rec.id) !== rec) {
                // Node settled this end meanwhile (dispose): the usage is Node's.
                releaseCompletion({ contextUsage: usage, emitContextUsage: completion.emitContextUsage });
            } else if (late) {
                // Too slow: Node broadcasts it once it resolves, after the end state.
                rec.usageToNode = true;
            } else if (cu) {
                rec.contextUsage = cu;
                body.contextUsage = cu;
            }
        }
        // Settled while the usage resolved (dispose): Node broadcast and wrote it all.
        if (this.ends.get(rec.id) !== rec) return { status: 200, body: { ok: true } };
        return { status: 200, body };
    }

    /**
     * Lifecycle slice D2–D4: /turn/end-state {id, written, completed,
     * contextUsage, errorSent} — what Go broadcast and wrote; Node makes the
     * rest, in Node's order.
     */
    async endState(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.id !== 'string') return { status: 400, body: { error: 'id is required' } };
        const rec = this.ends.get(body.id);
        if (!rec) return { status: 404, body: { error: 'unknown end state' } };
        const settled = await this.settleEnd(
            rec,
            {
                written: body.written === true,
                completed: body.completed === true,
                contextUsage: body.contextUsage === true,
                errorSent: body.errorSent === true,
            },
            body.written === true ? goTurnSettleFromWire(body.settle) : null
        );
        return { status: 200, body: { ok: true, ...settled } };
    }

    /**
     * The rest of the end Go did not make, then settleTurnEnd. Lifecycle slice
     * D5: with Go's `settle`, Node checks it and makes only its part
     * (`settled: 'go'`, and the follow-up's model for Go to start), or settles
     * the turn itself when its reads differ (`settled: 'node'`).
     */
    private settleEnd(rec: PendingEnd, by: EndReport, settle: GoTurnSettle | null = null): Record<string, unknown> | Promise<Record<string, unknown>> {
        if (rec.timer) clearTimeout(rec.timer);
        rec.timer = null;
        this.ends.delete(rec.id);
        const { bt } = rec;
        const { threadId } = bt.turn;
        // Lifecycle endgame F3: Go's delete frame came before its end state (in
        // socket order, then its fence). A controller still registered is
        // Node's to delete: Go's frame did not come (no end state from Go, a
        // send that failed), as finalizeTurn would have.
        if (rec.genLeft && this.host.endGeneration?.(bt.turn)) {
            console.warn(`[GoTurn] turn ${bt.id} (thread ${threadId}): Go's delete frame did not come — Node deletes the generation`);
        }
        // Lifecycle slice D3: the completion Go did not broadcast, before the end state.
        if (rec.completion?.completed) {
            if (by.completed) console.log(`[turn-finish] thread ${threadId}: completion broadcast by Go (turn ${bt.id})`);
            else rec.completion.emitCompleted?.();
        }
        if (by.written) console.log(`[turn-finish] thread ${threadId}: end state written by Go (turn ${bt.id})`);
        else this.host.writeEndState?.(threadId);
        // Lifecycle slice D4: the generation_error Go did not broadcast, after the end state.
        if (rec.errorEnd?.generationError) {
            if (by.errorSent) console.log(`[turn-finish] thread ${threadId}: generation_error broadcast by Go (turn ${bt.id})`);
            else rec.errorEnd.emitGenerationError?.();
        }
        if (rec.contextUsage && !by.contextUsage) rec.completion?.emitContextUsage?.(rec.contextUsage);
        if (rec.usageToNode) releaseCompletion({ contextUsage: rec.completion?.contextUsage, emitContextUsage: rec.completion?.emitContextUsage });
        bt.endHeld = false;
        bt.endFinalizing?.();
        if (settle && this.host.settleTurnEndByGo) {
            return this.host.settleTurnEndByGo(bt.turn, settle).then(byGo => {
                if (byGo) return { settled: 'go', ...(byGo.followUpModel ? { followUpModel: byGo.followUpModel } : {}) };
                console.log(`[turn-finish] thread ${threadId}: Node's turn-end reads differ from Go's — Node settles it (turn ${bt.id})`);
                this.host.settleTurnEnd(bt.turn, { steerQueue: settle.steers });
                return { settled: 'node', reason: 'reads differ' };
            });
        }
        this.host.settleTurnEnd(bt.turn, rec.steerQueue ? { steerQueue: rec.steerQueue } : undefined);
        return settle ? { settled: 'node', reason: 'no settle host' } : {};
    }

    /**
     * Lifecycle slice D1: the head of the retry shell for a Go turn's rethrow
     * Go retries itself. Null = Node's shell takes it (adopt): a kind Go does
     * not retry, or no way to start the next attempt in Go. Otherwise, as the
     * shell: a stopped or superseded turn ends here (its cleanup, then the
     * shell's `finally`); else the failed attempt's ops are finalized and Go
     * gets the branch ({retry, retryId}); Node keeps the turn until Go's
     * /turn/retry.
     */
    private startRetry(bt: BridgedTurn, error: unknown): BridgeResponse | null {
        const host = this.host.retry;
        if (!host || !bt.hooks.runTurn) return null;
        const branch = host.classify(error);
        if (!branch) return null;
        const { turn, attempt } = bt;
        if (!host.holds(turn)) {
            this.host.settleTurnEnd(turn);
            return { status: 200, body: { ok: true, stopped: true } };
        }
        host.finalizeOpenOps(turn, error);
        const rec: PendingRetry = { id: crypto.randomUUID(), turn, attempt, error, kind: branch.kind, hooks: bt.hooks, timer: null };
        this.retries.set(rec.id, rec);
        this.touchRetry(rec);
        return {
            status: 200,
            body: {
                ok: true,
                retry: branch.kind,
                retryId: rec.id,
                ...(branch.kind === 'retryable'
                    ? { retryAfterMs: branch.retryAfterMs, errorType: branch.errorType, ...(branch.isTimeout ? { isTimeout: true } : {}) }
                    : {}),
            },
        };
    }

    /**
     * Lifecycle slice D1: /turn/retry {retryId, op, retryState} — Go's next
     * step of a retry startRetry handed it:
     * - `giveup`: the budget (or the empty-stream count) is spent: the give-up;
     * - `reset`: a backoff starts: the controller reset (Go's wait follows);
     * - `attempt`: the wait is over: the shell's checks, the retry's history
     *   refresh and the next attempt — a new Go turn (turn_run), or Node's
     *   shell when the attempt stays in Node.
     * A turn stopped or superseded since the finish ends here at any step
     * (`stopped`), as the shell's head would end it.
     */
    async retry(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.retryId !== 'string' || typeof body.op !== 'string') {
            return { status: 400, body: { error: 'retryId and op are required' } };
        }
        const rec = this.retries.get(body.retryId);
        const host = this.host.retry;
        if (!rec || !host) return { status: 404, body: { error: 'unknown retry' } };
        const state = retryStateFromWire(body.retryState);
        const { turn } = rec;
        switch (body.op) {
            case 'giveup':
                this.endRetry(rec);
                // G7 (c) part 2: Go's generation_error, sent when it agrees with Node's.
                if (host.holds(turn)) host.giveUp(turn, rec.error, rec.kind, state.attempt, isRecord(body.generationError) ? body.generationError : undefined);
                this.host.settleTurnEnd(turn);
                return { status: 200, body: { ok: true } };
            case 'reset':
                if (rec.kind !== 'retryable' || rec.setAcked) return { status: 400, body: { error: 'reset is for a retryable error, once' } };
                if (!host.holds(turn)) {
                    this.endRetry(rec);
                    this.host.settleTurnEnd(turn);
                    return { status: 200, body: { ok: true, stopped: true } };
                }
                host.discardPartialOnRetry?.(turn, rec.attempt, rec.error);
                rec.setAcked = host.resetController(turn, isGoGid(body.gid) ? body.gid : undefined).catch(err => {
                    console.warn('[GoTurn] retry gen set ack failed:', err);
                    return false;
                });
                this.touchRetry(rec);
                return { status: 200, body: { ok: true } };
            case 'attempt':
                if (rec.kind === 'retryable' && !rec.setAcked) return { status: 400, body: { error: 'attempt before reset' } };
                this.endRetry(rec);
                return this.retryAttempt(rec, state);
            default:
                return { status: 400, body: { error: `unknown op ${body.op}` } };
        }
    }

    private async retryAttempt(rec: PendingRetry, state: GoRetryState): Promise<BridgeResponse> {
        const host = this.host.retry!;
        const { turn } = rec;
        let acked = true;
        let progressed = false;
        if (rec.kind === 'retryable') {
            acked = await rec.setAcked!;
            // Stopped or superseded (an edit resent) while waiting out the backoff.
            if (!host.holdsAfterBackoff(turn)) {
                this.host.settleTurnEnd(turn);
                return { status: 200, body: { ok: true, stopped: true } };
            }
            // Resume from the partial turn instead of replaying the prompt.
            const resumed = turn.refreshMessagesForRetry({ onlyIfCompacted: false });
            if (resumed.rebased) console.log(`[RETRY] Rebased the retry prompt on the compaction the interrupted attempt persisted`);
            if (resumed.added > 0) console.log(`[RETRY] Resuming from ${resumed.added} message(s) persisted by the interrupted attempt`);
            // The attempt finished a tool step before it failed: a new streak
            // (Go's budget). A half-written reply alone — or a stuck tool fixed
            // into output-error by cleanup — keeps counting.
            progressed = resumed.progressed && (rec.attempt.hadFinishedToolStep !== false || resumed.added > 1);
        } else {
            // The shell has no check here; a stop during the wait ends the next
            // attempt at its head. Go's next attempt never starts on one.
            if (!host.holds(turn)) {
                this.host.settleTurnEnd(turn);
                return { status: 200, body: { ok: true, stopped: true } };
            }
            // The empty attempt's bubble is discarded, but a compaction it ran
            // before sending is persisted: retry on the compacted view.
            if (turn.refreshMessagesForRetry({ onlyIfCompacted: true }).rebased) {
                console.log(`[RETRY] Rebased the retry prompt on the compaction the empty attempt persisted`);
            }
        }
        const begun = await this.beginAttempt(turn, rec.hooks, Promise.resolve(), { state, progressed });
        const out = begun.body as { kind?: string; turnId?: string; reason?: string; adopted?: boolean };
        if (out.kind === 'go') {
            try {
                rec.hooks.runTurn!(begun.body as Record<string, unknown>, acked);
            } catch (err) {
                console.error(`[GoTurn] thread ${turn.threadId}: starting the retry's turn failed:`, err);
            }
            return { status: 200, body: { ok: true, turnId: out.turnId } };
        }
        if (out.kind !== 'done') console.log(`[GoTurn] thread ${turn.threadId}: retry stays in Node (${out.reason}${out.adopted ? ', adopted' : ''})`);
        return { status: 200, body: { ok: true, node: true } };
    }

    /** Lifecycle slice D1: a retry Go never came back for (Go gone or stuck) ends as a stop would. */
    private touchRetry(rec: PendingRetry): void {
        if (rec.timer) clearTimeout(rec.timer);
        rec.timer = setTimeout(() => {
            if (this.retries.get(rec.id) !== rec) return;
            console.warn(`[GoTurn] thread ${rec.turn.threadId}: retry ${rec.id} had no call from Go in ${RETRY_HOLD_MS}ms — stopping it`);
            this.abandonRetry(rec);
        }, RETRY_HOLD_MS);
        rec.timer.unref?.();
    }

    private endRetry(rec: PendingRetry): void {
        if (rec.timer) clearTimeout(rec.timer);
        rec.timer = null;
        if (this.retries.get(rec.id) === rec) this.retries.delete(rec.id);
    }

    private abandonRetry(rec: PendingRetry): void {
        this.endRetry(rec);
        if (this.host.ownsThread(rec.turn)) this.host.stopGeneration(rec.turn.threadId);
        this.host.settleTurnEnd(rec.turn);
    }

    /**
     * Bash output or a subagent event of a running turn: it is alive. Keeps the
     * idle timer from dropping a long tool and resets Go's inactivity watchdog
     * (Node's streamTurn resets its own through externalResetRef).
     */
    private onTurnActivity(bt: BridgedTurn): void {
        if (bt.aborted || this.turns.get(bt.id) !== bt) return;
        const now = Date.now();
        if (now - bt.lastActivityAt < ACTIVITY_NOTIFY_MS) return;
        bt.lastActivityAt = now;
        this.touch(bt);
        try {
            bt.notifyActivity?.(bt.id);
        } catch (err) {
            console.warn('[GoTurn] turn_activity notify failed:', err);
        }
    }

    /** B3: one assistant-row operation (see GoRowRequest). */
    async row(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.turnId !== 'string' || typeof body.op !== 'string' || !ROW_OPS.has(body.op)) {
            return { status: 400, body: { error: 'turnId and op (first|stream|stopped|read|reindex|touch) are required' } };
        }
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        const presendRefused = this.applyPresend(bt, body);
        if (presendRefused) return presendRefused;
        const op = body.op as GoRowWireOp;
        if (bt.aborted && !ROW_OPS_AFTER_ABORT.has(op)) return { status: 200, body: { aborted: true } };
        if (op === 'touch') {
            // go-bridge(turn-row): Go writes this streaming row itself (server-go/internal/turns/streamrow.go).
            this.touch(bt);
            const injected = this.host.injectedParts?.(bt.attempt);
            // G7 (d) step 2: Go writes the first row itself (server-go/internal/turns/rowlocal.go)
            // with the insert options the first op would use.
            const insert = body.insert === true ? { insertOptions: toWire(bt.insertOptions ?? {}) } : {};
            return { status: 200, body: { ...(injected && injected.length > 0 ? { injectedParts: toWire(injected) } : {}), ...insert, aborted: false } };
        }
        if ((op === 'first' || op === 'stream' || op === 'stopped') && !isRecord(body.message)) {
            return { status: 400, body: { error: `op ${op} needs a message` } };
        }
        if (!this.host.writeRow) return { status: 501, body: { error: 'row writes are not available' } };
        if (!bt.aborted) this.touch(bt);
        const out = await this.host.writeRow(bt.turn, bt.attempt, {
            op,
            message: isRecord(body.message) ? (body.message as unknown as UIMessage) : undefined,
            insertOptions: bt.insertOptions,
            reasoningEnded: body.reasoningEnded === true,
        });
        const injected = this.host.injectedParts?.(bt.attempt);
        return {
            status: 200,
            body: { ...toWireRecord(out), ...(injected && injected.length > 0 ? { injectedParts: toWire(injected) } : {}), aborted: bt.aborted },
        };
    }

    /** B102: /turn/acp-continue {turnId} — the turn moves to the next bubble. */
    acpContinue(body: unknown): BridgeResponse {
        if (!isRecord(body) || typeof body.turnId !== 'string') return { status: 400, body: { error: 'turnId is required' } };
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        if (bt.aborted || bt.controller.signal.aborted) return { status: 200, body: { aborted: true } };
        if (!this.host.acpContinue) return { status: 501, body: { error: 'ACP continuations are not available' } };
        this.touch(bt);
        const next = this.host.acpContinue(bt.turn, bt.attempt);
        bt.insertOptions = next.insertOptions;
        return { status: 200, body: { messageStorageId: next.messageStorageId, uiMessageId: next.uiMessageId } };
    }

    /** B102: /acp-hooks {op, body} — answers {result}. */
    async acpHooks(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.op !== 'string') return { status: 400, body: { error: 'op is required' } };
        if (!this.host.acpHook) return { status: 501, body: { error: 'ACP hooks are not available' } };
        const result = await this.host.acpHook(body.op, body.body);
        return { status: 200, body: { result: result === undefined ? null : toWire(result) } };
    }

    /** B3: peek at (take=false) or take (take=true) the thread's steering messages. */
    async steering(body: unknown): Promise<BridgeResponse> {
        if (!isRecord(body) || typeof body.turnId !== 'string') return { status: 400, body: { error: 'turnId is required' } };
        if (body.add !== undefined) return this.steeringAdd(body.turnId, body.add);
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        if (bt.aborted) return { status: 200, body: { aborted: true, pending: 0 } };
        // B28: the take carries Go's queue (genreg, after a fence).
        if (body.take === true && Array.isArray(body.queue)) {
            this.host.steerMirrorCompare?.(
                'take',
                bt.turn.threadId,
                body.queue.filter((x): x is string => typeof x === 'string')
            );
        }
        const pending = this.host.pendingSteering?.(bt.turn.threadId) ?? 0;
        if (body.take !== true || pending === 0 || !this.host.takeSteering) return { status: 200, body: { pending } };
        this.touch(bt);
        // B30: the bodies Go holds for its queue, folded by the host (none
        // sent: Go keeps no bodies for it, e.g. above the size cap).
        const go = Array.isArray(body.queue)
            ? { queue: body.queue.filter((x): x is string => typeof x === 'string'), bodies: Array.isArray(body.bodies) ? (body.bodies as unknown[]) : [] }
            : undefined;
        const taken = await this.host.takeSteering(bt.turn, bt.attempt, bt.prepared, go);
        if (!taken) return { status: 200, body: { pending: this.host.pendingSteering?.(bt.turn.threadId) ?? 0 } };
        bt.insertOptions = taken.insertOptions;
        return {
            status: 200,
            body: {
                steers: toWire(taken.steers),
                uiMessageId: taken.uiMessageId,
                messageStorageId: taken.messageStorageId,
                pending: 0,
            },
        };
    }

    /**
     * B24: a steer Go routed for this turn ({type, userMessage, userMessageMetadata}).
     * queued:false (the turn is not live, or Node's own path differs) tells Go to
     * hand the client's frame to Node unchanged.
     */
    private async steeringAdd(turnId: string, add: unknown): Promise<BridgeResponse> {
        if (!isRecord(add) || typeof add.type !== 'string' || !isRecord(add.userMessage) || !Array.isArray(add.userMessage.parts)) {
            return { status: 400, body: { error: 'add {type, userMessage} is required' } };
        }
        const bt = this.turns.get(turnId);
        if (!bt || bt.aborted || !this.host.ownsThread(bt.turn)) return { status: 200, body: { queued: false, reason: 'not-live' } };
        if (!this.host.steerAdd) return { status: 200, body: { queued: false, reason: 'unsupported' } };
        const um = add.userMessage as { role?: unknown; parts: UIMessage['parts'] };
        const role = (typeof um.role === 'string' ? um.role : 'user') as UIMessage['role'];
        const metadata = isRecord(add.userMessageMetadata) ? add.userMessageMetadata : undefined;
        const out = await this.host.steerAdd(bt.turn, add.type, { role, parts: um.parts }, metadata);
        if (out.queued) this.touch(bt);
        return { status: 200, body: out.reason ? { queued: out.queued, reason: out.reason } : { queued: out.queued } };
    }

    /**
     * B26: opens the turn's per-thread tool contexts (subagent events, bash
     * streaming) once — never for a stopped turn or one a newer turn replaced,
     * so nothing a stop closed is reopened.
     */
    private openContexts(bt: BridgedTurn, via: string): boolean {
        if (bt.aborted || !this.host.ownsThread(bt.turn)) return false;
        if (bt.contextOpen) return true;
        bt.contextOpen = true;
        if (bt.contextHooks) this.host.openToolContext?.(bt.turn, bt.attempt, bt.contextHooks);
        console.log(`[GoTurn] turn ${bt.id}: tool contexts opened ${via}`);
        return true;
    }

    /**
     * B24/B26: /turn/tool-context/open — Go opens the turn's per-thread tool
     * contexts as its runner starts (prepare no longer does). Idempotent;
     * answers open:false for a stopped turn (and opens nothing).
     */
    toolContextOpen(body: unknown): BridgeResponse {
        if (!isRecord(body) || typeof body.turnId !== 'string') return { status: 400, body: { error: 'turnId is required' } };
        const bt = this.turns.get(body.turnId);
        if (!bt) return { status: 404, body: { error: 'unknown turn' } };
        if (!this.openContexts(bt, 'by Go')) return { status: 200, body: { open: false, aborted: bt.aborted } };
        return { status: 200, body: { open: true } };
    }

    /**
     * B24: /turn/tool-context/close {turnId, reason:'stop'} — a user stop Go serves
     * for a turn it streams. The first call is stopGeneration's context phase
     * (abort, registry, processes, hooks) and answers stopped:false when the turn
     * is not live any more (it finished: Go hands the stop to Node, which resets).
     * Go then writes isGenerating:false and broadcasts thread_generating and
     * generation_stopped; `settle:true` runs the row phase and releases the turn.
     */
    /**
     * The route's /turn/tool-context/close: go-bridge(turn-finalize) — a stop or
     * supersede during the turn's finalize window waits for the finish, then
     * finds the turn gone (stopped:false: Go hands it to Node, which resets).
     */
    async toolContextCloseRoute(body: unknown): Promise<BridgeResponse> {
        const bt = isRecord(body) && typeof body.turnId === 'string' && body.settle !== true ? this.turns.get(body.turnId) : undefined;
        // Lifecycle slice C: Go's stop gate claimed the turn before serving this.
        if (bt && this.host.stopGate) bt.stopClaimed = true;
        const finalizing = bt?.finalizing;
        if (finalizing) await finalizing;
        return this.toolContextClose(body);
    }

    /**
     * Lifecycle endgame F4: Go's finish or end state, pushed on the bridge
     * socket (`{op:'turn_call', reqId, call:'finish'|'end-state', body}`) in
     * order with Go's other frames; the answer goes back as turn_reply. The
     * same handlers as /turn/finish and /turn/end-state.
     */
    async pushedCall(call: unknown, body: unknown): Promise<BridgeResponse> {
        const turnId = isRecord(body) && typeof body.turnId === 'string' ? body.turnId : '';
        // Lifecycle endgame F5: a row op (/turn/row's body and answer).
        if (call === 'row') {
            const op = isRecord(body) && typeof body.op === 'string' ? body.op : '?';
            // touch and stream run about once a second: only the others are logged.
            if (op !== 'touch' && op !== 'stream') console.log(`[GoTurn] turn ${turnId}: row ${op} pushed by Go`);
            return this.row(body);
        }
        // Lifecycle endgame F8: a retry step (/turn/retry's body and answer).
        if (call === 'retry') {
            const rec = isRecord(body) && typeof body.retryId === 'string' ? this.retries.get(body.retryId) : undefined;
            const op = isRecord(body) && typeof body.op === 'string' ? body.op : '?';
            console.log(`[GoTurn] thread ${rec?.turn.threadId ?? '?'}: retry ${op} pushed by Go`);
            return this.retry(body);
        }
        // go-bridge(turnpresend), request build R7a: the pre-send compaction's
        // persist (op persisted / persist), or the whole of it handed back (op node).
        if (call === 'presend') {
            const bt = this.turns.get(turnId);
            if (!bt || !isRecord(body)) return { status: 404, body: { error: 'unknown turn' } };
            const op = typeof body.op === 'string' ? body.op : '?';
            console.log(`[GoTurn] turn ${turnId}: pre-send compaction ${op} pushed by Go`);
            try {
                if (op === 'node') {
                    if (!bt.prepared.runPresendInNode) return { status: 200, body: { signatures: [] } };
                    const out = await bt.prepared.runPresendInNode(bt.prepared);
                    bt.insertOptions = bt.prepared.insertOptions as Record<string, unknown> | undefined;
                    return { status: 200, body: { ...(out.messages ? { messages: toWire(out.messages) } : {}), signatures: out.signatures } };
                }
                if ((op === 'persisted' || op === 'persist') && bt.prepared.presendPersistCall) {
                    await bt.prepared.presendPersistCall(body);
                    return { status: 200, body: { ok: true } };
                }
            } catch (error) {
                console.error(`[GoTurn] turn ${turnId}: pre-send compaction ${op} failed:`, error);
                return { status: 500, body: { error: error instanceof Error ? error.message : String(error) } };
            }
            return { status: 400, body: { error: `unknown presend op ${op}` } };
        }
        if (call === 'finish') {
            console.log(`[GoTurn] turn ${turnId}: finish pushed by Go`);
            return this.finish(body);
        }
        if (call === 'end-state') {
            const rec = isRecord(body) && typeof body.id === 'string' ? this.ends.get(body.id) : undefined;
            console.log(`[GoTurn] turn ${rec?.bt.id ?? '?'}: end state pushed by Go`);
            return this.endState(body);
        }
        return { status: 400, body: { error: `unknown call ${String(call)}` } };
    }

    /**
     * Lifecycle endgame F2: Go's gen frame on the bridge socket —
     * `{action:'abort', turnId, gid, reason:'stop'|'supersede'}` is
     * /turn/tool-context/close's first call (its answer goes back as
     * gen_aborted), `{action:'settle', turnId}` a stop's row phase (no
     * answer). Only the controller of generation `gid` (the one Go's
     * registry names) is aborted; another one answers stopped:false and Go
     * hands the client's frame to Node. null: nothing to answer.
     */
    async genFrame(body: Record<string, unknown>): Promise<Record<string, unknown> | null> {
        const turnId = typeof body.turnId === 'string' ? body.turnId : '';
        if (body.action === 'settle') {
            const r = this.toolContextClose({ turnId, reason: 'stop', settle: true });
            console.log(`[GoTurn] turn ${turnId}: stop settled from Go's frame (${(r.body as { settled?: boolean }).settled ? 'settled' : 'not held'})`);
            return null;
        }
        if (body.action !== 'abort') return null;
        const reason = body.reason === 'supersede' ? 'supersede' : 'stop';
        const bt = this.turns.get(turnId);
        if (bt && typeof body.gid === 'number' && body.gid > 0 && generationId(bt.turn.abortController) !== body.gid) {
            console.warn(`[GoTurn] turn ${turnId}: Go's ${reason} names generation ${body.gid}, the turn runs ${generationId(bt.turn.abortController)} — not aborted`);
            return { stopped: false };
        }
        const res = await this.toolContextCloseRoute({ turnId, reason });
        const answer = isRecord(res.body) ? res.body : { stopped: false };
        if (answer.stopped === true) console.log(`[GoTurn] turn ${turnId}: generation ${String(body.gid ?? '?')} aborted from Go's frame (${reason})`);
        return answer;
    }

    toolContextClose(body: unknown): BridgeResponse {
        if (!isRecord(body) || typeof body.turnId !== 'string') return { status: 400, body: { error: 'turnId is required' } };
        if (body.reason === 'supersede') return this.supersedeClose(body.turnId);
        if (body.reason !== 'stop') return { status: 400, body: { error: "reason must be 'stop' or 'supersede'" } };
        if (body.settle === true) {
            const held = this.held.get(body.turnId);
            if (!held) return { status: 200, body: { settled: false } };
            this.settleHeld(held);
            return { status: 200, body: { settled: true } };
        }
        const bt = this.turns.get(body.turnId);
        if (!bt || bt.aborted || !this.host.ownsThread(bt.turn) || !this.host.closeToolContext) {
            return { status: 200, body: { stopped: false } };
        }
        // Held before the abort: onTurnAborted must not release the turn yet.
        bt.stopHeld = setTimeout(() => {
            console.warn(`[GoTurn] turn ${bt.id} (thread ${bt.turn.threadId}): Go's stop never settled — settling here`);
            this.settleHeld(bt);
        }, STOP_HOLD_MS);
        bt.stopHeld.unref?.();
        this.held.set(bt.id, bt);
        if (!this.host.closeToolContext(bt.turn.threadId)) {
            // Unreachable while ownsThread held; keep the turn unheld if it happens.
            this.unhold(bt);
            return { status: 200, body: { stopped: false } };
        }
        return { status: 200, body: { stopped: true, threadId: bt.turn.threadId } };
    }

    /**
     * B27: /turn/tool-context/close {turnId, reason:'supersede'} — a retry, edit
     * or regenerate Go claimed as `supersede` while this turn runs. Go executes
     * stopGeneration(threadId, {superseded:true}): the context phase and the row
     * phase here, at once, with no isGenerating write and no broadcast (the new
     * turn sets it back itself). The release (releaseStoppedTurn + settleTurnEnd)
     * waits until the new turn registers on the thread (releaseSuperseded, from
     * activeGenerations' `set`), the claim ends, or STOP_HOLD_MS — so
     * settleTurnEnd's safety net sees the thread taken over and never broadcasts
     * a bare thread_generating:false between the two turns (rule 7). `inflight`
     * is the turn's in-flight assistant row, for regenerateRetryTarget.
     */
    private supersedeClose(turnId: string): BridgeResponse {
        const bt = this.turns.get(turnId);
        if (!bt || bt.aborted || !this.host.ownsThread(bt.turn) || !this.host.closeToolContext) {
            return { status: 200, body: { stopped: false } };
        }
        const threadId = bt.turn.threadId;
        const inflight = this.host.inflightMessageStorageId?.(threadId) ?? null;
        bt.stopHeld = setTimeout(() => {
            console.warn(`[GoTurn] turn ${bt.id} (thread ${threadId}): superseded, but no new turn registered — releasing it here`);
            this.releaseHeld(bt);
        }, STOP_HOLD_MS);
        bt.stopHeld.unref?.();
        bt.superseded = true;
        this.held.set(bt.id, bt);
        if (!this.host.closeToolContext(threadId)) {
            this.unhold(bt);
            bt.superseded = false;
            return { status: 200, body: { stopped: false } };
        }
        try {
            this.host.settleStoppedRows?.(threadId);
        } catch (err) {
            console.error(`[GoTurn] settling the superseded rows of thread ${threadId} failed:`, err);
        }
        console.log(`[GoTurn] thread ${threadId}: turn ${bt.id} superseded by the Go server (release held until the new turn registers)`);
        return { status: 200, body: { stopped: true, threadId, inflight } };
    }

    /**
     * B27: the new turn registered on this thread (or the superseding send's
     * prepare ended): release the superseded turns held for it.
     */
    releaseSuperseded(threadId: string, why: string): void {
        for (const bt of [...this.held.values()]) {
            if (!bt.superseded || bt.turn.threadId !== threadId) continue;
            console.log(`[GoTurn] thread ${threadId}: superseded turn ${bt.id} released (${why})`);
            this.releaseHeld(bt);
        }
    }

    private releaseHeld(bt: BridgedTurn): void {
        if (!this.held.has(bt.id)) return;
        this.unhold(bt);
        setImmediate(() => {
            this.host.releaseStoppedTurn(bt.turn, bt.attempt, bt.abortReason);
            this.host.settleTurnEnd(bt.turn);
        });
    }

    private unhold(bt: BridgedTurn): void {
        if (bt.stopHeld) clearTimeout(bt.stopHeld);
        bt.stopHeld = null;
        this.held.delete(bt.id);
    }

    /** stopGeneration's row phase for a Go-served stop, then the release onTurnAborted deferred. */
    private settleHeld(bt: BridgedTurn): void {
        if (!this.held.has(bt.id)) return;
        if (bt.superseded) {
            // Its rows were settled at the close; only the release is left.
            this.releaseHeld(bt);
            return;
        }
        this.unhold(bt);
        try {
            this.host.settleStoppedRows?.(bt.turn.threadId);
        } catch (err) {
            console.error(`[GoTurn] settling the stopped rows of thread ${bt.turn.threadId} failed:`, err);
        }
        console.log(`[GoTurn] thread ${bt.turn.threadId}: turn ${bt.id} stopped by the Go server`);
        setImmediate(() => {
            this.host.releaseStoppedTurn(bt.turn, bt.attempt, bt.abortReason);
            this.host.settleTurnEnd(bt.turn);
        });
    }

    sideEffects(body: unknown): BridgeResponse {
        if (!isRecord(body) || !isRecord(body.payload) || typeof body.payload.type !== 'string') {
            return { status: 400, body: { error: 'payload {type, data} is required' } };
        }
        const { type, data } = body.payload;
        const send = this.host.threadSyncSideEffects(type, data);
        return { status: 200, body: { ok: true, send } };
    }

    /** Stops every bridged turn (server shutdown, Go bridge gone). */
    dispose(reason?: string): void {
        for (const bt of [...this.held.values()]) this.settleHeld(bt);
        // Lifecycle slice D1: a retry waiting on Go has no Go to come back.
        for (const rec of [...this.retries.values()]) {
            if (reason) console.log(`[GoTurn] thread ${rec.turn.threadId}: retry ${rec.id} stopped (${reason})`);
            this.abandonRetry(rec);
        }
        // Lifecycle slice D2: an end state Go was to write is Node's now.
        for (const rec of [...this.ends.values()]) this.settleEnd(rec, NOTHING_BY_GO);
        for (const bt of [...this.turns.values()]) {
            if (!bt.aborted && this.host.ownsThread(bt.turn)) {
                if (reason) console.log(`[GoTurn] thread ${bt.turn.threadId}: turn ${bt.id} stopped (${reason})`);
                bt.stopClaimed = true; // the Go bridge is gone: no stop gate to ask
                this.host.stopGeneration(bt.turn.threadId);
            }
            this.drop(bt);
        }
    }

    private adopt(adopted: AdoptedTurn): void {
        void this.host.adoptTurn(adopted).catch(err => console.error(`[GoTurn] adopted turn failed (thread ${adopted.turn.threadId}):`, err));
    }

    /**
     * go-bridge(turn-touch): parts were queued for the row `messageStorageId`
     * (send-photo's injection): the Go turn writing it reads them on its next
     * row (turn_injected makes that row touch).
     */
    injected(messageStorageId: string): void {
        for (const bt of this.turns.values()) {
            if (bt.aborted || bt.attempt.messageStorageId !== messageStorageId) continue;
            try {
                bt.notifyInjected?.(bt.id);
            } catch (err) {
                console.warn('[GoTurn] turn_injected notify failed:', err);
            }
        }
    }

    private touch(bt: BridgedTurn): void {
        if (bt.idleTimer) clearTimeout(bt.idleTimer);
        bt.idleTimer = setTimeout(() => this.onIdle(bt), bt.aborted ? this.abortedGraceMs : this.idleTimeoutMs);
        bt.idleTimer.unref?.();
    }

    private onIdle(bt: BridgedTurn): void {
        if (this.turns.get(bt.id) !== bt) return;
        if (!bt.aborted && this.host.waitsOnUser) {
            const still = () => this.turns.get(bt.id) === bt && !bt.aborted;
            void this.host.waitsOnUser(bt.turn.threadId).then(
                waiting => {
                    if (!still()) return;
                    if (waiting) this.touch(bt);
                    else this.idleOut(bt);
                },
                () => {
                    if (still()) this.idleOut(bt);
                }
            );
            return;
        }
        this.idleOut(bt);
    }

    private idleOut(bt: BridgedTurn): void {
        if (this.turns.get(bt.id) !== bt) return;
        if (!bt.aborted) {
            console.warn(`[GoTurn] turn ${bt.id} (thread ${bt.turn.threadId}) idle for ${this.idleTimeoutMs}ms — stopping it`);
            // A stuck Go stream must not leave the thread generating: stop it the way the
            // Stop button does when this turn still owns the thread, else just cut it loose.
            bt.stopClaimed = true; // the Go side is stuck: no stop gate to ask
            if (this.host.ownsThread(bt.turn)) this.host.stopGeneration(bt.turn.threadId);
            else bt.controller.abort();
        }
        this.drop(bt);
    }

    private onTurnAborted(bt: BridgedTurn): void {
        if (bt.aborted) return;
        bt.aborted = true;
        if (this.turns.get(bt.id) === bt) {
            try {
                bt.notifyAborted?.(bt.id);
            } catch (err) {
                console.warn('[GoTurn] turn_aborted notify failed:', err);
            }
            // B24: a stop Go serves releases the turn once its broadcasts are out
            // (tool-context/close settle).
            if (this.held.has(bt.id)) {
                this.touch(bt);
                return;
            }
            // The abort fires inside stopGeneration before it resets the thread and
            // broadcasts; settle after it so the safety net sees the settled state.
            setImmediate(() => {
                this.host.releaseStoppedTurn(bt.turn, bt.attempt, bt.abortReason);
                this.host.settleTurnEnd(bt.turn);
            });
            this.touch(bt); // now the grace timer
        }
    }

    private drop(bt: BridgedTurn): void {
        // C3: a compaction parked on Go's summary must not hang with the turn gone.
        bt.pendingSummary?.reject(new Error('turn ended before its summary call answered'));
        bt.pendingSummary = undefined;
        if (bt.idleTimer) clearTimeout(bt.idleTimer);
        bt.idleTimer = null;
        bt.controller.signal.removeEventListener('abort', bt.onAbort);
        if (this.turns.get(bt.id) === bt) this.turns.delete(bt.id);
    }
}

type RouteApp = { post: (path: string, handler: (req: any, res: any) => unknown) => unknown };

/** Mounts the endpoints. `authorized` checks X-Alma-Go-Secret. */
export function registerGoTurnBridgeRoutes(app: RouteApp, bridge: GoTurnBridge, authorized: (req: any) => boolean): void {
    const route = (path: string, run: (body: unknown) => BridgeResponse | Promise<BridgeResponse>) => {
        app.post(path, async (req: any, res: any) => {
            if (!authorized(req)) return res.status(403).end();
            try {
                // The call's side model calls (tool-model analyses, vision,
                // tool search) name the turn's chat as x-session-id.
                const out = await runInLlmSession(bridge.sessionOf(req.body), () => run(req.body));
                res.status(out.status).json(out.body);
            } catch (error) {
                console.error(`[GoTurn] ${path} failed:`, error);
                res.status(500).json({ error: error instanceof Error ? error.message : String(error) });
            }
        });
    };
    route('/__alma_go/turn/prepare', body => bridge.prepare(body));
    route('/__alma_go/turn/tool', body => bridge.tool(body));
    route('/__alma_go/turn/shell/close', body => bridge.shellClose(body));
    route('/__alma_go/turn/shell/steer', body => bridge.shellSteer(body));
    route('/__alma_go/turn/bash', body => bridge.bash(body));
    route('/__alma_go/turn/task', body => bridge.task(body));
    route('/__alma_go/turn/task-run', body => bridge.taskRun(body));
    route('/__alma_go/turn/ptc', body => bridge.ptc(body));
    route('/__alma_go/turn/finish', body => bridge.finish(body));
    route('/__alma_go/turn/retry', body => bridge.retry(body));
    route('/__alma_go/turn/end-state', body => bridge.endState(body));
    route('/__alma_go/turn/finalize', body => bridge.finalize(body));
    route('/__alma_go/turn/broadcast-side-effects', body => bridge.sideEffects(body));
    route('/__alma_go/turn/row', body => bridge.row(body));
    route('/__alma_go/turn/steering', body => bridge.steering(body));
    route('/__alma_go/turn/validate', body => bridge.validate(body));
    route('/__alma_go/turn/trace', body => bridge.trace(body));
    route('/__alma_go/turn/abort', body => bridge.abort(body));
    route('/__alma_go/turn/persist-image', async body => bridge.persistImage(body));
    route('/__alma_go/turn/compact', body => bridge.compact(body));
    route('/__alma_go/turn/history-node', body => bridge.historyNode(body));
    route('/__alma_go/turn/tool-result', body => bridge.toolResult(body));
    route('/__alma_go/turn/resolve-proxy', body => bridge.resolveProxy(body));
    route('/__alma_go/turn/tool-context/open', body => bridge.toolContextOpen(body));
    route('/__alma_go/turn/tool-context/close', body => bridge.toolContextCloseRoute(body));
    route('/__alma_go/turn/acp-continue', body => bridge.acpContinue(body));
    route('/__alma_go/acp-hooks', body => bridge.acpHooks(body));
}
