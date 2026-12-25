/**
 * Alma REST API Client
 */

function getBaseUrl(): string {
    return process.env.ALMA_API_URL || 'http://localhost:24001';
}

export interface Thread {
    id: string;
    title: string;
    createdAt: string;
    updatedAt: string;
    isGenerating?: boolean;
}

export interface Message {
    id: string;
    threadId: string;
    role: 'user' | 'assistant' | 'system';
    content: MessageContent[];
    createdAt: string;
}

export type MessageContent =
    | { type: 'text'; text: string }
    | {
          type: 'tool-invocation';
          toolName: string;
          args: Record<string, unknown>;
          state: string;
          output?: unknown;
          toolCallId: string;
      }
    | { type: 'reasoning'; text: string };

export interface Workspace {
    id: string;
    path: string;
    name: string;
    isTemporary?: boolean;
}

export interface Model {
    id: string;
    name: string;
    provider: string;
    providerId: string;
}

export interface Provider {
    id: string;
    name: string;
    type: string;
}

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const opts: RequestInit = {
        method,
        headers: { 'Content-Type': 'application/json' },
    };
    if (body !== undefined) opts.body = JSON.stringify(body);

    const resp = await fetch(`${getBaseUrl()}${path}`, opts);
    if (!resp.ok) {
        const text = await resp.text().catch(() => '');
        throw new Error(`HTTP ${resp.status} ${resp.statusText}${text ? ' — ' + text : ''}`);
    }
    const ct = resp.headers.get('content-type') || '';
    if (ct.includes('application/json')) return (await resp.json()) as T;
    return (await resp.text()) as T;
}

export const api = {
    // Health check
    async ping(): Promise<boolean> {
        try {
            await request('GET', '/api/settings');
            return true;
        } catch {
            return false;
        }
    },

    // Threads
    async listThreads(limit = 20): Promise<Thread[]> {
        return request('GET', `/api/threads?limit=${limit}`);
    },

    async createThread(title: string, workspaceId?: string): Promise<Thread> {
        return request('POST', '/api/threads', { title, workspaceId });
    },

    async deleteThread(id: string): Promise<void> {
        await request('DELETE', `/api/threads/${id}`);
    },

    // Workspaces
    async ensureWorkspace(dirPath: string): Promise<Workspace> {
        const name = dirPath.split('/').pop() || dirPath;
        const resp = await fetch(`${getBaseUrl()}/api/workspaces`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ path: dirPath, name, isTemporary: false }),
        });
        if (resp.status === 409) {
            const data = await resp.json();
            return data.workspace as Workspace;
        }
        if (!resp.ok) {
            throw new Error(`Failed to create workspace: ${resp.status}`);
        }
        return (await resp.json()) as Workspace;
    },

    // Messages
    async getMessages(threadId: string, limit = 100): Promise<Message[]> {
        return request('GET', `/api/threads/${threadId}/messages?limit=${limit}`);
    },

    // Models - API returns { data: Model[] }
    async listModels(): Promise<Model[]> {
        const raw = await request<unknown>('GET', '/api/models');
        // Handle { data: [...] } wrapper
        const items: unknown[] = Array.isArray(raw) ? raw : (raw as Record<string, unknown>)?.data ? ((raw as Record<string, unknown>).data as unknown[]) : [];
        return items.map((m: unknown) => {
            const obj = m as Record<string, unknown>;
            return {
                id: (obj.id as string) || '',
                name: (obj.name as string) || (obj.id as string) || '',
                provider: (obj.providerName as string) || (obj.provider as string) || '',
                providerId: (obj.providerId as string) || '',
            };
        });
    },

    // Settings
    async getSettings(): Promise<Record<string, unknown>> {
        return request('GET', '/api/settings');
    },

    // Get default model from settings
    async getDefaultModel(): Promise<string> {
        try {
            const settings = await request<Record<string, unknown>>('GET', '/api/settings');
            const chat = settings.chat as Record<string, unknown> | undefined;
            return (chat?.defaultModel as string) || '';
        } catch {
            return '';
        }
    },

    getBaseUrl(): string {
        return getBaseUrl();
    },

    getWsUrl(): string {
        return getBaseUrl().replace(/^http/, 'ws') + '/ws/threads';
    },
};
