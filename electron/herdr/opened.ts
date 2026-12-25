/**
 * The workspaces `astra-app herdr new` opened itself (it found none for the
 * folder), so `astra-app herdr close` may close the workspace along with its
 * last chat, and never one the user had open already. A bare array of
 * workspace ids in <DataDir>/herdr/opened-workspaces.json; the Go server's
 * task route (server-go/internal/herdr/task.go) adds to the same file.
 *
 * The same shape keeps the chats `astra-app herdr new` opened for a task
 * (spawned-chats.json, pane ids): their agents quit soon after the task is
 * over (sleep.ts reapLimit), where a chat the user opened waits longer.
 */
import fs from 'fs';
import path from 'path';

/** At most this many ids are kept: the oldest go first. */
const MAX = 200;

/** The chats `astra-app herdr new` opened for a task, in the herdr data folder (Go's task route writes it too). */
export const SPAWNED_FILE = 'spawned-chats.json';
/** At most this many are remembered: the oldest go first. */
export const SPAWNED_MAX = 500;

export function readOpened(file: string): string[] {
    try {
        const v = JSON.parse(fs.readFileSync(file, 'utf8')) as unknown;
        return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string' && x !== '') : [];
    } catch {
        return [];
    }
}

function write(file: string, ids: string[]): void {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    const tmp = `${file}.${process.pid}.tmp`;
    fs.writeFileSync(tmp, JSON.stringify(ids));
    fs.renameSync(tmp, file);
}

export function markOpened(file: string, workspaceId: string, max = MAX): void {
    if (!workspaceId) return;
    const ids = readOpened(file).filter(x => x !== workspaceId);
    ids.push(workspaceId);
    write(file, ids.slice(-max));
}

export function forgetOpened(file: string, workspaceId: string): void {
    const ids = readOpened(file);
    if (ids.includes(workspaceId)) write(file, ids.filter(x => x !== workspaceId));
}

/** Drops the ids `gone` says are gone; the file is rewritten only when one was. */
export function pruneOpened(file: string, gone: (id: string) => boolean): string[] {
    const ids = readOpened(file);
    const left = ids.filter(x => !gone(x));
    if (left.length !== ids.length) write(file, left);
    return left;
}
