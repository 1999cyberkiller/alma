/**
 * Built-in Task subagent types and file-based custom subagent definitions
 * (`.alma/agents/*.md`, `.claude/agents/*.md`, `~/.config/astra-app/agents/*.md`,
 * `~/.claude/agents/*.md`, and enabled Claude Code plugins' `agents/*.md`).
 *
 * Mirrored in Go by `server-go/internal/fileagents` so Alma's `@` reference
 * picker, `<referenced_objects>` resolver, `Task` input resolution, and
 * subagent prompt builder agree byte for byte between Node and Go.
 */
import fs from 'fs';
import os from 'os';
import path from 'path';
import type { ManagedAgentExecutionMode } from '../../shared/lib/managedAgents';
import { claudePlugins, describeCommand } from '../herdr/commands';

export interface BuiltinSubagentDef {
    id: ManagedAgentExecutionMode;
    label: string;
    description: string;
}

/**
 * Alma's built-in `Task` `subagent_type` lanes, in picker order.
 * Keep in sync with `server-go/internal/fileagents/fileagents.go`.
 */
export const BUILTIN_SUBAGENT_DEFS: readonly BuiltinSubagentDef[] = [
    { id: 'Explore', label: 'Explore', description: 'Fast codebase search and structure discovery.' },
    { id: 'Plan', label: 'Plan', description: 'Architecture and rollout planning for multi-step work.' },
    { id: 'general-purpose', label: 'Generalist', description: 'Balanced research and execution across files, shell, and the web.' },
    { id: 'coder', label: 'Coder', description: 'Implementation-heavy work: code changes, fixes, verification.' },
    { id: 'alma-guide', label: 'Alma Guide', description: 'Documentation-focused helper for Alma usage and capabilities.' },
    { id: 'alma-operator', label: 'Operator', description: 'Runtime configuration and provider operations through Alma APIs.' },
    { id: 'statusline-setup', label: 'Statusline Setup', description: 'Narrow editor configuration specialist for statusline changes.' },
];

export function findBuiltinSubagent(id: string): BuiltinSubagentDef | undefined {
    const exact = BUILTIN_SUBAGENT_DEFS.find(b => b.id === id);
    if (exact) return exact;
    const lower = id.toLowerCase();
    return BUILTIN_SUBAGENT_DEFS.find(b => b.id.toLowerCase() === lower);
}

export type FileSubagentSource = 'project' | 'user' | 'plugin';

export interface FileSubagentDef {
    name: string;
    description: string;
    source: FileSubagentSource;
    filePath: string;
    /** Markdown instructions after YAML frontmatter (populated by `findFileSubagent`). */
    body?: string;
}

export interface FileSubagentRoots {
    home?: string;
    workspacePath?: string | null;
    claudeConfigDir?: string;
}

const MAX_ENTRIES = 400;
const MAX_HEAD = 8 * 1024;
const AGENT_NAME = /^[\w:.@-]+$/;

function readHead(file: string): string {
    let fd: number | null = null;
    try {
        fd = fs.openSync(file, 'r');
        const buf = Buffer.alloc(MAX_HEAD);
        const n = fs.readSync(fd, buf, 0, MAX_HEAD, 0);
        return buf.subarray(0, n).toString('utf8');
    } catch {
        return '';
    } finally {
        if (fd !== null) fs.closeSync(fd);
    }
}

function readBody(file: string): string {
    try {
        const text = fs.readFileSync(file, 'utf8');
        const fm = /^---\r?\n[\s\S]*?\r?\n---\r?\n?/.exec(text);
        return (fm ? text.slice(fm[0].length) : text).trim();
    } catch {
        return '';
    }
}

function frontmatterHas(text: string, key: string): boolean {
    const fm = /^---\r?\n([\s\S]*?)\r?\n---/.exec(text);
    return !!fm && fm[1].split(/\r?\n/).some(line => line.toLowerCase().startsWith(`${key}:`));
}

function listDir(dir: string): fs.Dirent[] {
    try {
        return fs.readdirSync(dir, { withFileTypes: true });
    } catch {
        return [];
    }
}

function isDir(dir: string, e: fs.Dirent): boolean {
    if (e.isDirectory()) return true;
    if (!e.isSymbolicLink()) return false;
    try {
        return fs.statSync(path.join(dir, e.name)).isDirectory();
    } catch {
        return false;
    }
}

function walkMarkdown(dir: string, depth = 0): string[] {
    const out: string[] = [];
    for (const e of listDir(dir)) {
        if (e.name.startsWith('.')) continue;
        const full = path.join(dir, e.name);
        if (isDir(dir, e)) {
            if (depth < 3) out.push(...walkMarkdown(full, depth + 1));
        } else if (e.name.toLowerCase().endsWith('.md')) {
            out.push(full);
        }
    }
    return out;
}

function ancestorsToRepoTop(start: string): string[] {
    const chain: string[] = [];
    for (let dir = path.resolve(start); ; ) {
        chain.push(dir);
        if (chain.length >= 64) return chain;
        const parent = path.dirname(dir);
        if (parent === dir) break;
        dir = parent;
    }
    const top = chain.findIndex(d => fs.existsSync(path.join(d, '.git')));
    return top >= 0 ? chain.slice(0, top + 1) : chain;
}

/**
 * Discover custom file-based subagents on disk. First of a name (case-insensitive)
 * wins: project `.alma/agents` and `.claude/agents` up to the git repo top,
 * user `~/.config/astra-app/agents`, user `CLAUDE_CONFIG_DIR/agents` and
 * `~/.claude/agents`, then enabled Claude plugins' `agents` as `plugin:name`.
 */
export function discoverFileSubagents(roots: FileSubagentRoots = {}): FileSubagentDef[] {
    const home = path.resolve(roots.home || os.homedir());
    const workspacePath = roots.workspacePath && path.isAbsolute(roots.workspacePath) ? roots.workspacePath : null;
    const claudeConfigDir = roots.claudeConfigDir !== undefined ? roots.claudeConfigDir : process.env.CLAUDE_CONFIG_DIR;

    const found: FileSubagentDef[] = [];
    const seen = new Set<string>();

    const addDir = (dir: string, source: FileSubagentSource, under: (n: string) => string = n => n) => {
        for (const file of walkMarkdown(dir)) {
            if (found.length >= MAX_ENTRIES) return;
            const text = readHead(file);
            if (!frontmatterHas(text, 'description')) continue;
            const d = describeCommand(text);
            if (!d.name || !AGENT_NAME.test(d.name)) continue;
            const name = under(d.name);
            const key = name.toLowerCase();
            if (seen.has(key)) continue;
            seen.add(key);
            found.push({
                name,
                description: d.description.split('\\n')[0].trim(),
                source,
                filePath: file,
            });
        }
    };

    if (workspacePath) {
        for (const dir of ancestorsToRepoTop(workspacePath)) {
            if (dir === home) break;
            addDir(path.join(dir, '.alma', 'agents'), 'project');
            addDir(path.join(dir, '.claude', 'agents'), 'project');
        }
    }

    addDir(path.join(home, '.config', 'astra-app', 'agents'), 'user');

    const configs = [...new Set([claudeConfigDir, path.join(home, '.claude')].filter((d): d is string => !!d && path.isAbsolute(d)))];
    for (const dir of configs) addDir(path.join(dir, 'agents'), 'user');
    for (const dir of configs) {
        for (const plugin of claudePlugins(dir, workspacePath)) {
            addDir(path.join(plugin.dir, 'agents'), 'plugin', n => `${plugin.name}:${n}`);
        }
    }

    return found;
}

export function findFileSubagent(id: string, roots: FileSubagentRoots = {}): FileSubagentDef | undefined {
    const list = discoverFileSubagents(roots);
    const exact = list.find(a => a.name === id);
    const match = exact ?? list.find(a => a.name.toLowerCase() === id.toLowerCase());
    if (!match) return undefined;
    return { ...match, body: readBody(match.filePath) };
}

export function buildFileSubagentSystemPrompt(agent: FileSubagentDef): string {
    return [
        `You are operating as custom subagent "${agent.name}".`,
        `Summary: ${agent.description}`,
        '',
        'Role brief:',
        agent.body || agent.description,
    ].join('\n');
}

/**
 * Strip a leading `agent-` prefix (from Claude Code / Herdr `@agent-<name>`
 * habit) when searching Alma's `@` subagent list.
 */
export function stripAgentMentionPrefix(raw: string): { query: string; hadPrefix: boolean } {
    const trimmed = raw.trim();
    if (trimmed.length >= 6 && trimmed.slice(0, 6).toLowerCase() === 'agent-') {
        return { query: trimmed.slice(6), hadPrefix: true };
    }
    return { query: trimmed, hadPrefix: false };
}

const SUBAGENT_SEARCH_ALIASES = [
    'agent',
    'subagent',
    '智能体',
    '子代理',
    '子智能体',
    '子agent',
    'エージェント',
    'サブエージェント',
    'агент',
    'субагент',
] as const;

/**
 * Whether a bare `@query` (without colon) is explicitly asking for subagents
 * (e.g. `@sub`, `@subagent`, `@agent`, `@子代理`). Requires ≥3 chars for ASCII
 * and ≥2 for non-ASCII so ordinary words (`@at`, `@su`, `@subject`, `@alice`)
 * never spuriously match all subagents.
 */
export function isSubagentAliasQuery(raw: string): boolean {
    const norm = raw.trim().toLowerCase().replace(/\s+/g, '');
    if (!norm) return false;
    const isAscii = /^[a-z0-9_-]+$/.test(norm);
    const minLen = isAscii ? 3 : 2;
    if (norm.length < minLen) return false;
    return SUBAGENT_SEARCH_ALIASES.some(alias => alias.startsWith(norm));
}
