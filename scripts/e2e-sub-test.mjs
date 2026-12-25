// E2E: drive the real generateChatResponse path over /ws/threads with the
// claude-subscription provider (HTTP cloaking) + Bash tool. Verifies native
// tool calls work and that NO `claude -p` subprocess is spawned.
import WebSocket from 'ws';

const BASE = 'http://localhost:24001';
const MODEL = process.argv[2] || 'claude-subscription:claude-haiku-4-5-20251001';

async function main() {
    // 1. create thread
    const tRes = await fetch(`${BASE}/api/threads`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ title: 'e2e-sub-test', model: MODEL }),
    });
    const tJson = await tRes.json();
    const threadId = tJson.id || tJson.thread?.id || tJson.threadId;
    console.log('thread:', threadId, 'model:', MODEL);
    if (!threadId) { console.log('NO THREAD', JSON.stringify(tJson).slice(0, 400)); process.exit(1); }

    // 2. open WS and send generate_response
    const ws = new WebSocket('ws://localhost:24001/ws/threads');
    const events = [];
    let done = false;

    ws.on('open', () => {
        ws.send(JSON.stringify({
            type: 'generate_response',
            data: {
                threadId,
                model: MODEL,
                userMessage: { role: 'user', parts: [{ type: 'text', text: 'Run the bash command `echo HELLO_FROM_ALMA_E2E` and tell me its exact output.' }] },
                tools: ['Bash'],
                source: 'e2e-script',
            },
        }));
        console.log('sent generate_response');
    });

    ws.on('message', d => {
        let m; try { m = JSON.parse(d.toString()); } catch { return; }
        const t = m.type || m.event;
        // record only type + tiny summary to keep output small
        if (t && !['ping', 'pong', 'thread_updated'].includes(t)) {
            const summary = { type: t };
            if (m.data?.toolName || m.toolName) summary.tool = m.data?.toolName || m.toolName;
            if (typeof m.data?.delta === 'string') summary.delta = m.data.delta.slice(0, 40);
            events.push(summary);
        }
        if (t === 'generation_complete' || t === 'done' || t === 'generation_done' || t === 'complete' || t === 'generation_finished') done = true;
    });

    ws.on('error', e => console.log('WS error', e.message));

    // 3. wait up to 45s for completion
    const start = Date.now();
    while (!done && Date.now() - start < 45000) await new Promise(r => setTimeout(r, 500));
    ws.close();
    console.log('done:', done, 'elapsed:', ((Date.now() - start) / 1000).toFixed(1) + 's');
    console.log('event types seen:', JSON.stringify([...new Set(events.map(e => e.type))]));

    // 4. fetch saved messages and inspect
    const mRes = await fetch(`${BASE}/api/threads/${threadId}/messages`);
    const mJson = await mRes.json();
    const msgs = mJson.messages || mJson || [];
    const assistant = msgs.filter(x => x.role === 'assistant');
    console.log('=== assistant messages:', assistant.length, '===');
    for (const a of assistant) {
        const parts = a.parts || [];
        for (const p of parts) {
            if (p.type === 'text') console.log('  TEXT:', JSON.stringify((p.text || '').slice(0, 200)));
            else if (p.type?.startsWith('tool-') || p.type === 'dynamic-tool') {
                console.log('  TOOL-PART:', p.type, 'name=', p.toolName || p.type, 'state=', p.state, 'input=', JSON.stringify(p.input || p.args || {}).slice(0, 120), 'output=', JSON.stringify(p.output ?? p.result ?? '').slice(0, 160));
            } else console.log('  PART:', p.type);
        }
    }
    // literal [Tool: bash] check
    const full = JSON.stringify(assistant);
    console.log('=== literal "[Tool:" present in assistant?', /\[Tool:/i.test(full), '===');
}
main().catch(e => { console.log('FATAL', e.message); process.exit(1); });
