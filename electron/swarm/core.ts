/**
 * The swarm's rules with no I/O (docs/swarm.md): who a post is addressed
 * to, a member's state from its herdr pane, the board's edges, and when the
 * monitor calls a stall. swarm.ts holds the files and herdr.
 */

export const COORDINATOR = 'coordinator';
/** The person, posting from the swarm panel; agents reach them with @you. */
export const YOU = 'you';
/** The stall monitor's posts. */
export const MONITOR = 'monitor';
export const ALL = 'all';
export const MAIN = 'main';

/** herdr's agent names, and so ours: a member's name is also its herdr agent name prefix. */
export const NAME_RE = /^[a-z][a-z0-9_-]{0,23}$/;
const RESERVED = new Set([COORDINATOR, YOU, MONITOR, ALL, 'everyone', 'swarm', 'user', 'me']);

export type MemberState = 'starting' | 'working' | 'waiting' | 'blocked' | 'stopped' | 'killed';

export interface Member {
    name: string;
    role: 'coordinator' | 'worker';
    paneId: string;
    agent: string;
    model?: string;
    /** Who added it: its helpers are its own to kill or move to another model. */
    parent?: string;
    /** `name` of a numbered group (api for api-1, api-2): @api calls them all. */
    group?: string;
    channels: string[];
    killed?: boolean;
    /** It posted `[done]`: its piece is finished. */
    done?: boolean;
    /** The seq of its brief post. */
    brief?: number;
    /** The newest post delivered to it (or written by it). */
    lastReadSeq: number;
    /** The seq it was last woken for: a turn that ends with no post since is nudged once. */
    wokeAt?: number;
    nudgedAt?: number;
    /** Its first message, when its chat opened on a trust screen and could not take it yet. */
    intro?: string;
    /** Its own working copy (add --workspace share|branch), when it has one. */
    workdir?: string;
    joinedAt: string;
}

export interface Post {
    seq: number;
    agent: string;
    text: string;
    time: string;
    channel?: string;
    /** Resolved recipients (member names), for the doorbell and the graph. */
    to: string[];
    /** Called @all. */
    all?: boolean;
    kind?: 'brief' | 'done' | 'stall' | 'nudge' | 'system';
}

export interface Channel {
    name: string;
    archived?: boolean;
    createdBy?: string;
}

export interface SwarmPlan {
    goal?: { title?: string; line?: string };
    tasks?: Record<string, string>;
    threads?: { id?: string; title?: string; goal?: string; tasks?: string[] }[];
}

export interface Monitor {
    alerts: number;
    lastAlertAt?: number;
    /** When everyone was last seen waiting with nothing to deliver; unset while anyone works. */
    quietSince?: number;
}

export interface SwarmState {
    id: string;
    title: string;
    createdAt: string;
    updatedAt: string;
    workspaceId: string;
    cwd?: string | null;
    members: Record<string, Member>;
    channels: Channel[];
    done?: { seq: number; at: string; summary: string };
    monitor: Monitor;
    nextSeq: number;
}

/** One `@word` at a word start: `@name`, `@all`, `@#channel`. A trailing `-`/`_` is punctuation. */
const MENTION_RE = /(^|[^A-Za-z0-9_@#./-])@(#?)([A-Za-z][A-Za-z0-9_-]*)/g;

export interface Mentions {
    names: string[];
    channels: string[];
    all: boolean;
}

export function parseMentions(text: string): Mentions {
    const names: string[] = [];
    const channels: string[] = [];
    let all = false;
    for (const m of text.matchAll(MENTION_RE)) {
        const word = m[3].toLowerCase().replace(/[-_]+$/, '');
        if (!word) continue;
        if (m[2]) {
            if (!channels.includes(word)) channels.push(word);
        } else if (word === ALL || word === 'everyone') all = true;
        else if (!names.includes(word)) names.push(word);
    }
    return { names, channels, all };
}

/** `#12` references in a post. */
export function parseRefs(text: string): number[] {
    const out: number[] = [];
    for (const m of text.matchAll(/(^|[^A-Za-z0-9_&#])#(\d{1,6})\b/g)) {
        const n = Number(m[2]);
        if (!out.includes(n)) out.push(n);
    }
    return out;
}

/** Whether a post reports its writer finished: `[done]`, after any leading @mentions. */
export function isDonePost(text: string): boolean {
    return /^\s*(?:@#?[A-Za-z][\w-]*[\s,:]*)*\[done\]/i.test(text);
}

/** A coordinator's final post: `[done]` with nobody named before it. */
export function isSwarmDone(text: string): boolean {
    return /^\s*\[done\]/i.test(text);
}

/** The members a post rings: named ones, their groups, @all, and the channels called. */
export function recipients(s: SwarmState, from: string, m: Mentions): string[] {
    const out = new Set<string>();
    const live = Object.values(s.members).filter(x => !x.killed);
    for (const n of m.names) {
        if (n === YOU) {
            out.add(YOU);
            continue;
        }
        const direct = s.members[n];
        if (direct && !direct.killed) out.add(n);
        for (const x of live) if (x.group === n) out.add(x.name);
    }
    for (const c of m.channels) for (const x of live) if (x.channels.includes(c)) out.add(x.name);
    if (m.all) for (const x of live) out.add(x.name);
    out.delete(from);
    return [...out];
}

export function validName(name: string): string | null {
    if (!NAME_RE.test(name)) return 'a name is lowercase letters, digits, - and _, starting with a letter (at most 24)';
    if (RESERVED.has(name)) return `"${name}" is reserved`;
    if (/-\d+$/.test(name)) return 'a name ending in -<number> belongs to a numbered group; use --n';
    return null;
}

/** A member's state from its pane in herdr's snapshot (null: herdr offline, so unknown → waiting/starting as stored). */
export function memberState(
    m: Member,
    pane: { agent?: string | null; agent_status?: string | null } | undefined | null,
    herdrOnline: boolean,
    startedRecently: boolean
): MemberState {
    if (m.killed) return 'killed';
    if (!herdrOnline) return 'waiting';
    if (!pane) return startedRecently ? 'starting' : 'stopped';
    if (!pane.agent) return startedRecently ? 'starting' : 'stopped';
    switch (pane.agent_status) {
        case 'working':
            return 'working';
        case 'blocked':
            return 'blocked';
        case 'idle':
        case 'done':
            return 'waiting';
        default:
            return startedRecently ? 'starting' : 'waiting';
    }
}

/** Posts a member has not been handed yet that ring it. */
export function pendingFor(m: Member, posts: Post[]): Post[] {
    return posts.filter(p => p.seq > m.lastReadSeq && p.agent !== m.name && p.to.includes(m.name));
}

export interface Edge {
    from: string;
    to: string;
    count: number;
    last: number;
}

/** Who wrote to whom, weighted by posts (a post to @all counts once per member it rang). */
export function edges(posts: Post[]): Edge[] {
    const map = new Map<string, Edge>();
    for (const p of posts) {
        for (const to of p.to) {
            const k = `${p.agent}\u0000${to}`;
            const e = map.get(k) ?? { from: p.agent, to, count: 0, last: 0 };
            e.count++;
            e.last = p.seq;
            map.set(k, e);
        }
    }
    return [...map.values()];
}

export const STALL_MS = 3 * 60_000;
export const STALL_REPEAT_MS = 10 * 60_000;
export const STALL_MAX = 3;

export interface StallInput {
    states: Record<string, MemberState>;
    pending: Record<string, number>;
    now: number;
    monitor: Monitor;
    done: boolean;
}

/**
 * Decides one monitor tick: the quiet clock and whether to alert. A swarm
 * stalls when nobody works or starts, nothing waits to be delivered, and
 * that has held STALL_MS; one alert per STALL_REPEAT_MS, STALL_MAX in all
 * until someone works again.
 */
export function stallTick(i: StallInput): { monitor: Monitor; alert: boolean } {
    const m = { ...i.monitor };
    const live = Object.entries(i.states).filter(([, st]) => st !== 'killed' && st !== 'stopped');
    const working = live.some(([, st]) => st === 'working' || st === 'starting');
    // A post on its way is not quiet, but only work resets the alert count:
    // the monitor's own alert waits to be delivered too.
    const delivering = live.some(([n, st]) => st === 'waiting' && (i.pending[n] ?? 0) > 0);
    if (i.done || live.length === 0) return { monitor: { ...m, quietSince: undefined }, alert: false };
    if (working) return { monitor: { alerts: 0, lastAlertAt: m.lastAlertAt, quietSince: undefined }, alert: false };
    if (delivering) return { monitor: { ...m, quietSince: undefined }, alert: false };
    if (m.quietSince === undefined) return { monitor: { ...m, quietSince: i.now }, alert: false };
    if (i.now - m.quietSince < STALL_MS) return { monitor: m, alert: false };
    if (m.alerts >= STALL_MAX) return { monitor: m, alert: false };
    if (m.lastAlertAt !== undefined && i.now - m.lastAlertAt < STALL_REPEAT_MS) return { monitor: m, alert: false };
    return { monitor: { ...m, alerts: m.alerts + 1, lastAlertAt: i.now }, alert: true };
}

const clipLine = (s: string, n: number) => {
    const one = s.replace(/\s+/g, ' ').trim();
    return one.length > n ? `${one.slice(0, n - 1)}…` : one;
};

/** How a post reads in a delivered message or `astra-app swarm read`. */
export function postLine(p: Post, max = 4000): string {
    const to = p.all ? ' → @all' : p.to.length ? ` → ${p.to.map(t => '@' + t).join(' ')}` : '';
    const ch = p.channel && p.channel !== MAIN ? ` [#${p.channel}]` : '';
    const body = p.text.length > max ? `${p.text.slice(0, max - 1)}…` : p.text;
    return `#${p.seq} ${p.agent}${to}${ch}: ${body}`;
}

export function stallText(s: SwarmState, states: Record<string, MemberState>, posts: Post[]): string {
    const waiting = Object.entries(states)
        .filter(([n, st]) => n !== COORDINATOR && (st === 'waiting' || st === 'blocked'))
        .map(([n, st]) => (st === 'blocked' ? `${n} (waiting on the user)` : n));
    const recent = posts.slice(-3).map(p => `#${p.seq}`);
    const open = Object.values(s.members)
        .filter(m => m.role === 'worker' && !m.killed && !m.done)
        .map(m => m.name);
    return (
        `@${COORDINATOR} [stall] Nobody has worked for ${Math.round(STALL_MS / 60_000)} minutes. ` +
        (waiting.length ? `Waiting: ${waiting.join(', ')}. ` : '') +
        (open.length ? `Not done yet: ${open.join(', ')}. ` : '') +
        (recent.length ? `Last posts: ${recent.join(' ')}. ` : '') +
        `Ping who should go on, or post "[done] <summary>" if the job is finished.`
    );
}

/** The message that wakes a member with what it was handed. */
export function wakeText(m: Member, posts: Post[], title: string): string {
    const lines = posts.map(p => postLine(p, 3000));
    return (
        `[swarm "${clipLine(title, 60)}"] New on the board for @${m.name}:\n\n${lines.join('\n\n')}\n\n` +
        `Answer with \`astra-app swarm post "@<name> …"\`; \`astra-app swarm read\` shows the whole board.`
    );
}

export function nudgeText(m: Member, parent: string): string {
    return (
        `[swarm] @${m.name}, your turn ended with nothing on the board, so nobody knows what you found. ` +
        `Post your result or your question now: \`astra-app swarm post "@${parent} [done] <result>"\` when your piece is finished, ` +
        `or \`astra-app swarm post "@${parent} <question>"\`.`
    );
}

/** A worker's first message: who it is, the board's rules, and its brief. */
export function workerPrompt(s: SwarmState, m: Member, briefSeq: number, brief: string, adder: string): string {
    const others = Object.values(s.members)
        .filter(x => !x.killed && x.name !== m.name)
        .map(x => `@${x.name}`)
        .join(' ');
    return `You are @${m.name}, a member of the swarm "${s.title}". @${adder} added you; the swarm's board is shared by: ${others || '@' + adder}.

Your brief (#${briefSeq}, from @${adder}) — it is everything you get, so read it closely:

${brief}

How the swarm works (the \`swarm\` skill has the details):
- Do the work in this folder yourself, with your own tools. The board is only for talking.
- \`astra-app swarm post "@<name> <text>"\` writes to the board; @name wakes that member, @all every member (only for rules and decisions everyone needs). Refer to earlier posts as #<seq>.
- When your piece is finished, post the result: \`astra-app swarm post "@${adder} [done] <what you did, where it is, what is left>"\`, then end your turn.
- Ending your turn parks you; a post that names you wakes you with it. Never loop on \`astra-app swarm read\` waiting for replies.
- No greetings, acks or status chatter: post results, questions and decisions, short.
- When your work splits, add helpers of your own: \`astra-app swarm add <name> --brief "<self-contained brief>"\`.`;
}
