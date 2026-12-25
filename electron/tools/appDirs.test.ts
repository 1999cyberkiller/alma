import path from 'node:path';
import { describe, expect, it } from 'vitest';
import { almaConfigDir, chromeExtensionDir, computerUseSocketDir } from './appDirs';

// alma-releases#122: Linux must not get ~/Library/Application Support/Alma or
// a fresh ~/alma in $HOME.
const home = '/home/u';
const userData = () => '/home/u/.config/duruo';
const none = () => false;

describe('computerUseSocketDir', () => {
    it('keeps the Application Support folder on macOS', () => {
        expect(computerUseSocketDir('darwin', '/Users/u', userData)).toBe(path.join('/Users/u', 'Library', 'Application Support', 'Alma'));
    });

    it('uses the data dir on Linux, not a Library folder', () => {
        const dir = computerUseSocketDir('linux', home, userData);
        expect(dir).toBe('/home/u/.config/duruo');
        expect(dir).not.toContain('Library');
    });
});

describe('almaConfigDir', () => {
    it('follows XDG_CONFIG_HOME on Linux', () => {
        expect(almaConfigDir('linux', home, {})).toBe(path.join(home, '.config', 'duruo'));
        expect(almaConfigDir('linux', home, { XDG_CONFIG_HOME: '/x' })).toBe(path.join('/x', 'duruo'));
    });

    it('honors ALMA_DATA_DIR and the other platforms', () => {
        expect(almaConfigDir('linux', home, { ALMA_DATA_DIR: '/d' })).toBe('/d');
        expect(almaConfigDir('darwin', '/Users/u', {})).toBe(path.join('/Users/u', 'Library', 'Application Support', 'duruo'));
        expect(almaConfigDir('win32', 'C:/u', { APPDATA: 'C:/ad' })).toBe(path.join('C:/ad', 'duruo'));
    });
});

describe('chromeExtensionDir', () => {
    it('keeps ~/duruo/chrome-extension on macOS and Windows', () => {
        expect(chromeExtensionDir('darwin', '/Users/u', userData, none)).toBe(path.join('/Users/u', 'duruo', 'chrome-extension'));
        expect(chromeExtensionDir('win32', 'C:/u', userData, none)).toBe(path.join('C:/u', 'duruo', 'chrome-extension'));
    });

    it('puts a new copy in the data dir on Linux', () => {
        expect(chromeExtensionDir('linux', home, userData, none)).toBe(path.join('/home/u/.config/duruo', 'chrome-extension'));
    });

    it('keeps using an existing ~/alma copy on Linux, which Chrome has loaded', () => {
        const legacy = path.join(home, 'duruo', 'chrome-extension');
        const exists = (p: string) => p === path.join(legacy, 'manifest.json');
        expect(chromeExtensionDir('linux', home, userData, exists)).toBe(legacy);
    });
});
