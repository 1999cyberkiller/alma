/**
 * Cloud Sync Service (Experimental)
 *
 * Syncs settings and partial data to a local directory that is expected to be
 * cloud-synced by the OS (e.g. iCloud Drive on macOS).
 *
 * Architecture:
 *  - Append-only event log  (`events.ndjson`)
 *  - Periodic full snapshot  (`snapshot.json`)
 *  - A simple JSON config persisted in the alma config dir
 */

import fs from 'node:fs';
import path from 'node:path';
import os from 'node:os';
import { databaseService } from '../database-sqlite';
import { getDefaultCloudSyncDir, CLOUD_SYNC_SNAPSHOT_FILE } from './constants';

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

export interface CloudSyncState {
    enabled: boolean;
    syncDir: string;
    lastSnapshotAt: string | null;
}

interface CloudSyncConfig {
    enabled: boolean;
    syncDir: string;
    lastSnapshotAt: string | null;
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

const ALMA_CONFIG_DIR = path.join(os.homedir(), '.config', 'astra-app');
const CLOUD_SYNC_CONFIG_PATH = path.join(ALMA_CONFIG_DIR, 'cloud-sync.json');

function readConfig(): CloudSyncConfig {
    try {
        if (fs.existsSync(CLOUD_SYNC_CONFIG_PATH)) {
            const raw = fs.readFileSync(CLOUD_SYNC_CONFIG_PATH, 'utf-8');
            return JSON.parse(raw) as CloudSyncConfig;
        }
    } catch {
        // Corrupted config — reset to defaults
    }
    return {
        enabled: false,
        syncDir: getDefaultCloudSyncDir(),
        lastSnapshotAt: null,
    };
}

function writeConfig(config: CloudSyncConfig): void {
    fs.mkdirSync(path.dirname(CLOUD_SYNC_CONFIG_PATH), { recursive: true });
    fs.writeFileSync(CLOUD_SYNC_CONFIG_PATH, JSON.stringify(config, null, 2), 'utf-8');
}

// ---------------------------------------------------------------------------
// Service
// ---------------------------------------------------------------------------

class CloudSyncService {
    private config: CloudSyncConfig;

    constructor() {
        this.config = readConfig();
    }

    /** Called once when the API server boots. */
    start(): void {
        // Reload config in case it was changed externally
        this.config = readConfig();
        if (this.config.enabled) {
            console.log('[CloudSync] Service started — sync dir:', this.config.syncDir);
        } else {
            console.log('[CloudSync] Service loaded (disabled)');
        }
    }

    getState(): CloudSyncState {
        // The Go server (server-go/internal/cloudsync) also writes the config
        // file: it, not a boot-time copy, is the source of truth.
        this.config = readConfig();
        return {
            enabled: this.config.enabled,
            syncDir: this.config.syncDir,
            lastSnapshotAt: this.config.lastSnapshotAt,
        };
    }

    setSyncDir(dir: string): void {
        this.config = readConfig(); // see getState()
        this.config.syncDir = dir;
        writeConfig(this.config);
    }

    setEnabled(enabled: boolean): CloudSyncState {
        this.config = readConfig(); // see getState()
        this.config.enabled = enabled;
        writeConfig(this.config);
        if (enabled) {
            console.log('[CloudSync] Enabled — sync dir:', this.config.syncDir);
        } else {
            console.log('[CloudSync] Disabled');
        }
        return this.getState();
    }

    /**
     * Write a full snapshot of the current settings to the sync directory.
     */
    async pushSnapshot(): Promise<void> {
        this.config = readConfig(); // see getState()
        if (!this.config.enabled) {
            throw new Error('Cloud sync is not enabled');
        }

        const syncDir = this.config.syncDir;
        fs.mkdirSync(syncDir, { recursive: true });

        // Gather data to snapshot
        const settingsResult = databaseService.getSettings();
        const snapshot: Record<string, unknown> = {
            version: 1,
            createdAt: new Date().toISOString(),
            settings: settingsResult ? JSON.parse(settingsResult.settingsData) : null,
        };

        const snapshotPath = path.join(syncDir, CLOUD_SYNC_SNAPSHOT_FILE);
        fs.writeFileSync(snapshotPath, JSON.stringify(snapshot, null, 2), 'utf-8');

        this.config.lastSnapshotAt = snapshot.createdAt as string;
        writeConfig(this.config);

        console.log('[CloudSync] Snapshot pushed to', snapshotPath);
    }
}

export const cloudSyncService = new CloudSyncService();
