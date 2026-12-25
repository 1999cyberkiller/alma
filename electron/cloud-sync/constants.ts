import path from 'node:path';
import os from 'node:os';

export const CLOUD_SYNC_DIR_NAME = 'AstraSync';
export const CLOUD_SYNC_EVENTS_FILE = 'events.ndjson';
export const CLOUD_SYNC_SNAPSHOT_FILE = 'snapshot.json';

export function getDefaultCloudSyncDir(): string {
    // Default to OS-managed "cloud" Documents where possible.
    //
    // On macOS, if the user has enabled iCloud Drive -> Desktop & Documents,
    // the directory below will be cloud-synced automatically.
    //
    // On other platforms, fallback to the regular Documents folder.
    const home = os.homedir();
    if (process.platform === 'darwin') {
        return path.join(home, 'Library', 'Mobile Documents', 'com~apple~CloudDocs', 'Documents', CLOUD_SYNC_DIR_NAME);
    }

    return path.join(home, 'Documents', CLOUD_SYNC_DIR_NAME);
}
