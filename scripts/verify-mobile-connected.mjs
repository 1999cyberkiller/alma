// Mobile Alma (WebKit / WKWebView engine) in CONNECTED mode, pointed at a real
// headless Alma backend on 127.0.0.1:24001 — i.e. the phone remotely driving a
// real desktop backend. Screenshots the result.
//
// Prereq: a real backend running (ELECTRON_RUN_AS_NODE electron bin/server.mjs)
// and ios/dist served on :8899.

import { webkit, devices } from 'playwright';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const BASE = 'http://127.0.0.1:8899/';
const BACKEND = 'http://127.0.0.1:24001';
const OUT = path.join(ROOT, '.verify-shots');

const iPhone = devices['iPhone 14 Pro'];
const browser = await webkit.launch();
const context = await browser.newContext({ ...iPhone });

// Pre-seed the app: returning user (skip cinematic) + Connected mode pointed at
// the real backend. Capacitor Preferences (web) persist under CapacitorStorage.*
await context.addInitScript(
    ({ backend }) => {
        try {
            const ls = window.localStorage;
            ls.setItem('alma.hasLaunchedBefore', 'true');
            ls.setItem('CapacitorStorage.alma.ios.backendMode', 'remote');
            ls.setItem('CapacitorStorage.alma.ios.apiBaseURL', backend);
        } catch {
            /* ignore */
        }
    },
    { backend: BACKEND }
);

const page = await context.newPage();
const errors = [];
page.on('pageerror', e => errors.push(e.message));

const shot = async (name, ms = 1200) => {
    await page.waitForTimeout(ms);
    await page.screenshot({ path: path.join(OUT, `mobile-${name}.png`) });
    console.log(`  📸 mobile-${name}.png`);
};

console.log(`[connected] WebKit → ${BASE} (Connected → ${BACKEND})`);
await page.goto(BASE, { waitUntil: 'domcontentloaded' });
await page.waitForTimeout(4500); // boot gate + remote settings/providers load
await shot('10-connected-home');

// Prove the app actually talked to the real backend from inside the WebView.
const probe = await page.evaluate(async backend => {
    try {
        const [health, providers, settings] = await Promise.all([
            fetch(`${backend}/api/health`).then(r => r.json()),
            fetch(`${backend}/api/providers`).then(r => r.json()),
            fetch(`${backend}/api/settings`).then(r => r.json()),
        ]);
        return {
            health: health.status,
            providerCount: Array.isArray(providers) ? providers.length : (providers?.providers?.length ?? 'n/a'),
            hasSettings: !!settings,
        };
    } catch (e) {
        return { error: String(e) };
    }
}, BACKEND);
console.log('[connected] in-WebView fetch to real backend:', JSON.stringify(probe));

console.log(`[connected] page errors: ${errors.length}`);
for (const e of errors.slice(0, 6)) console.log('   ✗', e);

await browser.close();
console.log('[connected] done');
