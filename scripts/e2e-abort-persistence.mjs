// Regression harness for PM-121 #1: "abort stale flush".
//
// Bug shape: clicking Stop during a tool turn corrects incomplete tool parts
// to 'output-error' and persists — but the streaming loop's deferred DB flush
// (pendingStreamingDbWrite) still ran afterwards and overwrote the corrected
// row with the PRE-abort snapshot (tools back to pending). The UI looked right
// until you switched away and back / reloaded, then showed spinners forever.
// Guard under test: server.ts skips the deferred flush when
// abortController.signal.aborted.
//
// Run against a dev app with CDP on :9222 and its window visible:
//   node scripts/e2e-abort-persistence.mjs
// PASS = after Stop, the DB's tool parts settle to a terminal state
// ('output-error' / 'output-available') and STAY terminal across the deferred-
// flush window and a full page reload. Any regression to 'input-available' /
// 'input-streaming' after the stop is the resurrected bug.
import WebSocket from 'ws';
import { execSync } from 'node:child_process';

const targets = await (await fetch('http://localhost:9222/json')).json();
const page = targets.find(t => t.type === 'page' && /5173/.test(t.url) && !/more-menu|appshot|quick-chat|settings/.test(t.url));
if (!page) {
    console.log('ABORT: no app page on :9222');
    process.exit(1);
}
let ws = new WebSocket(page.webSocketDebuggerUrl, { maxPayload: 64 * 1024 * 1024 });
await new Promise(r => ws.on('open', r));
let mid = 0;
const pending = new Map();
const wirePump = sock =>
    sock.on('message', raw => {
        const m = JSON.parse(raw.toString());
        if (m.id && pending.has(m.id)) {
            pending.get(m.id)(m);
            pending.delete(m.id);
        }
    });
wirePump(ws);
const send = (method, params = {}) => new Promise(res => { const id = ++mid; pending.set(id, res); ws.send(JSON.stringify({ id, method, params })); });
const evalJs = async e => (await send('Runtime.evaluate', { expression: e, returnByValue: true, awaitPromise: true })).result?.result?.value;
execSync(`osascript -e 'tell application "System Events" to set frontmost of (first process whose name is "Electron") to true'`);
const sleep = ms => new Promise(r => setTimeout(r, ms));
await sleep(700);

const type = async t => await evalJs(`(() => { const ta=document.querySelector('textarea'); if(!ta) return 'NO-TA'; const s=Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype,'value').set; s.call(ta,${JSON.stringify(t)}); ta.dispatchEvent(new Event('input',{bubbles:true})); return 'ok'; })()`);
const clickSubmit = async () => await evalJs(`(() => { const bs=[...document.querySelectorAll('button.prompt-submit-button:not([disabled])')]; const b=bs.find(x=>!x.querySelector('svg[class*="square"]')); if(!b) return 'NO-BTN'; b.click(); return 'ok'; })()`);
const clickStop = async () => await evalJs(`(() => { const bs=[...document.querySelectorAll('button.prompt-submit-button')]; const b=bs.find(x=>x.querySelector('svg[class*="square"]')); if(!b) return 'NO-STOP'; b.click(); return 'ok'; })()`);
const isStreaming = async () => await evalJs(`!!document.querySelector('.prompt-submit-button svg[class*="square"]')`);
const hash = async () => await evalJs('location.hash');

/** All tool-part states of the thread's messages, straight from the API (= DB truth). */
const toolStates = async threadId => {
    const d = await (await fetch(`http://localhost:24001/api/threads/${threadId}`)).json();
    const t = d.thread ?? d;
    const states = [];
    for (const m of t.messages ?? []) {
        for (const p of m.message?.parts ?? []) {
            if (p.toolCallId) states.push(p.state ?? '?');
        }
    }
    return states;
};
const NON_TERMINAL = new Set(['input-streaming', 'input-available']);
const allTerminal = states => states.length > 0 && states.every(s => !NON_TERMINAL.has(s));

console.log('=== start a long tool turn ===');
await evalJs(`location.hash = '#/'`);
await sleep(2500);
await type('请用 Bash 工具运行这条命令（不需要确认，直接跑）：for i in $(seq 1 90); do echo "tick-$i"; sleep 1; done');
await sleep(400);
console.log('submit:', await clickSubmit());

// Wait until a tool part actually exists and is running (DB shows a tool part).
let threadId = null;
let running = false;
for (let i = 0; i < 90; i++) {
    await sleep(1000);
    const h = await hash();
    if (h.startsWith('#/chat/')) threadId = h.replace('#/chat/', '');
    if (!threadId) continue;
    const states = await toolStates(threadId);
    if (states.some(s => NON_TERMINAL.has(s))) {
        running = true;
        console.log(`tool running after ~${i + 1}s, states=${JSON.stringify(states)}`);
        break;
    }
}
if (!running) {
    console.log('ABORT: tool never reached a running state (model may have refused) — inconclusive, not a failure');
    process.exit(1);
}

// Let the tool run long enough that a deferred streaming DB write is pending.
await sleep(4000);

console.log('=== Stop mid-tool ===');
console.log('stop:', await clickStop());
// Give stopGeneration time to correct + persist, and the (guarded) deferred
// flush window time to elapse — the historical bug fired ~1s after stop.
await sleep(5000);

const afterStop = await toolStates(threadId);
console.log('DB tool states 5s after stop:', JSON.stringify(afterStop));
const ok1 = allTerminal(afterStop);
console.log(ok1 ? 'PASS: all terminal right after stop' : 'FAIL: non-terminal state persisted after stop');

// The regression's signature is a LATE revert: wait well past any throttle and re-check.
await sleep(6000);
const late = await toolStates(threadId);
console.log('DB tool states +11s:', JSON.stringify(late));
const ok2 = allTerminal(late);
console.log(ok2 ? 'PASS: still terminal after the deferred-flush window' : 'FAIL: a late flush reverted tool state (PM-121 #1 is back)');

console.log('=== reload (persistence path — the lesson: switch-back "recovery" masks bugs) ===');
await evalJs(`location.reload()`);
await sleep(6000);
// Reload tears down the CDP target; reconnect.
try { ws.close(); } catch { /* already down */ }
const targets2 = await (await fetch('http://localhost:9222/json')).json();
const page2 = targets2.find(t => t.type === 'page' && /5173/.test(t.url) && !/more-menu|appshot|quick-chat|settings/.test(t.url));
ws = new WebSocket(page2.webSocketDebuggerUrl, { maxPayload: 64 * 1024 * 1024 });
await new Promise(r => ws.on('open', r));
wirePump(ws);
await evalJs(`location.hash = '#/chat/${threadId}'`);
await sleep(3500);

const afterReload = await toolStates(threadId);
const stillStreaming = await isStreaming();
console.log('DB tool states after reload:', JSON.stringify(afterReload), '| composer streaming:', stillStreaming);
const ok3 = allTerminal(afterReload) && !stillStreaming;
console.log(ok3 ? 'PASS: terminal + idle after reload' : 'FAIL: pending spinner survived reload');

console.log(ok1 && ok2 && ok3 ? '=== OVERALL PASS ===' : '=== OVERALL FAIL ===');
ws.close();
process.exit(ok1 && ok2 && ok3 ? 0 : 1);
