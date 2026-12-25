import { describe, expect, it } from 'vitest';
import { terminalEnv } from './terminalEnv';

describe('terminal locale (Discord: ylorn)', () => {
    it('gives a terminal started without a locale UTF-8, so non-ASCII file names are not printed as ?', () => {
        const env = terminalEnv({ HOME: '/Users/a', PATH: '/bin' });
        expect(env.LANG).toBe('en_US.UTF-8');
        expect(env.TERM).toBe('xterm-256color');
        expect(env.HOME).toBe('/Users/a');
    });

    it('keeps a UTF-8 locale the user has', () => {
        expect(terminalEnv({ LANG: 'zh_CN.UTF-8' }).LANG).toBe('zh_CN.UTF-8');
        expect(terminalEnv({ LANG: 'C', LC_CTYPE: 'ja_JP.utf8' }).LANG).toBe('C');
    });

    it('keeps the language of a non-UTF-8 locale but switches it to UTF-8', () => {
        const env = terminalEnv({ LANG: 'zh_CN.GB2312', LC_CTYPE: 'C' });
        expect(env.LANG).toBe('zh_CN.UTF-8');
        expect(env.LC_CTYPE).toBe('zh_CN.UTF-8');
        expect(terminalEnv({ LANG: 'C' }).LANG).toBe('en_US.UTF-8');
    });

    it('leaves an LC_ALL the user set', () => {
        expect(terminalEnv({ LC_ALL: 'C' })).toEqual({ LC_ALL: 'C', TERM: 'xterm-256color' });
    });

    it('drops __CFBundleIdentifier so child processes do not check in as Alma in the Dock', () => {
        const env = terminalEnv({ HOME: '/Users/a', __CFBundleIdentifier: 'me.cyberkiller1999.astra.desk' });
        expect(env.__CFBundleIdentifier).toBeUndefined();
        expect(env.HOME).toBe('/Users/a');
    });
});
