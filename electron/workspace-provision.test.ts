import { describe, expect, it } from 'vitest';
import { provisionSessionWorkspaceOrTemporary, WorkspaceProvisionError, workspaceFailureText } from './workspace-provision';

const eperm = () => {
    throw Object.assign(new Error("EPERM: operation not permitted, mkdir 'C:\\Users\\a\\Documents\\Astra\\2026-12-10'"), { code: 'EPERM' });
};

describe('provisionSessionWorkspaceOrTemporary (Discord: bang)', () => {
    it('uses the session folder when it can be made', () => {
        expect(
            provisionSessionWorkspaceOrTemporary(
                () => 'session',
                () => 'temp'
            )
        ).toBe('session');
    });

    it('falls back to a temporary folder when the session folder is refused', () => {
        expect(provisionSessionWorkspaceOrTemporary(eperm, () => 'temp')).toBe('temp');
    });

    it('throws the session error when neither folder can be made', () => {
        expect(() => provisionSessionWorkspaceOrTemporary(eperm, eperm)).toThrow(WorkspaceProvisionError);
        try {
            provisionSessionWorkspaceOrTemporary(eperm, eperm);
        } catch (e) {
            expect((e as Error).message).toContain('EPERM');
        }
    });

    it('says how to let Alma through Controlled folder access on Windows', () => {
        let err: unknown;
        try {
            eperm();
        } catch (e) {
            err = e;
        }
        expect(workspaceFailureText(err, 'win32')).toContain('Controlled folder access');
        expect(workspaceFailureText(err, 'darwin')).not.toContain('Controlled folder access');
        expect(workspaceFailureText(new Error('ENOSPC: no space left on device'), 'win32')).toBe(
            "Alma couldn't create a folder for this chat: ENOSPC: no space left on device"
        );
    });
});
