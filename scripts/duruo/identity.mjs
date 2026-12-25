#!/usr/bin/env node
// Gives this fork an identity of its own, so Duruo and Alma can be installed
// on one computer without sharing data, ports or services.
//
// Upstream spells its folders, port and ids out in some 300 places. Editing
// those by hand would be lost at the next merge, so they are rules here:
//
//   node scripts/duruo/identity.mjs           rewrite the tree (idempotent)
//   node scripts/duruo/identity.mjs --check   list what is not rewritten, exit 1
//
// Run it after every merge from upstream. What the rules leave as Alma's on
// purpose: ALMA_* variables, the `alma` command inside Duruo's own agent,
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
const SKIP = [/(^|\/)third_party\//, /^scripts\/duruo\//, /^scripts\/contributors\//, /^scripts\/dev-isolated\.sh$/, /^server-go\/PLAN\.md$/, ...CORPORA, /^desktop-native\/(PACKAGING|PARITY|ALIGNMENT-BACKLOG)\.md$/, /^desktop-native\/scripts\/z1-electron-/];

// Commands of the alma CLI that agents outside the app are told to run.
const CLI = 'lead|legion|swarm|board|send|cu|herdr';

/** @type {[RegExp, string][]} */
const RULES = [
    // ~/.config/alma, in code and in text
    [/(['"])\.config\1, *(['"])alma\2/g, "$1.config$1, $2duruo$2"],
    [/\.config([\\/]+)alma(?![\w-])/g, '.config$1duruo'],
    // Electron's userData: Application Support, Roaming, XDG
    [/(['"])Application Support\1, *(['"])alma\2/g, "$1Application Support$1, $2duruo$2"],
    [/(Application\\? Support[\\/]+)alma(?![\w-])/g, '$1duruo'],
    [/(['"])Roaming\1((?:\)\)?)?), *(['"])alma\3/g, "$1Roaming$1$2, $3duruo$3"],
    [/(Roaming[\\/]+)alma(?![\w-])/g, '$1duruo'],
    [/((['"])share\2\)), *(['"])alma\3/g, '$1, $3duruo$3'],
    [/((['"])\.config\2\)), *(['"])alma\3/g, '$1, $3duruo$3'],
    [/(['"])share\1, *(['"])alma\2/g, '$1share$1, $2duruo$2'],
    [/(\.local\/share\/)alma(?![\w-])/g, '$1duruo'],
    // ~/.cache/alma, ~/.local/state/alma
    [/(['"])(\.cache|state)\1, *(['"])alma\3/g, "$1$2$1, $3duruo$3"],
    [/(\.cache|\.local\/state)\/alma(?![\w-])/g, '$1/duruo'],
    // ~/.alma (a project's .alma stays)
    [/((?:homedir\(\)|\bhome(?:Dir)?|[hH]ome\(\)|\.Home), *)(['"])\.alma\2/g, '$1$2.duruo$2'],
    [/((?:~|\$HOME|\$\{HOME\})[\\/]+)\.alma(?![\w-])/g, '$1.duruo'],
    // ~/alma/{worktrees,chrome-extension}, ~/AlmaProjects
    [/(['"])alma\1, *(['"])(worktrees|chrome-extension)\2/g, '$1duruo$1, $2$3$2'],
    [/(~[\\/]+)alma([\\/]+(?:worktrees|chrome-extension))/g, '$1duruo$2'],
    [/([\\/]\.?)alma([\\/]+worktrees)\b/g, '$1duruo$2'],
    [/\bAlmaProjects\b/g, 'DuruoProjects'],
    // Bundle ids, keychain and launchd names, the systemd unit
    [/\bcom\.yetone\.[aA]lma\b/g, 'app.duruo.desktop'],
    [/\balma-server\.service\b/g, 'duruo-server.service'],
    // The server's port
    [/\b23001\b/g, '24001'],
    // The command in the user's PATH
    [/(\.local[\\/]+bin[\\/]+)alma(?![\w-])/g, '$1duruo'],
    [/((['"])\.local\2, *(['"])bin\3, *)(['"])alma\4/g, '$1$4duruo$4'],
    [/(\/usr\/local\/bin\/)alma(?![\w-])/g, '$1duruo'],
    [new RegExp(`\\balma (?=(?:${CLI})\\b)`, 'g'), 'duruo '],
    // The command as a pattern: the policy that asks before a message is sent
    // or a page is clicked must see `duruo browser click` as it sees `alma …`
    [/\\balma\\s\+/g, '\\b(?:alma|duruo)\\s+'],
    [/\^alma(\(?)\\s\+/g, '^(?:alma|duruo)$1\\s+'],
    // The app's own windows and notifications, as patterns
    [/\bcom\\\.yetone\\\.alma\b/g, 'app\\.duruo\\.desktop'],
    [/\^alma\$/g, '^duruo$'],
    // The app's own bundle and program, its keychain item, its caches
    [/(?<!(?<!\\)\w| )Alma\.(app|exe|AppDir)\b/g, 'Duruo.$1'],
    [/\bMacOS\/Alma\b(?! [A-Z])/g, 'MacOS/Duruo'],
    [/\/opt\/alma\/alma(?![\w-])/g, '/opt/duruo/duruo'],
    [/\/opt\/alma(?![\w-])/g, '/opt/duruo'],
    [/([\s'"])opt\/(?:alma|duruo)\/alma(?![\w-])/g, '$1opt/duruo/duruo'],
    [/([\s'"])opt\/alma(?![\w-])/g, '$1opt/duruo'],
    [/\b(share\/applications|x-scheme-handler)\/alma\b/g, '$1/duruo'],
    [/\balma-(?=\d[\w.]*(?:-beta\.\d+)?-(?:mac|win|linux)\b)/g, 'duruo-'],
    [/\bOpenWithAlma\b/g, 'OpenWithDuruo'],
    // Windows: the secure-desktop service with its pipe and folder, the firewall rule
    [/\bAlmaScreen\b/g, 'DuruoScreen'],
    [/"Alma Screen"/g, '"Duruo Screen"'],
    [/\bAlma LAN direct\b/g, 'Duruo LAN direct'],
    [/"Open with Alma"/g, '"Open with Duruo"'],
    [/\\Alma\.lnk\b/g, '\\Duruo.lnk'],
    [/\balma (Safe Storage|Key)\b/g, 'duruo $1'],
    [/\balma-native(-updater)?(?=["'`:,\s\\])/g, 'duruo-native$1'],
    [/(['"])alma-(logs|acp-turns|herdr-machines|(?:agy|grok|opencode)-history|presentation-preview-cache|messages|remote|board-files)\1/g, '$1duruo-$2$1'],
    // Skills written into other agents' folders (~/.claude/skills, …)
    [/\balma-(lead|legion|swarm|send-file|managed-skill)\b(?!-mcp)/g, 'duruo-$1'],
    [/\balma-computer-use\b(?!-mcp)/g, 'duruo-computer-use'],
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

function rewrite(file, text) {
    let out = text;
    for (const [re, to] of RULES) out = out.replace(re, to);
    if (GO_JOIN_FILES.some(re => re.test(file))) {
        out = out
            .split('\n')
            .map(line => (file.startsWith('server-go/') && GO_JOIN_KEEP.test(line) ? line : line.replace(GO_JOIN, '$1"duruo"')))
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
