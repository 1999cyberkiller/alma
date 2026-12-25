/* eslint-disable @typescript-eslint/no-explicit-any */
import { tool, zodSchema, type ToolSet } from 'ai';
import { z } from 'zod';
import * as fs from 'fs';
import * as path from 'path';
import { app } from './headless/electron-shim';
import { buildChildNoProxy } from './proxy-bypass';
import { EventEmitter } from 'events';
import type { Client } from '@modelcontextprotocol/sdk/client/index.js';
import { mcpToolResultToModelOutput } from './turn-history';
import type { Transport } from '@modelcontextprotocol/sdk/shared/transport.js';
import type { Tool as MCPToolType } from '@modelcontextprotocol/sdk/types.js';
import { loadMcpSdk, mcpSdk } from './mcp-sdk';
import * as http from 'http'; // go-bridge(mcp)
import { isMCPStdioConfig, isMCPRemoteConfig, type MCPServerConfigData, type MCPStdioConfigData, type MCPRemoteConfigData } from './database-schema';
import { mcpOAuthManager } from './mcp-oauth-service';
import { withAgentPluginServers } from './agentPlugins';
import { currentLlmSession } from './llm-session';
import { healToolInput } from './tools/toolCallRepair';
import {
    extractToolResultSafetyDirective,
    parseToolResultSafetyMode,
    setToolResultSafetyModeOverride,
    TOOL_RESULT_SAFETY_META_KEY,
    type ToolResultSafetyMode,
} from './tools/toolResultCleaner';

// MCP Protocol Types (for compatibility)
interface MCPTool {
    name: string;
    description?: string;
    _meta?: Record<string, unknown>;
    inputSchema: {
        type: 'object';
        properties?: Record<string, any>;
        required?: string[];
    };
}

// MCP Resource Types
interface MCPResourceAnnotations {
    audience?: ('user' | 'assistant')[];
    priority?: number;
    lastModified?: string;
}

interface MCPResource {
    uri: string;
    name: string;
    title?: string;
    description?: string;
    mimeType?: string;
    size?: number;
    annotations?: MCPResourceAnnotations;
}

interface MCPResourceTemplate {
    uriTemplate: string;
    name: string;
    title?: string;
    description?: string;
    mimeType?: string;
    annotations?: MCPResourceAnnotations;
}

interface MCPResourceTextContent {
    uri: string;
    mimeType?: string;
    text: string;
}

interface MCPResourceBlobContent {
    uri: string;
    mimeType?: string;
    blob: string;
}

type MCPResourceContent = MCPResourceTextContent | MCPResourceBlobContent;

// Re-use types from database-schema (exported as MCPServerConfigData)
type MCPServerConfig = MCPServerConfigData;

interface MCPConfig {
    mcpServers: Record<string, MCPServerConfig>;
}

// Server instance with official SDK client
interface MCPServerInstance {
    name: string;
    config: MCPServerConfig;
    client: Client;
    transport: Transport;
    tools: MCPTool[];
    resources: MCPResource[];
    resourceTemplates: MCPResourceTemplate[];
    subscribedResources: Set<string>;
    supportsResourceSubscription: boolean;
    initialized: boolean;
    lastError?: string;
}

/**
 * Convert a string to DNS-compatible format (lowercase letters, numbers, hyphens only)
 */
export function toDnsFormat(name: string): string {
    return name
        .toLowerCase()
        .replace(/[^a-z0-9-]/g, '-') // Replace non-alphanumeric chars with hyphens
        .replace(/-+/g, '-') // Collapse multiple hyphens into one
        .replace(/^-|-$/g, ''); // Remove leading/trailing hyphens
}

/**
 * Sanitize a tool name to match OpenAI's tool name regex: ^[a-zA-Z0-9_-]+$
 * Replaces invalid characters (slashes, dots, spaces, etc.) with underscores.
 * Returns a fallback name if the result would be empty.
 */
export function sanitizeMCPToolName(name: string): string {
    const sanitized = name
        .replace(/[^a-zA-Z0-9_-]/g, '_') // Replace invalid chars with underscores
        .replace(/_+/g, '_') // Collapse multiple underscores into one
        .replace(/^_|_$/g, ''); // Remove leading/trailing underscores
    return sanitized || 'unnamed_tool';
}

/**
 * Build a full MCP tool ID from server name and tool name.
 * Format: {dns-server-name}__{sanitized-tool-name}
 */
export function buildMCPToolId(server: string, tool: string): string {
    return `${toDnsFormat(server)}__${sanitizeMCPToolName(tool)}`;
}

// How long a server may take to start, in seconds. A hub that fronts hundreds
// of tools can take most of a minute to answer tools/list (X: @yulynnlynn, 535
// tools, ~45s), so a list gets 120s; a dead server still fails. mcp.json can set
// it per server (`startupTimeoutSec`, or Codex's `startup_timeout_sec`), which
// then covers the connect handshake too. server-go/internal/mcpclient keeps the
// same numbers.
export const DEFAULT_MCP_LIST_TIMEOUT_SEC = 120;
const DEFAULT_MCP_STDIO_CONNECT_TIMEOUT_SEC = 60;
const DEFAULT_MCP_REMOTE_CONNECT_TIMEOUT_SEC = 30;
// setTimeout fires at once past 2^31-1 ms; a day is more than any server needs.
const MAX_MCP_STARTUP_TIMEOUT_SEC = 24 * 60 * 60;
// A server whose cursors never end still stops being asked.
const MAX_MCP_LIST_PAGES = 1000;

/** The server's own startup timeout from mcp.json, in seconds (undefined: not set or not a positive number). */
export function mcpStartupTimeoutSec(config: unknown): number | undefined {
    if (!config || typeof config !== 'object') return undefined;
    const c = config as Record<string, unknown>;
    for (const v of [c.startupTimeoutSec, c.startup_timeout_sec]) {
        if (typeof v === 'number' && Number.isFinite(v) && v > 0) return Math.min(v, MAX_MCP_STARTUP_TIMEOUT_SEC);
    }
    return undefined;
}

/**
 * Runs work, failing with "<what> timeout after <seconds>s" once the time is
 * up. The signal given to work is aborted then, so its requests stop too.
 */
export async function withMCPTimeout<T>(seconds: number, what: string, work: (signal: AbortSignal) => Promise<T>): Promise<T> {
    const abort = new AbortController();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const timeout = new Promise<never>((_, reject) => {
        timer = setTimeout(() => {
            const error = new Error(`${what} timeout after ${seconds}s`);
            abort.abort(error);
            reject(error);
        }, seconds * 1000);
    });
    try {
        return await Promise.race([work(abort.signal), timeout]);
    } finally {
        clearTimeout(timer);
    }
}

/** The SDK's own per-request options under a timeout of `seconds`: its 60s default must not cut in first. */
function mcpRequestOptions(seconds: number, signal: AbortSignal) {
    return { timeout: seconds * 1000 + 1000, signal };
}

/** Every page of a paginated MCP list (nextCursor), in order. */
export async function collectMCPPages<P extends { nextCursor?: string }, T>(
    fetchPage: (cursor: string | undefined) => Promise<P>,
    items: (page: P) => T[] | undefined
): Promise<T[]> {
    const all: T[] = [];
    const seen = new Set<string>();
    let cursor: string | undefined;
    for (let i = 0; i < MAX_MCP_LIST_PAGES; i++) {
        const page = await fetchPage(cursor);
        all.push(...(items(page) || []));
        const next = page.nextCursor;
        if (typeof next !== 'string' || next === '' || seen.has(next)) break;
        seen.add(next);
        cursor = next;
    }
    return all;
}

type MCPListClient = Pick<Client, 'listTools' | 'listResources' | 'listResourceTemplates'>;

/** tools/list, every page, within `seconds`. */
export async function listMCPTools(client: Pick<Client, 'listTools'>, seconds: number): Promise<MCPToolType[]> {
    const tools = await withMCPTimeout(seconds, 'listTools', signal =>
        collectMCPPages(
            cursor => client.listTools(cursor === undefined ? undefined : { cursor }, mcpRequestOptions(seconds, signal)),
            page => page.tools
        )
    );
    // The SDK keeps the output schemas of the last listTools() page for
    // callTool's structured-content check; give it every page's.
    const cache = (client as { cacheToolMetadata?: (tools: MCPToolType[]) => void }).cacheToolMetadata;
    if (typeof cache === 'function') cache.call(client, tools);
    return tools;
}

/** resources/list, every page, within `seconds`. */
export async function listMCPResources(client: Pick<MCPListClient, 'listResources'>, seconds: number): Promise<any[]> {
    return withMCPTimeout(seconds, 'listResources', signal =>
        collectMCPPages(
            cursor => client.listResources(cursor === undefined ? undefined : { cursor }, mcpRequestOptions(seconds, signal)),
            page => page.resources
        )
    );
}

/** resources/templates/list, every page, within `seconds`. */
export async function listMCPResourceTemplates(client: Pick<MCPListClient, 'listResourceTemplates'>, seconds: number): Promise<any[]> {
    return withMCPTimeout(seconds, 'listResourceTemplates', signal =>
        collectMCPPages(
            cursor => client.listResourceTemplates(cursor === undefined ? undefined : { cursor }, mcpRequestOptions(seconds, signal)),
            page => page.resourceTemplates
        )
    );
}

/** client.connect (transport start + initialize) within `seconds`. */
async function connectMCPClient(client: Client, transport: Transport, seconds: number): Promise<void> {
    await withMCPTimeout(seconds, 'Connection', signal => client.connect(transport, mcpRequestOptions(seconds, signal)));
}

// go-bridge(turns) B7: marks the tools getMCPToolSet / getMCPResourceToolSet
// build (wrapToolsWithHooks' spread keeps it), so a Go turn can admit them and
// run the call itself on the connection the Go server already owns.
/**
 * fetch for Node's own MCP transports: each request says it is Alma and names
 * the chat it is for (currentLlmSession) as x-session-id and
 * X-Magpie-Session, as Go's mcpclient does, so a gateway such as Magpie files
 * an MCP tool's search under the conversation (Discord: xinmm). A header the
 * server's config sets wins.
 */
export function mcpSessionFetch(input: string | URL | Request, init?: RequestInit): Promise<Response> {
    const headers = new Headers(init?.headers);
    if (!headers.has('user-agent')) headers.set('user-agent', 'alma');
    const session = currentLlmSession();
    if (session) {
        if (!headers.has('x-session-id')) headers.set('x-session-id', session);
        if (!headers.has('x-magpie-session')) headers.set('x-magpie-session', session);
    }
    return fetch(input, { ...init, headers });
}

export const MCP_TOOL_META = Symbol.for('alma.mcpTool');
export type MCPToolMeta = { server: string; tool: string } | { resource: 'list' | 'read' };

/**
 * Bring a tool call's arguments in line with the server's own inputSchema
 * before it goes out. Some callers reach callTool without AI SDK validation
 * (ACP agents, run_script, the CLI), and a model that writes `"60"` for an
 * integer gets a server-side deserialize error such as `invalid type: string
 * "60", expected u64` from Rust servers (Discord: Lutra.x).
 */
export function normalizeMCPToolArgs(inputSchema: MCPTool['inputSchema'] | undefined, args: unknown): unknown {
    if (!args || typeof args !== 'object' || Array.isArray(args)) return args;
    const healed = healToolInput(inputSchema, args);
    return healed.changed ? healed.input : args;
}

function resolveMCPToolMetadata(
    mcpTool: MCPTool,
    serverName: string
): {
    description: string;
    outputSafetyMode?: ToolResultSafetyMode;
} {
    const explicitMode = parseToolResultSafetyMode(mcpTool._meta?.[TOOL_RESULT_SAFETY_META_KEY]);
    const { text, mode: descriptionMode } = extractToolResultSafetyDirective(mcpTool.description);

    return {
        description: text || mcpTool.description || `Tool from MCP server: ${serverName}`,
        outputSafetyMode: explicitMode ?? descriptionMode,
    };
}

/**
 * Settings → Network's proxy (network.proxy) as the env a stdio MCP server
 * starts with, so npx, uvx and the server itself go through it; {} when it
 * is off or "system" (Discord: xinmm). The server's own env still wins.
 */
export function mcpProxyEnv(proxy: unknown): Record<string, string> {
    const p = (proxy && typeof proxy === 'object' ? proxy : {}) as Record<string, unknown>;
    const host = typeof p.host === 'string' ? p.host.trim() : '';
    const port = Number(p.port);
    if (!p.enabled || p.type === 'system' || !host || !Number.isInteger(port) || port < 1 || port > 65535) return {};
    const scheme = p.type === 'https' || p.type === 'socks5' ? p.type : 'http';
    const auth = typeof p.username === 'string' && p.username ? `${encodeURIComponent(p.username)}:${encodeURIComponent(typeof p.password === 'string' ? p.password : '')}@` : '';
    const url = `${scheme}://${auth}${host.includes(':') ? `[${host}]` : host}:${port}`;
    const env: Record<string, string> = { HTTP_PROXY: url, HTTPS_PROXY: url, http_proxy: url, https_proxy: url };
    if (scheme === 'socks5') env.ALL_PROXY = env.all_proxy = url;
    const customBypass = typeof p.bypass === 'string' ? p.bypass : typeof p.noProxy === 'string' ? p.noProxy : undefined;
    env.NO_PROXY = env.no_proxy = buildChildNoProxy(customBypass);
    return env;
}

class MCPClientManager extends EventEmitter {
    private servers: Map<string, MCPServerInstance> = new Map();
    /** The stdio servers' proxy env (mcpProxyEnv), set by the server. */
    proxyEnv: () => Record<string, string> = () => ({});
    private configPath: string;
    private initialized = false;
    private stderrBuffers: Map<string, string[]> = new Map();

    constructor() {
        super();
        this.configPath = path.join(app.getPath('home'), '.config', 'astra-app', 'mcp.json');
    }

    // go-bridge(mcp): when the Go server (server-go/internal/mcpclient) owns
    // the MCP connections, this process never connects a server itself.
    // `servers` is then a read-only copy of the Go server's state (pushed to
    // /__alma_go/mcp-state, newest seq wins), and every operation that needs
    // a live connection goes to the Go server's /__alma_go/mcp. Config
    // read/save stay here (same file, same bytes).
    private goMCP: { url: string; secret: string } | null = null;
    private goSeq = 0;

    useGoServer(url: string, secret: string): void {
        this.goMCP = { url, secret };
    }

    /** go-bridge(turns) B7: the Go server owns the connections (a Go turn may call it directly). */
    usesGoServer(): boolean {
        return this.goMCP !== null;
    }

    /** go-bridge(turntools): the Go MCP state `servers` holds (-1 while this process owns MCP). */
    goStateSeq(): number {
        return this.goMCP ? this.goSeq : -1;
    }

    applyGoState(state: any): void {
        if (!this.goMCP || !state || typeof state.seq !== 'number' || state.seq <= this.goSeq) return;
        this.goSeq = state.seq;
        const next = new Map<string, MCPServerInstance>();
        for (const s of Array.isArray(state.servers) ? state.servers : []) {
            next.set(s.name, {
                name: s.name,
                config: undefined as unknown as MCPServerConfig,
                client: undefined as unknown as Client,
                transport: undefined as unknown as Transport,
                tools: s.tools ?? [],
                resources: s.resources ?? [],
                resourceTemplates: s.resourceTemplates ?? [],
                subscribedResources: new Set(),
                supportsResourceSubscription: s.supportsResourceSubscription === true,
                initialized: s.initialized === true,
                ...(typeof s.lastError === 'string' ? { lastError: s.lastError } : {}),
            });
        }
        this.servers = next;
    }

    private goCall(op: string, body: Record<string, unknown> = {}): Promise<any> {
        const bridge = this.goMCP!;
        const payload = JSON.stringify({ op, ...body });
        return new Promise((resolve, reject) => {
            const req = http.request(
                new URL('/__alma_go/mcp', bridge.url),
                {
                    method: 'POST',
                    agent: false,
                    headers: { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(payload), 'X-Alma-Go-Secret': bridge.secret },
                },
                res => {
                    const chunks: Buffer[] = [];
                    res.on('data', c => chunks.push(c));
                    res.on('error', reject);
                    res.on('end', () => {
                        const text = Buffer.concat(chunks).toString('utf-8');
                        if (res.statusCode !== 200) return reject(new Error(`MCP bridge ${op}: HTTP ${res.statusCode} ${text}`));
                        let r: any;
                        try {
                            r = JSON.parse(text);
                        } catch (e) {
                            return reject(e);
                        }
                        this.applyGoState(r.state);
                        const err = r.error;
                        if (err && typeof err === 'object') {
                            if (typeof err.code !== 'number') return reject(new Error(err.message));
                            // The SDK is loaded only here: behind Go, Node never runs MCP itself.
                            return void loadMcpSdk().then(({ McpError }) => reject(new McpError(err.code, err.message, err.data)), reject);
                        }
                        resolve(r);
                    });
                }
            );
            req.on('error', reject);
            req.end(payload);
        });
    }

    /** The Go server's calls into the OAuth provider (tokens and PKCE state live here). */
    async handleGoOAuth(body: any): Promise<Record<string, unknown>> {
        const { auth } = await loadMcpSdk();
        const name = String(body?.name ?? '');
        const url = String(body?.url ?? '');
        switch (body?.op) {
            case 'prepare': {
                const r = await mcpOAuthManager.refreshTokenIfNeeded(name, url);
                if (r === 'needs_reauth') {
                    console.log(`[MCP:${name}] OAuth token needs re-authorization, notifying UI`);
                    mcpOAuthManager.notifyNeedsReauth(name, name);
                }
                return { result: r };
            }
            case 'tokens': {
                const tokens = await mcpOAuthManager.getProviderForServer(name, url).tokens();
                return tokens?.access_token ? { token: tokens.access_token } : {};
            }
            case 'auth': {
                const headers = body?.headers && typeof body.headers === 'object' ? body.headers : {};
                const result = await auth(mcpOAuthManager.getProviderForServer(name, url), {
                    serverUrl: new URL(url),
                    resourceMetadataUrl: typeof body?.resourceMetadataUrl === 'string' ? new URL(body.resourceMetadataUrl) : undefined,
                    scope: typeof body?.scope === 'string' ? body.scope : undefined,
                    fetchFn: (u: string | URL, init?: RequestInit) =>
                        fetch(u, { ...init, headers: { ...headers, ...Object.fromEntries(new Headers(init?.headers).entries()) } }),
                });
                return { result };
            }
        }
        throw new Error(`unknown op ${String(body?.op)}`);
    }
    // end go-bridge(mcp)

    private formatErrorMessage(error: unknown, serverName?: string): string {
        if (!(error instanceof Error)) {
            return String(error);
        }

        let message = error.message;

        // Include cause if available
        const cause = (error as Error & { cause?: unknown }).cause;
        if (cause instanceof Error) {
            message += ` (${cause.message})`;
        } else if (cause) {
            message += ` (${String(cause)})`;
        }

        // Include stderr output if available and this is a connection error
        if (serverName) {
            const stderrLines = this.stderrBuffers.get(serverName);
            if (stderrLines && stderrLines.length > 0) {
                const stderrOutput = stderrLines.join('\n');
                message = `${stderrOutput}\n\n${message}`;
            }
        }

        return message;
    }

    private readConfig(): MCPConfig {
        try {
            if (fs.existsSync(this.configPath)) {
                const content = fs.readFileSync(this.configPath, 'utf-8');
                return JSON.parse(content);
            }
        } catch (error) {
            console.error('[MCP] Error reading config:', error);
        }
        return { mcpServers: {} };
    }

    getConfig(): MCPConfig {
        return this.readConfig();
    }

    getConfigPath(): string {
        return this.configPath;
    }

    saveConfig(config: MCPConfig): void {
        try {
            const configDir = path.dirname(this.configPath);
            if (!fs.existsSync(configDir)) {
                fs.mkdirSync(configDir, { recursive: true });
            }
            fs.writeFileSync(this.configPath, JSON.stringify(config, null, 2));
            console.log('[MCP] Config saved');
        } catch (error) {
            console.error('[MCP] Error saving config:', error);
            throw error;
        }
    }

    /**
     * The servers to start: mcp.json's, then the MCP servers of installed Agent
     * Plugins (~/.agents/plugins). Never saved back into mcp.json.
     */
    private runtimeServers(): Record<string, MCPServerConfig> {
        return withAgentPluginServers(this.readConfig().mcpServers, app.getPath('home'));
    }

    async initialize(): Promise<void> {
        if (this.goMCP) return void (await this.goCall('initialize')); // go-bridge(mcp)
        if (this.initialized) return;

        const servers = this.runtimeServers();
        console.log('[MCP] Initializing with config:', Object.keys(servers));

        // Start all servers in parallel to avoid blocking on slow servers (e.g., OAuth servers)
        const serverEntries = Object.entries(servers);
        await Promise.allSettled(serverEntries.map(([serverName, serverConfig]) => this.startServer(serverName, serverConfig)));

        this.initialized = true;
        console.log('[MCP] Initialization complete');
    }

    async refresh(): Promise<void> {
        if (this.goMCP) return void (await this.goCall('refresh')); // go-bridge(mcp)
        // Stop all existing servers
        await this.stopAll();
        this.initialized = false;
        // Re-initialize
        await this.initialize();
    }

    private async startServer(name: string, config: MCPServerConfig): Promise<void> {
        const { Client } = await loadMcpSdk();
        console.log(`[MCP] Starting server: ${name}`);

        // Connection timeout: 30 seconds for remote servers (OAuth can be slow), 60 seconds for stdio;
        // each list gets 120s. The server's startupTimeoutSec, when set, is used for all of them.
        const isRemote = isMCPRemoteConfig(config);
        const startupTimeoutSec = mcpStartupTimeoutSec(config);
        const connectTimeoutSec = startupTimeoutSec ?? (isRemote ? DEFAULT_MCP_REMOTE_CONNECT_TIMEOUT_SEC : DEFAULT_MCP_STDIO_CONNECT_TIMEOUT_SEC);
        const listTimeoutSec = startupTimeoutSec ?? DEFAULT_MCP_LIST_TIMEOUT_SEC;

        try {
            let transport: Transport;
            let client: Client;
            let connected = false;

            if (isMCPStdioConfig(config)) {
                transport = await this.createStdioTransport(name, config);
                client = new Client({
                    name: 'alma',
                    version: '1.0.0',
                });

                // Connect and initialize with timeout
                await connectMCPClient(client, transport, connectTimeoutSec);
                connected = true;
            } else if (isRemote) {
                // Try Streamable HTTP first, fall back to SSE on connection failure
                const result = await this.connectRemoteServer(name, config, connectTimeoutSec);
                transport = result.transport;
                client = result.client;
                connected = true;
            } else {
                console.error(`[MCP:${name}] Unknown config type`);
                return;
            }

            if (!connected) {
                throw new Error('Failed to connect');
            }

            const instance: MCPServerInstance = {
                name,
                config,
                client,
                transport,
                tools: [],
                resources: [],
                resourceTemplates: [],
                subscribedResources: new Set(),
                supportsResourceSubscription: false,
                initialized: false,
            };

            this.servers.set(name, instance);
            console.log(`[MCP:${name}] Connected`);

            // Get server capabilities
            const serverInfo = client.getServerCapabilities?.() || {};

            // Discover tools (every page)
            const tools = await listMCPTools(client, listTimeoutSec);
            instance.tools = tools.map((t: MCPToolType) => ({
                name: t.name,
                description: t.description,
                _meta: t._meta as Record<string, unknown> | undefined,
                inputSchema: t.inputSchema as MCPTool['inputSchema'],
            }));

            // Discover resources if server supports them
            if (serverInfo.resources) {
                instance.supportsResourceSubscription = serverInfo.resources.subscribe === true;

                try {
                    const resources = await listMCPResources(client, listTimeoutSec);
                    instance.resources = resources.map((r: any) => ({
                        uri: r.uri,
                        name: r.name,
                        title: r.title,
                        description: r.description,
                        mimeType: r.mimeType,
                        size: r.size,
                        annotations: r.annotations,
                    }));
                    console.log(`[MCP:${name}] Discovered ${instance.resources.length} resources`);
                } catch (e) {
                    console.warn(`[MCP:${name}] Failed to list resources:`, e);
                }

                // Discover resource templates
                try {
                    const resourceTemplates = await listMCPResourceTemplates(client, listTimeoutSec);
                    instance.resourceTemplates = resourceTemplates.map((t: any) => ({
                        uriTemplate: t.uriTemplate,
                        name: t.name,
                        title: t.title,
                        description: t.description,
                        mimeType: t.mimeType,
                        annotations: t.annotations,
                    }));
                    console.log(`[MCP:${name}] Discovered ${instance.resourceTemplates.length} resource templates`);
                } catch (e) {
                    console.warn(`[MCP:${name}] Failed to list resource templates:`, e);
                }

                // Setup notification handlers for resource changes
                this.setupResourceNotificationHandlers(name, client);
            }

            instance.initialized = true;
            instance.lastError = undefined;
            // Clean up stderr buffer after successful initialization
            this.stderrBuffers.delete(name);
            console.log(`[MCP:${name}] Server initialized with ${instance.tools.length} tools, ${instance.resources.length} resources`);
        } catch (error) {
            console.error(`[MCP:${name}] Failed to start server:`, error);
            const instance = this.servers.get(name);
            if (instance) {
                instance.lastError = this.formatErrorMessage(error, name);
            } else {
                // Create a placeholder instance with error
                this.servers.set(name, {
                    name,
                    config,
                    client: new Client({ name: 'alma', version: '1.0.0' }),
                    transport: null as any,
                    tools: [],
                    resources: [],
                    resourceTemplates: [],
                    subscribedResources: new Set(),
                    supportsResourceSubscription: false,
                    initialized: false,
                    lastError: this.formatErrorMessage(error, name),
                });
            }
            // Clean up stderr buffer after capturing error
            this.stderrBuffers.delete(name);
        }
    }

    private async createStdioTransport(name: string, config: MCPStdioConfigData): Promise<Transport> {
        const { StdioClientTransport } = await loadMcpSdk();
        // Initialize stderr buffer for this server
        this.stderrBuffers.set(name, []);

        const transport = new StdioClientTransport({
            command: config.command,
            args: config.args,
            env: { ...this.proxyEnv(), ...config.env },
            ...(config.cwd ? { cwd: config.cwd } : {}),
            stderr: 'pipe',
        });

        // Attach stderr listener immediately (before start) to capture early output
        const stderrStream = transport.stderr;
        if (stderrStream) {
            stderrStream.on('data', (chunk: Buffer | string) => {
                const text = typeof chunk === 'string' ? chunk : chunk.toString();
                console.error(`[MCP:${name}:stderr] ${text.trim()}`);
                const buffer = this.stderrBuffers.get(name);
                if (buffer) {
                    buffer.push(text.trim());
                    // Keep only the last 10 lines to avoid memory issues
                    if (buffer.length > 10) {
                        buffer.shift();
                    }
                }
            });
        }

        return transport;
    }

    private async connectRemoteServer(name: string, config: MCPRemoteConfigData, connectTimeoutSec: number): Promise<{ transport: Transport; client: Client }> {
        const { Client, SSEClientTransport, StreamableHTTPClientTransport } = await loadMcpSdk();
        const url = new URL(config.url);

        // Get OAuth provider for this server (will be used if server requires OAuth)
        // Use the server name as the OAuth identifier (tokens are stored by server name)
        const authProvider = mcpOAuthManager.getProviderForServer(name, config.url);

        // Proactively refresh OAuth token if it's expired or expiring soon
        // This prevents connection failures due to stale tokens after app restart
        const refreshResult = await mcpOAuthManager.refreshTokenIfNeeded(name, config.url);
        if (refreshResult === 'needs_reauth') {
            console.log(`[MCP:${name}] OAuth token needs re-authorization, notifying UI`);
            // Notify the renderer so UI can show a re-auth prompt to the user
            mcpOAuthManager.notifyNeedsReauth(name, name);
        }

        const connectWithTimeout = (transport: Transport, client: Client) => connectMCPClient(client, transport, connectTimeoutSec);

        // Determine transport type from config (default: streamable-http with SSE fallback)
        const transportType = config.transport || 'streamable-http';

        // If SSE is explicitly requested, use SSE only (no fallback)
        if (transportType === 'sse') {
            console.log(`[MCP:${name}] Using SSE transport (configured)`);
            const sseTransport = new SSEClientTransport(url, {
                requestInit: {
                    headers: config.headers,
                },
                fetch: mcpSessionFetch,
                authProvider,
            });
            const sseClient = new Client({
                name: 'alma',
                version: '1.0.0',
            });

            await connectWithTimeout(sseTransport, sseClient);
            console.log(`[MCP:${name}] Connected via SSE`);
            return { transport: sseTransport, client: sseClient };
        }

        // For streamable-http: try Streamable HTTP first, fall back to SSE on failure
        console.log(`[MCP:${name}] Trying Streamable HTTP transport...`);
        const streamableTransport = new StreamableHTTPClientTransport(url, {
            requestInit: {
                headers: config.headers,
            },
            fetch: mcpSessionFetch,
            authProvider,
        });
        const streamableClient = new Client({
            name: 'alma',
            version: '1.0.0',
        });

        try {
            await connectWithTimeout(streamableTransport, streamableClient);
            console.log(`[MCP:${name}] Connected via Streamable HTTP`);
            return { transport: streamableTransport, client: streamableClient };
        } catch (streamableError) {
            console.log(`[MCP:${name}] Streamable HTTP failed: ${streamableError instanceof Error ? streamableError.message : streamableError}`);
            console.log(`[MCP:${name}] Falling back to SSE transport...`);

            // Close the failed client
            try {
                await streamableClient.close();
            } catch {
                // Ignore close errors
            }

            // Fall back to SSE transport
            const sseTransport = new SSEClientTransport(url, {
                requestInit: {
                    headers: config.headers,
                },
                fetch: mcpSessionFetch,
                authProvider,
            });
            const sseClient = new Client({
                name: 'alma',
                version: '1.0.0',
            });

            try {
                await connectWithTimeout(sseTransport, sseClient);
                console.log(`[MCP:${name}] Connected via SSE (fallback)`);
                return { transport: sseTransport, client: sseClient };
            } catch (sseError) {
                // Close the failed client
                try {
                    await sseClient.close();
                } catch {
                    // Ignore close errors
                }

                // Both transports failed, throw with combined error info
                const streamableMsg = streamableError instanceof Error ? streamableError.message : String(streamableError);
                const sseMsg = sseError instanceof Error ? sseError.message : String(sseError);
                throw new Error(`Streamable HTTP error: ${streamableMsg}; SSE error: ${sseMsg}`);
            }
        }
    }

    async callTool(serverName: string, toolName: string, args: any): Promise<any> {
        // go-bridge(mcp): the arguments are healed here, the call runs in Go.
        if (this.goMCP) {
            const schema = this.servers.get(serverName)?.tools.find(t => t.name === toolName)?.inputSchema;
            // session: the chat the call is for, which Go's request names
            // as x-session-id / X-Magpie-Session (Discord: xinmm).
            return (await this.goCall('callTool', { serverName, toolName, args: normalizeMCPToolArgs(schema, args), session: currentLlmSession() })).result;
        }
        const instance = this.servers.get(serverName);
        if (!instance || !instance.initialized) {
            throw new Error(`MCP server not available: ${serverName}`);
        }

        // 10 minute timeout for tool calls (default is 60s)
        const TOOL_CALL_TIMEOUT = 10 * 60 * 1000;

        const inputSchema = instance.tools.find(t => t.name === toolName)?.inputSchema;
        const result = await instance.client.callTool(
            {
                name: toolName,
                arguments: normalizeMCPToolArgs(inputSchema, args) as Record<string, unknown> | undefined,
            },
            undefined,
            { timeout: TOOL_CALL_TIMEOUT }
        );

        return result;
    }

    private async stopServer(name: string): Promise<void> {
        const instance = this.servers.get(name);
        if (instance) {
            try {
                await instance.client.close();
            } catch (error) {
                console.error(`[MCP:${name}] Error closing client:`, error);
            }
        }
        this.servers.delete(name);
        this.stderrBuffers.delete(name);
    }

    async stopAll(): Promise<void> {
        if (this.goMCP) return; // go-bridge(mcp): the Go server stops its own connections
        const stopPromises = Array.from(this.servers.keys()).map(name => this.stopServer(name));
        await Promise.all(stopPromises);
        this.servers.clear();
        this.initialized = false;
    }

    /**
     * Convert MCP tools to AI SDK ToolSet format
     * Uses naming convention: {serverName}__{toolName}
     */
    getMCPToolSet(): ToolSet {
        const toolSet: ToolSet = {};

        for (const [serverName, instance] of this.servers) {
            if (!instance.initialized) continue;

            for (const mcpTool of instance.tools) {
                const toolId = buildMCPToolId(serverName, mcpTool.name);
                const metadata = resolveMCPToolMetadata(mcpTool, serverName);
                setToolResultSafetyModeOverride(toolId, metadata.outputSafetyMode);

                // Convert MCP inputSchema to Zod schema
                const zodProperties: Record<string, z.ZodTypeAny> = {};
                const required = new Set(mcpTool.inputSchema.required || []);

                if (mcpTool.inputSchema.properties) {
                    for (const [propName, propSchema] of Object.entries(mcpTool.inputSchema.properties)) {
                        let zodType = this.jsonSchemaToZod(propSchema);
                        if (!required.has(propName)) {
                            zodType = zodType.optional();
                        }
                        zodProperties[propName] = zodType;
                    }
                }

                const inputSchema = z.object(zodProperties);

                toolSet[toolId] = tool({
                    description: metadata.description,
                    inputSchema: zodSchema(inputSchema),
                    execute: async args => {
                        try {
                            // Preserve the full MCP result — image/audio/resource
                            // parts are routed to the model via toModelOutput
                            // below. Previously this path flattened content to
                            // text, which silently dropped screenshots coming
                            // back from MCP servers (e.g. Playwright, our
                            // computer-use bridge).
                            const result = await this.callTool(serverName, mcpTool.name, args);
                            return result;
                        } catch (error) {
                            return {
                                __mcp_error: true,
                                message: error instanceof Error ? error.message : String(error),
                            };
                        }
                    },
                    // Translate MCP content parts into AI SDK tool result output.
                    toModelOutput: mcpToolResultToModelOutput,
                });
                (toolSet[toolId] as any)[MCP_TOOL_META] = { server: serverName, tool: mcpTool.name } satisfies MCPToolMeta; // go-bridge(turns) B7
            }
        }

        return toolSet;
    }

    private jsonSchemaToZod(schema: any): z.ZodTypeAny {
        if (!schema || !schema.type) {
            return z.any();
        }

        switch (schema.type) {
            case 'string': {
                let stringSchema = z.string();
                if (schema.enum) {
                    return z.enum(schema.enum as [string, ...string[]]);
                }
                if (schema.description) {
                    stringSchema = stringSchema.describe(schema.description);
                }
                return stringSchema;
            }
            case 'number':
            case 'integer': {
                let numberSchema = schema.type === 'integer' ? z.number().int() : z.number();
                if (schema.description) {
                    numberSchema = numberSchema.describe(schema.description);
                }
                return numberSchema;
            }
            case 'boolean':
                return z.boolean();
            case 'array':
                return z.array(this.jsonSchemaToZod(schema.items || {}));
            case 'object': {
                if (schema.properties) {
                    const objProps: Record<string, z.ZodTypeAny> = {};
                    const required = new Set(schema.required || []);
                    for (const [key, value] of Object.entries(schema.properties)) {
                        let propSchema = this.jsonSchemaToZod(value);
                        if (!required.has(key)) {
                            propSchema = propSchema.optional();
                        }
                        objProps[key] = propSchema;
                    }
                    return z.object(objProps);
                }
                return z.record(z.string(), z.any());
            }
            case 'null':
                return z.null();
            default:
                return z.any();
        }
    }

    getStatus(): { name: string; initialized: boolean; toolCount: number; resourceCount: number; lastError?: string }[] {
        return Array.from(this.servers.entries()).map(([name, instance]) => ({
            name,
            initialized: instance.initialized,
            toolCount: instance.tools.length,
            resourceCount: instance.resources.length,
            lastError: instance.lastError,
        }));
    }

    async reconnectServer(name: string): Promise<{ success: boolean; error?: string }> {
        if (this.goMCP) {
            // go-bridge(mcp)
            const r = await this.goCall('reconnect', { name });
            return r.success ? { success: true } : { success: false, error: r.error };
        }
        const serverConfig = this.runtimeServers()[name];

        if (!serverConfig) {
            return { success: false, error: `Server "${name}" not found in config` };
        }

        // Stop existing server if running
        await this.stopServer(name);

        // Start the server again
        await this.startServer(name, serverConfig);

        const instance = this.servers.get(name);
        if (instance?.initialized) {
            return { success: true };
        } else {
            return { success: false, error: instance?.lastError || 'Failed to connect' };
        }
    }

    getServerTools(serverName: string): MCPTool[] {
        return this.servers.get(serverName)?.tools || [];
    }

    getAllTools(): { serverName: string; tool: MCPTool }[] {
        const allTools: { serverName: string; tool: MCPTool }[] = [];
        for (const [serverName, instance] of this.servers) {
            for (const tool of instance.tools) {
                const metadata = resolveMCPToolMetadata(tool, serverName);
                allTools.push({
                    serverName,
                    tool: {
                        ...tool,
                        description: metadata.description,
                    },
                });
            }
        }
        return allTools;
    }

    // =====================
    // Resource Methods
    // =====================

    private setupResourceNotificationHandlers(serverName: string, client: Client): void {
        // Handle resource list changed notification
        const { ResourceListChangedNotificationSchema, ResourceUpdatedNotificationSchema } = mcpSdk();
        client.setNotificationHandler(ResourceListChangedNotificationSchema, async () => {
            console.log(`[MCP:${serverName}] Resources list changed`);
            await this.refreshServerResources(serverName);
            this.emit('resources_changed', { serverName });
        });

        // Handle resource updated notification
        client.setNotificationHandler(ResourceUpdatedNotificationSchema, async notification => {
            const uri = notification.params?.uri;
            console.log(`[MCP:${serverName}] Resource updated: ${uri}`);
            this.emit('resource_updated', { serverName, uri });
        });
    }

    async refreshServerResources(serverName: string): Promise<void> {
        if (this.goMCP) return; // go-bridge(mcp): the Go server refreshes on its own notifications
        const instance = this.servers.get(serverName);
        if (!instance?.initialized) return;

        try {
            const resources = await listMCPResources(instance.client, mcpStartupTimeoutSec(instance.config) ?? DEFAULT_MCP_LIST_TIMEOUT_SEC);
            instance.resources = resources.map((r: any) => ({
                uri: r.uri,
                name: r.name,
                title: r.title,
                description: r.description,
                mimeType: r.mimeType,
                size: r.size,
                annotations: r.annotations,
            }));
            console.log(`[MCP:${serverName}] Refreshed resources: ${instance.resources.length}`);
        } catch (e) {
            console.warn(`[MCP:${serverName}] Failed to refresh resources:`, e);
        }
    }

    async readResource(serverName: string, uri: string): Promise<MCPResourceContent> {
        if (this.goMCP) return (await this.goCall('readResource', { serverName, uri })).result; // go-bridge(mcp)
        const instance = this.servers.get(serverName);
        if (!instance?.initialized) {
            throw new Error(`MCP server not available: ${serverName}`);
        }

        const result = await instance.client.readResource({ uri });
        if (!result.contents || result.contents.length === 0) {
            throw new Error(`Resource not found: ${uri}`);
        }

        const content = result.contents[0];
        if ('text' in content) {
            return {
                uri: content.uri,
                mimeType: content.mimeType,
                text: content.text,
            };
        } else if ('blob' in content) {
            return {
                uri: content.uri,
                mimeType: content.mimeType,
                blob: content.blob,
            };
        }

        throw new Error(`Unknown resource content type for: ${uri}`);
    }

    async subscribeResource(serverName: string, uri: string): Promise<void> {
        if (this.goMCP) return void (await this.goCall('subscribe', { serverName, uri })); // go-bridge(mcp)
        const instance = this.servers.get(serverName);
        if (!instance?.initialized) {
            throw new Error(`MCP server not available: ${serverName}`);
        }

        if (!instance.supportsResourceSubscription) {
            throw new Error(`Server ${serverName} does not support resource subscriptions`);
        }

        await instance.client.subscribeResource({ uri });
        instance.subscribedResources.add(uri);
        console.log(`[MCP:${serverName}] Subscribed to resource: ${uri}`);
    }

    async unsubscribeResource(serverName: string, uri: string): Promise<void> {
        if (this.goMCP) return void (await this.goCall('unsubscribe', { serverName, uri })); // go-bridge(mcp)
        const instance = this.servers.get(serverName);
        if (!instance?.initialized) return;

        if (instance.supportsResourceSubscription && instance.subscribedResources.has(uri)) {
            try {
                await instance.client.unsubscribeResource({ uri });
            } catch (e) {
                console.warn(`[MCP:${serverName}] Failed to unsubscribe from resource:`, e);
            }
        }
        instance.subscribedResources.delete(uri);
        console.log(`[MCP:${serverName}] Unsubscribed from resource: ${uri}`);
    }

    getAllResources(): { serverName: string; resource: MCPResource }[] {
        const allResources: { serverName: string; resource: MCPResource }[] = [];
        for (const [serverName, instance] of this.servers) {
            if (!instance.initialized) continue;
            for (const resource of instance.resources) {
                allResources.push({ serverName, resource });
            }
        }
        return allResources;
    }

    getAllResourceTemplates(): { serverName: string; template: MCPResourceTemplate }[] {
        const allTemplates: { serverName: string; template: MCPResourceTemplate }[] = [];
        for (const [serverName, instance] of this.servers) {
            if (!instance.initialized) continue;
            for (const template of instance.resourceTemplates) {
                allTemplates.push({ serverName, template });
            }
        }
        return allTemplates;
    }

    getServerResources(serverName: string): MCPResource[] {
        return this.servers.get(serverName)?.resources || [];
    }

    getServerResourceTemplates(serverName: string): MCPResourceTemplate[] {
        return this.servers.get(serverName)?.resourceTemplates || [];
    }

    /**
     * Convert MCP resources to AI SDK ToolSet format
     * Creates two tools: mcp_list_resources and mcp_read_resource
     */
    getMCPResourceToolSet(): ToolSet {
        const toolSet: ToolSet = {};

        // Only add resource tools if there are servers with resources
        const hasResources = Array.from(this.servers.values()).some(instance => instance.initialized && instance.resources.length > 0);

        if (!hasResources) {
            return toolSet;
        }

        // Tool to list available resources
        toolSet['mcp_list_resources'] = tool({
            description: 'List available resources from MCP servers. Use this to discover what resources (files, documents, data) are available for reading.',
            inputSchema: zodSchema(
                z.object({
                    server_name: z.string().optional().describe('Filter by specific MCP server name. Omit to list resources from all servers.'),
                })
            ),
            execute: async ({ server_name }) => {
                try {
                    if (server_name) {
                        const resources = this.getServerResources(server_name);
                        if (resources.length === 0) {
                            return `No resources found for server: ${server_name}`;
                        }
                        return JSON.stringify(
                            resources.map(r => ({
                                uri: r.uri,
                                name: r.name,
                                description: r.description,
                                mimeType: r.mimeType,
                            })),
                            null,
                            2
                        );
                    } else {
                        const all = this.getAllResources();
                        if (all.length === 0) {
                            return 'No resources available from any MCP server.';
                        }
                        return JSON.stringify(
                            all.map(({ serverName, resource }) => ({
                                server: serverName,
                                uri: resource.uri,
                                name: resource.name,
                                description: resource.description,
                                mimeType: resource.mimeType,
                            })),
                            null,
                            2
                        );
                    }
                } catch (error) {
                    return `Error listing resources: ${error instanceof Error ? error.message : String(error)}`;
                }
            },
        });

        // Tool to read resource content
        toolSet['mcp_read_resource'] = tool({
            description: 'Read content from an MCP resource. Use this to access the actual content of files, documents, or data exposed by MCP servers.',
            inputSchema: zodSchema(
                z.object({
                    server_name: z.string().describe('Name of the MCP server providing the resource'),
                    uri: z.string().describe('URI of the resource to read (from mcp_list_resources)'),
                })
            ),
            execute: async ({ server_name, uri }) => {
                try {
                    const content = await this.readResource(server_name, uri);
                    if ('text' in content) {
                        return content.text;
                    } else {
                        // For binary content, return info about it
                        return `[Binary content: ${content.mimeType || 'unknown type'}, ${content.blob.length} bytes base64 encoded]`;
                    }
                } catch (error) {
                    return `Error reading resource: ${error instanceof Error ? error.message : String(error)}`;
                }
            },
        });

        (toolSet['mcp_list_resources'] as any)[MCP_TOOL_META] = { resource: 'list' } satisfies MCPToolMeta; // go-bridge(turns) B7
        (toolSet['mcp_read_resource'] as any)[MCP_TOOL_META] = { resource: 'read' } satisfies MCPToolMeta; // go-bridge(turns) B7
        return toolSet;
    }
}

// Singleton instance
export const mcpClientManager = new MCPClientManager();
