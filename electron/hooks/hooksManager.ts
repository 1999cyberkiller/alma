/**
 * File-based Hooks Manager
 *
 * Loads hook configuration from ~/.config/astra-app/hooks.json and registers
 * shell-command handlers into the existing PluginHooksRegistry.
 * Watches the config file for external changes and auto-reloads.
 *
 * Shell command protocol (similar to Claude Code):
 * - JSON input is sent on stdin
 * - Exit code 0 = allow/continue
 * - Exit code 2 = block/cancel
 * - stdout can optionally contain JSON: { decision, reason, updatedInput }
 */

import * as fs from 'fs';
import * as path from 'path';
import { app } from '../headless/electron-shim';
import { spawn } from 'child_process';
import { pluginHooks, type HookName, type HookHandler } from '../plugins/hooks';
import type { Disposable } from '../plugins/types';

// ============================================================================
// Types
// ============================================================================

export interface HookCommandConfig {
    type: 'command';
    command: string;
    timeout?: number; // ms, default 10000
    enabled?: boolean; // default true
}

export interface HookRuleConfig {
    matcher?: string; // regex pattern, default ".*"
    hooks: HookCommandConfig[];
}

export interface HooksConfig {
    hooks: Partial<Record<string, HookRuleConfig[]>>;
}

export interface HooksConfigResponse {
    config: HooksConfig;
    configPath: string;
}

interface HookExecutionResult {
    exitCode: number;
    stdout: string;
    stderr: string;
    decision?: 'allow' | 'block';
    reason?: string;
    updatedInput?: Record<string, unknown>;
    timedOut?: boolean;
}

// ============================================================================
// Constants
// ============================================================================

const HOOKS_PLUGIN_ID = '__file-hooks__';
const DEFAULT_TIMEOUT = 10000;
const CONFIG_FILE_NAME = 'hooks.json';
const DEBOUNCE_MS = 300;

// ============================================================================
// HooksManager
// ============================================================================

class HooksManager {
    private configPath: string;
    private config: HooksConfig = { hooks: {} };
    private disposables: Disposable[] = [];
    private watcher: fs.FSWatcher | null = null;
    private initialized = false;
    private reloadTimer: ReturnType<typeof setTimeout> | null = null;

    constructor() {
        this.configPath = path.join(app.getPath('home'), '.config', 'astra-app', CONFIG_FILE_NAME);
    }

    // ========================================================================
    // Public API
    // ========================================================================

    getConfigPath(): string {
        return this.configPath;
    }

    getConfig(): HooksConfig {
        return this.config;
    }

    async initialize(): Promise<void> {
        if (this.initialized) return;
        this.loadConfig();
        this.registerHooks();
        this.startWatching();
        this.initialized = true;
        console.log('[Hooks] Initialized file-based hooks manager');
    }

    saveConfig(config: HooksConfig): void {
        const configDir = path.dirname(this.configPath);
        if (!fs.existsSync(configDir)) {
            fs.mkdirSync(configDir, { recursive: true });
        }
        fs.writeFileSync(this.configPath, JSON.stringify(config, null, 2), 'utf-8');
        // Reload after saving (the file watcher will also trigger, but we do it
        // explicitly for immediate effect and to avoid race conditions)
        this.applyConfig(config);
    }

    /**
     * saveConfig after its write: the Go server (server-go PLAN.md "B33")
     * writes hooks.json itself and then calls this through its bridge.
     */
    applyConfig(config: HooksConfig): void {
        this.unregisterAll();
        this.config = config;
        this.registerHooks();
        console.log('[Hooks] Config saved and reloaded');
    }

    reload(): void {
        console.log('[Hooks] Reloading config...');
        this.unregisterAll();
        this.loadConfig();
        this.registerHooks();
    }

    dispose(): void {
        this.unregisterAll();
        if (this.watcher) {
            this.watcher.close();
            this.watcher = null;
        }
        if (this.reloadTimer) {
            clearTimeout(this.reloadTimer);
            this.reloadTimer = null;
        }
        this.initialized = false;
    }

    // ========================================================================
    // Private: Config loading
    // ========================================================================

    private loadConfig(): void {
        try {
            if (fs.existsSync(this.configPath)) {
                const content = fs.readFileSync(this.configPath, 'utf-8');
                this.config = JSON.parse(content);
                if (!this.config.hooks) {
                    this.config.hooks = {};
                }
                console.log(`[Hooks] Loaded config with ${Object.keys(this.config.hooks).length} hook events`);
            } else {
                this.config = { hooks: {} };
                console.log('[Hooks] No config file found, using empty config');
            }
        } catch (error) {
            console.error('[Hooks] Error reading config:', error);
            this.config = { hooks: {} };
        }
    }

    // ========================================================================
    // Private: Hook registration
    // ========================================================================

    private registerHooks(): void {
        for (const [hookName, rules] of Object.entries(this.config.hooks)) {
            if (!rules || !Array.isArray(rules)) continue;

            for (const rule of rules) {
                const enabledCommands = (rule.hooks || []).filter(h => h.enabled !== false);
                if (enabledCommands.length === 0) continue;

                const handler = this.createHandler(hookName as HookName, rule.matcher || '.*', enabledCommands);

                const disposable = pluginHooks.register(
                    HOOKS_PLUGIN_ID,
                    hookName as HookName,
                    handler,
                    { priority: -10 } // Lower priority than plugin hooks
                );
                this.disposables.push(disposable);
            }
        }

        const totalHandlers = this.disposables.length;
        if (totalHandlers > 0) {
            console.log(`[Hooks] Registered ${totalHandlers} file-based hook handlers`);
        }
    }

    private unregisterAll(): void {
        for (const d of this.disposables) {
            d.dispose();
        }
        this.disposables = [];
    }

    // ========================================================================
    // Private: File watching
    // ========================================================================

    private startWatching(): void {
        const dir = path.dirname(this.configPath);
        if (!fs.existsSync(dir)) {
            fs.mkdirSync(dir, { recursive: true });
        }

        try {
            // Watch the directory for the config file (more reliable than watching the file directly)
            this.watcher = fs.watch(dir, { persistent: false }, (_eventType, filename) => {
                if (filename === CONFIG_FILE_NAME) {
                    this.debouncedReload();
                }
            });
            this.watcher.on('error', err => {
                console.warn('[Hooks] File watcher error:', err.message);
            });
        } catch {
            console.warn('[Hooks] Could not start file watcher');
        }
    }

    private debouncedReload(): void {
        if (this.reloadTimer) {
            clearTimeout(this.reloadTimer);
        }
        this.reloadTimer = setTimeout(() => {
            this.reloadTimer = null;
            this.reload();
        }, DEBOUNCE_MS);
    }

    // ========================================================================
    // Private: Handler creation
    // ========================================================================

    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    private createHandler(hookName: HookName, matcherPattern: string, commands: HookCommandConfig[]): HookHandler<any> {
        let regex: RegExp;
        try {
            regex = new RegExp(matcherPattern);
        } catch {
            console.error(`[Hooks] Invalid matcher regex: ${matcherPattern}`);
            regex = /^$/; // Never match
        }

        // eslint-disable-next-line @typescript-eslint/no-explicit-any
        return async (input: any, output: any) => {
            const matchTarget = this.getMatchTarget(hookName, input);
            if (matchTarget !== null && !regex.test(matchTarget)) {
                return; // Matcher doesn't match, skip
            }

            for (const cmd of commands) {
                try {
                    const result = await this.executeCommand(cmd.command, { hook: hookName, input, matcher: matchTarget }, cmd.timeout ?? DEFAULT_TIMEOUT);

                    this.applyResult(hookName, result, output);

                    // If blocked, stop processing further commands in this rule
                    if (result.exitCode === 2 || result.decision === 'block') {
                        break;
                    }
                } catch (error) {
                    console.error(`[Hooks] Error executing command for ${hookName}:`, error);
                }
            }
        };
    }

    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    private getMatchTarget(hookName: HookName, input: any): string | null {
        if (hookName.startsWith('tool.')) {
            return input?.tool ?? null;
        }
        if (hookName === 'chat.message.willSend') {
            return input?.content ?? null;
        }
        // For other hooks, match against empty string (always matches ".*")
        return '';
    }

    // ========================================================================
    // Private: Command execution
    // ========================================================================

    private executeCommand(command: string, stdinData: object, timeout: number): Promise<HookExecutionResult> {
        return new Promise(resolve => {
            let stdout = '';
            let stderr = '';
            let timedOut = false;
            let resolved = false;
            let timeoutId: ReturnType<typeof setTimeout> | null = null;
            let killId: ReturnType<typeof setTimeout> | null = null;

            // Use shell to support pipes, redirects, etc.
            const child = spawn('sh', ['-c', command], {
                env: {
                    ...process.env,
                    ALMA_HOOK: 'true',
                },
                stdio: ['pipe', 'pipe', 'pipe'],
            });

            if (timeout > 0) {
                timeoutId = setTimeout(() => {
                    timedOut = true;
                    try {
                        child.kill('SIGTERM');
                    } catch {
                        // ignore
                    }

                    // If the process doesn't exit promptly, force kill.
                    killId = setTimeout(() => {
                        try {
                            child.kill('SIGKILL');
                        } catch {
                            // ignore
                        }
                    }, 500);
                }, timeout);
            }

            child.stdout?.on('data', (data: Buffer) => {
                stdout += data.toString();
                // Cap at 1MB
                if (stdout.length > 1024 * 1024) {
                    stdout = stdout.slice(0, 1024 * 1024);
                }
            });

            child.stderr?.on('data', (data: Buffer) => {
                stderr += data.toString();
                if (stderr.length > 1024 * 1024) {
                    stderr = stderr.slice(0, 1024 * 1024);
                }
            });

            child.on('error', error => {
                if (!resolved) {
                    resolved = true;
                    if (timeoutId) clearTimeout(timeoutId);
                    if (killId) clearTimeout(killId);
                    console.error(`[Hooks] Command error: ${error.message}`);
                    resolve({
                        exitCode: 1,
                        stdout,
                        stderr: stderr || error.message,
                        timedOut: false,
                    });
                }
            });

            child.on('close', (code, signal) => {
                if (!resolved) {
                    resolved = true;
                    if (timeoutId) clearTimeout(timeoutId);
                    if (killId) clearTimeout(killId);
                    if (signal === 'SIGTERM' || signal === 'SIGKILL') timedOut = true;

                    let decision: 'allow' | 'block' | undefined;
                    let reason: string | undefined;
                    let updatedInput: Record<string, unknown> | undefined;

                    // Try to parse the last non-empty stdout line as JSON
                    const lines = stdout
                        .split(/\r?\n/)
                        .map(line => line.trim())
                        .filter(Boolean);
                    for (let i = lines.length - 1; i >= 0; i--) {
                        try {
                            const parsed: unknown = JSON.parse(lines[i]);
                            if (!parsed || typeof parsed !== 'object') continue;

                            const record = parsed as Record<string, unknown>;
                            const parsedDecision = record.decision;
                            if (parsedDecision === 'allow' || parsedDecision === 'block') decision = parsedDecision;

                            const parsedReason = record.reason;
                            if (typeof parsedReason === 'string') reason = parsedReason;

                            const parsedUpdatedInput = record.updatedInput;
                            if (parsedUpdatedInput && typeof parsedUpdatedInput === 'object') {
                                updatedInput = parsedUpdatedInput as Record<string, unknown>;
                            }

                            break;
                        } catch {
                            // Not JSON, keep searching upwards
                        }
                    }

                    if (stderr.trim()) {
                        console.warn(`[Hooks] Command stderr: ${stderr.trim()}`);
                    }

                    resolve({
                        exitCode: code ?? 1,
                        stdout,
                        stderr,
                        decision,
                        reason,
                        updatedInput,
                        timedOut,
                    });
                }
            });

            // Write JSON input to stdin
            if (child.stdin) {
                const inputStr = JSON.stringify(stdinData);
                child.stdin.write(inputStr);
                child.stdin.end();
            }
        });
    }

    // ========================================================================
    // Private: Result application
    // ========================================================================

    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    private applyResult(hookName: HookName, result: HookExecutionResult, output: any): void {
        if (!output) return;

        const blocked = result.exitCode === 2 || result.decision === 'block';

        if (result.timedOut) {
            console.warn(`[Hooks] Command timed out for ${hookName}`);
            return;
        }

        // Apply cancellation for hooks that support it
        if (blocked) {
            if (hookName === 'tool.willExecute' || hookName === 'chat.message.willSend' || hookName === 'app.willQuit') {
                output.cancel = true;
                if (result.reason) {
                    console.log(`[Hooks] Blocked ${hookName}: ${result.reason}`);
                }
            }
        }

        // Apply updated input
        if (result.updatedInput) {
            if (hookName === 'tool.willExecute' && result.updatedInput.args) {
                output.args = result.updatedInput.args;
            }
            if (hookName === 'chat.message.willSend' && result.updatedInput.content) {
                output.content = result.updatedInput.content;
            }
            if (hookName === 'chat.message.willSend' && Array.isArray(result.updatedInput.parts)) {
                output.parts = result.updatedInput.parts;
            }
            if (hookName === 'tool.didExecute' && result.updatedInput.result !== undefined) {
                output.result = result.updatedInput.result;
            }
            if (hookName === 'chat.system.transform' && result.updatedInput.systemPrompt) {
                output.systemPrompt = result.updatedInput.systemPrompt;
            }
            if (hookName === 'chat.params.transform' && result.updatedInput.params) {
                output.params = result.updatedInput.params;
            }
        }
    }
}

// Singleton
export const hooksManager = new HooksManager();
