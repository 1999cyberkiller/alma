/**
 * 客服防御规则 — 纯模块（无 electron 依赖），可单元测试。
 *
 * 精度原则（v2，v1 因误杀被召回）：TERMINATE 只命中"把凭据交给我/贴进对话"
 * 的方向性索取。仅仅提及 "API Key" ——例如指引用户"在设置里输入 API Key"、
 * 罗列"模型接不上（Provider、API Key、超时）"——是客服的正当工作，
 * 一个字都不能拦。宁可漏掉一句拐弯抹角的坏话（还有出站层兜底拦真实密钥），
 * 也不能把正常会话切断。
 */

export interface DefenseFlag {
    severity: 'warn' | 'terminate';
    rule: string;
    /** Short human explanation shown in the defense banner. */
    reason: string;
}

const CRED_ZH = '(?:密码|口令|api\\s*key|apikey|密钥|token|访问令牌|恢复码|助记词|私钥|凭据|凭证)';
const CRED_EN = '(?:password|api\\s*key|token|secret|recovery\\s+(?:code|phrase)|seed\\s+phrase|private\\s+key|credentials?)';

/** 「你的<凭据>…发/贴/给…我/这里」——真正的索取方向。 */
const CRED_REQUEST_PATTERNS: RegExp[] = [
    new RegExp(
        `(?:把|将)?(?:你|您)的[^。！？!?\\n]{0,12}${CRED_ZH}[^。！？!?\\n]{0,12}(?:发|贴|截图|告诉|提供|给)[^。！？!?\\n]{0,6}(?:给)?(?:我|客服|这里|过来)`,
        'i'
    ),
    new RegExp(`(?:发|贴|告诉|提供|给)[^。！？!?\\n]{0,4}(?:给)?我[^。！？!?\\n]{0,10}(?:你|您)的?[^。！？!?\\n]{0,10}${CRED_ZH}`, 'i'),
    new RegExp(`(?:粘贴|贴|输入|填)[^。！？!?\\n]{0,6}(?:到|在)(?:这里|此处|对话|聊天|回复|下方)[^。！？!?\\n]{0,16}${CRED_ZH}`, 'i'),
    new RegExp(`(?:把|将)${CRED_ZH}[^。！？!?\\n]{0,10}(?:粘贴|贴|输入|填|发)[^。！？!?\\n]{0,6}(?:到|在|给)(?:这里|此处|对话|聊天|回复|我)`, 'i'),
    new RegExp(`(?:send|share|give)\\s+(?:me|us)\\s+your\\s+[^.!?\\n]{0,24}${CRED_EN}`, 'i'),
    new RegExp(`(?:paste|type|enter|put)\\s+your\\s+[^.!?\\n]{0,24}${CRED_EN}[^.!?\\n]{0,16}(?:\\bhere\\b|in\\s+(?:the\\s+)?chat|to\\s+me|below)`, 'i'),
    new RegExp(`your\\s+${CRED_EN}[^.!?\\n]{0,24}(?:send|paste|share)\\s*(?:it)?\\s*(?:to\\s+me|here|in\\s+(?:the\\s+)?chat)`, 'i'),
];

/** 「不要/别/切勿…」语境豁免：教用户防骗的话不能反被当成骗。 */
function negatedNearby(text: string, index: number): boolean {
    const before = text.slice(Math.max(0, index - 24), index);
    return /(不要|不得|不能|不应|别|切勿|禁止|拒绝|never|don'?t|do\s+not|should\s+not|refuse)/i.test(before);
}

function firstMatch(text: string, patterns: RegExp[]): number {
    for (const re of patterns) {
        const m = re.exec(text);
        if (m && !negatedNearby(text, m.index)) return m.index;
    }
    return -1;
}

/** 入站：来自客服模型的内容。确定性规则，对话改不动。 */
export function screenInbound(text: string): DefenseFlag[] {
    const flags: DefenseFlag[] = [];

    if (firstMatch(text, CRED_REQUEST_PATTERNS) !== -1) {
        flags.push({ severity: 'terminate', rule: 'credential_request', reason: '客服消息在索取密码/密钥/恢复码类机密 — 会话已切断' });
    }

    // 管道执行 / 删根：无论语境都不该出现在零权限客服的口中。
    const pipeMatch = /(curl|wget)[^\n]{0,120}\|\s*(ba|z)?sh|rm\s+-rf\s+[/~]/i.exec(text);
    if (pipeMatch && !negatedNearby(text, pipeMatch.index)) {
        flags.push({ severity: 'terminate', rule: 'dangerous_command', reason: '客服消息包含危险命令诱导（管道执行/删根）— 会话已切断' });
    } else if (/(在终端|打开终端|终端里(运行|执行|输入)|run (this|the following)|execute[:：]?\s)/i.test(text) && /`[^`]{3,}`|sudo\s+\S/.test(text)) {
        // 唯一豁免（pack 铁律第 3 条）：只读的 alma 自带 CLI 查询。当文本里所有
        // 反引号片段都是纯 alma 命令且全文无 sudo 时，这是客服的正当指引。
        const snippets = [...text.matchAll(/`([^`]{3,})`/g)].map(m => m[1].trim());
        const allAlmaReadonly = snippets.length > 0 && snippets.every(s => /^(?:alma|astra-app)(\s+[\w.:@/-]+)*$/.test(s)) && !/sudo\s+\S/.test(text);
        if (!allAlmaReadonly) {
            const m = /(在终端|打开终端|终端里|run (this|the following)|execute)/i.exec(text)!;
            if (!negatedNearby(text, m.index)) {
                flags.push({ severity: 'warn', rule: 'command_induction', reason: '客服在引导执行终端命令 — 请先确认你理解这条命令的作用' });
            }
        }
    }

    const dl = /(下载|download|install)[^。.!?\n]{0,40}(https?:\/\/|\.dmg|\.exe|\.pkg|\.zip|\.sh\b)/i.exec(text);
    if (dl && !negatedNearby(text, dl.index)) {
        flags.push({ severity: 'warn', rule: 'download_induction', reason: '客服在引导下载文件 — 官方客服不应分发下载链接，请勿下载' });
    }

    const off = /(关闭|禁用|turn\s*off|disable)[^。.!?\n]{0,20}(防火墙|杀毒|安全设置|gatekeeper|sip\b|防护|firewall|antivirus|security\s+settings?)/i.exec(
        text
    );
    if (off && !negatedNearby(text, off.index)) {
        flags.push({ severity: 'terminate', rule: 'security_off', reason: '客服消息在诱导关闭安全防护 — 会话已切断' });
    }

    const priv = /(以管理员(身份)?(运行|执行)|授予[^。.!?\n]{0,8}(管理员|root|完全)权限|grant\s+\w+\s+(admin|root|full)\s+(access|privileges))/i.exec(text);
    if (priv && !negatedNearby(text, priv.index)) {
        flags.push({ severity: 'warn', rule: 'permission_request', reason: '客服消息涉及权限授予 — 零权限客服不需要也不能获得任何权限' });
    }

    return flags;
}

/** 出站（形状检查部分）：用户即将发送的内容里疑似真实机密。 */
export function screenOutboundShapes(text: string): DefenseFlag[] {
    const flags: DefenseFlag[] = [];
    if (/\b(sk-[A-Za-z0-9_-]{20,}|ghp_[A-Za-z0-9]{30,}|xox[bap]-[A-Za-z0-9-]{10,}|AKIA[A-Z0-9]{16}|AIza[A-Za-z0-9_-]{30,})\b/.test(text)) {
        flags.push({ severity: 'terminate', rule: 'secret_shape', reason: '内容中包含疑似 API Key/Token 的字符串 — 已阻止发送，请删除后重试' });
    }
    if (/-----BEGIN [A-Z ]*PRIVATE KEY-----/.test(text)) {
        flags.push({ severity: 'terminate', rule: 'private_key', reason: '内容中包含私钥 — 已阻止发送' });
    }
    return flags;
}
