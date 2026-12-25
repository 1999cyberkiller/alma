import { createHash, randomUUID } from 'node:crypto';
import fs from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { inspectPresentationTemplate } from './templateInspector';
import { renderPresentationOffMainThread } from './rendererClient';

const CACHE_VERSION = 2;
const DEFAULT_CACHE_LIMIT = 16;
const DEFAULT_MAX_FILE_BYTES = 250 * 1024 * 1024;
const DEFAULT_MAX_SLIDES = 200;

interface PreviewManifest {
    version: number;
    width: number;
    height: number;
    images: string[];
    slideCount: number;
}

export interface PresentationPreviewResult {
    images: string[];
    slideCount: number;
    width: number;
    height: number;
    cacheHit: boolean;
}

interface PreviewDependencies {
    inspect: typeof inspectPresentationTemplate;
    render: typeof renderPresentationOffMainThread;
}

const defaultDependencies: PreviewDependencies = {
    inspect: inspectPresentationTemplate,
    render: renderPresentationOffMainThread,
};

const inFlight = new Map<string, Promise<PresentationPreviewResult>>();

function safeManifestImages(directory: string, manifest: PreviewManifest): string[] | null {
    if (manifest.version !== CACHE_VERSION || !Array.isArray(manifest.images) || manifest.images.length === 0) return null;
    const names = manifest.images.filter(name => typeof name === 'string' && path.basename(name) === name && name.toLowerCase().endsWith('.png'));
    if (names.length !== manifest.images.length) return null;
    return names.map(name => path.join(directory, name));
}

async function readCachedPreview(directory: string): Promise<Omit<PresentationPreviewResult, 'cacheHit'> | null> {
    try {
        const manifest = JSON.parse(await fs.readFile(path.join(directory, 'manifest.json'), 'utf8')) as PreviewManifest;
        const images = safeManifestImages(directory, manifest);
        if (!images) return null;
        await Promise.all(images.map(image => fs.access(image)));
        await fs.utimes(path.join(directory, 'manifest.json'), new Date(), new Date()).catch(() => undefined);
        if (!Number.isInteger(manifest.slideCount) || manifest.slideCount < images.length) return null;
        return { images, slideCount: manifest.slideCount, width: manifest.width, height: manifest.height };
    } catch {
        return null;
    }
}

async function cacheKey(input: { presentationPath: string; rendererPath: string; width: number; height: number; slideIndex?: number }): Promise<string> {
    const [presentationStat, rendererStat] = await Promise.all([fs.stat(input.presentationPath), fs.stat(input.rendererPath)]);
    if (!presentationStat.isFile()) throw new Error('Presentation preview source is not a file');
    if (presentationStat.size > DEFAULT_MAX_FILE_BYTES) {
        throw new Error(`Presentation is too large to preview safely (${presentationStat.size} bytes; limit ${DEFAULT_MAX_FILE_BYTES})`);
    }
    return createHash('sha256')
        .update(
            JSON.stringify({
                version: CACHE_VERSION,
                path: path.resolve(input.presentationPath),
                size: presentationStat.size,
                mtimeMs: presentationStat.mtimeMs,
                rendererSize: rendererStat.size,
                rendererMtimeMs: rendererStat.mtimeMs,
                width: input.width,
                height: input.height,
                slideIndex: input.slideIndex ?? null,
            })
        )
        .digest('hex');
}

async function pruneCache(cacheRoot: string, keepDirectory: string, limit: number): Promise<void> {
    try {
        const entries = await fs.readdir(cacheRoot, { withFileTypes: true });
        const candidates = await Promise.all(
            entries
                .filter(entry => entry.isDirectory() && !entry.name.startsWith('.') && path.join(cacheRoot, entry.name) !== keepDirectory)
                .map(async entry => {
                    const directory = path.join(cacheRoot, entry.name);
                    const stat = await fs.stat(path.join(directory, 'manifest.json')).catch(() => fs.stat(directory));
                    return { directory, touchedAt: stat.mtimeMs };
                })
        );
        candidates.sort((a, b) => b.touchedAt - a.touchedAt);
        await Promise.all(candidates.slice(Math.max(0, limit - 1)).map(entry => fs.rm(entry.directory, { recursive: true, force: true })));
    } catch {
        // Cache cleanup must never make preview fail.
    }
}

export async function renderPresentationPreview(
    input: {
        presentationPath: string;
        rendererPath: string;
        width?: number;
        height?: number;
        cacheRoot?: string;
        cacheLimit?: number;
        /** Render only this zero-based slide while retaining total deck metadata. */
        slideIndex?: number;
        supersedeKey?: string;
        signal?: AbortSignal;
    },
    dependencies: PreviewDependencies = defaultDependencies
): Promise<PresentationPreviewResult> {
    const width = input.width ?? 1280;
    const height = input.height ?? 720;
    const cacheRoot = input.cacheRoot ?? path.join(os.tmpdir(), 'astra-app-presentation-preview-cache');
    input.signal?.throwIfAborted();
    if (input.slideIndex !== undefined && (!Number.isInteger(input.slideIndex) || input.slideIndex < 0)) {
        throw new Error('Presentation preview slideIndex must be a non-negative integer');
    }
    const key = await cacheKey({ presentationPath: input.presentationPath, rendererPath: input.rendererPath, width, height, slideIndex: input.slideIndex });
    const directory = path.join(cacheRoot, key);
    const cached = await readCachedPreview(directory);
    if (cached) return { ...cached, cacheHit: true };

    const existing = inFlight.get(directory);
    if (existing) return existing;

    const operation = (async (): Promise<PresentationPreviewResult> => {
        await fs.mkdir(cacheRoot, { recursive: true });
        const inspection = await dependencies.inspect(input.presentationPath);
        input.signal?.throwIfAborted();
        if (inspection.slideCount < 1) throw new Error('Presentation contains no slides');
        if (inspection.slideCount > DEFAULT_MAX_SLIDES) {
            throw new Error(`Presentation has too many slides to preview safely (${inspection.slideCount}; limit ${DEFAULT_MAX_SLIDES})`);
        }
        if (input.slideIndex !== undefined && input.slideIndex >= inspection.slideCount) {
            throw new Error(`Presentation preview slideIndex ${input.slideIndex} is outside the ${inspection.slideCount}-slide deck`);
        }
        const pageIndexes = input.slideIndex === undefined ? undefined : [input.slideIndex];
        const expectedRenderedPages = pageIndexes?.length ?? inspection.slideCount;
        const temporary = path.join(cacheRoot, `.${key}-${randomUUID()}`);
        try {
            await fs.mkdir(temporary, { recursive: true });
            const rendered = await dependencies.render({
                rendererPath: input.rendererPath,
                presentationPath: input.presentationPath,
                outputDir: temporary,
                slideIds: Array.from({ length: inspection.slideCount }, (_, index) => `slide-${index + 1}`),
                pageIndexes,
                width,
                height,
                supersedeKey: input.supersedeKey,
                signal: input.signal,
            });
            if (rendered.length !== expectedRenderedPages) {
                throw new Error(`Presentation preview rendered ${rendered.length} page(s), expected ${expectedRenderedPages}`);
            }
            const imageNames = rendered.map(image => path.basename(image));
            const manifest: PreviewManifest = { version: CACHE_VERSION, width, height, images: imageNames, slideCount: inspection.slideCount };
            await fs.writeFile(path.join(temporary, 'manifest.json'), `${JSON.stringify(manifest)}\n`, 'utf8');
            await fs.rm(directory, { recursive: true, force: true });
            await fs.rename(temporary, directory);
            const result = { images: imageNames.map(name => path.join(directory, name)), slideCount: inspection.slideCount, width, height, cacheHit: false };
            void pruneCache(cacheRoot, directory, input.cacheLimit ?? DEFAULT_CACHE_LIMIT);
            return result;
        } finally {
            await fs.rm(temporary, { recursive: true, force: true }).catch(() => undefined);
        }
    })();
    inFlight.set(directory, operation);
    try {
        return await operation;
    } finally {
        if (inFlight.get(directory) === operation) inFlight.delete(directory);
    }
}

export const presentationPreviewInternals = { safeManifestImages };
