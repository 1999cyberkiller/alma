#!/usr/bin/env node
// Copies the line icons the simple interface uses (Alma/Simple/AstraIcon.swift)
// out of the Astra set into Alma/Resources/AstraIcons.xcassets, which git
// ignores: the set is private, the app's repository is not. Without it the
// app still builds, and draws the SF Symbol each icon falls back to.
//
//   node scripts/sync-astra-icons.mjs <symbols checkout | its icons.json>
//   xcodegen generate
//
// Run it before `xcodegen generate`, and again when AstraIcon.swift changes.

import { existsSync, mkdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const app = resolve(dirname(fileURLToPath(import.meta.url)), '../Alma');
const out = join(app, 'Resources/AstraIcons.xcassets');
const from = process.argv[2];
if (!from || !existsSync(from)) {
    console.error('usage: sync-astra-icons.mjs <symbols checkout | its icons.json>');
    process.exit(2);
}
const source = statSync(from).isDirectory() ? join(from, 'icons.json') : from;
const set = new Map(JSON.parse(readFileSync(source, 'utf8')).icons.map((i) => [i.name, i]));

// `case eyeClosed = "eye-closed"`, one a line.
const swift = readFileSync(join(app, 'Simple/AstraIcon.swift'), 'utf8');
const cases = [...swift.matchAll(/^\s*case (\w+)(?: = "([\w-]+)")?$/gm)].map((m) => m[2] ?? m[1]);
if (cases.length === 0) throw new Error('no icons found in AstraIcon.swift');

const line = (d, extra = 'fill="none"', width = 1.5) =>
    `<path d="${d}" ${extra} stroke="#000" stroke-width="${width}" stroke-linecap="round" stroke-linejoin="round"/>`;
const solid = (d) => line(d, 'fill="#000"');
const svg = (body) => `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24">${body}</svg>\n`;
const parts = (d) => d.split('M').filter(Boolean).map((s) => 'M' + s);

function write(name, body) {
    const dir = join(out, `${name}.imageset`);
    mkdirSync(dir, { recursive: true });
    writeFileSync(join(dir, `${name}.svg`), svg(body));
    writeFileSync(join(dir, 'Contents.json'), JSON.stringify({
        images: [{ filename: `${name}.svg`, idiom: 'universal' }],
        info: { author: 'xcode', version: 1 },
        properties: { 'preserves-vector-representation': true, 'template-rendering-intent': 'template' },
    }, null, 2) + '\n');
}

rmSync(out, { recursive: true, force: true });
mkdirSync(out, { recursive: true });
writeFileSync(join(out, 'Contents.json'), JSON.stringify({ info: { author: 'xcode', version: 1 } }, null, 2) + '\n');

const missing = [];
for (const name of cases) {
    const icon = set.get(name);
    if (icon) write(`astra-${name}`, line(icon.path));
    else missing.push(name);
}

// A selected tab's icon is filled: one or two solid shapes, and between them
// what is cut out, which the app draws in the colour of the pill behind.
const need = (name) => {
    const icon = set.get(name);
    if (!icon) missing.push(name);
    return icon ? parts(icon.path) : null;
};
const message = need('message');
if (message) write('astra-tab-message', message.map(solid).join(''));
const archive = need('archive');
if (archive) {
    write('astra-tab-archive', archive.slice(0, -1).map(solid).join(''));
    write('astra-tab-archive-cut',
        `<path d="M3.4 8.6H20.6" fill="none" stroke="#000" stroke-width="1.3"/>` + line(archive.at(-1)));
}
const terminal = need('square-terminal');
if (terminal) {
    write('astra-tab-square-terminal', solid(terminal[0]));
    write('astra-tab-square-terminal-cut', terminal.slice(1).map((d) => line(d)).join(''));
}
const copy = need('copy');
if (copy) {
    const front = copy.find((d) => /z\s*$/i.test(d));
    const back = copy.find((d) => d !== front);
    write('astra-tab-copy', solid(`${back}Z`));
    write('astra-tab-copy-cut', line(front, 'fill="#000"', 4.6));
    write('astra-tab-copy-front', solid(front));
}

if (missing.length) {
    console.error(`not in the set: ${missing.join(', ')}`);
    process.exit(1);
}
console.log(`${cases.length} icons in ${out}`);
