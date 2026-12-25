import { afterEach, describe, expect, it, vi } from 'vitest';
import * as fs from 'fs';
import * as path from 'path';
import { markdownToRichMessage, markdownToRichMessages, shouldSendAsRichMessage } from './telegram-rich-message';

// Mock telegram-wire so TelegramBot unit tests capture Bot API requests without hitting network.
const mockFetch = vi.fn();
vi.mock('./telegram-wire', () => ({
    telegramFetch: (...args: unknown[]) => mockFetch(...args),
    goTelegramEnabled: () => false,
    postGoTelegramBrain: vi.fn(async () => null),
    startGoPoll: vi.fn(async () => false),
    stopGoPoll: vi.fn(async () => {}),
}));

import { TelegramBot } from './telegram-bot';

describe('telegram rich message converter (Bot API 10.1)', () => {
    it('returns false for plain text and false-positive symbols', () => {
        const plainCases = [
            '',
            '   ',
            'Hello world',
            '你好，今天怎么样？',
            '第一行\n第二行',
            '第一段\n\n第二段',
            'foo_bar_baz and my__dunder__name',
            '2 * 3 * 4 = 24',
            'a == b || c == d',
            'price is $5 to $10',
            'score >= 10 and >_<',
            '#hashtag and -100 and 1.5',
            '*unclosed and **also unclosed and `tick',
            'relative [file](/etc/hosts) stays plain',
        ];
        for (const tc of plainCases) {
            expect(shouldSendAsRichMessage(tc), `expected plain: ${JSON.stringify(tc)}`).toBe(false);
        }
    });

    it('returns true for tables, headings, code blocks, lists, quotes, dividers, math, and inline styles', () => {
        const richCases = [
            '**bold**',
            '__bold__',
            '*italic*',
            '_italic_',
            '~~deleted~~',
            '`inline_code()`',
            '[Telegram](https://core.telegram.org)',
            '||spoiler||',
            '==highlight==',
            '# Heading 1',
            '## 小节标题',
            '```go\nfmt.Println("hi")\n```',
            '- item 1\n- item 2',
            '1. step one\n2. step two',
            '- [ ] todo\n- [x] done',
            '> quoted line',
            '---',
            '$$E = mc^2$$',
            '| Col A | Col B |\n| :--- | ---: |\n| 1 | 2 |',
        ];
        for (const tc of richCases) {
            expect(shouldSendAsRichMessage(tc), `expected rich: ${JSON.stringify(tc)}`).toBe(true);
        }
    });

    it('converts Markdown tables with headers, alignments, CJK, inline formatting, empty cells, and escapes', () => {
        const md = [
            '下面是对比结果：',
            '',
            '| 项目 | **价格** | 状态 | 备注 |',
            '| :--- | ---: | :---: | --- |',
            '| 苹果 | ¥12 | *在售* | `a | b` & [详情](https://example.com) |',
            '| 香蕉 | | ~~缺货~~ | 第一行<br>第二行 \\| 备用 |',
            '',
            '| 单列 |',
            '| --- |',
            '| OK |',
        ].join('\n');

        const rm = markdownToRichMessage(md);
        expect(rm).not.toBeNull();
        expect(rm!.blocks).toHaveLength(3);
        expect(rm!.blocks[0]).toEqual({ type: 'paragraph', text: '下面是对比结果：' });

        const tbl = rm!.blocks[1];
        expect(tbl.type).toBe('table');
        if (tbl.type !== 'table') throw new Error('expected table');
        expect(tbl.is_bordered).toBe(true);
        expect(tbl.is_striped).toBe(true);
        expect(tbl.cells).toHaveLength(3);

        // Header row: is_header=true, exact alignments, valign="top", inline bold
        expect(tbl.cells[0]).toEqual([
            { text: '项目', is_header: true, align: 'left', valign: 'top' },
            { text: { type: 'bold', text: '价格' }, is_header: true, align: 'right', valign: 'top' },
            { text: '状态', is_header: true, align: 'center', valign: 'top' },
            { text: '备注', is_header: true, align: 'left', valign: 'top' },
        ]);

        // Body row 1: no is_header, pipe inside code span preserved, link parsed
        expect(tbl.cells[1]).toEqual([
            { text: '苹果', align: 'left', valign: 'top' },
            { text: '¥12', align: 'right', valign: 'top' },
            { text: { type: 'italic', text: '在售' }, align: 'center', valign: 'top' },
            {
                text: [{ type: 'code', text: 'a | b' }, ' & ', { type: 'url', text: '详情', url: 'https://example.com' }],
                align: 'left',
                valign: 'top',
            },
        ]);

        // Body row 2: empty cell visible with text:"", <br> -> \n, escaped \| -> |
        expect(tbl.cells[2]).toEqual([
            { text: '香蕉', align: 'left', valign: 'top' },
            { text: '', align: 'right', valign: 'top' },
            { text: { type: 'strikethrough', text: '缺货' }, align: 'center', valign: 'top' },
            { text: '第一行\n第二行 | 备用', align: 'left', valign: 'top' },
        ]);

        expect(rm!.blocks[2].type).toBe('table');
    });

    it('matches Go byte-for-byte on the canonical multi-block fixture', () => {
        const md = [
            '## Weekly Report',
            '',
            'See **bold**, *italic*, ~~old~~, `code`, and [Alma](https://alma.now).',
            '',
            '| Name | Score |',
            '|:-----|------:|',
            '| **Alice** | 98 |',
            '| Bob | 85 |',
            '',
            '```go',
            'fmt.Println("hi")',
            '```',
            '',
            '- [ ] Todo',
            '- [x] Done',
            '  - Nested',
            '',
            '1. First',
            '2. Second',
            '',
            '> Wise words',
            '',
            '---',
            '',
            '$$E = mc^2$$',
        ].join('\n');

        const want =
            '{"blocks":[' +
            '{"type":"heading","text":"Weekly Report","size":2},' +
            '{"type":"paragraph","text":["See ",{"type":"bold","text":"bold"},", ",{"type":"italic","text":"italic"},", ",{"type":"strikethrough","text":"old"},", ",{"type":"code","text":"code"},", and ",{"type":"url","text":"Alma","url":"https://alma.now"},"."]},' +
            '{"type":"table","cells":[[' +
            '{"text":"Name","is_header":true,"align":"left","valign":"top"},' +
            '{"text":"Score","is_header":true,"align":"right","valign":"top"}],[' +
            '{"text":{"type":"bold","text":"Alice"},"align":"left","valign":"top"},' +
            '{"text":"98","align":"right","valign":"top"}],[' +
            '{"text":"Bob","align":"left","valign":"top"},' +
            '{"text":"85","align":"right","valign":"top"}]],"is_bordered":true,"is_striped":true},' +
            '{"type":"pre","text":"fmt.Println(\\"hi\\")","language":"go"},' +
            '{"type":"list","items":[' +
            '{"blocks":[{"type":"paragraph","text":"Todo"}],"has_checkbox":true},' +
            '{"blocks":[{"type":"paragraph","text":"Done"},{"type":"list","items":[{"blocks":[{"type":"paragraph","text":"Nested"}]}]}],"has_checkbox":true,"is_checked":true}]},' +
            '{"type":"list","items":[' +
            '{"blocks":[{"type":"paragraph","text":"First"}],"value":1,"type":"1"},' +
            '{"blocks":[{"type":"paragraph","text":"Second"}],"value":2,"type":"1"}]},' +
            '{"type":"blockquote","blocks":[{"type":"paragraph","text":"Wise words"}]},' +
            '{"type":"divider"},' +
            '{"type":"mathematical_expression","expression":"E = mc^2"}' +
            ']}';

        expect(JSON.stringify(markdownToRichMessage(md))).toBe(want);
    });

    it('handles wide tables (>20 cols) and splits tall tables (>450 rows) safely', () => {
        const cols = Array.from({ length: 22 }, () => 'H');
        const seps = Array.from({ length: 22 }, () => '---');
        const vals = Array.from({ length: 22 }, () => 'V');
        const wideMD = `| ${cols.join(' | ')} |\n| ${seps.join(' | ')} |\n| ${vals.join(' | ')} |`;
        const wideMsg = markdownToRichMessage(wideMD);
        expect(wideMsg?.blocks).toHaveLength(1);
        expect(wideMsg?.blocks[0].type).toBe('pre');

        const rows = Array.from({ length: 500 }, () => '| r | v |');
        const tallMD = `| ID | Val |\n| --- | --- |\n${rows.join('\n')}`;
        const splitMsgs = markdownToRichMessages(tallMD);
        expect(splitMsgs.length).toBeGreaterThanOrEqual(2);
        for (const msg of splitMsgs) {
            expect(msg.blocks).toHaveLength(1);
            const blk = msg.blocks[0];
            expect(blk.type).toBe('table');
            if (blk.type === 'table') {
                expect(blk.cells[0].every(c => c.is_header === true)).toBe(true);
                expect(1 + blk.cells.length).toBeLessThanOrEqual(450);
            }
        }
    });
});

describe('TelegramBot outbound sendRichMessage & fallback', () => {
    afterEach(() => {
        mockFetch.mockReset();
        vi.restoreAllMocks();
    });

    function makeBot(): TelegramBot {
        const bot = new TelegramBot('test-token', {
            onMessage: vi.fn(),
            onCommand: vi.fn(),
        });
        // Avoid writing to real ~/.config/astra-app files during unit tests.
        vi.spyOn(bot as unknown as { appendToChatLog: () => Promise<void> }, 'appendToChatLog').mockResolvedValue(undefined);
        vi.spyOn(bot as unknown as { saveState: () => void }, 'saveState').mockImplementation(() => {});
        return bot;
    }

    it('sends Markdown tables via sendRichMessage, logs readable text, and preserves reply_parameters & message_thread_id', async () => {
        mockFetch.mockResolvedValueOnce({
            json: async () => ({ ok: true, result: { message_id: 501 } }),
        });
        const bot = makeBot();
        const chatLogSpy = vi.spyOn(bot as unknown as { appendToChatLog: (...a: unknown[]) => Promise<void> }, 'appendToChatLog');
        const tableMD = '| 名称 | 数量 |\n| :--- | ---: |\n| 苹果 | 3 |';
        const msgId = await bot.sendMessage(12345, tableMD, undefined, 42, 7);

        expect(msgId).toBe(501);
        expect(mockFetch).toHaveBeenCalledTimes(1);
        const [url, init] = mockFetch.mock.calls[0] as [string, { body: string }];
        expect(url).toBe('https://api.telegram.org/bottest-token/sendRichMessage');
        const payload = JSON.parse(init.body);
        expect(payload.chat_id).toBe(12345);
        expect(payload.reply_parameters).toEqual({ message_id: 42 });
        expect(payload.message_thread_id).toBe(7);
        expect(payload.rich_message.blocks[0].type).toBe('table');
        expect(payload.rich_message.blocks[0].is_bordered).toBe(true);
        expect(chatLogSpy).toHaveBeenCalledWith(12345, 'Alma', tableMD, true, expect.any(Number), 501);
    });

    it('supports explicit sendRichMessage and extracts readable plain text for chat log', async () => {
        mockFetch.mockResolvedValueOnce({
            json: async () => ({ ok: true, result: { message_id: 505 } }),
        });
        const bot = makeBot();
        const chatLogSpy = vi.spyOn(bot as unknown as { appendToChatLog: (...a: unknown[]) => Promise<void> }, 'appendToChatLog');
        const rich = markdownToRichMessage('| A | B |\n|---|---|\n| 1 | 2 |')!;
        const msgId = await bot.sendRichMessage(12345, rich, 99, 5);
        expect(msgId).toBe(505);
        expect((mockFetch.mock.calls[0] as [string])[0]).toBe('https://api.telegram.org/bottest-token/sendRichMessage');
        expect(chatLogSpy).toHaveBeenCalledWith(12345, 'Alma', 'A | B\n1 | 2', true, expect.any(Number), 505);
    });

    it('honors explicit parseMode by calling sendMessage directly', async () => {
        mockFetch.mockResolvedValueOnce({
            json: async () => ({ ok: true, result: { message_id: 509 } }),
        });
        const bot = makeBot();
        const msgId = await bot.sendMessage(12345, '<b>hi</b> **not rich**', 'HTML');
        expect(msgId).toBe(509);
        expect((mockFetch.mock.calls[0] as [string])[0]).toBe('https://api.telegram.org/bottest-token/sendMessage');
        const payload = JSON.parse((mockFetch.mock.calls[0] as [string, { body: string }])[1].body);
        expect(payload.parse_mode).toBe('HTML');
    });

    it('falls back to plain sendMessage when sendRichMessage returns ok:false', async () => {
        const warnSpy = vi.spyOn(console, 'warn').mockImplementation(() => {});
        mockFetch
            .mockResolvedValueOnce({
                json: async () => ({ ok: false, description: 'Bad Request: rich message unsupported' }),
            })
            .mockResolvedValueOnce({
                json: async () => ({ ok: true, result: { message_id: 602 } }),
            });

        const bot = makeBot();
        const tableMD = '| A | B |\n|---|---|\n| 1 | 2 |';
        const msgId = await bot.sendMessage(12345, tableMD, undefined, 11, 3);

        expect(msgId).toBe(602);
        expect(mockFetch).toHaveBeenCalledTimes(2);
        expect((mockFetch.mock.calls[0] as [string])[0]).toContain('/sendRichMessage');
        expect((mockFetch.mock.calls[1] as [string])[0]).toContain('/sendMessage');
        const fbBody = JSON.parse((mockFetch.mock.calls[1] as [string, { body: string }])[1].body);
        expect(fbBody).toEqual({
            chat_id: 12345,
            text: tableMD,
            reply_parameters: { message_id: 11 },
            message_thread_id: 3,
        });
        expect(warnSpy).toHaveBeenCalled();
    });

    it('falls back to plain sendMessage when sendRichMessage throws', async () => {
        vi.spyOn(console, 'warn').mockImplementation(() => {});
        mockFetch
            .mockRejectedValueOnce(new Error('network error'))
            .mockResolvedValueOnce({
                json: async () => ({ ok: true, result: { message_id: 603 } }),
            });

        const bot = makeBot();
        const msgId = await bot.sendMessage(12345, '**hello**');
        expect(msgId).toBe(603);
        expect(mockFetch).toHaveBeenCalledTimes(2);
        expect((mockFetch.mock.calls[0] as [string])[0]).toContain('/sendRichMessage');
        expect((mockFetch.mock.calls[1] as [string])[0]).toContain('/sendMessage');
    });

    it('sends plain text directly via sendMessage without calling sendRichMessage', async () => {
        mockFetch.mockResolvedValueOnce({
            json: async () => ({ ok: true, result: { message_id: 701 } }),
        });

        const bot = makeBot();
        const msgId = await bot.sendMessage(12345, '普通聊天消息 foo_bar_baz');
        expect(msgId).toBe(701);
        expect(mockFetch).toHaveBeenCalledTimes(1);
        expect((mockFetch.mock.calls[0] as [string])[0]).toContain('/sendMessage');
    });

    it('preserves reply_markup for sendMessageWithInlineKeyboard on rich send and fallback', async () => {
        vi.spyOn(console, 'warn').mockImplementation(() => {});
        const kb = [[{ text: 'OK', callback_data: 'ok' }]];
        const bot = makeBot();

        mockFetch.mockResolvedValueOnce({
            json: async () => ({ ok: true, result: { message_id: 801 } }),
        });
        expect(await bot.sendMessageWithInlineKeyboard(12345, '**Pick** one', kb)).toBe(801);
        expect((mockFetch.mock.calls[0] as [string])[0]).toContain('/sendRichMessage');
        expect(JSON.parse((mockFetch.mock.calls[0] as [string, { body: string }])[1].body).reply_markup).toEqual({ inline_keyboard: kb });

        mockFetch
            .mockResolvedValueOnce({ json: async () => ({ ok: false, description: 'rejected' }) })
            .mockResolvedValueOnce({ json: async () => ({ ok: true, result: { message_id: 802 } }) });
        expect(await bot.sendMessageWithInlineKeyboard(12345, '**Pick** one', kb)).toBe(802);
        expect((mockFetch.mock.calls[2] as [string])[0]).toContain('/sendMessage');
        expect(JSON.parse((mockFetch.mock.calls[2] as [string, { body: string }])[1].body).reply_markup).toEqual({ inline_keyboard: kb });
    });

    it('updated message-bridge prompt allows Rich Messages and Markdown tables', () => {
        const bridgeSrc = fs.readFileSync(path.join(__dirname, 'message-bridge.ts'), 'utf-8');
        expect(bridgeSrc).not.toContain('DO NOT use Markdown');
        expect(bridgeSrc).not.toContain('Telegram does NOT render Markdown');
        expect(bridgeSrc).toContain('TEXT FORMATTING: Telegram supports native Rich Messages via standard Markdown');
        expect(bridgeSrc).toContain('Markdown tables');
    });
});
