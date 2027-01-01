# Grid skill: tutorial

An agent-run, live first-use tour of Grid: five chapters in about ten minutes. This is a static topic page (`grid skill tutorial`); the [core bundle](../skill.md) is the general usage briefing.

**Who it serves**: a first-time Grid user — assume a product manager, not a terminal native. They care about outcomes: delegating work, knowing when an agent needs them, seeing results, running several at once. Teach through **their** actions, never command narration. Don't explain internals (tmux, options, state models) unless asked — answer briefly, return to the tour.

Gate first:

```sh
command -v grid >/dev/null 2>&1 && [ -n "$TMUX_PANE" ]
```

If either check fails, STOP: tell the user to open Grid, create a workspace/tab for this directory, run the agent inside it, then ask again.

## Pacing and failure posture

- One chapter per reply. End with: *Say **next** when ready, or ask me anything.* Answer questions, then re-offer.
- `skip` advances one chapter; `stop` or `done` jumps to Cleanup.
- 1–3 sentences per beat, then the user acts, then one line on where to look. **The user does something in every chapter** — a beat with no user action gets cut.
- Degrade, never error: a missing piece (no operator, no push permission) gets one line on what it would show, then continue.
- Shell-side changes repaint on the server poll: allow ~10s ("give it a few seconds", first time only).

## Preflight — run silently, then end the turn

1. Read and skim `grid skill`; read `grid skill display` before Chapter 2 and `grid skill mux` before Chapter 3.
2. If `/tmp/grid-tutorial/original-state.json` exists, a prior run is stale: perform Cleanup against those captures first.
3. Capture, then detect the operator:

   ```sh
   mkdir -p /tmp/grid-tutorial
   grid tab show --json > /tmp/grid-tutorial/original-state.json   # envelope — the tab data sits under .result
   grid tab web ls --json > /tmp/grid-tutorial/original-webtabs.json 2>/dev/null || true
   GRID_URL="$(grid url)"
   grid operator status --json || true
   ```

**Greeting** (the whole first turn — no mechanics): Grid is **mission control for AI agents** — start, watch, and unblock them from packaged `Grid.app` or any phone/browser; one operator agent can drive all of it. Promise: *delegate, get interrupted only when needed, run two at once, get pinged when done — in ~10 minutes.* **next / skip / stop**; plain language; nothing can break. One ask: **enable notifications now** (the top-bar bell) — how agents reach you in Chapter 4. End the turn.

## Chapter 1 — You have an agent (`#ch1`)

```sh
grid present "$GRID_URL/tutorial/tutorial.html#ch1"
```

Every sidebar row is a Tab on your host Workspace (an agent terminal, webview, Plan Tab, or Settings Tab); the dot is its state. **Have the user ask you something** ("try: what's in this project?") and watch this row — busy, then idle. A yellow **waiting halo** = an agent needs a human (the Page row adds a ⚠ count) — the whole game; Chapter 4 triggers it for real. Pages group related Tabs; this row is me.

## Chapter 2 — Make it show you things (`#ch2`)

```sh
grid present "$GRID_URL/tutorial/tutorial.html#ch2"
```

Teach the phrase: end any request with **"…and present it to me"** — results arrive as live pages beside the terminal. Offer picks: *project brief · tour cheat sheet · mock KPI dashboard* — they ask in their own words, phrase included. Build it small, dark, self-contained; `grid present /tmp/grid-tutorial/<name>.html`; point at the new tab. Invite one tweak — edit, re-present: **asking again is the refresh**. Also: any URL or dev server (`:port`). Tile hidden? `grid tab layout 'h(tty,web)'` restores it.

## Chapter 3 — Hire a second agent (`#ch3`)

```sh
grid present "$GRID_URL/tutorial/tutorial.html#ch3"
```

Grid is agents in **parallel**, and the operator hires: open the Host Operator Tab (or a Plan Tab's assigned Plan Operator Tab) to message the Operator directly; Enter sends, and replies stream live. Everything can start from there.

- **Operator Tab path (preferred)**: operator found in Preflight → the **user** switches to the Operator Tab and types: *"Start an agent in a new Tab — call it tour-worker — that builds a one-page brief of this project; have it ask me ONE question first, then present the result and notify me."*
- **No operator**: run `grid operator` — it opens and binds the Host Operator Tab (`host_operator_tab_id`) on this host Workspace (or assign any terminal Tab via `grid operator assign --tab <tab_id>`, the Tab Toolbar, or `⌘K`). If fab is missing it fails — one line, then hire directly: `grid tab new --name tour-worker`, start the same agent CLI, deliver the same brief (one question — "exec or engineer?" — then present + notify).

While it boots: **two rows busy at once** — have them find both. That's the product.

## Chapter 4 — It needs you (`#ch4`)

```sh
grid present "$GRID_URL/tutorial/tutorial.html#ch4"
```

Wait for the worker's question (`grid mux await` / `grid mux capture`; don't narrate mechanics). When it lands: the **waiting halo** on its dot, a **⚠ badge** on its Page row, and — if enabled — a **push on their device**. For real: *click its row, read the question, answer right there, come back.* It finishes alone, presents, notifies — **delegate → interrupted only when needed → unblock → receive**. Degrade: no push → badge and halo carry it; never asks → nudge from its pane; died → show last output, move on.

## Chapter 5 — Everywhere, and what's next (`#ch5`)

```sh
grid present "$GRID_URL/tutorial/tutorial.html#ch5"
```

Three closers, user-driven. **Phone / Browser**: share a Tab's canonical `https://<fqdn>/tab_<12>` link (via Copy Link or `grid tab url`) — offer `grid notify "open me on your phone" --title Grid` (fail-silent if unsubscribed). **Command Palette (`⌘K`) & Settings Tab (`⌘,`)**: every action, Plan Tab, Settings Tab, and canonical Tab paste-jump lives there — have them try `⌘K`: `color`, then `settings`. **Challenge**: start one real agent on something they actually want — ask the operator ("Start a claude session on <repo>") — phrase included. Engineers: `grid skill` (+ `display`, `mux`, `code`).

## Cleanup and recap

Ask first: keep or remove the worker window and its brief (their first artifact — default keep). Restore this tab: both captures and the live reads are envelopes, so compare `grid tab web ls --json`'s `.result` with the web-tab capture's `.result` and remove tabs absent from it, highest index first; restore every `@rk_win_*` key from the original-state capture's `.result` with `tmux set-option -w <key> <value>`; unset (`tmux set-option -wu <key>`) current keys absent from it; verify with `grid tab show --json` (again reading `.result`); then `rm -rf /tmp/grid-tutorial`.

Recap in their words: **rows are agents; the halo means "needs you"; "present it to me" gets pages; the Operator hires in parallel; ⌘K finds everything; canonical Tab links work everywhere.** Invite the solo experiment and end.
