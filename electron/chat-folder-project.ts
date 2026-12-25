/**
 * Turn a chat's own folder into a project (POST /api/workspaces/:id/make-project).
 *
 * A chat started without a project works in a hidden folder of its own: a
 * per-chat session workspace (~/Documents/Astra/<day>/<slug>, isSession) or,
 * for older/incognito chats, a hidden temporary one. "Turn into project"
 * keeps that folder as a project: the same row, flags flipped
 * (isSession=false, isTemporary=false, showInList=true), so the chat's
 * threads, id and files stay where they are.
 *
 * When the user picks another folder for the project, the chat's files move
 * there with it (Discord: Lifesign — they stayed behind in the day folder):
 * every entry of the old folder moves into the new one, a folder both have is
 * merged, and a name the new folder already uses gets " 2", " 3"… before its
 * extension. Nothing is overwritten or deleted; what cannot move is reported
 * and stays where it was. An old folder left empty becomes a link to the new
 * one, so a path an earlier reply gave still opens.
 *
 * The Go port (server-go/internal/workspaces/makeproject.go) mirrors this.
 */
import fs from 'fs';
import path from 'path';

export interface ChatFolderMoveResult {
    /** Entries moved (a merged folder counts its moved children). */
    moved: number;
    /** Paths, relative to the old folder with `/`, that stayed behind. */
    left: string[];
}

/** The session scaffold: empty ones are dropped rather than carried over. */
export const SESSION_SCAFFOLD = ['outputs', 'work', 'tmp'];

/** name's extension as the free-name suffix uses it: none for ".env". */
function extOf(name: string): string {
    const i = name.lastIndexOf('.');
    return i > 0 ? name.slice(i) : '';
}

/** dir/name, or dir/"name 2.ext"… when that is taken. */
export function freeName(dir: string, name: string): string {
    let p = path.join(dir, name);
    if (!lexists(p)) return p;
    const ext = extOf(name);
    const base = name.slice(0, name.length - ext.length);
    for (let i = 2; ; i++) {
        p = path.join(dir, `${base} ${i}${ext}`);
        if (!lexists(p)) return p;
    }
}

function lexists(p: string): boolean {
    try {
        fs.lstatSync(p);
        return true;
    } catch {
        return false;
    }
}

function lstatOrNull(p: string): fs.Stats | null {
    try {
        return fs.lstatSync(p);
    } catch {
        return null;
    }
}

function isEmptyDir(p: string): boolean {
    try {
        return fs.readdirSync(p).length === 0;
    } catch {
        return false;
    }
}

/**
 * Moves s to d (d does not exist). A move to another volume copies, then
 * removes the original only once the copy is whole.
 */
function moveEntry(s: string, d: string): boolean {
    try {
        fs.renameSync(s, d);
        return true;
    } catch (e) {
        if ((e as NodeJS.ErrnoException)?.code !== 'EXDEV') return false;
    }
    try {
        fs.cpSync(s, d, { recursive: true, verbatimSymlinks: true, errorOnExist: true, force: false });
    } catch {
        try {
            fs.rmSync(d, { recursive: true, force: true }); // only the partial copy made here
        } catch {
            /* best effort */
        }
        return false;
    }
    try {
        fs.rmSync(s, { recursive: true, force: true });
    } catch {
        /* best effort */
    }
    return true;
}

function mergeInto(src: string, dst: string, rel: string, dropEmpty: Set<string>, out: ChatFolderMoveResult) {
    let names: string[];
    try {
        names = fs.readdirSync(src).sort();
    } catch {
        if (rel) out.left.push(rel);
        return;
    }
    for (const name of names) {
        const s = path.join(src, name);
        const r = rel ? `${rel}/${name}` : name;
        const st = lstatOrNull(s);
        if (!st) continue;
        if (!rel && dropEmpty.has(name) && st.isDirectory() && isEmptyDir(s)) {
            try {
                fs.rmdirSync(s);
            } catch {
                /* best effort */
            }
            continue;
        }
        const d = path.join(dst, name);
        const dt = lstatOrNull(d);
        if (!dt) {
            if (moveEntry(s, d)) out.moved++;
            else out.left.push(r);
            continue;
        }
        if (st.isDirectory() && dt.isDirectory()) {
            mergeInto(s, d, r, dropEmpty, out);
            try {
                fs.rmdirSync(s); // only when it was emptied
            } catch {
                /* best effort */
            }
            continue;
        }
        if (name === '.DS_Store') {
            try {
                fs.unlinkSync(s); // Finder's view state, the new folder has its own
            } catch {
                /* best effort */
            }
            continue;
        }
        if (moveEntry(s, freeName(dst, name))) out.moved++;
        else out.left.push(r);
    }
}

/**
 * Moves everything in src into dst (created when missing), merging folders
 * both have. When src ends up empty it is replaced by a link to dst,
 * unless it sits inside dst.
 * dropEmpty names top-level folders of src that are removed instead of
 * carried over when empty (a session's outputs/work/tmp scaffold).
 */
export function moveChatFolder(src: string, dst: string, dropEmpty: string[] = []): ChatFolderMoveResult {
    const out: ChatFolderMoveResult = { moved: 0, left: [] };
    fs.mkdirSync(dst, { recursive: true });
    if (!lstatOrNull(src)?.isDirectory()) return out;
    mergeInto(src, dst, '', new Set(dropEmpty), out);
    // No link from inside the new folder back to it (a project picked above
    // the day folder): that would be a loop.
    const inside = path.resolve(src).startsWith(path.resolve(dst) + path.sep);
    if (!inside && isEmptyDir(src)) {
        try {
            fs.rmdirSync(src);
            fs.symlinkSync(dst, src);
        } catch {
            /* best effort */
        }
    }
    return out;
}

/** Why dst cannot take src's files, or null when it can. */
export function chatFolderTargetError(src: string, dst: string): string | null {
    const a = path.resolve(src);
    const b = path.resolve(dst);
    if (b.startsWith(a + path.sep)) return "Choose a folder outside the chat's folder";
    const st = lstatOrNull(b);
    if (st && !st.isDirectory()) return 'Choose a folder, not a file';
    return null;
}
