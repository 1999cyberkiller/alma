/**
 * Per-platform folders that used to be built from macOS conventions on every
 * OS (alma-releases#122: "~/Library/Application Support/Alma" and "~/alma"
 * appearing in $HOME on Linux). Pure functions of their inputs so tests can
 * pin each platform without faking process.platform.
 */

import path from 'node:path';

/**
 * Alma's config folder when no Electron/headless `app` is at hand (the
 * standalone computer-use MCP bridge): ALMA_DATA_DIR, the macOS
 * Application Support folder, %APPDATA%\alma, or $XDG_CONFIG_HOME/alma
 * (~/.config/astra-app) — the folder the native app and Electron use on Linux.
 */
export function almaConfigDir(platform: NodeJS.Platform, home: string, env: Record<string, string | undefined>): string {
    if (env.ALMA_DATA_DIR) return env.ALMA_DATA_DIR;
    if (platform === 'darwin') return path.join(home, 'Library', 'Application Support', 'astra-app');
    if (platform === 'win32') return path.join(env.APPDATA || path.join(home, 'AppData', 'Roaming'), 'astra-app');
    return path.join(env.XDG_CONFIG_HOME || path.join(home, '.config'), 'astra-app');
}

/**
 * Folder the computer-use daemon socket lives in. macOS keeps the folder it
 * always used (the Swift helper and the native app meet there); every other
 * OS has no helper at all, so the socket path only has to stay out of a
 * macOS-shaped folder in $HOME — Alma's own data dir is used.
 */
export function computerUseSocketDir(platform: NodeJS.Platform, home: string, dataDir: () => string): string {
    if (platform === 'darwin') return path.join(home, 'Library', 'Application Support', 'astra-app');
    return dataDir();
}

/**
 * Folder the Chrome relay extension is copied to for "Load unpacked".
 *
 * macOS and Windows keep the visible ~/astra-app/chrome-extension — easy to find
 * in the folder picker, and the folder existing installs point Chrome at.
 * On Linux (and other XDG systems) it lives in Alma's data dir (~/.config/astra-app/chrome-extension),
 * except that a copy already in ~/astra-app/chrome-extension keeps being used:
 * Chrome remembers an unpacked extension by its folder, so moving it would
 * silently unload the user's extension.
 */
export function chromeExtensionDir(
    platform: NodeJS.Platform,
    home: string,
    dataDir: () => string,
    exists: (p: string) => boolean
): string {
    const legacy = path.join(home, 'astra-app', 'chrome-extension');
    if (platform === 'darwin' || platform === 'win32') return legacy;
    if (exists(path.join(legacy, 'manifest.json'))) return legacy;
    return path.join(dataDir(), 'chrome-extension');
}
