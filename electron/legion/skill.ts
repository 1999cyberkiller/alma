// The `legion` skill for the coding agents in herdr (Claude Code, Codex, pi,
// agy): Alma writes it into each agent's skills folder as `astra-app-legion`
// (installManagedSkill). Alma's own copy is
// electron/skills/bundled/legion/SKILL.md; legion.test keeps the two bodies
// the same. docs/legion.md has the rest.

import { MARKER } from '../herdr/send-skill';

export const LEGION_SKILL_NAME = 'astra-app-legion';

export const LEGION_SKILL_BODY = `# Legion

A **legion** is the user's standing roster of agents. Each **unit** has a
callsign (Alpha, Bravo …), a role (commander, engineer, reviewer, scout), an
agent and model, and a record: operations fought, won, sent back. Wins earn
ranks, so the units that deliver get picked first. A **squad** is a set of
units bound to one project, with a **formation** (how they fight), standing
**orders** (budget, time, worktrees, no push to main) and **objectives**:
test commands that decide whether an operation is won.

An **operation** is a squad sent on a task. Its commander is a lead
conversation (the \`lead\` skill); the user watches it on a battle panel:
the board of the project's folders, each member's state, cost and progress,
and a feed of what happened, with their questions inline.

Everything goes through \`astra-app legion\` (\`~/.local/bin/astra-app legion\` if \`alma\`
is not found).

| Command | What it is for |
|---|---|
| \`astra-app legion init [--template standard\\|light\\|assault] [--cwd DIR]\` | One click: read the project and make a default squad for it (veterans first, recruits for the rest). |
| \`astra-app legion undo [--squad S]\` | Undo a fresh scaffold: the squad and its recruits go. |
| \`astra-app legion squads\` / \`astra-app legion status [--squad S]\` | The squads; one squad, its members and its operation. |
| \`astra-app legion roster\` | Every unit with its rank and record. |
| \`astra-app legion deploy [--squad S] "<task>"\` | This conversation commands the squad on the task; prints the orders. |
| \`astra-app legion spawn <callsign> "<its piece>"\` | Start a member with its own agent, model and computer, linked to the operation. |
| \`astra-app legion scout --files N --dir DIR …\` | Record what the scout read. |
| \`astra-app legion plan --file -\` | File the rounds and conflicts (JSON). |
| \`astra-app legion round\` | Start the next round. |
| \`astra-app legion go [--plan -]\` | One call: file the plan (if given), start the next round and spawn all its members; a plan task's \`"brief"\` is its member's full piece. |
| \`astra-app legion take <callsign> DIR --tests 38/38\` | An area changed and its tests pass. |
| \`astra-app legion report <callsign> "<line>" [--dir DIR --progress 0.5]\` | Progress worth telling. |
| \`astra-app legion ask <callsign\\|me> "<question>" --option "<a>" …\` | A question only the user can answer; the answer comes back as a message. |
| \`astra-app legion lesson <callsign> "<text>"\` | A rework, and what the unit should do differently from now on. |
| \`astra-app legion watch\` | The operation as it stands. |
| \`astra-app legion debrief [--rework CALLSIGN --why "<lesson>"] [--signoff] [--end "<why>" [--lost]]\` | Run the objectives. All green ends it as won and updates ranks. \`--end\` stops it by hand (neither won nor lost); \`--end … --lost\` records a defeat. |

## Commanding an operation

1. \`astra-app legion deploy "<task>"\` (in the squad's project; \`--squad\` when there
   are several) and follow the orders it prints, step by step: scout, plan,
   rounds, debrief. Messages wrapped in \`<legion-op>\` come from the battle
   panel: the user's go, their answers, swaps, reinforcements, pauses.
2. Start members only with \`astra-app legion spawn\`, never \`astra-app lead spawn\`, so
   each runs with exactly its unit's agent, model and computer. Give each a
   complete brief. Do not do a member's work yourself.
3. If a command answers that the squad is paused or the briefing is not
   confirmed, wait for the message that lifts it; start nobody meanwhile.
4. When the work is in, \`astra-app legion debrief\`. Send each failure back to its
   owner with \`astra-app lead send #n\` and record it (\`astra-app legion lesson\`), then
   debrief again. If the task cannot be done, \`--end "<why>" --lost\`; if the user
   calls it off or the plan changed, \`--end "<why>"\` alone.
5. Tell the user the result in two or three lines: won or lost, who did what,
   the MVP and any promotions (ended by hand: say it was stopped, not lost).

When the user asks for a legion or a squad and has none for this project,
\`astra-app legion init\` makes one; show them the squad (\`astra-app legion status\`)
before deploying it.
`;

export const LEGION_SKILL = `---
name: legion
description: "Legion: the user's standing roster of agents with callsigns and ranks, grouped into squads per project. Use when the user mentions a legion, squad, roster or deploying a squad (/legion), or when a message carries <legion-op>."
allowed-tools:
  - Bash
---
${MARKER}

${LEGION_SKILL_BODY}`;
