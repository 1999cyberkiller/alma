// The computer-use skill for the coding agents in herdr and on this Mac
// (Claude Code, Codex, pi, omp): Alma writes it into each agent's skills
// folder as `astra-app-computer-use` (installManagedSkill), on macOS only, so an
// agent outside Alma drives apps through Alma's helper with `astra-app cu`
// (Discord: royce). Alma's own agent has electron/skills/bundled/computer-use.
// server-go/internal/herdr/skillinstall.go mirrors the text.

import { MARKER } from './send-skill';

export const CU_SKILL_NAME = 'astra-app-computer-use';

export const CU_SKILL = `---
name: astra-app-computer-use
description: "Operate the user's Mac apps through Alma's computer-use helper: read an app's window (accessibility tree and a screenshot), click, type, press keys, scroll and drag, without moving the user's cursor or bringing the app to the front. Use it when the user asks you to do something in a desktop app (Music, Notes, Finder, Settings, a browser, a chat app) rather than in files or a terminal."
allowed-tools:
  - Bash
---
${MARKER}

# Computer use through Alma

Alma's signed helper drives macOS apps by their accessibility tree, in the
background: the user's frontmost app, cursor and Space stay as they are.
Everything goes through \`astra-app cu\` (\`~/.local/bin/astra-app cu\` if \`alma\` is not
found). Alma must be running.

## Each turn

1. \`astra-app cu get_app_state <bundle|pid>\` prints the window's elements with
   refs (\`e7\`) and the path of a screenshot. Read the screenshot when the tree
   is thin. A closed app is launched in the background.
2. Act on a ref, or on pixels from the screenshot when there is no ref:

\`\`\`bash
astra-app cu list_apps                          # running and recent apps, with bundle ids
astra-app cu get_app_state com.apple.Music
astra-app cu click e7                           # --clicks=2 for a double click
astra-app cu click --pixel 820 420 --pid=4521
astra-app cu type e12 "hello"                   # replace a field's text (--append to add)
astra-app cu type_text "hello" --pid=4521       # keystrokes into the focused field
astra-app cu press_key cmd+s --pid=4521
astra-app cu scroll e3 down --pages=2
astra-app cu set_value e9 0.5                   # sliders, steppers
astra-app cu perform_secondary_action e4        # context menu
astra-app cu drag 100 200 400 200 --pid=4521
\`\`\`

3. Call \`get_app_state\` again to see the result: refs go stale after an
   action, so never reuse them across turns.

## Rules

- Never \`open -a\`/\`open -b\` an app or \`astra-app cu raise\` it: that takes the
  screen from the user. \`astra-app cu launch_app <bundle>\` opens one in the
  background.
- \`ax_not_granted\` or \`sc_not_granted\`: run \`astra-app cu doctor\`, then
  \`astra-app cu grant\`, and ask the user to allow "Alma Computer Use" under
  Accessibility (and Screen & System Audio Recording for screenshots).
- Ask the user before anything that sends, buys, deletes or posts.
- \`astra-app cu help\` lists every verb.
`;
