import fs from 'node:fs';
import path from 'node:path';

/**
 * Writes a self-contained stdio MCP server script that exposes Alma's selected
 * tools to the interactive `claude` CLI (via `--mcp-config`). This is how
 * claude-subscription does tool calling: claude can't emit AI SDK tool-calls and
 * won't follow text-format (hermes) tool calling — but it natively speaks MCP. The
 * bridge proxies `tools/call` to Alma's loopback `POST /api/tools/invoke`, so the
 * tools execute in-process (same path as PTC) and claude runs the whole tool loop
 * inside its own session.
 *
 * The script has NO dependencies (pure Node built-ins) so it can run from a temp
 * dir. It speaks newline-delimited JSON-RPC (the MCP stdio framing) and handles
 * `initialize` / `notifications/initialized` / `tools/list` / `tools/call`.
 *
 * Required env when claude spawns it:
 *   - ALMA_API_URL    base URL of the Alma loopback server (e.g. http://localhost:24001)
 *   - ALMA_TOOLS_FILE path to a JSON file: [{ name, description, inputSchema }]
 *   - ALMA_THREAD_ID  (optional) thread id for the loopback execution context
 */
const BRIDGE_SOURCE = String.raw`
'use strict';
const fs = require('node:fs');
const TOOLS_FILE = process.env.ALMA_TOOLS_FILE;
const API = (process.env.ALMA_API_URL || 'http://localhost:24001').replace(/\/$/, '');
const THREAD_ID = process.env.ALMA_THREAD_ID || 'claude-subscription';

function loadTools() {
    try {
        return JSON.parse(fs.readFileSync(TOOLS_FILE, 'utf8'));
    } catch {
        return [];
    }
}

function send(obj) {
    process.stdout.write(JSON.stringify(obj) + '\n');
}

async function callTool(name, args) {
    try {
        const resp = await fetch(API + '/api/tools/invoke', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ name, args: args || {}, context: { threadId: THREAD_ID, messageId: 'claude-subscription', source: 'claude-subscription' } }),
        });
        let data = null;
        try {
            data = await resp.json();
        } catch {
            /* non-json */
        }
        if (!resp.ok || !data || data.error) {
            const msg = (data && data.error) || 'HTTP ' + resp.status;
            return { content: [{ type: 'text', text: 'Tool error: ' + msg }], isError: true };
        }
        const result = data.result;
        // Alma tools already return the MCP result shape ({content:[{type,text}], isError?}) —
        // pass it through directly so claude sees native content instead of nested JSON.
        if (result && typeof result === 'object' && Array.isArray(result.content)) {
            return { content: result.content, isError: !!result.isError };
        }
        const text = typeof result === 'string' ? result : JSON.stringify(result);
        return { content: [{ type: 'text', text: text }], isError: false };
    } catch (e) {
        return { content: [{ type: 'text', text: 'Tool invocation failed: ' + (e && e.message ? e.message : String(e)) }], isError: true };
    }
}

async function handle(msg) {
    const id = msg.id;
    const method = msg.method;
    if (method === 'initialize') {
        send({
            jsonrpc: '2.0',
            id: id,
            result: {
                protocolVersion: (msg.params && msg.params.protocolVersion) || '2025-03-26',
                capabilities: { tools: {} },
                serverInfo: { name: 'alma', version: '0.0.1' },
            },
        });
    } else if (method === 'notifications/initialized' || method === 'initialized') {
        // notification — no response
    } else if (method === 'tools/list') {
        const tools = loadTools().map(t => ({
            name: t.name,
            description: t.description || '',
            inputSchema: t.inputSchema && t.inputSchema.type ? t.inputSchema : { type: 'object', properties: {} },
        }));
        send({ jsonrpc: '2.0', id: id, result: { tools: tools } });
    } else if (method === 'tools/call') {
        const params = msg.params || {};
        const result = await callTool(params.name, params.arguments);
        send({ jsonrpc: '2.0', id: id, result: result });
    } else if (method === 'ping') {
        send({ jsonrpc: '2.0', id: id, result: {} });
    } else if (id !== undefined && id !== null) {
        send({ jsonrpc: '2.0', id: id, error: { code: -32601, message: 'Method not found: ' + method } });
    }
}

let buf = '';
process.stdin.on('data', chunk => {
    buf += chunk.toString('utf8');
    let nl;
    while ((nl = buf.indexOf('\n')) >= 0) {
        const line = buf.slice(0, nl).replace(/\r$/, '');
        buf = buf.slice(nl + 1);
        if (!line.trim()) continue;
        let msg;
        try {
            msg = JSON.parse(line);
        } catch {
            continue;
        }
        Promise.resolve(handle(msg)).catch(() => {});
    }
});
process.stdin.on('end', () => process.exit(0));
`;

export const MCP_SERVER_NAME = 'alma';

/** Write the bridge script into `dir` and return its absolute path. */
export function writeMcpBridgeScript(dir: string): string {
    const scriptPath = path.join(dir, 'mcp-bridge.cjs');
    fs.writeFileSync(scriptPath, BRIDGE_SOURCE, { mode: 0o644 });
    return scriptPath;
}
