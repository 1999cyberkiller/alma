/**
 * useChat -- Hook for chat messaging and streaming
 *
 * Messages use an ordered `parts` array (text and tool parts interleaved)
 * to preserve the actual streaming sequence.
 */
import { useState, useCallback, useRef, useEffect } from 'react';
import { writeFileSync, readFileSync, mkdirSync } from 'fs';
import { join } from 'path';
import { homedir } from 'os';
import { AlmaWebSocket, type StreamEvent, type ProgressData } from '../api/websocket.js';
import { api } from '../api/client.js';
import type { ChatMessage, MessagePart } from '../components/MessageBubble.js';
import type { ToolCallData, SubagentToolPart } from '../components/ToolCall.js';

const HISTORY_FILE = join(homedir(), '.config', 'astra-app', 'input-history.txt');
const MAX_HISTORY = 100;

function appendInputHistory(text: string) {
    try {
        mkdirSync(join(homedir(), '.config', 'astra-app'), { recursive: true });
        let lines: string[] = [];
        try {
            lines = readFileSync(HISTORY_FILE, 'utf-8').split('\n').filter(Boolean);
        } catch {
            /* file doesn't exist yet */
        }
        // Deduplicate consecutive: skip if same as last entry
        if (lines.length > 0 && lines[lines.length - 1] === text) return;
        lines.push(text);
        // Trim to max entries
        if (lines.length > MAX_HISTORY) lines = lines.slice(lines.length - MAX_HISTORY);
        writeFileSync(HISTORY_FILE, lines.join('\n') + '\n', 'utf-8');
    } catch {
        /* ignore */
    }
}

function loadInputHistory(): string[] {
    try {
        return readFileSync(HISTORY_FILE, 'utf-8').split('\n').filter(Boolean);
    } catch {
        return [];
    }
}

let msgIdCounter = 0;
function nextMsgId(): string {
    return `msg-${Date.now()}-${++msgIdCounter}`;
}

export interface ProgressStatus {
    memory?: { stage: string; message: string; count?: number };
    skill?: { stage: string; message: string; count?: number };
    toolAnalysis?: { stage: string; message: string };
}

export interface ImageAttachment {
    data: string; // base64
    mediaType: string;
    filename?: string;
}

interface PendingMessage {
    text: string;
    images?: ImageAttachment[];
}

// -- Helpers to update the parts array immutably --

/** Append text to the last text part, or create a new text part if needed. */
function appendText(parts: MessagePart[], delta: string): MessagePart[] {
    const result = [...parts];
    const last = result[result.length - 1];
    if (last && last.type === 'text') {
        result[result.length - 1] = { type: 'text', text: last.text + delta };
    } else {
        result.push({ type: 'text', text: delta });
    }
    return result;
}

/** Push a new tool part. */
function addToolPart(parts: MessagePart[], tool: ToolCallData): MessagePart[] {
    return [...parts, { type: 'tool', tool }];
}

/** Update a tool in the parts by toolCallId. */
function updateToolInParts(parts: MessagePart[], toolCallId: string, updater: (t: ToolCallData) => ToolCallData): MessagePart[] {
    return parts.map(p => {
        if (p.type === 'tool' && p.tool.toolCallId === toolCallId) {
            return { type: 'tool', tool: updater(p.tool) };
        }
        return p;
    });
}

/** Find the last non-done tool in parts (running or pending). */
function findLastActiveTool(parts: MessagePart[]): ToolCallData | undefined {
    for (let i = parts.length - 1; i >= 0; i--) {
        const p = parts[i];
        if (p.type === 'tool' && (p.tool.state === 'running' || p.tool.state === 'pending')) return p.tool;
    }
    return undefined;
}

/** Update the last active tool. Used by tool_input_append when we don't have toolCallId. */
function updateLastActiveTool(parts: MessagePart[], updater: (t: ToolCallData) => ToolCallData): MessagePart[] {
    const active = findLastActiveTool(parts);
    if (active) return updateToolInParts(parts, active.toolCallId, updater);
    return parts;
}

// ── Subagent accumulator ─────────────────────────────────────────

interface SubagentRawPart {
    type: string;
    text?: string;
    toolName?: string;
    toolCallId?: string;
    state?: string;
    input?: Record<string, string>;
}

interface SubagentAcc {
    parentToolCallId?: string;
    parts: SubagentRawPart[];
    isStreaming: boolean;
}

/** Apply a single delta to the subagent accumulator's parts array */
function applySubagentDelta(acc: SubagentAcc, delta: Record<string, unknown>): void {
    const type = delta.type as string;
    switch (type) {
        case 'part_add': {
            const part = delta.part as Record<string, unknown>;
            if (!part) break;
            acc.parts.push({
                type: (part.type as string) || 'text',
                text: (part.text as string) || '',
                toolName: part.toolName as string | undefined,
                toolCallId: part.toolCallId as string | undefined,
                state: part.state as string | undefined,
                input: part.args ? { ...(part.args as Record<string, string>) } : undefined,
            });
            break;
        }
        case 'text_append': {
            const idx = delta.partIndex as number;
            const part = acc.parts[idx];
            if (part && (part.type === 'text' || part.type === 'reasoning')) {
                part.text = (part.text || '') + (delta.text as string);
            }
            break;
        }
        case 'tool_input_append': {
            const idx = delta.partIndex as number;
            const part = acc.parts[idx];
            if (part) {
                if (!part.input) part.input = {};
                const key = delta.inputKey as string;
                part.input[key] = (part.input[key] || '') + (delta.text as string);
            }
            break;
        }
        case 'tool_output_set': {
            const idx = delta.partIndex as number;
            const part = acc.parts[idx];
            if (part) {
                part.state = delta.state as string;
            }
            break;
        }
        case 'part_update': {
            let idx = delta.partIndex as number;
            if (idx === -1 && delta.toolCallId) {
                idx = acc.parts.findIndex(p => p.toolCallId === (delta.toolCallId as string));
            }
            if (idx >= 0 && idx < acc.parts.length) {
                const part = acc.parts[idx];
                const updates = delta.updates as Record<string, unknown>;
                if (updates) {
                    if (updates.state) part.state = updates.state as string;
                    if (updates.toolName) part.toolName = updates.toolName as string;
                }
            }
            break;
        }
    }
}

/** Convert accumulated subagent parts to ToolCallData fields */
function subagentAccToToolData(acc: SubagentAcc): {
    subagentText?: string;
    subagentTools?: SubagentToolPart[];
    subagentStreaming: boolean;
} {
    const tools: SubagentToolPart[] = [];
    let text = '';

    for (const part of acc.parts) {
        if (part.type === 'text' || part.type === 'reasoning') {
            if (part.text) text += part.text;
        } else if (part.type.startsWith('tool')) {
            const rawState = part.state || '';
            const state: ToolCallData['state'] =
                rawState === 'done' || rawState === 'result' || rawState === 'output-available'
                    ? 'done'
                    : rawState === 'error' || rawState === 'output-error' || rawState === 'output-denied'
                      ? 'error'
                      : 'running';
            tools.push({
                toolName: part.toolName || part.type.replace(/^tool-/, ''),
                toolCallId: part.toolCallId || '',
                state,
                args: part.input ? JSON.stringify(part.input) : undefined,
            });
        }
    }

    return {
        subagentText: text || undefined,
        subagentTools: tools.length > 0 ? tools : undefined,
        subagentStreaming: acc.isStreaming,
    };
}

export function useChat() {
    const [messages, setMessages] = useState<ChatMessage[]>([]);
    const [isGenerating, setIsGenerating] = useState(false);
    const [currentThreadId, setCurrentThreadId] = useState<string | null>(null);
    const [tokenCount, setTokenCount] = useState(0);
    const [progress, setProgress] = useState<ProgressStatus>({});
    const [pendingMessages, setPendingMessages] = useState<PendingMessage[]>([]);
    const [connected, setConnected] = useState(false);
    const wsRef = useRef<AlmaWebSocket | null>(null);
    const streamingMsgRef = useRef<string | null>(null);
    const defaultModelRef = useRef<string>('');
    const threadIdRef = useRef<string | null>(null);
    const subagentMapRef = useRef<Map<string, SubagentAcc>>(new Map());

    // ── Streaming throttle ──────────────────────────────────────
    // Buffer high-frequency deltas and flush at ~20fps to reduce terminal flickering.
    // Without this, every token (10-50/sec) triggers a full React tree re-render.
    const STREAM_FLUSH_MS = 50;
    const textBuf = useRef('');
    const reasoningBuf = useRef('');
    const tokenBuf = useRef(0);
    const flushTimer = useRef<ReturnType<typeof setInterval> | null>(null);

    const flushDeltas = useCallback(() => {
        const text = textBuf.current;
        const reasoning = reasoningBuf.current;
        const tokens = tokenBuf.current;
        if (!text && !reasoning && tokens === 0) return;

        textBuf.current = '';
        reasoningBuf.current = '';
        tokenBuf.current = 0;

        const msgId = streamingMsgRef.current;
        if (!msgId) return;

        setMessages(prev =>
            prev.map(m => {
                if (m.id !== msgId) return m;
                let updated = m;
                if (text) updated = { ...updated, parts: appendText(updated.parts, text) };
                if (reasoning) updated = { ...updated, thinking: (updated.thinking || '') + reasoning };
                return updated;
            })
        );

        if (tokens > 0) setTokenCount(c => c + tokens);
    }, []);

    useEffect(() => {
        threadIdRef.current = currentThreadId;
    }, [currentThreadId]);

    const setModel = useCallback((model: string) => {
        defaultModelRef.current = model;
    }, []);

    /* eslint-disable react-hooks/exhaustive-deps */
    const processPendingQueue = useCallback(() => {
        setPendingMessages(queue => {
            if (queue.length === 0) return queue;
            const [next, ...rest] = queue;
            setTimeout(() => doSend(next.text, true, next.images), 0);
            return rest;
        });
    }, []);
    /* eslint-enable react-hooks/exhaustive-deps */

    const doSend = useCallback(async (text: string, fromQueue = false, images?: ImageAttachment[]) => {
        // Persist for up-arrow recall (cross-session)
        appendInputHistory(text);

        // ── Show user message immediately (optimistic update) ──
        // This must happen BEFORE any async calls so the UI updates instantly.
        if (fromQueue) {
            setMessages(prev => {
                let found = false;
                return prev.map(m => {
                    if (!found && m.role === 'user' && m.isPending && getTextFromParts(m.parts) === text) {
                        found = true;
                        return { ...m, isPending: false };
                    }
                    return m;
                });
            });
        } else {
            const userMsgId = nextMsgId();
            const userParts: MessagePart[] = [];
            if (images) {
                for (const img of images) {
                    // Display-only: empty data to avoid re-encoding 200KB+ on every render.
                    // Full image data is sent to backend via WebSocket separately.
                    userParts.push({ type: 'image', data: '', mediaType: img.mediaType, filename: img.filename });
                }
            }
            if (text) userParts.push({ type: 'text', text });
            setMessages(prev => [...prev, { id: userMsgId, role: 'user', parts: userParts }]);
        }

        const assistantId = nextMsgId();
        streamingMsgRef.current = assistantId;
        setProgress({});
        setMessages(prev => [...prev, { id: assistantId, role: 'assistant', parts: [], isStreaming: true }]);
        setIsGenerating(true);

        // ── Create thread if needed (async) ──
        let threadId = threadIdRef.current;

        if (!threadId) {
            try {
                const title = text.slice(0, 50).replace(/\n/g, ' ') || 'New Chat';
                const workspace = await api.ensureWorkspace(process.cwd());
                const thread = await api.createThread(title, workspace.id);
                threadId = thread.id;
                threadIdRef.current = threadId;
                setCurrentThreadId(threadId);
                wsRef.current?.setActiveThread(threadId);
            } catch (err) {
                // Thread creation failed — show error in assistant message
                const errorMsg = err instanceof Error ? err.message : String(err);
                setMessages(prev =>
                    prev.map(m =>
                        m.id === assistantId ? { ...m, parts: [{ type: 'text', text: `Error: Failed to create thread — ${errorMsg}` }], isStreaming: false } : m
                    )
                );
                streamingMsgRef.current = null;
                setIsGenerating(false);
                return;
            }
        }

        // Yield to event loop so React renders the user message + "Thinking…"
        // indicator BEFORE the potentially blocking JSON.stringify + ws.send.
        await new Promise(resolve => setTimeout(resolve, 0));

        if (wsRef.current) {
            wsRef.current.sendMessage(threadId, text, defaultModelRef.current || undefined, images);
        }

        // Safety timeout: if the backend never responds within 90s, unblock the TUI.
        const timeoutId = setTimeout(() => {
            if (streamingMsgRef.current === assistantId) {
                setMessages(prev =>
                    prev.map(m =>
                        m.id === assistantId
                            ? {
                                  ...m,
                                  parts: appendText(m.parts, '\n\nError: Generation timed out (90s). The backend may have failed to process this message.'),
                                  isStreaming: false,
                              }
                            : m
                    )
                );
                streamingMsgRef.current = null;
                setIsGenerating(false);
                setProgress({});
            }
        }, 90_000);
        // Clear timeout when generation completes (done/error events set streamingMsgRef to null)
        const checkClear = setInterval(() => {
            if (streamingMsgRef.current !== assistantId) {
                clearTimeout(timeoutId);
                clearInterval(checkClear);
            }
        }, 1000);
    }, []);

    // -- WebSocket setup --
    useEffect(() => {
        const ws = new AlmaWebSocket();
        wsRef.current = ws;
        ws.connect();

        // Start throttle timer for buffered streaming deltas
        flushTimer.current = setInterval(flushDeltas, STREAM_FLUSH_MS);

        api.getDefaultModel().then(m => {
            if (m) defaultModelRef.current = m;
        });

        /** Sync subagent content to the parent Task tool in messages state */
        const syncSubagent = (taskId: string) => {
            const acc = subagentMapRef.current.get(taskId);
            if (!acc) return;
            const msgId = streamingMsgRef.current;
            if (!msgId) return;

            const data = subagentAccToToolData(acc);

            setMessages(prev =>
                prev.map(m => {
                    if (m.id !== msgId) return m;
                    let matched = false;
                    const newParts = m.parts.map(p => {
                        if (matched || p.type !== 'tool' || p.tool.toolName !== 'Task') return p;
                        // Match by parentToolCallId if available, otherwise match any running Task
                        if (acc.parentToolCallId && p.tool.toolCallId !== acc.parentToolCallId) return p;
                        if (!acc.parentToolCallId && p.tool.state !== 'running' && p.tool.state !== 'pending') return p;
                        matched = true;
                        return { ...p, tool: { ...p.tool, ...data } };
                    });
                    return matched ? { ...m, parts: newParts } : m;
                })
            );
        };

        ws.on('stream', (event: StreamEvent) => {
            switch (event.type) {
                case 'connected':
                    setConnected(true);
                    break;
                case 'disconnected':
                    setConnected(false);
                    break;
                case 'text_delta': {
                    const delta = event.data as string;
                    if (streamingMsgRef.current) {
                        textBuf.current += delta;
                        tokenBuf.current += 1;
                    }
                    break;
                }

                case 'reasoning_delta': {
                    const delta = event.data as string;
                    if (streamingMsgRef.current) {
                        reasoningBuf.current += delta;
                    }
                    break;
                }

                case 'tool_start': {
                    const { toolName, toolCallId, args } = event.data as {
                        toolName: string;
                        toolCallId: string;
                        args?: Record<string, unknown>;
                    };
                    const msgId = streamingMsgRef.current;
                    if (msgId) {
                        const newTool: ToolCallData = {
                            toolName,
                            toolCallId,
                            state: 'running',
                            args: args ? JSON.stringify(args) : undefined,
                        };
                        setMessages(prev => prev.map(m => (m.id === msgId ? { ...m, parts: addToolPart(m.parts, newTool) } : m)));
                    }
                    break;
                }

                case 'tool_output': {
                    const {
                        toolCallId: outputTcId,
                        state,
                        output,
                        errorText,
                    } = event.data as {
                        partIndex: number;
                        toolCallId?: string;
                        state: string;
                        output: unknown;
                        errorText?: string;
                    };
                    const msgId = streamingMsgRef.current;
                    if (msgId) {
                        setMessages(prev =>
                            prev.map(m => {
                                if (m.id !== msgId) return m;
                                // Resolve the target tool: prefer toolCallId, fall back to last active
                                const targetId = outputTcId || findLastActiveTool(m.parts)?.toolCallId;
                                if (!targetId) return m;
                                const targetTool = m.parts.find(p => p.type === 'tool' && p.tool.toolCallId === targetId);
                                const currentState = targetTool?.type === 'tool' ? targetTool.tool.state : 'running';
                                // Map server states to TUI states:
                                // 'result'/'output-available' → 'done'
                                // 'error'/'output-error' → 'error'
                                // 'input-streaming'/'input-available'/'call'/'partial-call' → keep 'running'
                                const newState =
                                    state === 'result' || state === 'output-available'
                                        ? 'done'
                                        : state === 'error' || state === 'output-error'
                                          ? 'error'
                                          : currentState; // keep current state for intermediate states
                                return {
                                    ...m,
                                    parts: updateToolInParts(m.parts, targetId, t => ({
                                        ...t,
                                        state: newState as ToolCallData['state'],
                                        output: errorText || (output !== undefined ? formatOutput(output) : t.output),
                                    })),
                                };
                            })
                        );
                    }
                    break;
                }

                case 'tool_update': {
                    const { toolCallId, updates } = event.data as {
                        partIndex: number;
                        toolCallId?: string;
                        updates: Record<string, unknown>;
                    };
                    const msgId = streamingMsgRef.current;
                    if (msgId) {
                        setMessages(prev =>
                            prev.map(m => {
                                if (m.id !== msgId) return m;
                                const updater = (t: ToolCallData): ToolCallData => {
                                    const newState = updates.state as string | undefined;
                                    const resolvedState = (
                                        newState === 'result' || newState === 'output-available'
                                            ? 'done'
                                            : newState === 'error' || newState === 'output-error'
                                              ? 'error'
                                              : t.state
                                    ) as ToolCallData['state'];
                                    return {
                                        ...t,
                                        state: resolvedState,
                                        args: updates.args ? JSON.stringify(updates.args) : t.args,
                                        output: updates.output ? formatOutput(updates.output) : t.output,
                                    };
                                };
                                return {
                                    ...m,
                                    parts: toolCallId ? updateToolInParts(m.parts, toolCallId, updater) : updateLastActiveTool(m.parts, updater),
                                };
                            })
                        );
                    }
                    break;
                }

                // Streaming tool input args (key by key, e.g. command, file_path)
                case 'tool_input_append': {
                    const {
                        toolCallId: inputTcId,
                        inputKey,
                        text,
                    } = event.data as {
                        partIndex: number;
                        toolCallId?: string;
                        inputKey: string;
                        text: string;
                    };
                    const msgId = streamingMsgRef.current;
                    if (msgId) {
                        const updater = (t: ToolCallData): ToolCallData => {
                            // Parse existing args, append to the key, re-serialize
                            let argsObj: Record<string, string> = {};
                            if (t.args) {
                                try {
                                    argsObj = JSON.parse(t.args);
                                } catch {
                                    argsObj = {};
                                }
                            }
                            argsObj[inputKey] = (argsObj[inputKey] || '') + text;
                            return { ...t, args: JSON.stringify(argsObj) };
                        };
                        setMessages(prev =>
                            prev.map(m => {
                                if (m.id !== msgId) return m;
                                return {
                                    ...m,
                                    // Target by toolCallId when available, fall back to last active
                                    parts: inputTcId ? updateToolInParts(m.parts, inputTcId, updater) : updateLastActiveTool(m.parts, updater),
                                };
                            })
                        );
                    }
                    break;
                }

                // Streaming tool stdout/stderr (real-time Bash output etc.)
                case 'tool_streaming': {
                    const { toolCallId: tcId, stream } = event.data as {
                        toolCallId: string;
                        stream: { stdout?: string; stderr?: string };
                    };
                    const msgId = streamingMsgRef.current;
                    if (msgId) {
                        setMessages(prev =>
                            prev.map(m => {
                                if (m.id !== msgId) return m;
                                const chunk = (stream.stdout || '') + (stream.stderr || '');
                                if (!chunk) return m;
                                return {
                                    ...m,
                                    parts: tcId
                                        ? updateToolInParts(m.parts, tcId, t => ({
                                              ...t,
                                              output: (t.output || '') + chunk,
                                          }))
                                        : updateLastActiveTool(m.parts, t => ({
                                              ...t,
                                              output: (t.output || '') + chunk,
                                          })),
                                };
                            })
                        );
                    }
                    break;
                }

                // ── Subagent streaming events ──

                case 'subagent_added': {
                    const payload = event.data as {
                        context: { taskId: string; parentToolCallId?: string };
                        message?: { parts?: unknown[] };
                    };
                    const { context, message } = payload;
                    const parts: SubagentRawPart[] = [];
                    if (message?.parts && Array.isArray(message.parts)) {
                        for (const rp of message.parts) {
                            const p = rp as Record<string, unknown>;
                            parts.push({
                                type: (p.type as string) || 'text',
                                text: (p.text as string) || '',
                                toolName: p.toolName as string | undefined,
                                toolCallId: p.toolCallId as string | undefined,
                                state: p.state as string | undefined,
                                input: p.args ? { ...(p.args as Record<string, string>) } : undefined,
                            });
                        }
                    }
                    subagentMapRef.current.set(context.taskId, {
                        parentToolCallId: context.parentToolCallId,
                        parts,
                        isStreaming: true,
                    });
                    syncSubagent(context.taskId);
                    break;
                }

                case 'subagent_delta': {
                    const payload = event.data as {
                        context: { taskId: string; parentToolCallId?: string };
                        deltas: Record<string, unknown>[];
                    };
                    const { context, deltas } = payload;
                    let acc = subagentMapRef.current.get(context.taskId);
                    if (!acc) {
                        acc = { parentToolCallId: context.parentToolCallId, parts: [], isStreaming: true };
                        subagentMapRef.current.set(context.taskId, acc);
                    }
                    if (context.parentToolCallId && !acc.parentToolCallId) {
                        acc.parentToolCallId = context.parentToolCallId;
                    }
                    if (Array.isArray(deltas)) {
                        for (const delta of deltas) {
                            applySubagentDelta(acc, delta);
                        }
                    }
                    syncSubagent(context.taskId);
                    break;
                }

                case 'subagent_completed': {
                    const payload = event.data as {
                        context: { taskId: string; parentToolCallId?: string };
                        deltas?: Record<string, unknown>[];
                    };
                    const { context, deltas } = payload;
                    const acc = subagentMapRef.current.get(context.taskId);
                    if (acc) {
                        if (Array.isArray(deltas)) {
                            for (const delta of deltas) {
                                applySubagentDelta(acc, delta);
                            }
                        }
                        acc.isStreaming = false;
                        syncSubagent(context.taskId);
                    }
                    break;
                }

                case 'progress': {
                    const d = event.data as ProgressData;
                    setProgress(prev => {
                        const next = { ...prev };
                        if (d.category === 'memory') {
                            next.memory = {
                                stage: d.stage,
                                message: d.message,
                                count: Array.isArray(d.retrievedMemories) ? d.retrievedMemories.length : undefined,
                            };
                        } else if (d.category === 'skill') {
                            next.skill = {
                                stage: d.stage,
                                message: d.message,
                                count: Array.isArray(d.selectedSkills) ? d.selectedSkills.length : undefined,
                            };
                        } else if (d.category === 'tool_analysis') {
                            next.toolAnalysis = {
                                stage: d.stage,
                                message: d.message,
                            };
                        }
                        return next;
                    });
                    break;
                }

                case 'generating': {
                    const { isGenerating: gen } = event.data as { isGenerating: boolean };
                    setIsGenerating(gen);
                    if (gen && !streamingMsgRef.current) {
                        const id = nextMsgId();
                        streamingMsgRef.current = id;
                        setMessages(prev => [...prev, { id, role: 'assistant', parts: [], isStreaming: true }]);
                    }
                    break;
                }

                case 'done': {
                    flushDeltas(); // flush remaining buffered text before finalizing
                    const msgId = streamingMsgRef.current;
                    if (msgId) {
                        setMessages(prev => prev.map(m => (m.id === msgId ? { ...m, isStreaming: false } : m)));
                    }
                    streamingMsgRef.current = null;
                    setIsGenerating(false);
                    setProgress({});
                    subagentMapRef.current.clear();
                    processPendingQueue();
                    break;
                }

                case 'error': {
                    flushDeltas(); // flush remaining buffered text before error handling
                    const { error } = event.data as { error: string };
                    const msgId = streamingMsgRef.current;
                    if (msgId) {
                        setMessages(prev =>
                            prev.map(m =>
                                m.id === msgId
                                    ? {
                                          ...m,
                                          parts: appendText(m.parts, (getTextFromParts(m.parts) ? '\n\n' : '') + `Error: ${error}`),
                                          isStreaming: false,
                                      }
                                    : m
                            )
                        );
                    }
                    streamingMsgRef.current = null;
                    setIsGenerating(false);
                    setProgress({});
                    processPendingQueue();
                    break;
                }
            }
        });

        return () => {
            ws.disconnect();
            if (flushTimer.current) {
                clearInterval(flushTimer.current);
                flushTimer.current = null;
            }
        };
    }, [processPendingQueue, flushDeltas]);

    const sendMessage = useCallback(
        async (text: string, images?: ImageAttachment[]) => {
            if (!text.trim() && (!images || images.length === 0)) return;

            if (isGenerating) {
                setPendingMessages(q => [...q, { text, images }]);
                const parts: MessagePart[] = [];
                if (images) {
                    for (const img of images) {
                        parts.push({ type: 'image', data: img.data, mediaType: img.mediaType, filename: img.filename });
                    }
                }
                parts.push({ type: 'text', text });
                setMessages(prev => [...prev, { id: nextMsgId(), role: 'user', parts, isPending: true }]);
                return;
            }

            await doSend(text, false, images);
        },
        [isGenerating, doSend]
    );

    const cancelGeneration = useCallback(() => {
        const threadId = threadIdRef.current;
        if (threadId && wsRef.current) {
            wsRef.current.cancelGeneration(threadId);
        }
        setIsGenerating(false);
        setProgress({});
        const msgId = streamingMsgRef.current;
        if (msgId) {
            setMessages(prev => prev.map(m => (m.id === msgId ? { ...m, isStreaming: false } : m)));
        }
        streamingMsgRef.current = null;
    }, []);

    const loadThread = useCallback(async (threadId: string) => {
        setCurrentThreadId(threadId);
        threadIdRef.current = threadId;
        wsRef.current?.setActiveThread(threadId);
        setMessages([]);
        setTokenCount(0);
        setProgress({});
        setPendingMessages([]);
        streamingMsgRef.current = null;

        try {
            const msgs = await api.getMessages(threadId, 100);
            if (Array.isArray(msgs)) {
                // eslint-disable-next-line @typescript-eslint/no-explicit-any
                const chatMessages: ChatMessage[] = msgs.map((m: Record<string, any>) => {
                    const rawParts: unknown[] = m.message?.parts || m.content || [];

                    // Build ordered parts array from raw data
                    const parts: MessagePart[] = [];
                    for (const rp of rawParts) {
                        const p = rp as Record<string, unknown>;
                        if (p.type === 'text' && p.text) {
                            parts.push({ type: 'text', text: p.text as string });
                        } else if (p.type === 'reasoning') {
                            // reasoning handled separately below
                        } else if (p.type === 'tool-invocation' || (p.type && String(p.type).startsWith('tool'))) {
                            parts.push({
                                type: 'tool',
                                tool: {
                                    toolName: (p.toolName as string) || String(p.type).replace(/^tool-/, '') || 'unknown',
                                    toolCallId: (p.toolCallId as string) || nextMsgId(),
                                    state: (p.state === 'result' ? 'done' : p.state === 'error' ? 'error' : 'done') as ToolCallData['state'],
                                    args: p.args ? JSON.stringify(p.args) : undefined,
                                    output: p.output ? formatOutput(p.output) : undefined,
                                },
                            });
                        }
                    }

                    const thinkingParts = rawParts
                        .filter((p): p is Record<string, unknown> => (p as Record<string, unknown>).type === 'reasoning')
                        .map(p => ((p as Record<string, unknown>).text || (p as Record<string, unknown>).reasoning) as string)
                        .join('');

                    return {
                        id: m.id || nextMsgId(),
                        role: m.message?.role || m.role || 'user',
                        parts: parts.length > 0 ? parts : [{ type: 'text' as const, text: '' }],
                        thinking: thinkingParts || undefined,
                    };
                });
                setMessages(chatMessages);
            }
        } catch {
            // Failed to load messages
        }
    }, []);

    const clearMessages = useCallback(() => {
        setMessages([]);
        setCurrentThreadId(null);
        threadIdRef.current = null;
        setTokenCount(0);
        setProgress({});
        setPendingMessages([]);
        streamingMsgRef.current = null;
        subagentMapRef.current.clear();
        wsRef.current?.setActiveThread(null);
    }, []);

    /**
     * Pop the last pending message off the queue (for editing via up-arrow).
     * Returns the text of the popped message, or null if queue is empty.
     * Since setState is sync in React 18 batching, we use the updater form
     * and track the popped value via a local ref.
     */
    const popPendingMessage = useCallback((): string | null => {
        // Read current queue synchronously via ref trick:
        // setState updater runs synchronously within the same tick in React.
        let poppedText: string | null = null;
        setPendingMessages(queue => {
            if (queue.length === 0) return queue;
            poppedText = queue[queue.length - 1].text;
            return queue.slice(0, -1);
        });
        // poppedText is set by the updater above (synchronous in React 18)
        if (poppedText !== null) {
            const text = poppedText;
            setMessages(prev => {
                // Find last matching pending user message and remove it
                const idx = prev.findLastIndex(m => m.role === 'user' && m.isPending && getTextFromParts(m.parts) === text);
                if (idx >= 0) return [...prev.slice(0, idx), ...prev.slice(idx + 1)];
                return prev;
            });
        }
        return poppedText;
    }, []);

    /**
     * Get full input history: current session user messages + cross-session file history.
     * Returns array with oldest first, newest last (deduplicated).
     */
    const getInputHistory = useCallback((): string[] => {
        // Start with file history
        const fileHistory = loadInputHistory();
        // Append current session's user messages (non-pending)
        const sessionInputs: string[] = [];
        for (const m of messages) {
            if (m.role === 'user' && !m.isPending) {
                const text = getTextFromParts(m.parts);
                if (text.trim()) sessionInputs.push(text);
            }
        }
        // Merge: file history first, then session (dedup consecutive)
        const merged = [...fileHistory];
        for (const s of sessionInputs) {
            if (merged.length === 0 || merged[merged.length - 1] !== s) {
                merged.push(s);
            }
        }
        return merged;
    }, [messages]);

    return {
        messages,
        isGenerating,
        currentThreadId,
        tokenCount,
        progress,
        pendingCount: pendingMessages.length,
        pendingMessages: pendingMessages.map(p => p.text),
        sendMessage,
        cancelGeneration,
        popPendingMessage,
        getInputHistory,
        loadThread,
        clearMessages,
        setModel,
        isConnected: connected,
    };
}

/** Extract concatenated text from parts (for matching pending messages etc). */
function getTextFromParts(parts: MessagePart[]): string {
    return parts
        .filter((p): p is Extract<MessagePart, { type: 'text' }> => p.type === 'text')
        .map(p => p.text)
        .join('');
}

function formatOutput(output: unknown): string {
    if (!output) return '';
    if (typeof output === 'string') return output;
    if (typeof output === 'object') {
        const obj = output as Record<string, unknown>;
        if ('stdout' in obj || 'exitCode' in obj) {
            let r = '';
            if (obj.stdout) r += String(obj.stdout);
            if (obj.stderr) r += (r ? '\n' : '') + String(obj.stderr);
            if (obj.exitCode !== undefined && obj.exitCode !== 0) r += (r ? '\n' : '') + `exit code: ${obj.exitCode}`;
            return r.trim() || '(no output)';
        }
        if ('file_path' in obj) {
            return `Wrote ${obj.file_path} (${obj.bytes_written} bytes)`;
        }
        // Read tool: extract file content directly
        if ('content' in obj && typeof obj.content === 'string') {
            return obj.content;
        }
        try {
            return JSON.stringify(obj, null, 2);
        } catch {
            return String(output);
        }
    }
    return String(output);
}
