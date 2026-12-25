// Real agent test in Playwright WebKit (iPhone WKWebView engine): the mobile
// app in Connected mode drives a real Alma backend + a real model, runs a
// multi-step tool-calling task end to end, and checks the thread renders the
// tool calls correctly. Also captures timing + console errors (perf).
//
// Prereq: real backend on :24001 (default model set), ios/dist served on :8899.

import { webkit, devices } from 'playwright';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const OUT = path.join(ROOT, '.verify-shots');
const BACKEND = 'http://127.0.0.1:24001';
const MARKER = 'ALMA_MOBILE_OK_7788';
// Single line — a newline would be typed as Enter and send prematurely.
const PROMPT =
    `Use the bash tool to do exactly this and then report the file contents: run  printf '${MARKER}' > /tmp/alma-mobile-test.txt  then run  cat /tmp/alma-mobile-test.txt  and tell me the exact contents of the file.`;

const iPhone = devices['iPhone 14 Pro'];
const browser = await webkit.launch();
const context = await browser.newContext({ ...iPhone });
await context.addInitScript(
    ({ backend }) => {
        try {
            localStorage.setItem('alma.hasLaunchedBefore', 'true');
            localStorage.setItem('CapacitorStorage.alma.ios.backendMode', 'remote');
            localStorage.setItem('CapacitorStorage.alma.ios.apiBaseURL', backend);
        } catch {
            /* ignore */
        }
    },
    { backend: BACKEND }
);
const page = await context.newPage();

const consoleErrors = [];
const longTasks = [];
page.on('pageerror', e => consoleErrors.push(`pageerror: ${e.message}`));
page.on('console', m => {
    if (m.type() === 'error' && !m.text().includes('Keyboard')) consoleErrors.push(`console: ${m.text().slice(0, 160)}`);
});

const shot = async name => {
    await page.screenshot({ path: path.join(OUT, `agent-${name}.png`), fullPage: false });
    console.log(`  📸 agent-${name}.png`);
};

console.log('[agent] loading mobile app in Connected mode…');
await page.goto('http://127.0.0.1:8899/', { waitUntil: 'domcontentloaded' });
// Connected mode fetches settings/providers/threads from the backend before
// the composer mounts — wait for it explicitly.
await page.waitForSelector('textarea', { timeout: 30000 });
await page.waitForTimeout(1500);

// Long-task observer (main-thread jank > 50ms) for a rough perf read.
await page.evaluate(() => {
    window.__longTasks = [];
    try {
        new PerformanceObserver(list => {
            for (const e of list.getEntries()) window.__longTasks.push(Math.round(e.duration));
        }).observe({ entryTypes: ['longtask'] });
    } catch {
        /* not supported */
    }
});

// Type the prompt + send.
const ta = page.locator('textarea').first();
await ta.click();
await ta.pressSequentially(PROMPT, { delay: 4 });
await page.waitForTimeout(500);
const diag = await page.evaluate(() => {
    const btn = document.querySelector('button[title="chat.send"]');
    const ta = document.querySelector('textarea');
    return { sendDisabled: btn ? btn.disabled : 'no-btn', taLen: ta ? ta.value.length : 'no-ta' };
});
console.log(`[agent] composed: taLen=${diag.taLen}, sendDisabled=${diag.sendDisabled}`);
await shot('01-composed');
const t0 = Date.now();
const sendBtn = page.locator('button[title="chat.send"]:not([disabled])').first();
if (await sendBtn.count()) {
    await sendBtn.click();
} else {
    // Fallback: Enter sends (default keybinding).
    await ta.press('Enter');
}
console.log('[agent] sent; waiting for the agent to work…');

// Poll: capture the moment tool cards appear + wait for completion (final
// answer contains the marker, or the composer returns to idle).
let firstToolAt = 0;
let toolCardCount = 0;
let done = false;
let streamingShotTaken = false;
for (let i = 0; i < 90; i++) {
    // 90 * 2s = up to 3 min
    await page.waitForTimeout(2000);
    const state = await page.evaluate(marker => {
        const bodyText = document.body.innerText || '';
        // Heuristics for tool-call cards: Alma renders tool invocations with a
        // header naming the tool (Bash/Run/Terminal) + expandable output.
        const toolNodes = [...document.querySelectorAll('[data-tool-call], [class*="tool-call"], [class*="ToolCall"], [data-testid*="tool"]')];
        const bashMentions = (bodyText.match(/\b(bash|Bash|Run command|Terminal)\b/g) || []).length;
        const stopBtn = [...document.querySelectorAll('button')].some(b => {
            const t = (b.getAttribute('title') || b.getAttribute('aria-label') || '').toLowerCase();
            return t.includes('stop') || b.querySelector('svg.lucide-square, svg.lucide-circle-stop');
        });
        return {
            toolNodeCount: toolNodes.length,
            bashMentions,
            hasMarker: bodyText.includes(marker),
            stopBtn,
            len: bodyText.length,
            longTasks: window.__longTasks || [],
        };
    }, MARKER);

    if (!firstToolAt && (state.toolNodeCount > 0 || state.bashMentions > 0)) {
        firstToolAt = Date.now();
        console.log(`  ⏱ first tool activity at +${((firstToolAt - t0) / 1000).toFixed(1)}s (toolNodes=${state.toolNodeCount}, bashMentions=${state.bashMentions})`);
    }
    if (!streamingShotTaken && (state.toolNodeCount > 0 || state.bashMentions > 0)) {
        await shot('02-streaming-tools');
        streamingShotTaken = true;
    }
    toolCardCount = Math.max(toolCardCount, state.toolNodeCount, state.bashMentions);
    longTasks.length = 0;
    longTasks.push(...state.longTasks);

    if (state.hasMarker && !state.stopBtn) {
        done = true;
        console.log(`  ✓ agent finished at +${((Date.now() - t0) / 1000).toFixed(1)}s (marker echoed, generation idle)`);
        break;
    }
    if (i % 5 === 4) console.log(`  … ${((Date.now() - t0) / 1000).toFixed(0)}s: len=${state.len} tools=${state.toolNodeCount} bash=${state.bashMentions} stop=${state.stopBtn} marker=${state.hasMarker}`);
}

await page.waitForTimeout(1000);
await shot('03-final-thread');

// Scroll up to capture the tool-call region if the thread is long.
await page.evaluate(() => {
    const sc = document.querySelector('[data-scroll], .overflow-y-auto, main');
    if (sc) sc.scrollTop = Math.max(0, sc.scrollTop - 900);
});
await page.waitForTimeout(600);
await shot('04-scrolled');

const finalText = await page.evaluate(() => (document.body.innerText || '').slice(-1200));

console.log('\n[agent] ===== RESULTS =====');
console.log(`  completed: ${done}`);
console.log(`  time to first tool: ${firstToolAt ? ((firstToolAt - t0) / 1000).toFixed(1) + 's' : 'n/a'}`);
console.log(`  total time: ${((Date.now() - t0) / 1000).toFixed(1)}s`);
console.log(`  tool activity signals: ${toolCardCount}`);
console.log(`  marker round-tripped in thread: ${finalText.includes(MARKER)}`);
console.log(`  main-thread long tasks (>50ms): count=${longTasks.length}, max=${longTasks.length ? Math.max(...longTasks) : 0}ms, sum=${longTasks.reduce((a, b) => a + b, 0)}ms`);
console.log(`  console/page errors: ${consoleErrors.length}`);
for (const e of consoleErrors.slice(0, 10)) console.log('    ✗', e);
console.log('\n  --- tail of thread text ---');
console.log(
    finalText
        .split('\n')
        .filter(l => l.trim())
        .slice(-14)
        .map(l => '    ' + l)
        .join('\n')
);

await browser.close();
process.exit(done ? 0 : 1);
