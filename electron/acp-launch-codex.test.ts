import { mkdirSync, mkdtempSync, symlinkSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { afterEach, describe, expect, it } from 'vitest';
import { BUILTIN_ACP_AGENTS, clearAcpProbeCaches, codexAcpAuthMethodId, codexAcpFlavor, resolveAcpLaunch } from './acp-launch';

// Codex ACP: the npx fallback ran a bare `@zed-industries/codex-acp`, so a
// stale 0.16.0 in ~/.astra-app/npm-cache/_npx kept running — deprecated, and
// exiting on start when ~/.codex/config.toml sets reasoning effort "max".

describe('codex-acp launch', () => {
    const savedPath = process.env.PATH;
    afterEach(() => {
        process.env.PATH = savedPath;
        clearAcpProbeCaches();
    });

    it.skipIf(process.platform === 'win32')('falls back to the maintained adapter at its latest release', () => {
        process.env.PATH = mkdtempSync(path.join(os.tmpdir(), 'acp-empty-'));
        clearAcpProbeCaches();
        const launch = resolveAcpLaunch('codex-acp');
        expect(launch.launcher).toBe('npx');
        expect(launch.args).toEqual(['-y', '@agentclientprotocol/codex-acp@latest']);
        expect(BUILTIN_ACP_AGENTS['codex-acp'].installHint).toBe('npm install -g @agentclientprotocol/codex-acp');
    });

    it.skipIf(process.platform === 'win32')("skips a global install of Zed's deprecated adapter, which has no Fast mode", () => {
        const root = mkdtempSync(path.join(os.tmpdir(), 'acp-legacy-'));
        const pkg = path.join(root, 'lib', 'node_modules', '@zed-industries', 'codex-acp', 'bin');
        mkdirSync(pkg, { recursive: true });
        writeFileSync(path.join(pkg, 'codex-acp.js'), '#!/usr/bin/env node\n', { mode: 0o755 });
        mkdirSync(path.join(root, 'bin'));
        symlinkSync(path.join(pkg, 'codex-acp.js'), path.join(root, 'bin', 'codex-acp'));
        process.env.PATH = path.join(root, 'bin');
        clearAcpProbeCaches();
        const launch = resolveAcpLaunch('codex-acp');
        expect(launch.launcher).toBe('npx');
        expect(launch.args).toEqual(['-y', '@agentclientprotocol/codex-acp@latest']);
    });

    it.skipIf(process.platform === 'win32')('keeps a global install of the maintained adapter', () => {
        const root = mkdtempSync(path.join(os.tmpdir(), 'acp-current-'));
        const pkg = path.join(root, 'lib', 'node_modules', '@agentclientprotocol', 'codex-acp', 'dist');
        mkdirSync(pkg, { recursive: true });
        writeFileSync(path.join(pkg, 'index.js'), '#!/usr/bin/env node\n', { mode: 0o755 });
        mkdirSync(path.join(root, 'bin'));
        symlinkSync(path.join(pkg, 'index.js'), path.join(root, 'bin', 'codex-acp'));
        process.env.PATH = path.join(root, 'bin');
        clearAcpProbeCaches();
        const launch = resolveAcpLaunch('codex-acp');
        expect(launch.launcher).toBe('local');
    });

    it('other agents keep their unversioned npx spec', () => {
        expect(BUILTIN_ACP_AGENTS['claude-code-acp'].npxVersion).toBeUndefined();
    });
});

describe('codexAcpFlavor', () => {
    const none = () => '';
    it('reads an npx launch from its package spec', () => {
        expect(codexAcpFlavor('npx', ['-y', '@agentclientprotocol/codex-acp@latest'], none)).toBe('current');
        expect(codexAcpFlavor('npx', ['-y', '@zed-industries/codex-acp'], none)).toBe('legacy');
        expect(codexAcpFlavor('cmd.exe', ['/d', '/s', '/c', 'npx.cmd', '-y', '@agentclientprotocol/codex-acp@latest'], none)).toBe('current');
        expect(codexAcpFlavor('npx', ['-y', 'acp-extension-claude'], none)).toBeNull();
    });

    it('reads an installed bin from where it points', () => {
        expect(
            codexAcpFlavor(
                '/usr/local/bin/codex-acp',
                [],
                () => '/usr/local/lib/node_modules/@agentclientprotocol/codex-acp/dist/index.js\n#!/usr/bin/env node'
            )
        ).toBe('current');
        expect(codexAcpFlavor('/usr/local/bin/codex-acp', [], () => '/usr/local/lib/node_modules/@zed-industries/codex-acp/bin/codex-acp.js')).toBe('legacy');
        expect(codexAcpFlavor('C:\\npm\\node_modules\\@zed-industries\\codex-acp\\node_modules\\x\\bin\\codex-acp.exe', [], none)).toBe('legacy');
        expect(codexAcpFlavor('/opt/bin/codex-acp', [], none)).toBeNull();
        expect(codexAcpFlavor('/opt/bin/other-agent', [], () => '@agentclientprotocol/codex-acp')).toBeNull();
    });

    it.skipIf(process.platform === 'win32')('follows a real global-install symlink', () => {
        const root = mkdtempSync(path.join(os.tmpdir(), 'acp-flavor-'));
        const pkg = path.join(root, 'lib', 'node_modules', '@agentclientprotocol', 'codex-acp', 'dist');
        mkdirSync(pkg, { recursive: true });
        writeFileSync(path.join(pkg, 'index.js'), '#!/usr/bin/env node\n');
        mkdirSync(path.join(root, 'bin'));
        symlinkSync(path.join(pkg, 'index.js'), path.join(root, 'bin', 'codex-acp'));
        expect(codexAcpFlavor(path.join(root, 'bin', 'codex-acp'))).toBe('current');
    });
});

describe('codexAcpAuthMethodId', () => {
    const npxNew = ['npx', ['-y', '@agentclientprotocol/codex-acp@latest']] as const;
    it("maps Zed's ids to the new adapter's", () => {
        expect(codexAcpAuthMethodId('openai-api-key', npxNew[0], [...npxNew[1]])).toBe('api-key');
        expect(codexAcpAuthMethodId('codex-api-key', npxNew[0], [...npxNew[1]])).toBe('api-key');
        expect(codexAcpAuthMethodId('chatgpt', npxNew[0], [...npxNew[1]])).toBe('chat-gpt');
    });

    it('leaves the old adapter, unknown launches and other ids alone', () => {
        expect(codexAcpAuthMethodId('openai-api-key', 'npx', ['-y', '@zed-industries/codex-acp'])).toBe('openai-api-key');
        expect(codexAcpAuthMethodId('openai-api-key', '/opt/bin/codex-acp', [], () => '')).toBe('openai-api-key');
        expect(codexAcpAuthMethodId('oauth-personal', npxNew[0], [...npxNew[1]])).toBe('oauth-personal');
        expect(codexAcpAuthMethodId(undefined, npxNew[0], [...npxNew[1]])).toBeUndefined();
    });
});
