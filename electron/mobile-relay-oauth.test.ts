import { describe, it, expect } from 'vitest';
import { MobileRelayOAuthFlow, looksLikeRelayToken } from './mobile-relay-oauth';

describe('MobileRelayOAuthFlow', () => {
    it('issues a unique unguessable state and a community URL carrying the loopback port', () => {
        const flow = new MobileRelayOAuthFlow('https://community.example');
        const a = flow.begin(24001);
        const b = flow.begin(24001);
        expect(a.state).not.toBe(b.state);
        expect(a.state.length).toBeGreaterThanOrEqual(20);
        expect(a.url).toBe(`https://community.example/connect-desktop?redirect_port=24001&state=${a.state}`);
    });

    it('accepts a state exactly once (single-use)', () => {
        const flow = new MobileRelayOAuthFlow('https://community.example');
        const { state } = flow.begin(24001);
        expect(flow.consume(state)).toBe(true);
        expect(flow.consume(state)).toBe(false); // replay rejected
    });

    it('rejects unknown states (anti-forgery)', () => {
        const flow = new MobileRelayOAuthFlow('https://community.example');
        expect(flow.consume('never-issued')).toBe(false);
        expect(flow.consume('')).toBe(false);
    });

    it('rejects an expired state', () => {
        let now = 1_000_000;
        const flow = new MobileRelayOAuthFlow('https://community.example', () => now);
        const { state } = flow.begin(24001);
        now += 11 * 60 * 1000; // past the 10-minute TTL
        expect(flow.consume(state)).toBe(false);
    });

    it('does not leak one flow into another', () => {
        const flow = new MobileRelayOAuthFlow('https://community.example');
        const a = flow.begin(24001);
        flow.begin(24001);
        expect(flow.consume(a.state)).toBe(true); // still valid despite a second flow
    });

    it('trims a trailing slash on the community URL', () => {
        const flow = new MobileRelayOAuthFlow('https://community.example/');
        expect(flow.begin(1).url.startsWith('https://community.example/connect-desktop')).toBe(true);
    });
});

describe('looksLikeRelayToken', () => {
    it('accepts a three-part JWT-shaped string', () => {
        expect(looksLikeRelayToken('aaaaaaaaaa.bbbbbbbbbb.cccccccccc')).toBe(true);
    });

    it('rejects non-JWT shapes', () => {
        expect(looksLikeRelayToken('not-a-jwt')).toBe(false);
        expect(looksLikeRelayToken('a.b')).toBe(false);
        expect(looksLikeRelayToken('short.tok.en')).toBe(false); // too short overall
        expect(looksLikeRelayToken(undefined)).toBe(false);
        expect(looksLikeRelayToken(123)).toBe(false);
    });
});
