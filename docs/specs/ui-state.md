# Shared layout and viewer preferences

[Page model](grid-pages/index.md) · [API v2 contract](grid-pages/api-v2.md) · [Layout](surface-layout.md) · [SHL-183](https://linear.app/shllai/issue/SHL-183) · [SHL-188](https://linear.app/shllai/issue/SHL-188) · [SHL-205](https://linear.app/shllai/issue/SHL-205)

| State | Owner | Reason |
|---|---|---|
| Stable host identity (`host_<12>`), Pages (`pg_<12>`), split layout, ordered Tabs (`tab_<12>`), selection (`selected_page_id`, `focused_tab_id`, `visible_tab_ids`), plan and Operator bindings | The selected host's `gridd` in `state.db` | A move survives restart and clients resolve the same Tab. A tmux option or browser storage cannot be the common authority. |
| Remote registrations and CLI default | One [local registry](hosts.md#storage-and-identity) shared by Grid.app, CLI and local `gridd` | Host configuration works offline. Desktop navigation never rewrites the CLI default. |
| Host display name and [accent color](themes.md#rendering-and-picker-behavior) | The named host's `gridd` through Settings | All viewers see the host's choices. Cached values are disposable. |
| Sidebar width and visibility, terminal font size and other viewer preferences | Electron `<userData>/prefs.json` or browser `localStorage` | Two screens of different sizes can use the same layout comfortably. |
| Active host, per-host cached selection slices, per-viewer maximize (`maximizedTabId`), pending close confirmations, history, drafts, unread state and connections | Viewer, strictly scoped by host | Switching hosts preserves each host's Page and Tab state and prevents input, errors, in-flight responses or guest views from leaking between hosts. |
| Plan pan, zoom and filters | Per Plan Tab (`Tab.plan.viewport`) | Two views of the same project can inspect different parts of the graph independently. |

## Host-scoped Page and Tab state

- **Per-host isolation & prefetching**: Frontend state (`GridV2WorkspaceProvider`) and the desktop bridge (`DesktopHostV2Registry`) keep independent per-host slices keyed by host scope. Registered hosts prefetch `ReconciledWorkspaceV2` with measured RTT latency (`Local` for loopback origins) while unavailable hosts retain explicit diagnostic states without redirecting actions. Switching hosts preserves the outgoing host's `selected_page_id`, `focused_tab_id`, `visible_tab_ids`, and error/confirmation state, and ignores stale in-flight responses from earlier fetches. Cross-host moves fail closed client-side (`"Tabs stay on <host>"` with zero HTTP move calls) and server-side (`cross_host_move_forbidden`, `422`) without mutating either host.
- **Viewer-local sidebar fold & unread state**: Per-host Workspace fold (`grid-v2-ws-fold:<hostKey>`) and per-Page expand/collapse (`grid-v2-page-expanded:<hostKey>:<pageId>`, defaulting expanded) persist in viewer `localStorage`. Unread state (`lib/tab-unread.ts`) is scoped by `hostKey:tabId` and clears only when the Tab is focused on the active host; background host selection never clears unread on non-active hosts.
- **Shared Tab drag contract (`application/x-grid-tab+json`)**: Drag sources across the sidebar and Pane headers write `{ host_id, tab_id }` (paired with `text/plain` `tab_id` and an in-window `dragover` preview descriptor); internal `pane_<ULID>` IDs are rejected. Drop targets parse `application/x-grid-tab+json` first, resolve the source Tab's current Page from live host state, validate `payload.host_id === targetHostId`, and issue `page_top_left`, `tab_pane`, or `new_page` moves only on valid same-host drops.
- **Internal Pane boundary**: Leaf Pane identifiers (`pane_<ULID>`) exist strictly inside `Page.layout` trees. Public client operations, layout drop targets, view adapters, DOM attributes, and desktop IPC address only `host_<12>`, `pg_<12>`, `tab_<12>`, and split child-index `path`s.
- **Visible vs. focused Tabs in live splits**: Every visible writable terminal Tab on the selected Page subscribes at `high` stream priority so side-by-side splits resize and stream concurrently; visible read-only terminals use `normal`; hidden Tabs use `paused`. Only `focused_tab_id` receives keyboard, IME, and active-cursor treatment.
- **Placement determinism**: `solo` creation opens a new solo Page; `top_left` creation targets the deterministic `children[0]` leaf Pane on `page_id` regardless of which Pane is focused; `focused` targets the Page's focused Pane (falling back to top-left); `tab_pane` targets the Pane containing `anchor_tab_id`.
- **Safe close & CAS reconciliation**: Explicit Tab/Page close with active terminal work (`active_work: true` or server `409 active_work_confirmation_required`) enters a host-scoped pending confirmation state until cancelled or confirmed with `confirm_active_work: true`. Closing a `plan` Tab removes only that view while keeping host plan bindings intact. Mutations serialize per host with CAS `expected_rev` and `op_id`; `rev_conflict` resyncs the authoritative workspace without blindly replaying destructive writes.
- **Server-formatted Tab addresses**: Clients display the server-returned `canonical_url` (`https://<fqdn>[:port]/tab_<12>`) when present and fall back to the bare `tab_<12>` ID (disabling Copy Link with an explanation) when a host has no registered HTTPS FQDN origin.

## Sidebar resizing

Store a preferred width from 160 to 480 px, default 220. Cap the rendered width at `max(160, min(480, floor(viewportWidth × 0.45)))`. A passive window shrink changes only the displayed width, so expanding the window restores the user's preference.

- Start a drag on the primary button. Shield embedded frames and prevent accidental selection while dragging. Persist at the end only if the pointer moved. Double-click resets to 220 px.
- Expose a focusable separator with current, minimum and effective maximum values. Left and Right adjust 16 px, or 48 with Shift. Home and End reach the bounds. Enter or 0 resets.
- Offer Widen, Narrow and Reset width in the command palette. Widen opens a closed sidebar. Palette increments are 40 px.
