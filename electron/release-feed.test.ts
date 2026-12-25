import { describe, expect, it, vi } from 'vitest';
import { parseReleaseFeed, summarize, verifyLocalArtifacts, verifyRemoteArtifacts, type ReleaseFeed } from './release-feed';

// Shape copied from a real updates.alma.now/latest-mac.yml, including the
// releaseNotes block scalar whose lines start with '- ' as well.
const MAC_FEED = `version: 0.4.231
files:
  - url: astra-app-0.4.231-mac-arm64.zip
    sha512: unuNeKgKSXfbCKFGlfAtw/gvdvrk7eMHzhRDEHZi9CNrWPUYFT2vLU8LQ/5R6B8AabYl3iU3O2Xik+zWOCRd8w==
    size: 489081672
  - url: astra-app-0.4.231-mac-arm64.dmg
    sha512: ZpPiWoulu/HaMr7i/o6wfopD9ezA6K64q4mNs4ALICej9baQq6PotXQ2SUuEYm3I4aeRctTZ/wAmYRBuVxxeyg==
    size: 508681255
path: astra-app-0.4.231-mac-arm64.zip
sha512: unuNeKgKSXfbCKFGlfAtw/gvdvrk7eMHzhRDEHZi9CNrWPUYFT2vLU8LQ/5R6B8AabYl3iU3O2Xik+zWOCRd8w==
releaseDate: '2026-10-28T23:10:45.210Z'

releaseNotes: |
  ## 0.4.231

  ### Features
  - Reply to agent questions directly from notifications.
  - url: this line must not become an artifact
`;

describe('parseReleaseFeed', () => {
    it('reads the version and every files entry, ignoring releaseNotes', () => {
        const feed = parseReleaseFeed(MAC_FEED);
        expect(feed.version).toBe('0.4.231');
        expect(feed.artifacts).toEqual([
            { url: 'astra-app-0.4.231-mac-arm64.zip', size: 489081672 },
            { url: 'astra-app-0.4.231-mac-arm64.dmg', size: 508681255 },
        ]);
    });

    it('keeps a null size when the entry omits it instead of dropping the artifact', () => {
        const feed = parseReleaseFeed('version: 1.0.0\nfiles:\n  - url: something.dmg\npath: something.dmg\n');
        expect(feed.artifacts).toEqual([{ url: 'something.dmg', size: null }]);
    });

    it('tolerates a feed with no files block', () => {
        expect(parseReleaseFeed('version: 1.0.0\n')).toEqual({ version: '1.0.0', artifacts: [] });
    });

    it('reports invalid yaml instead of returning an empty feed', () => {
        expect(() => parseReleaseFeed('files: [unclosed')).toThrow(/not valid YAML/);
    });
});

describe('verifyLocalArtifacts', () => {
    const feed: ReleaseFeed = {
        version: '0.4.231',
        artifacts: [
            { url: 'a.zip', size: 3 },
            { url: 'b.dmg', size: 5 },
        ],
    };

    it('passes when every artifact is staged with the advertised size', () => {
        const results = verifyLocalArtifacts(
            feed,
            new Map([
                ['a.zip', 3],
                ['b.dmg', 5],
            ])
        );
        expect(summarize(results).ok).toBe(true);
    });

    it('fails the artifact the feed advertises but nothing staged (the v0.4.231 404)', () => {
        const results = verifyLocalArtifacts(feed, new Map([['a.zip', 3]]));
        const summary = summarize(results);
        expect(summary.ok).toBe(false);
        expect(summary.failures).toEqual([{ url: 'b.dmg', size: 5, ok: false, problem: 'missing from the staged artifacts' }]);
    });

    it('fails a staged file whose size contradicts the feed', () => {
        const results = verifyLocalArtifacts(
            feed,
            new Map([
                ['a.zip', 3],
                ['b.dmg', 7],
            ])
        );
        expect(results[1].problem).toBe('size mismatch: feed says 5, staged file is 7');
    });
});

function response(init: { status?: number; headers?: Record<string, string | null> }): Response {
    const status = init.status ?? 200;
    const headers = new Headers();
    for (const [key, value] of Object.entries(init.headers ?? {})) {
        if (value !== null) headers.set(key, value);
    }
    return new Response(null, { status, headers });
}

describe('verifyRemoteArtifacts', () => {
    const feed: ReleaseFeed = {
        version: '0.4.231',
        artifacts: [
            { url: 'a.dmg', size: 100 },
            { url: 'b.dmg', size: 200 },
        ],
    };

    it('resolves feed urls against the base and accepts matching sizes', async () => {
        const seen: string[] = [];
        const fetchImpl = vi.fn(async (url: string | URL | Request) => {
            seen.push(String(url));
            return response({ headers: { 'content-length': String(url.toString().includes('a.dmg') ? 100 : 200) } });
        }) as unknown as typeof fetch;

        const results = await verifyRemoteArtifacts(feed, { baseUrl: 'https://updates.alma.now/', fetchImpl });
        expect(summarize(results).ok).toBe(true);
        expect(seen.sort()).toEqual(['https://updates.alma.now/a.dmg', 'https://updates.alma.now/b.dmg']);
    });

    it('catches a feed that advertises a file the CDN does not have', async () => {
        const fetchImpl = vi.fn(async (url: string | URL | Request) =>
            String(url).endsWith('b.dmg') ? response({ status: 404 }) : response({ headers: { 'content-length': '100' } })
        ) as unknown as typeof fetch;

        const results = await verifyRemoteArtifacts(feed, { baseUrl: 'https://updates.alma.now', fetchImpl });
        const summary = summarize(results);
        expect(summary.ok).toBe(false);
        expect(summary.failures[0].problem).toBe('HEAD https://updates.alma.now/b.dmg -> HTTP 404');
    });

    it('falls back to a ranged GET when HEAD exposes no Content-Length', async () => {
        const fetchImpl = vi.fn(async (_url: string | URL | Request, init?: RequestInit) => {
            if (init?.method === 'GET') {
                return response({ status: 206, headers: { 'content-range': 'bytes 0-0/508681255' } });
            }
            return response({ headers: { 'content-length': null } });
        }) as unknown as typeof fetch;

        const results = await verifyRemoteArtifacts(
            { version: 'x', artifacts: [{ url: 'c.dmg', size: 508681255 }] },
            { baseUrl: 'https://updates.alma.now', fetchImpl }
        );
        expect(results[0].ok).toBe(true);
    });

    it('rejects a truncated artifact whose served size differs from the feed', async () => {
        const fetchImpl = vi.fn(async () => response({ headers: { 'content-length': '99' } })) as unknown as typeof fetch;
        const results = await verifyRemoteArtifacts(
            { version: 'x', artifacts: [{ url: 'a.dmg', size: 100 }] },
            { baseUrl: 'https://updates.alma.now', fetchImpl }
        );
        expect(results[0].problem).toBe('size mismatch: feed says 100, CDN serves 99');
    });

    it('turns a hung edge into a failure instead of hanging the gate', async () => {
        const fetchImpl = vi.fn(
            (_url: string | URL | Request, init?: RequestInit) =>
                new Promise<Response>((_resolve, reject) => {
                    init?.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')));
                })
        ) as unknown as typeof fetch;

        const results = await verifyRemoteArtifacts(
            { version: 'x', artifacts: [{ url: 'a.dmg', size: 100 }] },
            { baseUrl: 'https://updates.alma.now', fetchImpl, timeoutMs: 10 }
        );
        expect(results[0].ok).toBe(false);
        expect(results[0].problem).toContain('request failed');
    });
});
