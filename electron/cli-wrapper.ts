/**
 * Content of the `~/.local/bin/astra-app` shell wrapper on macOS / Linux.
 *
 * An AppImage mounts itself at a fresh `/tmp/.mount_Alma.XXXXXX` on every
 * launch and unmounts on quit, so the bun + CLI paths baked into the wrapper
 * only exist while that Alma process runs. Without a guard, running `alma`
 * after quitting failed with a bare "/tmp/.mount_Alma.../resources/bun/bun: No
 * such file or directory" (Discord report). The CLI talks to the running app's
 * API anyway, so the wrapper says so and points at the stable AppImage path.
 */
export function posixCliWrapperContent(bunPath: string, cliSource: string, appImagePath?: string): string {
    const run = `exec "${shellQuote(bunPath)}" "${shellQuote(cliSource)}" "$@"\n`;
    if (!appImagePath) return `#!/bin/bash\n${run}`;
    const appImage = shellQuote(appImagePath);
    return [
        '#!/bin/bash',
        `if [ ! -x "${shellQuote(bunPath)}" ]; then`,
        `    echo "alma: Alma is not running. Start it first: \\"${appImage}\\"" >&2`,
        `    echo "      App flags go to the AppImage itself, e.g. \\"${appImage}\\" --ozone-platform=x11" >&2`,
        '    exit 1',
        'fi',
        run,
    ].join('\n');
}

/** Escape for use inside a double-quoted bash string. */
function shellQuote(value: string): string {
    return value.replace(/[\\"$`]/g, c => `\\${c}`);
}
