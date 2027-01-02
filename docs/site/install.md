# Install & access

How to install Grid, run headless `gridd` under OS supervision, use packaged `Grid.app`, keep components up to date, diagnose issues offline, and reach Grid over Tailscale HTTPS.

## Install

Install via the [shll toolkit](https://shll.ai) bootstrap:

```bash
curl -fsSL https://shll.ai/install | sh
```

This installs the toolkit — including standalone `grid` (`shllai/grid`), headless `gridd`, its managed `gmux`/`gmuxd` terminal engine (`shllai/gmux`), and sibling tools (`wt`, `fab-kit`, `gig`, …) — directly from GitHub Releases (`grid-{version}-{os}-{arch}.tar.gz` and `gmux-{version}-{os}-{arch}.tar.gz` verified against `checksums.txt`) with zero Homebrew or `sudo` prerequisite.

You can also install individual `shll` profiles:

```bash
shll install grid          # standalone CLI client only
shll install gridd         # headless server + CLI + gmux/gmuxd (for headless Linux/macOS hosts)
shll install grid-desktop  # packaged Grid.app / grid-desktop only (SHA256-verified)
shll install grid --all    # full stack: CLI, gridd, gmux/gmuxd, and Grid.app
```

Install your agent CLI (Claude Code, Codex, …) before Grid, or run `grid agent setup` after installing one — the install wires dashboard hooks only for agent CLIs already on your `PATH`.

### Clean headless server quickstart

On a server or local development machine:

```bash
grid daemon supervise on --now  # register & start supervised headless gridd (or `grid daemon start`)
grid riff                       # spawn an agent workspace (--skill /name picks the slash-command)
```

`gridd` listens on port **6133** by default (isolated from HexoKit on `:6123`) and runs headless without serving a browser SPA (`GET /` returns `404` JSON `headless_server`). Connect to it with packaged `Grid.app` (`grid desktop install` or `shll install grid-desktop`) or drive it with the `grid` CLI.

To move the port durably, set `port: 4000` in `~/.config/grid/config.yaml` and run `grid daemon supervise restart` (`GRID_PORT` still wins when set; precedence: default 6133 < `config.yaml` < `GRID_PORT`).

`shll setup agent` (which delegates to `grid agent setup` and runs automatically at the end of a toolkit install) installs agent-harness hooks into your user-global agent configs — Claude Code, Codex, Gemini CLI, GitHub Copilot CLI, Kimi Code, OpenCode, and Antigravity CLI, each wired when its binary is on `PATH` — so terminals running an agent report live **active/waiting/idle** state in Grid. Codex additionally needs its native trust review (`/hooks` inside `codex`). On upgrades from older Grid releases, `grid update --post-swap` and `grid agent setup` idempotently migrate Grid-managed hooks (`grid agent hook`), browser shims (`grid present open`), and legacy startup units (`grid daemon supervise`) while leaving user-owned files and separate HexoKit installs untouched; restart already-running agent sessions (and run `/hooks` in Codex if prompted) to reload updated hook commands cached at session startup. See the [agent hook integrations](agent-hooks.md) page for details.

## OS supervision & service restarts (`gridd`)

OS-supervised headless `gridd` is the default server lifecycle on Linux (`systemd --user`) and macOS (`launchd`):

```bash
grid daemon supervise on --now   # install, enable, and start gridd (`grid daemon start` does this too)
grid daemon supervise status     # offline-capable status of gridd + the host's lazy gmuxd engine
grid daemon supervise restart    # restart gridd cleanly without touching live gmuxd terminals
grid daemon supervise stop       # intentionally stop gridd (live gmuxd terminals keep running)
grid daemon supervise logs       # tail recent gridd logs
grid daemon supervise diagnose   # full offline diagnostics (server loss vs real engine loss)
grid daemon supervise off --stop # remove OS registration (and optionally stop gridd)
```

`grid daemon start`, `stop`, `restart`, and `status` default to supervised `gridd` on supported hosts (falling back cleanly in containers without systemd).

- **Live terminals survive `gridd` restarts, stops, and crashes.** Each host runs one Workspace and one lazy `gmuxd` terminal engine in an independent OS unit/job (`grid-mux.service` on Linux systemd, `ai.shll.grid.mux` on macOS launchd; started on demand when a terminal Tab opens) and sibling tmux services stay isolated. Restarting or stopping `gridd` never interrupts running agents, PTY state, terminal identity, or workspace/plan state.
- **Linux (`systemd --user`)** — installs `~/.config/systemd/user/gridd.service` with `KillMode=process` and `Restart=on-failure`, verifies `gmuxd` reachability in your login shell, enables the unit, and ensures user lingering (`loginctl enable-linger <user>`, falling back to `sudo loginctl enable-linger <user>` on TTY or `sudo -n`). If lingering cannot be enabled interactively, it rolls back cleanly and prints:
  ```bash
  sudo loginctl enable-linger "$USER"
  ```
  `grid daemon supervise off` removes the unit and leaves lingering enabled.
- **macOS (`launchd`)** — installs `~/Library/LaunchAgents/ai.shll.grid.gridd.plist` with `KeepAlive` on crash, `ThrottleInterval=5`, and `AbandonProcessGroup=true` (starts at **login only**, not boot). Logs write to `~/.local/state/grid/logs/gridd.log`.
- **Login profile environment.** `gridd` starts through your login shell (`~/.zprofile` or `~/.bash_profile` / `~/.profile`, **not** `~/.zshrc` / `~/.bashrc`), so keep `PATH` and credentials in your login profile.
- **Offline diagnostics.** When `Grid.app` or CLI cannot reach `gridd`, run `grid daemon supervise status` or `grid daemon supervise diagnose --json` locally — it inspects the OS service manager, port owner, `state.db` (read-only), live `gmuxd` sockets over HMXP, and logs without requiring `gridd` to be running, distinguishing `server_down_engines_alive` from `server_up_engine_lost` or `both_down`.

## Upgrade

```bash
grid update
```

`grid update` delegates to `shll update grid` (with SHA256 verification and atomic swap) and runs `grid update --post-swap`, which refreshes any stale `gridd` supervision unit non-interactively and restarts a running `gridd` while leaving live `gmuxd` workspace terminals running. It also updates `Grid.app` and Grid-managed `code-server` when installed. `gmux`/`gmuxd` is a separate toolkit dependency updated independently via `shll update gmux` (or `gmux update` when standalone).

## Desktop app (`Grid.app`)

Packaged `Grid.app` (`grid-app://ui/`) is the default desktop client on macOS, Linux, and Windows, freeing browser-reserved `⌘` chords and connecting one local app to multiple remote or local headless `gridd` hosts. Install and update it via `shll` or the CLI:

```bash
shll install grid-desktop # or `grid desktop install`
grid desktop update       # no-op when already current
grid desktop status       # installed vs latest version (read-only)
```

On macOS the CLI/shll path produces a quarantine-free, SHA256-verified, `codesign --verify --deep --strict` checked install of `/Applications/Grid.app`. On Linux it verifies the release SHA256 digest (`grid-desktop-checksums.txt`), extracts `grid-desktop-<version>-<arch>.AppImage` into `~/.local/state/grid/desktop/<version>/` with an atomic `current` symlink, and writes a `.desktop` entry + `~/.local/bin/grid-desktop`. On Windows, download `grid-desktop-<version>-x64.exe` from [GitHub Releases](https://github.com/shllai/grid/releases/latest).

### Standalone desktop usage (no local CLI or `gridd` required)

You can run `Grid.app` / `grid-desktop` on a clean Mac or workstation with **only the desktop app installed** (no local `grid` CLI or `gridd`):

- **Packaged UI offline boot**: `Grid.app` ships the React UI locally (`grid-app://ui/`), boots offline with zero local CLI subprocess spawns when no local `grid` is installed, and marks local server controls optional (`not installed (optional)`).
- **Direct URLs & SSH tunnels**: connect to remote headless `gridd` VMs directly (HTTPS / Tailscale URL) or through an app-owned **SSH Tunnel** directly inside the Add Host form. SSH tunnel definitions live only in desktop-local `<userData>/hosts.json` (never in `~/.config/grid/hosts.yaml`), and `Grid.app` closes its local `ssh` forwards on quit while leaving remote `gridd` and `gmuxd` sessions running uninterrupted.
- **SSH tunnel prerequisites**: OpenSSH client (`ssh`) on `PATH`, non-interactive key-based / `ssh-agent` / `~/.ssh/config` authentication, and the remote host key already trusted in `~/.ssh/known_hosts`.
- **Standalone updates without the CLI**: when no `grid` CLI is installed, `Grid.app` checks GitHub Releases periodically and offers **Download Update (vX.Y.Z available)…** in the App/File menu. When `grid` CLI is installed, **Restart to Update** drives `grid desktop update` automatically.
- **Shared host registry & login recovery**: `Grid.app` shares `~/.config/grid/hosts.yaml` (`GRID_CONFIG_DIR`) with `grid hosts` via cross-process locking, while keeping per-window host selection and `GRID_API_TOKEN` bearer auth tokens strictly in memory.

When local `grid`/`gridd` IS installed, **This Mac** / **This Machine** detects supervised `gridd` state offline and **Start** / **Restart** / **Stop** drive `grid daemon supervise` explicitly without disturbing live `gmuxd` terminals.

## Preserved resource endpoints & code-server

Headless `gridd` preserves every server-side resource endpoint and `Grid.app` routes them to the bound host origin:

- `/code/*` — `gridd`-managed **code-server** (powered by embedded `grid-code-bridge`, loopback-only on `GRID_PORT+2`, or `GRID_CODE_SERVER_PORT`).
- `/present/*` — live file/directory previews (`grid present <path>`) with Markdown/Excalidraw viewer support and `?raw=1`.
- `/files/*`, `/proxy/{port}/*`, `/api/plans/{id}/artifacts/*` — workspace files, local port reverse proxy, and plan artifacts.
- `/ws/gui/{id}` and `/ws/tunnel` — host GUI RFB relay and web-tile TCP tunnel.

## Linear workspaces

[Connect Grid to Linear](linear.md) using the built-in OAuth app or your own registration. The guide covers desktop and SSH sign-in, verification, and linking a project.

## Prerequisites & diagnostics

- **Primary terminal engine**: `gmux` / `gmuxd` (`shllai/gmux`, installed on work hosts with `shll install gridd` or `shll install grid --all`).
- **Worktree spawner (`grid riff`)**: [`wt`](https://github.com/shllai/wt), [`gig`](https://github.com/shllai/gig), and your agent CLI on `PATH`.
- **Optional tmux (≥ 3.4)**: required only for sibling services (`grid-jobs`, `grid-code-server`, `grid-gui`) or legacy tmux import.
- **Optional GUI tile**: `tigervnc-standalone-server` and `icewm` on Linux (`grid gui status`).

When something breaks, run:

```bash
grid doctor
grid daemon supervise diagnose
```

`grid doctor` checks `gmuxd`, `state.db`, `gridd supervision`, optional `tmux`, `code-server`, `gig`, agent hooks, and port availability.

## Development

Run `just doctor` to check development prerequisites (Node 22.22+, pnpm, just, Go 1.24+, air, direnv), then:

```bash
just setup             # one-time: frontend/code-bridge deps, Playwright, pinned gmux/tmux, .env.local
just dev               # watch mode: Go backend (`grid serve` via air) + Vite dev server on derived port
just dev --port 4000   # explicit port (Vite on 4000, backend on 4001, code-server on 4002)
just prod              # build and run foreground headless `dist/gridd`
```

## Tailscale HTTPS

`gridd` binds to `127.0.0.1` by default. Enable Tailscale HTTPS (`grid tailscale on` for embedded `tsnet`, or `tailscale serve --bg http://localhost:6133`) so remote `Grid.app` clients, `grid --host`, and Web Push notifications (`grid notify`, requiring HTTPS or `localhost`) can reach the host securely.

### Prerequisites

Enable HTTPS on your tailnet in the [Tailscale admin console](https://login.tailscale.com/admin/dns) under **DNS > HTTPS Certificates**, then grant operator access:

```sh
sudo tailscale set --operator=$USER
```

### Quickstart

```sh
tailscale serve --bg http://localhost:6133
```

Your host is now reachable at `https://<machine>.<tailnet>.ts.net` (or use `grid tailscale on` for built-in `tsnet`). Check status with `grid whoami` or `tailscale serve status`.

> **Security warning:** A Grid URL grants access to workspace terminals on the host as the `gridd` user. Grant tailnet ACLs only to devices you trust at least as much as the host, and avoid exposing an unauthenticated Grid port to the public internet.
