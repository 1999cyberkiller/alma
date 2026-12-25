import { spawnSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vitest';

// Astra's command stands beside Alma's in one terminal, so a hint that says
// `alma …` would run the other app's. `<command> --help` also finds its lines in
// the help text by the command's name, so the two must be spelled alike.
const cli = path.resolve(process.cwd(), 'bin/alma');
const src = readFileSync(cli, 'utf8');
const start = src.indexOf('const MAIN_HELP = `');
const help = src.slice(start, src.indexOf('`;', start));

describe('astra-app help', () => {
    it('never tells the user to run alma', () => {
        expect(help.split('\n').filter(l => /^ {2}alma\b/.test(l))).toEqual([]);
        expect(src.split('\n').filter(l => /Usage: alma\b|['"`]alma help['"`]/.test(l))).toEqual([]);
    });

    it.each(['board', 'cu', 'daemon', 'legion', 'send widget', 'thread spawn'])('%s --help prints its lines', words => {
        const r = spawnSync(process.execPath, [cli, ...words.split(' '), '--help'], {
            encoding: 'utf8',
            env: { ...process.env, ALMA_API_URL: 'http://127.0.0.1:9' }
        });
        expect(r.stdout).toContain(`Usage:\n  astra-app ${words}`);
    });
});
