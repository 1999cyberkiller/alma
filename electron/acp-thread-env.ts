/**
 * Which conversation (and which turn) a command run by an ACP agent belongs to.
 *
 * Alma's own bash tool puts ALMA_THREAD_ID / ALMA_MESSAGE_ID into each
 * command's env. An ACP agent (codex-acp, Claude Code via ACP) runs commands
 * itself — Alma advertises no ACP `terminal` capability — so they inherit the
 * agent's env, which is fixed when Alma spawns it: codex-acp → codex
 * app-server → `zsh -lc …`. Without anything there, `astra-app herdr new` ran
 * thread-less and was not followed, and `astra-app herdr follow` failed with
 * not_followed even from the main conversation (Discord: jplay0647).
 *
 * One agent process serves one conversation: acp-session-manager keys
 * sessions by `threadId:providerId` and spawns an agent for each. So the
 * thread id goes into the spawn env. The turn changes while the process
 * lives on, so the in-flight message id cannot: it goes into a small file the
 * manager rewrites when a prompt starts (and clears when it ends), named by
 * ALMA_TURN_FILE in the env. `bin/alma` reads it to fill ALMA_MESSAGE_ID.
 */
import { createHash } from 'node:crypto';
import { mkdirSync, renameSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';

export const ACP_TURN_FILE_ENV = 'ALMA_TURN_FILE';

export interface AcpTurnState {
    threadId: string;
    /** The assistant message of the turn in flight; absent between turns. */
    messageId?: string;
}

export function defaultAcpTurnDir(): string {
    return path.join(os.tmpdir(), 'astra-app-acp-turns');
}

/** One file per session (thread × provider); the key is hashed so any id is a safe name. */
export function acpTurnFilePath(sessionKey: string, dir: string = defaultAcpTurnDir()): string {
    const name = createHash('sha256').update(sessionKey).digest('hex').slice(0, 32);
    return path.join(dir, `${name}.json`);
}

/** The env a session's agent is spawned with, on top of buildAcpEnv's. */
export function acpThreadEnv(threadId: string, turnFile: string, apiPort: string | undefined = process.env.API_SERVER_PORT): Record<string, string> {
    const env: Record<string, string> = { ALMA_THREAD_ID: threadId, [ACP_TURN_FILE_ENV]: turnFile };
    if (apiPort) env.ALMA_API_URL = `http://localhost:${apiPort}`;
    return env;
}

/** Atomic (write + rename) so a command reading it never sees half a file. Best-effort. */
export function writeAcpTurnState(file: string, state: AcpTurnState): boolean {
    try {
        mkdirSync(path.dirname(file), { recursive: true, mode: 0o700 });
        const tmp = `${file}.${process.pid}.tmp`;
        const body: AcpTurnState = { threadId: state.threadId };
        if (state.messageId) body.messageId = state.messageId;
        writeFileSync(tmp, JSON.stringify(body), { mode: 0o600 });
        renameSync(tmp, file);
        return true;
    } catch {
        return false;
    }
}

export function removeAcpTurnFile(file: string | undefined): void {
    if (!file) return;
    try {
        rmSync(file, { force: true });
    } catch {
        /* best-effort */
    }
}

/**
 * The turn a prompt belongs to, from the tool-hooks context the chat turn sets
 * before streamText (the same one Alma's bash tool reads). A context for a
 * different thread is not this session's turn.
 */
export function turnStateFor(sessionThreadId: string, ctx: { threadId?: string; messageId?: string } | null | undefined): AcpTurnState {
    const messageId = ctx?.messageId && (!ctx.threadId || ctx.threadId === sessionThreadId) ? ctx.messageId : undefined;
    return messageId ? { threadId: sessionThreadId, messageId } : { threadId: sessionThreadId };
}
