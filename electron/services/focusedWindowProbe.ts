/**
 * Focused Window Probe — LittleBird Hummingbird-style live context capture.
 *
 * Two-phase capture, mirroring LittleBird's split:
 *
 *   1. `getFrontAppContext()` — fast metadata pull (<100ms). Returns
 *      frontmost pid / appName / bundleId / windowTitle / focused element
 *      value / selected text / browser URL. No AX tree walk.
 *
 *   2. `traverseApp(pid)` — slower full AX-tree dump (up to ~1s). Walks
 *      the focused window, extracts visible text. Intended to be fired
 *      asynchronously after phase 1 and pushed back via IPC when done.
 *
 * Why split: LittleBird fires phase 1 synchronously the moment Hummingbird
 * is summoned (before it steals focus!), and phase 2 async. At send time
 * the renderer just reads cached state — zero delay on the send path.
 *
 * The old `probeFocusedWindow()` one-shot API is still exported for
 * backward compatibility (it chains the two phases sequentially).
 *
 * Non-darwin platforms: returns null. (Windows UIA / Linux AT-SPI would
 * slot in here later.)
 */

import { spawn, execFile } from 'child_process';
import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import { systemPreferences } from '../headless/electron-shim';
import { pickParser, type AXTree } from './focusedWindowParsers';
import { initFocusedWindowDaemon, getFocusedWindowDaemon } from './focusedWindowDaemon';
import { getBrowserAppleScript, helperEnv } from './browserAppleScript';

// ── Embedded Swift source ────────────────────────────────────
//
// Single binary, dispatched by argv[1]:
//   probe front              → fast metadata-only capture
//   probe traverse <pid>     → full AX-tree walk of that pid's focused window

const PROBE_SWIFT_SOURCE = `
import AppKit
import ApplicationServices
import Foundation

let TEXT_BUDGET = 8000
let MAX_DEPTH = 30
let MAX_CHILDREN_PER_NODE = 80

func axStringAttr(_ el: AXUIElement, _ name: String) -> String? {
    var v: AnyObject?
    let r = AXUIElementCopyAttributeValue(el, name as CFString, &v)
    if r != .success { return nil }
    if let s = v as? String { return s }
    if let u = v as? URL { return u.absoluteString }
    return nil
}

func axChildren(_ el: AXUIElement) -> [AXUIElement] {
    var v: AnyObject?
    let r = AXUIElementCopyAttributeValue(el, kAXChildrenAttribute as CFString, &v)
    if r != .success { return [] }
    return (v as? [AXUIElement]) ?? []
}

func axElementAttr(_ el: AXUIElement, _ name: String) -> AXUIElement? {
    var v: AnyObject?
    let r = AXUIElementCopyAttributeValue(el, name as CFString, &v)
    if r != .success { return nil }
    return (v as! AXUIElement?)
}

func nodeText(_ el: AXUIElement) -> String? {
    if let v = axStringAttr(el, kAXValueAttribute as String), !v.isEmpty { return v }
    if let t = axStringAttr(el, kAXTitleAttribute as String), !t.isEmpty { return t }
    if let d = axStringAttr(el, kAXDescriptionAttribute as String), !d.isEmpty { return d }
    return nil
}

func walk(_ el: AXUIElement, depth: Int, budget: inout Int, out: inout [String]) {
    if budget <= 0 { return }
    if depth > MAX_DEPTH { return }

    if let txt = nodeText(el) {
        let squeezed = txt.replacingOccurrences(of: "\\t", with: " ")
        let take = min(squeezed.count, budget)
        if take > 0 {
            out.append(String(squeezed.prefix(take)))
            budget -= take
            if budget <= 0 { return }
        }
    }

    let children = axChildren(el)
    for (i, c) in children.enumerated() {
        if i >= MAX_CHILDREN_PER_NODE { break }
        walk(c, depth: depth + 1, budget: &budget, out: &out)
        if budget <= 0 { return }
    }
}

func jsonEscape(_ s: String) -> String {
    var out = ""
    for ch in s.unicodeScalars {
        switch ch {
        case "\\\\": out += "\\\\\\\\"
        case "\\"":  out += "\\\\\\""
        case "\\n":  out += "\\\\n"
        case "\\r":  out += "\\\\r"
        case "\\t":  out += "\\\\t"
        case let c where c.value < 0x20:
            out += String(format: "\\\\u%04x", c.value)
        default:
            out.unicodeScalars.append(ch)
        }
    }
    return out
}

// ─── front mode ───
// Uses NSWorkspace (not AppleScript) for speed — returns in <20ms typically.
// Pulls selected text from the focused element if AX trust is granted.
func modeFront() {
    guard let front = NSWorkspace.shared.frontmostApplication else {
        print("{\\"ok\\":false,\\"reason\\":\\"no_frontmost\\"}")
        exit(0)
    }
    let pid = front.processIdentifier
    let appName = front.localizedName ?? ""
    let bundleId = front.bundleIdentifier ?? ""
    let appPath = front.bundleURL?.path ?? ""

    let appEl = AXUIElementCreateApplication(pid)
    var windowTitle = ""
    var focusedValue = ""
    var selectedText = ""

    if let win = axElementAttr(appEl, kAXFocusedWindowAttribute as String) {
        windowTitle = axStringAttr(win, kAXTitleAttribute as String) ?? ""
        if let focused = axElementAttr(win, kAXFocusedUIElementAttribute as String) {
            if let v = axStringAttr(focused, kAXValueAttribute as String), !v.isEmpty {
                focusedValue = String(v.prefix(2000))
            }
            if let s = axStringAttr(focused, kAXSelectedTextAttribute as String), !s.isEmpty {
                selectedText = s
            }
        }
    }

    print("{\\"ok\\":true,\\"pid\\":" + String(pid) +
          ",\\"appName\\":\\"" + jsonEscape(appName) +
          "\\",\\"bundleId\\":\\"" + jsonEscape(bundleId) +
          "\\",\\"appPath\\":\\"" + jsonEscape(appPath) +
          "\\",\\"windowTitle\\":\\"" + jsonEscape(windowTitle) +
          "\\",\\"focusedValue\\":\\"" + jsonEscape(focusedValue) +
          "\\",\\"selectedText\\":\\"" + jsonEscape(selectedText) +
          "\\"}")
}

// ─── traverse mode (flat text) ───
func modeTraverse(pid: pid_t) {
    let appEl = AXUIElementCreateApplication(pid)
    guard let window = axElementAttr(appEl, kAXFocusedWindowAttribute as String) else {
        print("{\\"ok\\":false,\\"reason\\":\\"no_focused_window\\"}")
        exit(0)
    }

    let windowTitle = axStringAttr(window, kAXTitleAttribute as String) ?? ""

    var budget = TEXT_BUDGET
    var lines: [String] = []
    walk(window, depth: 0, budget: &budget, out: &lines)
    let truncated = budget <= 0
    let text = lines.joined(separator: "\\n")

    print("{\\"ok\\":true,\\"windowTitle\\":\\"" + jsonEscape(windowTitle) +
          "\\",\\"text\\":\\"" + jsonEscape(text) +
          "\\",\\"truncated\\":" + (truncated ? "true" : "false") + "}")
}

// ─── traverse-tree mode ───
// Emits a flat list of {role, text, url?, depth} for each text-bearing node.
// TS parsers can filter/group these by role or path for per-app cleanup.

let MAX_NODES = 400
let MAX_TEXT_PER_NODE = 800

func walkTree(_ el: AXUIElement, depth: Int, nodes: inout [String], count: inout Int) {
    if count >= MAX_NODES { return }
    if depth > MAX_DEPTH { return }

    let role = axStringAttr(el, kAXRoleAttribute as String) ?? ""
    var text: String? = nil
    if let v = axStringAttr(el, kAXValueAttribute as String), !v.isEmpty {
        text = v
    } else if let t = axStringAttr(el, kAXTitleAttribute as String), !t.isEmpty {
        text = t
    } else if let d = axStringAttr(el, kAXDescriptionAttribute as String), !d.isEmpty {
        text = d
    }

    if let rawText = text, !rawText.isEmpty {
        let trimmed = String(rawText.prefix(MAX_TEXT_PER_NODE))
        let url = axStringAttr(el, "AXURL")
        var entry = "{\\"role\\":\\"" + jsonEscape(role) +
                    "\\",\\"depth\\":" + String(depth) +
                    ",\\"text\\":\\"" + jsonEscape(trimmed) + "\\""
        if let u = url, !u.isEmpty {
            entry += ",\\"url\\":\\"" + jsonEscape(u) + "\\""
        }
        entry += "}"
        nodes.append(entry)
        count += 1
        if count >= MAX_NODES { return }
    }

    let children = axChildren(el)
    for (i, c) in children.enumerated() {
        if i >= MAX_CHILDREN_PER_NODE { break }
        walkTree(c, depth: depth + 1, nodes: &nodes, count: &count)
        if count >= MAX_NODES { return }
    }
}

func modeTraverseTree(pid: pid_t) {
    let appEl = AXUIElementCreateApplication(pid)
    guard let window = axElementAttr(appEl, kAXFocusedWindowAttribute as String) else {
        print("{\\"ok\\":false,\\"reason\\":\\"no_focused_window\\"}")
        exit(0)
    }
    let windowTitle = axStringAttr(window, kAXTitleAttribute as String) ?? ""

    var nodes: [String] = []
    var count = 0
    walkTree(window, depth: 0, nodes: &nodes, count: &count)
    let truncated = count >= MAX_NODES

    var out = "{\\"ok\\":true,\\"windowTitle\\":\\"" + jsonEscape(windowTitle) + "\\",\\"nodes\\":["
    out += nodes.joined(separator: ",")
    out += "],\\"truncated\\":" + (truncated ? "true" : "false") + "}"
    print(out)
}

// ─── daemon mode ───
// Read newline-delimited JSON requests from stdin; write responses to
// stdout. Each request: {"id":"...","type":"front|traverse|traverse-tree|ping","pid":1234}
// Each response: {"id":"...","ok":true,"result":{...}} or {"id":"...","ok":false,"error":"..."}
//
// This is the long-lived subprocess managed by focusedWindowDaemon.ts
// on the Node side. Keeping it simple: one request at a time, no
// concurrency, no restart logic (Node respawns on exit).

struct DaemonResponse {
    let id: String
    let payload: String
}

func writeResponse(_ id: String, _ payload: String) {
    // Include a sentinel prefix so Node can resync if stdout is
    // interleaved with stray prints.
    let line = "<<LB>>{\\"id\\":\\"" + jsonEscape(id) + "\\"," + payload + "}\\n"
    FileHandle.standardOutput.write(line.data(using: .utf8) ?? Data())
}

func handleFront(id: String) {
    guard let front = NSWorkspace.shared.frontmostApplication else {
        writeResponse(id, "\\"ok\\":false,\\"error\\":\\"no_frontmost\\"")
        return
    }
    let pid = front.processIdentifier
    let appName = front.localizedName ?? ""
    let bundleId = front.bundleIdentifier ?? ""
    let appPath = front.bundleURL?.path ?? ""

    let appEl = AXUIElementCreateApplication(pid)
    var windowTitle = ""
    var focusedValue = ""
    var selectedText = ""

    if let win = axElementAttr(appEl, kAXFocusedWindowAttribute as String) {
        windowTitle = axStringAttr(win, kAXTitleAttribute as String) ?? ""
        if let focused = axElementAttr(win, kAXFocusedUIElementAttribute as String) {
            if let v = axStringAttr(focused, kAXValueAttribute as String), !v.isEmpty {
                focusedValue = String(v.prefix(2000))
            }
            if let s = axStringAttr(focused, kAXSelectedTextAttribute as String), !s.isEmpty {
                selectedText = s
            }
        }
    }

    let payload = "\\"ok\\":true,\\"result\\":{\\"pid\\":" + String(pid) +
        ",\\"appName\\":\\"" + jsonEscape(appName) +
        "\\",\\"bundleId\\":\\"" + jsonEscape(bundleId) +
        "\\",\\"appPath\\":\\"" + jsonEscape(appPath) +
        "\\",\\"windowTitle\\":\\"" + jsonEscape(windowTitle) +
        "\\",\\"focusedValue\\":\\"" + jsonEscape(focusedValue) +
        "\\",\\"selectedText\\":\\"" + jsonEscape(selectedText) + "\\"}"
    writeResponse(id, payload)
}

func handleTraverse(id: String, pid: pid_t) {
    let appEl = AXUIElementCreateApplication(pid)
    guard let window = axElementAttr(appEl, kAXFocusedWindowAttribute as String) else {
        writeResponse(id, "\\"ok\\":false,\\"error\\":\\"no_focused_window\\"")
        return
    }
    let windowTitle = axStringAttr(window, kAXTitleAttribute as String) ?? ""
    var budget = TEXT_BUDGET
    var lines: [String] = []
    walk(window, depth: 0, budget: &budget, out: &lines)
    let truncated = budget <= 0
    let text = lines.joined(separator: "\\n")

    let payload = "\\"ok\\":true,\\"result\\":{\\"windowTitle\\":\\"" + jsonEscape(windowTitle) +
        "\\",\\"text\\":\\"" + jsonEscape(text) +
        "\\",\\"truncated\\":" + (truncated ? "true" : "false") + "}"
    writeResponse(id, payload)
}

func handleTraverseTree(id: String, pid: pid_t) {
    let appEl = AXUIElementCreateApplication(pid)
    guard let window = axElementAttr(appEl, kAXFocusedWindowAttribute as String) else {
        writeResponse(id, "\\"ok\\":false,\\"error\\":\\"no_focused_window\\"")
        return
    }
    let windowTitle = axStringAttr(window, kAXTitleAttribute as String) ?? ""
    var nodes: [String] = []
    var count = 0
    walkTree(window, depth: 0, nodes: &nodes, count: &count)
    let truncated = count >= MAX_NODES
    var payload = "\\"ok\\":true,\\"result\\":{\\"windowTitle\\":\\"" + jsonEscape(windowTitle) + "\\",\\"nodes\\":["
    payload += nodes.joined(separator: ",")
    payload += "],\\"truncated\\":" + (truncated ? "true" : "false") + "}"
    writeResponse(id, payload)
}

func runDaemon() {
    writeResponse("_ready", "\\"ok\\":true,\\"result\\":{\\"ready\\":true}")
    while let raw = readLine(strippingNewline: true) {
        guard let data = raw.data(using: .utf8) else { continue }
        guard let obj = try? JSONSerialization.jsonObject(with: data) as? [String: Any] else { continue }
        let id = (obj["id"] as? String) ?? ""
        let type = (obj["type"] as? String) ?? ""
        switch type {
        case "ping":
            writeResponse(id, "\\"ok\\":true,\\"result\\":{\\"pong\\":true}")
        case "front":
            handleFront(id: id)
        case "traverse":
            let pidVal = (obj["pid"] as? Int) ?? 0
            handleTraverse(id: id, pid: pid_t(pidVal))
        case "traverse-tree":
            let pidVal = (obj["pid"] as? Int) ?? 0
            handleTraverseTree(id: id, pid: pid_t(pidVal))
        default:
            writeResponse(id, "\\"ok\\":false,\\"error\\":\\"unknown_type\\"")
        }
    }
}

// ─── dispatch ───
let args = CommandLine.arguments
if args.count >= 2 && args[1] == "front" {
    modeFront()
} else if args.count >= 3 && args[1] == "traverse", let pid = pid_t(args[2]) {
    modeTraverse(pid: pid)
} else if args.count >= 3 && args[1] == "traverse-tree", let pid = pid_t(args[2]) {
    modeTraverseTree(pid: pid)
} else if args.count >= 2 && args[1] == "daemon" {
    runDaemon()
} else {
    fputs("usage: probe daemon | probe front | probe traverse <pid> | probe traverse-tree <pid>\\n", stderr)
    exit(2)
}
`;

// ── Browser AppleScript helpers (used by getFrontAppContext) ────────────

// One script set for every caller: browserAppleScript addresses browsers by
// bundle id and joins URL and title with a real tab character.
function browserScriptFor(bundleId: string): string | null {
    return getBrowserAppleScript(bundleId);
}

// ── spawn helper ──────────────────────────────────────────────

function spawnWithTimeout(
    cmd: string,
    args: string[],
    stdin: string | null,
    timeoutMs: number
): Promise<{ code: number; stdout: string; stderr: string; timedOut: boolean }> {
    return new Promise(resolve => {
        const child = spawn(cmd, args, { env: helperEnv() });
        let stdout = '';
        let stderr = '';
        let timedOut = false;
        const timer = setTimeout(() => {
            timedOut = true;
            try {
                child.kill('SIGKILL');
            } catch {
                /* already exited */
            }
        }, timeoutMs);
        child.stdout.on('data', (c: Buffer) => {
            stdout += c.toString();
        });
        child.stderr.on('data', (c: Buffer) => {
            stderr += c.toString();
        });
        child.on('error', () => {
            clearTimeout(timer);
            resolve({ code: -1, stdout, stderr, timedOut });
        });
        child.on('close', code => {
            clearTimeout(timer);
            resolve({ code: code ?? -1, stdout, stderr, timedOut });
        });
        if (stdin != null) {
            try {
                child.stdin?.write(stdin);
                child.stdin?.end();
            } catch {
                /* ignore broken pipe */
            }
        }
    });
}

function runOsascript(script: string, timeoutMs: number): Promise<string> {
    return spawnWithTimeout('/usr/bin/osascript', ['-e', script], null, timeoutMs).then(r => {
        if (r.code === 0 && !r.timedOut) return r.stdout.trim();
        return '';
    });
}

// ── Lazy Swift compilation (shared by both modes) ──────────────

let cachedBinaryPath: string | null = null;
let compilingPromise: Promise<string | null> | null = null;

function probeBinaryPath(): string {
    return path.join(os.homedir(), '.astra-app', 'cache', 'focused-window-probe', 'probe');
}

async function ensureProbeBinary(): Promise<string | null> {
    if (process.platform !== 'darwin') return null;
    if (cachedBinaryPath && fs.existsSync(cachedBinaryPath)) return cachedBinaryPath;

    if (compilingPromise) return compilingPromise;
    compilingPromise = (async () => {
        const target = probeBinaryPath();
        try {
            fs.mkdirSync(path.dirname(target), { recursive: true });
            const sourcePath = path.join(path.dirname(target), 'probe.swift');
            let needsCompile = !fs.existsSync(target);
            if (!fs.existsSync(sourcePath) || fs.readFileSync(sourcePath, 'utf8') !== PROBE_SWIFT_SOURCE) {
                fs.writeFileSync(sourcePath, PROBE_SWIFT_SOURCE);
                needsCompile = true;
            }
            if (!needsCompile) {
                cachedBinaryPath = target;
                return target;
            }
            await new Promise<void>((resolve, reject) => {
                execFile('/usr/bin/swiftc', ['-O', '-o', target, sourcePath], { timeout: 30_000 }, (err, _stdout, stderr) => {
                    if (err) {
                        console.error('[focusedWindowProbe] swiftc failed:', stderr);
                        reject(err);
                    } else resolve();
                });
            });
            cachedBinaryPath = target;
            return target;
        } catch (err) {
            console.error('[focusedWindowProbe] compile failed:', err);
            return null;
        } finally {
            compilingPromise = null;
        }
    })();
    return compilingPromise;
}

// Pre-compile eagerly AND spin up the daemon so the first call to
// getFrontAppContext / traverseApp doesn't eat either the compile or
// the spawn cost. Fire-and-forget; failures are logged only.
export function warmProbeBinary(): void {
    ensureProbeBinary()
        .then(bin => {
            if (bin) initFocusedWindowDaemon(bin);
        })
        .catch(() => {});
}

// ── Types ─────────────────────────────────────────────────────

export interface FocusedElementData {
    value: string | null;
    textSelection: string | null;
}

export interface FrontAppContext {
    pid: number | null;
    appName: string | null;
    bundleId: string | null;
    /** Absolute path to the app bundle (e.g. /Applications/Safari.app). Used
     *  by main to fetch the app icon via Electron's app.getFileIcon. */
    appPath: string | null;
    windowTitle: string | null;
    /** Browser active-tab URL (only when bundleId matches a known browser). */
    url: string | null;
    focusedElement: FocusedElementData | null;
    permissionDenied: boolean;
    durationMs: number;
}

export interface TraversalResult {
    pid: number;
    windowTitle: string | null;
    /** AX-tree text dump, joined with newlines. Capped Swift-side at 8k; TS
     *  side may cap further via `maxChars`. */
    content: string;
    truncated: boolean;
    source: 'ax' | 'empty';
    durationMs: number;
}

// ── Phase 1: front-app context (fast) ─────────────────────────

export interface FrontAppContextOptions {
    timeoutMs?: number;
}

/**
 * Capture frontmost app + focused-element metadata. No AX tree walk — just
 * pid, names, titles, and any selected/focused text. Typically <100ms.
 *
 * On non-macOS returns null. Never throws.
 */
export async function getFrontAppContext(opts: FrontAppContextOptions = {}): Promise<FrontAppContext | null> {
    if (process.platform !== 'darwin') return null;

    const timeoutMs = opts.timeoutMs ?? 250;
    const start = Date.now();
    const remaining = (): number => Math.max(20, timeoutMs - (Date.now() - start));

    let permissionDenied = false;
    try {
        permissionDenied = !systemPreferences.isTrustedAccessibilityClient(false);
    } catch {
        /* ignore */
    }

    const probeBinary = await ensureProbeBinary();
    if (!probeBinary) {
        return {
            pid: null,
            appName: null,
            bundleId: null,
            appPath: null,
            windowTitle: null,
            url: null,
            focusedElement: null,
            permissionDenied,
            durationMs: Date.now() - start,
        };
    }

    // Fast path: use the daemon if it's alive — saves a spawn per call.
    // Fall back to spawn-per-request on any daemon error.
    type AxObj = {
        ok?: boolean;
        pid?: number;
        appName?: string;
        bundleId?: string;
        appPath?: string;
        windowTitle?: string;
        focusedValue?: string;
        selectedText?: string;
    };
    let axResult: AxObj | null = null;
    const daemon = getFocusedWindowDaemon();
    if (daemon) {
        try {
            const result = await daemon.send<AxObj>('front', {}, Math.max(remaining(), 500));
            axResult = { ok: true, ...(result ?? {}) };
        } catch {
            axResult = null;
        }
    }

    if (!axResult) {
        const r = await spawnWithTimeout(probeBinary, ['front'], null, remaining());
        if (r.code === 0 && !r.timedOut) {
            try {
                const obj = JSON.parse(r.stdout.trim()) as AxObj;
                if (obj.ok) axResult = obj;
            } catch {
                /* leave null */
            }
        }
    }

    let url: string | null = null;
    const bundleId = axResult?.bundleId ?? null;
    if (bundleId) {
        const script = browserScriptFor(bundleId);
        if (script) {
            const out = await runOsascript(script, Math.min(200, remaining()));
            if (out) {
                const tab = (out.split('\n')[0] ?? '').trim();
                const sep = tab.indexOf('\t');
                const u = sep >= 0 ? tab.slice(0, sep).trim() : tab.trim();
                if (u && /^https?:\/\//.test(u)) url = u;
            }
        }
    }

    if (!axResult) {
        return {
            pid: null,
            appName: null,
            bundleId,
            appPath: null,
            windowTitle: null,
            url,
            focusedElement: null,
            permissionDenied,
            durationMs: Date.now() - start,
        };
    }

    const focusedValue = (axResult.focusedValue ?? '').trim() || null;
    const textSelection = (axResult.selectedText ?? '').trim() || null;

    return {
        pid: axResult.pid ?? null,
        appName: (axResult.appName ?? '').trim() || null,
        bundleId: (axResult.bundleId ?? '').trim() || null,
        appPath: (axResult.appPath ?? '').trim() || null,
        windowTitle: (axResult.windowTitle ?? '').trim() || null,
        url,
        focusedElement: focusedValue || textSelection ? { value: focusedValue, textSelection } : null,
        permissionDenied,
        durationMs: Date.now() - start,
    };
}

// ── Phase 2: full AX traversal (slower) ───────────────────────

export interface TraverseAppOptions {
    timeoutMs?: number;
    maxChars?: number;
    /** Bundle ID of the target app — used to pick a specialized parser. */
    bundleId?: string | null;
    /** Active browser URL — used when the app is a browser, to pick
     *  a web-app-specific parser (e.g. ChatGPT web). */
    url?: string | null;
}

/**
 * Walk the focused window of `pid`'s AX tree and return the joined text.
 * Default budget is ~1s / 5000 chars. Returns null on non-macOS. Never
 * throws.
 *
 * Dispatch: if `bundleId`/`url` match a registered parser (terminal,
 * web-chat, messaging, …), we run the `traverse-tree` Swift mode
 * (structured node list) and hand it to the parser for cleanup.
 * Otherwise we fall back to the flat-text `traverse` mode.
 */
export async function traverseApp(pid: number, opts: TraverseAppOptions = {}): Promise<TraversalResult | null> {
    if (process.platform !== 'darwin') return null;
    if (!Number.isFinite(pid) || pid <= 0) return null;

    const timeoutMs = opts.timeoutMs ?? 1000;
    const start = Date.now();

    const probeBinary = await ensureProbeBinary();
    if (!probeBinary) return null;

    const parser = pickParser({ bundleId: opts.bundleId ?? null, url: opts.url ?? null });
    const daemon = getFocusedWindowDaemon();

    if (parser) {
        // Structured-tree mode + TS parser dispatch.
        type TreeResult = {
            windowTitle?: string;
            nodes?: Array<{ role: string; depth: number; text: string; url?: string }>;
            truncated?: boolean;
        };
        let treeObj: TreeResult | null = null;
        if (daemon) {
            try {
                treeObj = await daemon.send<TreeResult>('traverse-tree', { pid }, timeoutMs);
            } catch {
                treeObj = null;
            }
        }
        if (!treeObj) {
            const r = await spawnWithTimeout(probeBinary, ['traverse-tree', String(pid)], null, timeoutMs);
            if (r.code === 0 && !r.timedOut) {
                try {
                    const parsed = JSON.parse(r.stdout.trim()) as { ok: boolean } & TreeResult;
                    if (parsed.ok) treeObj = parsed;
                } catch {
                    /* fall through */
                }
            }
        }
        if (treeObj && Array.isArray(treeObj.nodes)) {
            const tree: AXTree = {
                windowTitle: (treeObj.windowTitle ?? '').trim() || null,
                nodes: treeObj.nodes,
                truncated: !!treeObj.truncated,
            };
            let content = parser(tree) ?? '';
            const maxChars = opts.maxChars ?? 5000;
            let truncated = !!treeObj.truncated;
            if (content.length > maxChars) {
                content = content.slice(-maxChars);
                truncated = true;
            }
            return {
                pid,
                windowTitle: tree.windowTitle,
                content,
                truncated,
                source: content ? 'ax' : 'empty',
                durationMs: Date.now() - start,
            };
        }
        // Parser was available but tree fetch failed → fall through to
        // flat-text mode below so we still return SOMETHING.
    }

    type FlatResult = { windowTitle?: string; text?: string; truncated?: boolean };
    let flatObj: FlatResult | null = null;
    if (daemon) {
        try {
            flatObj = await daemon.send<FlatResult>('traverse', { pid }, timeoutMs);
        } catch {
            flatObj = null;
        }
    }
    if (!flatObj) {
        const r = await spawnWithTimeout(probeBinary, ['traverse', String(pid)], null, timeoutMs);
        if (r.code !== 0 || r.timedOut) {
            return { pid, windowTitle: null, content: '', truncated: false, source: 'empty', durationMs: Date.now() - start };
        }
        try {
            const parsed = JSON.parse(r.stdout.trim()) as { ok: boolean } & FlatResult;
            if (parsed.ok) flatObj = parsed;
        } catch {
            /* leave null */
        }
    }

    let windowTitle: string | null = null;
    let content = '';
    let truncated = false;
    if (flatObj) {
        windowTitle = (flatObj.windowTitle ?? '').trim() || null;
        content = (flatObj.text ?? '').trim();
        truncated = !!flatObj.truncated;
    }

    const maxChars = opts.maxChars ?? 5000;
    if (content.length > maxChars) {
        content = content.slice(0, maxChars) + '\n…[truncated]';
        truncated = true;
    }

    return {
        pid,
        windowTitle,
        content,
        truncated,
        source: content ? 'ax' : 'empty',
        durationMs: Date.now() - start,
    };
}

// ── Legacy one-shot API (kept for server-side fallback path) ───
//
// Chains getFrontAppContext + traverseApp. Prefer the two-phase API for
// renderer pre-warm; this is mainly for the server's fromQuickChat
// fallback when the renderer didn't pre-warm (e.g. first-ever send).

export interface ProbeOptions {
    timeoutMs?: number;
    maxChars?: number;
}

export interface ProbeResult {
    app: { name: string | null; bundleId: string | null; pid: number | null };
    windowTitle: string | null;
    url: string | null;
    selectedText: string;
    text: string;
    truncated: boolean;
    source: 'ax' | 'browser' | 'partial' | 'empty';
    permissionDenied: boolean;
    durationMs: number;
}

export async function probeFocusedWindow(opts: ProbeOptions = {}): Promise<ProbeResult | null> {
    if (process.platform !== 'darwin') return null;
    const timeoutMs = opts.timeoutMs ?? 300;
    const start = Date.now();
    const remaining = (): number => Math.max(20, timeoutMs - (Date.now() - start));

    const front = await getFrontAppContext({ timeoutMs: Math.min(200, remaining()) });
    if (!front) {
        return null;
    }

    let traversal: TraversalResult | null = null;
    if (front.pid) {
        traversal = await traverseApp(front.pid, {
            timeoutMs: remaining(),
            maxChars: opts.maxChars ?? 5000,
            bundleId: front.bundleId,
            url: front.url,
        });
    }

    const text = traversal?.content ?? '';
    const truncated = traversal?.truncated ?? false;
    const axOk = !!traversal && traversal.source === 'ax' && text.length > 0;

    let source: ProbeResult['source'];
    if (axOk && text.length > 0) source = front.url ? 'browser' : 'ax';
    else if (front.url) source = 'browser';
    else if (traversal) source = 'partial';
    else source = 'empty';

    return {
        app: { name: front.appName, bundleId: front.bundleId, pid: front.pid },
        windowTitle: traversal?.windowTitle ?? front.windowTitle,
        url: front.url,
        selectedText: front.focusedElement?.textSelection ?? '',
        text,
        truncated,
        source,
        permissionDenied: front.permissionDenied,
        durationMs: Date.now() - start,
    };
}

// ── XML-tag formatter (Phase 2 precursor) ──────────────────────
//
// Renders captured context as LittleBird-style XML tags. The legacy
// markdown renderer stays around too (renderProbeAsMarkdown) for any
// callers we haven't migrated yet.

export interface HummingbirdContextInput {
    frontApp?: FrontAppContext | null;
    traversal?: TraversalResult | null;
}

/**
 * Render captured context into LittleBird-style XML tags. Returns null
 * when nothing useful was captured. Shape:
 *
 *   <front-app name="Finder" bundle-id="com.apple.finder" window="Downloads" url="https://..."/>
 *   <text-selection>"...highlighted text..."</text-selection>
 *   <context>
 *   ...AX tree dump...
 *   </context>
 */
export function renderHummingbirdContext(input: HummingbirdContextInput): string | null {
    const { frontApp, traversal } = input;
    const parts: string[] = [];

    if (frontApp) {
        const attrs: string[] = [];
        if (frontApp.appName) attrs.push(`name=${quoteAttr(frontApp.appName)}`);
        if (frontApp.bundleId) attrs.push(`bundle-id=${quoteAttr(frontApp.bundleId)}`);
        if (frontApp.windowTitle) attrs.push(`window=${quoteAttr(frontApp.windowTitle)}`);
        if (frontApp.url) attrs.push(`url=${quoteAttr(frontApp.url)}`);
        if (attrs.length > 0) parts.push(`<front-app ${attrs.join(' ')}/>`);

        const sel = frontApp.focusedElement?.textSelection;
        if (sel && sel.trim()) {
            const trimmed = sel.length > 1500 ? sel.slice(0, 1500) + '…' : sel;
            parts.push(`<text-selection>${escapeXml(trimmed)}</text-selection>`);
        }
    }

    if (traversal && traversal.content) {
        parts.push(`<context>\n${escapeXml(traversal.content)}\n</context>`);
    }

    if (parts.length === 0) return null;
    return parts.join('\n');
}

function quoteAttr(s: string): string {
    return `"${s.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;')}"`;
}

function escapeXml(s: string): string {
    return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
}

// ── Legacy markdown formatter (deprecated — use renderHummingbirdContext) ──

export function renderProbeAsMarkdown(probe: ProbeResult): string | null {
    if (probe.source === 'empty' && !probe.app.name) return null;

    const lines: string[] = [];
    lines.push('## Right now (live from focused window)');
    if (probe.app.name) {
        lines.push(`- **App**: ${probe.app.name}${probe.app.bundleId ? ` \`(${probe.app.bundleId})\`` : ''}`);
    }
    if (probe.windowTitle) lines.push(`- **Window**: ${probe.windowTitle}`);
    if (probe.url) lines.push(`- **URL**: ${probe.url}`);
    if (probe.selectedText) {
        const sel = probe.selectedText.slice(0, 800).replace(/\s+/g, ' ');
        lines.push(`- **Selected text**: ${sel}${probe.selectedText.length > 800 ? '…' : ''}`);
    }
    if (probe.text) {
        lines.push('', '### Visible content', '```text', probe.text, '```');
    }
    if (probe.source === 'empty') return null;

    lines.push('');
    lines.push("_(Captured live at message send. Use only when relevant to the user's question; don't echo it back unnecessarily.)_");
    return lines.join('\n');
}
