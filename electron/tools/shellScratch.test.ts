/**
 * Children must not litter the user's home directory.
 *
 * A user found 204 stale `~/tmpXXXXXXXX/Astra.app` shells: a Python child
 * process (the 8-char `[a-z0-9_]` name is `tempfile.mkdtemp`'s signature, not
 * Node's) fabricating stub bundles to borrow Alma's TCC identity. Python falls
 * back to `os.getcwd()` when it has no usable temp dir — and Alma spawned
 * shells with cwd set to the home directory and no TMPDIR of its own, so home
 * is where they landed. macOS never garbage-collects it; Time Machine and
 * iCloud both replicate it.
 *
 * Alma cannot control what a child writes. It can control where the child is
 * standing and where its temp dir points, which is what these lock down.
 */

import { describe, expect, it, beforeAll, afterAll } from 'vitest';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const sandbox = fs.mkdtempSync(path.join(os.tmpdir(), 'alma-scratch-test-'));

beforeAll(() => {
    process.env.ALMA_USER_DATA_DIR = sandbox;
});

afterAll(() => {
    delete process.env.ALMA_USER_DATA_DIR;
    fs.rmSync(sandbox, { recursive: true, force: true });
});

describe('spawned shells get a temp dir Alma owns', () => {
    // One test, one call: the sweep deliberately runs once per app run, so
    // leftovers have to be in place before the first shell launches — which is
    // exactly the real sequence (app starts, scratch holds last week's
    // droppings, first child spawns).
    it('points TMPDIR at an Alma-owned dir and sweeps week-old leftovers on the way', async () => {
        const scratch = path.join(sandbox, 'scratch');
        fs.mkdirSync(scratch, { recursive: true });
        const stale = path.join(scratch, 'tmp_stale01');
        const fresh = path.join(scratch, 'tmp_fresh01');
        fs.mkdirSync(stale, { recursive: true });
        fs.mkdirSync(fresh, { recursive: true });
        const eightDaysAgo = new Date(Date.now() - 8 * 24 * 60 * 60 * 1000);
        fs.utimesSync(stale, eightDaysAgo, eightDaysAgo);

        const { getEnhancedEnv } = await import('./shellManager');
        const env = getEnhancedEnv();

        for (const key of ['TMPDIR', 'TMP', 'TEMP'] as const) {
            expect(env[key], `${key} must be set`).toBeTruthy();
            expect(env[key]).toContain(sandbox);
            // The whole point: never the bare home directory.
            expect(env[key]).not.toBe(os.homedir());
        }
        expect(fs.existsSync(env.TMPDIR!)).toBe(true);

        expect(fs.existsSync(stale), 'a week-old leftover should be swept').toBe(false);
        expect(fs.existsSync(fresh), 'a fresh entry belongs to a live run').toBe(true);
        // Cold-importing the shell/tool graph can exceed Vitest's 5s default on
        // a busy build host; the scratch ownership assertions remain unchanged.
    }, 20_000);

    it('drops __CFBundleIdentifier so child tools do not check in under Alma in the Dock', async () => {
        const prev = process.env.__CFBundleIdentifier;
        process.env.__CFBundleIdentifier = 'me.cyberkiller1999.astra.desk';
        try {
            const { getEnhancedEnv } = await import('./shellManager');
            const env = getEnhancedEnv();
            expect(env.__CFBundleIdentifier).toBeUndefined();
            expect(env.PATH).toBeTruthy();
        } finally {
            if (prev === undefined) delete process.env.__CFBundleIdentifier;
            else process.env.__CFBundleIdentifier = prev;
        }
    });
});
