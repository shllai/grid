# Grid skill: restore

Depth for one job: **bringing pre-shutdown workspaces and their agent conversations back after a reboot or mass kill**. Static topic page (`grid skill restore`); the [core bundle](../skill.md) covers when to reach for Grid.

Gate first, since Grid is optional:

```sh
command -v grid >/dev/null 2>&1 || exit 0
```

Restore is **user-initiated only**: run this page when the user asks, never from a timer or hook. Workspaces closed before shutdown stay closed — `.active.json` tracks only servers with ≥1 user-facing session, and `gridd` startup seals dead members into `.last-shutdown.json` while auto-tombstoning strays. Note: each Grid host runs one Workspace and one lazy `gmuxd` engine in an independent OS unit/job (`grid-mux.service` / `ai.shll.grid.mux`), which already survives planned `gridd` restarts without needing restore (if a terminal was lost after a reboot or engine loss, `grid grid tab respawn <tab_id>` recreates it in place).

**Idle-at-composer rule:** Resumed agents load their transcript (`gig start session --resume <cli>:<id> --`) and sit **idle at the composer** waiting for input. **Never auto-prompt** resumed agents (~90% of agents are idle when shutdown occurs; continuing finished work is dangerous). Only message a pane if the user explicitly asks.

## 1. Fast path: single host

Check the pre-shutdown cohort and restore all (or one workspace) with `--resume`:

```sh
grid mux snapshot offers --json                           # pre-shutdown cohort only ([] when none)
grid mux snapshot restore --all --resume                  # restore all + resume captured agents idle
grid mux snapshot restore <server> --resume               # or one workspace; omit --resume for shells only
```

The Host Overview UI's **Recovery** section exposes the same cohort with **Resume agents** checked by default.

## 2. Fast path: multi-VM (Operator)

When recovering across remote Grid hosts registered on this host:

```sh
grid hosts list --json                                    # enumerate registered VMs
grid --host <name> mux snapshot offers --json             # inspect that VM's pre-shutdown cohort
grid --host <name> mux snapshot restore --all --resume    # restore + resume idle at composer
```

Inspect each restored VM after restore:

```sh
grid --host <name> mux inventory --json --agents-only
```

Report per VM and workspace: restored groups/tabs, resumed `<cli>:<id>` agents (sitting idle at composer), any pane sitting on a trust prompt (`waiting` — confirm with the user before sending `Down` + `Enter`), and any non-agent commands (`doppler`, dev servers) left as fresh shells.

## Over MCP

An MCP client runs the same cohort workflow (and can fall back to pane tools for pre-upgrade snapshots):

| Step | Tools |
|------|-------|
| 1. Inspect cohort | `snapshot_offers()` (or `snapshot_list()` for full history / tombstones) |
| 2. Inspect layout | `snapshot_show(server)` or `snapshot_show(server, at)` |
| 3. Restore + resume | `snapshot_restore(all, resume)` or `snapshot_restore(server, resume)` |
| 4. Verify states | `inventory(server)` — report `waiting` trust prompts; never auto-prompt `idle` agents |
| 5. Legacy fallback | `send(server, target, message)` + `capture(server, target, lines)` + `await(server, target, ready)` + `answer(server, target, key)` |

## 4. Verify, trust prompts, and boundaries

- **Trust prompts** (e.g. `$HOME`): `grid mux inventory --json -L <server>` shows `waiting`. Capture the pane with `grid mux capture -L <server> %N`; only accept (`Down` + `Enter`) if the user asks.
- **Workers belong to their operator.** Do not prompt worker panes directly; resume the operator and let the user or operator drive.
- **Windows closed after restore** were closed on purpose — check `${XDG_STATE_HOME:-$HOME/.local/state}/grid/snapshots/<server>.closed/` before recreating anything.
- **Non-agent commands** (`doppler`, tunnels, dev servers) are never relaunched; list them from the restore report so the user can restart what they need.
- **Stale or stopped server:** Check `grid daemon supervise status` (or `grid daemon supervise diagnose --json` offline) to verify `gridd` vs. `gmuxd` engine health, and run `grid daemon supervise restart` (or `grid daemon restart`) without disturbing live `gmuxd` terminals.

## 5. Fallback for pre-upgrade snapshots (no `agentSession`)

Snapshots written by older binaries omit `@rk_pane_agent_session` (visible via `grid mux snapshot show <server>`):

```sh
grid mux snapshot list --json | jq -r '.result[] | select(.audited_kill | not) | .server'
grid mux snapshot show <server> --at <unix>               # pick pre-kill history if latest already has shells
grid mux snapshot restore <server>                        # layout-only fresh shells
gig chat ls --cwd /path/from/snapshot --limit 100 --json  # match by cwd + modified time (skip live:true)
grid mux send -L <server> %N --raw "gig start --resume <cli>:<id>"
grid mux send -L <server> %N --key Enter
grid mux await -L <server> --ready %N
```

Match `modified` against the kill time (when multiple chats share `$HOME`), confirm `#{pane_current_command}` switches to the agent CLI and `grid mux capture` shows the composer, and sit idle without prompting.

## 6. Before a planned update or restart

Supervised `gridd` (`grid daemon supervise on --now`) configures `KillMode=process` on Linux (`gridd.service`) and `AbandonProcessGroup=true` on macOS (`ai.shll.grid.gridd`), while the host's single lazy `gmuxd` engine runs in its own independent OS unit/job (`grid-mux.service` on Linux; `ai.shll.grid.mux` on macOS). Verify before restarting if you wrote a custom unit:

```sh
systemctl --user show gridd.service -p KillMode   # want KillMode=process
grid daemon supervise status                      # confirm gridd + gmuxd engine isolation
```
