import { execFile } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import os from 'node:os';
import https from 'node:https';
import { promisify } from 'node:util';

const execFileAsync = promisify(execFile);

export interface WorktrunkRuntimeStatus {
    installed: boolean;
    installing: boolean;
    version?: string;
    path?: string;
    error?: string;
    progress?: string;
}

export interface WorktrunkInstallOptions {
    version?: string;
    forceReinstall?: boolean;
}

type StatusCallback = (status: WorktrunkRuntimeStatus) => void;

// Latest stable version
const DEFAULT_VERSION = '0.14.2';

// Get the Alma bin directory for managed binaries
function getAlmaBinDir(): string {
    return path.join(os.homedir(), '.astra-app', 'bin');
}

// Get the platform-specific binary name
function getBinaryName(): string {
    return process.platform === 'win32' ? 'wt.exe' : 'wt';
}

// Get the managed worktrunk path
function getManagedWorktrunkPath(): string {
    return path.join(getAlmaBinDir(), getBinaryName());
}

// Get the GitHub release asset name for the current platform
function getReleaseAssetName(): string {
    const platform = process.platform;
    const arch = process.arch;

    if (platform === 'darwin') {
        if (arch === 'arm64') {
            return `wt-aarch64-apple-darwin.tar.gz`;
        }
        return `wt-x86_64-apple-darwin.tar.gz`;
    } else if (platform === 'linux') {
        if (arch === 'arm64') {
            return `wt-aarch64-unknown-linux-gnu.tar.gz`;
        }
        return `wt-x86_64-unknown-linux-gnu.tar.gz`;
    } else if (platform === 'win32') {
        return `wt-x86_64-pc-windows-msvc.zip`;
    }

    throw new Error(`Unsupported platform: ${platform}-${arch}`);
}

// Download a file with redirect following
function downloadFile(url: string): Promise<Buffer> {
    return new Promise((resolve, reject) => {
        const chunks: Buffer[] = [];

        const request = (currentUrl: string, redirectCount = 0) => {
            if (redirectCount > 5) {
                reject(new Error('Too many redirects'));
                return;
            }

            https
                .get(currentUrl, { headers: { 'User-Agent': 'Alma-App' } }, response => {
                    // Handle redirects
                    if (response.statusCode === 301 || response.statusCode === 302) {
                        const location = response.headers.location;
                        if (location) {
                            request(location, redirectCount + 1);
                            return;
                        }
                    }

                    if (response.statusCode !== 200) {
                        reject(new Error(`Download failed with status ${response.statusCode}`));
                        return;
                    }

                    response.on('data', chunk => chunks.push(chunk));
                    response.on('end', () => resolve(Buffer.concat(chunks)));
                    response.on('error', reject);
                })
                .on('error', reject);
        };

        request(url);
    });
}

// Extract tar.gz file
async function extractTarGz(buffer: Buffer, destDir: string, binaryName: string): Promise<string> {
    const { x } = await import('tar');

    // Create a temporary file for the tar.gz
    const tempFile = path.join(os.tmpdir(), `worktrunk-${Date.now()}.tar.gz`);
    fs.writeFileSync(tempFile, buffer);

    try {
        // Extract the tar.gz
        await x({
            file: tempFile,
            cwd: destDir,
            filter: (p: string) => p === binaryName || p.endsWith(`/${binaryName}`),
        });

        // The binary might be extracted directly or in a subdirectory
        const directPath = path.join(destDir, binaryName);
        if (fs.existsSync(directPath)) {
            return directPath;
        }

        // Search for the binary in subdirectories
        const files = fs.readdirSync(destDir);
        for (const file of files) {
            const subPath = path.join(destDir, file, binaryName);
            if (fs.existsSync(subPath)) {
                // Move to the main bin dir
                fs.renameSync(subPath, directPath);
                // Clean up the subdirectory
                fs.rmSync(path.join(destDir, file), { recursive: true, force: true });
                return directPath;
            }
        }

        throw new Error('Binary not found in archive');
    } finally {
        // Clean up temp file
        fs.unlinkSync(tempFile);
    }
}

// Extract zip file (Windows)
async function extractZip(buffer: Buffer, destDir: string, binaryName: string): Promise<string> {
    const AdmZip = (await import('adm-zip')).default;
    const zip = new AdmZip(buffer);
    const entries = zip.getEntries();

    for (const entry of entries) {
        if (entry.entryName === binaryName || entry.entryName.endsWith(`/${binaryName}`) || entry.entryName.endsWith(`\\${binaryName}`)) {
            const destPath = path.join(destDir, binaryName);
            fs.writeFileSync(destPath, entry.getData());
            return destPath;
        }
    }

    // If not found with exact name, extract all and search
    zip.extractAllTo(destDir, true);

    const directPath = path.join(destDir, binaryName);
    if (fs.existsSync(directPath)) {
        return directPath;
    }

    throw new Error('Binary not found in archive');
}

class WorktrunkRuntimeManager {
    private status: WorktrunkRuntimeStatus = {
        installed: false,
        installing: false,
    };
    private callbacks = new Set<StatusCallback>();
    private cachedWorktrunkPath: string | null = null;

    /**
     * Get the Alma-managed worktrunk path
     */
    private getManagedPath(): string {
        return getManagedWorktrunkPath();
    }

    /**
     * Get common Worktrunk installation paths for the current platform (system-installed)
     */
    private getSystemWorktrunkPaths(): string[] {
        const homeDir = os.homedir();
        const paths: string[] = [];

        if (process.platform === 'win32') {
            paths.push(
                path.join(homeDir, '.cargo', 'bin', 'wt.exe'),
                path.join(homeDir, '.cargo', 'bin', 'git-wt.exe'),
                path.join(
                    process.env.LOCALAPPDATA || '',
                    'Microsoft',
                    'WinGet',
                    'Packages',
                    'max-sixty.worktrunk_Microsoft.Winget.Source_8wekyb3d8bbwe',
                    'wt.exe'
                )
            );
        } else {
            paths.push(path.join(homeDir, '.cargo', 'bin', 'wt'), '/usr/local/bin/wt', '/opt/homebrew/bin/wt', path.join(homeDir, '.local', 'bin', 'wt'));
        }

        return paths;
    }

    /**
     * Try to find Worktrunk in PATH using which/where command
     */
    private findWorktrunkInPath(): string | null {
        const names = process.platform === 'win32' ? ['git-wt.exe', 'wt.exe'] : ['wt'];
        const directories = (process.env.PATH || '').split(path.delimiter).filter(Boolean);
        for (const directory of directories) {
            for (const name of names) {
                const candidate = path.join(directory, name);
                if (!fs.existsSync(candidate)) continue;
                if (process.platform === 'win32' && candidate.toLowerCase().includes('windowsapps')) continue;
                return candidate;
            }
        }
        return null;
    }

    /**
     * Find Worktrunk binary path - checks Alma-managed location first, then system locations
     */
    getWorktrunkPath(): string | null {
        if (this.cachedWorktrunkPath && fs.existsSync(this.cachedWorktrunkPath)) {
            return this.cachedWorktrunkPath;
        }

        // 1. Check Alma-managed location first
        const managedPath = this.getManagedPath();
        if (fs.existsSync(managedPath)) {
            this.cachedWorktrunkPath = managedPath;
            return managedPath;
        }

        // 2. Check PATH
        const pathWt = this.findWorktrunkInPath();
        if (pathWt) {
            this.cachedWorktrunkPath = pathWt;
            return pathWt;
        }

        // 3. Check common system installation paths
        for (const wtPath of this.getSystemWorktrunkPaths()) {
            if (fs.existsSync(wtPath)) {
                this.cachedWorktrunkPath = wtPath;
                return wtPath;
            }
        }

        return null;
    }

    /**
     * Get Worktrunk version
     */
    async getWorktrunkVersion(wtPath: string): Promise<string | null> {
        try {
            const { stdout } = await execFileAsync(wtPath, ['--version'], {
                encoding: 'utf8',
                timeout: 5_000,
                windowsHide: true,
            });
            const result = stdout.trim();
            // Output format: "wt 0.14.2" or similar
            const match = result.match(/(\d+\.\d+\.\d+)/);
            return match ? match[1] : result;
        } catch {
            return null;
        }
    }

    /**
     * Detect Worktrunk installation and update status
     */
    async detectInstallation(): Promise<WorktrunkRuntimeStatus> {
        const wtPath = this.getWorktrunkPath();

        if (wtPath) {
            const version = await this.getWorktrunkVersion(wtPath);
            this.status = {
                installed: true,
                installing: false,
                version: version || undefined,
                path: wtPath,
            };
        } else {
            this.status = {
                installed: false,
                installing: false,
            };
        }

        this.notifyCallbacks();
        return this.status;
    }

    /**
     * Get current status
     */
    getStatus(): WorktrunkRuntimeStatus {
        return { ...this.status };
    }

    /**
     * Install Worktrunk runtime by downloading binary to ~/.astra-app/bin/
     */
    async installWorktrunk(options: WorktrunkInstallOptions = {}): Promise<void> {
        if (this.status.installing) {
            throw new Error('Worktrunk installation is already in progress');
        }

        // Check if already installed (unless force reinstall)
        if (!options.forceReinstall) {
            const wtPath = this.getWorktrunkPath();
            if (wtPath) {
                this.status = {
                    installed: true,
                    installing: false,
                    path: wtPath,
                    version: (await this.getWorktrunkVersion(wtPath)) || undefined,
                };
                this.notifyCallbacks();
                return;
            }
        }

        this.status = {
            installed: false,
            installing: true,
            progress: 'Preparing installation...',
        };
        this.notifyCallbacks();

        try {
            const version = options.version || DEFAULT_VERSION;
            const assetName = getReleaseAssetName();
            const downloadUrl = `https://github.com/max-sixty/worktrunk/releases/download/v${version}/${assetName}`;

            // Ensure the bin directory exists
            const binDir = getAlmaBinDir();
            fs.mkdirSync(binDir, { recursive: true });

            // Download the archive
            this.status.progress = `Downloading Worktrunk v${version}...`;
            this.notifyCallbacks();

            const buffer = await downloadFile(downloadUrl);

            // Extract the binary
            this.status.progress = 'Extracting binary...';
            this.notifyCallbacks();

            const binaryName = getBinaryName();
            let binaryPath: string;

            if (assetName.endsWith('.tar.gz')) {
                binaryPath = await extractTarGz(buffer, binDir, binaryName);
            } else if (assetName.endsWith('.zip')) {
                binaryPath = await extractZip(buffer, binDir, binaryName);
            } else {
                throw new Error(`Unknown archive format: ${assetName}`);
            }

            // Make executable on Unix
            if (process.platform !== 'win32') {
                fs.chmodSync(binaryPath, 0o755);
            }

            // Clear cached path to force re-detection
            this.cachedWorktrunkPath = null;

            // Verify installation
            const wtPath = this.getWorktrunkPath();
            if (wtPath) {
                this.status = {
                    installed: true,
                    installing: false,
                    path: wtPath,
                    version: (await this.getWorktrunkVersion(wtPath)) || undefined,
                };
            } else {
                throw new Error('Installation completed but Worktrunk binary not found');
            }
        } catch (error) {
            this.status = {
                installed: false,
                installing: false,
                error: error instanceof Error ? error.message : 'Installation failed',
            };
        }

        this.notifyCallbacks();
    }

    /**
     * Subscribe to status changes
     */
    onStatusChange(callback: StatusCallback): () => void {
        this.callbacks.add(callback);
        return () => this.callbacks.delete(callback);
    }

    /**
     * Notify all callbacks of status change
     */
    private notifyCallbacks(): void {
        const status = this.getStatus();
        this.callbacks.forEach(cb => cb(status));
    }
}

// Singleton instance
export const worktrunkRuntime = new WorktrunkRuntimeManager();
