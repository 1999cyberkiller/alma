import fs from 'node:fs';
import path from 'node:path';
import { beforeEach, describe, expect, it, vi } from 'vitest';

vi.mock('./headless/electron-shim', () => ({
    app: { getPath: () => '/tmp/alma-embed-test' },
}));

const pipelineMock = vi.fn();
const disposeCalls: string[] = [];

vi.mock('@huggingface/transformers', () => ({
    env: {},
    pipeline: (...args: unknown[]) => pipelineMock(...args),
}));

import os from 'node:os';
import {
    LocalEmbeddingService,
    AVAILABLE_LOCAL_MODELS,
    EMBEDDING_UNSUPPORTED_OS,
    isEmbeddingRuntimeError,
    localEmbeddingUnsupportedReason,
    localEmbeddingMemoryShortfall,
} from './local-embedding-service';

function makeExtractor(hfId: string) {
    const fn = vi.fn(async () => ({ data: new Float32Array([0.1, 0.2]) })) as unknown as {
        (text: string, opts: unknown): Promise<{ data: Float32Array }>;
        dispose: () => Promise<void>;
    };
    (fn as unknown as Record<string, unknown>).dispose = vi.fn(async () => {
        disposeCalls.push(hfId);
    });
    return fn;
}

describe('LocalEmbeddingService model cache', () => {
    beforeEach(() => {
        pipelineMock.mockReset();
        disposeCalls.length = 0;
        pipelineMock.mockImplementation(async (_task: string, hfId: string) => makeExtractor(hfId));
    });

    it('alternating between two models loads each pipeline exactly once', async () => {
        const svc = new LocalEmbeddingService({ inProcess: true });
        const [a, b] = AVAILABLE_LOCAL_MODELS;

        // The regression this guards: a single-slot cache rebuilt the pipeline
        // (tokenizer + ONNX session) on EVERY alternation between the activity
        // embedder's model and the memory service's model — the 1.1GB
        // main-process memory profile was dominated by those rebuilds.
        for (let i = 0; i < 4; i++) {
            await svc.generateEmbedding('hello', a.id);
            await svc.generateEmbedding('world', b.id);
        }

        expect(pipelineMock).toHaveBeenCalledTimes(2);
        expect(disposeCalls).toEqual([]);
        expect(svc.isReady()).toBe(true);
    });

    it('loading a third model evicts and DISPOSES the least-recently-used one', async () => {
        const svc = new LocalEmbeddingService({ inProcess: true });
        const [a, b, c] = AVAILABLE_LOCAL_MODELS;

        await svc.generateEmbedding('x', a.id);
        await svc.generateEmbedding('x', b.id);
        // Touch A so B becomes the LRU entry.
        await svc.generateEmbedding('x', a.id);
        await svc.generateEmbedding('x', c.id);

        expect(pipelineMock).toHaveBeenCalledTimes(3);
        expect(disposeCalls).toEqual([b.huggingfaceId]);

        // Coming back to the evicted model reloads it (and evicts the next LRU).
        await svc.generateEmbedding('x', b.id);
        expect(pipelineMock).toHaveBeenCalledTimes(4);
    });

    it('deduplicates concurrent loads of the same model', async () => {
        const svc = new LocalEmbeddingService({ inProcess: true });
        const [a] = AVAILABLE_LOCAL_MODELS;

        await Promise.all([svc.generateEmbedding('1', a.id), svc.generateEmbedding('2', a.id), svc.generateEmbedding('3', a.id)]);

        expect(pipelineMock).toHaveBeenCalledTimes(1);
    });

    it('unloads an idle model after 3 minutes and reloads it on the next use', async () => {
        vi.useFakeTimers();
        try {
            const svc = new LocalEmbeddingService({ inProcess: true });
            const [a] = AVAILABLE_LOCAL_MODELS;

            await svc.generateEmbedding('x', a.id);
            expect(svc.isReady()).toBe(true);

            // Used again within the window: stays loaded.
            await vi.advanceTimersByTimeAsync(2 * 60_000);
            await svc.generateEmbedding('x', a.id);
            await vi.advanceTimersByTimeAsync(2 * 60_000);
            expect(disposeCalls).toEqual([]);

            // Idle past the window: disposed, so its ~0.5-1 GB is released.
            await vi.advanceTimersByTimeAsync(2 * 60_000);
            expect(disposeCalls).toEqual([a.huggingfaceId]);
            expect(svc.isReady()).toBe(false);

            await svc.generateEmbedding('x', a.id);
            expect(pipelineMock).toHaveBeenCalledTimes(2);
            expect(svc.isReady()).toBe(true);
        } finally {
            vi.useRealTimers();
        }
    });
});

describe('isEmbeddingRuntimeError', () => {
    it('tells a missing runtime from a failed download', () => {
        const missing = Object.assign(
            new Error("Cannot find package '@huggingface/transformers' imported from /Applications/Duruo.app/Contents/Resources/alma-server/lib/server.mjs"),
            { code: 'ERR_MODULE_NOT_FOUND' }
        );
        expect(isEmbeddingRuntimeError(missing)).toBe(true);
        // Through the worker the code is gone; the message still says so.
        expect(isEmbeddingRuntimeError(new Error("EMBEDDING_MODULE_LOAD_FAILED: Cannot find package '@huggingface/transformers'"))).toBe(true);
        expect(isEmbeddingRuntimeError(new Error("Cannot find module 'onnxruntime-node'"))).toBe(true);
        expect(isEmbeddingRuntimeError(new Error('Could not load the "sharp" module using the darwin-arm64 runtime'))).toBe(true);

        expect(isEmbeddingRuntimeError(new TypeError('fetch failed'))).toBe(false);
        const notFound = new Error('Could not locate file: "https://huggingface.co/Xenova/multilingual-e5-small/resolve/main/onnx/model.onnx".');
        expect(isEmbeddingRuntimeError(notFound)).toBe(false);
    });
});

describe('localEmbeddingUnsupportedReason', () => {
    it('refuses macOS before 13.3, where onnxruntime-node does not load', () => {
        const platform = Object.getOwnPropertyDescriptor(process, 'platform')!;
        Object.defineProperty(process, 'platform', { value: 'darwin' });
        try {
            expect(localEmbeddingUnsupportedReason('21.6.0')).toMatch(/macOS 13\.3/); // macOS 12.5
            expect(localEmbeddingUnsupportedReason('22.3.0')).toMatch(/macOS 13\.3/); // macOS 13.2
            expect(localEmbeddingUnsupportedReason('22.4.0')).toBeNull(); // macOS 13.3
            expect(localEmbeddingUnsupportedReason('25.2.0')).toBeNull();
        } finally {
            Object.defineProperty(process, 'platform', platform);
        }
    });

    it('stops a model load on such a Mac before the runtime is imported', async () => {
        const platform = Object.getOwnPropertyDescriptor(process, 'platform')!;
        Object.defineProperty(process, 'platform', { value: 'darwin' });
        const release = vi.spyOn(os, 'release').mockReturnValue('21.6.0');
        try {
            const svc = new LocalEmbeddingService({ inProcess: true });
            await expect(svc.loadModel(AVAILABLE_LOCAL_MODELS[0].id)).rejects.toMatchObject({ code: EMBEDDING_UNSUPPORTED_OS });
        } finally {
            release.mockRestore();
            Object.defineProperty(process, 'platform', platform);
        }
    });
});

describe('LocalEmbeddingService.deleteModel', () => {
    it('refuses ids outside the curated list and touches nothing', () => {
        const svc = new LocalEmbeddingService({ inProcess: true });
        svc.initialize();
        const cacheDir = svc.getCacheDir();
        const sentinel = path.join(path.dirname(cacheDir), 'ct-keep');
        fs.mkdirSync(sentinel, { recursive: true });
        try {
            for (const id of ['../ct-keep', '..', 'models--x', '', '../../etc']) {
                expect(svc.deleteModel(id)).toBe(false);
            }
            expect(fs.existsSync(sentinel)).toBe(true);
            expect(fs.existsSync(cacheDir)).toBe(true);
            // A curated id is accepted even when nothing is cached.
            expect(svc.deleteModel(AVAILABLE_LOCAL_MODELS[0].id)).toBe(true);
        } finally {
            fs.rmSync(sentinel, { recursive: true, force: true });
        }
    });
});

// An alma-server on a 1.7 GiB ECS without swap was OOM-killed loading
// multilingual-e5-small (Discord: Lifesign).
describe('localEmbeddingMemoryShortfall', () => {
    const MB = 1024 * 1024;
    it('refuses a load on Linux with too little memory left', () => {
        expect(localEmbeddingMemoryShortfall(600 * MB, 'linux')).toMatch(/600 MB available/);
        expect(localEmbeddingMemoryShortfall(4096 * MB, 'linux')).toBeNull();
        expect(localEmbeddingMemoryShortfall(600 * MB, 'darwin')).toBeNull();
    });

    it('stops the load before the runtime is imported', async () => {
        const platform = Object.getOwnPropertyDescriptor(process, 'platform')!;
        Object.defineProperty(process, 'platform', { value: 'linux' });
        const free = vi.spyOn(os, 'freemem').mockReturnValue(500 * MB);
        try {
            const svc = new LocalEmbeddingService({ inProcess: true });
            await expect(svc.loadModel(AVAILABLE_LOCAL_MODELS[0].id)).rejects.toThrow(/Not enough memory/);
        } finally {
            free.mockRestore();
            Object.defineProperty(process, 'platform', platform);
        }
    });
});
