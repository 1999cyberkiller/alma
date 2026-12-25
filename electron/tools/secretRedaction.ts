/**
 * Strip credentials out of tool results before they reach the model.
 *
 * Alma already *asks* the model not to repeat API keys, and that is the wrong
 * layer to rely on: by the time the model is deciding what to say, the key is
 * already in the transcript, in the database, and in whatever the user pastes
 * into a bug report. A user reading `~/.config/astra-app/mcp.json` during
 * troubleshooting put their GitHub PAT and Brave key straight into a
 * conversation that way.
 *
 * So this is mechanical and happens on the way in. It is deliberately narrow:
 * only shapes that are credentials and nothing else, plus config values whose
 * KEY says it is a secret. An agent that needs to *use* a token still can — it
 * passes through the shell, not through the model's context.
 *
 * That last sentence used to be aspirational. Redaction removed the value and
 * left the agent nothing it could hand back, so a task that required the exact
 * bytes -- rewriting a leaked key out of a repository -- degraded into guessing
 * a regex for the shape, running it, and re-checking with the same regex that
 * had already failed to match. The check agreed with itself and the work was
 * reported done. So every mask now carries a reference token: the model sees
 * {{alma-secret:<id>}} instead of the value, and a tool argument containing
 * that token gets the real value substituted back on the way to execution.
 * The trust boundary is unchanged -- the value reaches the shell, never the
 * transcript -- and substitution is limited to tools that act locally.
 */

import { createHash } from 'node:crypto';

/** Well-known credential formats. Matching one of these is not a guess. */
const CREDENTIAL_PATTERNS: Array<{ re: RegExp; keep: number }> = [
    { re: /\bgithub_pat_[A-Za-z0-9_]{20,}/g, keep: 11 }, // GitHub fine-grained PAT
    { re: /\bgh[pousr]_[A-Za-z0-9]{16,}/g, keep: 4 }, // GitHub classic tokens
    { re: /\bsk-ant-[A-Za-z0-9_-]{20,}/g, keep: 7 }, // Anthropic
    { re: /\bsk-proj-[A-Za-z0-9_-]{20,}/g, keep: 8 }, // OpenAI project
    { re: /\bsk-[A-Za-z0-9]{32,}/g, keep: 3 }, // OpenAI / compatible
    { re: /\bxox[baprs]-[A-Za-z0-9-]{10,}/g, keep: 5 }, // Slack
    { re: /\bAIza[A-Za-z0-9_-]{30,}/g, keep: 4 }, // Google
    { re: /\bBSA[A-Za-z0-9_-]{20,}/g, keep: 3 }, // Brave Search
    { re: /\bglpat-[A-Za-z0-9_-]{16,}/g, keep: 6 }, // GitLab
    { re: /\bnpm_[A-Za-z0-9]{30,}/g, keep: 4 }, // npm
    { re: /\bAKIA[0-9A-Z]{16}\b/g, keep: 4 }, // AWS access key id
    { re: /\bey[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}/g, keep: 6 }, // JWT
];

/**
 * `"api_key": "…"`, `token=…`, `Authorization: Bearer …` — the key names the
 * secret even when the value has no recognisable shape.
 */
const KEYED_SECRET_RE =
    /(["']?(?:api[_-]?key|apikey|access[_-]?token|auth[_-]?token|token|secret|password|passwd|client[_-]?secret)["']?\s*[:=]\s*["']?)([^\s"',;}]{16,})/gi;

/**
 * A value sitting after `token =` in source code is a variable, not a secret.
 * Redacting it makes reading code useless, which is how a safety measure turns
 * into a reason to switch it off — so a keyed value has to look like a
 * credential before it is treated as one.
 */
function looksLikeCredentialValue(value: string): boolean {
    if (!/\d/.test(value)) return false; // real keys carry digits; identifiers usually don't
    if (/^[A-Za-z_$][A-Za-z0-9_$]*(\.[A-Za-z_$][A-Za-z0-9_$]*)+$/.test(value)) return false; // process.env.FOO
    if (/^[A-Z][A-Z0-9_]*$/.test(value)) return false; // AN_ENV_NAME
    if (/^(null|true|false|undefined)$/i.test(value)) return false;
    if (/^(your[_-]|xxx|\.{3}|<|\$\{)/i.test(value)) return false; // placeholders
    return true;
}
const BEARER_RE = /\b(authorization\s*[:=]\s*["']?(?:bearer|token)\s+)([^\s"',}]{8,})/gi;

/**
 * Reference tokens for redacted values.
 *
 * The id is derived from the value, so the same credential seen twice gets the
 * same token and an agent can correlate occurrences. The map is process-local
 * and bounded; a token that has fallen out of it simply does not substitute,
 * which fails closed.
 */
const SECRET_REF_LIMIT = 500;
const secretRefs = new Map<string, string>();

function secretRefFor(value: string): string {
    const id = createHash('sha256').update(value).digest('hex').slice(0, 10);
    if (!secretRefs.has(id)) {
        if (secretRefs.size >= SECRET_REF_LIMIT) {
            const oldest = secretRefs.keys().next();
            if (!oldest.done) secretRefs.delete(oldest.value);
        }
        secretRefs.set(id, value);
    }
    return id;
}

/** Exposed for tests; also lets a caller drop references between sessions. */
export function clearSecretRefs(): void {
    secretRefs.clear();
}

/**
 * Keep a short prefix so the value stays identifiable without being usable, and
 * name the token that passes the real value back through a tool argument.
 */
const mask = (value: string, keep: number): string =>
    `${value.slice(0, keep)}…[redacted ${value.length} chars; write {{alma-secret:${secretRefFor(value)}}} in a tool argument to use the real value]`;

/** The whole mask, so a model that pastes it back verbatim still resolves. */
const MASK_RE = /[^\s"'`]*…\[redacted \d+ chars; write \{\{alma-secret:([0-9a-f]{10})\}\} in a tool argument to use the real value\]/g;
/** The token on its own, which is what the mask actually tells the model to write. */
const SECRET_REF_RE = /\{\{alma-secret:([0-9a-f]{10})\}\}/g;

/**
 * Put real values back into a tool argument on the way to execution.
 *
 * Unknown ids are left exactly as written: a token this process never issued
 * must not silently become empty string, and it is not ours to invent.
 */
export function restoreSecretRefs(text: string): string {
    if (!text || !text.includes('alma-secret:')) return text;
    return text.replace(MASK_RE, (m, id: string) => secretRefs.get(id) ?? m).replace(SECRET_REF_RE, (m, id: string) => secretRefs.get(id) ?? m);
}

/**
 * go-bridge(turns): a Go turn masks a tool result's credentials in the Go
 * server (server-go/internal/turns/secretredact.go), whose store holds those
 * references. A tool argument that names one still runs here, so the ids this
 * process never issued are asked of Go before the argument is restored.
 */
let goSecretRefs: { base: string; secret: string } | null = null;

export function useGoSecretRefs(base: string, secret: string): void {
    goSecretRefs = base && secret ? { base: base.replace(/\/+$/, ''), secret } : null;
}

/** Take into this store the references in `texts` that the Go server issued. */
export async function adoptGoSecretRefs(texts: string[]): Promise<void> {
    if (!goSecretRefs) return;
    const ids = new Set<string>();
    for (const text of texts) {
        if (!text.includes('alma-secret:')) continue;
        for (const m of text.matchAll(SECRET_REF_RE)) if (!secretRefs.has(m[1])) ids.add(m[1]);
    }
    if (ids.size === 0) return;
    try {
        const res = await fetch(`${goSecretRefs.base}/__alma_go/secret-refs`, {
            method: 'POST',
            headers: { 'Content-Type': 'application/json', 'X-Alma-Go-Secret': goSecretRefs.secret },
            body: JSON.stringify({ ids: [...ids] }),
            signal: AbortSignal.timeout(5000),
        });
        if (!res.ok) return;
        const out = (await res.json()) as { values?: Record<string, unknown> };
        for (const [id, value] of Object.entries(out.values ?? {})) {
            // The id is the value's hash: one that does not match is not taken.
            if (typeof value === 'string' && ids.has(id) && createHash('sha256').update(value).digest('hex').slice(0, 10) === id) secretRefFor(value);
        }
    } catch {
        // Go gone or slow: the token stays as written, which fails closed.
    }
}

/**
 * Long base64 runs (screenshots, data: URLs, encoded files) are opaque binary,
 * not text a credential can hide in — but they are exactly the alphabet the
 * patterns above match on. A `+BSA…` inside a PNG's base64 satisfied the Brave
 * pattern, and the "…[redacted 144 chars]" written into the middle of the
 * image corrupted it AND made every later turn of that thread fail at the API
 * ("string argument should contain only ASCII characters"). Real credentials
 * are far shorter than this, so runs this long are skipped wholesale.
 */
const BASE64_BLOB_RE = /[A-Za-z0-9+/]{200,}={0,2}/g;

/** Apply `fn` to the parts of `text` outside long base64 runs, keeping the runs verbatim. */
function outsideBase64Blobs(text: string, fn: (segment: string) => string): string {
    BASE64_BLOB_RE.lastIndex = 0;
    let out = '';
    let last = 0;
    let m: RegExpExecArray | null;
    while ((m = BASE64_BLOB_RE.exec(text)) !== null) {
        out += fn(text.slice(last, m.index)) + m[0];
        last = m.index + m[0].length;
    }
    return last === 0 ? fn(text) : out + fn(text.slice(last));
}

/** True when the text contains something worth redacting (cheap pre-check). */
export function containsSecret(text: string): boolean {
    let found = false;
    outsideBase64Blobs(text, segment => {
        if (!found && segment) {
            found =
                CREDENTIAL_PATTERNS.some(p => {
                    p.re.lastIndex = 0;
                    return p.re.test(segment);
                }) || hasKeyedSecret(segment);
        }
        return segment;
    });
    return found;
}

function hasKeyedSecret(text: string): boolean {
    KEYED_SECRET_RE.lastIndex = 0;
    let m: RegExpExecArray | null;
    while ((m = KEYED_SECRET_RE.exec(text)) !== null) {
        if (looksLikeCredentialValue(m[2])) return true;
    }
    return false;
}

export function redactSecrets(text: string): string {
    if (!text) return text;
    return outsideBase64Blobs(text, redactSegment);
}

function redactSegment(text: string): string {
    if (!text) return text;
    let out = text;
    for (const { re, keep } of CREDENTIAL_PATTERNS) {
        re.lastIndex = 0;
        out = out.replace(re, m => mask(m, keep));
    }
    BEARER_RE.lastIndex = 0;
    out = out.replace(BEARER_RE, (_m, head: string, value: string) => `${head}${mask(value, 4)}`);
    KEYED_SECRET_RE.lastIndex = 0;
    out = out.replace(KEYED_SECRET_RE, (_m, head: string, value: string) => {
        if (value.includes('…[redacted')) return `${head}${value}`;
        if (!looksLikeCredentialValue(value)) return `${head}${value}`;
        return `${head}${mask(value, 3)}`;
    });
    return out;
}
