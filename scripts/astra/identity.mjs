#!/usr/bin/env node
// Gives this fork an identity of its own, so Astra and Alma can be installed
// on one computer without sharing data, ports or services.
//
// Upstream spells its folders, port and ids out in some 300 places. Editing
// those by hand would be lost at the next merge, so they are rules here:
//
//   node scripts/astra/identity.mjs           rewrite the tree (idempotent)
//   node scripts/astra/identity.mjs --check   list what is not rewritten, exit 1
//
// Run it after every merge from upstream. What the rules leave as Alma's on
// purpose: ALMA_* variables, the `alma` command inside Astra's own agent,
// a project's .alma folder, alma:// links (the phone apps read them), and the
// texts of the interface.

import { execFileSync } from 'node:child_process';
import { readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');

const DIRS = ['electron', 'desktop-native', 'server-go', 'shared', 'bin', 'scripts', 'docker', 'computer-use', 'caltool', 'haptictool', 'simtool', 'native', 'package.json', 'README.md', 'CLAUDE.md'];
// Recorded inputs whose results are stored in a form the rules can't reach.
const CORPORA = [/^server-go\/internal\/jieba\/testdata\//];
const SKIP = [/(^|\/)third_party\//, /^scripts\/astra\//, /^scripts\/contributors\//, /^scripts\/dev-isolated\.sh$/, /^server-go\/PLAN\.md$/, ...CORPORA, /^desktop-native\/(PACKAGING|PARITY|ALIGNMENT-BACKLOG)\.md$/, /^desktop-native\/scripts\/z1-electron-/];

// Commands of the alma CLI that agents outside the app are told to run.
const CLI = 'lead|legion|swarm|board|send|cu|herdr';

/** @type {[RegExp, string][]} */
const RULES = [
    // ~/.config/alma, in code and in text
    [/(['"])\.config\1, *(['"])alma\2/g, "$1.config$1, $2astra-app$2"],
    [/\.config([\\/]+)alma(?![\w-])/g, '.config$1astra-app'],
    // The folder the computer-use helper's socket is in; the same as the data
    // folder on macOS, whose file names ignore case
    [/(['"])Application Support\1, *(['"])Alma\2/g, '$1Application Support$1, $2astra-app$2'],
    [/(Application Support[\\/]+)Alma(?=[\\/])/g, '$1astra-app'],
    // Folders people see: chats without a project, and the iCloud copy
    [/(Documents[\\/]+)Alma\b/g, '$1Astra'],
    [/(['"])Documents\1, *(['"])Alma\2/g, '$1Documents$1, $2Astra$2'],
    [/\b(documents, *)(['"])Alma\2/g, '$1$2Astra$2'],
    [/\bAlmaSync\b/g, 'AstraSync'],
    // The extension kept in pi's and omp's folders, the updater's cache
    [/\balma-live\b/g, 'astra-app-live'],
    [/\balma-updater\b/g, 'astra-app-updater'],
    // Electron's userData: Application Support, Roaming, XDG
    [/(['"])Application Support\1, *(['"])alma\2/g, "$1Application Support$1, $2astra-app$2"],
    [/(Application\\? Support[\\/]+)alma(?![\w-])/g, '$1astra-app'],
    [/(['"])Roaming\1((?:\)\)?)?), *(['"])alma\3/g, "$1Roaming$1$2, $3astra-app$3"],
    [/(Roaming[\\/]+)alma(?![\w-])/g, '$1astra-app'],
    [/((['"])share\2\)), *(['"])alma\3/g, '$1, $3astra-app$3'],
    [/((['"])\.config\2\)), *(['"])alma\3/g, '$1, $3astra-app$3'],
    [/(['"])share\1, *(['"])alma\2/g, '$1share$1, $2astra-app$2'],
    [/(\.local\/share\/)alma(?![\w-])/g, '$1astra-app'],
    // ~/.cache/alma, ~/.local/state/alma
    [/(['"])(\.cache|state)\1, *(['"])alma\3/g, "$1$2$1, $3astra-app$3"],
    [/(\\"\.cache\\", \\")alma(?=\\")/g, '$1astra-app'], // the same, recorded in a JSON string
    [/(\.cache|\.local\/state)\/alma(?![\w-])/g, '$1/astra-app'],
    // ~/.alma (a project's .alma stays)
    [/((?:homedir\(\)|\bhome(?:Dir)?|[hH]ome\(\)|\.Home), *)(['"])\.alma\2/g, '$1$2.astra-app$2'],
    [/((?:~|\$HOME|\$\{HOME\})[\\/]+)\.alma(?![\w-])/g, '$1.astra-app'],
    // ~/alma/{worktrees,chrome-extension}, ~/AlmaProjects
    [/(['"])alma\1, *(['"])(worktrees|chrome-extension)\2/g, '$1astra-app$1, $2$3$2'],
    [/(~[\\/]+)alma([\\/]+(?:worktrees|chrome-extension))/g, '$1astra-app$2'],
    [/([\\/]\.?)alma([\\/]+worktrees)\b/g, '$1astra-app$2'],
    [/\bAlmaProjects\b/g, 'AstraProjects'],
    // Bundle ids, keychain and launchd names, the systemd unit
    [/\bcom\.yetone\.[aA]lma\b/g, 'me.cyberkiller1999.astra.desk'],
    [/\balma-server\.service\b/g, 'astra-app-server.service'],
    // The server's port
    [/\b23001\b/g, '24001'],
    // The command in the user's PATH
    [/(\.local[\\/]+bin[\\/]+)alma(?![\w-])/g, '$1astra-app'],
    [/((['"])\.local\2, *(['"])bin\3, *)(['"])alma\4/g, '$1$4astra-app$4'],
    [/(\/usr\/local\/bin\/)alma(?![\w-])/g, '$1astra-app'],
    [new RegExp(`\\balma (?=(?:${CLI})\\b)`, 'g'), 'astra-app '],
    // The command as a pattern: the policy that asks before a message is sent
    // or a page is clicked must see `astra-app browser click` as it sees `alma …`
    [/\\balma\\s\+/g, '\\b(?:alma|astra-app)\\s+'],
    [/\^alma(\(?)\\s\+/g, '^(?:alma|astra-app)$1\\s+'],
    [/(?<=[ (])\/alma\\s\+/g, '/(?:alma|astra-app)\\s+'],
    // … and as plain text: has a run sent a voice message, does it drive a page
    [/\b(\w+)\.includes\('(?:alma|astra-app) ([a-z ]+)'\)/g, '/\\b(?:alma|astra-app) $2/.test($1)'],
    [/\bstrings\.Contains\((\w+), "(?:alma|astra-app) ([a-z ]+)"\)/g, 'strings.Contains(strings.ReplaceAll($1, "alma ", "astra-app "), "astra-app $2")'],
    [/\bbytes\.Contains\(([\w.]+), \[\]byte\("alma ([a-z ]+)"\)\)/g, 'bytes.Contains(bytes.ReplaceAll($1, []byte("alma "), []byte("astra-app ")), []byte("astra-app $2"))'],
    // The app's own windows and notifications, as patterns
    [/\bcom\\\.yetone\\\.alma\b/g, 'me\\.cyberkiller1999\\.astra\\.desk'],
    [/\^alma\$/g, '^astra$'],
    // The app's own bundle and program, its keychain item, its caches
    [/(?<!(?<!\\)\w| )Alma\.(app|exe|AppDir)\b/g, 'Astra.$1'],
    [/\bMacOS\/Alma\b(?! [A-Z])/g, 'MacOS/Astra'],
    [/\/opt\/alma\/alma(?![\w-])/g, '/opt/astra-app/astra-app'],
    [/\/opt\/alma(?![\w-])/g, '/opt/astra-app'],
    [/([\s'"])opt\/(?:alma|astra-app)\/alma(?![\w-])/g, '$1opt/astra-app/astra-app'],
    [/([\s'"])opt\/alma(?![\w-])/g, '$1opt/astra-app'],
    [/\b(share\/applications|x-scheme-handler)\/alma\b/g, '$1/astra-app'],
    [/\balma-(?=\d[\w.]*(?:-beta\.\d+)?-(?:mac|win|linux)\b)/g, 'astra-app-'],
    [/\bOpenWithAlma\b/g, 'OpenWithAstra'],
    // Windows: the secure-desktop service with its pipe and folder, the firewall rule
    [/\bAlmaScreen\b/g, 'AstraScreen'],
    [/"Alma Screen"/g, '"Astra Screen"'],
    [/\bAlma LAN direct\b/g, 'Astra LAN direct'],
    [/"Open with Alma"/g, '"Open with Astra"'],
    [/\\Alma\.lnk\b/g, '\\Astra.lnk'],
    [/\balma (Safe Storage|Key)\b/g, 'astra-app $1'],
    [/\balma-native(-updater)?(?=["'`:,\s\\])/g, 'astra-app-native$1'],
    [/(['"])alma-(logs|acp-turns|herdr-machines|(?:agy|grok|opencode)-history|presentation-preview-cache|messages|remote|board-files)\1/g, '$1astra-app-$2$1'],
    [/\/alma-(agy|grok|opencode)-history(?=\/)/g, '/astra-app-$1-history'],
    // Skills written into other agents' folders (~/.claude/skills, …)
    [/\balma-(lead|legion|swarm|send-file|managed-skill)\b(?!-mcp)/g, 'astra-app-$1'],
    [/\balma-computer-use\b(?!-mcp)/g, 'astra-app-computer-use'],
];

// Go joins the folder onto a variable; which ones are the app's own folder
// can't be told from the line alone, so the files are named.
const GO_JOIN = /(filepath\.Join\((?:a|d|v|x|dir|appData|base|cfg), )"alma"/g;
const GO_JOIN_FILES = [
    /^desktop-native\/internal\/(app|asdaemon|daemon|sidecar)\/(?!.*_test\.go$).*\.go$/,
    /^server-go\/internal\/(ptcstats|rtkstats|store)\/(?!.*_test\.go$).*\.go$/,
    /^server-go\/internal\/server\/(g28_bash|g293_winbash|g293_winbash_test)\.go$/,
];
const GO_JOIN_KEEP = /filepath\.Join\(dir, "alma"\)$/; // g28_bash.go: the CLI wrapper's file name

// What the command says about itself: "run alma daemon install" typed into a
// terminal would reach the installed Alma. `alma board --help` also looks its
// lines up in the help text by this name, so one spelling must hold throughout.
const CLI_TEXT_FILES = [/^bin\/alma$/, /^(?:shared|desktop-native\/internal\/i18n)\/locales\/[\w-]+\.json$/, /^electron\/(alma-cli-|threadFanoutCli|threadNoticeCli).*\.test\.ts$/];
/** @type {[RegExp, string][]} */
const CLI_TEXT_RULES = [
    [/(?<![\w./:@~-])alma(?! or ~)(?= (?:[a-z<[|(-]|\$\{|\\?["']))/g, 'astra-app'],
    [/^ {39}(?=\S)/gm, ' '.repeat(44)], // the help's second lines, under its shifted column
];

function rewrite(file, text) {
    let out = text;
    for (const [re, to] of RULES) out = out.replace(re, to);
    if (CLI_TEXT_FILES.some(re => re.test(file))) for (const [re, to] of CLI_TEXT_RULES) out = out.replace(re, to);
    if (GO_JOIN_FILES.some(re => re.test(file))) {
        out = out
            .split('\n')
            .map(line => (file.startsWith('server-go/') && GO_JOIN_KEEP.test(line) ? line : line.replace(GO_JOIN, '$1"astra-app"')))
            .join('\n');
    }
    return out;
}

const check = process.argv.includes('--check');
const files = execFileSync('git', ['ls-files', '-z', '--', ...DIRS], { cwd: root, maxBuffer: 1 << 28 })
    .toString()
    .split('\0')
    .filter(f => f && !SKIP.some(re => re.test(f)));

let changed = 0;
for (const file of files) {
    const abs = path.join(root, file);
    let buf;
    try {
        buf = readFileSync(abs);
    } catch {
        continue; // a symlink to a folder, or deleted in the working tree
    }
    if (buf.includes(0)) continue;
    const text = buf.toString('utf8');
    if (!Buffer.from(text, 'utf8').equals(buf)) continue; // not UTF-8
    const out = rewrite(file, text);
    if (out === text) continue;
    changed++;
    if (check) {
        const a = text.split('\n');
        const b = out.split('\n');
        a.forEach((line, i) => line !== b[i] && console.log(`${file}:${i + 1}: ${line.trim().slice(0, 160)}`));
    } else {
        writeFileSync(abs, out);
    }
}
console.log(check ? `${changed} files still carry Alma's identity` : `${changed} files rewritten`);
if (check && changed) process.exit(1);
