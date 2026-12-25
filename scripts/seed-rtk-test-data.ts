/**
 * Seed test data into Alma's RTK tracking database.
 *
 * Usage:
 *   npx tsx scripts/seed-rtk-test-data.ts
 *
 * This creates the database at the same path that rtkBridge.ts uses,
 * and fills it with realistic-looking command entries so you can test
 * the Token Savings settings page.
 */

import Database from 'better-sqlite3';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

// Same logic as rtkBridge.ts getRtkDbPath()
function getRtkDbPath(): string {
    const platform = process.platform;
    let dataDir: string;
    if (platform === 'darwin') {
        dataDir = path.join(os.homedir(), 'Library', 'Application Support', 'astra-app');
    } else if (platform === 'win32') {
        dataDir = path.join(process.env.APPDATA || path.join(os.homedir(), 'AppData', 'Roaming'), 'astra-app');
    } else {
        dataDir = path.join(process.env.XDG_DATA_HOME || path.join(os.homedir(), '.local', 'share'), 'astra-app');
    }
    return path.join(dataDir, 'rtk-tracking.db');
}

const dbPath = getRtkDbPath();
const dbDir = path.dirname(dbPath);

// Ensure directory exists
fs.mkdirSync(dbDir, { recursive: true });

console.log(`Creating RTK test database at: ${dbPath}`);

const db = new Database(dbPath);
db.pragma('journal_mode = WAL');

// Create table (same schema as RTK)
db.exec(`
    CREATE TABLE IF NOT EXISTS commands (
        id INTEGER PRIMARY KEY,
        timestamp TEXT NOT NULL,
        original_cmd TEXT NOT NULL,
        rtk_cmd TEXT NOT NULL,
        project_path TEXT DEFAULT '',
        input_tokens INTEGER NOT NULL,
        output_tokens INTEGER NOT NULL,
        saved_tokens INTEGER NOT NULL,
        savings_pct REAL NOT NULL,
        exec_time_ms INTEGER DEFAULT 0
    );
    CREATE INDEX IF NOT EXISTS idx_timestamp ON commands(timestamp);
    CREATE INDEX IF NOT EXISTS idx_project_path_timestamp ON commands(project_path, timestamp);
`);

// Clear existing test data
db.exec('DELETE FROM commands');

const insert = db.prepare(`
    INSERT INTO commands (timestamp, original_cmd, rtk_cmd, project_path, input_tokens, output_tokens, saved_tokens, savings_pct, exec_time_ms)
    VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
`);

// Sample commands with realistic token profiles
const commandProfiles = [
    { cmd: 'git status', savings: [60, 85], tokens: [200, 800], time: [50, 200] },
    { cmd: 'git diff', savings: [40, 75], tokens: [500, 5000], time: [80, 500] },
    { cmd: 'git log --oneline -20', savings: [50, 70], tokens: [300, 1200], time: [40, 150] },
    { cmd: 'ls -la', savings: [55, 80], tokens: [150, 600], time: [20, 80] },
    { cmd: 'npm run build', savings: [65, 90], tokens: [1000, 8000], time: [2000, 10000] },
    { cmd: 'pnpm install', savings: [70, 92], tokens: [800, 6000], time: [1500, 8000] },
    { cmd: 'find . -name "*.ts"', savings: [45, 75], tokens: [200, 3000], time: [100, 600] },
    { cmd: 'cat package.json', savings: [20, 50], tokens: [100, 400], time: [10, 50] },
    { cmd: 'tree -L 2', savings: [60, 85], tokens: [300, 2000], time: [30, 150] },
    { cmd: 'cargo build', savings: [70, 95], tokens: [2000, 15000], time: [3000, 20000] },
    { cmd: 'grep -r "TODO" src/', savings: [30, 65], tokens: [200, 1500], time: [50, 300] },
    { cmd: 'docker ps', savings: [50, 75], tokens: [100, 500], time: [80, 300] },
    { cmd: 'tsc --noEmit', savings: [55, 85], tokens: [500, 5000], time: [1000, 5000] },
    { cmd: 'eslint src/', savings: [60, 88], tokens: [800, 6000], time: [1000, 8000] },
];

function rand(min: number, max: number): number {
    return Math.floor(Math.random() * (max - min + 1)) + min;
}

function randFloat(min: number, max: number): number {
    return Math.random() * (max - min) + min;
}

// Generate 30 days of data
const now = new Date();
let totalInserted = 0;

const insertMany = db.transaction(() => {
    for (let dayOffset = 29; dayOffset >= 0; dayOffset--) {
        const day = new Date(now);
        day.setDate(day.getDate() - dayOffset);

        // More commands on recent days, fewer on weekends
        const dayOfWeek = day.getDay();
        const isWeekend = dayOfWeek === 0 || dayOfWeek === 6;
        const commandsToday = isWeekend ? rand(2, 8) : rand(5, 25);

        for (let i = 0; i < commandsToday; i++) {
            const profile = commandProfiles[rand(0, commandProfiles.length - 1)];
            const inputTokens = rand(profile.tokens[0], profile.tokens[1]);
            const savingsPct = randFloat(profile.savings[0], profile.savings[1]);
            const savedTokens = Math.round(inputTokens * (savingsPct / 100));
            const outputTokens = inputTokens - savedTokens;
            const execTimeMs = rand(profile.time[0], profile.time[1]);

            // Random time during the day (8am - 11pm)
            const hour = rand(8, 23);
            const minute = rand(0, 59);
            const second = rand(0, 59);
            const timestamp = new Date(day);
            timestamp.setHours(hour, minute, second);

            insert.run(
                timestamp.toISOString(),
                profile.cmd,
                `rtk ${profile.cmd}`,
                '/Users/me/workspace/projects/alma',
                inputTokens,
                outputTokens,
                savedTokens,
                Math.round(savingsPct * 100) / 100,
                execTimeMs
            );
            totalInserted++;
        }
    }
});

insertMany();

console.log(`Inserted ${totalInserted} test commands over 30 days.`);
console.log('Done! Start Alma and go to Settings → Token Savings to see the dashboard.');

db.close();
