import { convertToModelMessages, type UIMessage } from 'ai';
import { describe, expect, it } from 'vitest';
import { rehydrateCachedToolImages } from './rendererMessagePayload';
import { readTool } from './tools/read';
import { screenshotTool } from './tools/screenshot';
import { runWithVisionInput } from './tools/toolHooks';
import {
    buildHistoryConversionTools,
    mcpToolResultToModelOutput,
    turnHistoryForGo,
    turnHistoryWire,
    type TurnHistoryRequest,
    type TurnHistoryWire,
} from './turn-history';

const req = (parts: any[], visionInput: boolean | undefined): TurnHistoryRequest => ({
    messages: [{ id: 'a', role: 'assistant', parts }] as any,
    tools: undefined,
    visionInput,
    galleryCacheDir: '/d/gallery_cache',
});
const wire = (r: TurnHistoryRequest, readTools: string[]): TurnHistoryWire => ({
    messages: r.messages,
    readTools,
    visionInput: r.visionInput ?? null,
    galleryCacheDir: r.galleryCacheDir,
});
const images = { imageOffloadAt: 16, attachmentsDir: '/d/attachments' };

describe('turnHistoryForGo (request build R4b)', () => {
    it('sends a history with no file part and no image as it is', () => {
        const r = req([{ type: 'text', text: 'hi' }], true);
        const w = wire(r, []);
        expect(turnHistoryForGo(r, w, images)).toBe(w);
        const blind = req([{ type: 'tool-Read' }], false);
        expect(turnHistoryForGo(blind, wire(blind, ['Read']))).toEqual(wire(blind, ['Read']));
    });

    it('sends Read images for a seeing model with the offload inputs, only when Go runs the image steps', () => {
        const r = req([{ type: 'tool-Read' }], true);
        expect(turnHistoryForGo(r, wire(r, ['Read']))).toBeUndefined();
        const w = turnHistoryForGo(r, wire(r, ['Read']), images);
        expect(w).toEqual({ ...wire(r, ['Read']), ...images });
        expect(Object.keys(w!)).toEqual(['messages', 'readTools', 'visionInput', 'galleryCacheDir', 'imageOffloadAt', 'attachmentsDir']);
    });

    it('keeps a file part in Node', () => {
        const r = req([{ type: 'tool-Read' }, { type: 'file', mediaType: 'image/png', url: 'data:image/png;base64,aGk=' }], true);
        expect(turnHistoryForGo(r, wire(r, ['Read']), images)).toBeUndefined();
    });

    it('G247: sends gallery-cache file parts with files and recordAttachments when Go runs the file steps', () => {
        const gallery = 'http://localhost:24001/api/gallery/cache/';
        const r = req(
            [
                { type: 'file', mediaType: 'image/png', url: gallery + 'inline-1' },
                { type: 'file', mediaType: 'video/mp4', url: gallery + 'upload-2' },
            ],
            true
        );
        expect(turnHistoryForGo(r, wire(r, []), images)).toBeUndefined();
        const w = turnHistoryForGo(r, wire(r, []), { ...images, files: { recordAttachments: true } });
        expect(w).toEqual({ ...wire(r, []), ...images, files: true, recordAttachments: true });
        expect(Object.keys(w!)).toEqual([
            'messages',
            'readTools',
            'visionInput',
            'galleryCacheDir',
            'imageOffloadAt',
            'attachmentsDir',
            'files',
            'recordAttachments',
        ]);
        const blind = req(r.messages[0].parts as any[], false);
        expect(turnHistoryForGo(blind, wire(blind, []), { ...images, files: { recordAttachments: false } })).toBeUndefined();
        for (const bad of [
            { type: 'file', mediaType: 'application/pdf', url: gallery + 'x' },
            { type: 'file', mediaType: '', url: gallery + 'x' },
            { type: 'file', mediaType: 'image/png', url: 'data:image/png;base64,aGk=' },
            { type: 'file', mediaType: 'image/png', url: 'http://example.invalid/api/gallery/cache/x' },
            { type: 'file', mediaType: 'image/png', url: gallery + '..' },
            { type: 'file', mediaType: 'image/png', url: gallery + 'x', providerReference: 'r' },
            { type: 'reasoning-file', mediaType: 'image/png', url: gallery + 'x' },
        ]) {
            const b = req([bad], true);
            expect(turnHistoryForGo(b, wire(b, []), { ...images, files: { recordAttachments: false } })).toBeUndefined();
        }
    });
});

describe('unselected historical image/binary tool replay', () => {
    const fakePng = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==';

    it('turnHistoryWire still names Read when omitted from selectedTools (e.g. Lead turn / __auto__)', () => {
        const r: TurnHistoryRequest = {
            messages: [
                {
                    id: 'a1',
                    role: 'assistant',
                    parts: [
                        {
                            type: 'tool-Read',
                            toolCallId: 'c1',
                            state: 'output-available',
                            input: { file_path: '/tmp/shot.png' },
                            output: { content: 'Image file: shot.png', is_image: true, mime_type: 'image/png', image_cache_file: 'shot.png' },
                        },
                    ],
                },
            ] as any,
            // Lead turn strips Read and leaves only Bash/Skill/etc.
            tools: { Bash: {} },
            visionInput: true,
            galleryCacheDir: '/d/gallery_cache',
        };
        const w = turnHistoryWire(r);
        expect(w?.wire.readTools).toEqual(['Read']);
        // Because Read is tracked, vision=true requires offload inputs rather than bypassing image steps.
        expect(turnHistoryForGo(r, w!.wire)).toBeUndefined();
        expect(turnHistoryForGo(r, w!.wire, images)).toMatchObject({ readTools: ['Read'], ...images });
        // Also works when tools is undefined (tools disabled on current turn).
        const noTools = turnHistoryWire({ ...r, tools: undefined, visionInput: false });
        expect(noTools?.wire.readTools).toEqual(['Read']);
    });

    it('turnHistoryWire defers unselected screenshot built-ins and binary MCP tools to Node', () => {
        for (const shot of ['BrowserScreenshot', 'ChromeRelayScreenshot', 'Screenshot']) {
            const r = req([{ type: `tool-${shot}`, toolCallId: 'c1', state: 'output-available', input: {}, output: {} }], true);
            expect(turnHistoryWire({ ...r, tools: { Bash: {} } })).toBeNull();
        }
        // Unselected MCP tool: text-only first call, binary image on second call.
        const mcpBinary = req(
            [
                {
                    type: 'tool-playwright__shot',
                    toolCallId: 'c1',
                    state: 'output-available',
                    input: {},
                    output: { content: [{ type: 'text', text: 'ok' }] },
                },
                {
                    type: 'dynamic-tool',
                    toolName: 'playwright__shot',
                    toolCallId: 'c2',
                    state: 'output-available',
                    input: {},
                    output: { content: [{ type: 'image', data: fakePng, mimeType: 'image/png' }] },
                },
            ],
            true
        );
        expect(turnHistoryWire({ ...mcpBinary, tools: { Bash: {} } })).toBeNull();
        // Resource helper tools are never treated as getMCPToolSet tools.
        const resourceOnly = req(
            [
                {
                    type: 'tool-mcp_read_resource',
                    toolCallId: 'c1',
                    state: 'output-available',
                    input: {},
                    output: { content: [{ type: 'image', data: fakePng, mimeType: 'image/png' }] },
                },
            ],
            false
        );
        expect(turnHistoryWire({ ...resourceOnly, tools: { Bash: {} } })?.wire.readTools).toEqual([]);
    });

    it('converts replayed Read, Screenshot, and binary MCP results without leaking raw image_base64 JSON', async () => {
        const history: UIMessage[] = [
            { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'check images' }] },
            {
                id: 'a1',
                role: 'assistant',
                parts: [
                    {
                        type: 'tool-Read',
                        toolCallId: 'c-read',
                        state: 'output-available',
                        input: { file_path: '/tmp/shot.png' },
                        output: {
                            content: 'Image file: shot.png',
                            is_image: true,
                            mime_type: 'image/png',
                            image_cache_file: 'read-shot.png',
                        },
                    },
                    {
                        type: 'tool-Screenshot',
                        toolCallId: 'c-shot',
                        state: 'output-available',
                        input: {},
                        output: {
                            success: true,
                            width: 800,
                            height: 600,
                            full_image_path: '/tmp/full.jpg',
                            image_cache_file: 'legacy-shot.jpg',
                        },
                    },
                    {
                        type: 'tool-srv__capture',
                        toolCallId: 'c-mcp-text',
                        state: 'output-available',
                        input: {},
                        output: { content: [{ type: 'text', text: 'ready' }] },
                    },
                    {
                        type: 'tool-srv__capture',
                        toolCallId: 'c-mcp-img',
                        state: 'output-available',
                        input: {},
                        output: { content: [{ type: 'image', data: fakePng, mimeType: 'image/png' }] },
                    },
                    {
                        type: 'tool-RemovedPlugin',
                        toolCallId: 'c-unknown',
                        state: 'output-available',
                        input: {},
                        output: { content: 'legacy', image_cache_file: 'removed.png' },
                    },
                ] as any,
            },
        ];

        // Lead turn: Read, Screenshot, and MCP tools are absent from selectedTools.
        const selectedTools = { Bash: {} };
        const fallbackBuiltins = { Read: readTool, Screenshot: screenshotTool };
        const conversionTools = buildHistoryConversionTools(history, selectedTools, fallbackBuiltins);
        expect(conversionTools).toHaveProperty('Read', readTool);
        expect(conversionTools).toHaveProperty('Screenshot', screenshotTool);
        expect(conversionTools).toHaveProperty('srv__capture.toModelOutput', mcpToolResultToModelOutput);
        expect(conversionTools).not.toHaveProperty('RemovedPlugin');
        // Never mutates selectedTools (model is not granted omitted tools to call).
        expect(selectedTools).not.toHaveProperty('Read');

        const rehydrated = await rehydrateCachedToolImages(
            history,
            async () => fakePng,
            toolName => typeof conversionTools?.[toolName]?.toModelOutput === 'function'
        );

        // Vision model: Read, Screenshot, and MCP produce structured file blocks; RemovedPlugin stays un-rehydrated.
        const visionMsgs = await runWithVisionInput(true, () => convertToModelMessages(rehydrated, { tools: conversionTools }));
        const toolResults = visionMsgs
            .filter(m => m.role === 'tool')
            .flatMap(m => (Array.isArray(m.content) ? m.content : [])) as any[];
        const byId = Object.fromEntries(toolResults.map(p => [p.toolCallId, p.output]));

        expect(byId['c-read'].type).toBe('content');
        expect(byId['c-read'].value[1]).toEqual({ type: 'file', data: { type: 'data', data: fakePng }, mediaType: 'image/png' });
        expect(byId['c-shot'].type).toBe('content');
        expect(byId['c-shot'].value[1]).toEqual({ type: 'file', data: { type: 'data', data: fakePng }, mediaType: 'image/jpeg' });
        expect(byId['c-mcp-img'].type).toBe('content');
        expect(byId['c-mcp-img'].value[0]).toEqual({ type: 'file', data: { type: 'data', data: fakePng }, mediaType: 'image/png' });
        // Unknown tool without toModelOutput must NEVER have its image_cache_file expanded to image_base64.
        expect(JSON.stringify(byId['c-unknown'])).not.toContain('image_base64');
        expect(JSON.stringify(byId['c-unknown'])).not.toContain(fakePng);

        // Non-vision model: Read and Screenshot emit text + vision notice, ZERO base64 leak.
        const nonVisionMsgs = await runWithVisionInput(false, () => convertToModelMessages(rehydrated, { tools: conversionTools }));
        const nonVisionById = Object.fromEntries(
            nonVisionMsgs
                .filter(m => m.role === 'tool')
                .flatMap(m => (Array.isArray(m.content) ? m.content : []))
                .map((p: any) => [p.toolCallId, p.output])
        );
        expect(nonVisionById['c-read'].type).toBe('text');
        expect(nonVisionById['c-read'].value).not.toContain(fakePng);
        expect(nonVisionById['c-shot'].type).toBe('text');
        expect(nonVisionById['c-shot'].value).not.toContain(fakePng);
    });

    it('preserves a selected tool override over fallback built-ins', () => {
        const customRead = { toModelOutput: () => ({ type: 'text' as const, value: 'custom' }) };
        const history: UIMessage[] = [
            {
                id: 'a1',
                role: 'assistant',
                parts: [{ type: 'tool-Read', toolCallId: 'c1', state: 'output-available', input: {}, output: {} }] as any,
            },
        ];
        const selected = { Read: customRead };
        const result = buildHistoryConversionTools(history, selected, { Read: readTool });
        expect(result).toBe(selected);
        expect(result?.Read).toBe(customRead);
    });
});
