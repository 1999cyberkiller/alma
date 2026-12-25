/**
 * Lead mode for herdr chats (docs/lead.md, "Lead mode"). Alma cannot take
 * tools away from Claude Code or Codex, so a PreToolUse hook asks Alma about
 * each call. The hook is inert in every chat but the ones in lead mode: it
 * looks for this chat's marker file and exits at once when there is none.
 *
 * - `<dir>/panes/<pane>`: one per herdr chat in lead mode, holding the URL
 *   of the Alma that judges its calls.
 * - `<dir>/lead-gate.sh` (or `lead-gate.ps1` on Windows): the hook,
 *   registered once in Claude Code's settings.json and Codex's hooks.json
 *   (PreToolUse). Its decision is Alma's `/api/lead/gate`; exit 2 with the
 *   reason on stderr refuses.
 */
import fs from 'fs';
import os from 'os';
import path from 'path';
import { leadBashDenial, leadBashRefusal } from './core';

/** What a lead's agent may still call: its shell (checked), reading the web, asking, planning, skills. */
const HOOK_ALLOWED = new Set<string>([
    // Claude Code
    'Bash',
    'BashOutput',
    'KillShell',
    'KillBash',
    'Skill',
    'WebSearch',
    'WebFetch',
    'AskUserQuestion',
    'TodoWrite',
    'TaskCreate',
    'TaskUpdate',
    'TaskList',
    'TaskGet',
    'ToolSearch',
    'EnterPlanMode',
    'ExitPlanMode',
    // Reading files is not doing the work: the shell's `cat` and `grep` read too, and a lead reads its skill.
    'Read',
    'Grep',
    'Glob',
    'LS',
    // Codex
    'shell',
    'exec_command',
    'local_shell',
    'web_search',
    'update_plan',
    // Grok Build, which runs Claude Code's hooks under its own tool names (read_file is how it reads a skill)
    'read_file',
    'hashline_read',
    'grep',
    'hashline_grep',
    'list_dir',
    'skill',
    'web_fetch',
    'todo_write',
    'ask_user_question',
    'get_command_or_subagent_output',
    'get_terminal_command_output',
    'kill_command_or_subagent',
    'kill_terminal_command',
    'search_tool',
    'enter_plan_mode',
    'exit_plan_mode',
]);
/** Shells, checked: Claude Code's Bash (PowerShell on Windows), Codex's, Grok Build's run_terminal_command. */
const SHELL_TOOLS = new Set(['Bash', 'PowerShell', 'shell', 'shell_command', 'exec_command', 'local_shell', 'run_terminal_command']);

export const GATE_SCRIPT_NAME = 'lead-gate.sh';
export const WINDOWS_GATE_SCRIPT_NAME = 'lead-gate.ps1';

function isLeadGateCommand(command: unknown): boolean {
    return typeof command === 'string' && (command.includes(GATE_SCRIPT_NAME) || command.includes(WINDOWS_GATE_SCRIPT_NAME));
}

/** A pane's marker file name: the pane id with anything but [A-Za-z0-9._-] as `_` (matches the script's `tr`). */
export function paneMarkerName(pane: string): string {
    return Buffer.from(pane, 'utf8')
        .toString('latin1')
        .replace(/[^A-Za-z0-9._-]/g, '_');
}

/** A shell call's script, and whether PowerShell runs it. */
function shellCommandOf(input: unknown, ps: boolean): { command: string; ps: boolean } {
    const cmd = (input as { command?: unknown; cmd?: unknown } | null)?.command ?? (input as { cmd?: unknown } | null)?.cmd;
    if (typeof cmd === 'string') return { command: cmd, ps };
    if (Array.isArray(cmd) && cmd.every(x => typeof x === 'string')) {
        const a = cmd as string[];
        // Codex runs ["bash", "-lc", "<script>"].
        if (a.length === 3 && /(^|\/)(ba|z)?sh$/.test(a[0]) && /^-l?c$/.test(a[1])) return { command: a[2], ps: false };
        // On Windows: ["powershell.exe", "-NoProfile", "-Command", "<script>"].
        if (/(^|[\\/])(powershell|pwsh)(\.exe)?$/i.test(a[0])) {
            const c = a.findIndex((x, i) => i > 0 && /^-(c|command)$/i.test(x));
            if (c > 0 && c === a.length - 2) return { command: a[c + 1], ps: true };
        }
        return { command: a.join(' '), ps: false };
    }
    return { command: '', ps };
}

/** Shell tools that run PowerShell: Claude Code's own; on Windows, Grok Build's and Codex's string-command shells. */
function runsPowerShell(tool: string, platform: NodeJS.Platform): boolean {
    return tool === 'PowerShell' || (platform === 'win32' && (tool === 'run_terminal_command' || tool === 'shell_command'));
}

/**
 * Why a lead's agent may not make this call, or null when it may. `payload`
 * is the PreToolUse hook's input (`tool_name`, `tool_input`), Claude Code's,
 * Codex's or Grok Build's (`toolName`, `toolInput`, with the snake_case keys
 * as aliases).
 */
export function leadHookRefusal(payload: unknown, platform: NodeJS.Platform = process.platform): string | null {
    const p = (payload && typeof payload === 'object' ? payload : {}) as { tool_name?: unknown; tool_input?: unknown; toolName?: unknown; toolInput?: unknown };
    const tool = typeof p.tool_name === 'string' && p.tool_name ? p.tool_name : typeof p.toolName === 'string' ? p.toolName : '';
    if (!tool) return null;
    if (SHELL_TOOLS.has(tool)) {
        const sh = shellCommandOf(p.tool_input ?? p.toolInput, runsPowerShell(tool, platform));
        const why = leadBashRefusal(sh.command, 0, sh.ps);
        return why ? leadBashDenial(why) : null;
    }
    if (HOOK_ALLOWED.has(tool)) return null;
    return leadBashDenial(`\`${tool}\` is not available to a lead`);
}

const shQuote = (s: string) => `'${s.replace(/'/g, `'\\''`)}'`;
const psQuote = (s: string) => `'${s.replace(/'/g, "''")}'`;

/** The hook. `$1` is the agent; Alma's answer is `allow` or `deny` and the reason. */
export function gateScript(dir: string): string {
    return `#!/bin/sh
# Alma lead mode (docs/lead.md): a herdr chat in lead mode directs threads
# and does not do the work itself. Written by Alma; inert in every chat
# Alma has not put in lead mode.
p="\${HERDR_PANE_ID:-}"
if [ -z "$p" ] && [ -n "\${HC_TERMINAL_ID:-}" ]; then p="hc:\${HC_TERMINAL_ID}"; fi
[ -n "$p" ] || { cat >/dev/null 2>&1; exit 0; }
f=${shQuote(path.join(dir, 'panes'))}/"$(printf '%s' "$p" | LC_ALL=C tr -c 'A-Za-z0-9._-' '_')"
[ -f "$f" ] || { cat >/dev/null 2>&1; exit 0; }
u="$(head -n 1 "$f")"
r="$(curl -s -m 8 -H 'content-type: application/json' -H "x-lead-pane: $p" --data-binary @- "$u/api/lead/gate?agent=\${1:-claude}" 2>/dev/null)" || exit 0
case "$r" in
deny*) printf '%s\\n' "$r" | sed '1d' >&2; exit 2 ;;
esac
exit 0
`;
}

/** Windows PowerShell gate script (pure 7-bit ASCII, compatible with PS 5.1 & PS 7). */
export function gateScriptWindows(): string {
    return `param([string]$Agent = 'claude')
# Alma lead mode (docs/lead.md): a herdr chat in lead mode directs threads
# and does not do the work itself. Written by Alma; inert in every chat
# Alma has not put in lead mode.
$ErrorActionPreference = 'Stop'

function Drain-Stdin {
    try {
        if ([Console]::IsInputRedirected) {
            [Console]::OpenStandardInput().CopyTo([System.IO.Stream]::Null)
        }
    } catch {}
}

if ([string]::IsNullOrEmpty($Agent)) { $Agent = 'claude' }
$p = $env:HERDR_PANE_ID
if ([string]::IsNullOrEmpty($p) -and -not [string]::IsNullOrEmpty($env:HC_TERMINAL_ID)) {
    $p = 'hc:' + $env:HC_TERMINAL_ID
}
if ([string]::IsNullOrEmpty($p)) {
    Drain-Stdin
    exit 0
}

$utf8 = New-Object System.Text.UTF8Encoding($false)
$paneBytes = $utf8.GetBytes($p)
$sb = New-Object System.Text.StringBuilder($paneBytes.Length)
foreach ($b in $paneBytes) {
    if (($b -ge 48 -and $b -le 57) -or ($b -ge 65 -and $b -le 90) -or ($b -ge 97 -and $b -le 122) -or $b -eq 46 -or $b -eq 95 -or $b -eq 45) {
        [void]$sb.Append([char]$b)
    } else {
        [void]$sb.Append('_')
    }
}
$f = Join-Path (Join-Path $PSScriptRoot 'panes') $sb.ToString()
if (-not (Test-Path -LiteralPath $f -PathType Leaf)) {
    Drain-Stdin
    exit 0
}

$r = ''
try {
    $u = ''
    foreach ($line in [System.IO.File]::ReadLines($f)) {
        $u = $line.Trim()
        break
    }
    if ([string]::IsNullOrEmpty($u)) {
        Drain-Stdin
        exit 0
    }
    $ms = New-Object System.IO.MemoryStream
    try {
        if ([Console]::IsInputRedirected) {
            [Console]::OpenStandardInput().CopyTo($ms)
        }
        $body = $ms.ToArray()
    } finally {
        $ms.Dispose()
    }
    $url = "$u/api/lead/gate?agent=$([System.Uri]::EscapeDataString($Agent))"
    $req = [System.Net.HttpWebRequest][System.Net.WebRequest]::Create($url)
    $req.Method = 'POST'
    $req.ContentType = 'application/json'
    $req.Timeout = 8000
    $req.ReadWriteTimeout = 8000
    $req.Proxy = New-Object System.Net.WebProxy
    $req.Headers.Add('x-lead-pane', $p)
    $req.ContentLength = $body.Length
    $reqStream = $req.GetRequestStream()
    try {
        if ($body.Length -gt 0) {
            $reqStream.Write($body, 0, $body.Length)
        }
    } finally {
        $reqStream.Dispose()
    }
    $resp = $req.GetResponse()
    try {
        $sr = New-Object System.IO.StreamReader($resp.GetResponseStream(), $utf8)
        try {
            $r = $sr.ReadToEnd()
        } finally {
            $sr.Dispose()
        }
    } finally {
        $resp.Dispose()
    }
} catch {
    exit 0
}

if ($r -and $r.StartsWith('deny', [System.StringComparison]::Ordinal)) {
    $nl = $r.IndexOf("\`n")
    if ($nl -ge 0) {
        $msg = $r.Substring($nl + 1)
        if ($msg.Length -gt 0) {
            try {
                $errBytes = $utf8.GetBytes($msg)
                $stderr = [Console]::OpenStandardError()
                $stderr.Write($errBytes, 0, $errBytes.Length)
                $stderr.Flush()
            } catch {}
        }
    }
    exit 2
}
exit 0
`;
}

export interface HookEnv {
    platform?: NodeJS.Platform;
    env?: Record<string, string | undefined>;
    exists?: (file: string) => boolean;
}

interface WinPSRunner {
    exe: string;
    bare: boolean;
}

const EXE_QUOTE_RE = /[\s$&();'"]/;

function isNonDirFile(file: string): boolean {
    try {
        return !fs.statSync(file).isDirectory();
    } catch {
        return false;
    }
}

function getEnvCI(env: Record<string, string | undefined>, name: string): string {
    if (name in env && env[name] !== undefined) return env[name]!;
    const lower = name.toLowerCase();
    for (const [k, v] of Object.entries(env)) {
        if (k.toLowerCase() === lower && v !== undefined) return v;
    }
    return '';
}

function joinWin(base: string, ...parts: string[]): string {
    const sep = base.includes('\\') ? '\\' : path.sep;
    let out = base;
    for (const part of parts) {
        if (!part) continue;
        if (out.endsWith('\\') || out.endsWith('/')) out += part;
        else out += sep + part;
    }
    return out;
}

function resolveWindowsPSRunner(hookEnv?: HookEnv): WinPSRunner | null {
    const env = hookEnv?.env ?? process.env;
    const exists = hookEnv?.exists ?? isNonDirFile;
    const dirs = getEnvCI(env, 'PATH')
        .split(';')
        .map(raw =>
            raw
                .trim()
                .replace(/^"+|"+$/g, '')
                .trim()
        )
        .filter(Boolean);
    for (const dir of dirs) {
        if (exists(joinWin(dir, 'powershell.exe'))) return { exe: 'powershell.exe', bare: true };
    }
    for (const dir of dirs) {
        if (exists(joinWin(dir, 'pwsh.exe'))) return { exe: 'pwsh.exe', bare: true };
    }
    const sysRoot = getEnvCI(env, 'SystemRoot').trim() || 'C:\\Windows';
    const fallback = joinWin(sysRoot, 'System32', 'WindowsPowerShell', 'v1.0', 'powershell.exe');
    if (exists(fallback)) return { exe: fallback, bare: false };
    return null;
}

function windowsGateCommand(runner: WinPSRunner, script: string, agent: string): string {
    const slashScript = script.replace(/\\/g, '/');
    let scriptArg: string;
    if (!/[$`"]/.test(slashScript)) {
        scriptArg = `"${slashScript}"`;
    } else if (agent === 'codex') {
        scriptArg = psQuote(slashScript);
    } else {
        scriptArg = shQuote(slashScript);
    }
    let exePart: string;
    if (runner.bare) {
        exePart = runner.exe;
    } else if (agent === 'codex') {
        exePart = EXE_QUOTE_RE.test(runner.exe) ? `& ${psQuote(runner.exe)}` : runner.exe;
    } else {
        const slashExe = runner.exe.replace(/\\/g, '/');
        exePart = EXE_QUOTE_RE.test(slashExe) ? `"${slashExe}"` : slashExe;
    }
    return `${exePart} -NoProfile -ExecutionPolicy Bypass -File ${scriptArg} ${agent}`;
}

interface GateTarget {
    script: string;
    body: string;
    chmod: boolean;
    command: (agent: string) => string;
}

function resolveGateTarget(dir: string, hookEnv?: HookEnv): GateTarget | null {
    const platform = hookEnv?.platform ?? process.platform;
    if (platform !== 'win32') {
        const script = path.join(dir, GATE_SCRIPT_NAME);
        return {
            script,
            body: gateScript(dir),
            chmod: true,
            command: (agent: string) => `sh ${shQuote(script)} ${agent}`,
        };
    }
    const runner = resolveWindowsPSRunner(hookEnv);
    if (!runner) return null;
    const script = path.join(dir, WINDOWS_GATE_SCRIPT_NAME);
    return {
        script,
        body: gateScriptWindows(),
        chmod: false,
        command: (agent: string) => windowsGateCommand(runner, script, agent),
    };
}

function writeGateScript(dir: string, target: GateTarget): void {
    fs.mkdirSync(path.join(dir, 'panes'), { recursive: true });
    let same = false;
    try {
        same = fs.readFileSync(target.script, 'utf8') === target.body;
    } catch {
        /* first write */
    }
    if (!same) {
        fs.writeFileSync(target.script, target.body);
        if (target.chmod) fs.chmodSync(target.script, 0o755);
    }
}

interface HookEntry {
    matcher?: string;
    hooks?: { type?: string; command?: string; timeout?: number }[];
    [k: string]: unknown;
}

function readJson(file: string): Record<string, unknown> | null {
    try {
        const v = JSON.parse(fs.readFileSync(file, 'utf8'));
        return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null;
    } catch (err) {
        return (err as NodeJS.ErrnoException)?.code === 'ENOENT' ? {} : null;
    }
}

function readExistingJson(file: string): Record<string, unknown> | null {
    try {
        const v = JSON.parse(fs.readFileSync(file, 'utf8'));
        return v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : null;
    } catch {
        return null;
    }
}

function writeJson(file: string, value: unknown): void {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    const tmp = `${file}.alma-${process.pid}.tmp`;
    fs.writeFileSync(tmp, `${JSON.stringify(value, null, 2)}\n`);
    fs.renameSync(tmp, file);
}

function hasLeadHook(file: string): boolean {
    const cfg = readExistingJson(file);
    if (!cfg) return false;
    const hooks = cfg.hooks && typeof cfg.hooks === 'object' && !Array.isArray(cfg.hooks) ? (cfg.hooks as Record<string, unknown>) : null;
    if (!hooks || !Array.isArray(hooks.PreToolUse)) return false;
    return (hooks.PreToolUse as HookEntry[]).some(e => e?.hooks?.some(h => isLeadGateCommand(h?.command)));
}

/**
 * Removes Alma's PreToolUse entry from one agent's config, deleting empty
 * PreToolUse / hooks containers cleanly while leaving all other fields intact.
 */
function removeHookFrom(file: string): boolean {
    const cfg = readExistingJson(file);
    if (!cfg) return false;
    const hooks = cfg.hooks && typeof cfg.hooks === 'object' && !Array.isArray(cfg.hooks) ? (cfg.hooks as Record<string, unknown>) : null;
    if (!hooks || !Array.isArray(hooks.PreToolUse)) return false;
    const list = hooks.PreToolUse as HookEntry[];
    const rest = list.filter(e => !e?.hooks?.some(h => isLeadGateCommand(h?.command)));
    if (rest.length === list.length) return false;
    if (rest.length === 0) delete hooks.PreToolUse;
    else hooks.PreToolUse = rest;
    if (Object.keys(hooks).length === 0) delete cfg.hooks;
    else cfg.hooks = hooks;
    writeJson(file, cfg);
    return true;
}

/**
 * Adds (or repoints) our PreToolUse entry in one agent's config. A config
 * that is not JSON is left alone. Returns whether the file changed.
 */
function ensureHookIn(file: string, command: string): boolean {
    const cfg = readJson(file);
    if (!cfg) return false;
    const hooks = (cfg.hooks && typeof cfg.hooks === 'object' && !Array.isArray(cfg.hooks) ? cfg.hooks : {}) as Record<string, unknown>;
    const list = (Array.isArray(hooks.PreToolUse) ? hooks.PreToolUse : []) as HookEntry[];
    const ours = list.filter(e => e?.hooks?.some(h => isLeadGateCommand(h?.command)));
    if (ours.length === 1 && ours[0].hooks?.length === 1 && ours[0].hooks[0].command === command) return false;
    const rest = list.filter(e => !ours.includes(e));
    hooks.PreToolUse = [...rest, { matcher: '*', hooks: [{ type: 'command', command, timeout: 15 }] }];
    cfg.hooks = hooks;
    writeJson(file, cfg);
    return true;
}

export interface HookInstall {
    script: string;
    claude: boolean;
    codex: boolean;
}

/**
 * Writes the hook and registers it with Claude Code and Codex (when they are
 * set up here). Agents read their hooks when a session starts: a session
 * already running gets the gate when it next starts; until then the lead
 * mode note is all it has. Codex runs a new hook once the user trusts it
 * (its /hooks review); Alma does not trust it on their behalf.
 */
export function installLeadHooks(dir: string, home = os.homedir(), hookEnv?: HookEnv): HookInstall {
    const claudeFile = path.join(home, '.claude', 'settings.json');
    const codexFile = path.join(home, '.codex', 'hooks.json');
    const target = resolveGateTarget(dir, hookEnv);
    if (!target) {
        console.warn('[lead] PowerShell not found on Windows; skipping lead gate hook');
        try {
            removeHookFrom(claudeFile);
        } catch (err) {
            console.warn('[lead] claude hook:', err instanceof Error ? err.message : err);
        }
        try {
            removeHookFrom(codexFile);
        } catch (err) {
            console.warn('[lead] codex hook:', err instanceof Error ? err.message : err);
        }
        return { script: '', claude: false, codex: false };
    }
    writeGateScript(dir, target);
    const has = (d: string) => fs.existsSync(path.join(home, d));
    let claude = false;
    let codex = false;
    try {
        if (has('.claude')) {
            ensureHookIn(claudeFile, target.command('claude'));
            claude = true;
        }
    } catch (err) {
        console.warn('[lead] claude hook:', err instanceof Error ? err.message : err);
    }
    try {
        if (has('.codex')) {
            ensureHookIn(codexFile, target.command('codex'));
            codex = true;
        }
    } catch (err) {
        console.warn('[lead] codex hook:', err instanceof Error ? err.message : err);
    }
    return { script: target.script, claude, codex };
}

/**
 * Upgrades or cleans up existing Alma lead-gate hooks already present in
 * Claude Code / Codex configs without creating files when none are present.
 */
export function repairLeadHooks(dir: string, home = os.homedir(), hookEnv?: HookEnv): HookInstall {
    const claudeFile = path.join(home, '.claude', 'settings.json');
    const codexFile = path.join(home, '.codex', 'hooks.json');
    const hasClaude = hasLeadHook(claudeFile);
    const hasCodex = hasLeadHook(codexFile);
    if (!hasClaude && !hasCodex) return { script: '', claude: false, codex: false };
    const target = resolveGateTarget(dir, hookEnv);
    if (!target) {
        console.warn('[lead] PowerShell not found on Windows; removing broken lead gate hook');
        if (hasClaude) {
            try {
                removeHookFrom(claudeFile);
            } catch (err) {
                console.warn('[lead] claude hook:', err instanceof Error ? err.message : err);
            }
        }
        if (hasCodex) {
            try {
                removeHookFrom(codexFile);
            } catch (err) {
                console.warn('[lead] codex hook:', err instanceof Error ? err.message : err);
            }
        }
        return { script: '', claude: false, codex: false };
    }
    writeGateScript(dir, target);
    let claude = false;
    let codex = false;
    if (hasClaude) {
        try {
            ensureHookIn(claudeFile, target.command('claude'));
            claude = true;
        } catch (err) {
            console.warn('[lead] claude hook:', err instanceof Error ? err.message : err);
        }
    }
    if (hasCodex) {
        try {
            ensureHookIn(codexFile, target.command('codex'));
            codex = true;
        } catch (err) {
            console.warn('[lead] codex hook:', err instanceof Error ? err.message : err);
        }
    }
    return { script: target.script, claude, codex };
}

/** Puts the panes in `want` (pane → Alma URL) in lead mode and takes every other pane out. */
export function syncPaneMarkers(dir: string, want: Map<string, string>): void {
    const panes = path.join(dir, 'panes');
    if (!want.size && !fs.existsSync(panes)) return;
    fs.mkdirSync(panes, { recursive: true });
    const keep = new Map([...want].map(([pane, url]) => [paneMarkerName(pane), url]));
    for (const name of fs.readdirSync(panes)) {
        if (!keep.has(name)) fs.rmSync(path.join(panes, name), { force: true });
    }
    for (const [name, url] of keep) {
        const file = path.join(panes, name);
        let cur = '';
        try {
            cur = fs.readFileSync(file, 'utf8');
        } catch {
            /* new */
        }
        if (cur !== `${url}\n`) fs.writeFileSync(file, `${url}\n`);
    }
}

/** What a herdr chat is told when its lead mode changes. */
export function leadModeNote(on: boolean): string {
    return on
        ? 'Lead mode is on for this conversation. You lead: plan, split the goal into threads and start them with ' +
              '`astra-app lead spawn [--agent claude|codex|alma] [--workspace WS] [--cwd DIR] "<title>" "<everything it needs>"`, follow up with ' +
              '`astra-app lead send`, `astra-app lead wait` and `astra-app lead read`, and report to me. Do not edit files or run programs ' +
              'yourself: your shell runs `alma` and text filters only, and other tools that do the work are refused. ' +
              'The astra-app-lead skill has the details. Reply in one line that you are ready.'
        : 'Lead mode is off for this conversation: you can do the work yourself again. Threads you started keep reporting here. Reply in one line.';
}
