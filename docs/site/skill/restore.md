# Grid skill: restore

Depth for one job: **bringing lost or exited terminal Tabs and their agent conversations back after a reboot or engine loss**. Static topic page (`grid skill restore`); the [core bundle](../skill.md) covers when to reach for Grid.

Gate first, since Grid is optional:

```sh
command -v grid >/dev/null 2>&1 || exit 0
```

Restore is **user-initiated only**: run this page when the user asks, never from a timer or hook. Each Grid host runs one Workspace and one lazy `gmuxd` engine in an independent OS unit/job (`grid-mux.service` / `ai.shll.grid.mux`), which already survives planned `gridd` restarts without needing restore. When a reboot or engine loss terminates `gmuxd`, terminal Tabs remain durably placed in the Workspace and can be restored in place preserving their `tab_<12>` IDs, canonical URLs, layouts, working directories, and Operator bindings.

**Idle-at-composer rule:** Resumed agents load their transcript (`gig start session --resume <cli>:<id> --`) and sit **idle at the composer** waiting for input. **Never auto-prompt** resumed agents. Only message a terminal Tab if the user explicitly asks.

## 1. Fast path: single host

Inspect lost terminal count (`lost_terminal_count` and per-Tab `restorable: true`), then restore all lost terminals (or specific Tab IDs) with `--resume`:

```sh
grid workspace show --json                           # inspect lost_terminal_count and restorable Tabs
grid tab restore --all --resume --json               # restore all lost terminals + resume verified agents idle
grid tab restore tab_<12>                            # restore one specific terminal Tab (or pass multiple IDs)
grid term respawn tab_<12>                           # respawn a single exited or lost terminal Tab in place
```

## 2. Fast path: multi-host (Operator)

When recovering across remote Grid hosts registered in `~/.config/grid/hosts.yaml`:

```sh
grid hosts list --json                               # enumerate registered hosts
grid workspace show --host <name> --json             # inspect lost_terminal_count on that host
grid tab restore --all --resume --host <name> --json # restore + resume idle at composer
```

Inspect each restored host after restore:

```sh
grid term list --host <name> --json
```

Report per host: restored Tabs (`tab_<12>` and canonical URLs), resumed `<cli>:<id>` agents (sitting idle at composer), any terminal sitting on a trust prompt (`waiting` — confirm with the user before sending keys), and any non-agent shells left at their recorded `cwd`.

## Over MCP

An MCP client inspects the host Workspace and terminal Tabs directly:

| Step | Tools |
|------|-------|
| 1. Inspect Workspace | `grid_workspace()` — check `lost_terminal_count` and Tab states |
| 2. List terminals | `panes()` — enumerate terminal Tabs (`tab_<12>`, `state`, `agent_state`) |
| 3. Inspect screen | `capture(target, lines)` — read scrollback on any `waiting` prompt |
| 4. Answer or guide | `answer(target, key)` or `send(target, message)` + `await(target, until, timeout)` (only if user asks) |

## 4. Verify, trust prompts, and boundaries

- **Trust prompts** (e.g. `$HOME`): `grid term list --json` shows `waiting`. Capture the terminal with `grid term capture <tab_id>`; only accept (`--key Down` + `--key Enter`) if the user asks.
- **Workers belong to their operator.** Do not prompt worker terminals directly; resume the operator and let the user or operator drive.
- **Non-agent commands** (`doppler`, tunnels, dev servers) are never relaunched; list them from the restore output so the user can restart what they need.
- **Stale or stopped server:** Check `grid daemon supervise status` (or `grid daemon supervise diagnose --json` offline) to verify `gridd` vs. `gmuxd` engine health, and run `grid daemon supervise restart` (or `grid daemon restart`) without disturbing live `gmuxd` terminals. If an API v2 restore/mutation disconnects mid-flight, check its durable receipt with hidden `grid op <op_id> --json` before retrying with the same `--op-id`.

## 5. Before a planned update or restart

Supervised `gridd` (`grid daemon supervise on --now`) configures `KillMode=process` on Linux (`gridd.service`) and `AbandonProcessGroup=true` on macOS (`ai.shll.grid.gridd`), while the host's single lazy `gmuxd` engine runs in its own independent OS unit/job (`grid-mux.service` on Linux; `ai.shll.grid.mux` on macOS). `grid update` updates `grid`/`gridd` (plus installed `Grid.app` and Grid-managed `code-server`); `gmux`/`gmuxd` is a separate toolkit dependency updated independently via `shll update gmux` (or `gmux update` when standalone). Verify before restarting if you wrote a custom unit:

```sh
systemctl --user show gridd.service -p KillMode   # want KillMode=process
grid daemon supervise status                      # confirm gridd + gmuxd engine isolation
```
