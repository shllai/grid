# Intake: Multi-Host Page Sidebar, Status Rows, Tab Moves and Footer

**Change**: 261231-se2p-multi-host-page-sidebar-footer
**Created**: 2026-12-31

## Origin

Initiated via `/fab-new` from Linear issue **SHL-200** (`Multi-host Page sidebar, status rows, Tab moves and footer`), part of the **Grid Pages** plan (`960a9fcf1722`) and a child of tracking issue **SHL-186** (`Shell <-> Tab UI: Pane Tab Bar, Tab Toolbar, Page-level ComposeStrip & collapsible Page sidebar`), running in parallel with sibling **SHL-199** (`Pane Tab Bar, shared Tab Toolbar, Page compose targeting and active-work close`) on top of completed **SHL-183** (#21) and **SHL-206** (#37).

> **Issue Brief: SHL-200 — Multi-host Page sidebar, status rows, Tab moves and footer**
>
> Own the multi-host sidebar, Page rows, drag-and-drop destinations and footer. The sibling issue owns Pane headers, grip and pill drag sources, close confirmation and ComposeStrip.
>
> - Show a collapsible Workspace section per host with latency/local/offline state and + for a new Page. Selecting a Tab switches hosts in one action, preserving the previous layout. Keep unavailable hosts identifiable. Never redirect an action to a different host.
> - Render solo Pages as flat rows. Multi-Tab Pages collapse and expand. Preserve CLI glyph, lower-right execution badge, PR link, Operator headset, right-aligned unread pip and distinct focused vs visible-in-another-split states. Roll up the highest priority child (waiting before working), PR, count and unread indication only while collapsed.
> - Sidebar Page + adds to the top-left Pane. Support dragging from a row, solo toolbar grip or Tab pill onto a same-host Page or + to create a Page. Preserve the Tab ID, live process and Operator binding. Show "Tabs stay on <host>" on cross-host attempts and never issue a move. Use the common shell close action.
> - Include the compact host, Page / Tab, branch, gridd, terminal count, activity and shortcuts footer. Preserve the resizable sidebar and accessible row actions.
>
> Verification — Frontend unit tests, desktop/mobile Playwright and a `just demo` recording covering host switching, rollups, same-host moves to existing/new Pages, cross-host refusal and footer updates. Exercise actual sidebar drags and test the header payload at the drop target. Update sidebar, status and viewer-state specs. Leave URL routing to SHL-187 and role assignment to SHL-192.
>
> Use the visual mock (`docs/specs/grid-pages/mock.html`) for appearance, the design study (`docs/specs/grid-pages/design-study.html`) for scenarios and the adopted refinements (`SHL-186#comment-a1bac74f-da80-45df-bbf5-a73ec787f1e6`) for details. The Tabs per pane switch is demo-only.
>
> Both children of SHL-186 build independently on SHL-198. Use its host-scoped Tab and Page operations. For drag and drop agree on the same payload in both PRs. Use the existing shared drag format if it supports host and Tab identity, otherwise use `application/x-grid-tab+json` with `{host_id, tab_id}`. Resolve the current Page from state and validate the source host before moving. Test each side independently with the same payload. Neither PR should require the other to build or merge.

**Adopted UI refinements (`SHL-186#comment-a1bac74f-da80-45df-bbf5-a73ec787f1e6`)**:
- Multi-host sidebar tree: collapsible top-level Workspace section per host (latency/local/unavailable indicator + `+` new Page); clicking any Tab on another host switches to that host's Workspace while preserving the previous host's layout.
- Drag-to-move with honest host boundary: drag from sidebar rows, Pane Tab Bar pills, or solo Pane Tab Toolbar grip (`⋮⋮`) onto another Page or `+` for a new Page on the same host; dragging toward another host shows `"Tabs stay on <host>"`.
- Sidebar row fidelity & collapsed Page rollup: preserve CLI glyphs + lower-right execution badge, inline PR chip, Operator headset, right-aligned unread pip, and `current` (focused) vs `lit` (visible in another split Pane on this Page) states; when a multi-Tab Page is collapsed, promote highest-priority child agent icon (`waiting` > `working`), PR chip, Tab count, and unread pip onto the Page row (hidden when expanded).
- Compact footer status bar: `host · Page / Tab · branch · gridd · terminal count · running activity · shortcuts`.

## Why

1. **Current placeholder shell (`SHL-205`/`SHL-206`) lacks the Grid Pages navigation, status density, and Tab-move UX.** Today `GridV2ShellEntry` (`app/frontend/src/components/grid/v2/grid-v2-entry.tsx`) renders a bare flat host-button bar, fixed `w-64` non-resizable `<aside>` (not wired into `<Shell>` or `useSidebarResize()`), plain text Tab buttons with no `StatusDot`/CLI glyphs/PR chips/unread pips/collapsed rollups, no drag-and-drop Tab move targets, and no Grid Pages footer. Likewise `GridV2Sidebar` (`app/frontend/src/components/grid/v2/grid-v2-sidebar.tsx`, mounted on `HostOverviewPage` and `PlanPage`) renders only a minimal single-host list of Page titles.
2. **Consequence of not delivering SHL-200:** Users working across multiple hosts (`aws-01`, `MacBook`, offline/unavailable hosts) cannot see Pages/Tabs across hosts or jump directly to a Tab in one click; high-priority waiting agents, failed runs, PR states, Operator bindings, and unread outputs are invisible or obscured; Tabs cannot be reorganized across Pages by dragging with a clear cross-host boundary; and essential context (host, Page/Tab, branch, `gridd` health, terminal count, activity, shortcuts) is missing from the bottom frame. Moreover, **SHL-187** (canonical `/tab_<12>` routing) and **SHL-192** (Operator role assignment) are blocked on SHL-186's two child PRs (`SHL-199` and `SHL-200`).
3. **Why this architecture:** Building directly on `SHL-198`/`SHL-205`'s host-scoped `GridV2WorkspaceProvider` per-host slices, reusing Grid's existing `StatusDot` (`components/status-dot.tsx`), PR status model (`components/pr-status-model.ts`), host-scoped `tab-unread.ts`, `<Shell>` + `useSidebarResize()`, and standardizing the shared `application/x-grid-tab+json` (`{host_id, tab_id}`) drag contract allows SHL-200 and SHL-199 to develop, test, and merge independently with zero private `pane_<ULID>` or engine-ID leakage.

## What Changes

### 1. Multi-Host State & Workspace Prefetching (`GridV2WorkspaceProvider`)

Extend `app/frontend/src/contexts/grid-v2-workspace-context.tsx` so the sidebar can render and act on all registered hosts without leaking state across hosts:

- Accept optional `hosts?: HostConnection[]` and `onSelectHost?: (hostKey: string) => void` on `GridV2WorkspaceProviderProps` (defaulting to the single active `useHostConnection()` when omitted, or combining `ShellHostsContext` `servers` when running inside the Electron desktop shell via `isShell()`).
- Maintain a per-host slice map (`hostSlices: Record<string, HostWorkspaceSlice>`) storing `workspaceData`, `loading`, `error`, `latencyMs: number | null`, `isLocal: boolean`, and `connection: HostConnection` for every registered host:
  - Measure round-trip latency (`Math.round(performance.now() - start)`) on workspace/health fetches. Classify loopback hosts (`localhost`, `127.0.0.1`, `[::1]`, `::1`, or empty browser-same-origin loopback) as `isLocal: true` (renders `"Local"` instead of ms).
  - Prefetch/refresh `ReconciledWorkspaceV2` for every connected host in `hosts` so non-active hosts' Pages and Tabs render immediately in the sidebar tree.
  - Unavailable hosts (`offline`, `disconnected`, `auth_required`, `cert_error`, `version_incompatible`, or fetch failure) remain in `hosts` with explicit status metadata (`status`, `error`, `errorCode`) and never fall back to or substitute the active host.
- Expose host-targeted operations on context (never redirecting to another host if the target host is unavailable or unknown):
  - `hosts: GridV2HostEntry[]` — ordered host entries with connection status, `isLocal`, `latencyMs`, `workspaceData`, `selection`, `pages`, `reconciledTabs`, `engine`, `error`.
  - `selectHost(hostKey: string)` — switches active host while preserving the outgoing host's cached `selected_page_id`, `focused_tab_id`, `visible_tab_ids`, `maximizedTabId`, and `pendingCloseConfirmation`.
  - `selectHostPage(hostKey: string, pageId: string)` and `selectHostTab(hostKey: string, tabId: string)` — **one-action cross-host navigation**: switches to `hostKey` (updating active host connection/selection) and selects the target Page/Tab on that host, preserving the previous host's layout and selection untouched.
  - `createSoloPageOnHost(hostKey: string, tab: NewTabSpec, opts?)` — creates a new solo Page strictly on `hostKey` (switches to `hostKey` if needed; fails closed if `hostKey` is unavailable — never creates on the currently active host instead).
  - `createTopLeftTabOnHost(hostKey: string, pageId: string, tab: NewTabSpec, opts?)` — creates a Tab strictly in the top-left Pane (`placement.mode = "top_left"`) of `pageId` on `hostKey`.
  - `moveTabOnHost(sourceHostId: string, tabId: string, targetHostId: string, target: TabMoveTarget, opts?)` — validates `sourceHostId === targetHostId` before issuing any network call; on mismatch returns `{ ok: false, error: { kind: "host_boundary", code: "cross_host_move_forbidden", message: "Tabs stay on <sourceHostName>" } }` and **never issues a `POST /api/grid/tabs/{tabId}/move` request**.
  - `renamePageOnHost`, `renameTabOnHost`, `closePageOnHost`, `closeTabOnHost` — strictly scoped to the owning host's serialized CAS mutation queue, invoking the common shell close flow (including active-work `pendingCloseConfirmation` with Cancel / Terminate only).

### 2. Shared Drag-and-Drop Tab Payload Contract (`application/x-grid-tab+json`)

Audit confirms no existing shared drag format carries both host and Tab identity (`application/x-window-drag` is legacy tmux window drag; `application/x-grid-page-reorder` carries only a Page ID).

Create `app/frontend/src/lib/grid-v2-tab-drag.ts` as the single shared drag contract module usable by both SHL-200 and SHL-199:

```ts
export const GRID_TAB_DRAG_MIME = "application/x-grid-tab+json";

export interface GridTabDragPayload {
  host_id: string;
  tab_id: string;
}
```

- **Serialization (`writeGridTabDragPayload`)**:
  - Validates `isValidHostId(payload.host_id)` and `isValidTabId(payload.tab_id)` (rejects internal `pane_<ULID>`).
  - Writes `dataTransfer.setData(GRID_TAB_DRAG_MIME, JSON.stringify({ host_id, tab_id }))` and `dataTransfer.setData("text/plain", tab_id)` with `effectAllowed = "move"`.
  - Records the active in-window drag descriptor (`{ host_id, tab_id, host_name }`) in a lightweight module store cleared on `dragend`/`drop` so `dragover` can inspect source host/Tab identity despite browser restrictions on `dataTransfer.getData()` during `dragover`.
- **Deserialization (`readGridTabDragPayload`)**:
  - Always reads `GRID_TAB_DRAG_MIME` from `dataTransfer.getData(GRID_TAB_DRAG_MIME)` first, parses JSON, and strictly validates `isValidHostId(host_id)` and `isValidTabId(tab_id)`.
  - Falls back to the in-window active drag descriptor only when `getData` is empty (e.g. jsdom synthetic events), ensuring external/synthetic drops carrying only `application/x-grid-tab+json` (such as SHL-199's solo toolbar grip or Pane Tab Bar pill) work identically without a sidebar `dragstart`.
- **Drop validation & execution rules**:
  1. Resolve the source Tab's **current Page from live host state** (`workspace.tabs[payload.tab_id]?.page_id` / layout lookup) — never trust a stale Page ID from drag metadata.
  2. Validate `payload.host_id === targetHostId`:
     - **Mismatch (cross-host)**: set `dataTransfer.dropEffect = "none"`, display refusal hint **`Tabs stay on <sourceHostName>`** (in the live drag note banner during `dragover` AND via toast/status region on `drop`), and **never issue any move API request**.
     - **Unavailable target host**: set `dropEffect = "none"`, refuse without issuing any request.
     - **Same host, same Page**: no-op (`dropEffect = "none"` on source Page row, hint `"Drop on another Page in <host> or on + for a new Page"`), no move API call.
     - **Same host, different Page row (or solo Page row)**: call `moveTab` with `{ mode: "page_top_left", target_page_id: targetPageId }` and `focus: true`.
     - **Same host, child Tab row inside a different Page**: call `moveTab` with `{ mode: "tab_pane", target_tab_id: ontoTabId }` and `focus: true` (falling back to `page_top_left` if the target Tab no longer exists).
     - **Same host, `+` (New Page button on host header or dedicated drop slot)**: call `moveTab` with `{ mode: "new_page", page_title: sourceTab.title }` and `focus: true`.
  3. After a successful move: Tab keeps its exact `tab_<12>` ID, live terminal/process, and Operator binding (`plan_bindings.operator_tab_id` / `role`); destination Page expands and focuses the moved Tab (switching to that host if the user dragged a Tab from an inactive host onto another Page on that same inactive host).
- **Minimal drag-source compatibility in `GridV2Stage`**:
  - Wire `draggable="true"` + `writeGridTabDragPayload` onto the existing minimal pane header title (when solo) and pane tab pills (when multi-Tab) in `app/frontend/src/components/grid/v2/grid-v2-stage.tsx` without redesigning SHL-199's toolbar/compose chrome, AND independently test dropping synthetic `application/x-grid-tab+json` header payloads directly onto sidebar Page rows and `+` targets.

### 3. Multi-Host Page Sidebar & Status Rows

Build a cohesive multi-host Page sidebar (`app/frontend/src/components/grid/v2/grid-v2-sidebar.tsx` plus focused subcomponents in `app/frontend/src/components/grid/v2/`, e.g. `grid-v2-sidebar-rows.tsx`, `grid-v2-footer.tsx`) mounted inside `<Shell>` on `/workspace*`, `/`, and `/plan/$id`:

- **Workspaces header**: `"Workspaces"` section label with a collapse-all / expand-all toggle button (`Collapse workspaces` / `Expand workspaces`).
- **Collapsible Host Workspace Section** (one `<section data-host-id="..." data-host-key="...">` per registered host):
  - Header row:
    - Fold/unfold chevron (`aria-expanded`, persisted per `hostKey` in `localStorage`).
    - Host button: local (`laptop`) vs remote (`server`) icon, host name (highlighted when active), latency/availability readout (`Local` | `<N> ms` | `Offline` | `Disconnected` | `Auth required` | `Cert error` | `Incompatible`), and status dot (green connected, amber connecting/auth, red error/incompatible, muted offline/disconnected). Clicking switches to that host.
    - Host `+` button (`New Page on <host>`, also a valid drop target for same-host `new_page` Tab moves): disabled when host is unavailable; creates a solo Page strictly on that host.
  - Unavailable host body (when expanded): shows a concise identifiable status notice (`Host offline` / error summary + retry/reconnect cue if applicable) with zero redirected controls.
  - Connected host body (when expanded): ordered list of Pages from `workspace.page_order`:
    - **Solo Page (`isSoloPage(page)` — 1 Tab)**: renders directly as a single flat Tab row (`data-page-solo="true"`), acting as both a drag source (`{host_id, tab_id}`) and a drop destination for other same-host Tabs.
    - **Multi-Tab Page (`tabs.length >= 2`)**: renders a collapsible group header row (`data-page-solo="false"`, `data-page-expanded="true|false"`) + indented child Tab rows when expanded:
      - Expand/collapse chevron (`aria-expanded`, persisted per `${hostKey}:${page.id}` in `localStorage`, default expanded).
      - Page title button (clicks select the Page / its focused Tab in one action, switching hosts if needed).
      - Tab count badge (`tabs.length`).
      - **Collapsed-only status rollup** (rendered ONLY when `!expanded`, hidden completely when `expanded`):
        - Highest-priority child execution glyph + lower-right execution badge via `StatusDot`: precedence strictly **`waiting` > `failed` > `working`** (if any child is `waiting`, promote that child's `WindowInfo` first; else `failed`; else `working`; if all idle/non-terminal, omit rollup badge).
        - Linked PR chip from the highest-priority child that owns a PR (fail-ish/open PR first, else first child PR).
        - Right-aligned unread pip if any child Tab is unread (`tabs.some(t => isTabUnread(hostKey, t.tabId))`).
      - **Hover & keyboard-focus-visible row actions** (reserving right-hand padding on hover/`focus-within` so badges/counts never collide):
        - `+` button (`Add Tab to <page>`): calls `createTopLeftTabOnHost(hostKey, page.id, ...)` — always adds to the top-left Pane regardless of focused Pane.
        - Accessible action menu / controls: Rename Page (inline edit, Enter commits, Escape cancels, disables drag while editing), Close Page (invokes common `closePageOnHost` with active-work Cancel/Terminate confirmation).
- **Tab Row Status Channels** (used for solo Pages and expanded multi-Tab children):
  - **Selection states**:
    - `data-tab-state="current"` (focused Tab on the active host's selected Page: strong accent highlight + active left bar/text).
    - `data-tab-state="lit"` (visible in another split Pane on the active host's selected Page: distinct softer highlight so user can tell visible-in-split from keyboard-focused).
    - `data-tab-state="idle"` (not currently visible on the active host).
  - **CLI / Kind glyph + lower-right Execution badge**:
    - `terminal` Tabs render the shared `<StatusDot win={item.windowInfo} server={hostKey} isSelected={isFocusedOnActiveHost} />` — preserving CLI glyphs (`claude`, `codex`, `pi`, `gemini`, `terminal` for plain shell) and lower-right execution badge (`waiting` yellow, `failed` red, `working` blue, `idle` clean).
    - Non-terminal Tabs (`plan`, `webview`, `settings`) render their distinct kind icon (`workflow` purple for Plan, `globe` for Webview, `settings` for Settings).
  - **Operator headset**: render a dedicated headset icon (`title="Plan Operator"`, `aria-label="Plan Operator"`) whenever `item.isOperator` is true (from `workspace.plan_bindings[*].operator_tab_id` or `tab.role === "operator"`), independent of execution or unread state. (Read-only display; role assignment belongs to SHL-192.)
  - **Inline PR chip**: when `prOwnsGlyph(windowInfo)` is true, render an inline `<a href={prUrl} target="_blank" rel="noopener noreferrer" draggable={false}>` PR chip (`#NN` + PR state icon colored by `prGlyphColor(windowInfo)` + optional `+N` from `otherOpenPrSummary(windowInfo)`). Clicking opens the PR without selecting/dragging the row.
  - **Right-aligned Unread pip**: separate fixed-width right slot rendering a green unread dot when `resolveUnreadState(hostKey, windowInfo, isFocusedOnActiveHost)` / `useWindowUnread(hostKey, tabId)` is true. Selecting/focusing the Tab clears unread via `markWindowRead(hostKey, tabId)` without altering execution or PR state.
  - **Accessible Row Actions** (visible on hover and `focus-within`, reachable by keyboard Tab / arrow keys, never occluding the row title at rest):
    - Overflow `⋯` button opening a keyboard-navigable menu (`Move to Page` submenu listing same-host Pages + `New Page` for keyboard-accessible moves per Constitution V, `Rename`, `Copy Tab ID`, `Copy Link` when `address.canCopyLink` else disabled with `address.linkUnavailableReason`, and `Close` calling the common shell close action).
    - Inline rename mode (`Enter`/blur commits via `updateTab` / `renamePage`, `Escape` cancels; `draggable` disabled while editing).
- **PR & Branch Projection in `grid-v2-view-adapters.ts`**:
  - Enhance `gridV2TabToWindowInfo` and `GridV2SidebarTabItem` / `GridV2SidebarPageModel` in `app/frontend/src/lib/grid-v2-view-adapters.ts` to project optional PR metadata and `gitBranch` from `reconciled.terminal.labels` (e.g. `git_branch`, `pr_number`, `pr_url`, `pr_state`, `pr_checks`, `pr_review`, `pr_draft`) and optional `PlanRow` / `PlanDetail` issue PR lookup when `tab.plan_issue` is set — preserving zero breaking changes to the frozen API v2 Go wire contract.
  - Export pure rollup helper `computeCollapsedPageRollup(tabs, unreadByTabId)` so status rollup precedence (`waiting` > `failed` > `working`, PR selection, count, unread) is thoroughly unit-tested in isolation.
- **Lower Sidebar Sections**:
  - Preserve `PlansSection` below Workspaces (matching `mock.html` and existing `HostOverviewPage`/`PlanPage` sidebar) and compact lower links (`Host overview`, `Settings ⌘,`).
- **Resizable Sidebar Integration**:
  - Wire `GridV2ShellEntry` onto `<Shell>` + `useSidebarResize()` (`app/frontend/src/hooks/use-sidebar-resize.tsx`), replacing the temporary `w-64` `<aside>` and `fixed inset-0` `LiveSidebarGate`.
  - Preserves 160–480 px width bounds, default 220 px, 45% viewport cap, primary-button drag with transient occlusion shielding, double-click reset, focusable `role="separator"` keyboard controls (Left/Right ±16px, Shift ±48px, Home/End, Enter/0), mobile `absolute` drawer below TopBar with Escape/backdrop dismissal, and `Cmd+B` / `Cmd+K` Widen/Narrow/Reset width.

### 4. Compact Grid Pages Footer (`GridV2Footer`)

Create `app/frontend/src/components/grid/v2/grid-v2-footer.tsx` mounted in `<Shell statusBarChildren={...}>` on desktop (and a compact single-row responsive footer bar on mobile viewports so 375px mobile shows live host / Page / Tab / activity without horizontal overflow):

Segments (matching `docs/specs/surface-layout.md` & `docs/specs/grid-pages/mock.html`):
1. **Host**: connection status dot + active host name (`aws-01`, `MacBook`, etc.); button opens a compact host-picker popover over all registered hosts (showing local/latency/offline status and switching host in one click).
2. **Page / Tab**: Page icon + selected Page title `/` Tab kind icon + focused Tab title (`"No Page"` fallback when empty).
3. **Branch**: git branch icon + active focused terminal's git branch (from reconciled terminal `labels.git_branch` / active workspace branch; hidden cleanly when unavailable).
4. **`gridd` status**: status dot + `gridd` label reflecting `engine.status` & host connection state (`connected` green, `not_started` muted/green lazy ready, `engine_lost`/`unreachable`/`disconnected` red/amber — strictly zero private engine or terminal IDs).
5. **Terminal count**: terminal icon + `<N> terminal(s)` counting all `kind === "terminal"` Tabs on the active host Workspace.
6. **Activity**: activity icon + live summary derived from the active host's reconciled terminal Tabs (e.g. `<N> waiting` when any agent is waiting, `<N> running` when agents are working, `Local` / `Idle` when none active); clicking opens an activity popover listing active/waiting Tabs on the host for one-click jump.
7. **Shortcuts**: keyboard icon button (`aria-label="Keyboard shortcuts"`) opening a concise shortcuts modal (`⌘K` Command palette, `⌘T` New Tab, `⌘B` Toggle sidebar, `⌘,` Settings, `Esc` Dismiss) alongside `⌘K` palette access.

### 5. Spec Updates & Verification

- **Specs to update**:
  - `docs/specs/surface-layout.md` — document multi-host collapsible Workspace sections (local/latency/offline, never redirect), solo vs collapsible multi-Tab Page rows, top-left `+` placement, shared `application/x-grid-tab+json` (`{host_id, tab_id}`) drag contract & cross-host `"Tabs stay on <host>"` refusal, and compact footer segments.
  - `docs/specs/status-pyramid.md` — clarify collapsed-only multi-Tab Page rollup precedence (`waiting` > `failed` > `working`), PR/count/unread promotion, stop-repeating-on-expand rule, and `current` (focused) vs `lit` (visible-in-sibling-split) row states.
  - `docs/specs/ui-state.md` — document multi-host sidebar workspace slice caching, per-host Workspace/Page collapse persistence, host-scoped unread clearing, and `application/x-grid-tab+json` state-resolved drop validation.
- **Verification**:
  - **Frontend unit tests** (`just test-frontend`):
    - `grid-v2-tab-drag.test.ts` (payload write/read/validation, `pane_` rejection, cross-host check)
    - `grid-v2-view-adapters.test.ts` (PR/branch projection, `computeCollapsedPageRollup` precedence `waiting` > `failed` > `working`, PR/unread rollup, expanded vs collapsed)
    - `grid-v2-sidebar.test.tsx` (multi-host tree, local/latency/offline badges, one-click cross-host Tab select preserving outgoing host layout, unavailable host never redirecting, solo flat row vs collapsible multi-Tab group, CLI glyph + execution badge + PR chip + Operator headset + unread pip + `current`/`lit` states, Page `+` top-left placement, real drag-and-drop onto Page & `+`, synthetic header `application/x-grid-tab+json` payload drop onto Page & `+`, cross-host drag refusal showing `"Tabs stay on <host>"` with zero move API calls, accessible keyboard row actions, common shell close action)
    - `grid-v2-footer.test.tsx` (host, Page / Tab, branch, `gridd`, terminal count, activity, shortcuts updates across host/Page/Tab/status changes)
    - `grid-v2-workspace-context.test.tsx` & `grid-v2-entry.test.tsx` (multi-host prefetch, cross-host one-action select, sidebar resize via `Shell`)
  - **Playwright E2E (desktop 1280×800 & mobile 375×812)** (`just test-e2e`):
    - Extend `grid-v2-pages.spec.ts` (or add `grid-v2-sidebar-footer.spec.ts`) with full JSDoc intent comments (**Proves** + **Steps**) covering:
      1. Multi-host Workspace sections (local, latency, offline/unavailable host identifiable & guarded), one-click cross-host Tab switching preserving previous host layout.
      2. Solo flat rows vs multi-Tab expand/collapse, status rollup (`waiting` > `working`, PR, count, unread) ONLY while collapsed, `current` vs `lit` split states, unread clearing on focus.
      3. Sidebar Page `+` adding to top-left Pane regardless of focus; real sidebar row drag-and-drop onto another same-host Page and onto `+` (new Page) preserving `tab_<12>`, live terminal, and Operator binding.
      4. Synthetic header `application/x-grid-tab+json` (`{host_id, tab_id}`) drop payload tested directly at sidebar Page and `+` drop targets (verifying SHL-199 interop).
      5. Cross-host drag attempt displaying `"Tabs stay on <host>"` and issuing zero `POST /api/grid/tabs/*/move` requests.
      6. Footer live updates (host, Page / Tab, branch, `gridd`, terminal count, activity, shortcuts) and resizable sidebar (drag + keyboard separator) on desktop, plus mobile drawer navigation & responsive footer at 375×812.
  - **PR Evidence (`just demo`)**:
    - Record Before/After web demo (`app/frontend/tests/demo/grid-v2-sidebar-footer.demo.ts`, desktop + mobile) demonstrating host switching, collapsed/expanded rollups, same-host drags to existing & new Pages, cross-host refusal (`Tabs stay on <host>`), and live footer updates.

## Affected Memory

- `grid/ui/sidebar`: (modify) Document the multi-host Grid Pages sidebar tree (`GridV2Sidebar`), host local/latency/unavailable headers, solo vs collapsible multi-Tab Page rows, collapsed-only status rollup (`waiting` > `failed` > `working`, PR, count, unread), `current`/`lit` split states, top-left Page `+`, shared `application/x-grid-tab+json` Tab drag-and-drop destinations, cross-host `"Tabs stay on <host>"` refusal, and accessible row actions.
- `grid/ui/workspace`: (modify) Document `GridV2WorkspaceProvider` multi-host slice prefetching/switching, host-targeted operations without cross-host fallback, and `GridV2ShellEntry` `<Shell>` + `useSidebarResize()` wiring.
- `grid/ui/routes-and-shell`: (modify) Document the compact Grid Pages footer (`GridV2Footer`: host, Page / Tab, branch, `gridd`, terminal count, activity, shortcuts) mounted in `<Shell>` for `/workspace*`.

## Impact

- **Frontend state & lib**:
  - `app/frontend/src/contexts/grid-v2-workspace-context.tsx` (+ `.test.tsx`)
  - `app/frontend/src/lib/grid-v2-tab-drag.ts` (new, + `.test.ts`)
  - `app/frontend/src/lib/grid-v2-view-adapters.ts` (+ `.test.ts`)
  - `app/frontend/src/test-utils/grid-v2-mock-server.ts` (enrich fixture/mock support for PR labels, git branch, waiting/working agents, offline 3rd host in harness/tests)
- **Frontend UI components**:
  - `app/frontend/src/components/grid/v2/grid-v2-entry.tsx` (+ `.test.tsx`)
  - `app/frontend/src/components/grid/v2/grid-v2-sidebar.tsx` (+ subcomponents & `.test.tsx`)
  - `app/frontend/src/components/grid/v2/grid-v2-footer.tsx` (new, + `.test.tsx`)
  - `app/frontend/src/components/grid/v2/grid-v2-stage.tsx` (minimal `application/x-grid-tab+json` drag source wiring on existing solo header & pane pills, preserving SHL-199 ownership of full Pane header/toolbar/compose/close polish)
  - `app/frontend/src/components/host-overview-page.tsx` & `app/frontend/src/components/plan/plan-page.tsx` (update `GridV2Sidebar` prop wiring cleanly if expanded)
- **Specs & Tests**:
  - `docs/specs/surface-layout.md`, `docs/specs/status-pyramid.md`, `docs/specs/ui-state.md`
  - `app/frontend/tests/e2e/grid-v2-pages.spec.ts` / `app/frontend/tests/e2e/grid-v2-sidebar-footer.spec.ts`
  - `app/frontend/tests/e2e/_grid-v2-mock.ts`
  - `app/frontend/tests/demo/grid-v2-sidebar-footer.demo.ts`
- **Explicit boundaries (untouched)**:
  - URL routing & `/tab_<12>` browser handoff (`SHL-187`)
  - Plan Operator role assignment & handoff (`SHL-192`)
  - Pane Tab Bar / Tab Toolbar / ComposeStrip / Close Confirmation dialog redesign (`SHL-199`)
  - Demo-only "Tabs per pane" switch (excluded from production UI)
  - Go backend API v2 wire contract (`app/backend/internal/gridv2/`) remains unchanged.

## Open Questions

None — all requirements, visual references, drag-and-drop payload format, status rollup precedence, and sibling PR boundaries (`SHL-199`, `SHL-187`, `SHL-192`) are explicitly specified in SHL-200, SHL-186's adopted refinements, and the Grid Pages specs.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Use `application/x-grid-tab+json` with `{ host_id, tab_id }` as the shared Tab drag-and-drop payload format (plus `text/plain` `tab_id` fallback). | Audited codebase: no existing drag MIME carries both host and Tab identity (`application/x-window-drag` is legacy tmux, `application/x-grid-page-reorder` has only Page ID). Explicitly mandated by both SHL-200 and SHL-199 issue briefs. | S:95 R:90 A:95 D:95 |
| 2 | Certain | Resolve the source Tab's current Page from live host state on drop and enforce `source.host_id === targetHostId` client-side before issuing any move; show `"Tabs stay on <host>"` on cross-host attempts without sending a network request. | Explicitly mandated by SHL-200 brief, SHL-186 adopted refinements, and `docs/specs/surface-layout.md`. Server-side `422 cross_host_move_forbidden` remains defense-in-depth. | S:95 R:95 A:95 D:95 |
| 3 | Certain | Collapsed multi-Tab Page rollup precedence is `waiting` > `failed` > `working` (waiting before working), promoting PR chip, Tab count, and unread pip ONLY while collapsed and hiding the rollup when expanded. | Explicitly defined by SHL-200 brief, `docs/specs/status-pyramid.md`, and `pr-status-model.ts` (`statusDotState` execution precedence). | S:95 R:95 A:95 D:95 |
| 4 | Certain | Wire `GridV2ShellEntry` onto existing `<Shell>` and `useSidebarResize()` rather than maintaining the temporary `w-64` `<aside>` / `fixed inset-0` mobile gate from SHL-205. | Preserves SHL-183's 160–480 px resizable sidebar, 45% viewport cap, occlusion shielding, focusable `role="separator"` keyboard controls, `Cmd+B`/`Cmd+K` resize actions, and `context.md`'s `absolute` mobile drawer rule. | S:85 R:85 A:95 D:90 |
| 5 | Confident | Project PR chip metadata and git branch for v2 terminal Tabs from `ReconciledTerminalV2.labels` (`git_branch`, `pr_number`, `pr_url`, `pr_state`, `pr_checks`, `pr_review`, `pr_draft`) plus optional `PlanContext` `plan_issue` cross-reference, leaving the frozen Go API v2 struct contract untouched. | `ReconciledTerminal.Labels` (`map[string]string`) already exists on the v2 wire contract in both Go and TS; keeps backend v2 fixtures and sibling SHL-199 100% compatible while enabling full PR chip and footer branch rendering in live, unit, E2E, and demo runs. | S:75 R:85 A:80 D:75 |
| 6 | Certain | Dropping a Tab onto a Page group header or solo Page row moves via `{ mode: "page_top_left", target_page_id }`; dropping onto a specific child Tab row in another Page moves via `{ mode: "tab_pane", target_tab_id }`; dropping onto the same-host `+` moves via `{ mode: "new_page", page_title }`. | Directly maps `mock.html`'s drop semantics (`onto` child pane vs `dest.panes[0]` vs new Page) onto API v2's `TabMoveTarget` modes while preserving `tab_<12>`, live process, and Operator binding. | S:80 R:85 A:90 D:80 |
| 7 | Certain | Render `GridV2Footer` in `<Shell statusBarChildren>` on desktop and a compact single-row mobile footer (`host · Page / Tab · activity`) at `<640px` without horizontal overflow. | Aligns with `mock.html` responsive footer (which hides `.desk`/`.status-extra` segments on narrow screens), keeps `Shell`'s `bottomBarChildren` clean for SHL-199's ComposeStrip, and ensures mobile Playwright & `just demo` verify footer updates at 375×812. | S:70 R:85 A:85 D:75 |
| 8 | Certain | Persist per-host Workspace fold state and per-Page expand/collapse state in viewer `localStorage` (defaulting multi-Tab Pages to expanded), and scope unread state by `hostKey` via `lib/tab-unread.ts`, clearing unread only when a Tab is focused on the currently active host. | Matches `docs/specs/ui-state.md` (viewer-local preferences & host-scoped unread), `mock.html` initial state (`expanded: true`), and prevents cross-host unread collisions or unintended read-clearing on background hosts. | S:80 R:90 A:90 D:85 |
| 9 | Certain | Exclude URL routing (`/tab_<12>`), Plan Operator role assignment/handoff, Pane Toolbar/ComposeStrip/Close Dialog redesign, and the demo-only "Tabs per pane" switch from this change. | Explicitly out of scope per SHL-200 brief (owned by SHL-187, SHL-192, SHL-199, and demo-only mock respectively). | S:95 R:95 A:95 D:95 |

9 assumptions (8 certain, 1 confident, 0 tentative, 0 unresolved).
