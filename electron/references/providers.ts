/**
 * Built-in reference providers — one per kind. Each provider knows how to
 * search its domain and how to turn a URI into a resolved card (and, on
 * request, a full body). Keep these cheap: `search` runs on every keystroke
 * of the picker and `resolve` runs on every generation for every mention.
 */
import crypto from 'crypto';
import fs from 'fs/promises';
import path from 'path';
import { databaseService, type ReferenceSnippetRow } from '../database-sqlite';
import type { ChatMessage, ChatThread, Workspace } from '../database-schema';
import { isBotLaneThread } from '../bot-lane';
import { skillsManager } from '../skills/skillsManager';
import { getManagedAgentsSettings } from '../tools/managedAgents';
import {
    BUILTIN_SUBAGENT_DEFS,
    discoverFileSubagents,
    findBuiltinSubagent,
    findFileSubagent,
    isSubagentAliasQuery,
    stripAgentMentionPrefix,
} from '../tools/fileSubagents';
import { memoryService } from '../memory-service';
import { mcpClientManager } from '../mcp-client';
import { buildFileTreeShared } from '../fileWatcher';
import type { FileTreeNode } from '../fileWatcher';
import { wfsReadTextFile, wfsStat } from '../remote/workspaceFs';
import { messageBlocks, renderMessage, renderTranscript } from './transcript';
import { resolveHostIdForPath } from '../remote/remoteHostService';
import * as planWeave from '../plan-weave';
import { parseProjectCard, parseProjectConfig } from '../projectCard';
import os from 'os';
import { app } from '../headless/electron-shim';
import { readFileSync } from 'fs';
import { parseArtifacts, getDisplayLanguage } from '../../shared/lib/artifactParser';
import { getTask, listTasks } from '../tools/taskManager';
import {
    formatArtifactUri,
    formatFileUri,
    formatMcpToolUri,
    formatMessageUri,
    formatModelUri,
    formatReferenceUri,
    formatToolUri,
    splitFileId,
    splitMessageId,
    splitModelId,
    stripInlineReferences,
    type ReferenceCandidate,
    type ReferenceKind,
} from '../../shared/lib/references/core';
import { clip, fuzzyScore, rankCandidates, registerReferenceProvider, type ReferenceContext, type ReferenceProvider } from './registry';

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

export { uiMessageText } from './messageText';
import { uiMessageText } from './messageText';
import { naturalDateRange, dateRangeId, parseDateRangeId } from '../../shared/lib/references/dateRange';
import { crystalSubtitle, DEFAULT_DATE_QUERIES, defaultDateName, exclusiveNote, pickerLang } from './pickerLabels';
import { scheduledDateSources } from './scheduledDateSources';
import { intervalPhaseReader } from '../services/liveIntervalPhases';
import { temporalDateSources } from './temporalIndex';
import { readTimeClues } from './timeClues';
import { cronDateHistory } from './cronDateHistory';

function threadWorkspace(threadId: string | null | undefined): Workspace | undefined {
    if (!threadId) return undefined;
    const thread = databaseService.getThreadById(threadId);
    if (!thread) return undefined;
    const wsId = thread.artifactWorkspaceId || thread.workspaceId;
    return wsId ? databaseService.getWorkspaceById(wsId) : undefined;
}

function contextWorkspace(ctx: ReferenceContext): Workspace | undefined {
    if (ctx.workspaceId) {
        const ws = databaseService.getWorkspaceById(ctx.workspaceId);
        if (ws) return ws;
    }
    return threadWorkspace(ctx.threadId);
}

function hostLabel(ws: Workspace | undefined): string {
    if (!ws?.remoteHostId) return 'local';
    const host = databaseService.getRemoteHostById(ws.remoteHostId);
    return host ? host.name || host.sshTarget : ws.remoteHostId;
}

/**
 * An excerpt quotes ONE block. Excerpting the fused text of a turn would splice
 * a reply onto a subagent's report inside the quotation marks, which is the
 * same defect the block renderer exists to remove — just at card size.
 */
function excerptBlockText(message: ChatMessage): string {
    const blocks = messageBlocks(message.message);
    if (!blocks.length) return '';
    const reply = [...blocks].reverse().find(b => b.label === 'reply');
    return stripInlineReferences((reply ?? blocks[0]).text);
}

function messageExcerpt(message: ChatMessage, max = 160): string {
    return clip(excerptBlockText(message), max);
}

function messageTitle(message: ChatMessage): string {
    const firstLine = excerptBlockText(message)
        .trim()
        .split('\n')
        .find(l => l.trim());
    return clip(firstLine || '', 60) || `${message.message.role} message`;
}

export function sha1(text: string): string {
    return crypto.createHash('sha1').update(text).digest('hex');
}

// ---------------------------------------------------------------------------
// thread
// ---------------------------------------------------------------------------

const dateProvider: ReferenceProvider = {
    kind: 'date',
    async search({ query, favoritesOnly }, ctx) {
        if (favoritesOnly) return [];
        const lang = pickerLang(ctx.language);
        const queries = query.trim() ? [{ q: query, label: query }] : DEFAULT_DATE_QUERIES.map((q, i) => ({ q, label: defaultDateName(lang, i) }));
        return queries.flatMap(({ q, label }) => {
            const range = naturalDateRange(q, new Date(), ctx.timeZone);
            if (!range) return [];
            const id = dateRangeId(range);
            return [
                {
                    uri: formatReferenceUri('date', id),
                    kind: 'date' as const,
                    id,
                    title: `${label} · ${range.startDate}${range.endDate > range.startDate ? ` → ${range.endDate}${exclusiveNote(lang)}` : ''}`,
                    subtitle: range.timeZone,
                    score: query.trim() ? 100 : 1,
                    meta: { ...range },
                },
            ];
        });
    },
    async resolve(ref) {
        const range = parseDateRangeId(ref.id);
        if (!range) return null;
        const cap = 100;
        const sources = databaseService.getThreadsInMessageTimeRange(range.startAt, range.endAt, cap + 1);
        const hasMore = sources.length > cap;
        const threads = sources.slice(0, cap).map(thread => ({
            ...thread,
            uri: formatReferenceUri('thread', thread.id),
            projectUri: thread.workspaceId ? formatReferenceUri('project', thread.workspaceId) : null,
        }));
        const jobs = readCronJobs();
        const schedules = scheduledDateSources(jobs, range, undefined, await intervalPhaseReader());
        const runHistory = cronDateHistory(readCronRunHistory(), jobs, range);
        const workRecords = temporalDateSources(databaseService, range);
        const timeClues = readTimeClues(databaseService, range);
        const scheduledTasks = schedules.occurrences.map(job => ({ ...job, uri: formatReferenceUri('cron', job.id) }));
        const actions = [
            `alma ref resolve ${ref.uri} --json  # semantic dates, original quotes, schedules and coverage`,
            ...threads.slice(0, 10).map(thread => `alma thread messages ${thread.id} 20 --full --offset 0`),
            `alma calendar events --from-at ${range.startAt} --to-at ${range.endAt} --json  # original instants, exclusive end`,
            'alma cron list  # inspect actual due times; do not schedule without an explicit request',
            ...runHistory.runs
                .slice(0, 10)
                .map(run => `alma cron history ${run.jobId}  # retained executions only; a successful reminder is not work completion`),
            'Use connected calendar/task plugins when available; disclose unconnected sources.',
            'alma ref time-index <thread-id> --offset 0 --chunk-offset 0 --json  # explicit bounded semantic extraction; follow next offsets and chunks',
        ];
        return {
            uri: ref.uri,
            kind: 'date',
            id: ref.id,
            exists: true,
            title: `${range.startDate} → ${range.endDate} (exclusive)`,
            subtitle: range.timeZone,
            summary: `Absolute range ${range.startAt} ≤ time < ${range.endAt}. ${threads.length} threads with messages in this window${hasMore ? ' (more sources exist; incomplete)' : ''}; ${workRecords.facts.length} model-derived work claims indexed by event/deadline/completion dates, ${scheduledTasks.length} scheduled due times, ${runHistory.runs.length} retained execution receipts${runHistory.hasMore || runHistory.errors.length ? ' (incomplete coverage)' : ''}. Original quotations and source links are in the JSON payload. Message activity and successful reminder execution are NOT work completion. Index and receipt coverage are explicit, not all history.`,
            payload: {
                ...range,
                threads,
                scheduledTasks,
                workRecords,
                timeClues,
                runHistory: { ...runHistory, coverage: 'retained-cron-run-receipts-not-all-history', workCompletionProven: false },
                scheduleErrors: schedules.errors,
                schedulesHaveMore: schedules.hasMore,
                hasMore,
                coverage: 'original-message-discovery-semantic-work-records-projected-due-dates-and-retained-run-receipts',
                schedulingAuthorized: false,
            },
            nav: { route: `/date/${encodeURIComponent(ref.id)}` },
            surfaceActions: [{ labelKey: 'viewDateRecords', surface: 'route', params: { route: `/date/${encodeURIComponent(ref.id)}` } }],
            body: `Read original message pages and follow their next offsets before summarizing. Distinguish sent/event/due/completion dates. Older active work can complete in this window without a new message; also inspect project plans, activity and connected calendars/tasks. Never claim semantic date coverage from these discovery results.\n\n${threads.map(t => `[${t.title}](${t.uri})${t.projectUri ? ` — [project](${t.projectUri})` : ''} — ${t.lastMessageAt}`).join('\n')}`,
            actions,
        };
    },
};

const threadProvider: ReferenceProvider = {
    kind: 'thread',
    async search({ query, limit = 8, favoritesOnly }, ctx) {
        const threads = databaseService
            .getAllThreads()
            .filter(t => !t.isIncognito && !isBotLaneThread(t) && t.id !== ctx.threadId && (!favoritesOnly || t.isFavorited));
        if (!query) {
            return threads.slice(0, limit).map(t => threadCandidate(t, 1));
        }
        const titleHits = rankCandidates(
            threads.map(t => threadCandidate(t, fuzzyScore(query, t.title))),
            limit
        );
        if (titleHits.length >= limit || query.length < 3) return titleHits;
        // FTS over message bodies for the remainder
        try {
            const seen = new Set(titleHits.map(h => h.id));
            const fts = databaseService.searchThreads(query, { limit: limit * 2, maxMessagesPerThread: 1, contextSize: 80 });
            for (const r of fts) {
                if (seen.has(r.id) || r.id === ctx.threadId) continue;
                titleHits.push({
                    uri: formatReferenceUri('thread', r.id),
                    kind: 'thread',
                    id: r.id,
                    title: r.title,
                    subtitle: r.messages[0] ? messageExcerpt(r.messages[0], 80) : undefined,
                    score: 10,
                });
                if (titleHits.length >= limit) break;
            }
        } catch {
            /* FTS optional */
        }
        return titleHits;
    },
    async resolve(ref, { full }) {
        const thread = databaseService.getThreadById(ref.id);
        if (!thread) return null;
        const withMessages = databaseService.getThreadWithMessages(ref.id);
        const messages = withMessages?.messages ?? [];
        const userCount = messages.filter(m => m.message.role === 'user').length;
        const first = messages.find(m => m.message.role === 'user');
        const last = [...messages].reverse().find(m => m.message.role === 'assistant');
        const ws = threadWorkspace(thread.id);
        const summaryParts = [
            `${messages.length} messages (${userCount} from the user), last active ${thread.updatedAt}.`,
            first ? `Opens with: "${messageExcerpt(first, 200)}"` : '',
            last ? `Latest assistant reply: "${messageExcerpt(last, 200)}"` : '',
            ws ? `Workspace: ${ws.path} (${hostLabel(ws)})` : '',
        ].filter(Boolean);
        // Block by block, with each block's origin named. Fusing a turn's reply,
        // tool output and subagent report into one paragraph is what lets a
        // reader bind a subject from one source to a fact from another.
        const body = full ? renderTranscript(messages, stripInlineReferences) : undefined;
        return {
            uri: ref.uri,
            kind: 'thread',
            id: thread.id,
            exists: true,
            title: thread.title,
            subtitle: thread.model || undefined,
            summary: summaryParts.join(' '),
            body,
            payload: {
                title: thread.title,
                model: thread.model,
                messageCount: messages.length,
                workspaceId: ws?.id ?? null,
                workspacePath: ws?.path ?? null,
                updatedAt: thread.updatedAt,
                // The same two quotations the summary carries, as fields: the
                // renderer shows them to a person without the model prose.
                opening: first ? messageExcerpt(first, 200) : null,
                latest: last ? messageExcerpt(last, 200) : null,
            },
            actions: [`alma thread messages ${thread.id}`, `alma ref resolve ${ref.uri} --full  # full transcript`],
            nav: { route: `/chat/${thread.id}`, threadId: thread.id },
            // Reading a thread chip opens it in the rail; getting THERE needs its
            // own gesture, otherwise the only way to jump is the keyboard.
            surfaceActions: [{ labelKey: 'goToThread', surface: 'route', params: { route: `/chat/${thread.id}` } }],
            updatedAt: Date.parse(thread.updatedAt) || undefined,
        };
    },
};

function threadCandidate(t: ChatThread, score: number): ReferenceCandidate {
    return {
        uri: formatReferenceUri('thread', t.id),
        kind: 'thread',
        id: t.id,
        title: t.title,
        subtitle: t.model || undefined,
        score,
        meta: { updatedAt: t.updatedAt },
    };
}

// ---------------------------------------------------------------------------
// message
// ---------------------------------------------------------------------------

const messageProvider: ReferenceProvider = {
    kind: 'message',
    async search({ query, limit = 8 }, ctx) {
        if (!ctx.threadId) return [];
        const thread = databaseService.getThreadWithMessages(ctx.threadId);
        if (!thread) return [];
        const candidates = thread.messages
            .filter(m => m.message.role === 'user' || m.message.role === 'assistant')
            .map(m => {
                const text = stripInlineReferences(uiMessageText(m.message));
                return {
                    uri: formatMessageUri(ctx.threadId!, m.slotId || m.id),
                    kind: 'message' as const,
                    id: `${ctx.threadId}/${m.slotId || m.id}`,
                    title: messageTitle(m),
                    subtitle: `${m.message.role} · ${new Date(m.createdAt).toLocaleString()}`,
                    score: query ? fuzzyScore(query, text) : 1,
                    meta: { role: m.message.role, createdAt: m.createdAt },
                };
            })
            .filter(c => c.title && c.title !== 'user message' && c.title !== 'assistant message');
        if (!query) return candidates.reverse().slice(0, limit);
        return rankCandidates(candidates, limit);
    },
    async resolve(ref, { full }) {
        const parts = splitMessageId(ref.id);
        if (!parts) return null;
        const message = databaseService.resolveMessageBySlot(parts.threadId, parts.slotId);
        if (!message) return null;
        const thread = databaseService.getThreadById(parts.threadId);
        const text = excerptBlockText(message);
        const drifted = message.id !== parts.slotId && message.slotId === parts.slotId;
        return {
            uri: ref.uri,
            kind: 'message',
            id: ref.id,
            exists: true,
            title: messageTitle(message),
            subtitle: `${message.message.role} in "${thread?.title ?? parts.threadId}"`,
            summary: clip(text, 600),
            body: full ? renderMessage(message.message.role, message.createdAt, messageBlocks(message.message), stripInlineReferences) : undefined,
            payload: {
                threadId: parts.threadId,
                slotId: parts.slotId,
                messageId: message.id,
                role: message.message.role,
                createdAt: message.createdAt,
                isLatestVersion: drifted || message.id === parts.slotId,
            },
            actions: [`alma ref resolve ${ref.uri} --full  # full text`],
            nav: { route: `/chat/${parts.threadId}#msg-${message.id}`, threadId: parts.threadId, messageId: message.id },
            surfaceActions: [{ labelKey: 'goToMessage', surface: 'route', params: { route: `/chat/${parts.threadId}#msg-${message.id}` } }],
            updatedAt: Date.parse(message.updatedAt ?? message.createdAt) || undefined,
        };
    },
};

// ---------------------------------------------------------------------------
// snippet
// ---------------------------------------------------------------------------

function snippetCandidate(s: ReferenceSnippetRow, score: number): ReferenceCandidate {
    return {
        uri: formatReferenceUri('snippet', s.id),
        kind: 'snippet',
        id: s.id,
        title: s.title || clip(s.text, 60),
        subtitle: clip(s.text, 90),
        score,
        meta: { threadId: s.thread_id, createdAt: s.created_at },
    };
}

const snippetProvider: ReferenceProvider = {
    kind: 'snippet',
    async search({ query, limit = 8 }, ctx) {
        // Thread-local first, then global.
        const local = ctx.threadId ? databaseService.listReferenceSnippets({ threadId: ctx.threadId, query, limit }) : [];
        const rows =
            local.length >= limit ? local : [...local, ...databaseService.listReferenceSnippets({ query, limit }).filter(r => !local.some(l => l.id === r.id))];
        return rows.slice(0, limit).map(s => snippetCandidate(s, query ? fuzzyScore(query, s.title, s.text) || 1 : 1));
    },
    async resolve(ref, { full }) {
        const s = databaseService.getReferenceSnippet(ref.id);
        if (!s) return null;
        const thread = databaseService.getThreadById(s.thread_id);
        let sourceDrift = false;
        if (s.slot_id) {
            const current = databaseService.resolveMessageBySlot(s.thread_id, s.slot_id);
            if (current && !uiMessageText(current.message).includes(s.text)) sourceDrift = true;
        }
        return {
            uri: ref.uri,
            kind: 'snippet',
            id: s.id,
            exists: true,
            title: s.title || clip(s.text, 60),
            subtitle: `from "${thread?.title ?? s.thread_id}"${sourceDrift ? ' (source message has since changed)' : ''}`,
            summary: clip(s.text, 600),
            body: full ? s.text : s.text.length <= 600 ? s.text : undefined,
            payload: { threadId: s.thread_id, messageId: s.message_id, slotId: s.slot_id, textHash: s.text_hash, sourceDrift, createdAt: s.created_at },
            nav: s.message_id
                ? { route: `/chat/${s.thread_id}#msg-${s.message_id}`, threadId: s.thread_id, messageId: s.message_id }
                : { route: `/chat/${s.thread_id}`, threadId: s.thread_id },
            updatedAt: Date.parse(s.created_at) || undefined,
        };
    },
};

// ---------------------------------------------------------------------------
// file
// ---------------------------------------------------------------------------

interface FlatFile {
    name: string;
    path: string;
    isDir: boolean;
    modifiedAt?: string;
}

const fileTreeCache = new Map<string, { at: number; files: FlatFile[] }>();
const FILE_TREE_TTL_MS = 8000;

async function flatWorkspaceFiles(ws: Workspace): Promise<FlatFile[]> {
    const cached = fileTreeCache.get(ws.id);
    if (cached && Date.now() - cached.at < FILE_TREE_TTL_MS) return cached.files;
    let tree: FileTreeNode[] = [];
    try {
        tree = await buildFileTreeShared(ws.path, { showHiddenFiles: false });
    } catch {
        tree = [];
    }
    const out: FlatFile[] = [];
    const walk = (nodes: FileTreeNode[]) => {
        for (const n of nodes) {
            out.push({ name: n.name, path: n.path, isDir: n.type === 'directory', modifiedAt: n.modifiedAt });
            if (n.children) walk(n.children);
            if (out.length > 20000) return;
        }
    };
    walk(tree);
    fileTreeCache.set(ws.id, { at: Date.now(), files: out });
    return out;
}

export function invalidateFileTreeCache(workspaceId?: string): void {
    if (workspaceId) fileTreeCache.delete(workspaceId);
    else fileTreeCache.clear();
}

const fileProvider: ReferenceProvider = {
    kind: 'file',
    async search({ query, limit = 8 }, ctx) {
        const ws = contextWorkspace(ctx);
        if (!ws) return [];
        const files = await flatWorkspaceFiles(ws);
        const toCandidate = (f: FlatFile, score: number): ReferenceCandidate => ({
            uri: formatFileUri(ws.id, f.path),
            kind: 'file',
            id: `${ws.id}/${f.path}`,
            title: f.name + (f.isDir ? '/' : ''),
            subtitle: path.posix.dirname(f.path.replace(/\\/g, '/')) === '.' ? ws.name || ws.path : path.posix.dirname(f.path.replace(/\\/g, '/')),
            score,
            meta: { path: f.path, isDir: f.isDir, workspaceId: ws.id, modifiedAt: f.modifiedAt },
        });
        if (!query) {
            return [...files]
                .filter(f => !f.isDir)
                .sort((a, b) => (b.modifiedAt ? Date.parse(b.modifiedAt) : 0) - (a.modifiedAt ? Date.parse(a.modifiedAt) : 0))
                .slice(0, limit)
                .map(f => toCandidate(f, 1));
        }
        return rankCandidates(
            files.map(f => toCandidate(f, fuzzyScore(query, f.name, f.path) + (f.isDir ? -1 : 0))),
            limit
        );
    },
    async resolve(ref, { full }) {
        const { workspaceId, path: relPath } = splitFileId(ref.id);
        const ws = databaseService.getWorkspaceById(workspaceId);
        if (!ws) return null;
        const absPath = relPath ? path.join(ws.path, relPath) : ws.path;
        const hostId = ws.remoteHostId || resolveHostIdForPath(ws.path);
        let exists = true;
        let isDir = false;
        let size: number | undefined;
        let mtime: number | undefined;
        try {
            const st = await wfsStat(absPath, hostId);
            isDir = st.isDirectory();
            size = st.size;
            mtime = st.mtimeMs;
        } catch {
            exists = false;
        }
        let body: string | undefined;
        if (exists && !isDir && full && (size ?? 0) <= 512 * 1024) {
            try {
                body = await wfsReadTextFile(absPath, hostId);
            } catch {
                body = undefined;
            }
        }
        const host = hostLabel(ws);
        return {
            uri: ref.uri,
            kind: 'file',
            id: ref.id,
            exists,
            title: relPath ? path.posix.basename(relPath) + (isDir ? '/' : '') : ws.name || path.basename(ws.path),
            subtitle: `${absPath}${host !== 'local' ? ` @ ${host}` : ''}`,
            summary: exists
                ? `${isDir ? 'Directory' : 'File'} at ${absPath}${host !== 'local' ? ` on host ${host}` : ''}${size !== undefined && !isDir ? `, ${size} bytes` : ''}.`
                : `Path ${absPath} no longer exists${host !== 'local' ? ` on host ${host}` : ''}.`,
            body,
            payload: {
                workspaceId: ws.id,
                workspacePath: ws.path,
                relativePath: relPath,
                absolutePath: absPath,
                hostId: hostId ?? null,
                host,
                isDirectory: isDir,
                size,
                mtimeMs: mtime,
            },
            actions: exists ? (isDir ? [`ls ${JSON.stringify(absPath)}`] : [`Read ${absPath}`]) : [],
            nav: { filePath: relPath, workspaceId: ws.id },
            surfaceActions: exists && !isDir ? [{ labelKey: 'openInEditor', surface: 'files', params: { filePath: relPath, workspaceId: ws.id } }] : undefined,
            updatedAt: mtime,
        };
    },
};

// ---------------------------------------------------------------------------
// project (workspace)
// ---------------------------------------------------------------------------

const projectProvider: ReferenceProvider = {
    kind: 'project',
    async search({ query, limit = 8 }) {
        const all = databaseService.getAllWorkspaces({ includeHiddenTemporary: false, includeWorktrees: false });
        const cand = all.map(ws => {
            const name = ws.name || path.basename(ws.path);
            return {
                uri: formatReferenceUri('project', ws.id),
                kind: 'project' as const,
                id: ws.id,
                title: name,
                subtitle: `${ws.path}${ws.remoteHostId ? ` @ ${hostLabel(ws)}` : ''}`,
                score: query ? fuzzyScore(query, name, ws.path) : 1,
                meta: { path: ws.path, remoteHostId: ws.remoteHostId ?? null },
            };
        });
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref) {
        const ws = databaseService.getWorkspaceById(ref.id);
        if (!ws) return null;
        const threads = databaseService
            .getThreadsByWorkspaceId(ws.id)
            .filter(t => !isBotLaneThread(t))
            .slice(0, 5);
        const host = hostLabel(ws);
        const name = ws.name || path.basename(ws.path);
        const plan = (() => {
            try {
                if (ws.remoteHostId) return null;
                const root = planWeave.findPlanRoot(ws.path);
                return root ? planWeave.getSnapshot(root) : null;
            } catch {
                return null;
            }
        })();
        const card = parseProjectCard((ws as { projectCard?: string | null }).projectCard);
        const config = parseProjectConfig((ws as { projectConfig?: string | null }).projectConfig);
        const starred = databaseService
            .getThreadsByWorkspaceId(ws.id)
            .filter(t => (t as { isFavoritePinned?: boolean | null }).isFavoritePinned)
            .slice(0, 8);
        return {
            uri: ref.uri,
            kind: 'project',
            id: ws.id,
            exists: true,
            title: name,
            subtitle: `${ws.path}${host !== 'local' ? ` @ ${host}` : ''}`,
            summary: [
                `Workspace folder ${ws.path} on ${host}.`,
                card?.brief ? `What it is: ${clip(card.brief, 160)}` : '',
                card?.focus ? `Current focus: ${clip(card.focus, 160)}` : '',
                card?.resume?.length ? `Resume from: ${card.resume.map(r => `${r.label} (${r.uri})`).join('; ')}.` : '',
                starred.length ? `Starred threads: ${starred.map(t => `"${clip(t.title, 40)}"`).join(', ')}.` : '',
                threads.length ? `Recent threads: ${threads.map(t => `"${clip(t.title, 40)}"`).join(', ')}.` : 'No threads yet.',
                plan?.exists ? `Has a Plan Weave plan "${plan.title}" (${plan.progress.done}/${plan.progress.total} blocks done).` : '',
                config?.preferredAgents?.length ? `Resident collaborators: ${config.preferredAgents.join(', ')}.` : '',
            ]
                .filter(Boolean)
                .join(' '),
            payload: {
                id: ws.id,
                name,
                path: ws.path,
                remoteHostId: ws.remoteHostId ?? null,
                host,
                threads: threads.map(t => ({ id: t.id, title: t.title })),
                starredThreads: starred.map(t => ({ id: t.id, title: t.title })),
                plan: plan?.exists ? { title: plan.title, progress: plan.progress } : null,
                card,
                config,
            },
            actions: [
                `To write results into this project: files under ${ws.path}${host !== 'local' ? ` (on ${host}, via ssh)` : ''}.`,
                `alma project card ${ws.id}`,
                `To suggest a card update: alma project card propose ${ws.id} --focus "..." --reason "..." (the user confirms it in the project card UI).`,
            ],
            nav: threads[0] ? { route: `/chat/${threads[0].id}`, workspaceId: ws.id } : { settingsSection: 'workspace', workspaceId: ws.id },
            updatedAt: Date.parse(ws.updatedAt ?? '') || undefined,
        };
    },
};

// ---------------------------------------------------------------------------
// host
// ---------------------------------------------------------------------------

// "This Mac" reads wrong on a Windows machine (user report) — this runs in the
// main process, so process.platform is the machine Alma is installed on.
const LOCAL_HOST_TITLE = process.platform === 'darwin' ? 'This Mac (local)' : process.platform === 'win32' ? 'This PC (local)' : 'This computer (local)';

const hostProvider: ReferenceProvider = {
    kind: 'host',
    async search({ query, limit = 8 }) {
        const hosts = databaseService.getAllRemoteHosts();
        const cand: ReferenceCandidate[] = [
            {
                uri: formatReferenceUri('host', 'local'),
                kind: 'host',
                id: 'local',
                title: LOCAL_HOST_TITLE,
                subtitle: 'Runs on the machine Alma is installed on',
                score: query ? fuzzyScore(query, 'local', LOCAL_HOST_TITLE, 'localhost') : 1,
            },
            ...hosts.map(h => ({
                uri: formatReferenceUri('host', h.id),
                kind: 'host' as const,
                id: h.id,
                title: h.name || h.sshTarget,
                subtitle: `ssh ${h.sshTarget}${h.port ? ` -p ${h.port}` : ''}`,
                score: query ? fuzzyScore(query, h.name, h.sshTarget) : 1,
                meta: { sshTarget: h.sshTarget, port: h.port ?? null },
            })),
        ];
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref) {
        if (ref.id === 'local') {
            const projects = databaseService
                .getAllWorkspaces({ includeHiddenTemporary: false, includeWorktrees: false })
                .filter(w => !w.remoteHostId)
                .slice(0, 6);
            return {
                uri: ref.uri,
                kind: 'host',
                id: 'local',
                exists: true,
                title: LOCAL_HOST_TITLE,
                summary: `The local machine. Commands run here by default via Bash. Local projects: ${projects.map(p => p.name || path.basename(p.path)).join(', ') || 'none'}.`,
                payload: { local: true, projects: projects.map(p => ({ id: p.id, name: p.name, path: p.path })) },
                actions: ['Run commands directly with Bash.'],
                nav: { settingsSection: 'workspace' },
                surfaceActions: [{ labelKey: 'viewHostSettings', surface: 'settings', params: { settingsSection: 'workspace' } }],
            };
        }
        const host = databaseService.getRemoteHostById(ref.id);
        if (!host) return null;
        const projects = databaseService.getAllWorkspaces({ includeHiddenTemporary: false, includeWorktrees: false }).filter(w => w.remoteHostId === host.id);
        const sshCmd = `ssh${host.port ? ` -p ${host.port}` : ''}${host.identityFile ? ` -i ${host.identityFile}` : ''} ${host.sshTarget}`;
        return {
            uri: ref.uri,
            kind: 'host',
            id: host.id,
            exists: true,
            title: host.name || host.sshTarget,
            subtitle: sshCmd,
            summary: `SSH host ${host.sshTarget}${host.port ? ` (port ${host.port})` : ''}. Run commands there with \`${sshCmd} '<command>'\`. Projects on this host: ${projects.map(p => `${p.name || path.basename(p.path)} (${p.path})`).join(', ') || 'none registered'}.`,
            payload: {
                id: host.id,
                name: host.name,
                sshTarget: host.sshTarget,
                port: host.port ?? null,
                identityFile: host.identityFile ?? null,
                sshCommand: sshCmd,
                projects: projects.map(p => ({ id: p.id, name: p.name, path: p.path })),
            },
            actions: [
                `${sshCmd} 'uname -a'`,
                ...projects.map(p => `Switch the thread workspace to ${formatReferenceUri('project', p.id)} to run file tools on this host.`),
            ],
            nav: { settingsSection: 'workspace', settingsAnchor: host.id },
            surfaceActions: [
                { labelKey: 'loginTerminal', surface: 'terminal-ssh', params: { hostId: host.id, sshTarget: sshCmd.replace(/^ssh\s*/, '') } },
                { labelKey: 'viewHostSettings', surface: 'settings', params: { settingsSection: 'workspace', settingsAnchor: host.id } },
            ],
            updatedAt: Date.parse(host.updatedAt) || undefined,
        };
    },
};

// ---------------------------------------------------------------------------
// skill
// ---------------------------------------------------------------------------

/**
 * Read the currently-loaded skills WITHOUT forcing a workspace-scoped reload.
 *
 * skillsManager.loadSkills(workspacePath) rebuilds the shared singleton skills
 * map and re-hashes every skill id by path (project skills can even override a
 * bundled skill's id by name). Calling it here on every @skill search/resolve
 * — under the thread's workspace — churned that map out from under the Settings
 * window, whose list was loaded with no workspace, so toggling a skill hit a
 * now-missing id → 404 "Skill not found" (Sentry ALMA-427). We only cold-load
 * (no workspace, matching the Settings window) when the map is empty; otherwise
 * we read whatever is already loaded. Project skills still show once a normal
 * generation has loaded them.
 */
async function loadedSkills() {
    if (skillsManager.getAllSkills().length === 0) await skillsManager.loadSkills();
    return skillsManager.getAllSkills();
}

const skillProvider: ReferenceProvider = {
    kind: 'skill',
    async search({ query, limit = 8 }) {
        const skills = (await loadedSkills()).filter(s => s.enabled);
        const cand = skills.map(s => ({
            uri: formatReferenceUri('skill', s.name),
            kind: 'skill' as const,
            id: s.name,
            title: s.name,
            subtitle: clip(s.description, 90),
            score: query ? fuzzyScore(query, s.name, s.description) : 1,
            meta: { source: s.source },
        }));
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref, { full }) {
        await loadedSkills();
        const skill = skillsManager.getSkillByName(ref.id) ?? skillsManager.getAllSkills().find(s => s.name.toLowerCase() === ref.id.toLowerCase());
        if (!skill) return null;
        return {
            uri: ref.uri,
            kind: 'skill',
            id: skill.name,
            exists: true,
            title: skill.name,
            subtitle: `${skill.source} skill${skill.enabled ? '' : ' (disabled)'}`,
            summary: clip(skill.description, 500),
            body: full ? skill.content || skillsManager.getSkillContent(skill.id) || undefined : undefined,
            payload: { id: skill.id, name: skill.name, source: skill.source, path: skill.path, enabled: skill.enabled, allowedTools: skill.allowedTools ?? [] },
            actions: [`Use the Skill tool with name "${skill.name}" to load its full instructions.`],
            nav: { settingsSection: 'skills', settingsAnchor: skill.id },
            updatedAt: Date.parse(skill.updatedAt ?? '') || undefined,
        };
    },
};

// ---------------------------------------------------------------------------
// agent (managed profiles, file-based custom subagents, built-in subagent types)
// ---------------------------------------------------------------------------

function localWorkspacePathForContext(ctx: ReferenceContext): string | null {
    const ws = contextWorkspace(ctx);
    if (!ws || ws.remoteHostId || !path.isAbsolute(ws.path)) return null;
    return ws.path;
}

const agentProvider: ReferenceProvider = {
    kind: 'agent',
    async search({ query, limit = 8 }, ctx) {
        const settings = getManagedAgentsSettings();
        const subagentsOn = settings.subagents;
        const stripped = stripAgentMentionPrefix(query);
        const eff = stripped.query;
        const aliasHit = isSubagentAliasQuery(query);
        const scoreFor = (enabled: boolean, ...fields: Array<string | null | undefined>): number => {
            const mult = enabled ? 1 : 0.5;
            if (!query) return 1 * mult;
            if (stripped.hadPrefix && !eff) return 80 * mult;
            let s = fuzzyScore(eff, ...fields);
            if (aliasHit) s = Math.max(s, 60);
            return s * mult;
        };

        const seen = new Set<string>();
        const cand: ReferenceCandidate[] = [];

        for (const p of settings.profiles) {
            seen.add(p.id.toLowerCase());
            const enabled = p.enabled && subagentsOn;
            cand.push({
                uri: formatReferenceUri('agent', p.id),
                kind: 'agent' as const,
                id: p.id,
                title: p.name,
                subtitle: clip(p.summary, 90),
                score: scoreFor(enabled, p.name, p.id, p.summary, p.executionMode, ...p.focus),
                meta: { enabled, executionMode: p.executionMode, color: p.color },
            });
        }

        const workspacePath = localWorkspacePathForContext(ctx);
        for (const f of discoverFileSubagents({ workspacePath })) {
            const key = f.name.toLowerCase();
            if (seen.has(key)) continue;
            seen.add(key);
            cand.push({
                uri: formatReferenceUri('agent', f.name),
                kind: 'agent' as const,
                id: f.name,
                title: f.name,
                subtitle: clip(f.description, 90),
                score: scoreFor(subagentsOn, f.name, f.description, f.source),
                meta: { enabled: subagentsOn, source: f.source, filePath: f.filePath },
            });
        }

        for (const b of BUILTIN_SUBAGENT_DEFS) {
            const key = b.id.toLowerCase();
            if (seen.has(key)) continue;
            seen.add(key);
            cand.push({
                uri: formatReferenceUri('agent', b.id),
                kind: 'agent' as const,
                id: b.id,
                title: b.id,
                subtitle: clip(b.description, 90),
                score: scoreFor(subagentsOn, b.id, b.label, b.description),
                meta: { enabled: subagentsOn, executionMode: b.id, builtInType: true },
            });
        }

        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref, { full }, ctx) {
        const settings = getManagedAgentsSettings();
        const profile =
            settings.profiles.find(p => p.id === ref.id) ??
            settings.profiles.find(p => p.id.toLowerCase() === ref.id.toLowerCase()) ??
            settings.profiles.find(p => p.name.toLowerCase() === ref.id.toLowerCase());
        if (profile) {
            const enabled = profile.enabled && settings.enabled && settings.subagents;
            return {
                uri: ref.uri,
                kind: 'agent',
                id: profile.id,
                exists: true,
                title: profile.name,
                subtitle: `${profile.executionMode}${profile.model ? ` · ${profile.model}` : ''}${enabled ? '' : ' (disabled)'}`,
                summary: `${clip(profile.summary, 300)} Focus: ${profile.focus.join(', ') || '—'}.${profile.delegatesTo.length ? ` Delegates to: ${profile.delegatesTo.join(', ')}.` : ''}`,
                body: full ? profile.prompt : undefined,
                payload: {
                    id: profile.id,
                    name: profile.name,
                    enabled,
                    executionMode: profile.executionMode,
                    model: profile.model ?? null,
                    focus: profile.focus,
                    delegatesTo: profile.delegatesTo,
                },
                actions: [`Task(agent_id: "${profile.id}", description: "...", prompt: "...")`],
                nav: { settingsSection: 'agents', settingsAnchor: profile.id },
            };
        }

        const workspacePath = localWorkspacePathForContext(ctx);
        const custom = findFileSubagent(ref.id, { workspacePath });
        if (custom) {
            const enabled = settings.subagents;
            return {
                uri: ref.uri,
                kind: 'agent',
                id: custom.name,
                exists: true,
                title: custom.name,
                subtitle: `custom subagent · ${custom.source}${enabled ? '' : ' (disabled)'}`,
                summary: `${clip(custom.description, 300)} Custom subagent from ${custom.filePath}. Delegate to it with Task(agent_id: "${custom.name}", ...).`,
                body: full ? custom.body : undefined,
                payload: {
                    id: custom.name,
                    name: custom.name,
                    enabled,
                    executionMode: 'general-purpose',
                    source: custom.source,
                    filePath: custom.filePath,
                },
                actions: [`Task(agent_id: "${custom.name}", description: "...", prompt: "...")`],
                nav: { filePath: custom.filePath },
            };
        }

        const builtin = findBuiltinSubagent(ref.id);
        if (builtin) {
            const enabled = settings.subagents;
            return {
                uri: ref.uri,
                kind: 'agent',
                id: builtin.id,
                exists: true,
                title: builtin.id,
                subtitle: `built-in subagent${enabled ? '' : ' (disabled)'}`,
                summary: `${builtin.description} Built-in subagent type (${builtin.id}). Delegate to it with Task(subagent_type: "${builtin.id}", ...).`,
                payload: {
                    id: builtin.id,
                    name: builtin.label,
                    enabled,
                    executionMode: builtin.id,
                    builtInType: true,
                },
                actions: [`Task(subagent_type: "${builtin.id}", description: "...", prompt: "...")`],
                nav: { settingsSection: 'agents' },
            };
        }

        return null;
    },
};

// ---------------------------------------------------------------------------
// mission
// ---------------------------------------------------------------------------

const missionProvider: ReferenceProvider = {
    kind: 'mission',
    async search({ query, limit = 8 }, ctx) {
        const rows = databaseService.searchAgentMissions(query, { limit: limit * 2, preferThreadId: ctx.threadId ?? undefined });
        return rows.slice(0, limit).map(m => ({
            uri: formatReferenceUri('mission', m.id),
            kind: 'mission' as const,
            id: m.id,
            title: m.title,
            subtitle: `${m.status} · ${clip(m.objective, 80)}`,
            score: query ? fuzzyScore(query, m.title, m.objective) || 1 : 1,
            meta: { status: m.status, threadId: m.threadId },
        }));
    },
    async resolve(ref) {
        const m = databaseService.getAgentMissionById(ref.id);
        if (!m) return null;
        const stats = databaseService.getAgentMissionStats(m.id);
        return {
            uri: ref.uri,
            kind: 'mission',
            id: m.id,
            exists: true,
            title: m.title,
            subtitle: `${m.status}${m.currentPhase ? ` · ${m.currentPhase}` : ''}`,
            summary: `Objective: ${clip(m.objective, 300)} Status: ${m.status}${m.currentPhase ? `, phase ${m.currentPhase}` : ''}. ${stats.runs} agent run(s), ${stats.sprints} sprint(s).${m.sharedSummary ? ` Shared summary: ${clip(m.sharedSummary, 200)}` : ''}`,
            payload: {
                id: m.id,
                threadId: m.threadId,
                rootMessageId: m.rootMessageId,
                status: m.status,
                phase: m.currentPhase ?? null,
                objective: m.objective,
                runs: stats.runs,
                sprints: stats.sprints,
                updatedAt: m.updatedAt,
            },
            actions: [`Open ${formatReferenceUri('thread', m.threadId)} to see the crew panel.`],
            nav: { route: `/chat/${m.threadId}#msg-${m.rootMessageId}`, threadId: m.threadId, messageId: m.rootMessageId },
            updatedAt: Date.parse(m.updatedAt) || undefined,
        };
    },
};

// ---------------------------------------------------------------------------
// plan (Plan Weave)
// ---------------------------------------------------------------------------

function planRootFor(workspaceId: string): { ws: Workspace; root: string } | null {
    const ws = databaseService.getWorkspaceById(workspaceId);
    if (!ws || ws.remoteHostId) return null;
    const root = planWeave.findPlanRoot(ws.path) ?? ws.path;
    return { ws, root };
}

const planProvider: ReferenceProvider = {
    kind: 'plan',
    async search({ query, limit = 8 }, ctx) {
        const ws = contextWorkspace(ctx);
        const workspaces = ws ? [ws] : databaseService.getAllWorkspaces({ includeHiddenTemporary: false, includeWorktrees: false }).slice(0, 12);
        const out: ReferenceCandidate[] = [];
        for (const w of workspaces) {
            if (w.remoteHostId) continue;
            let snap: planWeave.PlanSnapshot;
            try {
                const root = planWeave.findPlanRoot(w.path);
                if (!root) continue;
                snap = planWeave.getSnapshot(root);
            } catch {
                continue;
            }
            if (!snap.exists) continue;
            const planTitle = snap.title || 'Plan';
            out.push({
                uri: formatReferenceUri('plan', w.id),
                kind: 'plan',
                id: w.id,
                title: planTitle,
                subtitle: `${snap.progress.done}/${snap.progress.total} blocks · ${w.name || path.basename(w.path)}`,
                score: query ? fuzzyScore(query, planTitle, snap.goal) : 2,
            });
            for (const task of snap.tasks) {
                out.push({
                    uri: formatReferenceUri('plan', w.id, task.id),
                    kind: 'plan',
                    id: `${w.id}/${task.id}`,
                    title: task.title,
                    subtitle: `task ${task.id} · ${task.status} · ${planTitle}`,
                    score: query ? fuzzyScore(query, task.title, task.id) : 1,
                });
                for (const block of task.blocks) {
                    out.push({
                        uri: formatReferenceUri('plan', w.id, task.id, block.id),
                        kind: 'plan',
                        id: `${w.id}/${task.id}/${block.id}`,
                        title: block.title,
                        subtitle: `${block.ref} · ${block.status} · ${planTitle}`,
                        score: query ? fuzzyScore(query, block.title, block.ref) : 0.5,
                    });
                }
            }
        }
        if (!query) return out.sort((a, b) => (b.score ?? 0) - (a.score ?? 0)).slice(0, limit);
        return rankCandidates(out, limit);
    },
    async resolve(ref) {
        const [workspaceId, taskId, blockId] = ref.segments;
        const found = planRootFor(workspaceId);
        if (!found) return null;
        let snap: planWeave.PlanSnapshot;
        try {
            snap = planWeave.getSnapshot(found.root);
        } catch {
            return null;
        }
        if (!snap.exists) return null;
        const wsName = found.ws.name || path.basename(found.ws.path);
        if (!taskId) {
            return {
                uri: ref.uri,
                kind: 'plan',
                id: ref.id,
                exists: true,
                title: snap.title || 'Plan',
                subtitle: `${snap.progress.done}/${snap.progress.total} blocks · ${wsName}`,
                summary: `Plan "${snap.title}" in ${found.root}: ${clip(snap.goal, 300)} Progress ${snap.progress.done}/${snap.progress.total}. Tasks: ${snap.tasks.map(t => `${t.id} (${t.status})`).join(', ')}.`,
                payload: {
                    workspaceId,
                    root: found.root,
                    title: snap.title,
                    goal: snap.goal,
                    progress: snap.progress,
                    tasks: snap.tasks.map(t => ({ id: t.id, title: t.title, status: t.status })),
                },
                actions: [`cd ${JSON.stringify(found.root)} && alma plan status`],
                nav: { workspaceId },
            };
        }
        const task = snap.tasks.find(t => t.id === taskId);
        if (!task) return null;
        if (!blockId) {
            return {
                uri: ref.uri,
                kind: 'plan',
                id: ref.id,
                exists: true,
                title: task.title,
                subtitle: `task ${task.id} · ${task.status}`,
                summary: `Task ${task.id} "${task.title}" (${task.status}) in plan "${snap.title}". Blocks: ${task.blocks.map(b => `${b.ref} (${b.status})`).join(', ')}.${task.deps.length ? ` Depends on ${task.deps.join(', ')}.` : ''}`,
                payload: { workspaceId, root: found.root, task },
                actions: task.blocks.map(b => `cd ${JSON.stringify(found.root)} && alma plan show ${b.ref}`),
                nav: { workspaceId },
            };
        }
        const block = task.blocks.find(b => b.id === blockId);
        if (!block) return null;
        let detail: planWeave.BlockDetail | null = null;
        try {
            detail = planWeave.getBlockDetail(found.root, block.ref);
        } catch {
            detail = null;
        }
        return {
            uri: ref.uri,
            kind: 'plan',
            id: ref.id,
            exists: true,
            title: block.title,
            subtitle: `${block.ref} · ${block.status}`,
            summary: `Block ${block.ref} "${block.title}" (${block.type}, ${block.status}) of task "${task.title}".${detail ? ` Instructions: ${clip(detail.instructions, 300)}` : ''}`,
            payload: { workspaceId, root: found.root, task: { id: task.id, title: task.title }, block, detail },
            actions: [`cd ${JSON.stringify(found.root)} && alma plan show ${block.ref}`],
            nav: { workspaceId },
        };
    },
};

// ---------------------------------------------------------------------------
// prompt
// ---------------------------------------------------------------------------

const promptProvider: ReferenceProvider = {
    kind: 'prompt',
    async search({ query, limit = 8 }) {
        const prompts = databaseService.getAllPrompts();
        const cand = prompts.map(p => ({
            uri: formatReferenceUri('prompt', p.id),
            kind: 'prompt' as const,
            id: p.id,
            title: p.name,
            subtitle: clip(p.content, 90),
            score: query ? fuzzyScore(query, p.name, p.content) : 1,
        }));
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref, { full }) {
        const p = databaseService.getPromptById(ref.id) ?? databaseService.getAllPrompts().find(x => x.name === ref.id);
        if (!p) return null;
        return {
            uri: ref.uri,
            kind: 'prompt',
            id: p.id,
            exists: true,
            title: p.name,
            subtitle: 'saved prompt',
            summary: clip(p.content, 600),
            body: full || p.content.length <= 600 ? p.content : undefined,
            payload: { id: p.id, name: p.name, length: p.content.length },
            actions: ['Treat the resolved text as instructions/rules for the task.'],
            nav: { settingsSection: 'prompts', settingsAnchor: p.id },
            updatedAt: Date.parse(p.updatedAt ?? '') || undefined,
        };
    },
};

// ---------------------------------------------------------------------------
// mcp
// ---------------------------------------------------------------------------

export interface McpServerLike {
    id: string;
    name: string;
    status: string;
    enabled: boolean;
    description?: string | null;
}

/**
 * Unified MCP server list: DB-configured servers PLUS any server actually
 * connected through mcpClientManager (config-file, plugin or subscription
 * bridge servers that never got a mcp_servers row). Keyed by name so a
 * connected server that also has a DB row keeps its DB id.
 */
export function listMcpServers(): McpServerLike[] {
    const byName = new Map<string, McpServerLike>();
    for (const s of databaseService.getAllMCPServers()) {
        byName.set(s.name, { id: s.id, name: s.name, status: s.status, enabled: s.enabled, description: s.description });
    }
    for (const st of mcpClientManager.getStatus()) {
        if (byName.has(st.name)) continue;
        byName.set(st.name, {
            id: st.name,
            name: st.name,
            status: st.initialized ? 'connected' : st.lastError ? 'error' : 'disconnected',
            enabled: true,
            description: null,
        });
    }
    return Array.from(byName.values());
}

function findMcpServer(seg: string): McpServerLike | undefined {
    return listMcpServers().find(s => s.id === seg || s.name === seg);
}

const mcpProvider: ReferenceProvider = {
    kind: 'mcp',
    async search({ query, limit = 8 }) {
        const servers = listMcpServers();
        const cand: ReferenceCandidate[] = servers.map(s => ({
            uri: formatReferenceUri('mcp', s.id),
            kind: 'mcp' as const,
            id: s.id,
            title: s.name,
            subtitle: `${s.status}${s.description ? ` · ${clip(s.description, 70)}` : ''}`,
            score: (query ? fuzzyScore(query, s.name, s.description) : 1) * (s.enabled ? 1 : 0.5),
            meta: { status: s.status, enabled: s.enabled },
        }));
        // When searching, also surface individual tools (e.g. "@mcp:search").
        if (query) {
            for (const s of servers) {
                for (const tool of mcpClientManager.getServerTools(s.name)) {
                    cand.push({
                        uri: formatMcpToolUri(s.id, tool.name),
                        kind: 'mcp',
                        id: `${s.id}/${tool.name}`,
                        title: tool.name,
                        subtitle: `tool on ${s.name}`,
                        score: fuzzyScore(query, tool.name, tool.description),
                    });
                }
            }
        }
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref) {
        // alma://mcp/<serverId>/<toolName> resolves the specific tool.
        const [serverSeg, toolSeg] = ref.segments;
        const s = findMcpServer(serverSeg);
        if (!s) return null;
        const tools = mcpClientManager.getServerTools(s.name);
        if (toolSeg) {
            const tool = tools.find(t => t.name === toolSeg);
            if (!tool)
                return {
                    uri: ref.uri,
                    kind: 'mcp',
                    id: ref.id,
                    exists: false,
                    title: toolSeg,
                    subtitle: `${s.name} (tool not found)`,
                    summary: `No tool "${toolSeg}" on MCP server "${s.name}".`,
                };
            return {
                uri: ref.uri,
                kind: 'mcp',
                id: ref.id,
                exists: true,
                title: tool.name,
                subtitle: `tool on ${s.name}`,
                summary: `MCP tool "${tool.name}" on server "${s.name}". ${clip(tool.description, 300)}`,
                payload: { server: s.name, serverId: s.id, tool: tool.name, description: tool.description ?? null, inputSchema: tool.inputSchema ?? null },
                actions: [`Call ${tool.name} through the normal tool surface (enable "${s.name}" for this thread if missing).`],
                nav: { settingsSection: 'mcp', settingsAnchor: s.id },
            };
        }
        return {
            uri: ref.uri,
            kind: 'mcp',
            id: s.id,
            exists: true,
            title: s.name,
            subtitle: `${s.status}${s.enabled ? '' : ' (disabled)'}`,
            summary: `${s.description ? clip(s.description, 200) + ' ' : ''}Status: ${s.status}. Tools: ${
                tools.length
                    ? tools
                          .map(t => t.name)
                          .slice(0, 20)
                          .join(', ')
                    : 'none loaded'
            }.`,
            payload: {
                id: s.id,
                name: s.name,
                status: s.status,
                enabled: s.enabled,
                tools: tools.map(t => ({ name: t.name, description: clip(t.description, 120) })),
            },
            actions: tools.length
                ? [
                      `Call its tools (${tools
                          .slice(0, 3)
                          .map(t => t.name)
                          .join(', ')}…) through the normal tool surface; enable the server for this thread if they are missing.`,
                  ]
                : ['Enable/reconnect the server in settings → MCP.'],
            nav: { settingsSection: 'mcp', settingsAnchor: s.id },
        };
    },
};

// ---------------------------------------------------------------------------
// model
// ---------------------------------------------------------------------------

const modelProvider: ReferenceProvider = {
    kind: 'model',
    async search({ query, limit = 8 }) {
        const providers = databaseService.getAllProviders().filter(p => p.enabled);
        const cand: ReferenceCandidate[] = [];
        for (const p of providers) {
            const enabled = ((p.models || []) as unknown[])
                .map(m => (typeof m === 'string' ? m : (m as { id?: string })?.id))
                .filter((m): m is string => Boolean(m));
            for (const modelId of enabled) {
                cand.push({
                    uri: formatModelUri(p.id, modelId),
                    kind: 'model',
                    id: `${p.id}:${modelId}`,
                    title: modelId,
                    subtitle: p.name,
                    score: query ? fuzzyScore(query, modelId, p.name, `${p.name} ${modelId}`) : 1,
                    meta: { providerId: p.id, providerType: p.type },
                });
            }
        }
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref) {
        const parts = splitModelId(ref.id);
        if (!parts) return null;
        const provider = databaseService.getProviderByIdFromDatabaseOnly(parts.providerId);
        if (!provider) return null;
        const available = ((provider.availableModels || []) as Array<{ id: string; name?: string }>).find(m => m.id === parts.modelId);
        return {
            uri: ref.uri,
            kind: 'model',
            id: ref.id,
            exists: true,
            title: available?.name || parts.modelId,
            subtitle: `${provider.name} (${provider.type})`,
            summary: `Model ${parts.modelId} from provider "${provider.name}" (${provider.type}). Full id: ${ref.id}.`,
            payload: { providerId: provider.id, providerName: provider.name, providerType: provider.type, modelId: parts.modelId, fullId: ref.id },
            actions: [`Task(model: "${ref.id}", …)`, `alma model set ${ref.id}`],
            nav: { settingsSection: 'providers', settingsAnchor: provider.id },
        };
    },
};

// ---------------------------------------------------------------------------
// memory
// ---------------------------------------------------------------------------

const memoryProvider: ReferenceProvider = {
    kind: 'memory',
    async search({ query, limit = 8 }) {
        let rows: Array<{ id: string; content: string; createdAt: string; updatedAt?: string }> = [];
        try {
            rows = memoryService.getAllMemories({ limit: 400 });
        } catch {
            return [];
        }
        const cand = rows.map(m => ({
            uri: formatReferenceUri('memory', m.id),
            kind: 'memory' as const,
            id: m.id,
            title: clip(m.content.split('\n')[0], 60),
            subtitle: clip(m.content, 90),
            score: query ? fuzzyScore(query, m.content) : 1,
            meta: { createdAt: m.createdAt },
        }));
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref, { full }) {
        let m: { id: string; content: string; createdAt: string; updatedAt?: string; metadata?: unknown } | undefined;
        try {
            m = memoryService.getMemoryById(ref.id);
        } catch {
            m = undefined;
        }
        if (!m) return null;
        return {
            uri: ref.uri,
            kind: 'memory',
            id: m.id,
            exists: true,
            title: clip(m.content.split('\n')[0], 60),
            subtitle: `memory · ${m.createdAt}`,
            summary: clip(m.content, 600),
            body: full || m.content.length <= 600 ? m.content : undefined,
            payload: { id: m.id, createdAt: m.createdAt, metadata: m.metadata ?? null },
            nav: { settingsSection: 'memory', settingsAnchor: m.id },
            updatedAt: Date.parse(m.updatedAt ?? m.createdAt) || undefined,
        };
    },
};

// ---------------------------------------------------------------------------
// artifact (generated preview artifacts, extracted from message content)
// ---------------------------------------------------------------------------

function messageArtifacts(threadId: string) {
    const thread = databaseService.getThreadWithMessages(threadId);
    if (!thread) return [] as Array<{ threadId: string; messageId: string; artifact: ReturnType<typeof parseArtifacts>[number] }>;
    const out: Array<{ threadId: string; messageId: string; artifact: ReturnType<typeof parseArtifacts>[number] }> = [];
    for (const m of thread.messages) {
        if (m.message.role !== 'assistant') continue;
        const text = uiMessageText(m.message);
        if (!text) continue;
        for (const a of parseArtifacts(text, m.id, false)) out.push({ threadId, messageId: m.id, artifact: a });
    }
    return out;
}

const artifactProvider: ReferenceProvider = {
    kind: 'artifact',
    async search({ query, limit = 8 }, ctx) {
        if (!ctx.threadId) return [];
        const all = messageArtifacts(ctx.threadId);
        const cand = all.map(({ threadId, messageId, artifact }) => ({
            uri: formatArtifactUri(threadId, messageId, artifact.id),
            kind: 'artifact' as const,
            id: `${threadId}/${messageId}/${artifact.id}`,
            title: artifact.title || `${artifact.type} artifact`,
            subtitle: `${artifact.type}${artifact.language ? ` · ${artifact.language}` : ''}`,
            score: query ? fuzzyScore(query, artifact.title, artifact.type, artifact.language) : 1,
        }));
        if (!query) return cand.reverse().slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref, { full }) {
        const [threadId, messageId, artifactId] = ref.segments;
        const message = databaseService.getMessageById(messageId);
        if (!message || message.threadId !== threadId) return null;
        const artifact = parseArtifacts(uiMessageText(message.message), message.id, false).find(a => a.id === artifactId);
        if (!artifact)
            return { uri: ref.uri, kind: 'artifact', id: ref.id, exists: false, title: artifactId, summary: 'This artifact no longer exists in the message.' };
        const thread = databaseService.getThreadById(threadId);
        return {
            uri: ref.uri,
            kind: 'artifact',
            id: ref.id,
            exists: true,
            title: artifact.title || `${artifact.type} artifact`,
            subtitle: `${artifact.type}${artifact.language ? ` · ${getDisplayLanguage(artifact)}` : ''} in "${thread?.title ?? threadId}"`,
            summary: `A ${artifact.type} artifact "${artifact.title}"${artifact.language ? ` (${artifact.language})` : ''}, ${artifact.content.length} chars.`,
            body: full ? artifact.content : artifact.content.length <= 600 ? artifact.content : undefined,
            payload: {
                threadId,
                messageId,
                artifactId,
                type: artifact.type,
                language: artifact.language ?? null,
                title: artifact.title,
                length: artifact.content.length,
            },
            nav: { route: `/chat/${threadId}#msg-${messageId}`, threadId, messageId },
        };
    },
};

// ---------------------------------------------------------------------------
// tool (one tool call within a conversation)
// ---------------------------------------------------------------------------

interface ToolPart {
    type: string;
    toolCallId?: string;
    input?: unknown;
    output?: unknown;
    state?: string;
    errorText?: string;
}

function isToolPart(part: unknown): part is ToolPart {
    const t = (part as { type?: string })?.type;
    return typeof t === 'string' && (t.startsWith('tool-') || t === 'dynamic-tool');
}

function toolName(part: ToolPart): string {
    if (part.type === 'dynamic-tool') return (part as unknown as { toolName?: string }).toolName || 'tool';
    return part.type.slice('tool-'.length);
}

const toolProvider: ReferenceProvider = {
    kind: 'tool',
    async search({ query, limit = 8 }, ctx) {
        if (!ctx.threadId) return [];
        const thread = databaseService.getThreadWithMessages(ctx.threadId);
        if (!thread) return [];
        const cand: ReferenceCandidate[] = [];
        for (const m of thread.messages) {
            const parts = (m.message.parts || []) as unknown[];
            for (const p of parts) {
                if (!isToolPart(p) || !p.toolCallId) continue;
                const name = toolName(p);
                cand.push({
                    uri: formatToolUri(ctx.threadId, p.toolCallId),
                    kind: 'tool',
                    id: `${ctx.threadId}/${p.toolCallId}`,
                    title: name,
                    subtitle: clip(typeof p.input === 'object' ? JSON.stringify(p.input) : String(p.input ?? ''), 80),
                    score: query ? fuzzyScore(query, name, typeof p.input === 'string' ? p.input : JSON.stringify(p.input ?? '')) : 1,
                });
            }
        }
        if (!query) return cand.reverse().slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref, { full }) {
        const [threadId, toolCallId] = ref.segments;
        const thread = databaseService.getThreadWithMessages(threadId);
        if (!thread) return null;
        for (const m of thread.messages) {
            const parts = (m.message.parts || []) as unknown[];
            const part = parts.find(p => isToolPart(p) && (p as ToolPart).toolCallId === toolCallId) as ToolPart | undefined;
            if (!part) continue;
            const name = toolName(part);
            const inputStr = typeof part.input === 'string' ? part.input : JSON.stringify(part.input ?? null, null, 2);
            const outputStr = typeof part.output === 'string' ? part.output : JSON.stringify(part.output ?? null, null, 2);
            return {
                uri: ref.uri,
                kind: 'tool',
                id: ref.id,
                exists: true,
                title: name,
                subtitle: `tool call · ${part.state ?? 'done'}`,
                summary: `Tool ${name}(${clip(inputStr, 160)})${part.errorText ? ` — error: ${clip(part.errorText, 120)}` : ` → ${clip(outputStr, 200)}`}`,
                body: full ? `# ${name}\n\n## input\n${inputStr}\n\n## output\n${part.errorText ? `ERROR: ${part.errorText}` : outputStr}` : undefined,
                payload: { threadId, toolCallId, tool: name, state: part.state ?? null, input: part.input ?? null },
                nav: { route: `/chat/${threadId}#msg-${m.id}`, threadId, messageId: m.id },
            };
        }
        return { uri: ref.uri, kind: 'tool', id: ref.id, exists: false, title: toolCallId, summary: 'This tool call is no longer in the conversation.' };
    },
};

// ---------------------------------------------------------------------------
// task (a specific subagent run)
// ---------------------------------------------------------------------------

const taskProvider: ReferenceProvider = {
    kind: 'task',
    async search({ query, limit = 8 }) {
        const runs = databaseService.searchAgentRuns(query, { limit });
        const persisted = runs.map(r => ({
            uri: formatReferenceUri('task', r.taskId),
            kind: 'task' as const,
            id: r.taskId,
            title: r.agentName || 'subagent',
            subtitle: `${r.status} · ${clip(r.inputSummary, 70)}`,
            score: query ? fuzzyScore(query, r.agentName, r.inputSummary) || 1 : 1,
        }));
        if (persisted.length >= limit) return persisted;
        // Live in-memory tasks not yet persisted to agent_runs.
        const seen = new Set(persisted.map(p => p.id));
        const live = listTasks()
            .filter(t => !seen.has(t.id))
            .map(t => ({
                uri: formatReferenceUri('task', t.id),
                kind: 'task' as const,
                id: t.id,
                title: t.agentProfileName || t.subagentType || 'subagent',
                subtitle: `${t.status} · ${clip(t.description, 70)}`,
                score: query ? fuzzyScore(query, t.agentProfileName, t.subagentType, t.description) || 1 : 1,
            }));
        return [...persisted, ...(query ? rankCandidates(live, limit) : live)].slice(0, limit);
    },
    async resolve(ref) {
        const run = databaseService.getAgentRunByTaskId(ref.id);
        const live = getTask(ref.id);
        if (!run && !live) return null;
        const status = live?.status ?? run?.status ?? 'unknown';
        const agent = run?.agentName ?? live?.agentProfileName ?? live?.subagentType ?? 'subagent';
        const missionId = run?.missionId;
        // Source thread: a mission-backed run points at its mission's thread;
        // a live/plain task carries its parent thread directly. Without this,
        // the chip's "Open" had nowhere to go (reported: button did nothing).
        const mission = missionId ? databaseService.getAgentMissionById(missionId) : undefined;
        const sourceThreadId = mission?.threadId ?? live?.parentThreadId ?? null;
        const sourceMessageId = live?.parentMessageId ?? mission?.rootMessageId ?? null;
        const sourceThread = sourceThreadId ? databaseService.getThreadById(sourceThreadId) : undefined;
        return {
            uri: ref.uri,
            kind: 'task',
            id: ref.id,
            exists: true,
            title: agent,
            subtitle: `subagent run · ${status}${sourceThread ? ` · in "${clip(sourceThread.title, 40)}"` : ''}`,
            summary: `Subagent "${agent}" (${status}).${sourceThread ? ` From thread "${clip(sourceThread.title, 60)}" (${formatReferenceUri('thread', sourceThread.id)}).` : ''}${run ? ` Task: ${clip(run.inputSummary, 200)}${run.outputSummary ? ` Result: ${clip(run.outputSummary, 200)}` : ''}` : live ? ` ${clip(live.description, 200)}` : ''}`,
            payload: {
                taskId: ref.id,
                status,
                agent,
                missionId: missionId ?? null,
                model: run?.model ?? live?.model ?? null,
                threadId: sourceThreadId,
                threadTitle: sourceThread?.title ?? null,
            },
            actions: [`alma agent tasks ${ref.id}`],
            nav: sourceThreadId
                ? {
                      route: sourceMessageId ? `/chat/${sourceThreadId}#msg-${sourceMessageId}` : `/chat/${sourceThreadId}`,
                      threadId: sourceThreadId,
                      messageId: sourceMessageId ?? undefined,
                  }
                : undefined,
        };
    },
};

// ---------------------------------------------------------------------------
// provider (AI provider configuration)
// ---------------------------------------------------------------------------

const providerProvider: ReferenceProvider = {
    kind: 'provider',
    async search({ query, limit = 8 }) {
        const cand = databaseService.getAllProviders().map(p => ({
            uri: formatReferenceUri('provider', p.id),
            kind: 'provider' as const,
            id: p.id,
            title: p.name,
            subtitle: `${p.type}${p.enabled ? '' : ' (disabled)'}`,
            score: (query ? fuzzyScore(query, p.name, p.type) : 1) * (p.enabled ? 1 : 0.6),
        }));
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref) {
        const p = databaseService.getProviderByIdFromDatabaseOnly(ref.id) ?? databaseService.getAllProviders().find(x => x.id === ref.id);
        if (!p) return null;
        const enabled = ((p.models || []) as unknown[]).map(m => (typeof m === 'string' ? m : (m as { id?: string })?.id)).filter(Boolean) as string[];
        return {
            uri: ref.uri,
            kind: 'provider',
            id: p.id,
            exists: true,
            title: p.name,
            subtitle: `${p.type}${p.enabled ? '' : ' (disabled)'}`,
            summary: `AI provider "${p.name}" (${p.type}). ${enabled.length} enabled model(s)${enabled.length ? `: ${enabled.slice(0, 12).join(', ')}` : ''}.`,
            payload: { id: p.id, name: p.name, type: p.type, enabled: p.enabled, models: enabled },
            nav: { settingsSection: 'providers', settingsAnchor: p.id },
        };
    },
};

// ---------------------------------------------------------------------------
// cron (scheduled tasks — ~/.config/astra-app/cron/jobs.json)
// ---------------------------------------------------------------------------

interface CronJobFileRecord {
    id: string;
    name: string;
    scheduleType: string;
    schedule: string;
    executionMode?: string;
    enabled: boolean;
    payload?: { prompt?: string; command?: string; [k: string]: unknown };
    lastRunAt?: string | null;
    lastRunResult?: string | null;
    runCount?: number;
    createdAt?: string;
}

export function readCronJobs(): CronJobFileRecord[] {
    try {
        const root =
            !app?.isPackaged && process.env.ALMA_USER_DATA_DIR
                ? path.join(process.env.ALMA_USER_DATA_DIR, 'cron')
                : path.join(os.homedir(), '.config', 'astra-app', 'cron');
        const file = path.join(root, 'jobs.json');
        const raw = readFileSync(file, 'utf-8');
        const arr = JSON.parse(raw);
        return Array.isArray(arr) ? arr : [];
    } catch {
        return [];
    }
}

function readCronRunHistory(): unknown {
    try {
        const root =
            !app?.isPackaged && process.env.ALMA_USER_DATA_DIR
                ? path.join(process.env.ALMA_USER_DATA_DIR, 'cron')
                : path.join(os.homedir(), '.config', 'astra-app', 'cron');
        return JSON.parse(readFileSync(path.join(root, 'runs.json'), 'utf-8'));
    } catch {
        // Missing/invalid history is not evidence that no reminder ran.
        return null;
    }
}

const cronProvider: ReferenceProvider = {
    kind: 'cron',
    async search({ query, limit = 8 }) {
        const cand = readCronJobs().map(j => ({
            uri: formatReferenceUri('cron', j.id),
            kind: 'cron' as const,
            id: j.id,
            title: j.name,
            subtitle: `${j.schedule}${j.enabled ? '' : ' · disabled'}`,
            score: query ? fuzzyScore(query, j.name, j.schedule, j.payload?.prompt) : 1,
        }));
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref) {
        const j = readCronJobs().find(x => x.id === ref.id);
        if (!j) return null;
        const runs = j.payload?.prompt || j.payload?.command || '';
        return {
            uri: ref.uri,
            kind: 'cron',
            id: j.id,
            exists: true,
            title: j.name,
            subtitle: `${j.scheduleType}: ${j.schedule}${j.enabled ? '' : ' (disabled)'}`,
            summary: `Scheduled task "${j.name}" — ${j.scheduleType} ${j.schedule}${j.enabled ? '' : ' (disabled)'}. Runs: ${clip(String(runs), 200)}. ${j.runCount ?? 0} run(s)${j.lastRunAt ? `, last ${j.lastRunAt}` : ''}.`,
            payload: {
                id: j.id,
                name: j.name,
                scheduleType: j.scheduleType,
                schedule: j.schedule,
                enabled: j.enabled,
                executionMode: j.executionMode ?? null,
                lastRunAt: j.lastRunAt ?? null,
                runCount: j.runCount ?? 0,
            },
            actions: [`alma cron list`, `alma cron run ${j.id}`],
            nav: { settingsSection: 'general' },
        };
    },
};

// ---------------------------------------------------------------------------
// Module provider — Alma's capability modules as first-class objects.
//
// A module is the COLLECTION of one kind of object plus its management verbs:
// @Themes can list/switch/randomize, @Remote Hosts can test them all, while a
// specific theme or host stays its own @. This gives @ two layers (module =
// set + verbs, object = instance) and powers reverse discovery: a fuzzy "有没有
// 能随机换主题的地方" finds the module by its keywords, then the card's CLI
// cheatsheet tells the model exactly what to run. Purely declarative — no new
// built-in tools, everything routes through the `alma` CLI (skill-first).
// ---------------------------------------------------------------------------

interface ModuleCatalogEntry {
    id: string;
    title: string;
    /** zh + en synonyms so fuzzy search hits either language. */
    keywords: string;
    description: string;
    /** CLI cheatsheet — the module's management verbs. */
    actions: string[];
    settingsSection?: string;
    /** The object kind this module manages, if it maps to one. */
    objectKind?: ReferenceKind;
}

export const MODULE_CATALOG: ModuleCatalogEntry[] = [
    {
        id: 'themes',
        title: 'Themes',
        keywords: '配色方案 主题 颜色 外观 深色 浅色 暗色 亮色 换肤 切换主题 color scheme theme appearance dark light 随机 random',
        description: 'Color schemes (74 bundled base46 themes, dark + light). Can list them, switch to a named theme, or pick one at random.',
        actions: ['alma theme list', 'alma theme random', 'alma theme set <id> [--light]', 'alma theme current'],
        settingsSection: 'themeConfig',
    },
    {
        id: 'remote-hosts',
        title: 'Remote Hosts',
        keywords: '远程主机 服务器 SSH VPS 主机 连通性 检查 server host connectivity test batch',
        description: 'SSH hosts backing remote projects. Can list them and test connectivity of one host or all of them at once.',
        actions: ['alma host list', 'alma host test all', 'alma host test <id|name>'],
        settingsSection: 'workspace',
        objectKind: 'host',
    },
    {
        id: 'projects',
        title: 'Projects',
        keywords: '项目 工作区 workspace project 目录 folder 置顶 pins',
        description: 'Project workspaces (local folders and remote directories). Can list them and read their pinned references.',
        actions: ['alma workspace list', 'alma workspace pins <id>'],
        settingsSection: 'workspace',
        objectKind: 'project',
    },
    {
        id: 'agents',
        title: 'Agents',
        keywords: '智能体 代理 分身 agent 创建 管理 crew',
        description: 'Managed agents (specialists the user configured). Can list, create and delete them; a specific agent is its own @.',
        actions: ['alma agents list', 'alma agents create --name <n> --prompt <p>', 'alma agents delete <id>'],
        settingsSection: 'agents',
        objectKind: 'agent',
    },
    {
        id: 'skills',
        title: 'Skills',
        keywords: '技能 skill 能力 创建技能 搜索技能',
        description: 'Installed skills (self-contained how-to packages). Can list, search, and create new skills.',
        actions: ['alma skill list', 'alma skill search <keyword>', 'alma skill create <name> --file -'],
        settingsSection: 'skills',
        objectKind: 'skill',
    },
    {
        id: 'prompts',
        title: 'Quick Prompts',
        keywords: '快捷提示 提示词 prompt 保存流程 复用',
        description: 'Reusable quick prompts. Search them as objects; save a recurring flow as a new prompt from the composer.',
        actions: ['alma ref search "<query>" --kind prompt'],
        settingsSection: 'prompts',
        objectKind: 'prompt',
    },
    {
        id: 'providers',
        title: 'AI Providers',
        keywords: '服务商 模型提供商 provider API 模型源',
        description: 'Configured AI providers and their models. Can list providers and models.',
        actions: ['alma provider list', 'alma models'],
        settingsSection: 'providers',
        objectKind: 'provider',
    },
    {
        id: 'models',
        title: 'Models',
        keywords: '模型 model 切换模型 列表',
        description: 'All available models across providers. A specific model is its own @ and can be applied to the conversation.',
        actions: ['alma models'],
        settingsSection: 'providers',
        objectKind: 'model',
    },
    {
        id: 'memory',
        title: 'Memory',
        keywords: '记忆 memory 长期记忆 回忆 保存 记下 记录 笔记',
        description: "Alma's long-term memory. Can search, add and manage memories.",
        actions: ['alma memory search <query>', 'alma memory list', 'alma memory add <text>'],
        settingsSection: 'memory',
        objectKind: 'memory',
    },
    {
        id: 'mcp',
        title: 'MCP Servers',
        keywords: 'MCP 外部服务 工具服务器 集成 integration Spotify 高德 external service',
        description: 'Connected MCP servers — external services (maps, music, APIs) Alma can call as tools. A specific server is its own @.',
        actions: ['alma ref search "<query>" --kind mcp', 'alma tool list'],
        settingsSection: 'mcp',
        objectKind: 'mcp',
    },
    {
        id: 'crons',
        title: 'Scheduled Tasks',
        keywords: '定时任务 计划任务 cron schedule routine 提醒',
        description: 'Scheduled/recurring jobs. Can list, create, run and delete them.',
        actions: ['alma cron list', 'alma cron run <id>'],
        settingsSection: 'general',
        objectKind: 'cron',
    },
    {
        id: 'plans',
        title: 'Plans',
        keywords: '计划 plan 任务图 sprint 规划',
        description: 'File-backed task plans (.alma/plan). Can list plans and drive plan runs.',
        actions: ['alma plan list', 'alma plan show <id>'],
        objectKind: 'plan',
    },
    {
        id: 'channels',
        title: 'Channels',
        keywords: '渠道 频道 channel Telegram Discord 飞书 微信 机器人 bot',
        description: 'Connected chat channels (Telegram, Discord, Feishu, WeChat…) that bridge outside conversations into Alma.',
        actions: ['alma discord channels', 'alma feishu groups'],
        settingsSection: 'channels',
    },
    {
        id: 'mail',
        title: 'Email Inbox',
        keywords: '邮箱 邮件 收件箱 原料仓 分拨 转发 草稿 mail email inbox dispatch forward draft attachment 附件',
        description:
            'Connected mailboxes (IMAP in, SMTP out). New mail becomes inbox items (原料仓) — list them, read one, draft replies/forwards; the user confirms every send.',
        actions: [
            'alma mail list --status pending',
            'alma mail show <id>',
            'alma mail draft <id> --to <addr> --subject <s> --body-file -',
            'alma mail accounts',
        ],
        settingsSection: 'channels',
        objectKind: 'mail',
    },
    {
        id: 'tts',
        title: 'Speech',
        keywords: '朗读 语音 说话 voice speech tts 合成',
        description: 'Text-to-speech. Can synthesize speech to a .wav file for voice replies.',
        actions: ['alma tts "<text>"', 'alma voices'],
        settingsSection: 'tts',
    },
    {
        id: 'images',
        title: 'Image Generation',
        keywords: '生图 画图 图像生成 image generation 编辑图片 draw',
        description: 'Image generation and editing via the configured image model.',
        actions: ['alma image gen "<prompt>"', 'alma image edit <path> "<prompt>"'],
        settingsSection: 'imageGen',
    },
    {
        id: 'rearview',
        title: 'Rearview',
        keywords: '倒后镜 足迹 轨迹 系统地点 回执 审计 隐私 trail waypoint receipt ledger 哪里中断 卡在哪',
        description:
            "The local system-waypoint ledger (倒后镜): one content-free trail per run with ✓/!/? receipts. Inspect usage patterns, find where runs stop, diff normal vs abnormal trails, freeze reviewable snapshots. Never uploaded; sharing is always the user's manual act.",
        actions: [
            'alma rearview show',
            'alma rearview stats',
            'alma rearview diff <idA> <idB>',
            "alma rearview filter --only '?!' --out <file>",
            'alma rearview freeze',
        ],
        settingsSection: 'data',
        objectKind: 'rearview',
    },
    {
        id: 'usage',
        title: 'Usage',
        keywords: '用量 消耗 token 花费 统计 usage stats',
        description: 'Token/usage statistics across providers and threads.',
        actions: ['alma usage'],
        settingsSection: 'usage',
    },
];

// ---------------------------------------------------------------------------
// Mail provider — inbox items (原料仓) as referenceable objects.
// ---------------------------------------------------------------------------

const mailProvider: ReferenceProvider = {
    kind: 'mail',
    async search({ query, limit = 8 }) {
        const items = databaseService.getInboxItems({ limit: 200 });
        const accounts = new Map(databaseService.getAllEmailAccounts().map(a => [a.id, a.name]));
        const cand = items.map(item => ({
            uri: formatReferenceUri('mail', item.id),
            kind: 'mail' as const,
            id: item.id,
            title: item.subject || '(no subject)',
            subtitle: `${item.fromAddr || '?'} · ${accounts.get(item.accountId) || item.accountId}${item.status !== 'pending' ? ` · ${item.status}` : ''}`,
            score: query ? fuzzyScore(query, item.subject, item.fromAddr, item.snippet) : 1,
        }));
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref, options) {
        const item = databaseService.getInboxItemById(ref.id);
        if (!item) {
            return { uri: ref.uri, kind: 'mail', id: ref.id, exists: false, title: ref.id };
        }
        const account = databaseService.getEmailAccountById(item.accountId);
        let attachments: Array<{ filename: string; path: string; size: number; mime: string }> = [];
        try {
            const parsed = item.attachments ? JSON.parse(item.attachments) : [];
            if (Array.isArray(parsed)) attachments = parsed;
        } catch {
            /* ignore */
        }
        const attLine = attachments.length ? ` Attachments: ${attachments.map(a => `${a.filename} (${a.path})`).join(', ')}.` : '';
        return {
            uri: ref.uri,
            kind: 'mail',
            id: item.id,
            exists: true,
            title: item.subject || '(no subject)',
            subtitle: `from ${item.fromAddr || '?'} · ${account?.name || item.accountId} · ${item.status}`,
            summary: `Email received ${item.date || item.createdAt}. From: ${item.fromAddr || '?'}. To: ${item.toAddrs || '[]'}.${attLine} ${clip(item.snippet, 220)}`,
            body: options?.full ? item.bodyText || undefined : undefined,
            payload: {
                id: item.id,
                accountId: item.accountId,
                messageId: item.messageId,
                status: item.status,
                date: item.date,
                attachments,
            },
            actions: [`alma mail show ${item.id}`, `alma mail draft ${item.id} --to <addr> --subject <s> --body-file -`, `alma mail dismiss ${item.id}`],
            nav: { settingsSection: 'channels' },
        };
    },
};

// ---------------------------------------------------------------------------
// Rearview provider — 倒后镜 trail lines as referenceable objects.
// ---------------------------------------------------------------------------

const rearviewProvider: ReferenceProvider = {
    kind: 'rearview',
    async search({ query, limit = 8 }) {
        const { rearview } = await import('../rearview');
        await rearview.syncFromGo();
        const entries = rearview.readEntries(200);
        const cand = entries.map(e => ({
            uri: formatReferenceUri('rearview', e.i),
            kind: 'rearview' as const,
            id: e.i,
            title: `${e.c} ${e.m}`,
            subtitle: e.t,
            score: query ? fuzzyScore(query, e.c, e.m, e.t) : 1,
        }));
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref) {
        const { rearview } = await import('../rearview');
        await rearview.syncFromGo();
        const e = rearview.getEntryById(ref.id);
        if (!e) return { uri: ref.uri, kind: 'rearview', id: ref.id, exists: false, title: ref.id };
        const stats = rearview.status();
        return {
            uri: ref.uri,
            kind: 'rearview',
            id: e.i,
            exists: true,
            title: `${e.c} ${e.m}`,
            subtitle: `${e.t} · ledger has ${stats.count} lines`,
            summary: `倒后镜 trail: system waypoints this run passed through (closed vocabulary; no content). Final receipt ${e.m} (✓ receipt / ! explicit failure / ? no reliable receipt — do not coerce ?). The full ledger is local-only; sharing any snapshot is the user's manual decision.`,
            payload: { id: e.i, time: e.t, chain: e.c, mark: e.m },
            actions: [`alma rearview show`, `alma rearview diff ${e.i} <otherId>`, `alma rearview stats`],
            nav: e.x?.threadId ? { threadId: e.x.threadId } : undefined,
        };
    },
};

// ---------------------------------------------------------------------------
// Crystal provider — 结晶 candidates & formal objects. Content-only resolve:
// this provider exposes NO execution path by design (the user's rule that a
// formal crystal never auto-gains run/publish rights).
// ---------------------------------------------------------------------------

const crystalProvider: ReferenceProvider = {
    kind: 'crystal',
    async search({ query, limit = 8 }, ctx) {
        const rows = databaseService.crystalList().filter(c => c.stage === 'formal' || c.stage === 'candidate');
        const lang = pickerLang(ctx.language);
        const cand = rows.map(c => ({
            uri: formatReferenceUri('crystal', c.id),
            kind: 'crystal' as const,
            id: c.id,
            title: c.name,
            subtitle: crystalSubtitle(lang, c),
            score: query ? fuzzyScore(query, c.name, c.type ?? '', c.stage) : c.stage === 'formal' ? 1 : 0.8,
        }));
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref) {
        const c = databaseService.crystalGet(ref.id);
        if (!c) return { uri: ref.uri, kind: 'crystal', id: ref.id, exists: false, title: ref.id };
        const materials = databaseService.crystalListMaterials(c.id);
        const checklist = JSON.parse(c.checklist || '{}') as Record<string, { value?: string }>;
        const filled = Object.entries(checklist)
            .filter(([, v]) => v?.value)
            .map(([k, v]) => `${k}: ${v.value}`)
            .join('\n');
        const stageLabel =
            c.stage === 'formal' ? 'formal @-object' : c.origin === 'seed' ? 'seed (user-planted candidate)' : 'nucleus (passively condensed candidate)';
        return {
            uri: ref.uri,
            kind: 'crystal',
            id: c.id,
            exists: true,
            title: c.name,
            subtitle: `${stageLabel}${c.type ? ` · ${c.type}` : ''} · ${materials.length} materials`,
            summary: [
                `结晶 ${c.stage === 'formal' ? '(正式)' : '(候选)'}: "${c.name}"${c.type ? ` — type ${c.type}` : ''}.`,
                filled ? `Checklist:\n${clip(filled, 900)}` : 'Checklist not filled yet.',
                'Content-only object: it can be referenced and given materials, but it is NOT executable and cannot act as a rule/Skill. Only the user can approve its crystallization or any later promotion.',
            ].join('\n'),
            payload: { origin: c.origin, stage: c.stage, type: c.type, dormant: !!c.dormant, materials: materials.length },
            actions: [],
            nav: undefined,
        };
    },
};

// 记录束 — pointer-only sets of turn cards. Lightweight on purpose: resolving
// one walks its anchors and previews them, but the bundle stores no content.
const bundleProvider: ReferenceProvider = {
    kind: 'bundle',
    async search({ query, limit = 8 }, ctx) {
        const rows = databaseService.crystalListBundles(ctx.threadId ?? undefined);
        const all = rows.length ? rows : databaseService.crystalListBundles();
        const cand = all.map(b => {
            const anchors = JSON.parse(b.anchor_ids) as string[];
            return {
                uri: formatReferenceUri('bundle', b.id),
                kind: 'bundle' as const,
                id: b.id,
                title: b.name || `${anchors.length} turns`,
                subtitle: `${anchors.length} turns · ${b.created_at.slice(0, 10)}`,
                score: query ? fuzzyScore(query, b.name ?? '', b.id) : 1,
            };
        });
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref) {
        const b = databaseService.crystalGetBundle(ref.id);
        if (!b) return { uri: ref.uri, kind: 'bundle', id: ref.id, exists: false, title: ref.id };
        const anchors = JSON.parse(b.anchor_ids) as string[];
        const previews: string[] = [];
        for (const anchorId of anchors.slice(0, 20)) {
            const msg = databaseService.getMessageById(anchorId);
            // One block per preview line: a bundle is evidence for crystallization,
            // and a preview that splices two blocks is a fact nobody stated.
            if (msg) previews.push(`- ${clip(excerptBlockText(msg), 120)}`);
        }
        return {
            uri: ref.uri,
            kind: 'bundle',
            id: b.id,
            exists: true,
            title: b.name || `记录束 (${anchors.length} turns)`,
            subtitle: `${anchors.length} turns · thread ${b.thread_id.slice(0, 8)}`,
            summary: [
                `记录束: pointers to ${anchors.length} turn cards the user picked${b.name ? ` as "${b.name}"` : ''}. Nothing is copied — these are references to the live turns.`,
                previews.length ? previews.join('\n') : '(turns unavailable)',
            ].join('\n'),
            payload: { threadId: b.thread_id, anchorIds: anchors },
            actions: [],
            nav: { threadId: b.thread_id },
        };
    },
};

const moduleProvider: ReferenceProvider = {
    kind: 'module',
    async search({ query, limit = 8 }) {
        const cand = MODULE_CATALOG.map(m => ({
            uri: formatReferenceUri('module', m.id),
            kind: 'module' as const,
            id: m.id,
            title: m.title,
            subtitle: m.actions[0],
            score: query ? fuzzyScore(query, m.title, m.keywords, m.description) : 1,
        }));
        if (!query) return cand.slice(0, limit);
        return rankCandidates(cand, limit);
    },
    async resolve(ref) {
        const m = MODULE_CATALOG.find(x => x.id === ref.id);
        if (!m) return null;
        return {
            uri: ref.uri,
            kind: 'module',
            id: m.id,
            exists: true,
            title: m.title,
            subtitle: m.objectKind ? `manages ${m.objectKind} objects` : undefined,
            summary: `${m.description}${m.objectKind ? ` Individual ${m.objectKind} objects are @-able themselves (\`alma ref search --kind ${m.objectKind}\`).` : ''}`,
            payload: { id: m.id, objectKind: m.objectKind ?? null, actions: m.actions },
            actions: m.actions,
            nav: m.settingsSection ? { settingsSection: m.settingsSection } : undefined,
        };
    },
};

// ---------------------------------------------------------------------------

let registered = false;
export function registerBuiltinReferenceProviders(): void {
    if (registered) return;
    registered = true;
    for (const p of [
        dateProvider,
        threadProvider,
        messageProvider,
        snippetProvider,
        fileProvider,
        projectProvider,
        hostProvider,
        skillProvider,
        agentProvider,
        missionProvider,
        planProvider,
        promptProvider,
        mcpProvider,
        modelProvider,
        memoryProvider,
        artifactProvider,
        toolProvider,
        taskProvider,
        providerProvider,
        cronProvider,
        moduleProvider,
        mailProvider,
        rearviewProvider,
        crystalProvider,
        bundleProvider,
    ]) {
        registerReferenceProvider(p);
    }
}

/** Create a snippet object from a message selection. Returns its URI. */
export function createSnippetReference(input: { threadId: string; messageId?: string | null; text: string; title?: string | null }): {
    uri: string;
    id: string;
    row: ReferenceSnippetRow;
} {
    const text = input.text.replace(/\r\n/g, '\n').trim();
    if (!text) throw new Error('Snippet text is empty');
    if (text.length > 20000) throw new Error('Snippet text too long (max 20000 chars)');
    let slotId: string | null = null;
    if (input.messageId) {
        const msg = databaseService.getMessageById(input.messageId);
        slotId = msg ? msg.slotId || msg.id : null;
    }
    const id = `snip-${crypto.randomBytes(6).toString('hex')}`;
    const row = databaseService.createReferenceSnippet({
        id,
        threadId: input.threadId,
        messageId: input.messageId ?? null,
        slotId,
        text,
        textHash: sha1(text),
        title: normalizeSnippetTitle(input.title),
    });
    return { uri: formatReferenceUri('snippet', id), id, row };
}

const MAX_SNIPPET_TITLE_CHARS = 80;

export function normalizeSnippetTitle(value?: string | null): string | null {
    if (value == null) return null;
    const title = value.replace(/\s+/g, ' ').trim();
    if (!title) return null;
    if (title.length > MAX_SNIPPET_TITLE_CHARS) {
        throw new Error(`Snippet name too long (max ${MAX_SNIPPET_TITLE_CHARS} chars)`);
    }
    return title;
}

/** Rename a snippet without changing its stable URI or original body. */
export function renameSnippetReference(id: string, title?: string | null): { uri: string; id: string; title: string | null } {
    const normalized = normalizeSnippetTitle(title);
    const row = databaseService.updateReferenceSnippetTitle(id, normalized);
    if (!row) throw new Error('Snippet not found');
    return { uri: formatReferenceUri('snippet', id), id, title: row.title };
}

/** Sanity helper used by tests: make sure a path lives under a workspace. */
export async function fileExistsLocally(absPath: string): Promise<boolean> {
    try {
        await fs.access(absPath);
        return true;
    } catch {
        return false;
    }
}
