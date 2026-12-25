import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { afterAll, describe, expect, it, vi } from 'vitest';

// The archive directory hangs off the home directory; keep it in a temp dir.
const home = vi.hoisted(() => {
    const dir = `${process.env.TMPDIR ?? '/tmp'}/alma-overflow-home-${process.pid}`;
    process.env.HOME = dir;
    return dir;
});

// A remote host that has no such file: anything routed there fails.
vi.mock('../remote/workspaceFs', () => ({
    wfsReadFile: vi.fn(async () => {
        throw Object.assign(new Error('ENOENT'), { code: 'ENOENT' });
    }),
    assertWorkspaceFileExists: vi.fn(async () => {
        throw new Error('File does not exist.');
    }),
}));

import { spillOverflow } from './overflowStore';
import { readTool } from './read';
import { runWithWorkspace } from './utils';

describe('Read on an overflow archive', () => {
    afterAll(async () => {
        await fs.rm(home, { recursive: true, force: true });
    });

    it('opens the local archive even when the thread workspace is on a remote host', async () => {
        const content = Array.from({ length: 300 }, (_, i) => `line ${i + 1} of the fetched README`).join('\n');
        const spill = spillOverflow({ toolName: 'WebFetch', fieldKey: 'markdown', content });
        expect(spill).not.toBeNull();
        expect(path.dirname(spill!.path)).toBe(path.join(os.homedir(), '.config', 'astra-app', 'tool-overflow'));

        const execute = readTool.execute!;
        const result = (await runWithWorkspace(
            '/home/remote/project',
            () => execute({ file_path: spill!.path, offset: 120, limit: 2 }, { toolCallId: 't', messages: [] } as never),
            'ssh-host'
        )) as { content: string };
        expect(result.content).toContain('line 120 of the fetched README');
        expect(result.content).toContain('line 121 of the fetched README');
        expect(result.content).not.toContain('line 122 of');
    });
});
