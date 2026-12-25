import { convertToModelMessages, type ModelMessage, type UIMessage } from 'ai';
import { describe, expect, it, vi } from 'vitest';
import { steeringModelMessages } from './steeringModelMessages';

const LOCAL_URL = 'http://localhost:24001/api/gallery/cache/upload-abc.jpg';

const steerWithImage = (): UIMessage => ({
    id: 'steer-1',
    role: 'user',
    parts: [
        { type: 'text', text: 'look at this instead' },
        { type: 'file', mediaType: 'image/jpeg', url: LOCAL_URL },
    ],
});

/** Stands in for processFilePartsToText: inlines what it can read, notes what it can't. */
function fakeProcessFileParts(readable: boolean) {
    return vi.fn(async (messages: ModelMessage[]) =>
        messages.map(m => {
            if (m.role !== 'user' || typeof m.content === 'string') return m;
            return {
                ...m,
                content: m.content.map(part => {
                    if (part.type !== 'file' && part.type !== 'image') return part;
                    return readable
                        ? { type: 'file' as const, mediaType: 'image/jpeg', data: 'data:image/jpeg;base64,/9j/AA==' }
                        : { type: 'text' as const, text: '[Attachment missing]' };
                }),
            } as ModelMessage;
        })
    );
}

const deps = (readable: boolean, recordAttachments = vi.fn(async () => [])) => ({
    prepare: async (m: UIMessage[]) => m,
    convert: (m: UIMessage[]) => convertToModelMessages(m),
    processFileParts: fakeProcessFileParts(readable),
    recordAttachments,
});

describe('steeringModelMessages', () => {
    it('never sends a steering image as a same-server URL — it goes through the attachment pipeline', async () => {
        const d = deps(true);
        const out = await steeringModelMessages([steerWithImage()], true, d);
        expect(d.processFileParts).toHaveBeenCalledTimes(1);
        expect(d.recordAttachments).toHaveBeenCalledTimes(1);
        expect(JSON.stringify(out)).not.toContain('localhost:24001');
        expect(JSON.stringify(out)).toContain('data:image/jpeg;base64');
    });

    it('degrades an unreadable steering image to text', async () => {
        const out = await steeringModelMessages([steerWithImage()], true, deps(false));
        expect(JSON.stringify(out)).not.toContain('localhost:24001');
        expect(JSON.stringify(out)).toContain('[Attachment missing]');
    });

    it('keeps images from a model known not to see them', async () => {
        const out = await steeringModelMessages([steerWithImage()], false, deps(true));
        expect(JSON.stringify(out)).not.toContain('data:image/jpeg');
    });

    it('does not record attachments for a text-only steer, and a failed record does not drop the steer', async () => {
        const record = vi.fn(async () => {
            throw new Error('disk full');
        });
        const text: UIMessage = { id: 's', role: 'user', parts: [{ type: 'text', text: 'hi' }] };
        await steeringModelMessages([text], true, deps(true, record));
        expect(record).not.toHaveBeenCalled();
        const out = await steeringModelMessages([steerWithImage()], true, deps(true, record));
        expect(record).toHaveBeenCalledTimes(1);
        expect(out).toHaveLength(1);
    });
});
