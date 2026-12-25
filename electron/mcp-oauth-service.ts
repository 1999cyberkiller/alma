/**
 * MCP OAuth 2.1 Service
 *
 * Implements OAuth 2.1 authorization for MCP servers following the MCP specification:
 * https://modelcontextprotocol.io/specification/draft/basic/authorization
 *
 * Key features:
 * - Implements SDK's OAuthClientProvider interface
 * - Uses safeStorage for secure token encryption
 * - Stores tokens in SQLite database
 * - Supports automatic 401 detection and authorization flow
 * - Handles OAuth callback via local HTTP server
 */

import { shell, safeStorage, BrowserWindow } from './headless/electron-shim';
import crypto from 'crypto';
import type { OAuthClientProvider } from '@modelcontextprotocol/sdk/client/auth.js';
import type { OAuthClientMetadata, OAuthTokens, OAuthClientInformationMixed } from '@modelcontextprotocol/sdk/shared/auth.js';
import { loadMcpSdk } from './mcp-sdk';
import { databaseService as db } from './database-sqlite';

// Constants
const ALMA_CLIENT_NAME = 'Alma Desktop';
const ALMA_CLIENT_URI = 'https://github.com/user/alma';
const REDIRECT_PATH = '/mcp/oauth/callback';
const AUTH_TIMEOUT_MS = 15 * 60 * 1000; // 15 minutes: signing in to the provider first (an emailed code, a workspace to pick) took longer than 5 (Discord: Kotori0629)
// How long a finished sign-in's callback page is remembered: a callback that
// comes late, twice, or to an older tab says what happened instead of
// "Unknown authorization request".
const ENDED_KEEP_MS = 30 * 60 * 1000;
const MSG_EXPIRED = 'This sign-in took too long and expired. Go back to Alma and click Authorize again.';
const MSG_REPLACED =
    'This sign-in was cancelled or replaced by a newer one. Finish the newest sign-in page Alma opened, or go back to Alma and click Authorize again.';
export type EndedOAuthPage = { status: number; success: boolean; message: string; at: number };

// Dynamic server port (set by main.ts after server starts)
let serverPort = 24001;

/**
 * Set the server port for OAuth redirect URI
 * Called by main.ts after API server starts
 */
export function setOAuthServerPort(port: number): void {
    serverPort = port;
    console.log(`[MCP OAuth] Server port set to ${port}`);
}

/**
 * Get the current redirect URI based on actual server port
 */
function getRedirectUri(): string {
    return `http://127.0.0.1:${serverPort}${REDIRECT_PATH}`;
}

/**
 * One-shot authorization-URL sinks, keyed by server id. A client that drives
 * the flow over HTTP (the native app, via POST /api/mcp-servers/:id/oauth/start)
 * registers one so it can open the URL itself; when a sink is registered the
 * URL is handed to it instead of shell.openExternal.
 */
const authorizationUrlSinks = new Map<string, (url: string) => void>();

export function captureNextAuthorizationUrl(serverId: string, sink: (url: string) => void): () => void {
    authorizationUrlSinks.set(serverId, sink);
    return () => {
        if (authorizationUrlSinks.get(serverId) === sink) authorizationUrlSinks.delete(serverId);
    };
}

// OAuth status interface
export interface MCPOAuthStatus {
    isAuthorized: boolean;
    needsReauth: boolean;
    expiresAt?: number;
    scope?: string;
    error?: string;
}

// Pending callback interface
interface PendingCallback {
    resolve: (result: { code: string | null; error: string | null }) => void;
    reject: (error: Error) => void;
    timeout: NodeJS.Timeout;
    serverId: string;
}

/**
 * Encrypt a string using safeStorage if available
 */
function encryptString(value: string): string {
    if (!safeStorage.isEncryptionAvailable()) {
        // Fallback: base64 encode (not secure, but better than nothing)
        return Buffer.from(value).toString('base64');
    }
    return safeStorage.encryptString(value).toString('base64');
}

/**
 * Decrypt a string using safeStorage if available
 */
function decryptString(encrypted: string): string {
    if (!safeStorage.isEncryptionAvailable()) {
        // Fallback: base64 decode
        return Buffer.from(encrypted, 'base64').toString('utf8');
    }
    return safeStorage.decryptString(Buffer.from(encrypted, 'base64'));
}

/**
 * Generate a cryptographically secure random state parameter
 */
function generateState(): string {
    return crypto.randomBytes(32).toString('base64url');
}

/**
 * OAuthClientProvider implementation for a specific MCP server
 */
export class MCPServerOAuthProvider implements OAuthClientProvider {
    private serverId: string;
    private pendingCodeVerifier: string | null = null;
    private pendingState: string | null = null;
    private interactiveMode: boolean = false;

    // eslint-disable-next-line @typescript-eslint/no-unused-vars
    constructor(serverId: string, _serverUrl: string) {
        this.serverId = serverId;
        // serverUrl is passed for future use (e.g., server-specific metadata)
    }

    /**
     * Enable/disable interactive mode
     * When interactive mode is enabled, redirectToAuthorization will open the browser
     * When disabled, it will throw an error to prevent automatic browser opening
     */
    setInteractiveMode(enabled: boolean): void {
        this.interactiveMode = enabled;
    }

    get redirectUrl(): string {
        return getRedirectUri();
    }

    get clientMetadata(): OAuthClientMetadata {
        return {
            redirect_uris: [getRedirectUri()],
            client_name: ALMA_CLIENT_NAME,
            client_uri: ALMA_CLIENT_URI,
            token_endpoint_auth_method: 'none', // Public client
            grant_types: ['authorization_code', 'refresh_token'],
            response_types: ['code'],
            // Note: We don't request offline_access scope here because not all OAuth servers support it.
            // The SDK will request scopes from the server's protected resource metadata if available.
        } as OAuthClientMetadata;
    }

    state(): string {
        if (!this.pendingState) {
            this.pendingState = generateState();
        }
        return this.pendingState;
    }

    /**
     * Get the current state without generating a new one
     */
    getCurrentState(): string | null {
        return this.pendingState;
    }

    async clientInformation(): Promise<OAuthClientInformationMixed | undefined> {
        const tokenData = db.getMCPOAuthTokenByServerId(this.serverId);
        if (!tokenData?.clientId) {
            return undefined;
        }

        return {
            client_id: tokenData.clientId,
            client_secret: tokenData.clientSecret ? decryptString(tokenData.clientSecret) : undefined,
        };
    }

    async saveClientInformation(info: OAuthClientInformationMixed): Promise<void> {
        db.saveMCPOAuthToken(this.serverId, {
            clientId: info.client_id,
            clientSecret: info.client_secret ? encryptString(info.client_secret) : null,
            clientIdIssuedAt: 'client_id_issued_at' in info ? (info.client_id_issued_at as number) : null,
            clientSecretExpiresAt: 'client_secret_expires_at' in info ? (info.client_secret_expires_at as number) : null,
        });
    }

    async tokens(): Promise<OAuthTokens | undefined> {
        const tokenData = db.getMCPOAuthTokenByServerId(this.serverId);
        if (!tokenData?.accessToken) {
            return undefined;
        }

        return {
            access_token: decryptString(tokenData.accessToken),
            refresh_token: tokenData.refreshToken ? decryptString(tokenData.refreshToken) : undefined,
            token_type: tokenData.tokenType || 'Bearer',
            expires_in: tokenData.expiresAt ? Math.max(0, tokenData.expiresAt - Math.floor(Date.now() / 1000)) : undefined,
            scope: tokenData.scope || undefined,
        };
    }

    async saveTokens(tokens: OAuthTokens): Promise<void> {
        const now = Math.floor(Date.now() / 1000);
        db.saveMCPOAuthToken(this.serverId, {
            accessToken: encryptString(tokens.access_token),
            refreshToken: tokens.refresh_token ? encryptString(tokens.refresh_token) : null,
            tokenType: tokens.token_type || 'Bearer',
            expiresAt: tokens.expires_in ? now + tokens.expires_in : null,
            scope: tokens.scope || null,
            lastRefreshAt: new Date().toISOString(),
            lastError: null,
            lastErrorAt: null,
        });
    }

    async redirectToAuthorization(authorizationUrl: URL): Promise<void> {
        // Only open browser in interactive mode (when user explicitly clicked "Authorize")
        if (!this.interactiveMode) {
            console.log(`[MCP OAuth:${this.serverId}] Skipping browser redirect (non-interactive mode)`);
            throw new Error('OAuth authorization required - user must click Authorize');
        }

        const sink = authorizationUrlSinks.get(this.serverId);
        if (sink) {
            authorizationUrlSinks.delete(this.serverId);
            console.log(`[MCP OAuth:${this.serverId}] Handing authorization URL to the HTTP client`);
            sink(authorizationUrl.toString());
            return;
        }

        // Open the authorization URL in the system browser
        console.log(`[MCP OAuth:${this.serverId}] Opening authorization URL:`, authorizationUrl.toString());
        await shell.openExternal(authorizationUrl.toString());
    }

    async saveCodeVerifier(codeVerifier: string): Promise<void> {
        this.pendingCodeVerifier = codeVerifier;
        // Also persist to database for recovery
        db.saveMCPOAuthToken(this.serverId, {
            codeVerifier: codeVerifier,
        });
    }

    async codeVerifier(): Promise<string> {
        if (this.pendingCodeVerifier) {
            return this.pendingCodeVerifier;
        }
        const tokenData = db.getMCPOAuthTokenByServerId(this.serverId);
        if (!tokenData?.codeVerifier) {
            throw new Error('No code verifier available');
        }
        return tokenData.codeVerifier;
    }

    async invalidateCredentials(scope: 'all' | 'client' | 'tokens' | 'verifier'): Promise<void> {
        console.log(`[MCP OAuth:${this.serverId}] Invalidating credentials:`, scope);

        switch (scope) {
            case 'all':
                db.deleteMCPOAuthToken(this.serverId);
                this.pendingCodeVerifier = null;
                this.pendingState = null;
                break;
            case 'client':
                db.updateMCPOAuthToken(this.serverId, {
                    clientId: null,
                    clientSecret: null,
                    clientIdIssuedAt: null,
                    clientSecretExpiresAt: null,
                });
                break;
            case 'tokens':
                db.updateMCPOAuthToken(this.serverId, {
                    accessToken: null,
                    refreshToken: null,
                    tokenType: null,
                    expiresAt: null,
                    scope: null,
                });
                break;
            case 'verifier':
                this.pendingCodeVerifier = null;
                db.updateMCPOAuthToken(this.serverId, {
                    codeVerifier: null,
                });
                break;
        }
    }

    /**
     * Clear pending state after authorization completes
     */
    clearPendingState(): void {
        this.pendingCodeVerifier = null;
        this.pendingState = null;
    }
}

// Background refresh interval: 5 minutes
const BACKGROUND_REFRESH_INTERVAL_MS = 5 * 60 * 1000;

/**
 * MCP OAuth Manager - orchestrates OAuth for all MCP servers
 */
class MCPOAuthManager {
    private providers: Map<string, MCPServerOAuthProvider> = new Map();
    private pendingCallbacks: Map<string, PendingCallback> = new Map();
    private ended: Map<string, EndedOAuthPage> = new Map();
    private mainWindow: BrowserWindow | null = null;
    private refreshInterval: NodeJS.Timeout | null = null;

    /**
     * Set the main window reference for IPC communication
     */
    setMainWindow(win: BrowserWindow | null): void {
        this.mainWindow = win;
    }

    /**
     * Start periodic background token refresh
     * This checks all OAuth tokens every 5 minutes and refreshes any that are expiring soon
     */
    startPeriodicRefresh(): void {
        if (this.refreshInterval) {
            console.log('[MCP OAuth] Periodic refresh already running');
            return;
        }

        console.log('[MCP OAuth] Starting periodic token refresh');
        this.refreshInterval = setInterval(() => {
            this.refreshAllTokens().catch(error => {
                console.error('[MCP OAuth] Error in periodic token refresh:', error);
            });
        }, BACKGROUND_REFRESH_INTERVAL_MS);

        // Also run an immediate check
        this.refreshAllTokens().catch(error => {
            console.error('[MCP OAuth] Error in initial token refresh:', error);
        });
    }

    /**
     * Stop periodic background token refresh
     */
    stopPeriodicRefresh(): void {
        if (this.refreshInterval) {
            console.log('[MCP OAuth] Stopping periodic token refresh');
            clearInterval(this.refreshInterval);
            this.refreshInterval = null;
        }
    }

    /**
     * Refresh all OAuth tokens that are expiring soon
     * This iterates through all stored tokens and refreshes any that are within 10 minutes of expiring
     */
    async refreshAllTokens(): Promise<void> {
        const allTokens = db.getAllMCPOAuthTokens();
        const now = Math.floor(Date.now() / 1000);

        for (const tokenData of allTokens) {
            // Skip tokens without access token or expiration
            if (!tokenData.accessToken || !tokenData.expiresAt) {
                continue;
            }

            // Check if token is expiring within 10 minutes
            const timeUntilExpiry = tokenData.expiresAt - now;
            if (timeUntilExpiry > 600) {
                // Token is still valid for more than 10 minutes, skip
                continue;
            }

            // Token is expiring soon, try to refresh
            console.log(`[MCP OAuth] Token for ${tokenData.serverId} expires in ${timeUntilExpiry}s, attempting refresh...`);

            // We need the server URL to refresh, get it from the MCP server config
            const server = db.getMCPServerById(tokenData.serverId);
            if (!server) {
                console.warn(`[MCP OAuth] Cannot refresh token: server ${tokenData.serverId} not found`);
                continue;
            }

            // Get the URL from the server config
            let serverUrl: string | undefined;
            if (server.config && 'url' in server.config) {
                serverUrl = server.config.url;
            }

            if (!serverUrl) {
                console.warn(`[MCP OAuth] No URL found for server ${tokenData.serverId}`);
                continue;
            }

            const result = await this.refreshTokenIfNeeded(tokenData.serverId, serverUrl);
            if (result === 'needs_reauth') {
                // Notify UI that this server needs re-authorization
                this.notifyNeedsReauth(tokenData.serverId, server.name);
            }
        }
    }

    /**
     * Notify renderer that a server needs re-authorization
     * This is called when token refresh fails or token is expired without refresh token
     */
    notifyNeedsReauth(serverId: string, serverName: string): void {
        console.log(`[MCP OAuth] Notifying renderer that ${serverName} (${serverId}) needs re-authorization`);
        if (this.mainWindow && !this.mainWindow.isDestroyed()) {
            this.mainWindow.webContents.send('mcp-oauth-needs-reauth', serverId, serverName);
        }
    }

    /**
     * Get or create an OAuth provider for a specific MCP server
     */
    getProviderForServer(serverId: string, serverUrl: string): MCPServerOAuthProvider {
        let provider = this.providers.get(serverId);
        if (!provider) {
            provider = new MCPServerOAuthProvider(serverId, serverUrl);
            this.providers.set(serverId, provider);
        }
        return provider;
    }

    /**
     * Handle OAuth callback from the redirect URI
     * Called by the Express server when /mcp/oauth/callback is hit
     */
    handleOAuthCallback(state: string, code: string | null, error: string | null): boolean {
        const callback = this.pendingCallbacks.get(state);
        if (!callback) {
            console.warn('[MCP OAuth] No pending callback for state:', state);
            return false;
        }

        // Clear timeout
        clearTimeout(callback.timeout);
        this.pendingCallbacks.delete(state);
        this.markEnded(
            state,
            200,
            !error,
            error ? `Authorization failed: ${error}` : 'Authorization successful! You can close this window.',
        );

        // Resolve the callback - startOAuth will handle the rest including IPC notification
        callback.resolve({ code, error });

        return true;
    }

    private markEnded(state: string, status: number, success: boolean, message: string) {
        const now = Date.now();
        for (const [k, e] of this.ended) {
            if (now - e.at > ENDED_KEEP_MS) this.ended.delete(k);
        }
        this.ended.set(state, { status, success, message, at: now });
    }

    /** The page for a sign-in that already ended (succeeded, failed, expired or was replaced). */
    endedPage(state: string): EndedOAuthPage | undefined {
        const e = this.ended.get(state);
        if (!e || Date.now() - e.at > ENDED_KEEP_MS) return undefined;
        return e;
    }

    /** Whether a sign-in for the server is waiting for its callback. */
    hasPendingAuthorization(serverId: string): boolean {
        for (const callback of this.pendingCallbacks.values()) {
            if (callback.serverId === serverId) return true;
        }
        return false;
    }

    /**
     * Register a pending callback for OAuth flow
     */
    registerPendingCallback(state: string, serverId: string): Promise<{ code: string | null; error: string | null }> {
        return new Promise((resolve, reject) => {
            // Set timeout
            const timeout = setTimeout(() => {
                this.pendingCallbacks.delete(state);
                this.markEnded(state, 400, false, MSG_EXPIRED);
                resolve({ code: null, error: 'Authorization timed out' });
            }, AUTH_TIMEOUT_MS);

            this.pendingCallbacks.set(state, {
                resolve,
                reject,
                timeout,
                serverId,
            });
        });
    }

    /**
     * Cancel a server's pending authorization: its waiting startOAuth resolves
     * with an error. Returns whether one was pending.
     */
    cancelPendingAuthorization(serverId: string): boolean {
        for (const [state, callback] of this.pendingCallbacks) {
            if (callback.serverId === serverId) {
                clearTimeout(callback.timeout);
                this.pendingCallbacks.delete(state);
                this.markEnded(state, 400, false, MSG_REPLACED);
                callback.resolve({ code: null, error: 'Authorization cancelled' });
                return true;
            }
        }
        return false;
    }

    /**
     * Start OAuth authorization flow for a server
     * This actively triggers the OAuth flow (opens browser for authorization)
     */
    async startOAuth(serverId: string, serverUrl: string, retryAfterClientClear = false): Promise<{ success: boolean; error?: string }> {
        console.log(`[MCP OAuth] Starting OAuth for server ${serverId} at ${serverUrl}${retryAfterClientClear ? ' (retry after client clear)' : ''}`);
        const { auth } = await loadMcpSdk();

        const provider = this.getProviderForServer(serverId, serverUrl);

        // Check if we need to re-authorize (token expired or needs reauth)
        // If so, clear client information to force re-registration with current redirect_uri
        // This fixes redirect_uri mismatch errors when server port changes
        if (!retryAfterClientClear) {
            const status = this.getOAuthStatus(serverId);
            // Only clear client info if there's an existing error that mentions redirect_uri
            // or if the error mentions "invalid_client" (stale client registration)
            const hasRedirectUriError = status.error?.includes('redirect_uri') || status.error?.includes('invalid_client');
            if (hasRedirectUriError) {
                console.log(`[MCP OAuth] Clearing client info for ${serverId} due to previous error: ${status.error}`);
                await provider.invalidateCredentials('client');
                // Also clear the recorded error so we don't keep triggering this
                this.clearError(serverId);
            }
        }

        try {
            // Enable interactive mode so redirectToAuthorization will open the browser
            provider.setInteractiveMode(true);

            // Clear any previous state to ensure we get a fresh one
            provider.clearPendingState();

            // Use the SDK's auth function to orchestrate the OAuth flow
            const result = await auth(provider, {
                serverUrl: serverUrl,
            });

            console.log(`[MCP OAuth] Auth result for ${serverId}:`, result);

            if (result === 'AUTHORIZED') {
                // Already authorized or token refreshed
                // Automatically reconnect the MCP server to use the new token
                await this.reconnectMCPServer(serverId);
                // Notify the renderer process
                if (this.mainWindow && !this.mainWindow.isDestroyed()) {
                    this.mainWindow.webContents.send('mcp-oauth-callback', serverId, {
                        success: true,
                    });
                }
                return { success: true };
            } else if (result === 'REDIRECT') {
                // User was redirected to authorization page
                // Get the state that was used for the authorization URL
                const state = provider.getCurrentState();
                if (!state) {
                    throw new Error('No state available after redirect');
                }

                console.log(`[MCP OAuth] Waiting for callback with state: ${state}`);

                // Register pending callback and wait for it
                const callbackPromise = this.registerPendingCallback(state, serverId);

                // Wait for the callback (user completes authorization in browser)
                const callbackResult = await callbackPromise;

                if (callbackResult.error) {
                    // Check if this is a redirect_uri mismatch error
                    // This happens when the client was registered with a different redirect_uri
                    if (callbackResult.error.includes('invalid_redirect_uri') && !retryAfterClientClear) {
                        console.log(`[MCP OAuth] redirect_uri mismatch detected for ${serverId}, clearing client info and retrying...`);
                        // Clear client information (but keep tokens if any) and retry
                        await provider.invalidateCredentials('client');
                        provider.clearPendingState();
                        // Retry with fresh client registration
                        return this.startOAuth(serverId, serverUrl, true);
                    }
                    throw new Error(callbackResult.error);
                }

                if (!callbackResult.code) {
                    throw new Error('No authorization code received');
                }

                console.log(`[MCP OAuth] Received authorization code, exchanging for tokens...`);

                // Call auth again with the authorization code to complete token exchange
                const tokenResult = await auth(provider, {
                    serverUrl: serverUrl,
                    authorizationCode: callbackResult.code,
                });

                console.log(`[MCP OAuth] Token exchange result for ${serverId}:`, tokenResult);

                if (tokenResult === 'AUTHORIZED') {
                    // Successfully exchanged code for tokens
                    // Automatically reconnect the MCP server to use the new token
                    await this.reconnectMCPServer(serverId);
                    if (this.mainWindow && !this.mainWindow.isDestroyed()) {
                        this.mainWindow.webContents.send('mcp-oauth-callback', serverId, {
                            success: true,
                        });
                    }
                    return { success: true };
                }

                throw new Error('Failed to exchange authorization code for tokens');
            }

            return { success: false, error: 'Unknown auth result' };
        } catch (error) {
            let errorMessage = error instanceof Error ? error.message : String(error);
            console.error(`[MCP OAuth] Error starting OAuth for ${serverId}:`, error);

            // Check if this is a redirect_uri mismatch error and we haven't retried yet
            if (errorMessage.includes('invalid_redirect_uri') && !retryAfterClientClear) {
                console.log(`[MCP OAuth] redirect_uri mismatch detected for ${serverId}, clearing client info and retrying...`);
                // Clear client information and retry
                await provider.invalidateCredentials('client');
                provider.clearPendingState();
                // Disable interactive mode before retry (it will be re-enabled in the retry)
                provider.setInteractiveMode(false);
                return this.startOAuth(serverId, serverUrl, true);
            }

            // Servers like GitHub's MCP don't support dynamic client registration,
            // so the SDK's OAuth flow can never succeed. Translate the cryptic SDK
            // error into something actionable (use a token header instead).
            if (errorMessage.includes('does not support dynamic client registration')) {
                errorMessage =
                    'This server does not support automatic OAuth client registration. ' +
                    'Configure an access token in the server headers instead (e.g. "Authorization: Bearer <token>").';
            }

            // Record the error
            this.recordError(serverId, errorMessage);

            // Notify the renderer process
            if (this.mainWindow && !this.mainWindow.isDestroyed()) {
                this.mainWindow.webContents.send('mcp-oauth-callback', serverId, {
                    success: false,
                    error: errorMessage,
                });
            }

            return { success: false, error: errorMessage };
        } finally {
            // Always disable interactive mode after the auth attempt
            provider.setInteractiveMode(false);
        }
    }

    /**
     * Get OAuth status for a server
     */
    getOAuthStatus(serverId: string): MCPOAuthStatus {
        const tokenData = db.getMCPOAuthTokenByServerId(serverId);

        if (!tokenData) {
            return {
                isAuthorized: false,
                needsReauth: false,
            };
        }

        const now = Math.floor(Date.now() / 1000);
        const hasValidToken = !!tokenData.accessToken && (!tokenData.expiresAt || tokenData.expiresAt > now);
        const isExpiringSoon = tokenData.expiresAt && tokenData.expiresAt - now < 300; // 5 minutes

        return {
            isAuthorized: hasValidToken,
            needsReauth: !hasValidToken || !!isExpiringSoon,
            expiresAt: tokenData.expiresAt ? tokenData.expiresAt * 1000 : undefined,
            scope: tokenData.scope || undefined,
            error: tokenData.lastError || undefined,
        };
    }

    /**
     * Revoke OAuth for a server
     */
    revokeOAuth(serverId: string): void {
        const provider = this.providers.get(serverId);
        if (provider) {
            provider.invalidateCredentials('all');
        } else {
            db.deleteMCPOAuthToken(serverId);
        }
        this.providers.delete(serverId);
    }

    /**
     * Record an OAuth error for a server
     */
    recordError(serverId: string, error: string): void {
        db.updateMCPOAuthToken(serverId, {
            lastError: error,
            lastErrorAt: new Date().toISOString(),
        });
    }

    /**
     * Clear OAuth error for a server
     */
    clearError(serverId: string): void {
        db.updateMCPOAuthToken(serverId, {
            lastError: null,
            lastErrorAt: null,
        });
    }

    /**
     * Check if a server has OAuth configured
     */
    hasOAuthConfig(serverId: string): boolean {
        const tokenData = db.getMCPOAuthTokenByServerId(serverId);
        return !!tokenData;
    }

    /**
     * Reconnect an MCP server after OAuth authorization
     * Looks up the server by ID and reconnects it using the mcpClientManager
     * Uses lazy import to avoid circular dependency with mcp-client.ts
     */
    private async reconnectMCPServer(serverId: string): Promise<void> {
        try {
            const server = db.getMCPServerById(serverId);
            if (!server) {
                console.warn(`[MCP OAuth] Cannot reconnect: server ${serverId} not found in database`);
                return;
            }

            console.log(`[MCP OAuth] Reconnecting MCP server "${server.name}" after OAuth authorization`);
            // Lazy import to avoid circular dependency
            const { mcpClientManager } = await import('./mcp-client');
            const result = await mcpClientManager.reconnectServer(server.name);

            if (result.success) {
                console.log(`[MCP OAuth] Successfully reconnected MCP server "${server.name}"`);
            } else {
                console.warn(`[MCP OAuth] Failed to reconnect MCP server "${server.name}": ${result.error}`);
            }
        } catch (error) {
            console.error(`[MCP OAuth] Error reconnecting MCP server ${serverId}:`, error);
        }
    }

    /**
     * Try to refresh OAuth token for a server if it's expired or expiring soon
     * This is called during MCP server initialization to proactively refresh tokens
     * before attempting to connect.
     *
     * Returns:
     * - 'refreshed': Token was successfully refreshed
     * - 'valid': Token is still valid, no refresh needed
     * - 'no_token': No token exists for this server
     * - 'needs_reauth': Token refresh failed, user needs to re-authorize
     */
    async refreshTokenIfNeeded(serverId: string, serverUrl: string): Promise<'refreshed' | 'valid' | 'no_token' | 'needs_reauth'> {
        const tokenData = db.getMCPOAuthTokenByServerId(serverId);

        // No token exists
        if (!tokenData?.accessToken) {
            console.log(`[MCP OAuth:${serverId}] No token found, authorization required`);
            return 'no_token';
        }

        const now = Math.floor(Date.now() / 1000);
        const expiresAt = tokenData.expiresAt;

        // If no expiration time is set, assume token doesn't expire (some providers don't return expires_in)
        if (!expiresAt) {
            console.log(`[MCP OAuth:${serverId}] Token has no expiration, assuming valid`);
            return 'valid';
        }

        // Token is still valid and not expiring soon (more than 5 minutes left)
        if (expiresAt - now > 300) {
            console.log(`[MCP OAuth:${serverId}] Token valid, expires in ${expiresAt - now}s`);
            return 'valid';
        }

        // Token is expired or expiring soon, try to refresh
        console.log(`[MCP OAuth:${serverId}] Token expired or expiring soon (${expiresAt - now}s left), attempting refresh...`);

        // Check if we have a refresh token
        if (!tokenData.refreshToken) {
            console.log(`[MCP OAuth:${serverId}] No refresh token available, re-authorization required`);
            // Don't record error here - let the SDK handle it when connection fails
            return 'needs_reauth';
        }

        const provider = this.getProviderForServer(serverId, serverUrl);
        const { auth, InvalidGrantError, InvalidClientError, ServerError, OAuthError } = await loadMcpSdk();

        try {
            // Keep interactive mode disabled - we don't want to open browser on startup
            provider.setInteractiveMode(false);

            // Use SDK's auth function to attempt token refresh
            // The SDK will automatically use the refresh token if available
            const result = await auth(provider, {
                serverUrl: serverUrl,
            });

            if (result === 'AUTHORIZED') {
                console.log(`[MCP OAuth:${serverId}] Token refreshed successfully`);
                this.clearError(serverId);
                return 'refreshed';
            } else {
                // REDIRECT means we need user interaction - this is expected for expired refresh tokens
                console.log(`[MCP OAuth:${serverId}] Token refresh requires re-authorization (refresh token may be expired)`);
                // Don't record error - this is a normal situation, user will be prompted to re-auth
                return 'needs_reauth';
            }
        } catch (error) {
            const errorMessage = error instanceof Error ? error.message : String(error);

            // Categorize errors for better handling
            if (error instanceof InvalidGrantError) {
                // Refresh token is invalid or expired - user must re-authorize
                console.log(`[MCP OAuth:${serverId}] Refresh token invalid/expired: ${errorMessage}`);
                this.recordError(serverId, 'Refresh token expired. Please re-authorize.');
                return 'needs_reauth';
            } else if (error instanceof InvalidClientError) {
                // Client credentials are invalid - may need to re-register
                console.log(`[MCP OAuth:${serverId}] Client credentials invalid: ${errorMessage}`);
                this.recordError(serverId, 'Client credentials invalid. Please re-authorize.');
                return 'needs_reauth';
            } else if (error instanceof ServerError) {
                // Server-side error - may be temporary, don't record as permanent error
                console.log(`[MCP OAuth:${serverId}] Server error during refresh (may be temporary): ${errorMessage}`);
                // Don't return needs_reauth for server errors - they may be temporary
                // The token might still work, let the actual request determine if re-auth is needed
                return 'valid';
            } else if (error instanceof OAuthError) {
                // Other OAuth errors - need user attention
                console.log(`[MCP OAuth:${serverId}] OAuth error: ${errorMessage}`);
                this.recordError(serverId, errorMessage);
                return 'needs_reauth';
            } else {
                // Network errors or other transient issues - don't mark as needs_reauth
                // These may be temporary connectivity issues
                console.log(`[MCP OAuth:${serverId}] Transient error during refresh: ${errorMessage}`);
                // Don't record error for transient issues
                return 'valid';
            }
        }
    }
}

// Export singleton instance
export const mcpOAuthManager = new MCPOAuthManager();
