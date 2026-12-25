/**
 * Raft Bridge
 *
 * Connects Alma to Raft (raft.build) as an External Agent: Raft's inbox
 * (DMs, mentions, followed threads) feeds Alma threads, one thread per Raft
 * conversation, and each finished turn is posted back to that conversation.
 *
 * Settings: settings.raft = { enabled, credential (sk_agent_*), serverUrl?, defaultModel? }.
 * The inbox cursor and seen frontier are kept in ~/.config/astra-app/raft-state-<key>.json,
 * so a restart neither loses nor repeats a batch.
 */

import { WebSocket } from 'ws';
import crypto from 'crypto';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { createRaftAgent, type RaftAgent, type RaftMessage, type RaftStateStore } from '@botiverse/raft-sdk/agent';
import { channelMappingService, getWorkspaceIdForChannel } from './channel-mapping';
import { findTopLevelAssistantRow } from './bridgeEvents';
import { databaseService } from '../database-sqlite';
import { RaftStatusReporter, raftToolName, type RaftStatusReport } from './raft-status';

export const RAFT_DEFAULT_SERVER_URL = 'https://api.raft.build';

export interface RaftSettings {
    enabled: boolean;
    credential: string;
    serverUrl?: string;
    defaultModel?: string;
}

export interface RaftStatus {
    running: boolean;
    connected: boolean;
    agentName: string | null;
    serverName: string | null;
    startedAt: number | null;
    lastEventTime: number | null;
    lastError: string | null;
}

interface PendingTurn {
    threadId: string;
    target: string;
    startedAt: number;
    /** The tool the turn is running, if any: the status is working while it runs. */
    tool?: string;
}

/** A Raft conversation's messages, as one Alma user message. Channel messages keep who said them. */
export function raftUserText(messages: Pick<RaftMessage, 'target' | 'sender' | 'content' | 'attachments'>[]): string {
    const lines: string[] = [];
    for (const m of messages) {
        const dm = m.target.startsWith('dm:');
        const body = [m.content?.trim() ?? '', ...(m.attachments ?? []).map(a => `[attachment: ${a.filename}]`)].filter(Boolean).join('\n');
        if (!body) continue;
        const who = m.sender?.name ? `@${m.sender.name}` : 'someone';
        lines.push(dm ? body : `${who}: ${body}`);
    }
    return lines.join('\n\n');
}

/** Raft's conversation key: a thread target (`#general:1a2b3c4d`) is its own conversation. */
export function raftConversationTitle(target: string): string {
    return `Raft ${target}`;
}

/** The answer text of a stored assistant message (text parts, else an AttemptCompletion result). */
export function raftAnswerText(parts: Array<Record<string, any>>): string {
    const text = parts
        .filter(p => !p.parentToolCallId && (p.type === 'text' || p.type === 'output_text') && typeof p.text === 'string')
        .map(p => p.text as string)
        .join('\n')
        .trim();
    const completion = parts.find(p => !p.parentToolCallId && p.type === 'tool-AttemptCompletion' && typeof p.output?.result === 'string');
    const completionText = completion ? String(completion.output.result).trim() : '';
    if (completionText && !text.replace(/\s+/g, ' ').includes(completionText.replace(/\s+/g, ' '))) {
        return [text, completionText].filter(Boolean).join('\n');
    }
    return text;
}

function log(...args: unknown[]) {
    console.log('[RaftBridge]', ...args);
}

function stateFile(credential: string): string {
    const key = crypto.createHash('sha256').update(credential).digest('hex').slice(0, 12);
    return path.join(os.homedir(), '.config', 'astra-app', `raft-state-${key}.json`);
}

function fileStateStore(file: string): RaftStateStore {
    return {
        load: async () => {
            try {
                return JSON.parse(fs.readFileSync(file, 'utf-8'));
            } catch {
                return null;
            }
        },
        save: async state => {
            fs.mkdirSync(path.dirname(file), { recursive: true });
            const tmp = `${file}.tmp`;
            fs.writeFileSync(tmp, JSON.stringify(state), { mode: 0o600 });
            fs.renameSync(tmp, file);
        },
    };
}

export class RaftBridge {
    private static readonly IDLE_POLL_MS = 60_000;
    private static readonly ERROR_BACKOFF_MS = 30_000;
    private static readonly TURN_MAX_MS = 60 * 60_000;
    private static readonly MAX_REPLY_CHARS = 16_000;

    private raft: RaftAgent | null = null;
    private ws: WebSocket | null = null;
    private running = false;
    private abort: AbortController | null = null;
    private kick: (() => void) | null = null;
    private reconnectTimer: NodeJS.Timeout | null = null;
    private reconnectAttempts = 0;
    private pending = new Map<string, PendingTurn>();
    private delivered = new Map<string, string>();
    private agentName: string | null = null;
    private serverName: string | null = null;
    private startedAt: number | null = null;
    private lastEventTime: number | null = null;
    private lastError: string | null = null;
    private status: RaftStatusReporter | null = null;

    constructor(
        private settings: RaftSettings,
        private port: number
    ) {}

    getStatus(): RaftStatus {
        return {
            running: this.running,
            connected: this.running && !!this.agentName,
            agentName: this.agentName,
            serverName: this.serverName,
            startedAt: this.startedAt,
            lastEventTime: this.lastEventTime,
            lastError: this.lastError,
        };
    }

    async start(): Promise<void> {
        const credential = this.settings.credential?.trim();
        if (!credential) {
            this.lastError = 'No agent credential';
            return;
        }
        this.running = true;
        this.startedAt = Date.now();
        this.abort = new AbortController();
        const serverUrl = this.settings.serverUrl?.trim() || RAFT_DEFAULT_SERVER_URL;
        this.status = new RaftStatusReporter(serverUrl, credential, undefined, log);
        this.raft = createRaftAgent({
            serverUrl,
            credential,
            state: fileStateStore(stateFile(credential)),
            onStateError: (err, ctx) => log(`state ${ctx.phase} failed:`, err instanceof Error ? err.message : err),
        });
        const me = await this.raft.identity.whoami();
        if (!me.ok) {
            this.lastError = me.error.message;
            log('whoami failed:', me.error.message);
        } else {
            this.agentName = me.data.agent.name;
            this.serverName = me.data.server.name;
            this.lastError = null;
            log('connected as', this.agentName, 'on', this.serverName);
            this.status.report({ status: 'online' });
        }
        this.connectWebSocket();
        void this.wakeLoop(this.abort.signal);
        void this.inboxLoop(this.abort.signal);
    }

    async stop(): Promise<void> {
        this.running = false;
        this.abort?.abort();
        this.abort = null;
        this.kick?.();
        if (this.reconnectTimer) clearTimeout(this.reconnectTimer);
        this.reconnectTimer = null;
        try {
            this.ws?.close();
        } catch {
            /* ignore */
        }
        this.ws = null;
        this.pending.clear();
        const status = this.status;
        this.status = null;
        if (status) {
            status.report({ status: 'offline', hookEventName: 'SessionEnd' });
            await Promise.race([status.idle(), new Promise(r => setTimeout(r, 3000))]);
        }
    }

    /** The dot follows every open turn: working while one runs a tool, thinking while one runs, else online. */
    private reportStatus(hook?: Pick<RaftStatusReport, 'hookEventName' | 'toolName'>): void {
        if (!this.status) return;
        const turns = [...this.pending.values()];
        const tool = turns.find(t => t.tool)?.tool;
        const status = tool ? 'working' : turns.length ? 'thinking' : 'online';
        this.status.report({ status, detail: tool ? `Running ${tool}` : undefined, ...hook });
    }

    // ── Raft side ──

    /** Content-free wake-ups: each one cuts the idle wait short. Polling covers a Server without the stream. */
    private async wakeLoop(signal: AbortSignal): Promise<void> {
        while (this.running && !signal.aborted) {
            try {
                for await (const _wake of this.raft!.wake.stream({ signal })) {
                    this.lastEventTime = Date.now();
                    this.kick?.();
                }
                return;
            } catch (err: any) {
                if (signal.aborted) return;
                const code = err?.code as string | undefined;
                log('wake stream stopped:', code || err?.message || err);
                if (code === 'credential_revoked' || code === 'credential_expired') {
                    this.lastError = code;
                    return;
                }
                if (code === 'stream_unavailable' || code === 'invalid_request') return;
                await this.sleep(RaftBridge.ERROR_BACKOFF_MS, signal);
            }
        }
    }

    private async inboxLoop(signal: AbortSignal): Promise<void> {
        while (this.running && !signal.aborted) {
            let more = false;
            try {
                // The batch the previous pass handed to Alma is done; the check acknowledges it.
                await this.raft!.inbox.commit();
                const batch = await this.raft!.inbox.check({ limit: 50 });
                if (!batch.ok) {
                    this.lastError = batch.error.message;
                    log('inbox check failed:', batch.error.message);
                    await this.sleep(RaftBridge.ERROR_BACKOFF_MS, signal);
                    continue;
                }
                this.lastError = null;
                if (batch.state === 'batch' && batch.data.messages.length > 0) {
                    this.lastEventTime = Date.now();
                    await this.handleBatch(batch.data.messages);
                }
                more = batch.state === 'batch' && batch.data.hasMore;
            } catch (err) {
                this.lastError = err instanceof Error ? err.message : String(err);
                log('inbox loop error:', this.lastError);
                await this.sleep(RaftBridge.ERROR_BACKOFF_MS, signal);
                continue;
            }
            if (!more) await this.sleep(RaftBridge.IDLE_POLL_MS, signal, true);
        }
    }

    private sleep(ms: number, signal: AbortSignal, wakeable = false): Promise<void> {
        return new Promise(resolve => {
            const done = () => {
                clearTimeout(timer);
                signal.removeEventListener('abort', done);
                if (wakeable && this.kick === done) this.kick = null;
                resolve();
            };
            const timer = setTimeout(done, ms);
            signal.addEventListener('abort', done);
            if (wakeable) this.kick = done;
        });
    }

    private async handleBatch(messages: RaftMessage[]): Promise<void> {
        const byTarget = new Map<string, RaftMessage[]>();
        for (const m of messages) {
            if (m.deletedAt) continue;
            if (m.sender?.type === 'agent' && m.sender.name && m.sender.name === this.agentName) continue;
            const list = byTarget.get(m.target) ?? [];
            list.push(m);
            byTarget.set(m.target, list);
        }
        for (const [target, list] of byTarget) {
            try {
                await this.dispatch(target, list);
            } catch (err) {
                log('dispatch failed for', target, err instanceof Error ? err.message : err);
            }
        }
    }

    // ── Alma side ──

    private readSettings(): Record<string, any> {
        const row = databaseService.getSettings();
        return row ? JSON.parse(row.settingsData) : {};
    }

    /** Hands one conversation's new messages to its Alma thread: a new turn, or folded into the running one. */
    private async dispatch(target: string, messages: RaftMessage[]): Promise<void> {
        const text = raftUserText(messages);
        if (!text) return;
        const settings = this.readSettings();
        const raftModel = settings?.raft?.defaultModel || this.settings.defaultModel;
        const defaultModel = raftModel || settings?.chat?.defaultModel;
        const workspaceId = getWorkspaceIdForChannel('raft', target);
        const { threadId, isNew } = await channelMappingService.getOrCreateMapping('raft', target, target, defaultModel, workspaceId);
        if (isNew) databaseService.updateThread(threadId, { title: raftConversationTitle(target) });
        const thread = databaseService.getThreadById(threadId);
        const model = raftModel || thread?.model || defaultModel;
        if (!model) {
            await this.send(target, 'No model configured. Please set a default model in Alma settings.');
            return;
        }
        if (this.ws?.readyState !== WebSocket.OPEN) await this.waitForSocket();
        if (this.ws?.readyState !== WebSocket.OPEN) throw new Error('Alma connection not available');

        const userMessage = { role: 'user', parts: [{ type: 'text', text }] };
        if (this.pending.has(threadId)) {
            this.ws.send(JSON.stringify({ type: 'steer_generation', data: { threadId, model, userMessage, source: 'raft' } }));
            this.reportStatus({ hookEventName: 'UserPromptSubmit' });
            return;
        }
        this.pending.set(threadId, { threadId, target, startedAt: Date.now() });
        this.reportStatus({ hookEventName: 'UserPromptSubmit' });
        const dm = target.startsWith('dm:');
        const ephemeralContext = `[System: This message came from Raft (raft.build), where you are the agent @${this.agentName ?? 'alma'}${
            this.serverName ? ` on the server "${this.serverName}"` : ''
        }. Conversation: ${target}${dm ? ' (a direct message)' : ' (a channel; each line starts with who said it)'}. Your text reply is posted back to this conversation automatically, as Markdown — do not post it yourself.]`;
        this.ws.send(JSON.stringify({ type: 'generate_response', data: { threadId, model, userMessage, ephemeralContext, source: 'raft' } }));
    }

    private waitForSocket(): Promise<void> {
        return new Promise(resolve => {
            const started = Date.now();
            const tick = () => {
                if (this.ws?.readyState === WebSocket.OPEN || Date.now() - started > 10_000 || !this.running) return resolve();
                setTimeout(tick, 250);
            };
            tick();
        });
    }

    private connectWebSocket(): void {
        if (!this.running) return;
        this.ws = new WebSocket(`ws://127.0.0.1:${this.port}/ws/threads`);
        this.ws.on('open', () => {
            this.reconnectAttempts = 0;
        });
        this.ws.on('message', data => {
            try {
                this.handleWsMessage(JSON.parse(data.toString()));
            } catch (err) {
                log('WS parse error:', err);
            }
        });
        this.ws.on('close', () => {
            if (!this.running) return;
            const delay = Math.min(1000 * 2 ** this.reconnectAttempts++, 30_000);
            this.reconnectTimer = setTimeout(() => this.connectWebSocket(), delay);
        });
        this.ws.on('error', err => log('WS error:', err.message));
    }

    private handleWsMessage(msg: { type: string; data: Record<string, any> }): void {
        const threadId = typeof msg.data?.threadId === 'string' ? msg.data.threadId : '';
        if (!threadId) return;
        if (msg.type === 'generation_completed') void this.complete(threadId, msg.data.assistantMessageId);
        else if (msg.type === 'generation_error') void this.fail(threadId, String(msg.data.error || 'Unknown error'));
        else if (msg.type === 'generation_stopped') this.stopped(threadId);
        else if (msg.type === 'message_delta') this.trackTool(threadId, msg.data.deltas);
        this.expireStale();
    }

    private expireStale(): void {
        const now = Date.now();
        let expired = false;
        for (const [id, turn] of this.pending) {
            if (now - turn.startedAt > RaftBridge.TURN_MAX_MS) {
                this.pending.delete(id);
                expired = true;
            }
        }
        if (expired) this.reportStatus();
    }

    /** A new tool part starts working; a new text or reasoning part is the model again. */
    private trackTool(threadId: string, deltas: unknown): void {
        const turn = this.pending.get(threadId);
        if (!turn || !Array.isArray(deltas)) return;
        for (const d of deltas as Array<Record<string, any>>) {
            if (d?.type !== 'part_add') continue;
            const tool = raftToolName(d.part);
            if (tool === turn.tool) continue;
            turn.tool = tool ?? undefined;
            this.reportStatus(tool ? { hookEventName: 'PreToolUse', toolName: tool } : undefined);
        }
    }

    private stopped(threadId: string): void {
        if (!this.pending.delete(threadId)) return;
        this.reportStatus({ hookEventName: 'Stop' });
    }

    private async complete(threadId: string, assistantMessageId?: string): Promise<void> {
        const turn = this.pending.get(threadId);
        if (!turn) return;
        this.pending.delete(threadId);
        this.reportStatus({ hookEventName: 'Stop' });
        const messages = databaseService.getMessagesByThreadId(threadId);
        const parse = (m: any) => (typeof m.message === 'string' ? JSON.parse(m.message) : m.message);
        const answer = findTopLevelAssistantRow(messages, assistantMessageId);
        if (!answer) return;
        if (this.delivered.get(threadId) === String(answer.id)) return;
        this.delivered.set(threadId, String(answer.id));
        let text = raftAnswerText(parse(answer)?.parts || []);
        if (!text) return;
        if (text.length > RaftBridge.MAX_REPLY_CHARS) text = text.slice(0, RaftBridge.MAX_REPLY_CHARS) + '\n…';
        await this.send(turn.target, text);
    }

    private async fail(threadId: string, error: string): Promise<void> {
        const turn = this.pending.get(threadId);
        if (!turn) return;
        this.pending.delete(threadId);
        this.status?.report({ status: 'error', detail: error, hookEventName: 'StopFailure' });
        await this.send(turn.target, `⚠️ ${error}`);
    }

    /**
     * Posts to a Raft conversation. A send held because newer messages arrived
     * goes ahead with the same key: those messages reach Alma through the inbox
     * and get their own answer.
     */
    private async send(target: string, content: string): Promise<void> {
        if (!this.raft) return;
        let idempotencyKey: string = crypto.randomUUID();
        for (let attempt = 0; attempt < 3; attempt++) {
            const out = await this.raft.messages.send({ target, content, idempotencyKey });
            if (!out.ok) {
                this.lastError = out.error.message;
                log('send failed:', target, out.error.message);
                return;
            }
            if (out.state !== 'interrupted') return;
            this.raft.frontier.recordHeld(out.interrupt);
            idempotencyKey = out.interrupt.resume.idempotencyKey || idempotencyKey;
        }
        log('send still held after retries:', target);
    }
}
