---
type: memory
description: "Multi-host Page sidebar, status rows, collapsed Page rollups, Tab drag-and-drop moves, unread state, resize persistence and Plans panel."
---
# Sidebar and status rows

**Domain**: grid/ui

## Multi-host Workspace sections and Page rows

`app/frontend/src/components/grid/v2/grid-v2-sidebar.tsx` (`GridV2Sidebar`) and `app/frontend/src/components/grid/v2/grid-v2-sidebar-rows.tsx` (`GridV2TabRow`, `GridV2PageGroup`) render a collapsible Workspace section for every registered host alongside a top-level collapse-all / expand-all toggle (falling back to `ShellHostsContext` in bundled desktop mode so all alternate hosts remain listed and clickable even when one host is in per-host recovery). Each host header displays a local (`laptop`) or remote (`server`) icon, host name, status/latency readout (`Local` for non-tunneled loopback origins, measured RTT `<N> ms` for remote hosts, or explicit unavailable status `Offline`, `Disconnected`, `Auth required`, `Cert error`, `Incompatible`), a **Restore N** pill whenever `lost_terminal_count > 0` (opening `<host> · Host` directly to the Post-Reboot Restore card via `meta.focusRestoreSeq`), a host info button (opening `<host> · Host`), and a host `+` solo-Page button (disabled when unavailable). Unavailable hosts remain identifiable in the tree and never redirect actions to another host. Lower navigation provides **Welcome** (`grid-v2-nav-welcome`) and **Settings (`⌘,`)** (`grid-v2-nav-settings`) triggers that stay interactive with 0 hosts connected.

Per-host Workspace fold (`grid-v2-ws-fold:<hostKey>`) and per-Page expand/collapse (`grid-v2-page-expanded:<hostKey>:<pageId>`, defaulting expanded) persist in viewer `localStorage`. Solo Pages (`isSoloPage(page)`) render as one flat Tab row; multi-Tab Pages render as collapsible group rows with a Tab count and indented child Tab rows when expanded. Clicking any Page or Tab under another host switches the active host and focuses that destination in one action while preserving the outgoing host's selection and layout. Clicking `+` on a Page row creates an automatically named terminal Tab in that Page's deterministic top-left Pane (`placement.mode = "top_left"`) regardless of which Pane holds focus, without exposing internal placement labels in the UI.

Display names across sidebar rows, Pane tab bars, Tab toolbars, ComposeStrip target pickers, and footer come from `app/frontend/src/lib/grid-v2-display-name.ts` (`resolveTabDisplayTitle` / `resolvePageDisplayTitle`, mirroring `gridv2.ResolveTabDisplayTitle` / `gridv2.ResolvePageDisplayTitle`). Empty stored `title` (`""`) marks automatic naming (terminal Tabs follow `agent` -> `foreground_comm` executable basename -> `cwd` folder basename -> `"Terminal"`; automatic Pages follow the active Tab of their own focused Pane even while inactive); non-empty stored `title` is an explicit manual name that stays fixed across activity and `gridd` restarts, even when matching a default. Renaming an automatic solo Page row renames only its Tab so the Page stays automatic if additional Tabs are added later.

`PlansSection` renders below the Workspace sections, combining discovered and bound projects with Needs You totals and fine-pointer flyouts exposing workspace bindings, progress and actions. See [Plan navigation](/grid/ui/plans.md).

## Row status channels and collapsed rollups

`app/frontend/src/lib/grid-v2-view-adapters.ts` projects `ReconciledTabV2` state, `ReconciledTerminalV2.labels`, and optional `PlanContext` issue PR metadata into `WindowInfo` and `GridV2SidebarTabItem`. Every Tab row keeps all status channels independent:

1. CLI or kind glyph (`StatusDot` / `CliIcon` for terminals with plain-shell fallback; kind icon for `plan`, `webview`, `settings`).
2. Lower-right execution badge (`waiting` > `failed` > `working` > `idle` / `unknown` via `StatusDot`).
3. Inline linked PR chip (`#NN` + status glyph/color from `pr-status-model.ts`, opening the link without selecting or dragging the row).
4. Read-only role-aware Operator headset badge (`data-operator-role="plan" | "host" | "both"`, showing `Plan OP`, `Host OP`, or `Host + Plan OP`) derived from `workspace.host_operator_tab_id` and `plan_bindings[*].operator_tab_id`, updating immediately on takeover or close (`261231-lxsu-role-based-operators-headless-chores`).
5. Right-aligned host-scoped unread pip (`lib/tab-unread.ts`: `useWindowUnread`, `useAnyWindowUnread`, `syncWindowUnread`). Selecting or focusing an unread Tab on the active host clears its unread pip without altering its execution badge or PR chip; background host selection never clears unread on non-active hosts.
6. Distinct selection posture separating `current` (focused on the active host's selected Page) from `lit` (visible in a sibling split Pane) and idle rows.

While a multi-Tab Page is collapsed, `computeCollapsedPageRollup` promotes the highest-priority child status (`waiting` > `failed` > `working`), linked PR chip (fail-ish open > open non-draft > open draft > merged/closed), Tab count, and child unread pip onto the parent group row. When expanded, the parent row omits the rolled-up badge, PR chip, and unread pip, showing individual signals on children only.

## Drag-and-drop Tab moves and accessible row actions

`app/frontend/src/lib/grid-v2-tab-drag.ts` defines `GRID_TAB_DRAG_MIME` (`application/x-grid-tab+json`) with payload `{ host_id, tab_id }` (plus `text/plain` `tab_id` fallback and a module-private in-window `dragover` preview descriptor). Internal `pane_<ULID>` identifiers are unconditionally rejected.

Drag sources include sidebar Tab rows and Pane header titles/pills in `GridV2Stage`. Drop destinations include same-host Page group headers / solo Page rows (`page_top_left`), child Tab rows in another Page (`tab_pane`), and host `+` buttons (`new_page`). Drop handling resolves the source Tab's current Page from live host state (`resolveCurrentPageForTab`) and validates `payload.host_id === targetHostId`. Cross-host dragover or drop on any Page row, `+` button, or host `<section>` (including offline, folded, or empty hosts) sets `dropEffect = "none"`, displays `"Tabs stay on <sourceHostName>"`, and issues zero `POST /api/grid/tabs/{tabId}/move` requests. A `window` `dragend` listener clears hover drag hints when an external drag cancels outside a drop target.

Hover and keyboard `focus-within` reveal row actions without overlapping badges or unread pips (`+` top-left Tab, `⋯` menu with keyboard `Move to Page…` / `+ New Page`, inline `Rename` disabling `draggable` while editing, `Copy Tab ID`, `Copy Link` with `linkUnavailableReason` when no HTTPS FQDN origin is registered, and `Close` invoking common shell `closeTabOnHost` / `closePageOnHost` active-work confirmation). When `GridV2Sidebar` renders standalone outside `GridV2WorkspaceProvider` (`PlanPage`), mutation controls and `draggable` are gated off (`canMutate = Boolean(ctx)`), retaining read-only navigation and clipboard copy actions.

## Width and interaction

`ChromeContext` separates preferred width from the rendered width. The bounds in `lib/viewer-prefs.ts` and `app/desktop/src/prefs.ts` agree on 160–480 px with a default of 220 px. The effective upper bound is `max(160, min(480, floor(0.45 × viewportWidth)))`. A passive shrink never overwrites a wider saved preference.

`hooks/use-sidebar-resize.tsx` handles the primary button, tracks pointer movement and saves after a genuine drag. The transient occlusion signal and pointer shielding keep iframes, desktop guests and terminals from intercepting the drag. Double-click resets. The separator exposes the effective bounds and current value to assistive technology.

| Input | Effect |
|---|---|
| Left / Right | Adjust by 16 px, or 48 px with Shift |
| Home / End | Minimum or current cap |
| Enter / 0 | Reset to default within bounds |
| Palette Widen / Narrow / Reset | Adjust by 40 px or restore the default. Widen opens a closed sidebar. |

`grid-ui-craft.spec.ts`, `grid-sidebar.spec.ts`, `grid-v2-sidebar.test.tsx`, `grid-v2-tab-drag.test.ts`, and `grid-v2-sidebar-footer.spec.ts` exercise the workspace sidebar and resize behavior. The resize hook also serves Host and Plan views. When debugging a split resize check [visible terminal priority](/grid/ui/terminal-input.md) before changing keyboard focus.

## Design Decisions

### Shared `application/x-grid-tab+json` drag payload with live-state Page resolution
**Decision**: Define `app/frontend/src/lib/grid-v2-tab-drag.ts` exporting `GRID_TAB_DRAG_MIME = "application/x-grid-tab+json"` with payload `{ host_id, tab_id }` (plus `text/plain` `tab_id` fallback and a module-private in-window `dragover` preview descriptor), resolving the source Tab's current Page from live host state on drop rather than trusting drag metadata.
**Why**: Sidebar rows and Pane header grips/pills must interoperate and build independently. HTML5 `dataTransfer.getData()` is unreadable during `dragover` in Chromium, so a lightweight in-window descriptor powers live hover hints while `drop` always parses and validates `application/x-grid-tab+json` first so external/synthetic header payloads work identically.
**Rejected**: Extending legacy `application/x-window-drag` (tmux-only, lacks durable `host_<12>` / `tab_<12>` IDs) or embedding `source_page_id` in the payload (can go stale mid-drag).
*Introduced by*: 261231-se2p-multi-host-page-sidebar-footer

### PR and git branch projection via existing `ReconciledTerminalV2.labels`
**Decision**: Project optional PR chip metadata (`pr_number`, `pr_url`, `pr_state`, `pr_checks`, `pr_review`, `pr_draft`) and `git_branch` into `WindowInfo` and the footer from `ReconciledTerminalV2.labels` plus optional `PlanContext` `plan_issue` cross-reference, leaving the Go `gridv2` API schema untouched.
**Why**: `ReconciledTerminal.Labels` (`map[string]string`) is already part of the frozen API v2 contract in both Go and TypeScript, so frontend adapters, unit tests, Playwright E2E, and demos render full PR chips and branches with zero backend wire drift.
**Rejected**: Adding mandatory fields to `gridv2.ReconciledTerminal` and `configs/fixtures/grid-v2/` (unnecessary wire churn for a frontend-scoped display feature).
*Introduced by*: 261231-se2p-multi-host-page-sidebar-footer
