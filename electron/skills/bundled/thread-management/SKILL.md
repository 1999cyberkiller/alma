---
name: thread-management
description: Manage chat threads — create, list, rename, switch, archive, delete (in bulk too), and search conversations; fan work out to other threads and wait for them (send / spawn / wait). Use when users want to organize their chats, or to run sub-plans in parallel threads and then verify and merge their results.
allowed-tools:
  - Bash
description-zh: "管理对话：新建、列出、重命名、切换、归档、删除、搜索，并把工作分给其他对话并行做"
description-ja: "会話を管理：作成、一覧、名前変更、切り替え、アーカイブ、削除、検索。他の会話に作業を並行で振り分ける"
---

# Thread Management Skill

Manage Alma chat threads via the `alma` CLI.

## Commands

```bash
# List recent threads (default 20)
alma threads [limit]

# Show a thread's title, project and model (default: this thread)
alma thread info [thread-id] [--json]

# Create a new thread. It goes in this thread's project unless --project
# (`alma project current` shows it); stdout names the project it landed in.
# --effort sets persisted reasoning effort (off|low|medium|high|xhigh|max|ultra|persistent),
# taking precedence over project defaults.
# --group puts it directly into a collapsible sidebar group (reuses an existing
# group matching that name/id, or starts a new one).
alma thread create <title> [--project <id>] [--model providerId:modelName] [--effort off|low|medium|high|xhigh|max|ultra|persistent] [--group <name|id>]

# Organize threads into collapsible sidebar groups
alma thread group list [--json]
alma thread group set "<Group Name>" [--id <id>] [--thread <id>...] [<id>...]  # defaults to $ALMA_THREAD_ID
alma thread group ungroup [--thread <id>...] [<id>...]
alma thread group rename <group-id> "<New Name>"
alma thread group dissolve <group-id>

# Move a thread into a project
alma project assign <thread-id> <project-id>

# Rename a thread (defaults to the current one, $ALMA_THREAD_ID)
alma thread rename <new title>
alma thread rename --thread <thread-id> <new title>

# Archive threads (several ids at once), as the sidebar's Archive does;
# unarchive brings them back where they were. `alma threads --all` lists ids
# and marks archived ones.
alma thread archive <thread-id>...
alma thread unarchive <thread-id>...

# Delete threads (several ids at once). Prefer archive unless the user asked
# for delete: archive can be undone.
alma thread delete <thread-id>...

# Read thread messages
alma thread messages <thread-id> [--limit 20]

# Add a visible plain-text message to a thread without running the model
# (alerts from scripts/monitors; waits while the thread is generating).
# The model reads it on its next turn as a separate notice, not as part of its
# own last reply, so the prompt cache stays warm. --no-context: shown in the
# thread only, never sent to the model.
alma thread notify <thread-id> [--no-context] <text>

# Run a prompt in another thread as if the user typed it there (returns at once;
# a thread mid-turn takes it as a steer — if steered, --model/--effort are ignored
# for the active turn with a warning). --file <path|-> for a long brief.
alma thread send <thread-id> [--model providerId:modelName] [--effort off|low|medium|high|xhigh|max|ultra|persistent] <prompt>

# Create a thread (inherits caller's project, reasoning effort, and group unless
# --project / --effort / --group / --no-group) and send it the prompt. stdout is only the new id.
alma thread spawn [--project <id>] [--model providerId:modelName] [--effort off|low|medium|high|xhigh|max|ultra|persistent] [--group <name|id>|--no-group] <title> <prompt>

# Block until every thread is idle (no turn, queued message, background
# shell/subagent or running goal), then print each one's status
# (done|error|stopped|idle|missing|timeout) and last reply.
# Exit 0 = all done, 1 = any other ending, 124 = timeout. --timeout 0 = forever.
alma thread wait <thread-id>... [--timeout 2h] [--ignore-shells] [--json]

# Switch current chat to a different thread
alma thread switch <thread-id>

# Search across threads (via API)
curl -s "http://localhost:24001/api/search/threads?q=QUERY&limit=10"
```

## Fan-out / join

When a plan splits into independent sub-plans, run each in its own thread and
join them from this one:

1. Optionally put this coordinator thread in a sidebar group first (`alma thread group set "Feature X"`).
   Every `alma thread spawn` from a grouped thread automatically inherits its group (pass `--group` to override or `--no-group` to stay ungrouped), so the sidebar shows all sub-threads folded under one collapsible heading.
2. Spawn one thread per sub-plan. Each brief must stand alone: goal, scope,
   which files/worktree it owns (never two threads in one working tree), how to
   verify, and "end with a report: changes, commits, verification, open issues".
   ```bash
   alma thread group set "Auth Migration"
   a=$(alma thread spawn "API: auth routes" --file brief-auth.md)
   b=$(alma thread spawn "UI: login page" --file brief-ui.md)
   ```
3. Wait with the Bash tool's `run_in_background: true`, then end your turn:
   `alma thread wait "$a" "$b" --timeout 3h`. A foreground command is cut off
   after minutes; a background one is not, and its exit resumes this thread.
   Never wait on `$ALMA_THREAD_ID` (the CLI refuses).
4. When it returns, read each report, then check the work yourself (diffs,
   tests), merge and commit by the user's rules. Treat a report as a claim.
   For a thread that is not `done`, read it (`alma thread messages <id>`) and
   send a follow-up (`alma thread send <id> "…"`) or do that part yourself.

A sub-thread that stops to ask a question or for a tool approval stays
`running` until the user answers there. A thread that keeps a dev server
running in a background shell never goes idle; pass `--ignore-shells`.

## Tips

- Use `alma threads` for a quick overview
- When the user asks to rename / retitle this conversation, run `alma thread rename <title>` — it updates the sidebar and phone at once
- `alma thread switch <id>` is for chats that come in from Telegram/Discord: it points that chat at another thread (the ALMA_THREAD_ID env is set automatically). On the desktop, give the user the link `alma://thread/<id>` instead
- To pick up a conversation from the Alma app in Telegram, Feishu/Lark, Discord or WeChat, the user sends `/continue` in a direct message with the bot (the most recent desktop thread), or `/continue list` and then `/continue <number>`. The thread stays a desktop thread; `/new` starts a fresh one
- When creating threads for the user, give them descriptive titles
- Always confirm before deleting threads
