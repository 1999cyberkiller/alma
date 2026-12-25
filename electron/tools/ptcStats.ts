/**
 * Programmatic Tool Calling (PTC) — savings accumulator.
 *
 * Each time a `run_script` finishes, the tool results it consumed stayed inside
 * the sandbox and never entered the model's context — only the program's stdout
 * came back. The tokens we kept out of context are the "saved" tokens:
 *
 *   saved = (tokens of all tool results) - (tokens of the returned stdout)
 *
 * Persisted to a small JSON file in Alma's data dir (mirrors the RTK tracking
 * store), so it survives restarts without a DB migration.
 */

import fs from 'node:fs';
import path from 'node:path';
import os from 'node:os';

function getDataDir(): string {
    const platform = process.platform;
    if (platform === 'darwin') return path.join(os.homedir(), 'Library', 'Application Support', 'astra-app');
    if (platform === 'win32') return path.join(process.env.APPDATA || path.join(os.homedir(), 'AppData', 'Roaming'), 'astra-app');
    return path.join(process.env.XDG_DATA_HOME || path.join(os.homedir(), '.local', 'share'), 'astra-app');
}

const STATS_PATH = path.join(getDataDir(), 'ptc-stats.json');
// G3c step 4b: where the Go server records Node's runs (ptcStats.recordRun);
// set by server.ts from ALMA_GO_PTC_STATS_URL and the bridge secret.
let goStats: { url: string; secret: string } | null = null;

export function useGoPtcStats(url: string, secret: string): void {
    goStats = url && secret ? { url, secret } : null;
}

export interface PtcDayStats {
    date: string; // YYYY-MM-DD
    runs: number;
    toolCalls: number;
    savedTokens: number;
}

export interface PtcStatsData {
    totalRuns: number;
    totalToolCalls: number;
    totalResultTokens: number; // tokens of all tool results consumed inside sandboxes
    totalStdoutTokens: number; // tokens actually returned to the model
    totalSavedTokens: number; // max(0, result - stdout) summed per run
    daily: Record<string, PtcDayStats>;
    updatedAt: string;
}

function emptyData(): PtcStatsData {
    return {
        totalRuns: 0,
        totalToolCalls: 0,
        totalResultTokens: 0,
        totalStdoutTokens: 0,
        totalSavedTokens: 0,
        daily: {},
        updatedAt: new Date().toISOString(),
    };
}

export interface PtcRunRecord {
    toolCalls: number;
    resultTokens: number;
    stdoutTokens: number;
}

/** The file's mtime, or null when it is missing. */
function statsMtime(): number | null {
    try {
        return fs.statSync(STATS_PATH).mtimeMs;
    } catch {
        return null;
    }
}

class PtcStatsStore {
    private data: PtcStatsData | null = null;
    private mtime: number | null = null;

    // The Go server records its runs in the same file (server-go/internal/ptcstats
    // RecordRun, G3c step 4): the cache is good only while the file is the one read.
    private load(): PtcStatsData {
        const mtime = statsMtime();
        if (this.data && mtime === this.mtime) return this.data;
        this.mtime = mtime;
        let data: PtcStatsData;
        try {
            if (fs.existsSync(STATS_PATH)) {
                const parsed = JSON.parse(fs.readFileSync(STATS_PATH, 'utf8'));
                data = { ...emptyData(), ...parsed, daily: parsed.daily ?? {} };
            } else {
                data = emptyData();
            }
        } catch {
            data = emptyData();
        }
        this.data = data;
        return data;
    }

    private persist(): void {
        if (!this.data) return;
        try {
            fs.mkdirSync(path.dirname(STATS_PATH), { recursive: true });
            // Atomic, as the Go server writes it: a reader never sees half a file.
            const tmp = `${STATS_PATH}.${process.pid}.tmp`;
            fs.writeFileSync(tmp, JSON.stringify(this.data), 'utf8');
            fs.renameSync(tmp, STATS_PATH);
            this.mtime = statsMtime();
        } catch (err) {
            console.error('[PTC] Failed to persist stats:', err);
        }
    }

    private pending: Promise<void> = Promise.resolve();

    /**
     * G3c step 4b: under the Go server (ALMA_GO_PTC_STATS_URL) the run is
     * recorded there (server-go/internal/ptcstats ServeRecord), so one process
     * writes the file; a failed post writes it here. flush() waits for the
     * posts made so far.
     */
    recordRun(rec: PtcRunRecord): void {
        const go = goStats;
        if (go) {
            this.pending = this.pending.then(async () => {
                try {
                    const res = await fetch(go.url, {
                        method: 'POST',
                        headers: { 'Content-Type': 'application/json', 'X-Alma-Go-Secret': go.secret },
                        body: JSON.stringify({ toolCalls: rec.toolCalls, resultTokens: rec.resultTokens, stdoutTokens: rec.stdoutTokens }),
                        signal: AbortSignal.timeout(5000),
                    });
                    if (res.status === 204) return;
                    console.warn(`[PTC] Go stats record answered ${res.status}; writing here`);
                } catch (err) {
                    console.warn('[PTC] Go stats record failed; writing here:', err);
                }
                this.recordLocal(rec);
            });
            return;
        }
        this.recordLocal(rec);
    }

    flush(): Promise<void> {
        return this.pending;
    }

    private recordLocal(rec: PtcRunRecord): void {
        const data = this.load();
        const saved = Math.max(0, rec.resultTokens - rec.stdoutTokens);
        const date = new Date().toISOString().slice(0, 10);

        data.totalRuns += 1;
        data.totalToolCalls += rec.toolCalls;
        data.totalResultTokens += rec.resultTokens;
        data.totalStdoutTokens += rec.stdoutTokens;
        data.totalSavedTokens += saved;

        const day = data.daily[date] ?? { date, runs: 0, toolCalls: 0, savedTokens: 0 };
        day.runs += 1;
        day.toolCalls += rec.toolCalls;
        day.savedTokens += saved;
        data.daily[date] = day;

        data.updatedAt = new Date().toISOString();
        this.persist();
    }

    get(): Omit<PtcStatsData, 'daily'> & { daily: PtcDayStats[] } {
        const data = this.load();
        const daily = Object.values(data.daily).sort((a, b) => (a.date < b.date ? 1 : -1));
        return { ...data, daily };
    }
}

export const ptcStats = new PtcStatsStore();
