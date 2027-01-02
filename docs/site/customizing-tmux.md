# Customizing optional tmux

> **Note:** Grid Pages v2 uses [`gmux`/`gmuxd`](https://github.com/shllai/gmux) as its primary terminal engine. **tmux is optional** — it is used only for sibling services (`grid-gui`, `grid-code-server`) or optional tmux-backed workspaces. Normal Grid terminal Tabs (`grid workspace`, `grid page`, `grid tab`, `grid term`, `grid riff`) do not use tmux.

When optional tmux is present, Grid owns its default tmux configuration as a **managed file**: `~/.config/grid/tmux.conf`. Grid writes it, stamps it, and refreshes it on daemon start — do not edit it directly. Your overrides live next door in `~/.config/grid/tmux.d/`, which the managed file sources at the end (`source-file -q ~/.config/grid/tmux.d/*.conf`), so your settings always win.

## The managed header

Every Grid-written `tmux.conf` starts with a hash-stamped first line:

```text
# rk-managed sha256:<hex> — DO NOT EDIT; overrides go in ~/.config/grid/tmux.d/
```

The stamp is the SHA-256 of everything below the header. It lets Grid determine offline whether you edited the file:

| State | What happens |
|-------|--------------|
| **Missing** | Grid writes the embedded default (stamped) on daemon start |
| **Managed, current** | Nothing — the file is already up to date |
| **Managed, stale** | Grid refreshes the default on next `gridd` start and reloads live Grid-managed tmux servers |
| **Hand-edited** | Grid never clobbers it — move your overrides into `~/.config/grid/tmux.d/user.conf` and remove the hand-edited `tmux.conf` so the next `gridd` start regenerates it |

## `tmux.d/user.conf` — your override home

`~/.config/grid/tmux.d/user.conf` is the conventional place for optional tmux overrides. `gridd` creates it as a commented starter when absent and never overwrites it.

Sibling drop-ins in `~/.config/grid/tmux.d/` are sourced in lexicographic order, so use numeric prefixes (`10-*.conf`, `20-*.conf`) when ordering matters.

## Refresh behavior

The managed file refreshes at **`gridd` start only** (no timer, no watcher): a stale managed file is rewritten and live Grid-managed tmux servers are reloaded. `history-limit`-class options apply only to tmux panes created after the reload — existing panes keep their old values.

Run `grid doctor` to inspect optional `tmux` availability and configuration status.

## Opting out entirely

Set the `tmux_conf` key in `~/.config/grid/config.yaml` (or the `GRID_TMUX_CONF` per-process env escape) to point Grid at your own `tmux.conf`. In that mode Grid performs no ensure, refresh, or drift analysis on the file — you own everything.

## Retired tmux guard shim

Older Grid releases installed a `tmux` guard shim in `~/.local/share/grid/shims` to intercept `tmux kill-server`. Because Grid Pages v2 terminals run on `gmuxd` rather than tmux, that shim is retired and `grid agent setup` / `grid update --post-swap` remove any legacy Grid-owned `tmux` shim automatically while leaving user-owned files untouched.
