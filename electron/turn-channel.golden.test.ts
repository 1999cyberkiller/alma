/**
 * The differential golden for the Go port of turnChannel
 * (server-go/internal/turnprompt Channel): each source and groups-directory
 * fixture, with the system and dynamic parts as UTF-16 length and sha256.
 * The fixtures live in the golden too, so the Go test builds the same
 * directories. `TURN_PROMPT_GOLDEN_UPDATE=1` writes channel-golden.json;
 * otherwise the output must equal it.
 */
import crypto from 'crypto';
import fs from 'fs';
import os from 'os';
import path from 'path';
import { describe, expect, it } from 'vitest';

import { turnChannel } from './turn-channel';

const GOLDEN = path.join(__dirname, '..', 'server-go', 'internal', 'turnprompt', 'testdata', 'channel-golden.json');

interface Fixture {
    /** Files under ~/.config/astra-app/groups, contents as hex. */
    files?: Record<string, string>;
    /** Directories under it; [''] makes only the groups directory. */
    dirs?: string[];
}

const hex = (s: string) => Buffer.from(s, 'utf8').toString('hex');

const CASES: { source: string; fixture: Fixture }[] = [
    { source: 'telegram', fixture: {} },
    { source: 'telegram-group', fixture: {} },
    { source: 'weixin', fixture: {} },
    { source: 'feishu', fixture: {} },
    { source: 'discord', fixture: {} },
    { source: 'discord', fixture: { dirs: [''] } },
    {
        source: 'discord',
        fixture: {
            files: {
                'discord_123_2026-11-17.log': hex('a'),
                'discord_123_x.log': hex('b'),
                'discord_9.log': hex('c'),
                'discord_abc.txt': hex('d'),
                'notes.log': hex('e'),
                'README.md': hex('# Groups\n- 群 A (-1001) 😀\n'),
            },
            dirs: ['discord_77_dir.log'],
        },
    },
    { source: 'discord', fixture: { files: { 'README.md': 'efbbbf686920ff78c3' } } },
    { source: 'discord', fixture: { files: { 'discord_5.log': '' }, dirs: ['README.md'] } },
];

function build(fx: Fixture): string {
    const home = fs.mkdtempSync(path.join(os.tmpdir(), 'turn-channel-'));
    const groups = path.join(home, '.config', 'astra-app', 'groups');
    for (const d of fx.dirs ?? []) fs.mkdirSync(path.join(groups, d), { recursive: true });
    for (const [name, h] of Object.entries(fx.files ?? {})) {
        fs.mkdirSync(groups, { recursive: true });
        fs.writeFileSync(path.join(groups, name), Buffer.from(h, 'hex'));
    }
    return home;
}

const digest = (s: string) => ({ length: s.length, sha256: crypto.createHash('sha256').update(s).digest('hex') });

describe('turnChannel golden', () => {
    it('matches channel-golden.json', () => {
        const got =
            JSON.stringify(
                CASES.map(c => {
                    const home = build(c.fixture);
                    try {
                        const p = turnChannel(c.source, home);
                        return { ...c, system: digest(p.system), dynamic: digest(p.dynamic) };
                    } finally {
                        fs.rmSync(home, { recursive: true, force: true });
                    }
                }),
                null,
                2
            ) + '\n';
        if (process.env.TURN_PROMPT_GOLDEN_UPDATE === '1') fs.writeFileSync(GOLDEN, got);
        expect(got).toBe(fs.readFileSync(GOLDEN, 'utf8'));
    });
});
