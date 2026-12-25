#!/usr/bin/env node
/* global process, chrome */
// The Chrome Web Store's pictures: a real Chromium window with the store's
// build in it, an agent at work behind the tab the user is on, on plain
// backdrops of 1280x800.
//
//   node scripts/shots-chrome-store.mjs [out] [chat.png]    (dist/chrome-store/shots)
//
// macOS with an unlocked screen: the window is taken with screencapture, so its
// tab strip is in it. It opens behind the others and takes no focus. $CHROMIUM
// names the browser; Playwright's own is Chrome for Testing, whose "only for
// automated testing" bar hides the debugging one, so give it a plain Chromium
// (Playwright's build 1194 is the last). chat.png is Alma's window, drawn by
// desktop-native's TestStoreShotChat. The sites are made up and served here.

import { execFileSync } from 'node:child_process';
import { createHash, X509Certificate } from 'node:crypto';
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import https from 'node:https';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import path from 'node:path';

const require = createRequire(import.meta.url);
const { chromium } = require(process.env.NODE_PATH ? path.join(process.env.NODE_PATH.split(':')[0], 'playwright') : 'playwright');
const { WebSocketServer } = require('ws');

const out = path.resolve(process.argv[2] || 'dist/chrome-store/shots');
const chat = process.argv[3];
mkdirSync(out, { recursive: true });
const dir = mkdtempSync(path.join(tmpdir(), 'alma-shots-'));
const sleep = ms => new Promise(r => setTimeout(r, ms));
const W = 1160;
const H = 640;

// ---- the made-up sites -----------------------------------------------------

const icon = (c, d) =>
    `<link rel="icon" href="data:image/svg+xml,${encodeURIComponent(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" rx="8" fill="${c}"/><path d="${d}" fill="none" stroke="#fff" stroke-width="3" stroke-linecap="round"/></svg>`)}">`;
const page = (title, ico, css, body) => `<!doctype html><meta charset="utf-8"><title>${title}</title>${ico}<style>
*{box-sizing:border-box}body{margin:0;font:15px/1.6 -apple-system,system-ui,sans-serif;color:#1c1c1e;background:#fff}a{color:inherit}${css}</style>${body}`;
const NOTE = icon('#3f3f46', 'M10 11h12M10 16h12M10 21h7');
const BILL = icon('#2f5d50', 'M11 8v16l3-2 2 2 2-2 3 2V8z');
const row = (n, d, what, sum) => `<tr><td><a href="/invoices/${n}">${n}</a></td><td>${d}</td><td>${what}</td><td class="n">${sum}</td></tr>`;
const top = `<header><b>Northwind</b><nav><a>Overview</a><a class="on">Invoices</a><a>Plan</a></nav><i>MC</i></header>`;
const billCss = `header{display:flex;align-items:center;gap:36px;height:60px;padding:0 40px;border-bottom:1px solid #e7e7ea}nav{display:flex;gap:24px;color:#6b6b70}nav .on{color:#1c1c1e;font-weight:600}header i{margin-left:auto;width:30px;height:30px;border-radius:50%;background:#e9efed;color:#2f5d50;font:600 12px/30px system-ui;text-align:center}
main{max-width:860px;margin:36px auto}h1{font-size:26px;margin:0 0 20px}table{width:100%;border-collapse:collapse}th{text-align:left;font-weight:500;color:#6b6b70;font-size:13px}td,th{padding:13px 4px;border-bottom:1px solid #ededf0}.n{text-align:right;font-variant-numeric:tabular-nums}td a{text-decoration:none;font-weight:600}
dl{display:grid;grid-template-columns:150px 1fr;gap:8px 0;margin:0 0 24px}dt{color:#6b6b70}dd{margin:0}.sum td{font-weight:600;border:0}`;
const sites = {
    'notes.example/': page(
        'Offsite plan',
        NOTE,
        `main{max-width:700px;margin:54px auto}h1{font-size:32px;margin:0 0 18px;letter-spacing:-.4px}h2{font-size:18px;margin:28px 0 8px}ul{margin:0;padding-left:20px}textarea{all:unset;display:block;width:100%;height:120px;font:inherit;caret-color:#1c1c1e}`,
        `<main><h1>Offsite plan</h1><p>Two days by the lake, the last week of January. Everyone arrives by lunch on Tuesday.</p><h2>Still open</h2><ul><li>Rooms for eleven, with a table big enough to work at</li><li>Train or shared cars from the station</li><li>Who cooks on the first night</li></ul><h2>First day</h2><textarea spellcheck="false" autofocus></textarea></main>`
    ),
    'billing.example/invoices': page(
        'Invoices · Northwind',
        BILL,
        billCss,
        `${top}<main><h1>Invoices</h1><table><tr><th>Number</th><th>Date</th><th>For</th><th class="n">Total</th></tr>${row('NW-2412', 'Dec 1, 2026', 'Team plan, December', '$184.00')}${row('NW-2398', 'Nov 1, 2026', 'Team plan, November', '$212.50')}${row('NW-2371', 'Oct 1, 2026', 'Team plan, October', '$184.00')}${row('NW-2350', 'Sep 1, 2026', 'Team plan, September', '$184.00')}${row('NW-2327', 'Aug 1, 2026', 'Team plan, August', '$161.00')}</table></main>`
    ),
    'billing.example/invoices/NW-2398': page(
        'NW-2398 · Northwind',
        BILL,
        billCss,
        `${top}<main><h1>Invoice NW-2398</h1><dl><dt>Date</dt><dd>November 1, 2026</dd><dt>Billed to</dt><dd>Maple Court Studio</dd><dt>Status</dt><dd>Paid on November 3</dd></dl><table><tr><th>Item</th><th class="n">Seats</th><th class="n">Amount</th></tr><tr><td>Team plan, November</td><td class="n">8</td><td class="n">$184.00</td></tr><tr><td>Extra storage, 100 GB</td><td class="n"></td><td class="n">$28.50</td></tr><tr class="sum"><td>Total</td><td></td><td class="n">$212.50</td></tr></table></main>`
    ),
};

const run = (cmd, ...args) => execFileSync(cmd, args, { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
run(
    'openssl',
    'req',
    '-x509',
    '-newkey',
    'rsa:2048',
    '-nodes',
    '-days',
    '2',
    '-subj',
    '/CN=notes.example',
    '-addext',
    'subjectAltName=DNS:notes.example,DNS:billing.example',
    '-keyout',
    `${dir}/key.pem`,
    '-out',
    `${dir}/cert.pem`
);
const cert = readFileSync(`${dir}/cert.pem`);
const spki = createHash('sha256')
    .update(new X509Certificate(cert).publicKey.export({ type: 'spki', format: 'der' }))
    .digest('base64');
const web = https.createServer({ key: readFileSync(`${dir}/key.pem`), cert }, (req, res) => {
    const body = sites[req.headers.host.split(':')[0] + req.url];
    res.writeHead(body ? 200 : 404, { 'content-type': 'text/html' });
    res.end(body || '');
});
await new Promise(r => web.listen(0, '127.0.0.1', r));

// ---- Alma's side of the extension ------------------------------------------

let sock;
let n = 0;
const waiting = new Map();
const alma = http.createServer((req, res) => {
    res.setHeader('content-type', 'application/json');
    res.end(req.url.startsWith('/api/browser-relay/config') ? JSON.stringify({ port: alma.address().port, token: 'secret' }) : '{}');
});
new WebSocketServer({ server: alma }).on('connection', s => {
    sock = s;
    s.on('message', raw => {
        const m = JSON.parse(raw);
        if (m.type === 'ping') s.send('{"type":"pong"}');
        if (m.id) waiting.get(m.id)?.(m);
    });
});
await new Promise(r => alma.listen(0, '127.0.0.1', r));
const call = async (tool, args) => {
    const id = `req_${++n}`;
    const m = await new Promise((r, no) => {
        waiting.set(id, r);
        sock.send(JSON.stringify({ id, method: 'agent.call', params: { session: 'chat', tool, args } }));
        setTimeout(() => no(new Error(`${tool} never answered`)), 30000);
    });
    const text = m.error?.message ?? m.result.content.map(c => c.text || '').join('\n');
    if (m.error || m.result.isError) throw new Error(text);
    return text;
};

// ---- the window --------------------------------------------------------------

run(process.execPath, 'scripts/build-chrome-store.mjs', path.join(dir, 'store'));
const ext = path.join(dir, 'ext');
cpSync(path.join(dir, 'store/extension'), ext, { recursive: true });
const bg = path.join(ext, 'background.js');
const was = readFileSync(bg, 'utf8');
writeFileSync(bg, was.replace(/(port: |PORT = )24001/, `$1${alma.address().port}`));

const profile = path.join(dir, 'profile');
const exe = process.env.CHROMIUM || chromium.executablePath();
const app = exe.replace(/\/Contents\/MacOS\/.*/, '');
// a light window, whatever the system's look is
mkdirSync(`${profile}/Default`, { recursive: true });
writeFileSync(`${profile}/Default/Preferences`, JSON.stringify({ browser: { theme: { color_scheme: 1, color_scheme2: 1 } } }));
// -g: behind the other windows
run(
    'open',
    '-g',
    '-n',
    '-a',
    app,
    '--args',
    `--user-data-dir=${profile}`,
    '--remote-debugging-port=0',
    '--no-first-run',
    '--no-default-browser-check',
    '--test-type',
    '--use-mock-keychain', // no password dialog on the desktop
    '--password-store=basic',
    '--lang=en-US',
    '--hide-crash-restore-bubble',
    '--disable-features=DisableLoadExtensionCommandLineSwitch,CalculateNativeWinOcclusion',
    '--disable-backgrounding-occluded-windows',
    `--window-size=${W},${H}`,
    '--window-position=80,80',
    `--disable-extensions-except=${ext}`,
    `--load-extension=${ext}`,
    `--host-resolver-rules=MAP *.example:443 127.0.0.1:${web.address().port}`,
    `--ignore-certificate-errors-spki-list=${spki}`,
    'https://notes.example/'
);
let pid;
let browser;
try {
    for (let i = 0; !existsSync(`${profile}/DevToolsActivePort`) && i < 100; i++) await sleep(100);
    pid = run('pgrep', '-f', `MacOS/.*--user-data-dir=${profile}`).split('\n')[0];
    browser = await chromium.connectOverCDP(`http://127.0.0.1:${readFileSync(`${profile}/DevToolsActivePort`, 'utf8').split('\n')[0]}`, { noDefaults: true });
    for (let i = 0; !sock && i < 200; i++) await sleep(100);
    if (!sock) throw new Error('the extension never connected');
    const ctx = browser.contexts()[0];
    const mine = ctx.pages().find(p => p.url().includes('notes.example'));
    await mine.locator('textarea').pressSequentially('Tuesday afternoon is for the roadmap. Wednesday morning we');

    const find = `ObjC.import('CoreGraphics');function run(a){const l=ObjC.deepUnwrap(ObjC.castRefToObject($.CGWindowListCopyWindowInfo(0,0)));return l.filter(w=>w.kCGWindowOwnerPID==a[0]&&w.kCGWindowLayer==0&&w.kCGWindowBounds.Height>300).map(w=>w.kCGWindowNumber).join(' ')}`;
    const id = run('osascript', '-l', 'JavaScript', '-e', find, pid).trim().split(' ')[0];
    const shoot = name => run('screencapture', '-x', '-o', '-l', id, path.join(dir, `${name}.png`));

    await call('tabs', { action: 'new', url: 'https://billing.example/invoices' });
    await call('click', { ref: 'a[href="/invoices/NW-2398"]' });
    await call('tabs', { action: 'new', url: 'https://billing.example/invoices' });
    await sleep(700);
    // the user has a look at what Alma is doing
    const sw = ctx.serviceWorkers()[0];
    const show = title =>
        sw.evaluate(async t => {
            const x = (await chrome.tabs.query({})).find(y => y.title.startsWith(t));
            await chrome.tabs.update(x.id, { active: true });
        }, title);
    await call('tabs', { action: 'select', tab: /t\d+(?=[^\n]*NW-2398)/.exec(await call('tabs', { action: 'list' }))[0] });
    await show('NW-2398');
    await sleep(900);
    shoot('look');
    // back on their own page, Alma done
    await show('Offsite');
    await sleep(22000);
    shoot('behind');
} finally {
    await browser?.close().catch(() => {});
    if (pid)
        try {
            process.kill(Number(pid));
        } catch {
            /* gone already */
        }
    web.close();
    alma.close();
}

// ---- the pictures -------------------------------------------------------------

const url = f => `data:image/png;base64,${readFileSync(f).toString('base64')}`;
const mark = url('electron/chrome-extension/icons/icon128.png');
const plain = `*{box-sizing:border-box}body{margin:0;background:#f3f3f4;color:#1c1c1e;font-family:-apple-system,system-ui,sans-serif;-webkit-font-smoothing:antialiased}`;
const headless = await chromium.launch({ executablePath: exe });
const draw = async (name, w, h, html) => {
    const p = await headless.newPage({ viewport: { width: w, height: h } });
    await p.setContent(html);
    await p.evaluate(() => Promise.all([...document.images].map(i => i.decode())));
    await p.screenshot({ path: path.join(out, `${name}.png`) });
    await p.close();
};
const shot = (name, words, file, over = '') =>
    draw(
        name,
        1280,
        800,
        `<style>${plain}h1{margin:0;height:118px;display:grid;place-items:center;font-size:34px;font-weight:600;letter-spacing:-.6px}img{display:block;margin:0 auto;width:${W}px;height:${H}px;border-radius:12px;box-shadow:0 0 0 1px #0000001a,0 12px 32px #00000014}</style><h1>${words}</h1><img src="${url(file)}">${over}`
    );
// the test draws no window buttons: the system does, in the app
const lights =
    '<style>i{position:absolute;top:131px;width:14px;height:14px;border-radius:50%;background:#c3c6cb}</style>' +
    [73, 96, 119].map(x => `<i style="left:${x}px"></i>`).join('');
if (chat) await shot('1-ask', 'Ask Alma, in your own words', chat, lights);
await shot('2-behind', 'It works in a tab group of its own, behind yours', path.join(dir, 'behind.png'));
await shot('3-look', 'Have a look at any time, or cancel', path.join(dir, 'look.png'));
await draw(
    'tile',
    440,
    280,
    `<style>${plain}body{display:grid;place-content:center;justify-items:center;height:280px;gap:16px}img{width:84px}b{font-size:26px;font-weight:600;letter-spacing:-.4px}</style><img src="${mark}"><b>Alma Browser</b>`
);
await headless.close();
rmSync(dir, { recursive: true, force: true });
console.log(out);
process.exit(0);
