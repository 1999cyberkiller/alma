import { describe, expect, it } from 'vitest';
import { ANALYSIS_INPUT_MAX_CHARS, buildAnalysisInputText, excerptText } from './analysis-input';

const textDataUrl = (text: string, mediaType = 'text/plain') => `data:${mediaType};base64,${Buffer.from(text, 'utf-8').toString('base64')}`;

describe('excerptText', () => {
    it('returns short text unchanged', () => {
        expect(excerptText('翻译一下', 100)).toBe('翻译一下');
    });

    it('keeps head and tail within the budget and marks the omission', () => {
        const text = `HEAD${'x'.repeat(20_000)}TAIL`;
        const out = excerptText(text, 1000);
        expect(out.length).toBeLessThanOrEqual(1000);
        expect(out.startsWith('HEAD')).toBe(true);
        expect(out.endsWith('TAIL')).toBe(true);
        expect(out).toMatch(/characters omitted/);
        expect(out).toMatch(/receives the full content/);
    });
});

describe('buildAnalysisInputText', () => {
    it('is just the typed text for a plain message', () => {
        expect(buildAnalysisInputText({ parts: [{ type: 'text', text: 'hello' }] })).toBe('hello');
    });

    it('bounds a huge inline paste (the tool model must not get it whole)', () => {
        const paste = `翻译一下\n\n${'The quick brown fox jumps over the lazy dog. '.repeat(2000)}`;
        const out = buildAnalysisInputText({ parts: [{ type: 'text', text: paste }] });
        expect(out.length).toBeLessThanOrEqual(ANALYSIS_INPUT_MAX_CHARS);
        expect(out.startsWith('翻译一下')).toBe(true);
        expect(out).toMatch(/characters omitted/);
    });

    it('includes an excerpt of a pasted text attachment (Discord message.txt)', () => {
        // Discord turns an over-long message into a message.txt attachment; the
        // typed text is then just the instruction.
        const article = `Breaking: ${'Lorem ipsum dolor sit amet. '.repeat(500)}The end.`;
        const out = buildAnalysisInputText({
            parts: [
                { type: 'text', text: '翻译一下' },
                { type: 'file', mediaType: 'text/plain', filename: 'message.txt', url: textDataUrl(article) },
            ],
        });
        expect(out.startsWith('翻译一下')).toBe(true);
        expect(out).toContain('[Attached text "message.txt" (text/plain)');
        expect(out).toContain(`${article.length} characters`);
        expect(out).toContain('Breaking: Lorem ipsum');
        expect(out).toContain('The end.');
        expect(out.length).toBeLessThanOrEqual(ANALYSIS_INPUT_MAX_CHARS);
    });

    it('is non-empty for an attachment-only message, so analysis still runs', () => {
        const out = buildAnalysisInputText({
            parts: [{ type: 'file', mediaType: 'text/markdown', filename: 'notes.md', url: textDataUrl('# Notes\nbody') }],
        });
        expect(out).toContain('# Notes');
    });

    it('notes non-text attachments without decoding them', () => {
        const out = buildAnalysisInputText({
            parts: [
                { type: 'text', text: 'what is this' },
                { type: 'file', mediaType: 'image/png', filename: 'shot.png', url: 'data:image/png;base64,iVBORw0KGgo=' },
                { type: 'file', mediaType: 'application/pdf', filename: 'doc.pdf', url: 'http://localhost:24001/api/files/doc.pdf' },
            ],
        });
        expect(out).toContain('[Attached "shot.png" (image/png)]');
        expect(out).toContain('[Attached "doc.pdf" (application/pdf)]');
        expect(out).not.toContain('iVBOR');
    });

    it('keeps the attachment note even when the typed paste is huge', () => {
        const out = buildAnalysisInputText({
            parts: [
                { type: 'text', text: 'y'.repeat(50_000) },
                { type: 'file', mediaType: 'text/plain', filename: 'a.txt', url: textDataUrl('attached body') },
            ],
        });
        expect(out.length).toBeLessThanOrEqual(ANALYSIS_INPUT_MAX_CHARS);
        expect(out).toContain('attached body');
    });

    it('handles missing messages', () => {
        expect(buildAnalysisInputText(undefined)).toBe('');
        expect(buildAnalysisInputText({ parts: [] })).toBe('');
    });
});
