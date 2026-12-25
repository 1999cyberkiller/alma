import { describe, expect, it, vi } from 'vitest';
import { dropStrayGoGates } from './go-gates';

describe('dropStrayGoGates', () => {
    it('drops ALMA_GO_* when no Go server started this one', () => {
        vi.spyOn(console, 'warn').mockImplementation(() => {});
        const env: Record<string, string | undefined> = { ALMA_GO_HERDR: '1', ALMA_GO_SWARMS: '1', ALMA_PORT: '24001', PATH: '/bin' };
        expect(dropStrayGoGates(env).sort()).toEqual(['ALMA_GO_HERDR', 'ALMA_GO_SWARMS']);
        expect(env).toEqual({ ALMA_PORT: '24001', PATH: '/bin' });
    });

    it("keeps them under the Go server, whose children carry the bridge secret", () => {
        const env: Record<string, string | undefined> = { ALMA_GO_BRIDGE_SECRET: 's', ALMA_GO_HERDR: '1' };
        expect(dropStrayGoGates(env)).toEqual([]);
        expect(env.ALMA_GO_HERDR).toBe('1');
    });
});
