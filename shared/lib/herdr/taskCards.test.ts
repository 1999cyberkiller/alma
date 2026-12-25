import { describe, expect, it } from 'vitest';
import { herdrChatsInMessage, parseHerdrChats } from './taskCards';

describe('herdr chat cards', () => {
    it('reads the line astra-app herdr prints', () => {
        expect(parseHerdrChats('✅ Herdr chat started: w2:p31 [claude] in "alma"\nFolder: ~/alma')).toEqual([
            { paneId: 'w2:p31', agent: 'claude', workspace: 'alma', reused: false },
        ]);
        expect(parseHerdrChats('Herdr chat continued: hc:sp1:3 [codex] in "my blog"')[0]).toMatchObject({
            paneId: 'hc:sp1:3',
            reused: true,
            workspace: 'my blog',
        });
        expect(parseHerdrChats('nothing here')).toEqual([]);
    });

    it('finds each chat once across the turn, in Bash output of any shape', () => {
        const message = {
            parts: [
                { type: 'text', text: 'Herdr chat started: w9:p9 [claude] in "not a tool"' },
                { type: 'tool-Bash', output: { stdout: '✅ Herdr chat started: w2:p31 [claude] in "alma"' } },
                { type: 'tool-Bash', output: '✅ Herdr chat started: w2:p31 [claude] in "alma"' },
                { type: 'tool-Bash', output: [{ type: 'text', text: '✅ Herdr chat continued: w1:p2 [pi] in "Eragon_s"' }] },
            ],
        };
        expect(herdrChatsInMessage(message as never).map(c => c.paneId)).toEqual(['w2:p31', 'w1:p2']);
    });
    // `astra-app herdr new` prints the line first and last; a caller's pipe or a
    // truncated tool result may keep only one end of the output.
    const full = [
        '✅ Herdr chat started: w2:p22 [claude] in "alma"',
        'Folder: ~/workspace/projects/alma',
        "The agent is working on it there. When it stops, you'll be told what it said: whether it finished or is waiting on an answer.",
        '✅ Herdr chat started: w2:p22 [claude] in "alma"',
    ].join('\n');
    const card = { paneId: 'w2:p22', agent: 'claude', workspace: 'alma', reused: false };

    it('finds the card when only the tail of the output survived (`| tail -2`)', () => {
        const tail = full.split('\n').slice(-2).join('\n');
        expect(tail).not.toContain('Folder:');
        expect(parseHerdrChats(tail)).toEqual([card]);
        // …or only the head, and the whole output gives one card, not two.
        expect(parseHerdrChats(full.split('\n')[0])).toEqual([card]);
        expect(parseHerdrChats(full)).toEqual([card]);
        expect(herdrChatsInMessage({ parts: [{ type: 'tool-Bash', output: { stdout: tail } }] } as never)).toEqual([card]);
    });

    it('reads the line behind a prefix and through colour codes', () => {
        expect(parseHerdrChats('✅ Herdr chat continued: w1:p2 [codex] in "my blog"')).toEqual([
            { paneId: 'w1:p2', agent: 'codex', workspace: 'my blog', reused: true },
        ]);
        expect(parseHerdrChats('$ \u001b[32m✅ Herdr chat started:\u001b[0m \u001b[1mw2:p22\u001b[22m [claude] in "alma"\u001b[0m')).toEqual([card]);
    });

    // `astra-app herdr card --pane P`: the card of a chat that is busy (send refuses
    // it), so the user can still tap through to it. No verb; the tab after it.
    it('reads the card-only line of a chat that may be busy', () => {
        const shown = { paneId: 'w2:p7J', agent: 'claude', workspace: 'alma', reused: true, shown: true };
        expect(parseHerdrChats('✅ Herdr chat: w2:p7J [claude] in "alma" — Fix login timeout\nStatus: working')).toEqual([shown]);
        expect(parseHerdrChats('✅ Herdr chat: w2:p7J [claude] in "alma"')).toEqual([shown]);
        expect(parseHerdrChats('\u001b[32m✅ Herdr chat:\u001b[0m w2:p7J [claude] in "alma"')).toEqual([shown]);
        // On another computer: the ` on "<name>" (<id>)` the CLI adds still leaves the card.
        expect(parseHerdrChats('✅ Herdr chat: w1:p3 [codex] in "game" on "Home PC" (0123456789abcdef) — Bake')[0]).toMatchObject({ paneId: 'w1:p3', shown: true });
        // Not every "Herdr chat" is a card.
        expect(parseHerdrChats('Herdr chat · alma · 2m ago — fix it')).toEqual([]);
        // new/send lines stay as they were: not shown.
        expect(parseHerdrChats('✅ Herdr chat continued: w1:p2 [codex] in "my blog"')[0].shown).toBeUndefined();
    });

    it('turns the card command\'s whole output into one card', () => {
        const out = [
            '✅ Herdr chat: w2:p7J [claude] in "alma" — Fix login timeout',
            'Status: working — Editing auth.ts',
            'Folder: ~/workspace/projects/alma',
            'Alma shows this as a card that opens the chat. Nothing was sent to it.',
            '✅ Herdr chat: w2:p7J [claude] in "alma" — Fix login timeout',
        ].join('\n');
        expect(herdrChatsInMessage({ parts: [{ type: 'tool-Bash', output: { stdout: out } }] } as never)).toEqual([
            { paneId: 'w2:p7J', agent: 'claude', workspace: 'alma', reused: true, shown: true },
        ]);
    });
});
