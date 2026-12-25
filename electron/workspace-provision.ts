/**
 * A chat's own folder when its turn starts with none. The session folder
 * lives under Documents\Astra by default, which Windows Defender's Controlled
 * Folder Access may refuse to an app it doesn't know; the temporary folder
 * under Alma's data directory is outside the protected folders, so a turn
 * still gets somewhere to work (Discord: bang).
 */
export function provisionSessionWorkspaceOrTemporary<W>(session: () => W, temporary: () => W): W {
    try {
        return session();
    } catch (error) {
        console.error('[Workspace] Session workspace could not be created, using a temporary one:', error);
        try {
            return temporary();
        } catch (fallback) {
            throw new WorkspaceProvisionError(error, fallback);
        }
    }
}

/** Neither the session folder nor the temporary one could be made. */
export class WorkspaceProvisionError extends Error {
    constructor(
        readonly session: unknown,
        readonly temporary: unknown
    ) {
        super(errorText(session));
        this.name = 'WorkspaceProvisionError';
    }
}

function errorText(error: unknown): string {
    return error instanceof Error ? error.message : String(error);
}

/** The generation_error a turn ends with when it has no folder to work in. */
export function workspaceFailureText(error: unknown, platform: NodeJS.Platform = process.platform): string {
    const why = errorText(error);
    const denied = /\b(EPERM|EACCES)\b/.test(why);
    let text = `Alma couldn't create a folder for this chat: ${why}`;
    if (denied && platform === 'win32') {
        text +=
            '\nIf Windows Security has Controlled folder access turned on, allow Alma under Virus & threat protection → Ransomware protection → Allow an app through Controlled folder access, then send again.';
    } else if (denied) {
        text += '\nCheck that Alma may write to this folder, then send again.';
    }
    return text;
}
