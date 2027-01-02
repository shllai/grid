# Clients, server and terminal lifetime

[Architecture](architecture.md) · [Client contract](api.md) · [Workspace model](grid-pages/index.md)

## Why two binaries and a desktop app?

A VM should be able to run a plan with no display, browser bundle or laptop connection. A Mac should be able to control several such VMs without running local workloads. Splitting the programs makes those installation and upgrade choices independent.

| Install with `shll install …` | What runs here | Why |
|---|---|---|
| `grid` | CLI client only | People, scripts and agents can address a remote server. |
| `grid-desktop` | Grid.app with its own UI | Can start offline, edit hosts and connect to independently reachable HTTPS servers without the CLI or a local daemon. |
| `gridd` | Headless service with matching CLI, code bridge assets and managed gmux dependency | The CLI supports local hooks and automation. Terminal work needs no desktop. |
| `grid --all` | Both clients and the local work host | The same workstation can run local work and manage remote hosts. |

Both client profiles can coexist without the server. Neither pulls in gmux or tmux. The full install skips the desktop on headless Linux. On a work host the installer updates `grid` and `gridd` together. The checked archive includes both executables and `code-bridge/{grid-code-bridge.vsix,VERSION}`. Keep live engines, saved hosts and components needed by other installed profiles intact. See [SHL-176](https://linear.app/shllai/issue/SHL-176), the [installer profiles](https://github.com/shllai/shll-cli/blob/main/docs/site/standards/install-composition.md) and the [installer change](https://github.com/shllai/shll-cli/pull/164).

## Which frontend?

**Grid.app is the primary desktop client.** Electron packages the React UI locally. The desktop and CLI are peers. Both use the selected server’s host API for workspace operations. The UI never needs to spawn a CLI. See [Tailscale ownership and local transport](hosts.md#local-access-and-tailscale) for private hosts.

| Option considered | Benefit | Decision and cost |
|---|---|---|
| Serve the whole browser app from every VM | Open a URL on an arbitrary device with no client install | Declined as a deployment requirement. It couples UI updates to every server and makes the shell depend on host availability. We give up universal zero-install desktop access. |
| Rewrite the desktop in native macOS views | Native controls and OS integration | Defer the rewrite. Electron preserves the existing renderer, editors and layout work across platforms at the cost of a bundled runtime and a privileged bridge to secure. |
| Package the React client | One UI install, offline startup and independent connections to multiple hosts | Selected. The desktop owns windows, shortcuts, history, host selection and recovery. A future **Grid Mobile** would be a separate client of the same service. |

[Connecting Grid hosts](hosts.md) distinguishes adding a reachable host from receiving automatic registration. Receiving automatic registration needs an inbound HTTPS endpoint. A client-only install can reach independent HTTPS origins directly. Tailnet connections require the local Grid service.

Keep browser development and tests, optional filesystem UI serving via `grid serve` and [host resource routes](api.md). Removing mandatory SPA delivery leaves previews, editor assets, tunnels and clickable links usable. For [Grid Pages links](grid-pages/index.md#opening-a-link), a headless `gridd` serves a minimal browser launch page directly at the registered HTTPS origin. The internal `grid-app://ui/` origin loads trusted packaged code. Only the registered main frame for the bound host gets privileged IPC. Guest web content runs isolated without the preload. See [SHL-170](https://linear.app/shllai/issue/SHL-170), [SHL-173](https://linear.app/shllai/issue/SHL-173), [SHL-175](https://linear.app/shllai/issue/SHL-175) and [SHL-179](https://linear.app/shllai/issue/SHL-179).

## Who writes and schedules?

`gridd` is the sole writer to the host's Grid store (`${XDG_STATE_HOME:-~/.local/state}/grid/grid/state.db`, SQLite WAL, schema v3). It holds the server lock before accepting writes and owns the Operator, Plan Bindings, and cron locks. A second service using the same state directory fails at startup. Incompatible database schema versions (such as pre-v3 `state.db` files) are refused read-only without mutating the file. `grid doctor` and `grid daemon supervise diagnose` give the recovery step: move an older or damaged store aside as a backup, or upgrade Grid for a newer one. A separate CLI writer or a scheduler inside every viewer would race layout changes and could launch duplicate workers.

The service runs PlanTick, Autopilot, PR probes and cron locally for plans owned by that host (`owner_host` fencing) across multi-plan `plan_bindings` on the host's singleton `host_<12>` Workspace. Desktop, CLI and MCP use the bound host's HTTP API for plan inspection, deliberate execution-host handoff, and recovery. Internal jobs call those operations directly to avoid a CLI-to-server loop. Local hooks can record transient observations while offline. Linear owns plan content and dependencies, GitHub owns PR and check evidence. [Plan execution](plan-to-plan/spec-plan-machine.md) describes how the service reconciles them. See [SHL-171](https://linear.app/shllai/issue/SHL-171) and [SHL-174](https://linear.app/shllai/issue/SHL-174).

## Why keep gmux separate?

Absorbing `gmux` and `gmuxd` would simplify packaging and remove a socket boundary. It would also tie every live shell to server crashes, restarts and updates. Keep [gmux](https://github.com/shllai/gmux) as a [pinned product dependency](../../configs/gmux/pinned-version.env). Its CLI is useful for diagnostics. The independent engine owns PTYs, child processes, screen state and scrollback. `gridd` relays terminal streams over a local Unix socket using HMXP v1.

The client–server baseline gave each Workspace its own engine for isolation. **Grid Pages chooses one lazy engine per host.** Pages share it, so moving a Tab needs only a layout transaction. The trade-off is a larger failure domain if that engine dies. Private engine IDs stay inside the server. See [SHL-150](https://linear.app/shllai/issue/SHL-150) and [SHL-185](https://linear.app/shllai/issue/SHL-185).

## Who starts the server?

Run `gridd` in the foreground under the OS service manager. A `grid-daemon` Workspace inside gmux creates a bootstrap cycle. The server would depend on a terminal engine it is responsible for finding or creating. An empty installation must start with zero terminals and zero engines.

| System | Server | Engine separation |
|---|---|---|
| Linux | `gridd.service` under systemd user supervision, with lingering for unattended operation | Separate transient user unit. Detaching alone leaves the process in the server's control group. |
| macOS | `ai.shll.grid.gridd` LaunchAgent in the user's login session | Separate launchd job. Login supervision offers no guarantee across logout. |
| Development or external supervisor | Run `gridd` directly | Detached direct spawn where a service manager is unavailable. |

`grid daemon` controls the local supervised service. On launch, `Grid.app` boots directly into the live `/workspace` shell without blocking window render and asynchronously auto-starts a stopped local supervised `gridd` when `localDaemon.autoStart` is enabled (default `true` in `<userData>/prefs.json`, configurable offline under **Settings → Hosts → This computer**). Opting out (`localDaemon.autoStart: false`) or explicitly stopping the local server suppresses auto-start for the rest of the app session; when `gridd` is not installed and 0 hosts are registered, `Grid.app` stays live with the ephemeral `Welcome` tab and offline `Settings`. Optional sibling services and imported tmux sessions can have their own lifetimes. Their existence does not make tmux a prerequisite for Grid startup. See [SHL-172](https://linear.app/shllai/issue/SHL-172) and [SHL-179](https://linear.app/shllai/issue/SHL-179).

| Event | Required outcome |
|---|---|
| Client quits or connection drops | Keep workers, plans and PTYs running on `owner_host`; never fail over automatically. UI surfaces stale state and guards offline handoff until reconnect, then reconciles fresh plan snapshots and pending `op_id` receipts (`GET /api/grid/ops/{opId}`). |
| Server stops, crashes or upgrades | Keep the engine alive. On restart verify the same engine, child PIDs and terminal identities, refresh snapshots and resume each attempt once. |
| Engine unreachable | Diagnose ownership and connectivity before deciding it is lost. Avoid starting a competing engine. |
| Engine dies or machine reboots | Report lost sessions honestly (`lost_terminal_count`, `restorable`, `last_cwd`, optional `resumable_agent`). Users explicitly bulk-respawn selected terminals via `<host> · Host` (**Restore N** sidebar pill) or `grid tab restore` (`POST /api/grid/tabs/respawn-batch`), preserving `tab_<12>` IDs, Page layouts, cwds, and Operator bindings with opt-in agent session resume and per-tab partial-failure reporting. Never replay commands to simulate continuity. |
| User closes a terminal Tab | End that one session. Preserve sibling terminals and reconcile interrupted work. |
