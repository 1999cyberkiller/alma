import fs from 'fs';
import os from 'os';
import path from 'path';
import { afterEach, beforeEach, describe, expect, it } from 'vitest';
import type { BoardHerdrHost } from '../herdr';
import { BoardService } from './board';
import { IssueCli, issueCardId, type CliResult, type CliRunner } from './issues';
import { ProjectCli, columnFor, draftKey, itemRefFrom, optionFor, parseProjectRef, projectLinkFrom, projectProblem, reconcileItem, type ProjectOption } from './projects';

const opts = (...names: string[]): ProjectOption[] => names.map((name, i) => ({ id: `o${i + 1}`, name }));

// server-go/internal/board/projects_test.go checks the same vectors.
describe('columns and statuses', () => {
    const std = opts('Todo', 'In Progress', 'Done');
    it('maps the default names, case and spacing aside', () => {
        expect(optionFor(std, 'todo')?.name).toBe('Todo');
        expect(optionFor(opts('to-do', 'in_progress', 'DONE'), 'doing')?.name).toBe('in_progress');
        expect(optionFor(opts('To Do'), 'todo')?.name).toBe('To Do');
        // Review takes In progress's option when the project has no review status.
        expect(optionFor(std, 'review')?.name).toBe('In Progress');
        expect(optionFor(opts('Todo', 'In Progress', 'In Review', 'Done'), 'review')?.name).toBe('In Review');
        expect(columnFor(std, 'in progress')).toBe('doing');
        expect(columnFor(std, 'Backlog')).toBeNull();
        expect(columnFor(std, undefined)).toBeNull();
    });
    it('takes the board’s own names over the defaults', () => {
        const o = opts('Backlog', 'Building', 'QA', 'Shipped');
        const map = { todo: 'backlog', doing: 'Building', review: 'QA', done: 'Shipped' };
        expect(optionFor(o, 'todo')).toBeNull();
        expect(optionFor(o, 'todo', map)?.id).toBe('o1');
        expect(columnFor(o, 'qa', map)).toBe('review');
        expect(optionFor(o, 'done', { done: 'Gone' })).toBeNull();
    });
    it('lets the side that moved win, and the later move when both did', () => {
        const base = { status: 'Todo' };
        // Only the item moved.
        expect(reconcileItem('todo', base, { status: 'Done' }, std)).toEqual({ act: 'move', column: 'done' });
        // Only the card moved.
        expect(reconcileItem('done', { ...base, movedAt: '2026-12-11T10:00:00Z' }, { status: 'Todo', statusAt: '2026-12-11T11:00:00Z' }, std)).toEqual({ act: 'push', option: std[2] });
        // Both: the later wins.
        expect(reconcileItem('done', { ...base, movedAt: '2026-12-11T10:00:00Z' }, { status: 'In Progress', statusAt: '2026-12-11T11:00:00Z' }, std)).toEqual({ act: 'move', column: 'doing' });
        expect(reconcileItem('done', { ...base, movedAt: '2026-12-11T12:00:00Z' }, { status: 'In Progress', statusAt: '2026-12-11T11:00:00Z' }, std)).toEqual({ act: 'push', option: std[2] });
        // Gitea keeps no time for a move: the card's wins.
        expect(reconcileItem('done', { ...base, movedAt: '2026-12-11T12:00:00Z' }, { status: 'In Progress' }, std)).toEqual({ act: 'push', option: std[2] });
        // Never agreed, never moved here: the item's.
        expect(reconcileItem('review', {}, { status: 'Done', statusAt: '2026-12-11T11:00:00Z' }, std)).toEqual({ act: 'move', column: 'done' });
        // Same status (review shares In Progress): nothing to do.
        expect(reconcileItem('review', base, { status: 'In Progress' }, std)).toEqual({ act: 'same' });
        // A status no column stands for: the card stays.
        expect(reconcileItem('todo', base, { status: 'Backlog' }, std)).toEqual({ act: 'keep' });
        // An item with no status, a card never moved: the card stays.
        expect(reconcileItem('todo', {}, {}, std)).toEqual({ act: 'keep' });
        expect(reconcileItem('todo', { status: '' }, {}, std)).toEqual({ act: 'keep' });
        expect(reconcileItem('doing', { status: '', movedAt: '2026-12-11T12:00:00Z' }, {}, std)).toEqual({ act: 'push', option: std[1] });
        // A column no option stands for: nothing to send.
        expect(reconcileItem('doing', { ...base, movedAt: '2026-12-11T12:00:00Z' }, { status: 'Todo' }, opts('Todo', 'Done'))).toEqual({ act: 'hold' });
    });
    it('reads a project reference', () => {
        expect(parseProjectRef('5')).toEqual({ number: 5 });
        expect(parseProjectRef('#5')).toEqual({ number: 5 });
        expect(parseProjectRef('acme/12')).toEqual({ owner: 'acme', number: 12 });
        expect(parseProjectRef('team/tool/3')).toEqual({ owner: 'team', repo: 'team/tool', number: 3 });
        expect(parseProjectRef('https://github.com/orgs/acme/projects/7/views/2')).toEqual({ owner: 'acme', number: 7 });
        expect(parseProjectRef('https://github.com/users/me/projects/1')).toEqual({ owner: 'me', number: 1 });
        expect(parseProjectRef('https://gitea.example.com/team/-/projects/4')).toEqual({ owner: 'team', number: 4 });
        expect(parseProjectRef('https://gitea.example.com/team/tool/projects/9?q=1')).toEqual({ owner: 'team', repo: 'team/tool', number: 9 });
        for (const bad of ['', 'x', '0', 'acme/', 'a/b/c/4', 'https://github.com/acme']) expect(parseProjectRef(bad)).toBeNull();
    });
    it('reads links and refs as a project file has them', () => {
        expect(projectLinkFrom({ provider: 'github', host: 'GitHub.com', owner: 'acme', number: 5, repo: 'acme/app', field: ' Stage ', map: { todo: 'Backlog', bogus: 'x', done: '' }, skip: ['b', 'a', 'a', 3] })).toEqual({
            provider: 'github',
            host: 'github.com',
            owner: 'acme',
            number: 5,
            field: 'Stage',
            map: { todo: 'Backlog' },
            skip: ['a', 'b'],
        });
        expect(projectLinkFrom({ provider: 'gitea', host: 'g.example.com', owner: 'team', repo: 'team/tool', number: 2, field: 'x' })).toEqual({ provider: 'gitea', host: 'g.example.com', owner: 'team', repo: 'team/tool', number: 2 });
        expect(projectLinkFrom({ provider: 'gitlab', host: 'x', owner: 'a', number: 1 })).toBeUndefined();
        expect(projectLinkFrom({ provider: 'github', host: 'x', owner: 'a/b', number: 1 })).toBeUndefined();
        expect(itemRefFrom({ id: 'PVTI_1', status: 'Done', movedAt: 'nope', sig: 'abc' })).toEqual({ id: 'PVTI_1', status: 'Done', sig: 'abc' });
        expect(itemRefFrom({ id: '' })).toBeUndefined();
    });
    it('gives a draft its own card id', () => {
        expect(issueCardId('b_abc123', draftKey('PVTI_lADOA'))).toBe(issueCardId('b_abc123', 'item:PVTI_lADOA'));
    });
});

describe('what went wrong', () => {
    const link = { host: 'github.com', owner: 'acme', number: 5 };
    it('names the scope gh needs', () => {
        const r: CliResult = {
            code: 1,
            stdout: '{"errors":[{"type":"INSUFFICIENT_SCOPES","message":"Your token has not been granted the required scopes to execute this query. The \'id\' field requires one of the following scopes: [\'read:project\'], but your token has only been granted the: [\'gist\', \'read:org\', \'repo\'] scopes."}]}',
            stderr: 'gh: Your token has not been granted the required scopes to execute this query.',
        };
        expect(projectProblem('gh', link, 'api graphql', r)).toBe('`gh` may not use GitHub Projects yet: run `gh auth refresh -s project`');
        expect(projectProblem('gh', { ...link, host: 'ghe.corp.com' }, 'api graphql', { code: 1, stdout: '', stderr: 'error: your authentication token is missing required scopes [read:project]' })).toBe(
            '`gh` may not use GitHub Projects yet: run `gh auth refresh -s project --hostname ghe.corp.com`'
        );
    });
    it('says the rest as issue sync does', () => {
        expect(projectProblem('gh', link, 'api graphql', { code: 4, stdout: '', stderr: 'To get started with GitHub CLI, please run:  gh auth login' })).toBe('`gh` is not logged in to github.com: run `gh auth login --hostname github.com`');
        expect(projectProblem('gh', link, 'api graphql', { code: -1, stdout: '', stderr: '', missing: true })).toMatch(/not installed/);
        expect(projectProblem('gh', link, 'api graphql', { code: 1, stdout: '', stderr: 'gh: Could not resolve to a ProjectV2 with the number 5.' })).toBe('acme has no GitHub project 5');
        expect(projectProblem('gt', { host: 'g.example.com', owner: 'team', number: 2 }, 'api', { code: 1, stdout: '{"message":"Not Found"}', stderr: 'HTTP 404' })).toBe(
            'g.example.com has no project 2 for team (project boards need Gitea 28 or newer)'
        );
    });
});

/** gh as GitHub answers a Project (v2) and its repo's issues: every call made. */
function fakeGitHub() {
    const options = opts('Todo', 'In Progress', 'Done');
    type Item = { kind: 'issue' | 'pr' | 'draft'; title: string; body: string; number?: number; status?: string; statusAt?: string; closed?: boolean };
    const items = new Map<string, Item>();
    const issues = new Map<number, { title: string; body: string }>();
    const calls: { args: string[]; vars: Record<string, string> }[] = [];
    let fail: CliResult | null = null;
    let n = 0;
    const ok = (data: unknown): CliResult => ({ code: 0, stdout: JSON.stringify({ data }), stderr: '' });
    const node = (id: string, i: Item) => ({
        id,
        type: i.kind === 'draft' ? 'DRAFT_ISSUE' : i.kind === 'pr' ? 'PULL_REQUEST' : 'ISSUE',
        isArchived: false,
        fieldValueByName: i.status ? { name: i.status, optionId: options.find(o => o.name === i.status)!.id, updatedAt: i.statusAt ?? '2026-01-01T00:00:00Z' } : null,
        content:
            i.kind === 'draft'
                ? { __typename: 'DraftIssue', title: i.title, body: i.body }
                : {
                      __typename: i.kind === 'pr' ? 'PullRequest' : 'Issue',
                      number: i.number,
                      title: i.title,
                      body: i.body,
                      url: `https://github.com/acme/app/${i.kind === 'pr' ? 'pull' : 'issues'}/${i.number}`,
                      state: i.closed ? 'CLOSED' : 'OPEN',
                      repository: { nameWithOwner: 'acme/app' },
                  },
    });
    const run: CliRunner = async (cmd, args) => {
        const vars: Record<string, string> = {};
        for (let i = 0; i < args.length; i++) if (args[i] === '-f' || args[i] === '-F') {
            const [k, ...v] = args[++i].split('=');
            vars[k] = v.join('=');
        }
        calls.push({ args: [cmd, ...args], vars });
        if (fail) return fail;
        if (args[0] === 'issue' && args[1] === 'create') {
            const num = Math.max(0, ...issues.keys()) + 1;
            issues.set(num, { title: args[args.indexOf('--title') + 1], body: args[args.indexOf('--body') + 1] });
            return { code: 0, stdout: `https://github.com/acme/app/issues/${num}\n`, stderr: '' };
        }
        if (args[0] === 'issue' && args[1] === 'list') {
            return { code: 0, stderr: '', stdout: JSON.stringify([...issues].map(([number, i]) => ({ number, title: i.title, body: i.body, url: `https://github.com/acme/app/issues/${number}`, state: 'OPEN' }))) };
        }
        if (args[0] !== 'api' || args[1] !== 'graphql') return { code: 1, stdout: '', stderr: `unknown ${args.join(' ')}` };
        const q = vars.query;
        if (q.includes('projectsV2(')) return ok({ repositoryOwner: { projectsV2: { nodes: [{ number: 5, title: 'Roadmap', url: 'https://github.com/orgs/acme/projects/5', closed: false }] } } });
        if (q.includes('updateProjectV2ItemFieldValue')) {
            const i = items.get(vars.item)!;
            i.status = options.find(o => o.id === vars.option)!.name;
            i.statusAt = new Date().toISOString();
            return ok({ updateProjectV2ItemFieldValue: { projectV2Item: { id: vars.item } } });
        }
        if (q.includes('resource(url')) return ok({ resource: { __typename: 'Issue', id: `I_${vars.url.split('/').pop()}` } });
        if (q.includes('addProjectV2ItemById')) {
            const num = Number(vars.content.slice(2));
            const id = `PVTI_${++n}`;
            items.set(id, { kind: 'issue', number: num, title: issues.get(num)?.title ?? '', body: '' });
            return ok({ addProjectV2ItemById: { item: { id } } });
        }
        if (q.includes('addProjectV2DraftIssue')) {
            const id = `PVTI_${++n}`;
            items.set(id, { kind: 'draft', title: vars.title, body: vars.body });
            return ok({ addProjectV2DraftIssue: { projectItem: { id } } });
        }
        if (q.includes('projectV2(number')) {
            if (vars.number !== '5') return { code: 1, stdout: '{"errors":[{"type":"NOT_FOUND"}]}', stderr: `gh: Could not resolve to a ProjectV2 with the number ${vars.number}.` };
            const field = vars.field === 'Status' ? { __typename: 'ProjectV2SingleSelectField', id: 'F_status', name: 'Status', options } : null;
            const page = [...items].map(([id, i]) => node(id, i));
            return ok({
                repositoryOwner: {
                    projectV2: {
                        id: 'PVT_5',
                        title: 'Roadmap',
                        url: 'https://github.com/orgs/acme/projects/5',
                        closed: false,
                        field,
                        ...(vars.items === 'true' ? { items: { pageInfo: { hasNextPage: false, endCursor: null }, nodes: page } } : {}),
                    },
                },
            });
        }
        return { code: 1, stdout: '', stderr: 'unknown query' };
    };
    return {
        run,
        items,
        issues,
        calls,
        add: (i: Item) => {
            const id = `PVTI_${++n}`;
            items.set(id, i);
            return id;
        },
        failWith: (r: CliResult | null) => (fail = r),
        moves: () => calls.filter(c => c.vars.query?.includes('updateProjectV2ItemFieldValue')),
    };
}

describe('the CLI calls', () => {
    it('reads a GitHub project through gh api graphql', async () => {
        const gh = fakeGitHub();
        gh.add({ kind: 'issue', number: 3, title: 'Crash', body: 'x', status: 'In Progress', statusAt: '2026-12-11T01:00:00Z' });
        gh.add({ kind: 'draft', title: 'Idea', body: '' });
        const cli = new ProjectCli(gh.run, new IssueCli(gh.run));
        const got = await cli.read({ provider: 'github', host: 'github.com', owner: 'acme', number: 5 });
        expect('project' in got && got.project).toMatchObject({
            id: 'PVT_5',
            fieldId: 'F_status',
            complete: true,
            items: [
                { id: 'PVTI_1', kind: 'issue', repo: 'acme/app', number: 3, status: 'In Progress', statusAt: '2026-12-11T01:00:00Z' },
                { id: 'PVTI_2', kind: 'draft', title: 'Idea' },
            ],
        });
        const args = gh.calls[0].args;
        expect(args.slice(0, 5)).toEqual(['gh', 'api', 'graphql', '--hostname', 'github.com']);
        expect(args).toContain('number=5');
        expect(args[args.indexOf('number=5') - 1]).toBe('-F');
        expect(args[args.indexOf('owner=acme') - 1]).toBe('-f');
        expect(await cli.read({ provider: 'github', host: 'github.com', owner: 'acme', number: 5, field: 'Stage' })).toEqual({ error: 'GitHub project acme/5 has no field "Stage"' });
    });

    it('reads, moves and adds through gt api on Gitea', async () => {
        const calls: string[][] = [];
        const run: CliRunner = async (cmd, args) => {
            calls.push([cmd, ...args]);
            if (args[0] === 'issue' && args[1] === '--help') return { code: 0, stdout: 'Manage issues on Gitea', stderr: '' };
            const ep = args[args.length - 1];
            const json = (v: unknown): CliResult => ({ code: 0, stdout: JSON.stringify(v), stderr: '' });
            if (ep === 'repos/team/tool/projects/2') return json({ id: 2, title: 'Sprint', html_url: 'https://g.example.com/team/tool/projects/2' });
            if (ep.startsWith('repos/team/tool/projects/2/columns?')) return json([{ id: 10, title: 'To Do', default: true }, { id: 11, title: 'In Progress' }, { id: 12, title: 'Done' }]);
            if (ep.startsWith('repos/team/tool/projects/2/columns/11/issues?page=1'))
                return json([{ id: 901, number: 4, title: 'Fix', body: '', html_url: 'https://g.example.com/team/tool/issues/4', state: 'open', repository: { full_name: 'team/tool' } }]);
            if (ep.includes('/columns/') && ep.includes('/issues?')) return json([]);
            if (ep === 'repos/team/tool/issues/7') return json({ id: 907, number: 7 });
            return json(null);
        };
        const cli = new ProjectCli(run, new IssueCli(run));
        const link = { provider: 'gitea' as const, host: 'g.example.com', owner: 'team', repo: 'team/tool', number: 2 };
        const got = await cli.read(link);
        if (!('project' in got)) throw new Error(got.error);
        expect(got.project.options.map(o => o.name)).toEqual(['To Do', 'In Progress', 'Done']);
        expect(got.project.defaultOption).toBe('10');
        expect(got.project.items).toEqual([{ id: '901', kind: 'issue', title: 'Fix', body: '', url: 'https://g.example.com/team/tool/issues/4', repo: 'team/tool', number: 4, status: 'In Progress' }]);
        expect(calls[1]).toEqual(['gt', 'api', '--host', 'https://g.example.com', 'repos/team/tool/projects/2']);
        calls.length = 0;
        expect(await cli.move(link, got.project, '901', got.project.options[2])).toEqual({ ok: true });
        expect(calls[0]).toEqual(['gt', 'api', '--host', 'https://g.example.com', '-X', 'POST', '-F', 'column_id=12', 'repos/team/tool/projects/2/issues/901/move']);
        calls.length = 0;
        expect(await cli.add(link, got.project, { repo: 'team/tool', number: 7, title: 'x', body: '' }, null)).toEqual({ id: '907' });
        expect(calls.map(c => c.slice(4).join(' '))).toEqual(['repos/team/tool/issues/7', '-X POST repos/team/tool/projects/2/columns/10/issues/907']);
        expect(await cli.add(link, got.project, { title: 'x', body: '' }, null)).toEqual({ error: 'a Gitea project takes issues only: open an issue for the card first' });
    });
});

describe('a board synced with a GitHub project', () => {
    let root: string;
    let proj: string;
    let file: string;
    let gh: ReturnType<typeof fakeGitHub>;
    const projFile = () => path.join(proj, '.alma', 'boards.json');
    const read = () => JSON.parse(fs.readFileSync(projFile(), 'utf8'));
    const service = (global = file, herdr: BoardHerdrHost | null = null) => new BoardService({ file: global, herdr: () => herdr, changed: () => {}, runCli: gh.run });
    /** herdr with one workspace in the project's folder: how another computer finds the project file. */
    const herdrAt = (dir: string): BoardHerdrHost =>
        ({
            online: () => true,
            ensureOnline: async () => true,
            snapshot: () => ({ panes: [], workspaces: [{ workspace_id: 'w7', label: 'app', worktree: { repo_root: dir } }] }),
            join: () => () => {},
            start: async () => {
                throw new Error('no chats here');
            },
            lastReply: async () => null,
            mainThread: () => 'main-thread',
            archive: async () => {},
        }) as unknown as BoardHerdrHost;
    const settle = async () => {
        for (let i = 0; i < 20; i++) await new Promise(r => setImmediate(r));
    };

    beforeEach(() => {
        gh = fakeGitHub();
        root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'projboards-')));
        proj = path.join(root, 'app');
        fs.mkdirSync(path.join(proj, '.git'), { recursive: true });
        fs.writeFileSync(path.join(proj, '.git', 'config'), '[remote "origin"]\n\turl = git@github.com:acme/app.git\n');
        file = path.join(root, 'userData', 'boards.json');
    });
    afterEach(() => fs.rmSync(root, { recursive: true, force: true }));

    const linked = async (svc: BoardService, extra: Record<string, unknown> = {}) => {
        const b = svc.createBoard({ name: 'Ship', cwd: proj, project: true, parallel: 0, projectSync: 'acme/5', ...extra });
        await svc.syncWithProject(b.id);
        return b.id;
    };
    const cards = (svc: BoardService, id: string) => svc.get(id).cards;

    it('imports items into their columns and shares the link through the project file', async () => {
        const issue = gh.add({ kind: 'issue', number: 3, title: 'Crash', body: 'on save', status: 'In Progress' });
        const draft = gh.add({ kind: 'draft', title: 'Idea', body: 'later' });
        const pr = gh.add({ kind: 'pr', number: 9, title: 'Fix crash', body: '', status: 'Done', closed: true });
        const svc = service();
        const id = await linked(svc);
        const board = svc.get(id).board;
        expect(board.projectSync).toEqual({ provider: 'github', host: 'github.com', owner: 'acme', number: 5 });
        expect(board.projectSyncError).toBeUndefined();
        const got = cards(svc, id);
        const by = (item: string) => got.find(c => c.item?.id === item)!;
        expect(by(issue)).toMatchObject({ id: issueCardId(id, 'github.com/acme/app#3'), column: 'doing', title: 'Crash', issue: { repo: 'acme/app', number: 3 }, item: { status: 'In Progress' } });
        expect(by(draft)).toMatchObject({ id: issueCardId(id, draftKey(draft)), column: 'todo', title: 'Idea', item: { status: '' } });
        expect(by(draft).issue).toBeUndefined();
        expect(by(pr)).toMatchObject({ id: issueCardId(id, 'github.com/acme/app#9'), column: 'done' });
        expect(by(pr).issue).toBeUndefined();
        // Shared: a teammate's Alma reading the project file has the same board.
        const raw = read();
        expect(raw.boards[0].projectSync).toEqual({ provider: 'github', host: 'github.com', owner: 'acme', number: 5 });
        expect(raw.boards[0].cards.find((c: any) => c.id === by(issue).id).item).toMatchObject({ id: issue, status: 'In Progress' });
        const other = service(path.join(root, 'other', 'boards.json'), herdrAt(proj));
        const theirs = other.list().find(b => b.id === id)!;
        expect(theirs?.projectSync).toEqual(board.projectSync);
        expect(other.get(id).cards.map(c => [c.id, c.column, c.item?.id]).sort()).toEqual(got.map(c => [c.id, c.column, c.item?.id]).sort());
        // A second sync changes nothing.
        const before = fs.readFileSync(projFile(), 'utf8');
        await svc.syncWithProject(id);
        expect(fs.readFileSync(projFile(), 'utf8')).toBe(before);
        expect(gh.moves()).toHaveLength(0);
    });

    it('keeps one card for an issue both syncs bring in', async () => {
        gh.issues.set(3, { title: 'Crash', body: 'on save' });
        gh.add({ kind: 'issue', number: 3, title: 'Crash', body: 'on save', status: 'Todo' });
        const svc = service();
        const b = svc.createBoard({ name: 'Ship', cwd: proj, project: true, parallel: 0, issues: true, projectSync: 5 });
        await svc.syncIssues(b.id);
        await svc.syncWithProject(b.id);
        await svc.syncIssues(b.id);
        const got = cards(svc, b.id);
        expect(got).toHaveLength(1);
        expect(got[0]).toMatchObject({ id: issueCardId(b.id, 'github.com/acme/app#3'), issue: { number: 3 }, item: { id: 'PVTI_1', status: 'Todo' } });
    });

    it('sends a card’s move to its item, and takes an item’s move', async () => {
        const item = gh.add({ kind: 'issue', number: 3, title: 'Crash', body: '', status: 'Todo' });
        const svc = service();
        const id = await linked(svc);
        const card = cards(svc, id)[0];
        await svc.updateCard(card.id, { column: 'review' });
        await settle();
        await svc.syncWithProject(id);
        expect(gh.moves().map(c => [c.vars.project, c.vars.item, c.vars.field, c.vars.option])).toEqual([['PVT_5', item, 'F_status', 'o2']]);
        expect(gh.items.get(item)!.status).toBe('In Progress');
        expect(svc.card(card.id).item).toMatchObject({ status: 'In Progress' });
        expect(svc.card(card.id).item!.movedAt).toBeTruthy();
        // Moved on GitHub: the card follows on the next sync, and nothing goes back.
        gh.items.get(item)!.status = 'Done';
        gh.items.get(item)!.statusAt = new Date(Date.now() + 1000).toISOString();
        await svc.syncWithProject(id);
        expect(svc.card(card.id)).toMatchObject({ column: 'done', item: { status: 'Done' } });
        expect(svc.card(card.id).finishedAt).toBeTruthy();
        expect(gh.moves()).toHaveLength(1);
        expect(svc.card(card.id).history!.some(e => e.event === 'project' && e.note === 'its item moved to Done')).toBe(true);
    });

    it('settles a move made on both sides for the later one', async () => {
        const item = gh.add({ kind: 'issue', number: 3, title: 'Crash', body: '', status: 'Todo' });
        const svc = service();
        const id = await linked(svc);
        const card = cards(svc, id)[0];
        // GitHub's move came after the card's: GitHub's wins.
        gh.items.get(item)!.status = 'Done';
        gh.items.get(item)!.statusAt = new Date(Date.now() + 60_000).toISOString();
        await svc.updateCard(card.id, { column: 'review' });
        await settle();
        await svc.syncWithProject(id);
        expect(svc.card(card.id).column).toBe('done');
        expect(gh.moves()).toHaveLength(0);
        // The card's move came after GitHub's: the card's wins.
        gh.items.get(item)!.status = 'Todo';
        gh.items.get(item)!.statusAt = new Date(Date.now() - 60_000).toISOString();
        await svc.updateCard(card.id, { column: 'review' });
        await settle();
        await svc.syncWithProject(id);
        expect(svc.card(card.id).column).toBe('review');
        expect(gh.items.get(item)!.status).toBe('In Progress');
    });

    it('shows a missing scope or login on the board, and recovers', async () => {
        gh.add({ kind: 'draft', title: 'Idea', body: '' });
        const svc = service();
        gh.failWith({ code: 1, stdout: '{"errors":[{"type":"INSUFFICIENT_SCOPES","message":"Your token has not been granted the required scopes to execute this query."}]}', stderr: 'gh: Your token has not been granted the required scopes' });
        const id = await linked(svc);
        expect(svc.get(id).board.projectSyncError).toBe('`gh` may not use GitHub Projects yet: run `gh auth refresh -s project`');
        expect(cards(svc, id)).toHaveLength(0);
        // The error is this computer's: the project file does not carry it.
        expect(JSON.stringify(read())).not.toContain('auth refresh');
        gh.failWith({ code: 4, stdout: '', stderr: 'To get started with GitHub CLI, please run:  gh auth login' });
        await svc.syncWithProject(id);
        expect(svc.get(id).board.projectSyncError).toBe('`gh` is not logged in to github.com: run `gh auth login --hostname github.com`');
        // The tick goes on.
        svc.sweep();
        await settle();
        gh.failWith(null);
        await svc.syncWithProject(id);
        expect(svc.get(id).board.projectSyncError).toBeUndefined();
        expect(cards(svc, id)).toHaveLength(1);
    });

    it('takes the board’s own mapping, and says when it names what the project lacks', async () => {
        const item = gh.add({ kind: 'issue', number: 3, title: 'Crash', body: '', status: 'In Progress' });
        const svc = service();
        const id = await linked(svc, { projectSync: { owner: 'acme', number: 5, map: { review: 'In Progress', doing: 'Todo' } } });
        // In Progress stands for Review here; To do has no option of its own (Todo is taken by doing).
        expect(cards(svc, id)[0]).toMatchObject({ column: 'review', item: { id: item } });
        svc.updateBoard(id, { projectSync: { map: { done: 'Shipped' } } });
        await svc.syncWithProject(id);
        expect(svc.get(id).board.projectSyncError).toBe(`field "Status" has no option "Shipped" for done (it has "Todo", "In Progress", "Done"): fix it with \`astra-app board set ${id} --project-map done=<option>\``);
        svc.updateBoard(id, { projectSync: { map: null } });
        await svc.syncWithProject(id);
        expect(svc.get(id).board.projectSyncError).toBeUndefined();
        expect(svc.get(id).board.projectSync!.map).toBeUndefined();
    });

    it('adds a card as a draft or as its issue, at its column', async () => {
        const svc = service();
        const id = await linked(svc);
        const a = await svc.addCard(id, { title: 'Write docs', body: 'all of them', column: 'done' });
        const added = await svc.addToProject(a.card.id);
        expect(added.card.item).toMatchObject({ status: 'Done' });
        expect(gh.items.get(added.card.item!.id)).toMatchObject({ kind: 'draft', title: 'Write docs', status: 'Done' });
        const b = await svc.addCard(id, { title: 'Bug' });
        await svc.createIssue(b.card.id);
        const viaIssue = await svc.addToProject(b.card.id);
        expect(gh.items.get(viaIssue.card.item!.id)).toMatchObject({ kind: 'issue', number: 1, status: 'Todo' });
        await expect(svc.addToProject(b.card.id)).rejects.toThrow(/already in the project/);
        // The next sync brings no second card for either.
        await svc.syncWithProject(id);
        expect(cards(svc, id)).toHaveLength(2);
    });

    it('never takes back the item of a deleted card, and unlinks a card whose item left', async () => {
        const one = gh.add({ kind: 'draft', title: 'One', body: '' });
        gh.add({ kind: 'draft', title: 'Two', body: '' });
        const svc = service();
        const id = await linked(svc);
        const first = cards(svc, id).find(c => c.item?.id === one)!;
        svc.deleteCard(first.id);
        await svc.syncWithProject(id);
        expect(cards(svc, id).map(c => c.title)).toEqual(['Two']);
        expect(svc.get(id).board.projectSync!.skip).toEqual([one]);
        gh.items.clear();
        await svc.syncWithProject(id);
        expect(cards(svc, id)).toHaveLength(1);
        expect(cards(svc, id)[0].item).toBeUndefined();
    });

    it('takes an item’s new title unless the card was edited here', async () => {
        const item = gh.add({ kind: 'draft', title: 'Idea', body: '' });
        const svc = service();
        const id = await linked(svc);
        gh.items.get(item)!.title = 'Better idea';
        await svc.syncWithProject(id);
        expect(cards(svc, id)[0].title).toBe('Better idea');
        await svc.updateCard(cards(svc, id)[0].id, { title: 'Mine' });
        gh.items.get(item)!.title = 'Best idea';
        await svc.syncWithProject(id);
        expect(cards(svc, id)[0].title).toBe('Mine');
    });

    it('lists the owner’s projects, and refuses a link with no remote', async () => {
        const svc = service();
        const b = svc.createBoard({ name: 'Ship', cwd: proj, parallel: 0 });
        expect(await svc.listProjects(b.id)).toEqual({ projects: [{ owner: 'acme', number: 5, title: 'Roadmap', url: 'https://github.com/orgs/acme/projects/5' }] });
        expect(gh.calls[0].vars.owner).toBe('acme');
        const bare = path.join(root, 'bare');
        fs.mkdirSync(bare);
        expect(() => svc.createBoard({ name: 'Bare', cwd: bare, parallel: 0, projectSync: 5 })).toThrow(/no GitHub or Gitea remote/);
        expect(() => svc.updateBoard(b.id, { projectSync: 'nope' })).toThrow(/is not a project/);
        // Off: the link and the cards' items go.
        svc.updateBoard(b.id, { projectSync: 5 });
        await svc.syncWithProject(b.id);
        svc.updateBoard(b.id, { projectSync: false });
        expect(svc.get(b.id).board.projectSync).toBeUndefined();
    });
});
