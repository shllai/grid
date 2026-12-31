---
type: memory
description: "Multi-host GridV2WorkspaceProvider slices, canonical /tab_<12> resolution and focus, adaptive Pane Tab Bar and Tab Toolbar, application/x-grid-tab+json drag-and-drop, Copy Tab ID/Link, and unified Cancel/Terminate close."
---
# Workspace state and the split layout

**Domain**: grid/ui

## Host-scoped workspace state

`app/frontend/src/contexts/grid-v2-workspace-context.tsx` (`GridV2WorkspaceProvider`) accepts `hosts?: HostConnection[]` (synthesizing from `ShellHostsContext` inside the Electron desktop shell), prefetches `ReconciledWorkspaceV2` into isolated per-host workspace slices keyed by host scope (`hostKeyForConnection`), measures round-trip latency, classifies loopback vs. unavailable hosts (`isLoopbackHostConnection`, `formatHostStatusLabel`), and prevents background auto-fetches (`skipIfMutating: true`) from overwriting in-flight mutations or newer cached revisions. Switching hosts preserves each host's `selection` (`selected_page_id`, `focused_tab_id`, `visible_tab_ids`), cached workspace state, and pending close confirmations without cross-host leakage.

`enqueueHostTask` serializes mutations per host against the latest live slice ref so rapid actions never self-conflict on CAS `expected_rev`. Requests carry `expected_rev` and `op_<ULID>` idempotency keys via `app/frontend/src/api/grid-v2-client.ts` (`X-Grid-Api-Version: 2`, per-call `HostConnection`, client-side `host_<12>`/`pg_<12>`/`tab_<12>` validation rejecting `pane_<ULID>`, and 16-code `GridV2ClientError` parsing). It supports one-action cross-host `selectHost` / `selectHostPage` / `selectHostTab`, canonical `/tab_<12>` resolution and focusing via `resolveAndFocusTab` / `resolveAndFocusTabUrl` (`GET /api/grid/resolve?target=<tab_id>` followed by `select` onto the Tab's current Page and Pane, preserving the outgoing host's layout and selection on cross-host switches and tracking moves and `gridd` restarts under the exact same canonical URL), host-targeted `createSoloPageOnHost` / `createTopLeftTabOnHost` / `moveTabOnHost` / `renamePageOnHost` / `renameTabOnHost` / `closePageOnHost` / `closeTabOnHost`, `setHostOperator` (`POST /api/grid/workspace/operator`) and `setPlanOperator` (`POST /api/grid/plan-bindings/operator`, with `expectedOperatorTabId`, `handoffNote`, `deliverHandoff`), live splits, safe close with `pendingCloseConfirmation`, and `getLiveSnapshot()` for atomic pre-send compose revalidation. Missing or durably retired Tabs (`404` / `retired: true`), offline hosts, and unregistered origins render explicit non-fallback error banners (`261231-zt4b-https-tab-links-handoff-cleanup`). On `rev_conflict`, the provider refreshes host state and surfaces the sync notice without replaying destructive writes; `store_corrupt` enters a dedicated error state (`261231-lxsu-role-based-operators-headless-chores`).

## Shell composition, split geometry, and adaptive Pane headers

`GridV2ShellEntry` (`app/frontend/src/components/grid/v2/grid-v2-entry.tsx`) composes `<Shell>` + `useSidebarResize()` with `GridV2Sidebar`, `GridV2Stage`, `GridV2PageCompose`, `GridV2CloseConfirmDialog`, `GridV2OperatorHandoffDialog`, and `GridV2Footer`, registers `TopBarSlot` via `useOptionalRegisterTopBarSlot`, and renders an identifiable offline diagnostic stage when the selected host is unavailable.

`app/frontend/src/lib/grid-v2-layout.ts` and `app/frontend/src/components/grid/v2/grid-v2-stage.tsx` render `LayoutNodeV2` split trees (`PageSplitSash`, 18 px root edges, 25% clamped 28–110 px edge bands, 150×100 px minimum tile floor, and `TileDragContext` `"idle"` / `"resize"` / `"move"` posture). Each Pane slot measures its width via `ResizeObserver` to fold secondary toolbar actions into Overflow on narrow splits; on narrow/mobile viewports, `GridV2Stage` renders the focused Pane full-width. Internal `pane_<ULID>` identifiers never appear in DOM attributes, drag payloads, or public callbacks.

Each Pane derives its header independently from `pane.tab_ids.length`:

- **Solo (`pane.tab_ids.length === 1`)**: `GridV2PaneTabBar` (`grid-v2-pane-tab-bar.tsx`) is hidden and `GridV2TabToolbar` (`grid-v2-tab-toolbar.tsx`) renders one ~36 px row carrying a continuous draggable grip (`⋮⋮`, `data-drag-source="solo-grip"`), kind glyph, Tab title, role-aware Operator badge (`Plan OP`, `Host OP`, or `Host + Plan OP`, with assignment/takeover/clear menu), kind-projected controls, and shell common actions.
- **Multi-Tab (`pane.tab_ids.length >= 2`)**: `GridV2PaneTabBar` renders draggable titled pills (`data-drag-source="pane-pill"`, kind glyph, title, Operator/activity indicators, non-draggable inline `×` close button) and a trailing Pane `+` button opening a 4-kind chooser (`Terminal`, `Webview`, `Plan`, `Settings`) anchored to that Pane. `GridV2TabToolbar` renders below at the same height without repeating the active Tab's title: terminals show `cwd` + Operator badge, plans omit the left caption and display the Plan Tab Toolbar active-Operator pill (`No Operator` or active Tab title with terminal picker/takeover/focus/clear menu), webviews show the URL form, and settings show section chips.

Assigning a terminal Tab to a Plan or Host Operator role already held by a different Tab opens `<GridV2OperatorHandoffDialog>` (`grid-v2-operator-handoff-dialog.tsx`), stating that the current Operator Tab is demoted without being killed, collecting an optional handoff note and delivery toggle, and submitting atomic CAS takeover (`expected_operator_tab_id`) from any of the three entry points: Tab Toolbar, Plan Tab Toolbar, or `Cmd+K` Command Palette (`261231-lxsu-role-based-operators-headless-chores`).

## Drag payload and Copy Tab ID / Copy Link

`app/frontend/src/lib/grid-v2-tab-drag.ts` defines `GRID_TAB_DRAG_MIME` / `GRID_V2_TAB_DRAG_MIME = "application/x-grid-tab+json"` with `{ host_id, tab_id }` plus an in-window hover descriptor (`getActiveGridTabDrag` / `clearActiveGridTabDrag`) for live `dragover` refusal hints. Sidebar Tab rows, the solo toolbar grip, and multi-Tab pills all write `{ host_id, tab_id }` under `application/x-grid-tab+json` and `tab_id` under `text/plain` (calling `pinDragImage`, setting `TileDragContext` to `"move"`, and blocking drag start on pill `×` buttons). Drop handlers on `GridV2Sidebar` (`resolveGridTabDrop`) and `GridV2Stage` (`resolvePageDropTarget` + `resolveGridV2TabDragMove`) verify `payload.host_id === targetHostId` and resolve the Tab's current `page_id` from live state before invoking `moveTab` / `moveTabOnHost`, refusing cross-host drops with `"Tabs stay on <hostName>"`.

Every `GridV2TabToolbar` owns Copy Tab ID, Copy Link, Split Right, Split Below, Maximize/Restore, Overflow (`…` with `New Tab`, `Rename Tab`, `Move to Page`, `Copy Tab ID`, `Copy Link`, folded narrow-pane actions, and `Close Tab`), and Close (`×`):

- **Copy Tab ID** (`copyGridV2TabId` in `app/frontend/src/lib/grid-v2-tab-actions.ts`) copies the bare validated `tab_<12>` ID.
- **Copy Link** (`copyGridV2TabLink` backed by `gridV2TabAddressView` and `parseCanonicalTabUrl`) copies strictly the server-formatted `tab.canonical_url` (`https://<fqdn>[:port]/tab_<12>`) and never substitutes `window.location.origin`, local aliases, short hostnames, IP literals, `grid://`, or extra path prefixes. On hosts without a registered HTTPS FQDN origin, Copy Tab ID remains enabled while Copy Link is disabled with `NO_CANONICAL_ORIGIN_REASON`. Both values remain identical after a same-host Page move.

## Active-work close confirmation and Tab views

Every UI close entry point (solo toolbar `×`, pill `×`, Overflow `Close Tab`, `⌘W`, Command Palette `Close Tab`, and sidebar Tab/Page close) routes through `ctx.closeTab` / `ctx.closeTabOnHost` / `ctx.closePage` / `ctx.closePageOnHost` and presents `<GridV2CloseConfirmDialog>` (`grid-v2-close-confirm-dialog.tsx`, built on `<Dialog>` with `useFocusTrap` and `useOccludes("modal", true)`) whenever active terminal work is detected locally or via `409 active_work_confirmation_required`. The modal identifies the session(s), `tab_<12>`, host display name, `cwd`/command, and Plan Operator warning (when bound), offering **Cancel** or **Terminate** only. Idle terminals and non-terminal Tabs close immediately without prompting, and closing a `plan` Tab preserves its host plan binding.

`GridV2TabView` (`app/frontend/src/components/grid/v2/grid-v2-tab-view.tsx`) renders the 4 closed `TabKind` bodies (`terminal`, `webview`, `plan`, `settings`) directly below `GridV2TabToolbar` with no duplicated inner headers or terminal utility bar:

- **Terminal**: Visible writable splits subscribe at `high` priority (visible read-only at `normal`, hidden stacked Tabs at `paused`), with keyboard/IME/cursor bound only to `selection.focused_tab_id`. Exited terminals expose `Respawn Terminal`. See [terminal interaction](/grid/ui/terminal-input.md).
- **Webview**: Empty-URL onboarding centers with `my-auto` inside a scrolling flex wrapper; non-empty URLs render `<WebFrameNative>` in the Electron shell or `<iframe>` in browsers.
- **Plan & Settings**: Project their mode (`dag` | `list`) and section (`hosts` | `connections` | `appearance`) controls into `GridV2TabToolbar` while displaying Tab state in the body. See [shortcuts](/grid/ui/shortcuts.md).

Verification runs against `configs/fixtures/grid-v2/` via `GridV2MockServer` (`app/frontend/src/test-utils/grid-v2-mock-server.ts`, with `richHarness` multi-host fixtures), Vitest unit suites (`grid-v2-client.test.ts`, `grid-v2-layout.test.ts`, `grid-v2-tab-drag.test.ts`, `grid-v2-view-adapters.test.ts`, `grid-v2-workspace-context.test.tsx`, `grid-v2-sidebar.test.tsx`, `grid-v2-footer.test.tsx`, `grid-v2-pane-header.test.tsx`, `grid-v2-close-confirm-dialog.test.tsx`, `grid-v2-page-compose.test.tsx`, `grid-v2-tab-view.test.tsx`, `grid-v2-entry.test.tsx`, `shell-grid-v2.test.ts`), and desktop+mobile Playwright E2E/demo on `/__grid-v2` and `/tab_<12>` (`grid-v2-pages.spec.ts`, `grid-v2-sidebar-footer.spec.ts`, `grid-v2-pane-shell.spec.ts`, `grid-v2-tab-links.spec.ts`, `grid-v2-sidebar-footer.demo.ts`, `grid-v2-pane-shell.demo.ts`, `grid-v2-tab-links.demo.ts`).

## Design Decisions

### Multi-host Workspace prefetch slices in `GridV2WorkspaceProvider`
**Decision**: Extend `GridV2WorkspaceProvider` to accept `hosts?: HostConnection[]` (and synthesize multi-host lists from `ShellHostsContext` when in the Electron desktop shell), prefetching `ReconciledWorkspaceV2` and measuring round-trip latency into per-host slices while keeping unavailable hosts identifiable and isolated.
**Why**: The single multi-host sidebar tree requires displaying Pages and Tabs for all registered hosts simultaneously and supporting one-action cross-host Tab selection that preserves the outgoing host's layout and selection without cross-host state leakage.
**Rejected**: Fetching only the active host's workspace (hides other hosts' Pages/Tabs behind a separate switcher) or creating a separate duplicate store outside `GridV2WorkspaceProvider` (splits CAS mutation serialization and risks selection drift).
*Introduced by*: 261231-se2p-multi-host-page-sidebar-footer

### Shared `application/x-grid-tab+json` Drag Payload Contract
**Decision**: Define `GRID_V2_TAB_DRAG_MIME = "application/x-grid-tab+json"` carrying `{ host_id, tab_id }` in `app/frontend/src/lib/grid-v2-tab-drag.ts`, resolving the Tab's current Page from live workspace state on drop rather than embedding `page_id` in the payload.
**Why**: Existing drag MIME types (`application/x-window-drag`, `application/x-grid-page-reorder`) lack v2 host + Tab identity. Omitting `page_id` prevents stale-source bugs if layout changes mid-drag and lets Pane drag sources and sidebar drop targets build and test independently against one contract.
**Rejected**: Reusing `application/x-window-drag` or storing `source_page_id` in the payload — mixes legacy window semantics with v2 Tabs and risks stale page references.
*Introduced by*: 261231-hp2n-pane-toolbar-compose-active-close
