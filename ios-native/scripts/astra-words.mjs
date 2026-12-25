#!/usr/bin/env node
// Gives the iPhone app's texts the fork's name: the app, the app on the
// computer and the assistant are all Astra.
//
//   node scripts/astra-words.mjs           rewrite the texts (idempotent)
//   node scripts/astra-words.mjs --check   list what still says Alma, exit 1
//
// Run it after every merge from upstream. The keys of the .strings files are
// upstream's English words and stay, so its changes merge; only the values
// change, and English gets an entry for each key that names Alma. Names drawn
// from Swift itself are listed in SWIFT. On a conflict in a line this script
// owns, take upstream's side and run it again.
//
// Left as Alma's: file, type and target names, comments, the ALMA_DEV_*
// screens, and the browser extension, which Chrome lists as "Alma Browser".
// The name of a bot comes from the computer.

import { readFileSync, readdirSync, writeFileSync, mkdirSync, existsSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const NAME = /\bAlma\b/g;

/** Keys whose words are the browser extension's, as Chrome shows it. */
const KEEP = new Set([
    "Press the reload button on Alma's card. After that it updates by itself.",
    "Alma's extension is in it and connects by itself.",
]);

/** Texts that need more than the name: Astra isn't on TestFlight. */
const OWN = {
    "Alma didn't finish opening the last two times, so it opened on the chat list without restoring the last page. Updating Alma in TestFlight usually fixes this.": {
        en: "Astra didn't finish opening the last two times, so it opened on the chat list without restoring the last page. Updating Astra usually fixes this.",
        'zh-Hans': 'Astra 最近两次都没能正常打开，所以这次直接打开对话列表，没有恢复上次的页面。更新 Astra 通常可以解决。',
    },
};

/** [Chinese strings, English strings]; the English file is made if missing. */
const TABLES = [
    ['Alma/Resources/zh-Hans.lproj/Localizable.strings', 'Alma/Resources/en.lproj/Localizable.strings'],
    ['Alma/Resources/zh-Hans.lproj/AppIntents.strings', 'Alma/Resources/en.lproj/AppIntents.strings'],
    ['AlmaWidgets/zh-Hans.lproj/Localizable.strings', 'AlmaWidgets/en.lproj/Localizable.strings'],
];

/** Swift files that draw the name themselves: the literal "Alma" in them. */
const SWIFT = [
    'Alma/Agents/AgentsHomeView.swift',
    'Alma/Artifacts/TerminalScheme.swift',
    'Alma/Chat/BotIMStream.swift',
    'Alma/Chat/MessageRow.swift',
    'Alma/Chat/ShareTargetSheet.swift',
    'Alma/Lead/LeadModel.swift',
    'Alma/Pairing/PairingView.swift',
    'Alma/Personal/MascotView.swift',
    'Alma/Personal/PersonalHomeView.swift',
    'Alma/Settings/SettingsView.swift',
    'Alma/Settings/VoiceInputSettings.swift',
    'Alma/Simple/SimpleDrawer.swift',
    'Alma/Threads/SideSwitch.swift',
    'Alma/Threads/SideTabs.swift',
    'Alma/Threads/ThreadsView.swift',
    'AlmaWidgets/AgentsLiveActivity.swift',
    'AlmaWidgets/QuickChatWidget.swift',
];

/** Sentences in Swift that no .strings file holds, and the tests that read
    the English texts: [file, upstream's words]. */
const PHRASES = [
    ['Alma/App/AlmaIntents.swift', '在电脑上打开 Alma → 设置 → 远程访问，扫描配对二维码。'],
    ['Alma/App/AlmaIntents.swift', 'On your computer, open Alma → Settings → Remote Access and scan the pairing code.'],
    ['Alma/Agents/AgentsModel.swift', 'Update Alma on your computer to send videos.'],
    ['Alma/Lead/LeadModel.swift', "The Alma on this computer doesn't have Lead yet."],
    ['Alma/Personal/RoutinesView.swift', 'Ask Alma to do something on a schedule and it shows up here.'],
    ['Alma/Personal/RoutinesView.swift', 'Alma tells you in the chat when one is done.'],
    ['Alma/Support/Log.swift', '"Alma \\(Bundle.main.versionString)'],
    ['AlmaTests/LeadTests.swift', '"Continued in First · Alma", "已在 First 继续 · Alma"'],
    ['AlmaTests/LeadTests.swift', '"Alma · Needs you · now", "Alma · 等你回复 · 刚刚"'],
    ['AlmaTests/SideSwitchLabelsTests.swift', '["Alma", "herdr", "远程桌面"], short: ["Alma", "herdr", "桌面"]'],
    ['AlmaTests/SideSwitchLabelsTests.swift', '["Alma", "herdr", "Remote Desktop"], short: ["Alma", "herdr", "Desktop"]'],
    ['AlmaUITests/ComposerGlassUITests.swift', '"Message Alma"'],
    ['AlmaUITests/ComposerStaysPutUITests.swift', '"Message Alma"'],
    ['AlmaUITests/DuoHerdrSwitchUITests.swift', 'sideTab("Alma")'],
    ['AlmaUITests/DuoOpenTabsUITests.swift', 'sideTab("Alma")'],
    ['AlmaUITests/DuoOverlaySidebarToolsUITests.swift', 'On your computer, open Alma → Settings → Remote Access.'],
    ['AlmaUITests/ScreenLaptopShotsUITests.swift', 'contains("Update Alma")'],
    ['AlmaUITests/SidebarInsetsUITests.swift', '"Alma, your conversation"'],
    ['AlmaUITests/SidebarLikeShotsUITests.swift', 'tabBars.buttons["Alma"]'],
    ['AlmaUITests/SideTabsUITests.swift', '["Alma", "herdr", lang.remote]'],
    ['AlmaUITests/SideTabsUITests.swift', 'tabBars.buttons["Alma"]'],
    ['AlmaUITests/ThreadsSearchCollapseUITests.swift', 'tabBars.buttons["Alma"]'],
];

const ENTRY = /^"((?:[^"\\]|\\.)*)"(\s*=\s*)"((?:[^"\\]|\\.)*)";/gm;
const HEAD = '/* The name Astra, written by scripts/astra-words.mjs: no edits by hand. */';

const read = file => (existsSync(path.join(root, file)) ? readFileSync(path.join(root, file), 'utf8') : '');
const named = text => text.replace(NAME, 'Astra');
const says = text => text.search(NAME) >= 0;

function values(text, lang) {
    return text.replace(ENTRY, (line, key, eq, value) => {
        if (KEEP.has(key)) return line;
        return `"${key}"${eq}"${OWN[key]?.[lang] ?? named(value)}";`;
    });
}

const out = new Map();
const problems = [];

for (const [zhFile, enFile] of TABLES) {
    const zh = values(read(zhFile), 'zh-Hans');
    out.set(zhFile, zh);

    // English: what upstream wrote, then an entry for each other key that names Alma.
    const kept = values(read(enFile).split(HEAD)[0].trimEnd(), 'en');
    const has = new Set([...kept.matchAll(ENTRY)].map(m => m[1]));
    const added = [...zh.matchAll(ENTRY)]
        .map(m => m[1])
        .filter(key => says(key) && !KEEP.has(key) && !has.has(key))
        .map(key => `"${key}" = "${OWN[key]?.en ?? named(key)}";`);
    const parts = [kept, added.length ? [HEAD, ...new Set(added)].join('\n') : ''].filter(Boolean);
    out.set(enFile, parts.join('\n\n') + '\n');
}

for (const file of SWIFT) out.set(file, read(file).replaceAll('"Alma"', '"Astra"'));
for (const [file, words] of PHRASES) {
    const text = out.get(file) ?? read(file);
    const now = text.replaceAll(words, named(words));
    if (!now.includes(named(words))) problems.push(`${file}: upstream changed "${words}"`);
    out.set(file, now);
}

// A text upstream added in Swift with no .strings entry isn't covered above.
const keys = new Set(TABLES.flatMap(([zh]) => [...out.get(zh).matchAll(ENTRY)].map(m => m[1])));
const NOT_TEXT = /\/|\.swift|X-Alma|Log\./;
const IGNORED = ['Alma/App/RootView.swift:TextField("Alma"', 'Alma/Chat/BrowserGuideCard.swift:Text(verbatim: "Alma")'];
for (const dir of ['Alma', 'AlmaShare', 'AlmaWidgets']) {
    for (const entry of readdirSync(path.join(root, dir), { recursive: true })) {
        const file = `${dir}/${entry}`;
        if (!file.endsWith('.swift') || /\/Dev\w*\.swift$/.test(file)) continue;
        (out.get(file) ?? read(file)).split('\n').forEach((line, i) => {
            if (/^\s*\/\//.test(line) || NOT_TEXT.test(line) || !says(line)) return;
            if (IGNORED.some(x => x.startsWith(`${file}:`) && line.includes(x.slice(file.length + 1)))) return;
            for (const [, text] of line.replace(/\s\/\/.*$/, '').matchAll(/"((?:[^"\\]|\\\((?:[^()]|\([^()]*\))*\)|\\.)*)"/g)) {
                const key = text.replace('\\(\\.$text)', '${text}').replace(/\\\((?:[^()]|\([^()]*\)|\((?:[^()]|\([^()]*\))*\))*\)/g, '%@');
                if (says(key) && !keys.has(key) && !keys.has(key.replaceAll('%@', '%lld'))) problems.push(`${file}:${i + 1}: ${text.slice(0, 140)}`);
            }
        });
    }
}

const check = process.argv.includes('--check');
let changed = 0;
for (const [file, text] of out) {
    if (text === read(file)) continue;
    changed++;
    if (check) console.log(`${file}: still says Alma`);
    else {
        mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
        writeFileSync(path.join(root, file), text);
    }
}
for (const p of problems) console.log(`look at ${p}`);
console.log(check ? `${changed} files to rewrite` : `${changed} files rewritten`);
if (problems.length || (check && changed)) process.exit(1);
