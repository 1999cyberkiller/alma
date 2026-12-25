import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import { presentationRendererInternals } from './renderer';
import { developmentRendererCandidates, packagedRendererCandidates } from './rendererArtifacts';

const tempDirs: string[] = [];

afterEach(async () => {
    await Promise.all(tempDirs.splice(0).map(dir => fs.rm(dir, { recursive: true, force: true })));
});

function twoPagePdf(): Uint8Array {
    const objects = [
        '<< /Type /Catalog /Pages 2 0 R >>',
        '<< /Type /Pages /Kids [3 0 R 5 0 R] /Count 2 >>',
        '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Resources << /Font << /F1 7 0 R >> >> /Contents 4 0 R >>',
        '<< /Length 42 >>\nstream\nBT /F1 24 Tf 25 40 Td (PAGE ONE) Tj ET\nendstream',
        '<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Resources << /Font << /F1 7 0 R >> >> /Contents 6 0 R >>',
        '<< /Length 42 >>\nstream\nBT /F1 24 Tf 25 40 Td (PAGE TWO) Tj ET\nendstream',
        '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>',
    ];
    let body = '%PDF-1.4\n';
    const offsets = [0];
    objects.forEach((object, index) => {
        offsets.push(Buffer.byteLength(body));
        body += `${index + 1} 0 obj\n${object}\nendobj\n`;
    });
    const xref = Buffer.byteLength(body);
    body += `xref\n0 ${objects.length + 1}\n0000000000 65535 f \n`;
    body += offsets
        .slice(1)
        .map(offset => `${String(offset).padStart(10, '0')} 00000 n \n`)
        .join('');
    body += `trailer\n<< /Size ${objects.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
    return new Uint8Array(Buffer.from(body));
}

describe('presentation renderer', () => {
    it('only searches inside the packaged resources directory by default', () => {
        const candidates = packagedRendererCandidates('/Applications/Duruo.app/Contents/Resources');
        expect(candidates.length).toBeGreaterThan(0);
        expect(candidates.every(candidate => candidate.startsWith('/Applications/Duruo.app/Contents/Resources'))).toBe(true);
    });

    it('resolves development renderers only from the explicit repository root', () => {
        const candidates = developmentRendererCandidates('/repo/alma');
        expect(candidates.length).toBeGreaterThan(0);
        expect(candidates.every(candidate => candidate.startsWith(`/repo/alma/vendor/libreoffice/${process.platform}-${process.arch}`))).toBe(true);
    });

    it('rasterizes every PDF page to a distinct, correctly named PNG', async () => {
        const outputDir = await fs.mkdtemp(path.join(os.tmpdir(), 'alma-pdf-render-'));
        tempDirs.push(outputDir);
        const outputs = await presentationRendererInternals.renderPdfToPng({
            pdfData: twoPagePdf(),
            outputDir,
            slideIds: ['cover', 'evidence'],
            width: 800,
            height: 450,
            timeoutMs: 10_000,
        });
        expect(outputs.map(output => path.basename(output))).toEqual(['001-cover.png', '002-evidence.png']);
        const images = await Promise.all(outputs.map(output => fs.readFile(output)));
        expect(images.every(image => image.subarray(1, 4).toString() === 'PNG')).toBe(true);
        expect(images[0].equals(images[1])).toBe(false);
    });

    it('rasterizes only the requested PDF page while preserving its deck index in the filename', async () => {
        const outputDir = await fs.mkdtemp(path.join(os.tmpdir(), 'alma-pdf-render-page-'));
        tempDirs.push(outputDir);
        const outputs = await presentationRendererInternals.renderPdfToPng({
            pdfData: twoPagePdf(),
            outputDir,
            slideIds: ['cover', 'evidence'],
            pageIndexes: [1],
            width: 800,
            height: 450,
            timeoutMs: 10_000,
        });
        expect(outputs.map(output => path.basename(output))).toEqual(['002-evidence.png']);
    });

    it('stops rasterizing a superseded preview before starting another page', async () => {
        const outputDir = await fs.mkdtemp(path.join(os.tmpdir(), 'alma-pdf-render-cancelled-'));
        tempDirs.push(outputDir);
        const controller = new AbortController();
        controller.abort();
        await expect(
            presentationRendererInternals.renderPdfToPng({
                pdfData: twoPagePdf(),
                outputDir,
                slideIds: ['cover', 'evidence'],
                width: 800,
                height: 450,
                timeoutMs: 10_000,
                signal: controller.signal,
            })
        ).rejects.toMatchObject({ name: 'AbortError' });
    });
});
