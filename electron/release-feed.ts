/**
 * Release feed verification.
 *
 * `latest.yml` / `latest-mac.yml` / `latest-linux.yml` are the only thing the
 * website and the in-app updater look at to decide what to download. When a
 * feed is published before its artifacts exist on the CDN, every "Download"
 * button on the site answers 404 and mac auto-update fails with a checksum
 * error — which is exactly what v0.4.231 shipped: `latest-mac.yml` advertised
 * `astra-app-0.4.231-mac-arm64.dmg` at 23:24Z while that object only reached R2 at
 * 02:35Z, so Apple Silicon downloads 404'd for 3h11m (postmortem 291).
 *
 * The helpers here keep the check in one place so the publish workflow, CI and
 * a human with a terminal all verify the same thing:
 *
 *   1. parse a feed,
 *   2. assert every listed file exists locally with the size the feed claims,
 *   3. assert every listed file is downloadable from the public base URL with
 *      the size the feed claims.
 *
 * Nothing here talks to the filesystem or the network on its own: the caller
 * passes sizes / a fetch implementation, which keeps it unit-testable.
 */

import { parse as parseYaml } from 'yaml';

export interface ReleaseFeedArtifact {
    url: string;
    /** Byte size claimed by the feed, or null when the entry omits it. */
    size: number | null;
}

export interface ReleaseFeed {
    version: string | null;
    artifacts: ReleaseFeedArtifact[];
}

export interface ArtifactCheckResult extends ReleaseFeedArtifact {
    ok: boolean;
    problem?: string;
}

interface RawFeed {
    version?: unknown;
    files?: unknown;
}

/**
 * Parse an electron-builder update feed.
 *
 * Every `files:` entry is an artifact the feed promises exists. The top-level
 * `path`/`sha512`/`releaseNotes` keys are not artifacts and are ignored.
 */
export function parseReleaseFeed(text: string): ReleaseFeed {
    let raw: RawFeed;
    try {
        raw = (parseYaml(text) ?? {}) as RawFeed;
    } catch (error) {
        throw new Error(`update feed is not valid YAML: ${error instanceof Error ? error.message : String(error)}`);
    }

    const version = typeof raw.version === 'string' && raw.version.trim() ? raw.version.trim() : null;

    const files = Array.isArray(raw.files) ? raw.files : [];
    const artifacts: ReleaseFeedArtifact[] = [];
    for (const entry of files) {
        if (!entry || typeof entry !== 'object') continue;
        const url = (entry as { url?: unknown }).url;
        if (typeof url !== 'string' || !url.trim()) continue;
        const size = (entry as { size?: unknown }).size;
        artifacts.push({
            url: url.trim(),
            size: typeof size === 'number' && Number.isFinite(size) ? size : null,
        });
    }

    return { version, artifacts };
}

/**
 * Compare a feed against the files that are actually staged for upload.
 *
 * `localSizes` maps a feed url to the size of the staged file. A missing entry
 * means the publish step would advertise a file it never uploads — the exact
 * defect that produced the v0.4.231 404.
 */
export function verifyLocalArtifacts(feed: ReleaseFeed, localSizes: ReadonlyMap<string, number>): ArtifactCheckResult[] {
    return feed.artifacts.map(artifact => {
        const actual = localSizes.get(artifact.url);
        if (actual === undefined) {
            return { ...artifact, ok: false, problem: 'missing from the staged artifacts' };
        }
        if (artifact.size !== null && artifact.size !== actual) {
            return { ...artifact, ok: false, problem: `size mismatch: feed says ${artifact.size}, staged file is ${actual}` };
        }
        return { ...artifact, ok: true };
    });
}

export interface VerifyRemoteOptions {
    /** Public base the feed's relative urls resolve against, e.g. https://updates.alma.now */
    baseUrl: string;
    /** Injectable for tests. Defaults to global fetch. */
    fetchImpl?: typeof fetch;
    /** Per-request budget. A hung edge must fail the gate, not stall it. */
    timeoutMs?: number;
    concurrency?: number;
}

function joinUrl(baseUrl: string, url: string): string {
    if (/^https?:\/\//i.test(url)) return url;
    return `${baseUrl.replace(/\/+$/, '')}/${url.replace(/^\/+/, '')}`;
}

function totalFromContentRange(header: string | null): number | null {
    // "bytes 0-0/508681255"
    const match = header?.match(/^bytes\s+\d+-\d+\/(\d+)$/i);
    if (!match) return null;
    const total = Number(match[1]);
    return Number.isFinite(total) ? total : null;
}

async function fetchWithTimeout(fetchImpl: typeof fetch, url: string, init: RequestInit, timeoutMs: number): Promise<Response> {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), timeoutMs);
    try {
        return await fetchImpl(url, { ...init, signal: controller.signal });
    } finally {
        clearTimeout(timer);
    }
}

/**
 * Some CDNs answer HEAD without a Content-Length (or refuse HEAD outright), so
 * fall back to a one-byte ranged GET and read the total from Content-Range.
 */
async function checkRemoteArtifact(artifact: ReleaseFeedArtifact, baseUrl: string, fetchImpl: typeof fetch, timeoutMs: number): Promise<ArtifactCheckResult> {
    const url = joinUrl(baseUrl, artifact.url);

    try {
        const head = await fetchWithTimeout(fetchImpl, url, { method: 'HEAD', redirect: 'follow' }, timeoutMs);
        if (!head.ok) {
            return { ...artifact, ok: false, problem: `HEAD ${url} -> HTTP ${head.status}` };
        }
        const declared = head.headers.get('content-length');
        const headSize = declared === null ? null : Number(declared);
        if (headSize !== null && Number.isFinite(headSize) && headSize > 0) {
            if (artifact.size !== null && headSize !== artifact.size) {
                return { ...artifact, ok: false, problem: `size mismatch: feed says ${artifact.size}, CDN serves ${headSize}` };
            }
            return { ...artifact, ok: true };
        }

        const ranged = await fetchWithTimeout(fetchImpl, url, { method: 'GET', headers: { Range: 'bytes=0-0' }, redirect: 'follow' }, timeoutMs);
        if (!ranged.ok) {
            return { ...artifact, ok: false, problem: `GET ${url} -> HTTP ${ranged.status}` };
        }
        const rangedSize = totalFromContentRange(ranged.headers.get('content-range'));
        if (rangedSize === null) {
            return { ...artifact, ok: false, problem: `HEAD ${url} returned no Content-Length and no Content-Range` };
        }
        if (artifact.size !== null && rangedSize !== artifact.size) {
            return { ...artifact, ok: false, problem: `size mismatch: feed says ${artifact.size}, CDN serves ${rangedSize}` };
        }
        return { ...artifact, ok: true };
    } catch (error) {
        const message = error instanceof Error ? `${error.name}: ${error.message}` : String(error);
        return { ...artifact, ok: false, problem: `request failed for ${url}: ${message}` };
    }
}

/**
 * Verify every artifact a feed promises is downloadable from the public base.
 * Checks run with bounded concurrency so a 500MB-per-artifact feed does not
 * open ten sockets at once against the CDN.
 */
export async function verifyRemoteArtifacts(feed: ReleaseFeed, options: VerifyRemoteOptions): Promise<ArtifactCheckResult[]> {
    const fetchImpl = options.fetchImpl ?? fetch;
    const timeoutMs = options.timeoutMs ?? 15_000;
    const concurrency = Math.max(1, Math.min(options.concurrency ?? 4, feed.artifacts.length || 1));

    const results: ArtifactCheckResult[] = new Array(feed.artifacts.length);
    const queue = feed.artifacts.map((artifact, index) => ({ artifact, index }));

    async function worker(): Promise<void> {
        let job = queue.shift();
        while (job) {
            results[job.index] = await checkRemoteArtifact(job.artifact, options.baseUrl, fetchImpl, timeoutMs);
            job = queue.shift();
        }
    }

    await Promise.all(Array.from({ length: concurrency }, () => worker()));
    return results;
}

export function summarize(results: ArtifactCheckResult[]): { ok: boolean; failures: ArtifactCheckResult[] } {
    const failures = results.filter(result => !result.ok);
    return { ok: failures.length === 0, failures };
}
