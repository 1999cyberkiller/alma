import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import express from 'express';
import type { Server } from 'node:http';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import path from 'node:path';
import { findComputer, registerHerdrComputerRoutes, remoteBody, type ComputerHost } from './computers';
import { parseHerdrChats } from '../../shared/lib/herdr/taskCards';

const run = promisify(execFile);
const HOME_PC = 'aaaaaaaaaaaaaaaa';

describe('findComputer', () => {
    const all = [
        { id: HOME_PC, label: 'Home PC', state: 'ready' },
        { id: 'bbbbbbbbbbbbbbbb', label: 'Studio Mac', state: 'idle' },
    ];
    it('by id, name, or the one name that contains it', () => {
        expect(findComputer(all, HOME_PC)?.label).toBe('Home PC');
        expect(findComputer(all, 'home pc')?.id).toBe(HOME_PC);
        expect(findComputer(all, 'studio')?.id).toBe('bbbbbbbbbbbbbbbb');
        expect(findComputer(all, 'o')).toBeUndefined(); // both
        expect(findComputer(all, '')).toBeUndefined();
    });
    it("drops this conversation's ids from what goes to the other computer", () => {
        expect(remoteBody({ text: 'x', thread_id: 't', message_id: 'm' })).toEqual({ text: 'x' });
    });
});

// The CLI, the server's routes and the desktop app's ops end to end, with a
// fake app on the host socket.
describe('astra-app herdr --computer', () => {
    let server: Server;
    let base: string;
    const calls: { op: string; body: Record<string, unknown> }[] = [];
    let connected = true;
    const host: ComputerHost = {
        isConnected: () => connected,
        request: async (op, body) => {
            calls.push({ op, body: body as Record<string, unknown> });
            if (op === 'herdr-computers')
                return {
                    status: 200,
                    body: {
                        computers: [
                            { id: HOME_PC, label: 'Home PC', state: 'ready' },
                            { id: 'bbbbbbbbbbbbbbbb', label: 'Studio Mac', state: 'idle' },
                        ],
                    },
                };
            const b = body as { path: string };
            if (b.path === '/api/herdr/workspaces')
                return { status: 200, body: { workspaces: [{ workspace_id: 'w1', label: 'game', folder: '/home/me/game', chats: [] }] } };
            return {
                status: 200,
                body: {
                    result: { pane_id: 'w1:p3', agent: 'codex', workspace: 'game', reused: false, cwd: '/home/me/game' },
                    line: 'Herdr chat started: w1:p3 [codex] in "game"',
                    followed: false,
                },
            };
        },
    };
    beforeAll(async () => {
        const app = express();
        app.use(express.json());
        registerHerdrComputerRoutes(app, host);
        await new Promise<void>(resolve => {
            server = app.listen(0, '127.0.0.1', () => resolve());
        });
        base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
    });
    afterAll(async () => {
        await new Promise<void>(resolve => server.close(() => resolve()));
    });
    const alma = (...args: string[]) =>
        run(process.execPath, [path.resolve('bin/alma'), 'herdr', ...args], {
            env: { ...process.env, ALMA_API_URL: base, ALMA_THREAD_ID: 'thread-here', ALMA_MESSAGE_ID: 'msg-here' },
        });

    it('lists the computers', async () => {
        const { stdout } = await alma('computers');
        expect(stdout).toContain(`${HOME_PC}  "Home PC"  connected`);
        expect(stdout).toContain('"Studio Mac"  not connected yet');
    });

    it("lists that computer's workspaces", async () => {
        calls.length = 0;
        const { stdout } = await alma('workspaces', '--computer', 'home');
        expect(stdout).toContain('w1  "game"');
        expect(calls.at(-1)).toEqual({ op: 'herdr-remote', body: { host: HOME_PC, method: 'GET', path: '/api/herdr/workspaces' } });
    });

    it('opens a chat there, and the card names the computer', async () => {
        calls.length = 0;
        const { stdout } = await alma('new', '--computer', 'Home PC', '--cwd', `${process.env.HOME}/game`, 'build it');
        const sent = calls.at(-1)!.body;
        expect(sent.path).toBe('/api/herdr/task');
        expect(sent.method).toBe('POST');
        // Not this conversation's ids, and the shell's ~ handed over as ~.
        expect(sent.body).toEqual({ cwd: '~/game', text: 'build it' });
        const lines = stdout.trimEnd().split('\n');
        expect(lines[0]).toBe(`✅ Herdr chat started: w1:p3 [codex] in "game" on "Home PC" (${HOME_PC})`);
        expect(lines.at(-1)).toBe(lines[0]);
        expect(parseHerdrChats(stdout)).toEqual([{ paneId: 'w1:p3', agent: 'codex', workspace: 'game', reused: false }]);
    });

    it('refuses an unknown computer and follow', async () => {
        await expect(alma('workspaces', '--computer', 'nas')).rejects.toMatchObject({ stderr: expect.stringContaining('no computer matches "nas"') });
        await expect(alma('follow', '--pane', 'w1:p3', '--computer', 'home', 'x')).rejects.toMatchObject({ stderr: expect.stringContaining('not_supported') });
    });

    it('says so when the desktop app is not there', async () => {
        connected = false;
        await expect(alma('computers')).rejects.toMatchObject({ stderr: expect.stringContaining('computers_unavailable') });
        connected = true;
    });
});
