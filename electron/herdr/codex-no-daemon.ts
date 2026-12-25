import { execFile } from 'child_process';

/**
 * Codex 0.172+ runs its commands in a shared app-server daemon, whose
 * environment is the first chat's: a Codex herdr started then ran its
 * commands outside its pane (an `astra-app swarm` member spoke as another chat;
 * Discord: T_KMO), and herdr missed its turns (Discord: lzyleo.).
 * --no-daemon keeps each Codex in its own pane. Only a codex that lists the
 * flag gets it: an older one refuses unknown flags.
 */
let codexNoDaemon: Promise<boolean> | null = null;
export function probeCodexNoDaemon(): Promise<boolean> {
    codexNoDaemon ??= new Promise(resolve => {
        execFile('codex', ['--help'], { timeout: 8_000, windowsHide: true, shell: process.platform === 'win32' }, (err, out) => {
            resolve(!err && /--no-daemon\b/.test(String(out)));
        });
    });
    return codexNoDaemon;
}
