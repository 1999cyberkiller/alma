import { readTodosFile, writeTodosFile } from '../active-work';
import { toolHooksContext } from './toolHooks';

export type TodoStatus = 'pending' | 'in_progress' | 'completed';

export type TodoItem = {
    content: string;
    activeForm?: string;
    status: TodoStatus;
    updatedAt: string;
};

export type TodoState = {
    todos: TodoItem[];
    threadId: string | null;
};

// Store todos per thread to support switching between threads. Every list is
// also written to ~/.config/astra-app/threads/<id>/todos.json (active-work.ts) and a
// thread this process has not seen yet is read from there: a todo list outlives
// a restart or a crash, and the next compaction carries its open items.
const todosByThread = new Map<string, TodoItem[]>();

function listOf(threadId: string): TodoItem[] {
    const known = todosByThread.get(threadId);
    if (known) return known;
    const stored = readTodosFile(threadId).map(t => ({ ...t, status: t.status as TodoStatus, updatedAt: '' }));
    todosByThread.set(threadId, stored);
    return stored;
}

/**
 * @deprecated Use toolHooksContext instead. This is kept for backward compatibility.
 * The context is now obtained from toolHooksContext (AsyncLocalStorage).
 */
// eslint-disable-next-line @typescript-eslint/no-unused-vars
export function setCurrentThreadId(_threadId: string | null): void {
    // No-op: context is now obtained from toolHooksContext
}

/**
 * @deprecated Use toolHooksContext.getContext()?.threadId instead.
 * Returns the threadId from toolHooksContext for backward compatibility.
 */
export function getCurrentThreadId(): string | null {
    return toolHooksContext.getContext()?.threadId ?? null;
}

// Callback for broadcasting todo updates
type TodoChangeCallback = (state: TodoState) => void;
let onTodoChangeCallback: TodoChangeCallback | null = null;

export function setTodoChangeCallback(callback: TodoChangeCallback | null): void {
    onTodoChangeCallback = callback;
}

export function writeTodos(next: Omit<TodoItem, 'updatedAt'>[], threadId?: string): TodoItem[] {
    const timestamp = new Date().toISOString();
    const todos = next.map(item => ({
        content: item.content,
        activeForm: item.activeForm,
        status: item.status,
        updatedAt: timestamp,
    }));

    // Use provided threadId, or get from toolHooksContext
    const effectiveThreadId = threadId ?? toolHooksContext.getContext()?.threadId ?? null;

    // Store todos for this thread
    if (effectiveThreadId) {
        todosByThread.set(effectiveThreadId, todos);
        writeTodosFile(effectiveThreadId, todos);
    }

    // Notify listeners of the change
    if (onTodoChangeCallback) {
        onTodoChangeCallback({
            todos,
            threadId: effectiveThreadId,
        });
    }
    return todos;
}

/**
 * go-bridge(b79): the Go server holds the per-thread lists (server-go
 * internal/todos) and broadcasts a list it stored through broadcastThreadSync;
 * every todo_update broadcast lands here too, so the turns Node runs read the
 * same list (SlashCommand /todo).
 */
export function mirrorTodoUpdate(state: { todos?: unknown; threadId?: unknown } | null | undefined): void {
    if (!state || typeof state.threadId !== 'string' || !state.threadId || !Array.isArray(state.todos)) return;
    todosByThread.set(state.threadId, state.todos as TodoItem[]);
}

export function getTodos(): TodoItem[] {
    const threadId = toolHooksContext.getContext()?.threadId;
    if (threadId) {
        return listOf(threadId);
    }
    return [];
}

export function getTodosForThread(threadId: string): TodoItem[] {
    return listOf(threadId);
}

export function getTodoState(): TodoState {
    const threadId = toolHooksContext.getContext()?.threadId ?? null;
    const todos = threadId ? listOf(threadId) : [];
    return {
        todos,
        threadId,
    };
}

export function getTodoStateForThread(threadId: string): TodoState {
    return {
        todos: listOf(threadId),
        threadId,
    };
}

export function clearTodos(): void {
    const threadId = toolHooksContext.getContext()?.threadId ?? null;
    if (threadId) {
        todosByThread.set(threadId, []);
        writeTodosFile(threadId, []);
    }
    if (onTodoChangeCallback) {
        onTodoChangeCallback({
            todos: [],
            threadId,
        });
    }
}

export function clearTodosForThread(threadId: string): void {
    todosByThread.set(threadId, []);
    writeTodosFile(threadId, []);
    if (onTodoChangeCallback) {
        onTodoChangeCallback({
            todos: [],
            threadId,
        });
    }
}
