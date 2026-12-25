import { describe, expect, it } from 'vitest';
import { createOpenAI } from '@ai-sdk/openai';
import { stepCountIs, streamText, tool, wrapLanguageModel } from 'ai';
import { MockLanguageModelV3 } from 'ai/test';
import { z } from 'zod';

import { withUniversalMultimodalInput } from '../multimodal-input';
import { createHostedProviderToolMiddleware, rewriteHostedImageResult, sniffBase64ImageMediaType, withHostedProviderTools } from './hostedProviderTools';

/** A base64 PNG long enough to pass the "this is really an image" length floor. */
const PNG_BASE64 = `iVBORw0KGgo${'A'.repeat(2048)}`;

describe('sniffBase64ImageMediaType', () => {
    it('identifies the formats hosted image tools return', () => {
        expect(sniffBase64ImageMediaType(PNG_BASE64)).toBe('image/png');
        expect(sniffBase64ImageMediaType(`/9j/${'A'.repeat(2048)}`)).toBe('image/jpeg');
        expect(sniffBase64ImageMediaType(`R0lGODlh${'A'.repeat(2048)}`)).toBe('image/gif');
        expect(sniffBase64ImageMediaType(`UklGR${'A'.repeat(2048)}`)).toBe('image/webp');
    });

    it('ignores short strings and non-image payloads', () => {
        expect(sniffBase64ImageMediaType('iVBORw0KGgo')).toBeUndefined();
        expect(sniffBase64ImageMediaType(`ZZZZ${'A'.repeat(2048)}`)).toBeUndefined();
    });
});

describe('rewriteHostedImageResult', () => {
    const persist = (base64: string, mediaType: string) => `http://localhost:24001/api/gallery/cache/${base64.length}.${mediaType.split('/')[1]}`;

    it('swaps the base64 field for a persisted URL and keeps the rest', () => {
        const out = rewriteHostedImageResult({ result: PNG_BASE64, revised_prompt: 'a cat' }, persist);
        expect(out).toMatchObject({ revised_prompt: 'a cat', mime_type: 'image/png' });
        expect(out?.image_url).toContain('/api/gallery/cache/');
        expect(out).not.toHaveProperty('result');
        expect(JSON.stringify(out)).not.toContain(PNG_BASE64);
    });

    it('accepts a data: URL payload', () => {
        const out = rewriteHostedImageResult({ b64_json: `data:image/png;base64,${PNG_BASE64}` }, persist);
        expect(out?.mime_type).toBe('image/png');
        expect(out).not.toHaveProperty('b64_json');
    });

    it('leaves non-image results alone', () => {
        expect(rewriteHostedImageResult({ result: 'ok' }, persist)).toBeUndefined();
        expect(rewriteHostedImageResult('plain string', persist)).toBeUndefined();
        expect(rewriteHostedImageResult({ query: 'weather', results: [] }, persist)).toBeUndefined();
    });

    it('leaves the result untouched when persistence fails', () => {
        expect(rewriteHostedImageResult({ result: PNG_BASE64 }, () => undefined)).toBeUndefined();
    });
});

/** The exact chunk sequence the Responses adapter emits for `image_generation_call`. */
const hostedImageGenerationModel = () =>
    new MockLanguageModelV3({
        doStream: async () => ({
            stream: new ReadableStream({
                start(controller) {
                    controller.enqueue({ type: 'stream-start', warnings: [] });
                    controller.enqueue({
                        type: 'tool-call',
                        toolCallId: 'ig_1',
                        toolName: 'image_generation',
                        input: '{}',
                        providerExecuted: true,
                    });
                    controller.enqueue({
                        type: 'tool-result',
                        toolCallId: 'ig_1',
                        toolName: 'image_generation',
                        // Note: no `providerExecuted` — the provider spec has no such
                        // field on `tool-result`; the SDK stamps it on afterwards.
                        result: { result: PNG_BASE64 },
                    });
                    controller.enqueue({
                        type: 'finish',
                        finishReason: { unified: 'stop', raw: 'stop' },
                        usage: {
                            inputTokens: { total: 1, noCache: 1, cacheRead: undefined, cacheWrite: undefined },
                            outputTokens: { total: 1, text: 1, reasoning: undefined },
                        },
                    });
                    controller.close();
                },
            }),
        }),
    });

async function collectParts(model: Parameters<typeof streamText>[0]['model']) {
    const errors: unknown[] = [];
    const result = streamText({
        model,
        prompt: 'draw a cat',
        onError: e => {
            errors.push(e);
        },
    });
    const parts: Array<Record<string, unknown>> = [];
    for await (const part of result.toUIMessageStream()) parts.push(part as Record<string, unknown>);
    return { parts, errors };
}

describe('createHostedProviderToolMiddleware', () => {
    it('reproduces the bug without the middleware', async () => {
        const { parts } = await collectParts(hostedImageGenerationModel());
        // The SDK rejects the undeclared hosted call (NoSuchToolError, surfaced
        // to the UI as a masked "An error occurred." on the tool part) …
        expect(parts.filter(p => p.type === 'tool-input-error')).toHaveLength(1);
        expect(parts.filter(p => p.type === 'tool-output-error')).toHaveLength(1);
        // … while the megabyte payload still lands in the message as a raw
        // output the card can only show as "Large output".
        expect(JSON.stringify(parts)).toContain(PNG_BASE64);
    });

    it('passes the hosted call through as a dynamic tool and persists the image', async () => {
        const persisted: Array<{ mediaType: string; length: number }> = [];
        const model = wrapLanguageModel({
            model: hostedImageGenerationModel(),
            middleware: createHostedProviderToolMiddleware((base64, mediaType) => {
                persisted.push({ mediaType, length: base64.length });
                return 'http://localhost:24001/api/gallery/cache/abc123.png';
            }) as Parameters<typeof wrapLanguageModel>[0]['middleware'],
        });

        const { parts, errors } = await collectParts(model);

        expect(errors).toEqual([]);
        expect(parts.some(p => p.type === 'error')).toBe(false);

        const available = parts.filter(p => p.type === 'tool-output-available');
        expect(available).toHaveLength(1);
        expect(available[0].output).toMatchObject({
            image_url: 'http://localhost:24001/api/gallery/cache/abc123.png',
            mime_type: 'image/png',
        });
        expect(available[0].dynamic).toBe(true);

        expect(persisted).toEqual([{ mediaType: 'image/png', length: PNG_BASE64.length }]);
        // PM-196: no megabytes into the message (and from there SQLite / the WS broadcast).
        expect(JSON.stringify(parts)).not.toContain(PNG_BASE64);
    });

    it('leaves a declared tool call untouched', async () => {
        const seen: unknown[] = [];
        const middleware = createHostedProviderToolMiddleware(() => {
            seen.push('persist');
            return 'http://unused';
        });
        const params = { tools: [{ type: 'function', name: 'Read' }] } as never;
        const wrapped = await middleware.wrapStream!({
            doStream: async () => ({
                stream: new ReadableStream({
                    start(controller) {
                        controller.enqueue({ type: 'tool-call', toolCallId: 'c1', toolName: 'Read', input: '{}', providerExecuted: true });
                        controller.close();
                    },
                }),
            }),
            params,
            model: {} as never,
        } as never);

        const out: unknown[] = [];
        const reader = (wrapped.stream as ReadableStream<unknown>).getReader();
        for (;;) {
            const { done, value } = await reader.read();
            if (done) break;
            out.push(value);
        }
        expect(out).toEqual([{ type: 'tool-call', toolCallId: 'c1', toolName: 'Read', input: '{}', providerExecuted: true }]);
        expect(seen).toEqual([]);
    });
});

/**
 * Grok's x_search through magpie's Responses passthrough: the backend runs
 * `x_keyword_search` itself and reports it as a `custom_tool_call` item —
 * with no result item — before answering in the same response. The item
 * shape is the one magpie's plugin_grok_parity_test pins for Grok.
 */
const GROK_X_SEARCH_SSE = [
    { type: 'response.created', response: { id: 'resp_1', created_at: 1, model: 'grok-4.7' } },
    {
        type: 'response.output_item.added',
        output_index: 0,
        item: { type: 'custom_tool_call', id: 'ctc_1', call_id: 'xs_1', name: 'x_keyword_search', input: '' },
    },
    { type: 'response.custom_tool_call_input.delta', item_id: 'ctc_1', output_index: 0, delta: '{"query":"magpie"}' },
    {
        type: 'response.output_item.done',
        output_index: 0,
        item: { type: 'custom_tool_call', id: 'ctc_1', call_id: 'xs_1', name: 'x_keyword_search', input: '{"query":"magpie"}', status: 'completed' },
    },
    { type: 'response.output_item.added', output_index: 1, item: { type: 'message', id: 'msg_1' } },
    { type: 'response.output_text.delta', item_id: 'msg_1', delta: 'People like it.' },
    { type: 'response.output_item.done', output_index: 1, item: { type: 'message', id: 'msg_1' } },
    { type: 'response.completed', response: { usage: { input_tokens: 50, output_tokens: 7 } } },
]
    .map(event => `event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`)
    .join('');

function grokResponsesModel(requests: unknown[]) {
    const openai = createOpenAI({
        apiKey: 'test-key',
        baseURL: 'http://magpie.test/v1',
        fetch: (async (_url: unknown, init?: { body?: unknown }) => {
            requests.push(JSON.parse(String(init?.body ?? '{}')));
            return new Response(GROK_X_SEARCH_SSE, { status: 200, headers: { 'content-type': 'text/event-stream' } });
        }) as typeof fetch,
    });
    return openai.responses('grok-4.7');
}

async function runGrokTurn(model: Parameters<typeof streamText>[0]['model']) {
    const executed: string[] = [];
    const result = streamText({
        model,
        prompt: 'What do people say about magpie on X?',
        tools: {
            Read: tool({
                description: 'Read a file',
                inputSchema: z.object({ path: z.string() }),
                execute: async () => {
                    executed.push('Read');
                    return 'unused';
                },
            }),
        },
        stopWhen: stepCountIs(5),
        providerOptions: { openai: { store: false } },
    });
    const parts: Array<Record<string, unknown>> = [];
    for await (const part of result.toUIMessageStream()) parts.push(part as Record<string, unknown>);
    return { parts, executed, steps: await result.steps };
}

async function drain(stream: ReadableStream<unknown>) {
    const out: unknown[] = [];
    const reader = stream.getReader();
    for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        out.push(value);
    }
    return out;
}

describe('Grok server-side x_search via a Responses gateway', () => {
    it('reproduces the bug without the middleware', async () => {
        const requests: unknown[] = [];
        const { parts, steps } = await runGrokTurn(withUniversalMultimodalInput(grokResponsesModel(requests)));
        // The search call is treated as a local tool Alma does not have …
        expect(parts.some(p => p.type === 'tool-input-error' || p.type === 'tool-output-error')).toBe(true);
        // … and the error result is sent back for another round.
        expect(requests.length).toBeGreaterThan(1);
        expect(steps[0].finishReason).toBe('tool-calls');
    });

    it('keeps the call provider-side: no error, no local dispatch, one request, turn ends', async () => {
        const requests: unknown[] = [];
        const middleware = createHostedProviderToolMiddleware(() => undefined);
        // Same order as getAIModel: the multimodal wrap has made it v4 by then.
        const model = withHostedProviderTools(withUniversalMultimodalInput(grokResponsesModel(requests)), middleware);
        const { parts, executed, steps } = await runGrokTurn(model);

        expect(requests).toHaveLength(1);
        expect(executed).toEqual([]);
        expect(parts.some(p => p.type === 'error' || p.type === 'tool-input-error' || p.type === 'tool-output-error')).toBe(false);

        // One dynamic, provider-executed card, opened and closed under the same id.
        expect(parts.filter(p => p.type === 'tool-input-start')).toEqual([
            expect.objectContaining({ toolCallId: 'xs_1', dynamic: true, providerExecuted: true }),
        ]);
        const available = parts.filter(p => p.type === 'tool-input-available');
        expect(available).toEqual([expect.objectContaining({ toolCallId: 'xs_1', toolName: 'x_keyword_search', dynamic: true, providerExecuted: true })]);
        expect(available[0].input).toEqual({ query: 'magpie' });
        expect(parts.filter(p => p.type === 'tool-output-available')).toEqual([expect.objectContaining({ toolCallId: 'xs_1', dynamic: true })]);

        expect(
            parts
                .filter(p => p.type === 'text-delta')
                .map(p => p.delta)
                .join('')
        ).toBe('People like it.');
        expect(steps).toHaveLength(1);
        expect(steps[0].finishReason).toBe('stop');
        expect(steps[0].toolCalls.length).toBe(steps[0].toolResults.length);
    });

    it('leaves an undeclared function call (a misspelled name) to the SDK and toolCallRepair', async () => {
        const middleware = createHostedProviderToolMiddleware(() => undefined);
        const chunks = [
            { type: 'tool-input-start', id: 'c1', toolName: 'read' },
            { type: 'tool-input-delta', id: 'c1', delta: '{"path":"a"}' },
            { type: 'tool-input-end', id: 'c1' },
            { type: 'tool-call', toolCallId: 'c1', toolName: 'read', input: '{"path":"a"}' },
            { type: 'finish', finishReason: { unified: 'tool-calls', raw: 'tool_calls' }, usage: {} },
        ];
        const wrapped = await middleware.wrapStream!({
            doStream: async () => ({
                stream: new ReadableStream({
                    start(controller) {
                        for (const c of chunks) controller.enqueue(c);
                        controller.close();
                    },
                }),
            }),
            params: { tools: [{ type: 'function', name: 'Read' }] } as never,
            model: {} as never,
        } as never);
        expect(await drain(wrapped.stream as ReadableStream<unknown>)).toEqual(chunks);
    });

    it('wraps v4 models (the v3-only gate skipped every model under AI SDK 7)', () => {
        const middleware = createHostedProviderToolMiddleware(() => undefined);
        const v4 = withUniversalMultimodalInput(grokResponsesModel([]));
        expect(withHostedProviderTools(v4, middleware)).not.toBe(v4);
        const other = { specificationVersion: 'v1' };
        expect(withHostedProviderTools(other, middleware)).toBe(other);
    });
});
