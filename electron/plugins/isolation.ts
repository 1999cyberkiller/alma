/**
 * `astra-app lead spawn --isolated` makes a blind-review thread: nothing from
 * memory, the user's background or other threads goes into it, and nothing
 * from it may come out into what later agents see. Alma's own context
 * assembly honors that (server.ts `isolatedRun`), but a plugin heard every
 * turn anyway: a memory plugin (Nowledge Mem) recalled into the brief through
 * chat.message.willSend and synced the turns out through didReceive
 * (Discord: Been). So the hooks that hand a plugin what a conversation says
 * are not delivered for an isolated thread, and the plugin chat API does not
 * list or read one. What guards the turn still runs: tool.willExecute and
 * permission.request, the safety rules a blind review keeps.
 */
import type { HookName } from './hooks';

export const CONVERSATION_HOOKS: ReadonlySet<HookName> = new Set<HookName>([
    'chat.message.willSend',
    'chat.message.didReceive',
    'chat.subagent.didComplete',
    'chat.system.transform',
    'thread.created',
    'thread.activated',
    'tool.didExecute',
    'tool.onError',
]);

let lookup: (threadId: string) => boolean = () => false;

/** The server tells which threads are isolated (their metadata.isolated). */
export function setIsolatedThreadLookup(fn: (threadId: string) => boolean): void {
    lookup = fn;
}

export function isIsolatedThread(threadId: string | undefined | null): boolean {
    if (!threadId) return false;
    try {
        return lookup(threadId);
    } catch {
        return false;
    }
}

export function threadIdOf(input: unknown): string | undefined {
    if (!input || typeof input !== 'object') return undefined;
    const o = input as { threadId?: unknown; context?: { threadId?: unknown } };
    if (typeof o.threadId === 'string' && o.threadId) return o.threadId;
    const t = o.context?.threadId;
    return typeof t === 'string' && t ? t : undefined;
}

/** Whether this hook's input is about an isolated thread and must not reach plugins. */
export function withheldForIsolation(hookName: HookName, input: unknown): boolean {
    if (!CONVERSATION_HOOKS.has(hookName)) return false;
    const threadId = threadIdOf(input);
    if (!threadId || !isIsolatedThread(threadId)) return false;
    console.log(`[Plugins] isolated thread ${threadId}: ${hookName} not delivered to plugins`);
    return true;
}
