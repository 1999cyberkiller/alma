/**
 * Regression guard for the Chrome Relay "honest receipt" contract.
 *
 * The bug family this encodes: a tool answers `{success: true}` without
 * saying what succeeded. A click that hit the wrong one of four matches, a
 * click on an element no human could reach, a click that opened a tab nobody
 * is attached to, and a click on an element the page swapped out all produced
 * the identical receipt — so an agent would report, in good faith, something
 * that never happened. (Same family as the computer-use type_text bug in
 * postmortem/189.)
 *
 * Assertions are made against the PAGE's own click log, not against the tool's
 * word: the fixture records every click it receives, so "the receipt says it
 * clicked m1" can be checked against "m1 is what actually fired". On a real
 * site, clicking the wrong link with identical text is invisible; here it is
 * a failing test.
 *
 * Requirements to actually run: Alma's API on :24001 with the Chrome extension
 * connected. Without those this suite skips rather than failing, exactly like
 * computerUseDaemonConcurrency.test.ts — a laptop with no Chrome attached, and
 * CI, must not go red for a missing peripheral.
 *
 *   pnpm dev            # Alma, with the extension connected
 *   pnpm test -- chromeRelayReceipts
 */

import { describe, expect, it, beforeAll, afterAll } from 'vitest';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const API = process.env.ALMA_API_URL || 'http://localhost:24001';
const FIXTURE_URL = `file://${path.join(path.dirname(fileURLToPath(import.meta.url)), 'chromeRelayReceipts.fixture.html')}`;

/** Longer than a default vitest timeout: every step is a real browser round trip. */
const STEP_TIMEOUT_MS = 60_000;

interface ElementFacts {
    tag: string;
    id?: string;
    text?: string;
    href?: string;
    visible: boolean;
    hiddenReason?: string;
    readOnly?: boolean;
    disabled?: boolean;
}

interface ClickReceipt {
    success: boolean;
    error?: string;
    element?: ElementFacts;
    matchCount?: number;
    matchedIndex?: number;
    navigated?: { from: string; to: string };
    openedTabs?: { id: number; url: string; title: string }[];
    note?: string;
}

interface TypeReceipt {
    success: boolean;
    error?: string;
    reason?: string;
    target?: ElementFacts;
    value?: string;
}

/** Invoke a tool through the same endpoint an agent's tool call goes through. */
async function callTool<T>(name: string, args: Record<string, unknown> = {}): Promise<T> {
    const res = await fetch(`${API}/api/tools/invoke`, {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ name, args }),
    });
    const body = (await res.json()) as { result?: T; error?: string };
    if (body.error) throw new Error(`${name} failed: ${body.error}`);
    return body.result as T;
}

async function relayReady(): Promise<boolean> {
    try {
        const res = await fetch(`${API}/api/chrome-relay/status`, { signal: AbortSignal.timeout(3000) });
        const body = (await res.json()) as { connected?: boolean };
        return body.connected === true;
    } catch {
        return false;
    }
}

/**
 * Opt-in, because this suite drives the user's actual browser. A connected
 * relay is not enough: if the tab is busy — someone driving Chrome over CDP, a
 * navigation still settling — individual assertions fail for reasons that have
 * nothing to do with the change under test. Observed failing and passing on
 * back-to-back runs of an unmodified tree, which is worse than not running:
 * a suite that goes red at random teaches people to ignore red.
 *
 * Run it deliberately when touching relay code:
 *   ALMA_RELAY_TESTS=1 npx vitest run electron/tools/chromeRelayReceipts.test.ts
 */
const optedIn = process.env.ALMA_RELAY_TESTS === '1';
const connected = optedIn ? await relayReady() : false;
const describeIfRelay = connected ? describe : describe.skip;

describeIfRelay('Chrome Relay receipts describe what actually happened', () => {
    let tabId: number;

    /** What the PAGE recorded — the ground truth every assertion is made against. */
    async function pageLog(): Promise<string[]> {
        const { result } = await callTool<{ result: string }>('ChromeRelayEval', {
            tabId,
            code: 'JSON.stringify(window.__almaLog || [])',
        });
        try {
            return JSON.parse(result) as string[];
        } catch {
            return [];
        }
    }

    async function reload(): Promise<void> {
        await callTool('ChromeRelayEval', { tabId, code: 'location.reload(); 1' });
        await new Promise(r => setTimeout(r, 1200));
    }

    beforeAll(async () => {
        const tab = await callTool<{ tabId: number }>('ChromeRelayNavigate', { url: FIXTURE_URL });
        tabId = tab.tabId;
        await new Promise(r => setTimeout(r, 800));
    }, STEP_TIMEOUT_MS);

    afterAll(async () => {
        // Leave the user's browser as we found it, including any tab a test opened.
        try {
            const { tabs } = await callTool<{ tabs: { id: number; url: string }[] }>('ChromeRelayListTabs');
            for (const t of tabs) {
                if (t.url?.includes('chromeRelayReceipts.fixture') || t.url?.startsWith('https://example.com')) {
                    await callTool('ChromeRelayEval', { tabId: t.id, code: 'window.close(); 1' }).catch(() => {});
                }
            }
        } catch {
            /* cleanup is best-effort */
        }
    }, STEP_TIMEOUT_MS);

    it(
        'ReadDom hands back refs that Click accepts, plus material to build a selector',
        async () => {
            await reload();
            const dom = await callTool<{ elements: string; usage?: string }>('ChromeRelayReadDom', { tabId });

            // Identical link text must still be distinguishable: the id and href are on the line.
            expect(dom.elements).toContain('#daily-one');
            expect(dom.elements).toContain('#daily-two');
            expect(dom.elements).toMatch(/sel=#m1/);

            const refLine = dom.elements.split('\n').find(l => l.includes('#m1'));
            const ref = refLine?.trim().split(/\s+/)[0] ?? '';
            expect(ref).toMatch(/^e\d+$/);

            const receipt = await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector: ref });
            expect(receipt.success).toBe(true);
            expect(receipt.element?.id).toBe('m1');
            // The page agrees with the receipt.
            expect(await pageLog()).toEqual(['m1']);
        },
        STEP_TIMEOUT_MS
    );

    it(
        'a selector matching several elements says so, and says which one it used',
        async () => {
            await reload();
            const receipt = await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector: 'a[href="#"]' });

            expect(receipt.success).toBe(true);
            expect(receipt.matchCount).toBeGreaterThan(1);
            expect(receipt.matchedIndex).toBe(0);
            expect(receipt.note).toMatch(/matched/i);
            expect(await pageLog()).toEqual(['m1']);

            // …and the caller can pick a different one.
            const second = await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector: 'a[href="#"]', index: 1 });
            expect(second.element?.id).toBe('m2');
            expect(await pageLog()).toEqual(['m1', 'm2']);
        },
        STEP_TIMEOUT_MS
    );

    it(
        'refuses an element the user cannot see, and does not fire it',
        async () => {
            await reload();
            const refused = await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector: '#ghost-link' });

            expect(refused.success).toBe(false);
            expect(refused.element?.visible).toBe(false);
            expect(refused.element?.hiddenReason).toBeTruthy();
            expect(refused.error).toMatch(/allowHidden/);
            expect(await pageLog()).not.toContain('GHOST');

            const forced = await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector: '#ghost-link', allowHidden: true });
            expect(forced.success).toBe(true);
            expect(forced.note).toMatch(/cannot see/i);
            expect(await pageLog()).toContain('GHOST');
        },
        STEP_TIMEOUT_MS
    );

    it(
        'refuses elements that are unreachable for reasons their own styles do not show',
        async () => {
            await reload();

            // Covered by an opaque sibling: every style on the element itself
            // says "visible". Only a hit test at the click point disagrees.
            const covered = await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector: '#hide-covered' });
            expect(covered.success).toBe(false);
            expect(covered.element?.hiddenReason).toMatch(/covered/);
            expect(await pageLog()).not.toContain('COVERED');

            // Parked at left:-9999px — a real box, at coordinates no scroll reaches.
            const offscreen = await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector: '#hide-offscreen' });
            expect(offscreen.success).toBe(false);
            expect(offscreen.element?.hiddenReason).toMatch(/outside the document/);
            expect(await pageLog()).not.toContain('OFFSCREEN');

            for (const [selector, log] of [
                ['#hide-opacity', 'OPACITY'],
                ['#hide-scale', 'SCALE'],
            ] as const) {
                const receipt = await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector });
                expect(receipt.success, `${selector} should be refused`).toBe(false);
                expect(await pageLog()).not.toContain(log);
            }
        },
        STEP_TIMEOUT_MS
    );

    it(
        'still clicks what merely needs scrolling — the guard must not over-tighten',
        async () => {
            await reload();

            // Far below the fold: outside the viewport, under nothing.
            const belowFold = await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector: '#below-fold' });
            expect(belowFold.success, belowFold.error).toBe(true);
            expect(await pageLog()).toContain('below-fold');

            // Scrolled out of its own overflow container: clipped, not covered.
            const inScroller = await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector: '#in-scrollbox' });
            expect(inScroller.success, inScroller.error).toBe(true);
            expect(await pageLog()).toContain('in-scrollbox');
        },
        STEP_TIMEOUT_MS
    );

    it(
        'ReadDom marks the elements Click would refuse, so the two agree',
        async () => {
            await reload();
            const dom = await callTool<{ elements: string; usage?: string }>('ChromeRelayReadDom', { tabId });
            const lineFor = (id: string) => dom.elements.split('\n').find(l => l.includes(`#${id}`)) ?? '';

            // Listed, but marked — the model can see they exist and that they
            // are not clickable, instead of finding out from a refusal.
            expect(lineFor('hide-opacity')).toMatch(/\[hidden:/);
            expect(lineFor('hide-covered')).toMatch(/\[hidden:.*covered/);
            expect(lineFor('hide-offscreen')).toMatch(/\[hidden:/);

            // Reachable things must stay unmarked, including the ones that
            // only need scrolling.
            expect(lineFor('m1')).not.toMatch(/\[hidden:/);
            expect(lineFor('below-fold')).not.toMatch(/\[hidden:/);
            expect(lineFor('in-scrollbox')).not.toMatch(/\[hidden:/);
        },
        STEP_TIMEOUT_MS
    );

    it(
        'reports the tab a click opened, and that nobody is attached to it',
        async () => {
            await reload();
            const receipt = await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector: '#external' });

            expect(receipt.success).toBe(true);
            expect(receipt.openedTabs?.length).toBe(1);
            expect(receipt.openedTabs?.[0].url).toContain('example.com');
            expect(receipt.note).toMatch(/NOT attached/i);
        },
        STEP_TIMEOUT_MS
    );

    it(
        'tells the truth about an element the page replaced underneath the caller',
        async () => {
            await reload();
            const dom = await callTool<{ elements: string }>('ChromeRelayReadDom', { tabId });
            const staleRef = dom.elements
                .split('\n')
                .find(l => l.includes('"before"'))
                ?.trim()
                .split(/\s+/)[0];
            expect(staleRef).toMatch(/^e\d+$/);

            await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector: '#swap' });

            // The ref points at a node that is no longer in the page — say that,
            // rather than the incidental "opacity:0" a detached node computes to.
            const stale = await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector: staleRef! });
            expect(stale.success).toBe(false);
            expect(stale.element?.hiddenReason).toMatch(/detached/);
            expect(stale.error).toMatch(/no longer in the page/i);

            // The selector still resolves, but to a DIFFERENT element than was read.
            // The receipt must describe what it hit, not what was read earlier.
            const afterSwap = await callTool<ClickReceipt>('ChromeRelayClick', { tabId, selector: '#dynamic' });
            expect(afterSwap.success).toBe(true);
            expect(afterSwap.element?.text).toBe('after');
            expect(await pageLog()).toContain('dynamic AFTER');
            expect(await pageLog()).not.toContain('dynamic BEFORE');
        },
        STEP_TIMEOUT_MS
    );

    it(
        'names why typing failed, instead of one generic error for every cause',
        async () => {
            await reload();

            const notAField = await callTool<TypeReceipt>('ChromeRelayType', { tabId, selector: '#not-an-input', text: 'X' });
            expect(notAField.success).toBe(false);
            expect(notAField.reason).toBe('not_editable');

            // A readonly field used to answer success while discarding the text.
            const readonly = await callTool<TypeReceipt>('ChromeRelayType', { tabId, selector: '#ro-input', text: 'X' });
            expect(readonly.success).toBe(false);
            expect(readonly.reason).toBe('readonly');

            const disabled = await callTool<TypeReceipt>('ChromeRelayType', { tabId, selector: '#disabled-input', text: 'X' });
            expect(disabled.success).toBe(false);
            expect(disabled.reason).toBe('disabled');

            const missing = await callTool<TypeReceipt>('ChromeRelayType', { tabId, selector: '#nope', text: 'X' });
            expect(missing.success).toBe(false);
            expect(missing.reason).toBe('not_found');
        },
        STEP_TIMEOUT_MS
    );

    it(
        'confirms typed text by reading the field back, and works by ref',
        async () => {
            await reload();
            const dom = await callTool<{ elements: string }>('ChromeRelayReadDom', { tabId });
            const ref = dom.elements
                .split('\n')
                .find(l => l.includes('#real-input'))
                ?.trim()
                .split(/\s+/)[0];
            expect(ref).toMatch(/^e\d+$/);

            const receipt = await callTool<TypeReceipt>('ChromeRelayType', { tabId, selector: ref!, text: 'hello-ref' });
            expect(receipt.success).toBe(true);
            expect(receipt.value).toBe('hello-ref');
            // A real input event reached the page, not just a value assignment.
            expect(await pageLog()).toContain('input:hello-ref');
        },
        STEP_TIMEOUT_MS
    );

    it(
        'waits for promises in Eval instead of serialising them to {}',
        async () => {
            const promised = await callTool<{ result: string; type?: string }>('ChromeRelayEval', {
                tabId,
                code: 'new Promise(r => setTimeout(() => r({ ok: 1 }), 500))',
            });
            expect(promised.result).toContain('"ok"');

            // Several statements ending in an awaited expression: the value of
            // the last expression is what comes back.
            const awaited = await callTool<{ result: string }>('ChromeRelayEval', {
                tabId,
                code: "const r = await fetch('data:text/plain,hi'); await r.text()",
            });
            expect(awaited.result).toBe('hi');
        },
        STEP_TIMEOUT_MS
    );

    it(
        'Read and ReadDom agree about what is on the page',
        async () => {
            await reload();
            const dom = await callTool<{ elements: string }>('ChromeRelayReadDom', { tabId });
            const read = await callTool<{ markdown: string }>('ChromeRelayRead', { tabId });

            // The collapsed link is in neither: two tools must not describe the
            // same page differently, or an agent acts on something off-screen.
            expect(dom.elements).not.toContain('隐藏');
            expect(read.markdown).not.toContain('隐藏');
        },
        STEP_TIMEOUT_MS
    );
});
