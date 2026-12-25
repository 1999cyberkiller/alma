/**
 * A title for the turn an agent just finished or stopped in, for the phone's
 * notification.
 *
 * Claude Code, pi and Codex name a session once, from its first message, and
 * keep that name as the terminal title however far the session has moved
 * on. A notification is about the latest turn, so it is named from that
 * turn: the user's last message and what the agent said back, summarized by
 * the tool model. Each turn is summarized once; a second alert in the same
 * turn (finished, then a question) reuses the name.
 */

import fs from 'fs';
import path from 'path';
import type { HerdrChatItem } from './transcript';
import { unquoteTitle } from '../title-quotes';

/** Turns the text of one turn into a short title, or null when it can't. */
export type TurnSummarizer = (turn: string) => Promise<string | null>;

/** How long a notification waits for its title before going out with the terminal's. */
export const TURN_TITLE_TIMEOUT_MS = 6_000;
const USER_CHARS = 1_200;
const REPLY_CHARS = 800;
/** Titles kept, in memory and in the file: enough for every pane of a busy desk. */
const CACHE_SIZE = 500;
/** How many turns are summarized at once; the rest wait their turn. */
export const TURN_TITLE_CONCURRENCY = 2;
const SAVE_DELAY_MS = 1_000;

export interface LatestTurn {
    /** The user message that began the turn: the cache key. */
    id: string;
    text: string;
    /** What the user asked in it, as they wrote it. */
    asked: string;
}

/**
 * Messages Alma itself types into a herdr chat for lead mode (lead/hook.ts's
 * on/off note, lead/core.ts's thread reports). They come in as the user's,
 * but they are not what the conversation is about: a tab named after them
 * read "Lead mode is off for this conversation: you can do t…" once lead
 * mode was switched off (Discord: Lifesign).
 */
export function isAlmaNote(text: string | null | undefined): boolean {
    const t = text?.trimStart() ?? '';
    return t.startsWith('<lead-report>') || /^Lead mode is (on|off) for this conversation\b/.test(t);
}

/** `items` without Alma's own notes and what the agent said back to them. */
function withoutAlmaNotes(items: HerdrChatItem[]): HerdrChatItem[] {
    const out: HerdrChatItem[] = [];
    let skipping = false;
    for (const it of items) {
        if (it.kind === 'user' && it.text?.trim()) skipping = isAlmaNote(it.text);
        if (!skipping) out.push(it);
    }
    return out;
}

const UPLOAD_MEDIA_EXT = '(?:png|jpe?g|gif|webp|heic|heif|bmp|mp4|mov|webm|mp3|wav|m4a|ogg)';
const UPLOAD_SEG = '(?:uploads[/\\\\]|pi-clipboard-)';
const UPLOAD_HINT = /(?:uploads[/\\]|pi-clipboard-|\[image(?:\s*#\d+)?\])/i;
const UPLOAD_PATH_DQ = new RegExp(`"(?:/|[a-zA-Z]:\\\\)[^"\\n]*${UPLOAD_SEG}[^"\\n]*\\.${UPLOAD_MEDIA_EXT}"`, 'gi');
const UPLOAD_PATH_SQ = new RegExp(`'(?:/|[a-zA-Z]:\\\\)[^'\\n]*${UPLOAD_SEG}[^'\\n]*\\.${UPLOAD_MEDIA_EXT}'`, 'gi');
const UPLOAD_PATH_TOK = new RegExp(`^(?:/|[a-zA-Z]:\\\\)[^\\s"'<>]*${UPLOAD_SEG}[^\\s"'<>]*\\.${UPLOAD_MEDIA_EXT}$`, 'i');
const UPLOAD_PATH_LEAD = new RegExp(`^(?:/|[a-zA-Z]:\\\\)[\\x21-\\x7e]*${UPLOAD_SEG}[\\x21-\\x7e]*\\.${UPLOAD_MEDIA_EXT}`, 'i');
const IMAGE_PLACEHOLDER = /\[image(?:\s*#\d+)?\]/gi;
const BARE_COMMAND_LINE = /^\s*\/[a-zA-Z0-9:_-]*\s*$/;

/** Removes Alma media upload paths and `[Image #N]` placeholders, leaving the user's words. */
export function stripUploadPaths(text: string): string {
    if (!UPLOAD_HINT.test(text)) return text;
    const cleaned = text
        .replace(UPLOAD_PATH_DQ, ' ')
        .replace(UPLOAD_PATH_SQ, ' ')
        .replace(IMAGE_PLACEHOLDER, ' ')
        .replace(/[^\s"'<>]+/g, tok => {
            if (UPLOAD_PATH_TOK.test(tok)) return '';
            const m = UPLOAD_PATH_LEAD.exec(tok);
            if (m && tok.length > m[0].length && tok.charCodeAt(m[0].length) >= 0x80) return tok.slice(m[0].length);
            return tok;
        });
    if (cleaned === text) return text;
    return cleaned
        .split('\n')
        .map(l => l.replace(/[ \t]+/g, ' ').trim())
        .filter(Boolean)
        .join('\n')
        .trim();
}

const CLAUSE_SPLIT = /[\n,，。！!？?；;、]+/;
const EDGE_TRIM = /^[\s"'“”‘’「」*_`>.,!?;:~·—…\-()[\]【】]+|[\s"'“”‘’「」*_`>.,!?;:~·—…\-()[\]【】]+$/g;
const FOLLOW_UP_MAX_RUNES = 80;
const CLAUSE_MAX_RUNES = 45;

const FOLLOW_UP_EN =
    /^(?:(?:please|pls|plz|now|just|then|and|so) ){0,3}(?:continue(?: (?:on|this|it|working|going|the (?:task|work|job)|with (?:this|it|the (?:task|work|job))|from (?:here|there)|where (?:you|we) left off|and (?:finish|ship|push|release|deploy|merge|commit)))?|cont|go on|keep (?:going|working|at it)|carry on|proceed(?: with (?:this|it|the (?:task|work|plan)))?|resume(?: (?:this|it|the (?:task|work)))?|pick up where (?:you|we) left off|go ahead(?: and (?:continue|proceed|resume|do (?:it|that|this)|finish(?: it)?|ship(?: it)?|push(?: it)?|release(?: it)?|deploy(?: it)?|merge(?: it)?|commit))?|go for it|go go|gogo|go|do (?:it|that|this)|let'?s (?:do it|go)|start|begin|next(?: step)?|finish(?: (?:it|up|this|it up))?|wrap (?:it )?up|ok|okay|k|kk|yes|yep|yeah|yup|ya|sure|alright|all right|sounds good|looks good|lgtm|approved?|confirmed?|agreed?|got it|roger|ack|fine|great|cool|nice|awesome|perfect|option [1-9a-d]|choice [1-9a-d]|first one|second one|both|all of them|retry|try again|run again|re-?run|again|one more time|redo|check (?:it|this|again|status|progress)|still not working|not working|doesn'?t work|didn'?t work|still broken|still failing|why did you stop|why stopped|status|progress|any updates?|updates?|are you done|is it done|done yet|how(?:'s| is) it going|what(?:'s| is) the (?:status|progress)|still (?:working|going)|are you (?:there|stuck)|stuck|ping|ship(?: it)?|commit(?: and (?:push|release|deploy|ship))?|push(?: it| and (?:release|deploy|ship))?|release(?: it| now)?|deploy(?: it)?|publish(?: it)?|merge(?: it| and (?:push|release|deploy|ship))?|shipped|released|pushed|deployed)(?: (?:please|pls|plz|now|already|thanks|thank you|thx|ty)){0,2}$/;

const ZH_PRE =
    '(?:ok ?|okay ?|好的|好吧|行|嗯嗯?|请|你|您|那就|那|然后|并且|而且|且|直接|赶紧|快点|快|速|马上|立刻|立即|及时|现在就|现在|还是|就|再|先|去|来|帮我|帮忙|麻烦|一定要|务必|都要|都|要|全部|全都|全端|全平台|彻底|一口气|一起|可以|已经|已|是否|并)';
const ZH_VERB =
    '(?:继续|接着|往下|推进|执行|处理|完成|做完|修复|优化|解决|落地|落实|进行|运行|开始|开工|开干|动手|接手|重试|重跑|再试|再来|重新来|重新试|重新执行|重新运行|试试|看看|检查|确认|验证|提交|推送|发个版|发版|发布|上线|合并|批准|做|来|修|改|跑|搞|干|弄|推|看|查|试)';
const ZH_SUF =
    '(?:一下|一哈|一次|一遍|一轮|下去|下来|起来|(?:到 ?)?main|(?:到)?远端|(?:到)?线上|当前(?:的)?(?:任务|工作|步骤|操作|问题|需求|修改|改动|修复)|上一步(?:操作)?|下一步|这个(?:任务|需求|问题|bug)?|完|好|掉|吧|啊|呀|嘛|呢|哦|哈|呗|啦|了|的|么|吗|没|着|到|上|并|它)';
const FOLLOW_UP_ZH_ACTION = new RegExp(`^(?:${ZH_PRE}{0,3}${ZH_VERB}${ZH_SUF}{0,3}){1,3}$`);
const FOLLOW_UP_ZH_ACK =
    /^(?:好的|好啊|好呀|好吧|好|行啊|行吧|行了|行|嗯嗯|嗯|哦哦|哦|可以的|可以|没问题|没毛病|收到|了解|明白|知道了|同意|批准|确认|是的|对的|对|没错|妥了|妥|都行|随便|冲吧|冲|上吧|来吧|走吧|发吧|做吧|做|修吧|干吧|搞吧|去吧|开始吧|开始|开干吧|开干|动手吧|动手|你去做吧|就这么做|就这么办|(?:就)?(?:按|用|选)(?:方案 ?[1-9一二三四a-d]|方案|这个|上面)(?:来|做|吧)?|照(?:这个)?(?:做|来)(?:吧)?|方案 ?[1-9一二三四a-d](?:来|做|吧)?|选 ?[1-9一二三四a-d]|选第 ?[1-9一二三四] ?个?|第 ?[1-9一二三四] ?个|(?:两个|全部|全都|全)?都(?:做|要)(?:吧)?|一起(?:做|来)(?:吧)?|还是不行啊|还是不行|还是报错|不行啊|不行|不对啊|不对|没用|没效果|没生效|还没好吗|还没好|好了没有|做完了没有|完成了没有|修好了没有|搞定了没有|怎么又停了|怎么停了|为什么停了|为啥停了|咋停了|怎么没动静了|没动静了|加油|搞快点|快点|快|速度|(?:当前|现在|目前)?(?:开发|修复|处理|执行|任务|发版|发布)?(?:进度|进展|情况)(?:如何|怎么样|咋样|呢|了)?|(?:现在|目前)?(?:怎么样了|咋样了|怎么了|怎么回事|好了吗|好了没|好没好|做完了吗|做完了没|完成了吗|完成了没|修好了吗|修好了没|改好了吗|改好了没|搞定了吗|搞定了没|结束了吗|结束没|行了吗|可以了吗|有进展吗|有结果了吗|卡住了吗|卡住没|(?:为什么|怎么|为啥)你?卡住了(?:呀|啊|吗|呢)?|你到底做完了没|你做完了没|到底好了没|还在跑吗|还在做吗|还在吗|在吗|在不在))$/;
const FOLLOW_UP_JA =
    /^(?:続けてください|続けて|続行してください|続行して|続行|進めてください|進めて|はい|うん|了解です|了解|承知しました|承知|わかりました|分かりました|確認しました|確認|お願いします|お願い|やってください|やって|やり直して|もう一度|リトライ|次へ|進んで|どうなった|終わりましたか|終わった|リリースして|デプロイして|プッシュして)$/;

const GENERIC_TITLE_ZH =
    /^(?:(?:用户|对方)?(?:要求|请求|让|催促|催|希望|示意|指示|说|回复|询问|确认|查看|提醒)|(?:提交|请求|批准|催促))?(?:请)?(?:继续|接着|恢复|重试|执行|推进|完成|处理|确认|同意|批准|发版|发布|上线|提交|推送|赶紧发版|是否已?发版|是否彻底全端发版|全端是否已?发版|是否完成|全部提交并发版|可以开干|修复发版进度|发版情况|发版请求|进度卡住(?:与|和)?是否完成|上传图片路径|图片上传路径|截图路径|当前(?:开发|任务|工作)?(?:进度|进展)|(?:执行|继续)?(?:当前|上一步|上一个|之前的?|原有)?(?:的)?(?:任务|工作|操作|步骤|流程|处理|执行|推进|进行|对话|会话|请求)){1,2}(?:的)?(?:任务|工作|操作|步骤|流程|请求|情况|进度)?$/;
const GENERIC_TITLE_EN =
    /^(?:(?:the )?(?:user )?(?:asks?|requests?|wants?|tells?|prompts?|says?) (?:the )?(?:agent |assistant )?(?:to )?(?:continue|proceed|resume|keep going|go on|retry|try again|finish|ship|release|push|commit)(?: (?:with )?(?:the )?(?:current |previous )?(?:task|work|step|operation|process))?|(?:continue|proceed|resume|keep going|go on|retry)(?: (?:with )?(?:the )?(?:current |previous )?(?:task|work|step|operation|process|where you left off))?|(?:status|progress|release) (?:check|update|inquiry|request)|(?:(?:png|jpe?g|gif|webp|image|screenshot|file|media) )?(?:upload|file) path|uploaded (?:image|screenshot|file|media)(?: (?:file )?path)?)$/;
const GENERIC_TITLE_JA = /^(?:ユーザー(?:が|の))?(?:続行|継続|再開|リトライ)(?:を?(?:要求|依頼|希望|指示))?$/;

function splitClauses(s: string): string[] {
    const out: string[] = [];
    for (const part of s.split(CLAUSE_SPLIT)) {
        const c = part.replace(/\s+/g, ' ').trim().replace(EDGE_TRIM, '').toLowerCase();
        if (c) out.push(c);
    }
    return out;
}

function isFollowUpClause(c: string): boolean {
    if ([...c].length > CLAUSE_MAX_RUNES) return false;
    return FOLLOW_UP_EN.test(c) || FOLLOW_UP_ZH_ACK.test(c) || FOLLOW_UP_ZH_ACTION.test(c) || FOLLOW_UP_JA.test(c);
}

/**
 * Whether a user message is only a short continuation, acknowledgement,
 * status check, topic-less ship command, bare slash command or media-only
 * upload — so naming the chat after it would produce "请继续" / "用户要求继续"
 * instead of what the conversation is actually doing.
 */
export function isFollowUpAsk(text: string | null | undefined): boolean {
    const stripped = stripUploadPaths(text ?? '')
        .split('\n')
        .filter(l => !BARE_COMMAND_LINE.test(l))
        .join('\n')
        .trim();
    if (!stripped) return true;
    if ([...stripped].length > FOLLOW_UP_MAX_RUNES) return false;
    const clauses = splitClauses(stripped);
    return clauses.length === 0 || clauses.every(isFollowUpClause);
}

/**
 * Whether a candidate title is generic continuation / meta filler ("用户要求继续",
 * "请继续", "继续当前任务", "Continue where you left off", "询问是否已发版")
 * that names no concrete topic.
 */
export function isGenericTurnTitle(title: string | null | undefined): boolean {
    const s = title?.trim() ?? '';
    if (!s || [...s].length > FOLLOW_UP_MAX_RUNES) return false;
    const clauses = splitClauses(s);
    if (!clauses.length) return true;
    return clauses.every(
        c => isFollowUpClause(c) || ([...c].length <= CLAUSE_MAX_RUNES && (GENERIC_TITLE_ZH.test(c) || GENERIC_TITLE_EN.test(c) || GENERIC_TITLE_JA.test(c)))
    );
}

function isSubstantiveAsk(it: HerdrChatItem): boolean {
    return it.kind === 'user' && !!it.text?.trim() && !isAlmaNote(it.text) && !isFollowUpAsk(it.text);
}

function turnText(asked: string, reply: string): string {
    return [`User: ${clip(asked, USER_CHARS)}`, reply ? `Agent: ${clip(reply, REPLY_CHARS)}` : ''].filter(Boolean).join('\n\n');
}

function firstSubstantiveTurn(all: HerdrChatItem[], tailReply: string): LatestTurn | null {
    const items = withoutAlmaNotes(all);
    let first = -1;
    for (let i = 0; i < items.length; i++) {
        if (isSubstantiveAsk(items[i])) {
            first = i;
            break;
        }
    }
    if (first < 0) return null;
    let last = first;
    while (last + 1 < items.length && isSubstantiveAsk(items[last + 1])) last++;
    const asked = items
        .slice(first, last + 1)
        .map(i => stripUploadPaths(i.text!.trim()))
        .filter(Boolean)
        .join('\n\n');
    let reply = tailReply;
    if (!reply) {
        for (let i = last + 1; i < items.length; i++) {
            const it = items[i];
            if (it.kind === 'user' && it.text?.trim()) break;
            if (it.kind === 'assistant' && it.text?.trim()) reply = it.text.trim();
        }
    }
    return { id: items[first].id, text: turnText(asked, reply), asked };
}

/**
 * The latest substantive turn in `items`: walks past Alma lead-mode notes and
 * short continuation/follow-up nudges ("请继续", "继续", "ok", media-only
 * uploads) to the most recent ask that says what the chat is doing, paired
 * with the agent's latest reply.
 */
export function latestTurn(all: HerdrChatItem[]): LatestTurn | null {
    const items = withoutAlmaNotes(all);
    let tailReply = '';
    let replyOwnerId = '';
    let u = -1;
    for (let i = items.length - 1; i >= 0; i--) {
        const it = items[i];
        if (it.kind === 'user' && it.text?.trim()) {
            if (isFollowUpAsk(it.text)) {
                if (tailReply) replyOwnerId = it.id;
                continue;
            }
            u = i;
            break;
        }
        if (!tailReply && it.kind === 'assistant' && it.text?.trim()) {
            tailReply = it.text.trim();
        }
    }
    if (u >= 0) {
        // Messages sent in a row (or absorbed mid-turn) are one ask.
        let first = u;
        while (first > 0 && isSubstantiveAsk(items[first - 1])) first--;
        const asked = items
            .slice(first, u + 1)
            .map(i => stripUploadPaths(i.text!.trim()))
            .filter(Boolean)
            .join('\n\n');
        return { id: items[first].id, text: turnText(asked, tailReply), asked };
    }
    // Every user message was a follow-up or media-only upload: if the agent
    // already replied, name the turn from the reply (never from "继续" or a
    // screenshot path). With no reply yet, wait until there is something real.
    if (tailReply && replyOwnerId) {
        return { id: replyOwnerId, text: `Agent: ${clip(tailReply, REPLY_CHARS)}`, asked: '' };
    }
    return null;
}

const LATEST_TURN_FIRST_WANT = 60;
const LATEST_TURN_STEP_WANT = 256;
const LATEST_TURN_MAX_PAGES = 16;

export interface TranscriptTailReader {
    readBefore(end: number, want: number): { items: HerdrChatItem[]; start: number; end: number };
    readHead?: (want: number) => HerdrChatItem[];
}

/**
 * Finds the latest substantive non-note turn in `transcript`. A single tail
 * read of 60 items (~480 KB) covers short turns; a tool-heavy turn or a chain
 * of "继续" nudges can push the real ask further back, so keep stepping
 * backwards until a substantive ask turns up — and if the page budget runs
 * out before the file start, fall back to the session's original ask at the
 * head of the transcript.
 */
export function readLatestTurn(
    transcript: TranscriptTailReader,
    firstWant = LATEST_TURN_FIRST_WANT,
    stepWant = LATEST_TURN_STEP_WANT,
    maxPages = LATEST_TURN_MAX_PAGES
): LatestTurn | null {
    let end = -1;
    let tailReply = '';
    let replyOwnerId = '';
    let replyAfterFollowUp = false;
    let reachedStart = false;
    for (let pageNo = 0; pageNo < maxPages; pageNo++) {
        const want = pageNo === 0 ? firstWant : stepWant;
        const page = transcript.readBefore(end, want);
        const items = page.items;
        let u = -1;
        for (let i = items.length - 1; i >= 0; i--) {
            const it = items[i];
            if (it.kind === 'user' && it.text?.trim()) {
                if (isAlmaNote(it.text)) {
                    // Replies directly after an Alma lead-mode note belong to that note.
                    if (!replyAfterFollowUp) {
                        tailReply = '';
                        replyOwnerId = '';
                    }
                    continue;
                }
                if (isFollowUpAsk(it.text)) {
                    if (tailReply) {
                        replyAfterFollowUp = true;
                        replyOwnerId = it.id;
                    }
                    continue;
                }
                u = i;
                break;
            }
            if (!tailReply && it.kind === 'assistant' && it.text?.trim()) {
                tailReply = it.text.trim();
            }
        }
        if (u >= 0) {
            let first = u;
            while (first > 0 && isSubstantiveAsk(items[first - 1])) {
                first--;
            }
            let asks = items.slice(first, u + 1).map(i => ({ id: i.id, text: stripUploadPaths(i.text!.trim()) }));
            let curStart = page.start;
            for (let extra = pageNo + 1; first === 0 && curStart > 0 && extra < maxPages; extra++) {
                const prev = transcript.readBefore(curStart, stepWant);
                if (prev.start >= curStart) break;
                const pi = prev.items;
                let k = pi.length;
                while (k > 0 && isSubstantiveAsk(pi[k - 1])) {
                    k--;
                }
                if (k < pi.length) {
                    asks = [...pi.slice(k).map(i => ({ id: i.id, text: stripUploadPaths(i.text!.trim()) })), ...asks];
                }
                first = k;
                curStart = prev.start;
                if (k > 0 || pi.length === 0) break;
            }
            const asked = asks
                .map(a => a.text)
                .filter(Boolean)
                .join('\n\n');
            return { id: asks[0].id, text: turnText(asked, tailReply), asked };
        }
        if (page.start === 0) {
            reachedStart = true;
            break;
        }
        if (end >= 0 && page.start >= end) break;
        end = page.start;
    }
    if (!reachedStart && transcript.readHead) {
        const original = firstSubstantiveTurn(transcript.readHead(firstWant), tailReply);
        if (original) return original;
    }
    if (tailReply && replyOwnerId) {
        return { id: replyOwnerId, text: `Agent: ${clip(tailReply, REPLY_CHARS)}`, asked: '' };
    }
    return null;
}

const ASK_TITLE_CHARS = 40;

/**
 * What stands in for pasted text: the `<pasted_content id="…">` /
 * `</pasted_content …>` tags a long task sent with `astra-app herdr new` arrives
 * wrapped in, and Claude Code's `[Pasted text #1 +20 lines]`. A tag line
 * isn't what the ask is about: a chat named after it read
 * `<pasted content id="bb30"` on its card.
 */
const PASTE_PLACEHOLDER = /<\/?\\?pasted[_ -]?content\b[^>\n]*>?|\[pasted text #\d+(?: \+\d+ lines?)?\]/gi;

/**
 * The user's own words as a turn's title, for when no tool model names it
 * (none set, or it failed): the ask's first line that isn't a bare slash
 * command, on one line, clipped. A tab shown as "Tab 2" says nothing about
 * the conversation in it; the ask does.
 */
export function askTitle(asked: string): string | null {
    const cleaned = stripUploadPaths(asked);
    if (isFollowUpAsk(cleaned)) return null;
    const line = cleaned
        .split('\n')
        .map(l =>
            l
                .replace(PASTE_PLACEHOLDER, ' ')
                .replace(/[*_`#>]+/g, ' ')
                .replace(/\s+/g, ' ')
                .trim()
        )
        .find(l => l && !/^\/[a-zA-Z0-9:_-]*$/.test(l));
    if (!line) return null;
    const chars = [...line];
    return chars.length > ASK_TITLE_CHARS ? `${chars.slice(0, ASK_TITLE_CHARS).join('').trimEnd()}…` : line;
}

/** Cleans a model's answer into a one-line title, or null when nothing usable is left. */
export function cleanTitle(raw: string | null | undefined): string | null {
    if (!raw) return null;
    const line =
        raw
            .split('\n')
            .map(l => l.trim())
            .find(Boolean) ?? '';
    const t = line
        .replace(/<\/?[a-z][^>]*>/gi, ' ')
        .replace(/^(title|标题)\s*[:：]\s*/i, '')
        .replace(/^[*#\s]+|[*\s.。]+$/g, '')
        .trim();
    // Quotes go only as a pair around the whole title: `"Open in" menu` keeps its term.
    const u = unquoteTitle(t)
        .replace(/[.。]+$/, '')
        .trim();
    if (!u || u.length > 80 || isGenericTurnTitle(u)) return null;
    return u;
}

/**
 * A weak tool model sometimes answers with words that are nowhere in the
 * turn ("行乐<br>" for a turn about a school's back-office workflow). A title
 * has to share something with what was said: a pair of CJK characters, or
 * the start of a Latin word. A title with nothing to check is kept.
 */
export function grounded(title: string | null, turn: string): string | null {
    if (!title) return null;
    const text = turn.toLowerCase();
    const cjk = title.match(/[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]+/gu) ?? [];
    const pairs = cjk.flatMap(run => [...run].slice(1).map((c, i) => [...run][i] + c));
    const words = (title.toLowerCase().match(/[a-z0-9]{4,}/g) ?? []).map(w => w.slice(0, 4));
    if (!pairs.length && !words.length) return title;
    return pairs.some(p => text.includes(p)) || words.some(w => text.includes(w)) ? title : null;
}

/**
 * Names turns with the tool model, a few at a time.
 *
 * Opening Alma with many agent panes used to ask for every pane's title at
 * once: the gateway behind the tool model filled up and the whole wave timed
 * out (HTTP 499), and since titles lived only in memory the next start asked
 * again. Now requests wait their turn (a notification's first), and every
 * title is kept in a file so a restart doesn't ask for it again.
 */
export class TurnTitles {
    private readonly cache = new Map<string, string>();
    private readonly pending = new Map<string, { promise: Promise<string | null>; job: Job | null }>();
    private readonly queue: Job[] = [];
    private running = 0;
    private saveTimer: ReturnType<typeof setTimeout> | null = null;

    constructor(
        private readonly summarize: TurnSummarizer,
        private readonly timeoutMs = TURN_TITLE_TIMEOUT_MS,
        private readonly file: string | null = null,
        private readonly concurrency = TURN_TITLE_CONCURRENCY
    ) {
        if (file) this.load(file);
    }

    /**
     * The title of `turn` in `session`, or null when the model is unavailable,
     * fails or is too slow. A `timeoutMs` of Infinity is background naming:
     * it waits however long the queue is, behind every notification (which
     * waits only `timeoutMs`).
     */
    async titleOf(session: string, turn: Pick<LatestTurn, 'id' | 'text'>, timeoutMs = this.timeoutMs): Promise<string | null> {
        const urgent = Number.isFinite(timeoutMs);
        const key = `${session}\u0000${turn.id}`;
        const hit = this.cache.get(key);
        if (hit) return hit;
        let entry = this.pending.get(key);
        if (!entry) {
            let job: Job | null = null;
            const promise = new Promise<string | null>(resolve => {
                job = { urgent, run: () => this.run(key, turn.text).then(resolve) };
            });
            entry = { promise, job };
            this.pending.set(key, entry);
            this.enqueue(job!);
        } else if (urgent && entry.job && !entry.job.urgent) {
            // A notification now waits on a turn the background queued: it goes first.
            const i = this.queue.indexOf(entry.job);
            if (i >= 0) {
                this.queue.splice(i, 1);
                entry.job.urgent = true;
                this.enqueue(entry.job);
            }
        }
        if (!Number.isFinite(timeoutMs)) return entry.promise;
        // A slow model doesn't hold the notification; a later alert in this turn gets the name.
        let timer: ReturnType<typeof setTimeout> | undefined;
        const late = new Promise<null>(resolve => (timer = setTimeout(() => resolve(null), timeoutMs)));
        try {
            return await Promise.race([entry.promise, late]);
        } finally {
            clearTimeout(timer);
        }
    }

    private enqueue(job: Job): void {
        if (job.urgent) {
            const at = this.queue.findIndex(j => !j.urgent);
            this.queue.splice(at < 0 ? this.queue.length : at, 0, job);
        } else this.queue.push(job);
        this.next();
    }

    private next(): void {
        while (this.running < this.concurrency && this.queue.length) {
            const job = this.queue.shift()!;
            this.running++;
            void job.run().finally(() => {
                this.running--;
                this.next();
            });
        }
    }

    private async run(key: string, text: string): Promise<string | null> {
        const entry = this.pending.get(key);
        if (entry) entry.job = null;
        const title = await this.summarize(text)
            .then(raw => grounded(cleanTitle(raw), text))
            .catch(err => {
                console.warn(`[herdr] summarizing a turn failed: ${err}`);
                return null;
            });
        this.pending.delete(key);
        if (title) {
            this.cache.set(key, title);
            while (this.cache.size > CACHE_SIZE) this.cache.delete(this.cache.keys().next().value!);
            this.scheduleSave();
        }
        return title;
    }

    private load(file: string): void {
        try {
            const saved: unknown = JSON.parse(fs.readFileSync(file, 'utf8'));
            if (!Array.isArray(saved)) return;
            for (const e of saved.slice(-CACHE_SIZE)) {
                if (Array.isArray(e) && typeof e[0] === 'string' && typeof e[1] === 'string' && e[1] && !isGenericTurnTitle(e[1])) this.cache.set(e[0], e[1]);
            }
        } catch {
            /* nothing named yet */
        }
    }

    private scheduleSave(): void {
        if (!this.file || this.saveTimer) return;
        this.saveTimer = setTimeout(() => {
            this.saveTimer = null;
            this.save();
        }, SAVE_DELAY_MS);
        this.saveTimer.unref?.();
    }

    /** Writes the titles now (tests, and a quit that shouldn't lose the last few). */
    save(): void {
        if (!this.file) return;
        try {
            fs.mkdirSync(path.dirname(this.file), { recursive: true });
            const tmp = `${this.file}.tmp`;
            fs.writeFileSync(tmp, JSON.stringify([...this.cache]));
            fs.renameSync(tmp, this.file);
        } catch (err) {
            console.warn(`[herdr] saving turn titles failed: ${err}`);
        }
    }
}

interface Job {
    urgent: boolean;
    run: () => Promise<void>;
}

function clip(s: string, n: number): string {
    return s.length > n ? `${s.slice(0, n)}…` : s;
}

/**
 * Each agent pane's latest turn title, kept with the session it names. A
 * pane's session changes under it: a pi's `/new` or `/resume`, a new pi run
 * in the same pane, or Alma's guess at an unnamed pi's session corrected.
 * Kept by pane alone, the title of the session before stayed on the tab
 * (and a session with no turn yet never replaced it), so the list named
 * one pi chat after another's talk (X: funnymudpee_1).
 */
export class PaneTurnTitles {
    private readonly titles = new Map<string, { session: string; title: string }>();
    /** The session each agent pane was last seen in, '' for none. */
    private readonly sessions = new Map<string, string>();

    /**
     * Notes the snapshot's agent panes and forgets the rest; returns the
     * panes to name: those seen for the first time or now in another session.
     */
    seen(panes: { pane_id: string; agent?: string | null; agent_session?: { value?: string | null } | null }[]): string[] {
        const agents = panes.filter(p => p.agent);
        const ids = new Set(agents.map(p => p.pane_id));
        for (const id of this.sessions.keys()) if (!ids.has(id)) this.sessions.delete(id);
        for (const id of this.titles.keys()) if (!ids.has(id)) this.titles.delete(id);
        const out: string[] = [];
        for (const p of agents) {
            const session = p.agent_session?.value ?? '';
            if (this.sessions.get(p.pane_id) === session) continue;
            this.sessions.set(p.pane_id, session);
            out.push(p.pane_id);
        }
        return out;
    }

    /** Whether a pane is still among the agent panes last seen. */
    has(paneId: string): boolean {
        return this.sessions.has(paneId);
    }

    /** Keeps `title` as the pane's, for `session`; true when that changed what it shows. */
    set(paneId: string, session: string, title: string): boolean {
        if (!this.sessions.has(paneId)) return false;
        const had = this.titles.get(paneId);
        if (had?.session === session && had.title === title) return false;
        this.titles.set(paneId, { session, title });
        return true;
    }

    /** The pane's title while it is still in the session the title names. */
    get(paneId: string, session: string | null | undefined): string | undefined {
        const t = this.titles.get(paneId);
        return t && session && t.session === session ? t.title : undefined;
    }
}
