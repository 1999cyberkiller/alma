---
name: computer-use
description: macOS desktop automation — click, right-click, type, key combos, scroll, drag, and screenshot other apps (Notes, Music, Notion, Slack, 网易云音乐…). Works on apps with rich AX trees AND apps that expose no AX (Qt, custom-drawn, AX-disabled) by falling back to pixel-coordinate CGEvent dispatch. Use when the user asks Alma to interact with a native Mac app. Not for web pages (use the `browser` skill for those).
allowed-tools:
  - Bash
  - Read
description-zh: "操作 Mac 上的其他应用：点击、输入、快捷键、滚动、拖拽和截图，不适用于网页"
description-ja: "Mac の他のアプリを操作：クリック、入力、キー操作、スクロール、ドラッグ、スクリーンショット（Web ページ以外）"
---

# Computer Use Skill (macOS)

Drives native macOS apps through two complementary paths:

1. **Accessibility API** (`AXUIElementPerformAction`) — when the app exposes a
   usable AX tree, we act on structured element refs. Tight token budget, no
   cursor movement, no focus steal.
2. **CGEvent physical dispatch** (mouse/keyboard at screen coordinates,
   routed via `CGEventPostToPid`) — when AX is empty/sparse, or you need a
   double-click, right-click, drag, or modifier key combo. Posted to the
   target pid so events land without requiring the window to become
   frontmost.

## ABSOLUTE RULE: never steal the user's focus

- The user's frontmost app, key window, and cursor are **untouchable** — not
  even momentarily. Bringing a window forward and putting it back is still
  stealing their focus: they saw the flicker, and whatever they were typing
  went somewhere they did not choose.
- Every verb here works on a **background** app. There is NEVER a reason to
  front a window to "make an action work", and the tools give you no way to:
  `launch_app` cannot foreground a running app, and `raise_window` is not
  exposed to models at all.
- NEVER reach around the tools either — no `open -b`, no AppleScript
  `activate`, no `astra-app cu raise`. If you catch yourself planning "activate it,
  do the thing, put it back", stop: that is the exact behaviour this rule
  exists to forbid.
- Delivery is honest, and a failure is information, not an obstacle to route
  around. `press_key` invokes the matching menu item over AX; `type_text`
  writes the focused AX element. When either reports it could not deliver,
  **tell the user** — usually the command is simply unavailable right now
  (macOS greys out window-scoped commands while an app has no usable window).
- If a task genuinely seems impossible without foregrounding, stop and say so.
  Do not improvise focus-stealing workarounds.
- **Do not open menus on a background app.** Clicking a popup button or menu
  bar item leaves a menu sitting on the user's screen and puts the app in a
  tracking loop, where it stops answering AX and AppleScript until something
  dismisses it. `press_key` already invokes the matching menu item directly —
  use that, or click the concrete control, and never a menu that opens.

## How to reach the tools

There are **two equivalent interfaces** — pick based on context:

### Preferred: `computer-use__*` MCP tools (direct)

Alma auto-registers an MCP server (`computer-use`) that exposes the nine
Codex-compatible action verbs plus `launch_app` (Alma extension) and
two onboarding helpers. Every action tool call automatically returns a
fresh post-action screenshot as an image content block — you don't need
to re-call `get_app_state` to see the result.

Tools: `computer-use__launch_app`, `computer-use__list_apps`,
`computer-use__get_app_state`, `computer-use__click`,
`computer-use__perform_secondary_action`, `computer-use__scroll`,
`computer-use__drag`, `computer-use__type_text`,
`computer-use__press_key`, `computer-use__set_value`, plus
`computer-use__permissions` and `computer-use__grant` for onboarding.

Call them directly when available — you'll see the target app's state
update visually after every action.

### Fallback: `astra-app cu` CLI via Bash

Use this when scripting or when you need deterministic stdout (CI,
automation pipelines). Same verbs, same semantics, but output is text
only — to see the screen after an action you have to call
`get_app_state` separately and `Read` the resulting JPG path.

## Opening apps — DO NOT use `open -b`

`open -b <bundle>` activates the app by default, which steals focus from
whatever the user is doing. **Never use it.** Instead:

- `get_app_state` **auto-launches** the target app in the background if it
  is not running. This is the default — just call it.
- For explicit control, use `launch_app` / `astra-app cu launch_app <bundle>` —
  it wraps `NSWorkspace.openApplication` with `activates: false` (matches
  Codex's behaviour).

The goal: the user's frontmost app and current Space are never disturbed,
even when Alma is launching an app from cold.

## Core workflow

Always start each turn with **`get_app_state`**. It returns the AX tree
AND a window screenshot in one round trip — refs for AX-reachable
elements, plus a visual anchor for pixel coordinates when AX is
incomplete. If the target isn't running, it will be launched in the
background automatically.

Via MCP (image returns inline):

```
computer-use__list_apps                     # pick an app
computer-use__get_app_state { bundle: "com.apple.Music" }
computer-use__click { ref: "e7" }           # returns a post-action screenshot
computer-use__click { x: 820, y: 420, pid: 4521 }   # pixel fallback
computer-use__press_key { key: "cmd+shift+n", pid: 4521 }
```

Via Bash (two-step for images):

```bash
astra-app cu list_apps
astra-app cu get_app_state com.apple.Music
astra-app cu click e7
astra-app cu get_app_state com.apple.Music      # re-fetch to see the change
```

## Permission gate (required once)

The macOS Accessibility dialog **only appears when you actively call
`grant`** — `astra-app cu grant` or `computer-use__grant`. Other AX calls
fail fast with `ax_not_granted` if permission is missing; they don't
prompt. The dialog asks for **Alma Computer Use** (a separate signed
helper, not "Alma").

```bash
astra-app cu doctor          # Check Accessibility + Screen Recording
astra-app cu grant           # Trigger AX permission dialog if not granted
```

Screenshots additionally need **Screen & System Audio Recording**
permission. Errors surface as structured codes
(`ax_not_granted`, `sc_not_granted`).

## Verbs (both interfaces)

| Verb                          | MCP name                                | Bash form                                                     | Notes                                                          |
|-------------------------------|-----------------------------------------|---------------------------------------------------------------|----------------------------------------------------------------|
| Launch app (background)       | `computer-use__launch_app`              | `astra-app cu launch_app <bundle>`                                  | No foreground activation; no-op if already running             |
| List apps w/ recency          | `computer-use__list_apps`               | `astra-app cu list_apps [--days=14]`                                | Running + recently-used with usage frequency                   |
| Snapshot (tree + screenshot)  | `computer-use__get_app_state`           | `astra-app cu get_app_state <bundle\|pid>`                          | Call once per turn before acting                               |
| Click by ref or pixel         | `computer-use__click`                   | `astra-app cu click <ref>` / `astra-app cu click --pixel <x> <y>`         | MCP auto-returns post-action screenshot                        |
| Right-click / context menu    | `computer-use__perform_secondary_action`| `astra-app cu perform_secondary_action <ref>`                       | AXShowMenu first, CGEvent right-click as fallback              |
| Drag                          | `computer-use__drag`                    | `astra-app cu drag <x1> <y1> <x2> <y2>`                              | Pixel-based (AX has no drag)                                   |
| Type text                     | `computer-use__type_text`               | `astra-app cu type_text <text> [--pid=N]`                            | Keystroke input, focus target first                            |
| Press key combo               | `computer-use__press_key`               | `astra-app cu press_key <combo> [--pid=N]`                           | xdotool syntax: cmd+s, ctrl+shift+t, Return, F1…               |
| Set AX value directly         | `computer-use__set_value`               | `astra-app cu set_value <ref> <value>`                               | For sliders, steppers, typed fields                            |
| Scroll (AX)                   | `computer-use__scroll`                  | `astra-app cu scroll <ref> <up\|down\|left\|right>`                   | Falls back to no-op if not scrollable                          |
| Check permissions             | `computer-use__permissions`             | `astra-app cu doctor`                                               | MCP returns AX + screen recording status; CLI also pings the daemon (version/uptime) and prints the helper path |
| Trigger AX dialog             | `computer-use__grant`                   | `astra-app cu grant`                                                | Caller should poll permissions after                           |

Additional Bash-only:
- `astra-app cu raise <bundle|pid>` — raise a window. ⚠️ Foregrounding surface: it puts the window in front of what the user is looking at. Not available as an MCP tool, and not for you to invoke — it exists for a human at a terminal.
- `astra-app cu shot <bundle|pid> [--out=PATH]` — one-off window capture
- `astra-app cu lens <on|off|toggle>` — virtual-cursor overlay
- `astra-app cu shutdown` — stop the helper daemon

## Common patterns

### 1. Play "Listen Now" in Music.app

```
computer-use__get_app_state { bundle: "com.apple.Music" }
# Scan for "Listen Now" row in the sidebar:
computer-use__click { ref: "e4" }           # screenshot returned automatically
# Find a featured playlist card in the new screenshot:
computer-use__click { ref: "e22", click_count: 2 }   # double-click to play
```

See `playbooks/AppleMusic.md` for the full cheat sheet.

### 2. Drive an app with zero AX tree (网易云音乐)

```
computer-use__list_apps                     # grab netease pid / bundle
computer-use__get_app_state { bundle: "com.netease.163music" }
# elements: [] but the returned screenshot shows every control.
# Pick coordinates from the screenshot and click:
computer-use__click { x: 180, y: 340, pid: 41663 }
computer-use__press_key { key: "space", pid: 41663 }     # play/pause
```

### 3. Save a document with Cmd-S

```
computer-use__press_key { key: "cmd+s", pid: 4521 }
```

## App-specific playbooks

The `playbooks/` directory has per-app hints distilled from Codex's plugin
and extended for Chinese apps:

- `AppleMusic.md` — Music.app (sidebar/search/playback idioms)
- `Spotify.md` — Spotify desktop (Electron; needs AXEnhancedUserInterface)
- `Notion.md` — Notion (Electron; block editor quirks)
- `Clock.md` — Clock (alarms / timers via AX only)
- `Numbers.md` — Numbers.app spreadsheet edits
- `NetEaseMusic.md` — 网易云音乐 (Qt, zero AX tree — pixel-only playbook)

## Important behaviors and limits

- **MCP returns images inline; Bash returns paths.** MCP action responses
  include a `{ type: 'image' }` block with the post-action screenshot. Bash
  output is text only — use `astra-app cu get_app_state` for a visual after an
  action and `Read` the JPG path.
- **Two dispatch paths.** AX for refs, CGEvent for pixels. Both routed
  through `CGEventPostToPid` when a pid is available — events go straight
  into the target app's queue, bypassing global focus steal.
- **Pixel coords are screenshot pixels, not raw screen points.** When
  you pass `{ x, y }` to `click` / `perform_secondary_action` / `drag`,
  the daemon translates them back to screen points using the mapping
  recorded by the most recent `get_app_state` for that pid. Always snap
  before clicking by pixel — without a fresh snapshot the daemon falls
  back to treating coords as raw screen points, which won't line up on
  Retina or whenever `screenshot_max_width` (default 1280) downsampled
  the image. MCP defaults `coord_space` to `"screenshot"`; the CLI
  omits it and lets the daemon decide.
- **Focus-steal suppression is a safety net, not a technique.** Nothing here
  ever fronts an app; the guard exists only to undo a *target's own*
  self-activation (many Cocoa/Electron apps call
  `activateIgnoringOtherApps:` from their click handler — code we do not
  control). It snaps the user's app back within ~10ms. Never treat it as
  permission to activate something and restore afterwards.
- **Refs are scoped to the last snapshot.** Re-run `get_app_state` on
  `ref_stale` / `element_not_found`.
- **Electron / Chromium apps.** The helper sets both
  `AXEnhancedUserInterface` and `AXManualAccessibility` on first
  snapshot — some apps respond only to one. First snap may look thin;
  a second snap usually fills the tree.
- **Apps with no AX tree** (网易云音乐, many Qt builds, some games):
  `get_app_state` returns `elements: []` but still includes the
  screenshot and a CGWindowList-derived window frame. Use pixel clicks
  and `press_key`.
- **Not supported:**
  - Pixel clicks on apps that filter synthetic events via
    `kCGEventSourceUserData` (rare).
  - Privileged system UI (Touch ID, some System Settings panes) — macOS
    blocks synthetic input there by design.
  - Windows and Linux — the helper returns `unsupported_platform`. Use
    the `browser` skill there.

## Troubleshooting

| Symptom                                    | Cause / Fix                                                           |
|--------------------------------------------|------------------------------------------------------------------------|
| `helper_missing`                           | Run `pnpm build:computer-use` (dev) or reinstall Alma.                 |
| `ax_not_granted`                           | `astra-app cu grant`, then enable "Alma Computer Use" in Accessibility.     |
| `sc_not_granted` (on `shot`/`get_app_state`) | Enable "Alma Computer Use" in Screen & System Audio Recording.       |
| `app_not_found`                            | App isn't running. `get_app_state` auto-launches in the background; for explicit control use `astra-app cu launch_app <bundle>` / `computer-use__launch_app`. **Never** use `open -b` — it activates the app and steals focus. |
| `ref_stale` / `element_not_found`          | Re-run `get_app_state`.                                                |
| `action_unsupported`                       | Element has no AXPress. `strategy: "physical"` routes via CGEvent.     |
| Element snap looks empty on Slack / VS Code / Electron | Re-run `get_app_state` once; `AXEnhancedUserInterface` takes a snap to take effect. |
| `computer-use__*` tools not listed         | Restart Alma to pick up the MCP config. Check `~/.config/astra-app/mcp.json`. |
