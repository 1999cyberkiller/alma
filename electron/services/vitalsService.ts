/**
 * Alma's vitals: how she feels right now, for the apps to show on her face.
 *
 * Reads the same two systems the prompt does: the fatigue service
 * (tiredness from messages and the time of day) and the base emotion
 * that `alma emotion set-base` writes to ~/.config/astra-app/emotions/base.md.
 */

import * as fs from 'fs';
import * as os from 'os';
import * as path from 'path';
import { getFatigueStatus } from './fatigueService';

export interface AlmaVitals {
    fatigue: number; // 0-100
    level: 'awake' | 'tired' | 'sleepy' | 'sleeping';
    isNight: boolean;
    /** Free-form mood word from base.md; null once it has worn off. */
    mood: string | null;
    energy: number; // 0-10
    valence: number; // 0-10
    updated: string | null;
}

// Same lifetime the prompt gives the base emotion before it fades back to her default self.
const BASE_EMOTION_MAX_AGE = 6 * 60 * 60 * 1000;

function readBaseEmotion(): { mood: string | null; energy: number; valence: number; updated: string | null } {
    const fallback = { mood: null, energy: 7, valence: 7, updated: null };
    try {
        const file = path.join(os.homedir(), '.config', 'astra-app', 'emotions', 'base.md');
        if (!fs.existsSync(file)) return fallback;
        const m = fs.readFileSync(file, 'utf-8').match(/^---\n([\s\S]*?)\n---/);
        if (!m) return fallback;
        const meta: Record<string, string> = {};
        for (const line of m[1].split('\n')) {
            const i = line.indexOf(':');
            if (i > 0) meta[line.slice(0, i).trim()] = line.slice(i + 1).trim();
        }
        const updated = meta.updated || null;
        const age = updated ? Date.now() - new Date(updated).getTime() : 0;
        if (updated && (!(age >= 0) || age > BASE_EMOTION_MAX_AGE)) return fallback;
        return {
            mood: meta.mood || null,
            energy: Number(meta.energy ?? 7) || 0,
            valence: Number(meta.valence ?? 7) || 0,
            updated,
        };
    } catch {
        return fallback;
    }
}

export function getVitals(): AlmaVitals {
    let fatigue = 0;
    let level: AlmaVitals['level'] = 'awake';
    let isNight = false;
    try {
        const s = getFatigueStatus();
        fatigue = s.fatigue;
        level = s.level;
        isNight = s.isNight;
    } catch {
        // fatigue system is optional
    }
    return { fatigue, level, isNight, ...readBaseEmotion() };
}
