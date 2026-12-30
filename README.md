# <img src="https://raw.githubusercontent.com/shllai/grid/main/assets/logo.svg" alt="Grid logo" width="32" height="32"> Grid

> Part of the [shll toolkit](https://shll.ai) (originated from [HexoKit](https://github.com/shllai/hexokit)).

[![Latest release](https://img.shields.io/github/v/release/shllai/grid)](https://github.com/shllai/grid/releases) [![Downloads](https://img.shields.io/github/downloads/shllai/grid/total)](https://github.com/shllai/grid/releases) [![Stars](https://img.shields.io/github/stars/shllai/grid?style=social)](https://github.com/shllai/grid/stargazers)

**Your workspaces and terminals, in the browser, desktop app, and on your phone.** Grid is a standalone workspace and agent orchestration app backed by [`gmux`](https://github.com/shllai/gmux) (`gmux`/`gmuxd`) and a local embedded SQLite workspace store (`$XDG_STATE_HOME/grid/grid/state.db`) — running cleanly side-by-side with stable HexoKit (`:6123`) on its own port (`:6133`), config (`~/.config/grid`), state (`~/.local/state/grid`), and `Grid.app`.

What makes it so good right now is what tends to run in those terminals: **AI coding agents, many at once.** `grid riff` spawns each one in its own [git worktree](https://github.com/shllai/wt), and the workspace UI lets you watch and drive the whole fleet. Grid never wraps the agent — a terminal is just a `gmuxd` PTY. It's equally a build, a REPL, an ssh session, or `htop`, and detached per-workspace `gmuxd` daemons keep every terminal alive across `grid` daemon restarts.

## Install

```sh
curl -fsSL https://shll.ai/install | sh
```

Installs the shll toolkit — including standalone `grid` and its managed `gmux`/`gmuxd` terminal engine — directly from GitHub Releases (`shllai/grid` and `shllai/gmux`) with SHA256 verification and zero Homebrew or `sudo` prerequisite.

Install your agent CLI (Claude Code, Codex, …) before Grid, or run `grid agent setup` after installing one — the install wires dashboard hooks only for agent CLIs already on your `PATH`.

See the [install & access guide](docs/site/install.md) for prerequisites, upgrades, and troubleshooting.

## Quick start

Three commands from install to a guided tour:

```bash
grid daemon start               # start the Grid daemon on :6133
open http://localhost:6133      # open Grid (xdg-open on Linux)
grid tutorial                   # guided first run — an agent walks you through the product, act by act
```

Then spawn your first real agent workspace — a git worktree, a Grid tab backed by `gmuxd`, your agent launched:

```bash
grid riff                       # spawn an agent workspace (--skill /name picks the slash-command)
```

The new workspace appears in the sidebar; click into it to drive the agent — or any command — from the browser, desktop app, or phone.

Two optional extras:

- `shll setup agent` (once per machine; run automatically at the end of a toolkit install) makes agent terminals report live **busy/waiting/idle** state in Grid — see [Agent state](#agent-state).
- The [desktop app](#desktop-app) is an alternative front door on macOS and Linux: `grid desktop install`, then one **Start & connect** click replaces the `daemon start` + `open` steps.

To upgrade later, `grid update` delegates to `shll update grid` and restarts the daemon while leaving live `gmuxd` terminals untouched. See the [install & access guide](docs/site/install.md) and `grid doctor`.

## Why Grid?

|  | Grid |
|--|---------|
| **It is** | A standalone, keyboard-first **workspace and terminal console** backed by `shllai/gmux` (`gmuxd`) and embedded SQLite workspace authority — agent-agnostic, restart-safe, and isolated from stable HexoKit. |
| **It isn't** | An agent wrapper. It doesn't speak any agent's protocol, parse any agent's output, or care what's in the pane. That's deliberate — it's what makes it outlive whichever agent you run. |

- **One command per parallel agent** — `grid riff` creates a worktree, opens a Grid tab backed by `gmuxd`, and launches your agent. `grid riff -N 3` spawns three workspaces in parallel; failures roll back cleanly.
- **Watch a whole fleet, from anywhere** — workspaces, split/stacked tabs (`tty`, `code`, `web`, `gui`), and Linear plans live in one sidebar; open the same host on your phone over Tailscale.
- **Mobile-first, keyboard-first** — `Cmd+K` command palette is the primary discovery surface. Touch targets are tuned for mobile so you can steer a session from your phone while away from your desk.
- **The workspace layer over [`fab-kit`](https://github.com/shllai/fab-kit), [`wt`](https://github.com/shllai/wt), and [`gmux`](https://github.com/shllai/gmux)** — `grid riff --skill /fab-fff` launches a full fab-kit pipeline in an isolated worktree.

## Screenshots

<img alt="Desktop — terminal session with sidebar (workspaces, tabs, panes) and host stats" src="https://github.com/user-attachments/assets/fbbe6171-e265-424a-b3fa-1a3194de3a09" />

<img alt="Desktop — driving an AI coding agent from the dashboard: workspaces and sessions in the sidebar, a live agent pane mid-task, host stats" src="https://raw.githubusercontent.com/shllai/grid/main/docs/img/dashboard-agent-session.webp" />

<p>
  <img width="32%" alt="Mobile menu — drawer with workspaces and tabs" src="https://github.com/user-attachments/assets/1326355e-6031-4620-9ce9-355b82bf8313" />
  <img width="32%" alt="Mobile dashboard — workspace and tab overview" src="https://github.com/user-attachments/assets/35645b54-d6d4-463f-8dc3-9d44e4c76dd5" />
  <img width="32%" alt="Mobile terminal session" src="https://github.com/user-attachments/assets/f07a0166-7674-41fe-8376-ef34fd2a1afb" />
</p>

## The mental model

Grid separates workspace/UI orchestration (`grid`), durable workspace state (`state.db`), and live terminal ownership (`gmuxd`):

```
grid riff              grid serve                 gmuxd (shllai/gmux)
  ▼                      ▼                          ▼
spawns agent         runs the HTTP/WS          owns workspace PTYs
workspaces ──────►   workspace app ─────────►  over HMXP v1 sockets
(worktree + tab)     (state.db + SPA)          (survives restarts)
```

Restart `grid` and every `gmuxd` terminal stays alive — browsers and `Grid.app` reconnect automatically with a fresh snapshot.

## `grid riff` — the spawner

One invocation gives you a git worktree and a Grid workspace tab backed by `gmuxd` with one or more surfaces ready to go.

- **Pane array**: `--skill` and `--cmd` are repeatable; each occurrence adds one pane, in argv order.
- **Layouts**: `--layout` picks `auto` (default), `tiled`, `even-*`, or `main-*`.
- **Riff presets**: built-ins `discuss`, `incognito`, `blank` ship in the binary; add or override skills under `riff_presets` in `~/.config/grid/config.yaml`; invoke as `grid riff <name>`.
- **Parallel**: `-N <N>` spawns N workspaces; failures roll back cleanly before exiting.
- **wt passthrough**: flags after `--` go to `wt create` verbatim (e.g. `--base`, `--name`).

```bash
grid riff --skill /fab-fff --cmd "just dev"     # 2 panes (agent + dev server)
grid riff discuss -N 3                          # 3 parallel 'discuss' riff preset workspaces
```

**Prerequisites:** a git repository (or `--repo <path>`), with [`wt`](https://github.com/shllai/wt), [`gmux`](https://github.com/shllai/gmux), and your launcher on `PATH` (resolved through [`gig`](https://github.com/shllai/gig)).

See the [riff guide](docs/site/workflows.md) for the full reference.

## `grid serve` — the HTTP server

Start the HTTP server in the foreground. Configurable via `GRID_HOST` (default `127.0.0.1`) and `GRID_PORT` (default `6133`). The port also has a durable home: set `port: 4000` in `~/.config/grid/config.yaml` and run `grid daemon restart` — `GRID_PORT` still wins when set (precedence: default 6133 < config.yaml < `GRID_PORT`).

`GRID_HOST` and `GRID_PORT` control the daemon's bind address. The global `--host` flag selects a machine for a command to run on over MCP.

```bash
grid serve                                  # foreground on 127.0.0.1:6133
GRID_HOST=0.0.0.0 GRID_PORT=8080 grid serve # bind all interfaces, port 8080
```

To run it in the background, use the `grid daemon` subcommands (`start`, `restart`, `stop`, `status`). The daemon runs in its own dedicated tmux server (`grid-daemon`), isolated from stable HexoKit (`rk-daemon`) and from your workspace `gmuxd` daemons. Restart `grid` and every workspace terminal keeps running — the console reconnects automatically. To have the OS start it once at boot, run `grid daemon autostart on` — see [Start at boot](docs/site/install.md#start-at-boot).

The daemon also manages a **code-server** beside it (with the embedded `grid-code-bridge` extension), powering the `code` surface — a full editor at the tab's git root, served same-origin behind `/code/`. Details in the [install & access guide](docs/site/install.md#code-server-the-code-lens).

## Status dots — read every window at a glance

Each window in the sidebar, dashboard, and pane panel carries a single **status dot** that tells the window's **local story** — which journey runs in the pane, whether anyone is working right now, and whether the pipeline failed here — using two orthogonal channels plus three additive overlays, and a right-edge **PR glyph** for the remote story:

- **Hue = journey**: ![](https://img.shields.io/badge/building-60a5fa?label=) fab **building** (intake/apply/review) → ![](https://img.shields.io/badge/PR--ready-9ece6a?label=) fab **PR-ready / done** (ship/review-pr/done) · ![](https://img.shields.io/badge/agent-facc15?label=) an ad-hoc agent. A plain window is gray — color is reserved for a journey.
- **Shape = liveness**, the same meaning in every hue: **solid** = work happening now (agent mid-turn; floor: output flowing) · **ring** = at rest (no live worker, idle or waiting agent, parked done, quiet shell).
- **Overlays = additive flags**: a small **red center** flags a failed review/review-pr — inside the ring at rest, or as a **bullseye** (dark gap ring) over a solid while a rework agent is live; a **yellow halo** means an agent is waiting on you; a neutral **underbar** beneath the dot (sidebar row only) means the window is on the fab operator's watchlist.
- **PR glyph** (right edge): the branch's PR on GitHub — green open · yellow checks running · red failing · purple merged · gray draft. The dot never renders PR state.

![StatusDot compositional reference](https://raw.githubusercontent.com/shllai/grid/main/docs/img/status-dot-reference.svg)

See the [status dot reference](docs/site/status-dot.md) for the full legend, the per-state rendering, and the design rationale.

## Agent state

Windows running an AI agent can report a live lifecycle state in the sidebar and pane panel: **active** (turn in progress), **waiting** (blocked on you — a permission prompt or question), or **idle** (turn done, with elapsed duration). `waiting` is the state worth a glance at your phone: the agent isn't working, it's waiting for *you*.

This is opt-in and needs a one-time setup per machine — the toolkit-wide wiring covers it (and runs automatically at the end of a toolkit install):

```bash
shll setup agent            # places the shll toolkit skill + installs HexoKit's dashboard hooks
```

It delegates the hook install to `xk agent setup`, which asks `gig events install --by hexokit` to place the hook line and shows a summary before writing; `xk agent setup --uninstall` removes exactly the HexoKit-owned entries.

The setup installs agent-harness hooks into your user-global agent configs, for every agent CLI gig knows and finds installed (Claude Code, Codex, Gemini CLI, GitHub Copilot CLI, Kimi Code, OpenCode, Antigravity CLI, and any the toolkit adds later) — that stamp a `@rk_pane_agent_state` tmux pane option on lifecycle events. Each hook is a thin wrapper delegating to `xk agent hook`, so hook fixes ship in the binary and track `xk update` — no settings changes, no session restarts. Hooks work for any session, in any repo, under any workflow; re-running the setup is idempotent and never touches your other hooks. Until it's run (and agent sessions are restarted), agent state shows `—`. Codex additionally needs its native trust review: open `codex` and trust the HexoKit entries via `/hooks`.

Which native event each CLI reports — verified versions, event mappings, honest gaps — is gig's [Supported agent CLIs](https://hexokit.com/gig/clis/#lifecycle-events) table; what the hooks write is in the [agent hook integrations guide](docs/site/agent-hooks.md); the cross-repo convention is documented in [`docs/specs/agent-state.md`](https://github.com/shllai/grid/blob/main/docs/specs/agent-state.md); upgrading from an older hook generation is covered in the [install & access guide](docs/site/install.md#upgrade).

## The operator — one agent to run the server

`xk operator` opens the **operator** — a per-tmux-server singleton window running the operator-tier agent (resolved through fab-kit when it is installed, else the default launcher), role-marked so the dashboard pins it, with the `/operator` skill typed in (the chat skill served by `xk skill operator`; `xk agent setup` places the `/operator` pointer). Where `xk riff` spawns workers, the operator is the coordinator you talk to: it watches the fleet, dispatches and unblocks changes, and escalates to your phone when something needs you. Re-running switches to the existing tab. Hand it a templated work item from the shell with `xk operator request <template>` (`--list` prints the registry; a busy operator queues the request and it drains when idle).

## GUI — the host's desktop in a tile

The GUI surface runs the host's desktop as a fourth tile beside `tty`/`code`/`web`, off by default and shared by every viewer and every agent. `xk gui on` starts a private X display with a window manager and reveals the 4th tile button (⌘4). IceWM is the default desktop; pick another (LXQt, XFCE, Plasma, LXDE, MATE, Cinnamon) from Settings → `gui.wm` or with `xk gui wm <name>` — `xk gui wm --list` shows what's installed and what each missing one takes to install. See the [GUI guide](docs/site/gui.md) for desktops, resolution, phone controls, and troubleshooting.

## Drive it from your phone (HTTPS over Tailscale)

Some browser features (clipboard, secure context) require HTTPS. Accessing HexoKit from another machine on your tailnet also requires HTTPS:

1. Enable HTTPS at [DNS > HTTPS Certificates](https://login.tailscale.com/admin/dns).
2. Run `sudo tailscale set --operator=$USER` (one-time — lets `tailscale serve` run without sudo).
3. Run `tailscale serve --bg http://localhost:6123`.
4. Open `https://<machine>.<tailnet>.ts.net` on your phone or another laptop.

For a stable custom hostname or public access via Funnel, see the [Tailscale guide](docs/site/install.md#tailscale-https).

## Desktop app

A native desktop shell (`Grid.app`, `ai.shll.grid`) — an Electron window that wraps Grid and frees the browser-reserved `⌘` keyboard tier. Install and update it with the CLI (macOS and Linux):

```sh
grid desktop install    # fetch the latest shllai/grid release and install Grid.app / AppImage
grid desktop update     # same, but a no-op when already current
grid desktop status     # installed vs latest version (read-only)
```

The CLI path matters: on macOS it produces a quarantine-free, digest-verified install of `Grid.app` that opens cleanly — a browser-downloaded DMG gets blocked by Gatekeeper on every install and update. On Linux it downloads `grid-desktop-<version>-<arch>.AppImage`, verifies the release digest, extracts it into `~/.local/state/grid/desktop`, and writes a launcher entry plus a `grid-desktop` symlink in `~/.local/bin` (`grid desktop uninstall` removes it). Updates ship through `grid desktop update` or the app's **Restart to Update** menu item — the app never updates itself.

The app's welcome page connects two ways: **This Mac / This Machine** (one-click daemon start) or **a URL**. It never starts, stops, or updates anything on its own, and your `gmuxd` terminals survive every daemon action. Details and the manual fallback are in the [install & access guide](docs/site/install.md#desktop-app).

## Push notifications

Any process on the box can push a real OS-level notification to your phone or desktop — even when the dashboard tab is **closed** — via Web Push:

```sh
xk notify "deploy finished" --title "CI"
```

It's **fail-silent**: if the server is unreachable it exits 0 and prints nothing, so it never stalls a calling script or agent loop. Opt in from the browser via the **bell icon** in the top bar or `Cmd+K` → **Notifications: Enable push** (requires HTTPS or `localhost`). See the [notifications guide](docs/site/notifications.md) for setup and troubleshooting.

## Shell completion

`shll setup shell` wires tab-completion for every installed shll tool — including `hexokit` and the `xk` and `rk` aliases — into your rc file (zsh, bash), and runs automatically at the end of a toolkit install. Re-running is a no-op when the block is already present.

Prefer wiring just this tool by hand? `xk shell-init <shell>` emits the eval-safe block on its own:

```sh
eval "$(xk shell-init zsh)"   # in ~/.zshrc — also: bash, fish, powershell
```

For zsh and bash the block also keeps the tmux guard shim (`~/.local/share/rk/shims`, installed by `xk agent setup`) first on `PATH`. See [the tmux guard and your dotfiles](docs/site/customizing-tmux.md#the-tmux-guard-and-your-dotfiles).

## Command reference

| Command | What it does |
|---------|--------------|
| `xk riff` | Create a worktree + tmux window + agent/command pane(s). |
| `xk tutorial` | Open the guided tour — an agent-run `tutorial` tab in this session. |
| `xk operator` | Open the operator — the server-wide orchestrator agent tab (singleton); `request <template>` hands it a templated work item; `autopilot queue|step|stop|status|rm|resume|pause` runs spawn-and-chain queues deterministically. |
| `xk conductor` | Start or locate this machine's Conductor agent in the `_rk-conductor` session on the daemon's tmux server. The Conductor follows `xk skill conductor`. |
| `xk serve` | Start the HTTP server (foreground). |
| `xk daemon` | Manage the background daemon (`start`, `restart`, `stop`, `status`, `autostart on\|off\|status`). |
| `xk status` | Show a tmux session summary. |
| `xk url` | Print the HexoKit server URL (config-derived; a heuristic for agents, not a liveness probe). `--mcp` prints the `/mcp` MCP endpoint. |
| `xk whoami` | Print this host's canonical HTTPS URL (`tsnet` or `tailscale-serve`), MCP endpoint, display name, and transport (`-q` prints only the bare URL; `--json` emits the standard envelope). |
| `xk tailscale` | Manage HexoKit's embedded Tailscale (`tsnet`) HTTPS endpoint on the running daemon (`on`, `off`, `logout`, `status`, `rename`). |
| `xk ports` | Print the port policy — reserved blocks, daemon default, effective port, and collision warnings (not a listing of listening ports). |
| `xk skill` | Print the agent skill bundle — a static usage briefing for agents operating HexoKit. |
| `xk context` | Save, load, or list private handoff notes for agents on the same host (`save`, `load`, `list`). |
| `xk mcp` | Serve allowlisted HexoKit verbs over stdio (Claude Desktop connector command `ssh <box> xk mcp`). Use `xk mcp tools` to list a daemon’s tools and `xk mcp call` to run one over HTTP. |
| `xk notify` | Send a Web Push notification to your subscribed devices. Fail-silent. |
| `xk telemetry` | Show whether HexoKit sends anonymous usage pings and change its own switch (`status`, `enable`, `disable`). [Telemetry and privacy](docs/site/telemetry.md). |
| `xk present` | Show a file, directory, `:port`, or URL to the user as a web tile on the current window. |
| `xk cron` | Scheduled agent prompts (`add`, `edit`, `list`, `rm`, `mute`, `pin`, `tick`). |
| `xk gui` | The host's desktop as a tile — `on`/`off`/`status`, `wm` (pick a desktop; `--list` shows installed and installable ones), `resize`, and the agent verbs (`exec`, `shot`, `key`). |
| `xk doctor` | Check runtime dependencies. Run this first when something breaks. |
| `xk agent` | Agent instrumentation — `setup` installs the state hooks + tmux guard shim, usually via `shll setup agent` (see [Agent state](#agent-state)). |
| `xk code` | Run VS Code palette commands in the open `code` lens editor from the shell. |
| `xk code-server` | Manage the HexoKit-owned code-server install (`install`, `update`). |
| `xk mux` | Tmux substrate operations — server create/adopt/reap, messaging, pane capture, config scaffold, tmux guard. |
| `xk tab` | Drive a tab's UI state — layout, web tabs, code root, sidebar signals (`color`/`mark`/`note`/`flair`/`owner`) — from the shell. |
| `xk role` | Mark or unmark the current window as the server's operator. |
| `xk update` | Upgrade via `shll update hexokit` and restart the daemon. |
| `xk desktop` | Install/update the desktop app on macOS and Linux (`install`, `update`, `status`, `uninstall`). |
| `xk remote` | Use SSH-only machines as HexoKit hosts (`add`, `connect`, `list`, `status`, `disconnect`, `remove`). |
| `xk completion` | Generate shell completion scripts (or use `xk shell-init` for eval-safe output). |

Use the global `--host <name|url>` flag to run an allowlisted command through another machine's MCP endpoint. For example, `xk mux panes -L work --json --host build-1` lists panes on the remote machine's `work` server.

The `xk operator` chat and `xk conductor` both use gig's `orchestrator` role. Older gig releases that lack it use `session`.

Run `xk <command> --help` for full flag details, or see the [full command reference](https://hexokit.com/docs/commands/) for every command and flag.

## Troubleshooting

- **`xk riff` fails with "not in a tmux session"** — riff requires `$TMUX` to be set. Start tmux first (`tmux new -s work`), then run `xk riff` inside it.
- **`xk riff` fails with "wt not found"** — you installed the minimal HexoKit-only set, which leaves out `wt`. Add it with `shll install wt`, or re-run `curl -fsSL https://shll.ai/install | sh` for the full toolkit (see [https://shll.ai](https://shll.ai)).
- **`xk riff` fails with "not inside a git repository"** — riff creates a worktree, so it needs a repo. `cd` into one, or pass `--repo <path>` naming the repo's top-level directory.
- **Agent state shows `—` for every window** — run `shll setup agent` once on the machine, then start a fresh agent session (hooks apply to new sessions, not already-running ones). A pane sitting at a plain shell also reads `—` by design.
- **Daemon misbehaving and a plain restart doesn't help** — `xk daemon restart --full` kills the entire rk-daemon tmux server (including the `rk-jobs`, `rk-code-server`, and `rk-remotes` sibling sessions) so the start births a genuinely fresh server, then reconnects any remote tunnels that were up. It refuses to run from a pane inside the rk-daemon server itself, where the kill would take down the invoking pane mid-restart.
- **Activity Monitor's Energy tab blames HexoKit for agent CPU (macOS)** — a daemon started as a child of an app puts its tmux server and every agent in that app's resource coalition. `xk daemon start --via-launchd` (and `xk daemon restart --via-launchd`) starts it through a one-off launchd job instead, so the agents get a coalition of their own. The desktop app passes it for you when your HexoKit CLI supports it; it can't be combined with `start --force`.
- **Anything else broken** — run `xk doctor`. It checks tmux, `wt`, the launcher binary, port availability, and prints per-dependency status.
