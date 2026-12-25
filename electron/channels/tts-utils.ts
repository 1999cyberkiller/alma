/**
 * Shared TTS (Text-to-Speech) utilities used by Discord, Telegram, and Feishu bridges.
 */

import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import { execFile } from 'child_process';
import { promisify } from 'util';
import { databaseService } from '../database-sqlite';

const execFileAsync = promisify(execFile);

export interface TtsSettings {
    enabled: boolean;
    provider: 'openai' | 'elevenlabs' | 'local';
    apiKey: string;
    voiceId?: string;
    modelId?: string;
}

function debugLog(msg: string, ...args: unknown[]) {
    const line = `${new Date().toISOString()} ${msg} ${args.map(a => (typeof a === 'object' ? JSON.stringify(a) : String(a))).join(' ')}\n`;
    try {
        fs.appendFileSync('/tmp/alma-tts-debug.log', line);
    } catch {
        /* */
    }
}

/** Get OpenAI API key from providers database */
export function getOpenAIApiKey(): string | null {
    try {
        const providers = databaseService.getEnabledProviders();
        const openaiProviders = providers.filter((p: Record<string, unknown>) => p.type === 'openai' && p.apiKey && p.apiKey !== 'dummy');
        const realOpenai = openaiProviders.find((p: Record<string, unknown>) => !p.baseURL);
        return (realOpenai?.apiKey as string) || (openaiProviders[0]?.apiKey as string) || null;
    } catch {
        return null;
    }
}

/** Build env with proxy settings for subprocess */
export function getProxyEnv(): NodeJS.ProcessEnv {
    const env: NodeJS.ProcessEnv = { ...process.env };
    try {
        const settingsRow = databaseService.getSettings();
        if (settingsRow) {
            const settings = JSON.parse(settingsRow.settingsData);
            const proxy = settings?.network?.proxy;
            if (proxy) {
                env.HTTP_PROXY = proxy;
                env.HTTPS_PROXY = proxy;
                env.http_proxy = proxy;
                env.https_proxy = proxy;
            }
        }
    } catch {
        /* */
    }
    return env;
}

/**
 * Determine whether to send a voice reply based on tts.auto setting.
 * - "always": always send voice reply
 * - "inbound": only when user sent a voice message
 * - "smart": let AI decide
 * - "off" or unset: never (unless isVoiceInput for backward compat)
 */
export function shouldSendVoiceReply(isVoiceInput?: boolean): boolean | 'smart' {
    try {
        const settingsRow = databaseService.getSettings();
        const settings = settingsRow ? JSON.parse(settingsRow.settingsData) : {};
        const ttsAuto = settings?.tts?.auto;

        if (ttsAuto === 'always') return true;
        if (ttsAuto === 'off') return false;
        if (ttsAuto === 'inbound') return !!isVoiceInput;
        if (ttsAuto === 'smart') return 'smart';

        // Default (no setting): voice reply only on voice input (backward compat)
        return !!isVoiceInput;
    } catch {
        return !!isVoiceInput;
    }
}

/**
 * AI-driven decision: should this reply be sent as voice?
 */
export async function shouldSendVoiceSmart(replyText: string, isVoiceInput: boolean, isGroupChat: boolean, recentContextLines?: string): Promise<boolean> {
    if (isVoiceInput) return true;

    try {
        const { getEffectiveToolModel } = await import('../tool-model');
        const { parseModelString } = await import('../model-utils');
        const { getAIModelByProviderId } = await import('../ai-model');

        const toolModelResult = await getEffectiveToolModel();
        if (!toolModelResult.model) return false;
        const parsed = parseModelString(toolModelResult.model);
        if (!parsed) return false;
        const aiModel = await getAIModelByProviderId(parsed.providerId, parsed.modelId);
        if (!aiModel) return false;

        const { generateText } = await import('ai');

        const result = await generateText({
            model: aiModel,
            instructions:
                'You decide if an AI chat reply should be sent as a VOICE message or TEXT. Answer ONLY "VOICE" or "TEXT".\n\n' +
                'Choose VOICE when:\n' +
                '- The reply is short and emotional (greetings, reactions, exclamations)\n' +
                '- The reply is playful, funny, or warm\n' +
                '- Someone just sent a voice message (always reply voice)\n' +
                '- The reply is a short casual chat message (1-2 sentences)\n' +
                '- It would feel more natural spoken than typed\n\n' +
                'Choose TEXT when:\n' +
                '- The reply contains code, links, commands, or technical content\n' +
                '- The reply is long (>3 sentences) or complex\n' +
                '- The reply contains structured information (lists, steps)\n' +
                '- The reply is a formal or informational answer\n' +
                '- Reading is more practical than listening\n\n' +
                'In group chats, lean slightly towards TEXT unless the reply is clearly better as voice.\n' +
                'In private chats, be more willing to use voice for casual conversation.',
            prompt: `${isGroupChat ? 'Group chat' : 'Private chat'}. ${isVoiceInput ? 'User sent VOICE.' : 'User sent text.'}\n${recentContextLines ? `Recent context:\n${recentContextLines}\n\n` : ''}Alma's reply: "${replyText.substring(0, 200)}"\n\nVOICE or TEXT?`,
            maxOutputTokens: 8,
        });

        const answer = result.text.trim().toUpperCase();
        const shouldVoice = answer.startsWith('VOICE');
        debugLog(`[TTS] Smart decision: "${replyText.substring(0, 50)}..." → ${answer} → ${shouldVoice}`);
        return shouldVoice;
    } catch (err) {
        debugLog('[TTS] Smart decision error:', err instanceof Error ? err.message : err);
        return isVoiceInput;
    }
}

/** Read TTS provider settings from database */
export function getTtsSettings(): TtsSettings | null {
    try {
        const settingsRow = databaseService.getSettings();
        const settings = settingsRow ? JSON.parse(settingsRow.settingsData) : {};
        const tts = settings?.tts;
        const configuredProvider = tts?.provider;

        if (configuredProvider === 'local' || configuredProvider === 'qwen') {
            return { enabled: true, provider: 'local', apiKey: '', voiceId: tts?.voiceId || 'serena' };
        }
        if (configuredProvider === 'elevenlabs' && tts?.apiKey) {
            return {
                enabled: true,
                provider: 'elevenlabs',
                apiKey: tts.apiKey,
                voiceId: tts.voiceId || 'r6qgCCGI7RWKXCagm158',
                modelId: tts.modelId || 'eleven_multilingual_v2',
            };
        }
        if (configuredProvider === 'openai') {
            const openaiKey = getOpenAIApiKey();
            if (openaiKey) {
                return { enabled: true, provider: 'openai', apiKey: openaiKey, voiceId: tts?.voiceId || 'alloy' };
            }
        }

        // No explicit provider configured — auto-detect fallback chain
        if (tts?.provider === 'elevenlabs' && tts?.apiKey) {
            return {
                enabled: true,
                provider: 'elevenlabs',
                apiKey: tts.apiKey,
                voiceId: tts.voiceId || 'r6qgCCGI7RWKXCagm158',
                modelId: tts.modelId || 'eleven_multilingual_v2',
            };
        }
        const openaiKey = getOpenAIApiKey();
        if (openaiKey) {
            return { enabled: true, provider: 'openai', apiKey: openaiKey, voiceId: tts?.voiceId || 'alloy' };
        }
        const ttsDir = path.join(os.homedir(), '.config', 'astra-app', 'tts');
        if (fs.existsSync(path.join(ttsDir, 'tts_cli.py'))) {
            return { enabled: true, provider: 'local', apiKey: '', voiceId: 'serena' };
        }
        return null;
    } catch {
        return null;
    }
}

/** Convert audio buffer to OGG/Opus format using ffmpeg */
export async function convertToOpus(inputBuffer: Buffer): Promise<Buffer> {
    const id = Math.random().toString(36).slice(2, 10);
    const tmpIn = `/tmp/alma-tts-in-${id}.mp3`;
    const tmpOut = `/tmp/alma-tts-out-${id}.ogg`;

    await fs.promises.writeFile(tmpIn, inputBuffer);
    try {
        await execFileAsync('ffmpeg', ['-y', '-i', tmpIn, '-c:a', 'libopus', '-b:a', '64k', '-ar', '48000', '-ac', '1', tmpOut], {
            timeout: 15000,
            windowsHide: true,
        });
        return await fs.promises.readFile(tmpOut);
    } finally {
        await Promise.all([fs.promises.rm(tmpIn, { force: true }), fs.promises.rm(tmpOut, { force: true })]);
    }
}

// NOTE: TTS now uses the unified on-device sherpa-onnx engine (see
// textToSpeech below). The previous ElevenLabs / OpenAI / local Qwen3-TTS
// provider implementations were removed when channel voice replies were
// switched to sherpa.

/**
 * Convert text to speech with the read-aloud voice (a cloud provider picked
 * in Settings, else the on-device engine). Returns a WAV audio buffer, or
 * null when there is no voice. A failure is null too, for the bots' voice
 * replies; `throwErrors` lets it through instead, so /api/tts/generate (and
 * `alma tts`) can say what the provider answered rather than a bare 500.
 */
export async function textToSpeech(text: string, opts: { throwErrors?: boolean; cloudFailed?: string } = {}): Promise<Buffer | null> {
    try {
        const maxChars = 4000;
        const inputText = text.length > maxChars ? text.substring(0, maxChars) + '...' : text;

        // Test-only (the contract suite, ALMA_TEST_AUTH_BASE): a voice file in
        // the sandbox home stands in for the engine, so a voice reply's send
        // can be checked; never set in the app.
        if (process.env.ALMA_TEST_AUTH_BASE) {
            const fake = path.join(os.homedir(), '.config', 'astra-app', 'tts', 'ct-voice.wav');
            if (fs.existsSync(fake)) return await fs.promises.readFile(fake);
        }
        const { synthesizeSpeechWav, canSynthesizeNow } = await import('../tts/sherpa/engine');
        // Only synthesize when a voice model is already on disk, so a bot reply
        // never blocks on a multi-hundred-MB download. Users install voices in
        // Settings → Text-to-Speech → Read Aloud.
        if (!(await canSynthesizeNow())) {
            debugLog('[TTS] no on-device voice model installed; skipping voice reply');
            return null;
        }
        return await synthesizeSpeechWav(inputText, undefined, opts.cloudFailed);
    } catch (err) {
        debugLog('[TTS] textToSpeech error:', err instanceof Error ? err.message : err);
        if (opts.throwErrors) throw err;
        return null;
    }
}
