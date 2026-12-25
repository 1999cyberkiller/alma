// Open a visible, interactive iPhone-sized WebKit window running the mobile
// Alma bundle, and keep it alive so you can poke at it by hand. Local mode
// works offline; switch to Connected in Settings to use the real backend.
//
//   node scripts/open-mobile-sim.mjs           # local mode
//   node scripts/open-mobile-sim.mjs connected # start in Connected mode
//
// Close the window (or Ctrl-C the process) to quit.

import { webkit, devices } from 'playwright';

const CONNECTED = process.argv[2] === 'connected';
const iPhone = devices['iPhone 14 Pro'];

const browser = await webkit.launch({ headless: false });
const context = await browser.newContext({
    ...iPhone,
    // A little chrome around the viewport so it reads as a phone on the desktop.
    deviceScaleFactor: 2,
});

await context.addInitScript(
    ({ connected }) => {
        try {
            localStorage.setItem('alma.hasLaunchedBefore', 'true');
            if (connected) {
                localStorage.setItem('CapacitorStorage.alma.ios.backendMode', 'remote');
                localStorage.setItem('CapacitorStorage.alma.ios.apiBaseURL', 'http://127.0.0.1:24001');
            }
        } catch {
            /* ignore */
        }
    },
    { connected: CONNECTED }
);

const page = await context.newPage();
await page.goto('http://127.0.0.1:8899/', { waitUntil: 'domcontentloaded' });

console.log(`[sim] iPhone window open (${CONNECTED ? 'Connected' : 'Local'} mode). Interact freely.`);
console.log('[sim] Close the window or Ctrl-C to quit.');

// Keep the process (and thus the window) alive until the browser is closed.
await new Promise(resolve => {
    browser.on('disconnected', resolve);
});
console.log('[sim] window closed, exiting.');
