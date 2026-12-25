import { describe, expect, it } from 'vitest';
import {
    contextImageDelta,
    contextImageExclusions,
    contextImageUsageBaseline,
    listContextImages,
    REMOVED_IMAGE_NOTE,
    sanitizeExclusions,
    withoutExcludedContextImages,
} from './contextImages';

const msgs: any[] = [
    {
        id: 'u1',
        role: 'user',
        parts: [
            { type: 'text', text: 'look' },
            { type: 'file', mediaType: 'image/png', url: 'http://localhost:24001/api/gallery/cache/inline-aaaa.png' },
            { type: 'file', mediaType: 'application/pdf', url: 'http://localhost:24001/api/gallery/cache/doc.pdf' },
        ],
    },
    {
        id: 'a1',
        role: 'assistant',
        parts: [
            {
                type: 'tool-Screenshot',
                state: 'output-available',
                output: { success: true, image_cache_file: 'inline-bbbb.jpg', width: 800, height: 600, full_image_path: '/tmp/s.png' },
            },
            { type: 'tool-Read', state: 'output-available', output: { is_image: true, content: 'Image: a.png', image_base64: 'iVBORw0KGgoAAAANSUhEUg', mime_type: 'image/png' } },
            { type: 'tool-Bash', state: 'output-available', output: { stdout: 'ok' } },
            { type: 'tool-Screenshot', state: 'input-available', input: {} },
        ],
    },
    {
        id: 'u2',
        role: 'user',
        parts: [{ type: 'file', mediaType: 'image/jpeg', url: 'data:image/jpeg;base64,/9j/AAAA' }],
    },
];

describe('contextImages', () => {
    it('lists attachments and tool images, oldest first', () => {
        const images = listContextImages(msgs);
        expect(images.map(i => [i.key.startsWith('h:') ? 'hash' : i.key, i.source, i.toolName, i.url])).toEqual([
            ['inline-aaaa.png', 'attachment', undefined, '/api/gallery/cache/inline-aaaa.png'],
            ['inline-bbbb.jpg', 'tool', 'Screenshot', '/api/gallery/cache/inline-bbbb.jpg'],
            ['hash', 'tool', 'Read', undefined],
            ['hash', 'attachment', undefined, undefined],
        ]);
        // The same bytes have the same key on every listing.
        expect(listContextImages(msgs)[2].key).toBe(images[2].key);
    });

    it('takes excluded images out and leaves everything else as it was', () => {
        const keys = listContextImages(msgs).map(i => i.key);
        const out = withoutExcludedContextImages(msgs, new Set([keys[0], keys[1], keys[2]]));
        expect(out[0].parts[1]).toEqual({ type: 'text', text: REMOVED_IMAGE_NOTE });
        expect(out[0].parts[2]).toBe(msgs[0].parts[2]);
        expect(out[1].parts[0].output).toBe(`Saved at: /tmp/s.png\n${REMOVED_IMAGE_NOTE}`);
        expect(out[1].parts[1].output).toBe(`Image: a.png\n${REMOVED_IMAGE_NOTE}`);
        expect(out[1].parts[2]).toBe(msgs[1].parts[2]);
        expect(out[2]).toBe(msgs[2]);
        // The input is never mutated.
        expect(msgs[0].parts[1].type).toBe('file');
        expect(listContextImages(out)).toHaveLength(1);
    });

    it('returns the same array when nothing is excluded', () => {
        expect(withoutExcludedContextImages(msgs, new Set())).toBe(msgs);
        expect(withoutExcludedContextImages(msgs, new Set(['inline-zzzz.png']))).toBe(msgs);
    });

    it('reads and cleans the exclusion set', () => {
        expect([...contextImageExclusions({ contextImageExclusions: ['a', 3, 'b'] })]).toEqual(['a', 'b']);
        expect(contextImageExclusions(undefined).size).toBe(0);
        expect(sanitizeExclusions(['a', 'a', '', 7, 'x'.repeat(300), 'b'])).toEqual(['a', 'b']);
        expect(sanitizeExclusions('a')).toBeNull();
    });

    it('reads usage baseline and computes image inclusion deltas accurately', () => {
        const keys = listContextImages(msgs).map(i => i.key);
        expect(contextImageUsageBaseline({ contextImageExclusionsBaseline: { messageId: 'm2', excluded: [keys[0], 42] } })).toEqual({
            messageId: 'm2',
            excluded: [keys[0]],
        });
        expect(contextImageUsageBaseline({ contextImageExclusionsBaseline: { messageId: '', excluded: [] } })).toBeNull();
        expect(contextImageDelta(msgs, new Set(), new Set([keys[0], keys[1], keys[2]]))).toBe(-3);
        expect(contextImageDelta(msgs, new Set(), new Set([keys[0], keys[1]]))).toBe(-2);
        expect(contextImageDelta(msgs, new Set([keys[0]]), new Set())).toBe(1);
        expect(contextImageDelta(msgs, new Set([keys[0]]), new Set([keys[0]]))).toBe(0);
    });
});
