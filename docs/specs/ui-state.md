# Shared layout and viewer preferences

[Page model](grid-pages/index.md) · [Layout](surface-layout.md) · [SHL-183](https://linear.app/shllai/issue/SHL-183) · [SHL-188](https://linear.app/shllai/issue/SHL-188)

| State | Owner | Reason |
|---|---|---|
| Stable host identity, Pages, split layout, ordered Tabs, plan and Operator bindings | The selected host's `gridd` in `state.db` | A move survives restart and clients resolve the same Tab. A tmux option or browser storage cannot be the common authority. |
| Direct host registry and CLI default | Local `hosts.yaml` shared by the clients | Host configuration must work offline. Desktop window navigation never rewrites the CLI default. |
| Sidebar width and visibility, terminal font size and other viewer preferences | Electron `<userData>/prefs.json` or browser `localStorage` | Two screens of different sizes can use the same layout comfortably. |
| Active host, history, drafts, unread state and connections | Viewer, scoped by host and relevant view | A switch cannot leak input, connection state or navigation between hosts. |
| Plan pan, zoom and filters | Per Plan Tab | Two views of the same project can inspect different parts of the graph independently. |

## Sidebar resizing

Store a preferred width from 160 to 480 px, default 220. Cap the rendered width at `max(160, min(480, floor(viewportWidth × 0.45)))`. A passive window shrink changes only the displayed width, so expanding the window restores the user's preference.

- Start a drag on the primary button. Shield embedded frames and prevent accidental selection while dragging. Persist at the end only if the pointer moved. Double-click resets to 220 px.
- Expose a focusable separator with current, minimum and effective maximum values. Left and Right adjust 16 px, or 48 with Shift. Home and End reach the bounds. Enter or 0 resets.
- Offer Widen, Narrow and Reset width in the command palette. Widen opens a closed sidebar. Palette increments are 40 px.
