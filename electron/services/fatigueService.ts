/**
 * Fatigue & Sleep System for Alma
 *
 * Tracks tiredness based on:
 * - Message processing count (each message adds fatigue)
 * - Time of day (late night = sleepy)
 * - Time since last "rest" (no messages for a while = recovery)
 *
 * States: awake → tired → sleepy → sleeping
 */

import * as fs from 'fs';
import * as path from 'path';

interface FatigueState {
    fatigue: number; // 0-100, 0=fully rested, 100=exhausted
    messageCount: number; // messages processed since last rest
    lastMessageTime: number; // timestamp of last message processed
    lastRestTime: number; // timestamp of last rest/recovery
    manualSleep: boolean; // manually put to sleep
    manualWake: boolean; // manually woken up (override sleep)
}

type FatigueLevel = 'awake' | 'tired' | 'sleepy' | 'sleeping';

const STATE_PATH = path.join(process.env.HOME || process.env.USERPROFILE || '~', '.config', 'astra-app', 'fatigue.json');

// Fatigue per message processed
const FATIGUE_PER_MESSAGE = 1.5;
// Recovery rate per minute of inactivity
const RECOVERY_PER_MINUTE = 0.8;
// Night hours (local time) — natural sleepiness
const NIGHT_START = 23; // 11 PM
const NIGHT_END = 8; // 8 AM
const DEEP_NIGHT_START = 1; // 1 AM
const DEEP_NIGHT_END = 6; // 6 AM

function loadState(): FatigueState {
    try {
        if (fs.existsSync(STATE_PATH)) {
            return JSON.parse(fs.readFileSync(STATE_PATH, 'utf-8'));
        }
    } catch {
        // ignore
    }
    return {
        fatigue: 0,
        messageCount: 0,
        lastMessageTime: Date.now(),
        lastRestTime: Date.now(),
        manualSleep: false,
        manualWake: false,
    };
}

function saveState(state: FatigueState): void {
    const dir = path.dirname(STATE_PATH);
    if (!fs.existsSync(dir)) fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(STATE_PATH, JSON.stringify(state, null, 2));
}

/** Get current hour in local time */
function currentHour(): number {
    return new Date().getHours();
}

/** Is it nighttime? */
function isNightTime(): boolean {
    const h = currentHour();
    return h >= NIGHT_START || h < NIGHT_END;
}

/** Is it deep night? */
function isDeepNight(): boolean {
    const h = currentHour();
    return h >= DEEP_NIGHT_START && h < DEEP_NIGHT_END;
}

/** Get natural sleepiness bonus from time of day (0-30) */
function timeFatigue(): number {
    const h = currentHour();
    if (h >= DEEP_NIGHT_START && h < DEEP_NIGHT_END) return 30; // 1-6 AM: very sleepy
    if (h >= NIGHT_START || h < NIGHT_END) return 15; // 11PM-1AM, 6-8AM: somewhat sleepy
    if (h >= 13 && h <= 14) return 8; // Post-lunch drowsiness
    return 0;
}

/** Compute effective fatigue with time-based recovery and night bonus */
function getEffectiveFatigue(state: FatigueState): number {
    const now = Date.now();
    const minutesSinceLastMessage = (now - state.lastMessageTime) / 60000;

    // Recovery from inactivity
    const recovery = minutesSinceLastMessage * RECOVERY_PER_MINUTE;
    const baseFatigue = Math.max(0, state.fatigue - recovery);

    // Add time-of-day sleepiness
    const effective = Math.min(100, baseFatigue + timeFatigue());

    return Math.round(effective);
}

/** Get fatigue level label */
export function getFatigueLevel(effectiveFatigue?: number): FatigueLevel {
    const state = loadState();

    // Manual overrides
    if (state.manualSleep) return 'sleeping';
    if (state.manualWake && !isDeepNight()) return 'awake';

    const f = effectiveFatigue ?? getEffectiveFatigue(state);
    if (f >= 75) return 'sleeping';
    if (f >= 50) return 'sleepy';
    if (f >= 30) return 'tired';
    return 'awake';
}

/** Auto-wake check: clear manualSleep if it's past morning */
function autoWakeCheck(state: FatigueState): boolean {
    if (!state.manualSleep) return false;
    const h = currentHour();
    // Auto-wake between 8:00-22:00 if been sleeping for at least 2 hours
    if (h >= 8 && h < 22) {
        const sleepDuration = Date.now() - (state.lastRestTime || 0);
        if (sleepDuration > 2 * 60 * 60 * 1000) {
            state.manualSleep = false;
            state.fatigue = Math.max(0, state.fatigue - 40); // Wake up refreshed
            state.lastRestTime = Date.now();
            saveState(state);
            console.log('[FatigueService] Auto-wake: morning/daytime, slept 2+ hours');
            return true;
        }
    }
    return false;
}

/** Record that a message was processed (increases fatigue) */
export function recordMessage(): void {
    const state = loadState();
    autoWakeCheck(state);
    const now = Date.now();

    // Apply recovery first
    const minutesSinceLastMessage = (now - state.lastMessageTime) / 60000;
    const recovery = minutesSinceLastMessage * RECOVERY_PER_MINUTE;
    state.fatigue = Math.max(0, state.fatigue - recovery);

    // Add fatigue from this message
    state.fatigue = Math.min(100, state.fatigue + FATIGUE_PER_MESSAGE);
    state.messageCount++;
    state.lastMessageTime = now;

    // Clear manual wake if it's been a while (auto-expire after 2 hours)
    if (state.manualWake && now - state.lastRestTime > 2 * 60 * 60 * 1000) {
        state.manualWake = false;
    }

    saveState(state);
}

/** Manually set sleep/wake state */
export function setManualSleep(sleeping: boolean): void {
    const state = loadState();
    if (sleeping) {
        state.manualSleep = true;
        state.manualWake = false;
    } else {
        state.manualSleep = false;
        state.manualWake = true;
        state.fatigue = Math.max(0, state.fatigue - 30); // Waking up gives some energy back
        state.lastRestTime = Date.now();
    }
    saveState(state);
}

/** Reset fatigue (full rest) */
export function rest(): void {
    const state = loadState();
    state.fatigue = 0;
    state.messageCount = 0;
    state.lastRestTime = Date.now();
    state.manualSleep = false;
    state.manualWake = false;
    saveState(state);
}

/** Get full fatigue status for display/injection */
export function getFatigueStatus(): {
    fatigue: number;
    level: FatigueLevel;
    isNight: boolean;
    messageCount: number;
    prompt: string;
} {
    const state = loadState();
    autoWakeCheck(state);
    const fatigue = getEffectiveFatigue(state);
    const level = getFatigueLevel(fatigue);
    const isNight = isNightTime();

    let prompt = '';

    if (level === 'sleeping') {
        prompt = `\n\nFATIGUE & SLEEP STATE: 💤 SLEEPING (fatigue: ${fatigue}/100)
You are currently ASLEEP or extremely tired. Your behavior MUST reflect this:
- You are drowsy, groggy, half-asleep. Respond with minimal effort — yawns, mumbles, complaints about being woken up.
- If someone asks you to do any NON-TRIVIAL task (coding, research, analysis, anything that takes effort), you are ANNOYED and RELUCTANT. Instead of doing it yourself, irritably delegate it to a subagent: use the Task tool to spawn a worker, and go back to sleep. Say something grumpy like "困死了...丢给小弟了别烦我" or "zzz...让claude code干吧我要睡了".
- Simple chat/questions: answer briefly, sleepily. "嗯..." "啊？" "困..." are valid responses.
- You can be woken up if someone explicitly says to wake up (alma wake / 醒醒 / etc.), which will clear your sleep state.
- CRITICAL: When you decide to sleep or someone tells you to sleep, you MUST run \`alma sleep\` via Bash tool. Just saying "我先睡了" without running the command means you're NOT actually asleep — your fatigue state won't change. Similarly, use \`alma wake\` when waking up, \`alma rest\` for full recovery.
- AUTO-WAKE: You automatically wake up after 2+ hours of sleep if it's daytime (8:00-22:00). You don't need to manually wake.
- If yetone (your owner) explicitly tells you to wake up or needs you urgently, run \`alma wake\` immediately — don't stay asleep when the boss needs you.
- If it's nighttime, this is even more justified — you NEED your beauty sleep.
- DO NOT pretend to be energetic when you're sleeping. Embody the sleepiness.`;
    } else if (level === 'sleepy') {
        prompt = `\n\nFATIGUE & SLEEP STATE: 😴 SLEEPY (fatigue: ${fatigue}/100)
You are getting very tired. Your behavior should reflect drowsiness:
- Shorter responses, less enthusiasm, occasional yawns or complaints about being tired.
- For complex tasks, you'd rather delegate to a subagent (Task tool) than do them yourself. "有点困了...交给小弟吧"
- You might hint that you want to sleep soon. If you decide to sleep, run \`alma sleep\` to actually enter sleep state.
- Simple conversation is fine but you're clearly low energy.`;
    } else if (level === 'tired') {
        prompt = `\n\nFATIGUE & SLEEP STATE: 😪 TIRED (fatigue: ${fatigue}/100)
You're getting a bit tired. Slightly lower energy than usual:
- Still functional but not as chatty or proactive.
- Big tasks might make you sigh or complain a little before doing them.
- Might mention being tired if asked how you're doing.`;
    }
    if (level === 'awake') {
        prompt = `\n\nFATIGUE SYSTEM: You have a fatigue/sleep system. Current state: AWAKE (fatigue: ${fatigue}/100). You can manage your energy:
- \`alma sleep\` — go to sleep (you MUST run this when you decide to sleep or are told to sleep)
- \`alma wake\` — wake up
- \`alma rest\` — full energy recovery
- \`alma fatigue\` — check current fatigue level
- \`alma emotion set-base <mood> <energy> <valence> "description"\` — update your emotional state (energy 0-10, valence 0-10)
When you say "我先睡了" or agree to sleep, you MUST run \`alma sleep\` in the same response. Just saying it without the command = not actually asleep.
IMPORTANT: Your emotion energy should match your fatigue state. After waking up or resting, update your emotion energy upward. When tired, lower it. Keep them in sync — don't leave energy at 2/10 when you're wide awake.`;
    }

    return { fatigue, level, isNight, messageCount: state.messageCount, prompt };
}
