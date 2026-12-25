/**
 * Project suggestions — the 项目 line of the brief pipeline.
 *
 * A user's scattered chats become a project only if somebody notices they
 * have started circling the same thing. This module is that noticing, and
 * nothing more: it produces a DRAFT the user judges, argues with, and
 * confirms. It never creates a project on its own.
 *
 *   brief updated → deterministic prefilter (shared concrete objects)
 *                 → dispersion gate (≥N threads, spread over ≥M days)
 *                 → ONE small-model binary verdict: "is this one thing?"
 *                 → a draft card the user can talk back to
 *
 * The gate order is the point. Counting is cheap and dumb, so it goes first
 * and only ever *reduces* work; the model is asked a single yes/no question
 * about material that already cleared a structural bar. A shared keyword is
 * not a shared goal — that judgement is the model's only job here, and even
 * its "yes" is a proposal, not a write.
 *
 * Two things this deliberately does NOT do:
 * - 关联项目 ≠ 迁移工作目录. Accepting a suggestion sets `workspaceId` on the
 *   member threads and creates the project folder if it is missing. It never
 *   moves, copies or rewrites a single file, and never touches worktrees.
 * - It does not nag. Every proposal records the exact evidence set it was
 *   computed from; a dismissed or rejected set is never proposed again until
 *   that set actually grows.
 */
import { randomUUID } from 'crypto';
import fs from 'fs';
import path from 'path';

import { databaseService, type ProjectSuggestionRow } from '../database-sqlite';
import type { ProjectCard } from '../projectCard';
import { parseBrief, type ThreadBrief } from './summarizer';
import { getThreadBriefConfig, type Broadcast, type ThreadBriefConfig } from './service';

// ---------------------------------------------------------------------------
// The draft the user judges
// ---------------------------------------------------------------------------

export interface DraftThread {
    id: string;
    title: string;
    /** One line of why this thread is in the draft — the user's cross-check. */
    topic: string;
}

export interface ProjectDraft {
    /** Prefilled project name. */
    name: string;
    /** The AI's understanding of what this matter IS. */
    brief: string;
    /** Where it currently stands. */
    focus: string;
    /** The threads it was drawn from. */
    threads: DraftThread[];
    /** What has already been settled across those threads. */
    conclusions: string[];
    /** Default save location — a suggestion, the user picks. */
    location: string;
    /** Only for kind 'link'. */
    workspaceName?: string;
    /** Revision trail, so the card shows the user their own corrections landed. */
    revisions?: Array<{ at: string; feedback: string }>;
}

export interface ProjectSuggestion {
    id: string;
    kind: 'create' | 'link';
    workspaceId: string | null;
    threadIds: string[];
    draft: ProjectDraft;
    reason: string;
    status: 'open' | 'dismissed' | 'rejected' | 'accepted';
    createdAt: string;
    updatedAt: string;
}

export function rowToSuggestion(row: ProjectSuggestionRow): ProjectSuggestion {
    let threadIds: string[] = [];
    let draft: ProjectDraft = { name: '', brief: '', focus: '', threads: [], conclusions: [], location: '' };
    try {
        threadIds = JSON.parse(row.thread_ids) as string[];
    } catch {
        /* corrupt row: an empty draft is still safe to render */
    }
    try {
        draft = JSON.parse(row.draft) as ProjectDraft;
    } catch {
        /* ditto */
    }
    return {
        id: row.id,
        kind: row.kind === 'link' ? 'link' : 'create',
        workspaceId: row.workspace_id,
        threadIds,
        draft,
        reason: row.reason,
        status: row.status as ProjectSuggestion['status'],
        createdAt: row.created_at,
        updatedAt: row.updated_at,
    };
}

function persist(s: ProjectSuggestion, signature: string): void {
    databaseService.putProjectSuggestion({
        id: s.id,
        kind: s.kind,
        workspace_id: s.workspaceId,
        thread_ids: JSON.stringify(s.threadIds),
        draft: JSON.stringify(s.draft),
        reason: s.reason,
        status: s.status,
        signature,
        created_at: s.createdAt,
        updated_at: s.updatedAt,
    });
}

/** The evidence a proposal rests on. Same evidence → same answer → stay quiet. */
function signatureOf(kind: 'create' | 'link', threadIds: string[], workspaceId?: string | null): string {
    if (kind === 'link') return `link:${workspaceId}:${threadIds[0]}`;
    return `create:${[...threadIds].sort().join(',')}`;
}

// ---------------------------------------------------------------------------
// Deterministic prefilter
// ---------------------------------------------------------------------------

/**
 * Normalize one concrete object into a comparison token. Deliberately blunt:
 * this only decides what is worth *looking* at, never what is the same thing.
 */
function tokenize(object: string): string {
    return object
        .normalize('NFKC')
        .toLowerCase()
        .replace(/[\s_/\\.,:;!?'"()[\]{}<>·、，。！？：；「」『』（）]+/g, '')
        .trim();
}

/** Tokens too short or too generic to mean anything are not evidence. */
const STOP_TOKENS = new Set(['code', 'app', 'ui', 'api', 'bug', 'test', 'file', 'project', '项目', '代码', '问题', '功能', '文件']);

function objectTokens(brief: ThreadBrief): Set<string> {
    const out = new Set<string>();
    for (const obj of brief.objects) {
        const t = tokenize(obj);
        if (t.length < 2 || STOP_TOKENS.has(t)) continue;
        out.add(t);
    }
    return out;
}

interface Candidate {
    threadId: string;
    title: string;
    brief: ThreadBrief;
    tokens: Set<string>;
    day: string;
}

/**
 * Is this thread already filed under a project?
 *
 * Every thread gets an auto-provisioned SESSION workspace on its first turn
 * (~/Documents/Astra/<date>/<slug>) — that is a scratch directory the app chose,
 * not a decision the user made. Treating it as "already filed" would have made
 * the whole 项目 line dead code, because no thread in normal use is ever
 * workspace-less. Only a real project — or a worktree of one — counts.
 */
function isFiledUnderProject(workspaceId: string | null | undefined): boolean {
    if (!workspaceId) return false;
    const ws = databaseService.getWorkspaceById(workspaceId);
    if (!ws) return false;
    return !ws.isSession && !ws.isTemporary;
}

function loadCandidates(): Candidate[] {
    const out: Candidate[] = [];
    for (const row of databaseService.listThreadBriefs(500)) {
        const thread = databaseService.getThreadById(row.thread_id);
        // Only threads that do not already belong to a project. A thread the
        // user has filed is not evidence that a project is forming.
        if (!thread || thread.isIncognito || isFiledUnderProject(thread.workspaceId)) continue;
        const brief = parseBrief(row.brief);
        if (!brief) continue;
        const tokens = objectTokens(brief);
        if (!tokens.size) continue;
        out.push({ threadId: thread.id, title: thread.title, brief, tokens, day: thread.createdAt.slice(0, 10) });
    }
    return out;
}

/**
 * The largest set of threads sharing one concrete object with `seed`, when it
 * clears both bars: enough distinct threads, spread over enough distinct days.
 *
 * Recurrence over time is what separates "a thing I keep coming back to" from
 * "one afternoon I said the same word a lot" — which is why the day spread is
 * a gate and not a tiebreak.
 */
function findCluster(seed: Candidate, pool: Candidate[], config: ThreadBriefConfig): Candidate[] | null {
    let best: Candidate[] | null = null;
    for (const token of seed.tokens) {
        const members = [seed, ...pool.filter(c => c.threadId !== seed.threadId && c.tokens.has(token))];
        if (members.length < config.cluster.threads) continue;
        const days = new Set(members.map(m => m.day));
        if (days.size < config.cluster.spread) continue;
        if (!best || members.length > best.length) best = members;
    }
    return best;
}

// ---------------------------------------------------------------------------
// The single model call
// ---------------------------------------------------------------------------

const CREATE_SYSTEM = [
    'You are given several separate conversations a user had with an AI assistant. Decide ONE thing: are they the same concrete undertaking — one goal or problem the user keeps pushing forward — or merely related topics?',
    '',
    'Return ONLY a JSON object, no prose, no code fence:',
    '{"sameThing": true|false, "members": [1,2,...], "name": "...", "brief": "...", "focus": "...", "reason": "..."}',
    '',
    'sameThing is false — and that is the common, correct answer — when the conversations merely share a subject area, a tool, a technology or a vocabulary. Shared words are not a shared goal. Two conversations that both mention the same system but pursue unrelated ends are NOT one project.',
    'sameThing is true only when a reader would say "these are all part of the same effort", and that effort is concrete enough to name.',
    '',
    'members: the 1-based numbers of the conversations that actually belong to that effort. Leave out the ones that only looked related. If fewer than three remain, prefer sameThing:false.',
    'name: a short project name, in the language the user writes in. No generic labels.',
    'brief: what this project IS, two or three sentences, specific about the goal.',
    'focus: where the work currently stands, one line, based on the most recent conversation.',
    'reason: one line the user will read, saying what these conversations have in common. Be concrete; name the shared goal, not the shared keyword.',
].join('\n');

const LINK_SYSTEM = [
    'You are given a description of an existing project, and one conversation the user had with an AI assistant. Decide ONE thing: is this conversation part of that project?',
    '',
    'Return ONLY a JSON object, no prose, no code fence:',
    '{"belongs": true|false, "reason": "..."}',
    '',
    "belongs is false when the conversation merely mentions the same system, tool or vocabulary. Shared words are not shared work. Say true only when the conversation is plainly a piece of that project's effort.",
    'reason: one line the user will read, naming the concrete overlap.',
].join('\n');

function renderCandidate(c: Candidate, index: number): string {
    const b = c.brief;
    const lines = [`### Conversation ${index}: ${c.title}`, `date: ${c.day}`, `topic: ${b.topic}`];
    if (b.goal) lines.push(`goal: ${b.goal}`);
    if (b.objects.length) lines.push(`things named: ${b.objects.join(', ')}`);
    if (b.conclusions.length) lines.push(`settled:\n${b.conclusions.map(x => `- ${x}`).join('\n')}`);
    return lines.join('\n');
}

function parseJsonObject(raw: string | null): Record<string, unknown> | null {
    if (!raw) return null;
    const match = raw.replace(/^```(?:json)?\s*|\s*```$/g, '').match(/\{[\s\S]*\}/);
    if (!match) return null;
    try {
        return JSON.parse(match[0]) as Record<string, unknown>;
    } catch {
        return null;
    }
}

const str = (v: unknown, max = 2000): string => (typeof v === 'string' ? v.trim().slice(0, max) : '');

// ---------------------------------------------------------------------------
// Default save location
// ---------------------------------------------------------------------------

/**
 * Where a confirmed project would live by default. Same root as the
 * per-session workspaces the user already has (~/Documents/Astra, or their
 * override), so a project is a sibling of the sessions rather than a new
 * place to lose files in.
 */
export function defaultProjectLocation(name: string): string {
    const root = databaseService.getWorkspaceRootPath();
    const slug = databaseService.slugifyWorkspaceName(name) || 'project';
    let candidate = path.join(root, slug);
    let n = 2;
    while (fs.existsSync(candidate) && n < 50) {
        candidate = path.join(root, `${slug}-${n}`);
        n++;
    }
    return candidate;
}

// ---------------------------------------------------------------------------
// Evaluation — called after every brief update
// ---------------------------------------------------------------------------

type Generate = (system: string, prompt: string) => Promise<string | null>;

let generate: Generate | null = null;

export function initProjectSuggestionClerk(fn: Generate): void {
    generate = fn;
}

/** Has this exact evidence already been answered (accepted, dismissed, rejected or pending)? */
function alreadyAnswered(signature: string): boolean {
    return !!databaseService.findProjectSuggestionBySignature(signature);
}

function recordRejection(kind: 'create' | 'link', threadIds: string[], workspaceId: string | null, reason: string): void {
    const now = new Date().toISOString();
    persist(
        {
            id: randomUUID(),
            kind,
            workspaceId,
            threadIds,
            draft: { name: '', brief: '', focus: '', threads: [], conclusions: [], location: '' },
            reason,
            status: 'rejected',
            createdAt: now,
            updatedAt: now,
        },
        signatureOf(kind, threadIds, workspaceId)
    );
}

/**
 * The 项目 line's entry point, run after a thread's brief changed.
 *
 * Tries to LINK before it tries to CREATE: if a project the user already
 * decided on fits, saying "this belongs there" is a smaller, truer ask than
 * inventing a new one.
 */
export async function evaluateProjectAffinity(threadId: string, broadcast: Broadcast): Promise<ProjectSuggestion | null> {
    const config = getThreadBriefConfig();
    if (!config.enabled || !config.projectSuggestions || !generate) return null;

    const thread = databaseService.getThreadById(threadId);
    if (!thread || thread.isIncognito || isFiledUnderProject(thread.workspaceId)) return null;
    const row = databaseService.getThreadBrief(threadId);
    const brief = row ? parseBrief(row.brief) : null;
    if (!brief) return null;
    const tokens = objectTokens(brief);
    if (!tokens.size) return null;

    const self: Candidate = { threadId, title: thread.title, brief, tokens, day: thread.createdAt.slice(0, 10) };

    const linked = await tryLinkToExistingProject(self, broadcast);
    if (linked) return linked;

    const pool = loadCandidates();
    const cluster = findCluster(self, pool, config);
    if (!cluster) return null;
    return tryCreateProject(cluster, config, broadcast);
}

async function tryLinkToExistingProject(self: Candidate, broadcast: Broadcast): Promise<ProjectSuggestion | null> {
    if (!generate) return null;
    const workspaces = databaseService.getAllWorkspaces();
    for (const ws of workspaces) {
        // Session scratch dirs are not projects; neither is a temp or worktree.
        if (ws.isTemporary || ws.isWorktree || ws.isSession) continue;
        let card: ProjectCard | null = null;
        try {
            card = ws.projectCard ? (JSON.parse(ws.projectCard) as ProjectCard) : null;
        } catch {
            card = null;
        }
        // Only a project the user has actually described can be matched
        // against — an unwritten card gives the model nothing to judge.
        if (!card?.brief) continue;

        // Cheap gate first: the project must name something this thread names.
        const cardTokens = new Set(
            `${ws.name} ${card.brief} ${card.focus ?? ''}`
                .split(/[\s,、，。;；]+/)
                .map(tokenize)
                .filter(t => t.length >= 2 && !STOP_TOKENS.has(t))
        );
        if (![...self.tokens].some(t => cardTokens.has(t))) continue;

        const signature = signatureOf('link', [self.threadId], ws.id);
        if (alreadyAnswered(signature)) continue;

        const prompt = [`### Project: ${ws.name}`, card.brief, card.focus ? `Currently: ${card.focus}` : '', '', renderCandidate(self, 1)]
            .filter(Boolean)
            .join('\n');
        const parsed = parseJsonObject(await generate(LINK_SYSTEM, prompt));
        if (!parsed) continue;
        const reason = str(parsed.reason, 400);
        if (parsed.belongs !== true) {
            recordRejection('link', [self.threadId], ws.id, reason);
            continue;
        }

        const now = new Date().toISOString();
        const suggestion: ProjectSuggestion = {
            id: randomUUID(),
            kind: 'link',
            workspaceId: ws.id,
            threadIds: [self.threadId],
            draft: {
                name: ws.name,
                brief: card.brief,
                focus: card.focus ?? '',
                threads: [{ id: self.threadId, title: self.title, topic: self.brief.topic }],
                conclusions: self.brief.conclusions,
                // Linking never moves files; the project keeps the path it has.
                location: ws.path,
                workspaceName: ws.name,
            },
            reason,
            status: 'open',
            createdAt: now,
            updatedAt: now,
        };
        persist(suggestion, signature);
        broadcast('project_suggestion', suggestion);
        return suggestion;
    }
    return null;
}

async function tryCreateProject(cluster: Candidate[], config: ThreadBriefConfig, broadcast: Broadcast): Promise<ProjectSuggestion | null> {
    if (!generate) return null;
    const ids = cluster.map(c => c.threadId);
    const signature = signatureOf('create', ids);
    if (alreadyAnswered(signature)) return null;

    const prompt = cluster.map((c, i) => renderCandidate(c, i + 1)).join('\n\n');
    const parsed = parseJsonObject(await generate(CREATE_SYSTEM, prompt));
    if (!parsed) return null;
    const reason = str(parsed.reason, 400);

    // The model may keep a subset — "these two are not the same thing" is a
    // verdict we asked for, so honour it and re-check the bar against what
    // actually survived.
    const members = Array.isArray(parsed.members)
        ? (parsed.members as unknown[]).map(n => cluster[Math.round(Number(n)) - 1]).filter((c): c is Candidate => !!c)
        : cluster;
    const unique = Array.from(new Map(members.map(m => [m.threadId, m])).values());
    const name = str(parsed.name, 120);

    if (parsed.sameThing !== true || unique.length < config.cluster.threads || !name) {
        recordRejection('create', ids, null, reason);
        return null;
    }
    // A surviving subset is different evidence than what we started from;
    // record the original set as answered so it is not re-asked.
    if (unique.length !== cluster.length) recordRejection('create', ids, null, reason);
    const memberIds = unique.map(c => c.threadId);
    const memberSignature = signatureOf('create', memberIds);
    if (unique.length !== cluster.length && alreadyAnswered(memberSignature)) return null;

    const conclusions: string[] = [];
    for (const c of unique) {
        for (const line of c.brief.conclusions) {
            if (conclusions.length < 12 && !conclusions.includes(line)) conclusions.push(line);
        }
    }

    const now = new Date().toISOString();
    const suggestion: ProjectSuggestion = {
        id: randomUUID(),
        kind: 'create',
        workspaceId: null,
        threadIds: memberIds,
        draft: {
            name,
            brief: str(parsed.brief, 2000),
            focus: str(parsed.focus, 500),
            threads: unique.map(c => ({ id: c.threadId, title: c.title, topic: c.brief.topic })),
            conclusions,
            location: defaultProjectLocation(name),
        },
        reason,
        status: 'open',
        createdAt: now,
        updatedAt: now,
    };
    persist(suggestion, memberSignature);
    broadcast('project_suggestion', suggestion);
    return suggestion;
}

// ---------------------------------------------------------------------------
// The user talking back to the card
// ---------------------------------------------------------------------------

const REVISE_SYSTEM = [
    "You drafted a project card from several of a user's conversations. The user is now correcting you. Apply their correction faithfully.",
    '',
    'Return ONLY a JSON object, no prose, no code fence:',
    '{"name": "...", "brief": "...", "focus": "...", "drop": [thread numbers to remove], "reason": "..."}',
    '',
    'The user is the authority on what this project is. If they say two conversations are not the same thing, drop the ones they mean. If they say the understanding is off or a goal is missing, rewrite brief and focus to match what they said — do not defend the previous wording.',
    'Keep the language the user writes in. Return the FULL revised text, not a diff.',
    'drop: 1-based numbers of conversations to remove; empty array when none.',
].join('\n');

/** Revise an open draft from the user's own words. The user never edits JSON. */
export async function reviseSuggestion(id: string, feedback: string, broadcast: Broadcast): Promise<ProjectSuggestion | null> {
    if (!generate) return null;
    const row = databaseService.getProjectSuggestion(id);
    if (!row) return null;
    const suggestion = rowToSuggestion(row);
    if (suggestion.status !== 'open') return null;

    const threads = suggestion.draft.threads;
    const prompt = [
        `### Current draft`,
        `name: ${suggestion.draft.name}`,
        `brief: ${suggestion.draft.brief}`,
        `focus: ${suggestion.draft.focus}`,
        '',
        '### Conversations in the draft',
        ...threads.map((t, i) => `${i + 1}. ${t.title} — ${t.topic}`),
        '',
        '### The user says',
        feedback.slice(0, 2000),
    ].join('\n');

    const parsed = parseJsonObject(await generate(REVISE_SYSTEM, prompt));
    if (!parsed) return null;

    const drop = new Set(
        (Array.isArray(parsed.drop) ? (parsed.drop as unknown[]) : []).map(n => Math.round(Number(n)) - 1).filter(i => i >= 0 && i < threads.length)
    );
    const keptThreads = threads.filter((_, i) => !drop.has(i));
    const kept = keptThreads.length ? keptThreads : threads;

    // A redraft that changes nothing is a failed redraft, not a quiet no-op:
    // recording the feedback while leaving the card untouched would read as
    // "Alma ignored what I said". Say it did not work and keep the card as-is.
    const changed =
        kept.length !== threads.length ||
        (str(parsed.name, 120) && str(parsed.name, 120) !== suggestion.draft.name) ||
        (str(parsed.brief, 2000) && str(parsed.brief, 2000) !== suggestion.draft.brief) ||
        (str(parsed.focus, 500) && str(parsed.focus, 500) !== suggestion.draft.focus);
    if (!changed) return null;

    const draft: ProjectDraft = {
        ...suggestion.draft,
        name: str(parsed.name, 120) || suggestion.draft.name,
        brief: str(parsed.brief, 2000) || suggestion.draft.brief,
        focus: str(parsed.focus, 500) || suggestion.draft.focus,
        threads: kept,
        revisions: [...(suggestion.draft.revisions ?? []), { at: new Date().toISOString(), feedback: feedback.slice(0, 500) }].slice(-10),
    };
    if (suggestion.kind === 'create' && draft.name !== suggestion.draft.name) {
        draft.location = defaultProjectLocation(draft.name);
    }

    const revised: ProjectSuggestion = {
        ...suggestion,
        threadIds: kept.map(t => t.id),
        draft,
        reason: str(parsed.reason, 400) || suggestion.reason,
        updatedAt: new Date().toISOString(),
    };
    // Keep the original signature: this is the same evidence, re-understood.
    persist(revised, row.signature);
    broadcast('project_suggestion_updated', revised);
    return revised;
}

/**
 * Dismiss a suggestion. An accepted one already became a workspace; turning it
 * back into "dismissed" would leave the workspace link behind a status that
 * says it was never taken, so that answers 'accepted' and changes nothing.
 */
export function dismissSuggestion(id: string, broadcast: Broadcast): ProjectSuggestion | null | 'accepted' {
    const row = databaseService.getProjectSuggestion(id);
    if (!row) return null;
    if (row.status === 'accepted') return 'accepted';
    const suggestion = { ...rowToSuggestion(row), status: 'dismissed' as const, updatedAt: new Date().toISOString() };
    persist(suggestion, row.signature);
    broadcast('project_suggestion_updated', suggestion);
    return suggestion;
}

export interface AcceptInput {
    name?: string;
    location?: string;
    brief?: string;
    focus?: string;
    threadIds?: string[];
}

export interface AcceptResult {
    workspaceId: string;
    linkedThreadIds: string[];
}

/**
 * Confirm a draft.
 *
 * 关联项目 ≠ 迁移工作目录: this sets `workspaceId` on the member threads and,
 * for a new project, creates the folder the user chose. It does not move,
 * copy or rewrite any file, and it never goes near the worktree path — so
 * confirming a suggestion can never leave the user wondering where their
 * files went.
 */
export function acceptSuggestion(id: string, input: AcceptInput, broadcast: Broadcast): AcceptResult | null {
    const row = databaseService.getProjectSuggestion(id);
    if (!row) return null;
    const suggestion = rowToSuggestion(row);
    if (suggestion.status === 'accepted') return null;

    const threadIds = (input.threadIds?.length ? input.threadIds : suggestion.threadIds).filter(tid => !!databaseService.getThreadById(tid));
    if (!threadIds.length) return null;

    let workspaceId = suggestion.workspaceId;
    const name = str(input.name, 120) || suggestion.draft.name;
    const brief = str(input.brief, 2000) || suggestion.draft.brief;
    const focus = str(input.focus, 500) || suggestion.draft.focus;

    if (!workspaceId) {
        const location = str(input.location, 1000) || suggestion.draft.location;
        if (!location) return null;
        try {
            fs.mkdirSync(location, { recursive: true });
        } catch (err) {
            throw new Error(`could not create project folder: ${err instanceof Error ? err.message : String(err)}`);
        }
        const existing = databaseService.getAllWorkspaces({ includeHiddenTemporary: true, includeWorktrees: true }).find(w => w.path === location);
        workspaceId = existing ? existing.id : databaseService.createWorkspace({ path: location, name }).id;
    }

    // The card is written CONFIRMED, because a human just confirmed it. This
    // is the one place in the project-card discipline where that is true of a
    // machine-drafted card: the user read this text and said yes to it.
    const now = new Date().toISOString();
    const card: ProjectCard = { brief, focus, resume: [], updatedAt: now, confirmedAt: now };
    databaseService.updateWorkspace(workspaceId, { projectCard: JSON.stringify(card), name } as never);

    for (const tid of threadIds) {
        databaseService.updateThread(tid, { workspaceId } as never, { skipUpdatedAt: true });
        const updated = databaseService.getThreadById(tid);
        if (updated) broadcast('thread_updated', updated);
    }

    persist({ ...suggestion, status: 'accepted', workspaceId, threadIds, updatedAt: now }, row.signature);
    broadcast('project_suggestion_updated', { ...suggestion, status: 'accepted', workspaceId, threadIds, updatedAt: now });
    broadcast('workspaces_updated', {});
    return { workspaceId, linkedThreadIds: threadIds };
}

export function listOpenSuggestions(): ProjectSuggestion[] {
    return databaseService.listProjectSuggestions('open').map(rowToSuggestion);
}
