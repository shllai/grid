# `grid riff` — spawn agent workspaces

`grid riff` creates a git worktree via [`wt`](https://github.com/shllai/wt), opens one or more Grid terminal Tabs backed by `gmuxd` inside it, and launches an agent skill or shell command — all in a single command. It is the primary way to start parallel agent work in Grid.

A "riff" is one disposable workspace unit: one branch, one worktree, and one or more Grid terminal Tabs (`tab_<12>`) placed on your Page. Tear it down by closing the Tab (`grid tab close <tab_id>`) and deleting the worktree (`wt delete`).

## Prerequisites

- A reachable `gridd` server with `gmuxd` available on the host.
- You must be inside a git repository, or pass `--repo <path>` naming the repo's top-level directory.
- [`wt`](https://github.com/shllai/wt) must be on your `PATH`.
- [`gig`](https://github.com/shllai/gig) and your configured agent CLI must be available on `PATH` for agent panes.

The launcher is resolved through `gig`, which owns the agent CLI definitions, roles, and presets: `grid riff` asks `gig who session --json` for the agent CLI, model, and effort the session role gets, so it works with any agent CLI `gig` defines.

## Quick start

```bash
grid riff                                   # 1 terminal Tab, default skill (/fab-discuss)
grid riff --skill /review                   # 1 terminal Tab, specific slash-command
grid riff --skill /fab-fff --cmd "just dev" # 2 terminal Tabs (agent + dev server)
```

### Host-aware Page placement

- Pass `--page <pg_id>` to place the new Tabs on a specific Page of the resolved host Workspace.
- When `--page` is omitted, Grid uses the verified caller Page on the local host (from `$GMUX_SOCKET` and `$GMUX_TERMINAL_ID`) when present, otherwise the target Workspace's default Page — never leaking local caller context into a remote `--host` target.

## Pane array model

`--skill` and `--cmd` are repeatable. Argv order (left to right) becomes pane order (0, 1, …). The flags can be interleaved:

```bash
grid riff --skill /a --cmd htop --skill /b --cmd "tail -f log"
# 0: agent /a   1: htop   2: agent /b   3: tail
```

- **Bare `--skill`** (no value) launches a blank agent session.
- **Bare `--cmd`** drops into `$SHELL` (fallback `/bin/sh`).

## Layouts

`--layout` controls arrangement. Default is `auto` (1 = single, 2 = even-horizontal, 3+ = tiled).

| Name | Shortform | Shape |
|------|-----------|-------|
| `auto` | `a` | pane-count-based default |
| `tiled` | `t` | grid |
| `even-horizontal` | `h` | side-by-side |
| `even-vertical` | `v` | stacked |
| `main-horizontal` | `deck-h` | main on top, deck below |
| `main-vertical` | `deck-v` | main on left, deck on right |

```bash
grid riff --skill /a --cmd x --cmd y --layout main-vertical
```

## Riff presets

Three built-in riff presets ship with the binary: `discuss` (→ `/fab-discuss`), `incognito` (→ `/fab-incognito`), and `blank` (a bare agent, nothing typed into it). Add your own — or override a built-in's skill — under `riff_presets` in `~/.config/grid/config.yaml`:

```yaml
riff_presets:
  review: "/code-review high"   # an addition: grid riff review
  blank: "/fab-discuss"         # an override of the built-in
```

Each riff preset is one skill pane (`""` = a bare agent).

Invoke by name (positional or via `--riff-preset`):

```bash
grid riff incognito              # positional riff preset name
grid riff --riff-preset blank    # explicit form
grid riff --list-riff-presets    # list the merged riff presets (built-ins + user)
```

CLI `--skill` / `--cmd` flags **replace** the riff preset's pane entirely.

Riff presets are distinct from the agent presets that `gig` offers for assigning CLIs to roles — those are managed via `gig preset` or in `Grid.app` **Settings Tab → Agents**.

## Agent presets & approval modes

- `--agent-preset <name>` picks the `gig` preset the new Tab's agent resolves under — a name from `gig preset ls`, or `none` for `gig`'s built-in default. `gig`'s context provider (`grid gig-context`, registered by `grid agent setup`) resolves that Tab's or Workspace's preset for any `gig` lookup made inside the Grid terminal Tab.
- `--approval <bypass|ask|plan>` sets `gig`'s per-launch permission posture (default: `bypass`).

## Parallel spawning with `--count`

`-N <N>` (or `--count <N>`) creates N worktree/Tab sets in parallel, each with the same shape:

```bash
grid riff discuss --count 3   # 3 parallel discuss worktrees
grid riff -N 5 --skill /fab-fff
```

Worktree names come from `wt`'s adjective-noun generator (e.g. `swift-fox`, `zippy-yak`). On any failure, successful worktrees and Tabs are rolled back before exit.

## Passing flags to `wt`

Anything after `--` is forwarded verbatim to `wt create`. Useful for:

```bash
grid riff -- --name pacing-canyon            # name the worktree
grid riff -- --base main                     # branch off main
grid riff -- --reuse                         # reuse an existing branch
```

Run `wt create --help` for the full passthrough flag list.

## Exit codes

| Code | Meaning |
|------|---------|
| 0 | success |
| 1 | precondition failure (not in a git repository, `wt` missing, `gridd` unreachable) |
| 2 | validation/usage error (unknown layout, invalid `--count`, invalid `--page`, unknown riff preset, bad flag) |
| 3 | subprocess failure (`wt` non-zero, parse failure, timeout) |

## Common patterns

```bash
# Solo planning session
grid riff --skill /fab-discuss

# Implement + watch dev server + watch tests
grid riff --skill /fab-fff --cmd "just dev" --cmd "just test-watch" --layout main-vertical

# Target an explicit Page
grid riff --page pg_3mx8k4qp9w2d --skill /review

# Three parallel attempts at the same change
grid riff discuss --count 3

# Investigate a bug with a shell pane handy
grid riff --skill /fab-discuss --cmd

# Branch off a specific base
grid riff --skill /fab-fff -- --base release/v2
```
