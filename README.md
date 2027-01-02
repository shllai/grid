# <img src="https://raw.githubusercontent.com/shllai/grid/main/assets/logo.svg" alt="Grid logo" width="32" height="32"> Grid

> Part of the [shll toolkit](https://shll.ai) (originated from [HexoKit](https://github.com/shllai/hexokit)).

[![Latest release](https://img.shields.io/github/v/release/shllai/grid)](https://github.com/shllai/grid/releases) [![Downloads](https://img.shields.io/github/downloads/shllai/grid/total)](https://github.com/shllai/grid/releases) [![Stars](https://img.shields.io/github/stars/shllai/grid?style=social)](https://github.com/shllai/grid/stargazers)

**Your workspaces and terminals, across multiple headless hosts from packaged `Grid.app`, the CLI, and your phone.** Grid is a standalone workspace and agent orchestration app backed by [`gmux`](https://github.com/shllai/gmux) (`gmux`/`gmuxd`) and a sole-writer embedded SQLite workspace store (`$XDG_STATE_HOME/grid/grid/state.db`) — running cleanly side-by-side with HexoKit (`:6123`) on its own port (`:6133`), config (`~/.config/grid`), state (`~/.local/state/grid`), and `Grid.app`.

What makes it so good right now is what tends to run in those terminals: **AI coding agents, many at once.** `grid riff` spawns each one in its own [git worktree](https://github.com/shllai/wt), and `Grid.app` lets you watch and drive the whole fleet across hosts. Each host runs one Workspace and one lazy `gmuxd` engine in an independent OS unit/job (`grid-mux.service` / `ai.shll.grid.mux`), so restarting `gridd` keeps every live agent, PTY, terminal identity, and plan state intact.

## Install

```sh
curl -fsSL https://shll.ai/install | sh
```

Installs the shll toolkit — including standalone `grid`, headless `gridd`, and its managed `gmux`/`gmuxd` terminal engine — directly from GitHub Releases (`shllai/grid` and `shllai/gmux`) with SHA256 verification and zero Homebrew or `sudo` prerequisite. Profile-scoped installs (`shll install grid`, `shll install gridd`, `shll install grid-desktop`, `shll install grid --all`) are also supported.

Install your agent CLI (Claude Code, Codex, …) before Grid, or run `grid agent setup` after installing one — the install wires hooks only for agent CLIs already on your `PATH`.

See the [install & access guide](docs/site/install.md) for clean installation, OS supervision, service restarts, and troubleshooting.

[Connect a Linear workspace](docs/site/linear.md) to use plans in Grid, including setup for a custom OAuth app.

## Quick start

Start supervised headless `gridd` on your host and connect with packaged `Grid.app`:

```bash
grid daemon supervise on --now  # register & start OS-supervised headless gridd on :6133
shll install grid-desktop       # or `grid desktop install` — install packaged Grid.app
grid riff                       # spawn an agent workspace (--skill /name picks the slash-command)
```

`grid daemon start` also installs/starts supervised `gridd` by default on Linux (`systemd --user`) and macOS (`launchd`). In `Grid.app`, connect to local `gridd` via **This Mac / This Machine**, or add remote headless `gridd` hosts over HTTPS/Tailscale or SSH tunnels (no local CLI/daemon needed on a client Mac).

To upgrade later, `grid update` delegates to `shll update grid`, refreshes stale supervision units non-interactively, and restarts running `gridd` while leaving live `gmuxd` terminals untouched.

## Why Grid?

|  | Grid |
|--|---------|
| **It is** | A standalone, keyboard-first **client–server workspace and terminal console** (`gridd` headless server + packaged `Grid.app` + `grid` CLI) backed by `shllai/gmux` (`gmuxd`) and sole-writer SQLite workspace authority. |
| **It isn't** | An agent wrapper. It doesn't speak any agent's protocol, parse any agent's output, or care what's in the pane. That's deliberate — it's what makes it outlive whichever agent you run. |

- **One command per parallel agent** — `grid riff` creates a worktree, opens a Grid tab backed by `gmuxd`, and launches your agent. `grid riff -N 3` spawns three workspaces in parallel; failures roll back cleanly.
- **One local `Grid.app`, many headless `gridd` hosts** — packaged React UI (`grid-app://ui/`) boots offline, switches between direct HTTPS/Tailscale and SSH-tunneled hosts, and isolates each host's guest sessions.
- **Mobile-first, keyboard-first** — `Cmd+K` command palette is the primary discovery surface.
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

Grid separates client UI (`Grid.app` + `grid` CLI), sole-writer headless workspace orchestration (`gridd` + `state.db`), and live terminal ownership (`gmuxd`):

```
Grid.app / grid CLI       supervised gridd            gmuxd (shllai/gmux)
        ▼                        ▼                            ▼
packaged UI & API ───────► headless HTTP/WS ──────────► detached workspace PTYs
clients (multi-host)       (state.db + resources)       over HMXP v1 sockets
                           no embedded SPA              (independent OS units)
```

Restart `gridd` (`grid daemon supervise restart` or `grid daemon restart`) and every `gmuxd` terminal, running agent, and plan state survives untouched — `Grid.app` and the CLI reconnect automatically.

## `grid riff` — the spawner

One invocation gives you a git worktree and a Grid workspace tab backed by `gmuxd` with one or more surfaces ready to go:

```bash
grid riff --skill /fab-fff --cmd "just dev"     # 2 panes (agent + dev server)
grid riff discuss -N 3                          # 3 parallel 'discuss' riff preset workspaces
```

See the [riff guide](docs/site/workflows.md) for `--layout`, presets, `-N`, and `wt` passthrough flags.

## `gridd` & `grid daemon` — the headless server

OS-supervised `gridd` is the default background server on `:6133` (`GRID_HOST` / `GRID_PORT` / `~/.config/grid/config.yaml` `port:`). It embeds zero browser SPA bytes while preserving all API and resource endpoints (`/code/*`, `/present/*`, `/files/*`, `/proxy/*`, `/api/plans/{id}/artifacts/*`, `/ws/gui/*`, `/ws/tunnel`).

```bash
grid daemon supervise on --now   # register & start supervised gridd (`grid daemon start` does this too)
grid daemon supervise status     # offline server + gmuxd engine summary (`grid daemon status`)
grid daemon supervise restart    # restart gridd without killing live gmuxd terminals (`grid daemon restart`)
grid daemon supervise stop       # stop gridd without killing live gmuxd terminals (`grid daemon stop`)
grid daemon supervise diagnose   # full offline diagnostics (distinguish server loss vs engine loss)
```

`grid serve` remains solely as a local/dev foreground entrypoint (serving `app/frontend/dist` when present on disk or proxied behind Vite in `just dev`).

## Status dots & agent state

Each window in the sidebar carries a single **status dot** (**hue** = journey: blue fab building, green PR-ready/done, yellow ad-hoc agent, gray plain; **shape** = liveness: solid working, ring at rest; **overlays** = red failed review, yellow waiting halo, watchlist underbar) plus a right-edge PR glyph. See the [status dot reference](docs/site/status-dot.md).

Run `shll setup agent` (or `grid agent setup`) once per machine so agent CLIs (Claude Code, Codex, Gemini CLI, GitHub Copilot CLI, Kimi Code, OpenCode, Antigravity CLI) report live **active/waiting/idle** state via `grid agent hook`. See [agent hook integrations](docs/site/agent-hooks.md).

## Desktop app (`Grid.app`)

Install or update `Grid.app` (`ai.shll.grid`) via `shll install grid-desktop` or `grid desktop install|update|status`. On macOS this yields a quarantine-free, SHA256-verified install; on Linux it installs a digest-verified AppImage under `~/.local/state/grid/desktop` + `~/.local/bin/grid-desktop`. Clean client machines require zero local `grid` CLI or `gridd` installation; direct HTTPS/Tailscale URLs and SSH tunnels work out of the box. Details in [install & access](docs/site/install.md#desktop-app).

## Tailscale HTTPS, operator, GUI, notifications & shell completion

- **Tailscale HTTPS**: `grid tailscale on` (embedded `tsnet`) or `tailscale serve --bg http://localhost:6133` exposes `gridd` at `https://<machine>.<tailnet>.ts.net` for remote `Grid.app` clients, `grid --host`, and Web Push (`grid notify`, fail-silent). See [notifications](docs/site/notifications.md) and [Tailscale HTTPS](docs/site/install.md#tailscale-https).
- **Host Operator**: `grid operator` opens the singleton coordinator window; `grid operator request <template>` and `grid operator autopilot` drive structured orchestration.
- **GUI tile**: `grid gui on` starts a private Linux X/VNC desktop (`grid-gui`) rendered behind `/ws/gui/*` and driven by `grid gui exec|shot|...` ([GUI guide](docs/site/gui.md)).
- **Shell completion**: `shll setup shell` or `eval "$(grid shell-init zsh)"`.

## Command reference

| Command | What it does |
|---------|--------------|
| `gridd` | Foreground headless Grid server (default production server binary). |
| `grid daemon` | Manage background `gridd` (`start`, `stop`, `restart`, `status`, `supervise on\|off\|start\|stop\|restart\|status\|logs\|diagnose`). |
| `grid serve` | Foreground HTTP server for local dev/filesystem SPA serving (`just dev`). |
| `grid riff` | Create a worktree + Grid workspace tab backed by `gmuxd` + agent/command pane(s). |
| `grid desktop` | Install/update `Grid.app` on macOS and Linux (`install`, `update`, `status`, `uninstall`). |
| `grid hosts` | Manage shared peer hosts in `hosts.yaml` (`add`, `link`, `list`, `remove`, `check`). |
| `grid operator` | Open or message the Host Operator (`request`, `autopilot`, `track`, `brief`, `fleet`). |
| `grid plan` | Linear-backed Plan Machine (`auth`, `init`, `list`, `bind`, `show`, `tick`, `inbox`, `answer`, `reject`, `propose`). |
| `grid url` / `grid whoami` | Print config-derived local server URL (`:6133`) or canonical Tailscale HTTPS URL. |
| `grid tailscale` | Manage embedded Tailscale (`tsnet`) on running `gridd` (`on`, `off`, `status`, `rename`, `logout`). |
| `grid present` | Attach a file, directory, `:port`, or URL to the current tab's web tile (`/present/*`, `/proxy/*`). |
| `grid workspace` / `grid page` | Inspect and update the singleton host Workspace (`host_<12>`) and manage Pages (`pg_<12>`). |
| `grid tab` / `grid term` | Create, move, close, restore, and resolve Tabs (`tab_<12>`) and operate terminal Tabs (`send`, `await`, `capture`, `kill`, `list`, `respawn`). |
| `grid code` / `grid code-server` | Run VS Code palette commands via `grid-code-bridge` and manage `code-server` (`/code/*`). |
| `grid gui` / `grid notify` / `grid cron` | Drive the host GUI tile, send fail-silent Web Push alerts, and schedule prompts. |
| `grid doctor` / `grid update` | Check runtime dependencies (`gmuxd`, `state.db`, `gridd supervision`) and upgrade via `shll update grid`. |
| `grid skill` / `grid mcp` | Print the agent skill bundle (`grid skill <topic>`) and run MCP stdio/HTTP calls (`--host <name\|url>`). |

## Troubleshooting

- **`gridd` stopped or unreachable from `Grid.app` / CLI**: run `grid daemon supervise status` or `grid daemon supervise diagnose` offline to see whether only `gridd` stopped (`server_down_engines_alive` — restart with `grid daemon supervise start`, live `gmuxd` terminals stay intact) or an engine exited (`server_up_engine_lost` / `both_down`).
- **Anything else broken**: run `grid doctor` to verify `gmuxd`, `state.db` (schema v3 / API v2), `gridd supervision`, `wt`, `gig`, agent hooks, and port availability.
- **Clean dev setup (schema v3 / API v2)**: `gridd` refuses incompatible pre-v3 `state.db` files read-only without mutating them (and refuses non-v2 API clients with HTTP `426`). There is no migration: to start fresh, stop the server with `grid daemon stop`, move `${XDG_STATE_HOME:-$HOME/.local/state}/grid/grid/state.db` (and `state.db-wal` / `state.db-shm`, if present) together to a backup folder, then run `grid daemon start`. If the store came from a newer Grid, run `grid update` instead. `grid doctor` and `grid daemon supervise diagnose` say which case applies.
