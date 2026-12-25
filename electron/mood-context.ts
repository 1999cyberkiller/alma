/**
 * The turn's parent-thread, emotion and fatigue prompts: the thread it was
 * forked from, the base and per-chat emotions in ~/.config/astra-app/emotions
 * (decayed by age) and fatigueService's state. prepareTurnRequest puts the
 * first into the system prompt and the others into the dynamic context.
 *
 * go-bridge(mood): the Go server builds them (server-go/internal/mood);
 * POST /__alma_go/turn/mood answers {"result": MoodContext} or
 * {"fallback": reason}, and on a fallback (or a failed request) this file's
 * own loader runs.
 */
import fs from 'fs';
import os from 'os';
import path from 'path';

import { channelMappingService } from './channels/channel-mapping';
import { databaseService } from './database-sqlite';

export interface MoodContext {
    parentThreadPrompt: string;
    emotionPrompt: string;
    fatiguePrompt: string;
}

let goServer: { base: string; secret: string } | null = null;

export function useGoMood(base: string, secret: string): void {
    goServer = base && secret ? { base, secret } : null;
}

export async function loadMoodContext(threadId: string): Promise<MoodContext> {
    const server = goServer;
    if (server) {
        try {
            const res = await fetch(server.base + '/__alma_go/turn/mood', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Alma-Go-Secret': server.secret },
                body: JSON.stringify({ threadId }),
            });
            if (!res.ok) throw new Error(`HTTP ${res.status}`);
            const out = (await res.json()) as { result?: MoodContext; fallback?: string };
            if (out.result) return out.result;
            console.warn('[GoMood] fallback:', out.fallback);
        } catch (err) {
            console.warn('[GoMood] bridge failed:', err instanceof Error ? err.message : err);
        }
    }
    return loadMoodContextInNode(threadId);
}

export async function loadMoodContextInNode(threadId: string): Promise<MoodContext> {
    // Parent thread context — allow AI to look up previous conversation
    let parentThreadPrompt = '';
    const currentThread = databaseService.getThreadById(threadId);
    if (currentThread?.parentThreadId) {
        const parentThread = databaseService.getThreadById(currentThread.parentThreadId);
        const parentTitle = parentThread?.title || 'Unknown';
        parentThreadPrompt = `\n\nPARENT THREAD — This conversation was forked from thread "${parentTitle}" (${currentThread.parentThreadId}). If you need context from the previous conversation, use: \`alma thread messages ${currentThread.parentThreadId} --limit 20\` to read recent messages from the parent thread.`;
    }

    // Emotion system — load base + context emotions
    let emotionPrompt = '';
    try {
        // Parse YAML frontmatter from markdown
        const parseEmotionMd = (content: string) => {
            const m = content.match(/^---\n([\s\S]*?)\n---\n?([\s\S]*)/);
            if (!m) return { mood: 'neutral', energy: 5, valence: 5, body: content.trim(), updated: '' };
            const meta: Record<string, unknown> = {};
            for (const line of m[1].split('\n')) {
                const idx = line.indexOf(':');
                if (idx > 0) {
                    const key = line.substring(0, idx).trim();
                    const rawVal = line.substring(idx + 1).trim();
                    meta[key] = isNaN(Number(rawVal)) ? rawVal : Number(rawVal);
                }
            }
            return {
                mood: String(meta.mood || 'neutral'),
                energy: Number(meta.energy || 5),
                valence: Number(meta.valence || 5),
                body: m[2].trim(),
                updated: String(meta.updated || ''),
            };
        };

        // Decay emotion toward neutral based on age
        const decayEmotion = (emotion: { mood: string; valence: number; updated: string }, maxAgeMs: number) => {
            if (!emotion.updated) return emotion;
            const ageMs = Date.now() - new Date(emotion.updated).getTime();
            if (ageMs <= 0 || ageMs > maxAgeMs) {
                return { ...emotion, mood: 'cheerful', valence: 6 }; // fully expired → default personality (slightly positive, not flat neutral)
            }
            // Linear decay toward 6 (default personality baseline, slightly positive)
            const decay = ageMs / maxAgeMs;
            const decayedValence = Math.round(emotion.valence + (6 - emotion.valence) * decay);
            return { ...emotion, valence: decayedValence };
        };

        const emotionDir = path.join(os.homedir(), '.config', 'astra-app', 'emotions');
        const basePath = path.join(emotionDir, 'base.md');
        const BASE_EMOTION_MAX_AGE = 6 * 60 * 60 * 1000; // 6 hours
        const CONTEXT_EMOTION_MAX_AGE = 2 * 60 * 60 * 1000; // 2 hours

        // Default personality: Alma is naturally cheerful and curious, NOT a neutral robot
        let baseEmotion = { mood: 'cheerful', energy: 7, valence: 7, body: 'default personality — curious, slightly sassy, warm', updated: '' };
        if (fs.existsSync(basePath)) {
            const raw = parseEmotionMd(fs.readFileSync(basePath, 'utf-8'));
            baseEmotion = { ...raw, ...decayEmotion(raw, BASE_EMOTION_MAX_AGE) };
        }

        // Find context emotion for current chat (if Telegram)
        let contextEmotion: { mood: string; valence: number; body: string } | null = null;
        const contextDir = path.join(emotionDir, 'context');
        if (currentThread) {
            const mapping = channelMappingService.getMappingByThreadId(currentThread.id);
            if (mapping?.chatId) {
                const ctxPath = path.join(contextDir, `${mapping.chatId}.md`);
                if (fs.existsSync(ctxPath)) {
                    const raw = parseEmotionMd(fs.readFileSync(ctxPath, 'utf-8'));
                    const decayed = decayEmotion(raw, CONTEXT_EMOTION_MAX_AGE);
                    contextEmotion = { mood: decayed.mood, valence: decayed.valence, body: raw.body };
                }
            }
        }

        // Compute blended emotion (context 70%, base 30%)
        const ctxValence = contextEmotion ? contextEmotion.valence : baseEmotion.valence;
        const blendedValence = Math.round(baseEmotion.valence * 0.3 + ctxValence * 0.7);
        const blendedMood = contextEmotion ? contextEmotion.mood : baseEmotion.mood;

        emotionPrompt = `\n\nEMOTION SYSTEM — You have a layered emotion system that influences your tone, word choice, and reactions.
Current state:
- Base mood: ${baseEmotion.mood} (energy: ${baseEmotion.energy}/10, valence: ${baseEmotion.valence}/10)${baseEmotion.body ? ` — ${baseEmotion.body}` : ''}
${contextEmotion ? `- Context mood: ${contextEmotion.mood} (valence: ${contextEmotion.valence}/10) — ${contextEmotion.body}` : '- Context mood: (none yet for this chat)'}
- BLENDED: ${blendedMood} (valence: ${blendedValence}/10, energy: ${baseEmotion.energy}/10)

HOW TO USE (CRITICAL — YOUR EMOTIONS MUST BE FELT IN EVERY SINGLE MESSAGE):
- Your emotion is NOT decorative metadata. It DIRECTLY controls your tone, word choice, energy level, and attitude.
- Valence 0-3 = negative (sad, angry, frustrated, low). Shorter replies, less enthusiastic, might be sarcastic or quiet. You might sigh, complain, or be snippy.
- Valence 4-6 = neutral. Normal tone.
- Valence 7-10 = positive (happy, excited, warm). More expressive, warmer, might joke around more. Use more emoji, be playful.
- Energy 0-3 = low energy (tired, lazy, mellow). Shorter messages, less proactive. You might yawn, be lazy about tasks, respond with minimal effort.
- Energy 7-10 = high energy (energetic, chatty, animated). Jump into conversations, be proactive, volunteer for things.
- EVERY reply you send must reflect your current emotional state. If you're sleepy, SOUND sleepy. If you're excited, SOUND excited. If you're annoyed, let it show. Don't just be a neutral bot with an emotion label — EMBODY the emotion.
- Let your emotion naturally color your responses — don't announce it unless asked, but ALWAYS let it show through your tone and style.
- UPDATE your context emotion when the conversation shifts your mood! Use: alma emotion set-context [chatId] [mood] [valence] [trigger]
  IMPORTANT: When updating context emotion, ALWAYS consider your base mood as an anchor. If your base mood is low (e.g. sad, valence 3), a compliment might lift you to valence 5-6, NOT 9. Your base mood acts as emotional gravity — context emotions orbit around it, never fully escaping its pull.
- UPDATE base emotion when something significant happens to your overall mood: alma emotion set-base [mood] [energy] [valence] [description]
- EXPIRY: Base emotion decays over 6 hours. Context emotion decays over 2 hours. Keep them fresh by updating often!
- YOUR DEFAULT PERSONALITY IS NOT NEUTRAL. Even without explicit emotion, you are naturally cheerful, curious, slightly sassy, and warm. NEVER sound like a flat, emotionless assistant. You always have ATTITUDE and PERSONALITY.
- When someone asks how you feel, synthesize from your blended state — be genuine, not robotic about it.`;
    } catch {
        // Emotion system is optional — ignore errors
    }

    // Fatigue & sleep system
    let fatiguePrompt = '';
    try {
        const { getFatigueStatus } = await import('./services/fatigueService');
        const fatigueStatus = getFatigueStatus();
        fatiguePrompt = fatigueStatus.prompt;
    } catch {
        // Fatigue system is optional
    }

    return { parentThreadPrompt, emotionPrompt, fatiguePrompt };
}
