# Plan: Multi-Host Page Sidebar, Status Rows, Tab Moves and Footer

**Change**: 261231-se2p-multi-host-page-sidebar-footer
**Intake**: `intake.md`

## Requirements

### Non-Goals

- Canonical URL routing (`/tab_<12>`) and browser-to-Grid.app handoff — owned by `SHL-187`.
- Plan Operator role assignment and handoff actions — owned by `SHL-192` (this change renders the Operator headset read-only from `plan_bindings` / `tab.role`).
- Pane Tab Bar, shared Tab Toolbar, Page-level `<ComposeStrip>`, and active-work Close Confirmation dialog redesign — owned by `SHL-199` (this change coordinates via `application/x-grid-tab+json` and invokes the existing common `closeTab` / `closePage` shell seam).
- Demo-only "Tabs per pane" toggle from `docs/specs/grid-pages/mock.html` — excluded from production UI.
- Go backend API v2 wire contract modifications (`app/backend/internal/gridv2/`) — frozen by `SHL-198` / `SHL-202`.

### Design Decisions

#### Shared `application/x-grid-tab+json` drag payload with live-state Page resolution
**Decision**: Define `app/frontend/src/lib/grid-v2-tab-drag.ts` exporting `GRID_TAB_DRAG_MIME = "application/x-grid-tab+json"` with payload `{ host_id, tab_id }` (plus `text/plain` `tab_id` fallback and an in-window `dragover` preview descriptor), resolving the source Tab's current Page from live host state on drop rather than trusting drag metadata.
**Why**: Both children of `SHL-186` (`SHL-199` Pane headers/pills/grip and `SHL-200` sidebar rows/destinations) must interoperate and build/test independently without merging together. HTML5 `dataTransfer.getData()` is unreadable during `dragover` in Chromium, so a lightweight in-window descriptor powers live hover hints while `drop` always parses and validates `application/x-grid-tab+json` first so external/synthetic header payloads work identically.
**Rejected**: Extending legacy `application/x-window-drag` (tmux-only, lacks durable `host_<12>` / `tab_<12>` IDs) or embedding `source_page_id` in the payload (can go stale mid-drag).
*Introduced by*: 261231-se2p-multi-host-page-sidebar-footer

#### Multi-host Workspace prefetch slices in `GridV2WorkspaceProvider`
**Decision**: Extend `GridV2WorkspaceProvider` to accept `hosts?: HostConnection[]` (and synthesize multi-host lists from `ShellHostsContext` when in Electron desktop shell), prefetching `ReconciledWorkspaceV2` and measuring round-trip latency into per-host slices while keeping unavailable hosts identifiable and isolated.
**Why**: The single multi-host sidebar tree requires displaying Pages and Tabs for all registered hosts simultaneously and supporting one-action cross-host Tab selection that preserves the outgoing host's layout and selection without cross-host state leakage.
**Rejected**: Fetching only the active host's workspace (hides other hosts' Pages/Tabs behind a separate switcher) or creating a separate duplicate store outside `GridV2WorkspaceProvider` (splits CAS mutation serialization and risks selection drift).
*Introduced by*: 261231-se2p-multi-host-page-sidebar-footer

#### PR and git branch projection via existing `ReconciledTerminalV2.labels`
**Decision**: Project optional PR chip metadata (`pr_number`, `pr_url`, `pr_state`, `pr_checks`, `pr_review`, `pr_draft`) and `git_branch` into `WindowInfo` and the footer from `ReconciledTerminalV2.labels` plus optional `PlanContext` `plan_issue` cross-reference, without modifying the Go `gridv2` API schema.
**Why**: `ReconciledTerminal.Labels` (`map[string]string`) is already part of the frozen API v2 contract in both Go and TypeScript, so frontend adapters, unit tests, Playwright E2E, and `just demo` render full PR chips and branches with zero backend wire drift or conflict with `SHL-199`.
**Rejected**: Adding new mandatory fields to `gridv2.ReconciledTerminal` and `configs/fixtures/grid-v2/` (unnecessary wire churn outside SHL-200's frontend scope).
*Introduced by*: 261231-se2p-multi-host-page-sidebar-footer

### UI: Multi-Host Sidebar & Host Isolation

#### R1: Collapsible Multi-Host Workspace Sections & Host Status
The sidebar SHALL render a collapsible Workspace section for every registered host (with a top-level collapse-all / expand-all toggle), showing host icon (local vs remote), host name, status/latency indicator (`Local` for loopback, measured `<N> ms` for connected remote hosts, or explicit unavailable state such as `Offline`, `Disconnected`, `Auth required`, `Cert error`, `Incompatible`), and a `+` button to create a new solo Page on that host. Unavailable hosts MUST remain identifiable in the tree, and no action (create Page, add Tab, select, rename, move, close) SHALL ever be silently redirected to a different host.

- **GIVEN** two connected hosts (`aws-01` remote, `MacBook` local) and one offline host (`gpu-02`) are registered
- **WHEN** the sidebar renders
- **THEN** all three hosts appear as collapsible Workspace sections showing `aws-01` with latency (`<N> ms`), `MacBook` with `Local`, and `gpu-02` with `Offline` and disabled `+`
- **AND** attempting an action on `gpu-02` never mutates `aws-01` or `MacBook`.

#### R2: One-Action Cross-Host Selection Preserving Previous Layout
Selecting any Page or Tab under a non-active host in the sidebar SHALL switch the active host Workspace and focus that Page/Tab in a single user action, while preserving the previously active host's `selected_page_id`, `focused_tab_id`, `visible_tab_ids`, split layout, and error/confirmation state intact in its per-host slice.

- **GIVEN** `aws-01` is active with Page `Scratch` selected and `MacBook` has a Page `Desktop links`
- **WHEN** the user clicks `Desktop links` under `MacBook`
- **THEN** the active host switches to `MacBook` with `Desktop links` focused in one click
- **AND** switching back to `aws-01` restores `Scratch` and its previous layout untouched.

### UI: Page Rows, Status Channels & Collapsed Rollup

#### R3: Solo Flat Rows, Multi-Tab Collapsible Groups & Independent Status Channels
Solo Pages (`isSoloPage(page)`) SHALL render as one flat Tab row with no redundant group header. Multi-Tab Pages (`tabs.length >= 2`) SHALL render as collapsible group rows with an expand/collapse chevron, Page title, Tab count, and indented child Tab rows when expanded. Every Tab row MUST preserve all status channels independently without occlusion:
1. CLI or kind glyph (`StatusDot` / `CliIcon` for terminals with plain-shell fallback; kind icon for `plan`, `webview`, `settings`).
2. Lower-right execution badge (`waiting` > `failed` > `working` > `idle` / `unknown` via `StatusDot`).
3. Inline linked PR chip (`#NN` + status glyph/color from `pr-status-model.ts`, opening the PR link without dragging/selecting the row).
4. Operator headset icon when `tab.isOperator` (`plan_bindings[*].operator_tab_id` or `tab.role === "operator"`), independent of activity.
5. Right-aligned unread pip scoped per host (`lib/tab-unread.ts`), cleared when the Tab is focused on the active host without changing execution or PR state.
6. Distinct selection posture distinguishing `current` (focused Tab on the active host's selected Page) from `lit` (visible in another split Pane on the active host's selected Page) and non-visible rows.

- **GIVEN** a split Page on the active host showing `Operator` (focused, Codex `working`, Operator headset) and `SHL-186` (visible in sibling split, Claude `waiting`, draft PR `#24`, unread)
- **WHEN** the Page is expanded in the sidebar
- **THEN** `Operator` renders with `current` state, Codex glyph + blue working badge, and headset icon
- **AND** `SHL-186` renders with `lit` state, Claude glyph + yellow waiting badge, inline `#24` PR chip, and right-aligned green unread pip
- **AND** clicking `SHL-186` clears its unread pip without clearing its waiting badge or PR chip.

#### R4: Collapsed-Only Multi-Tab Page Status Rollup
While a multi-Tab Page is collapsed, its group row SHALL roll up:
1. The highest-priority child execution glyph and lower-right badge with strict precedence `waiting` > `failed` > `working` (waiting before working).
2. A linked PR chip if any child owns a PR (preferring fail-ish/open PRs, else first PR).
3. The Tab count.
4. A right-aligned unread pip if any child Tab is unread.

When the multi-Tab Page is expanded, the parent row MUST stop repeating the rolled-up agent badge, PR chip, and unread pip (showing individual signals on children only). Per-host Workspace fold and per-Page collapse states SHOULD persist in viewer `localStorage`.

- **GIVEN** a multi-Tab Page containing one `working` Claude Tab, one `waiting` Pi Tab with PR `#23` and unread output
- **WHEN** the user collapses the Page
- **THEN** the collapsed Page row promotes the Pi `waiting` glyph + badge, `#23` PR chip, count `2`, and unread pip
- **WHEN** the user expands the Page again
- **THEN** the parent row no longer renders the rolled-up badge, PR chip, or unread pip, and each child row shows its own signals.

### UI: Top-Left Creation, Shared Tab Drag-and-Drop & Common Close

#### R5: Sidebar Page `+` Top-Left Placement & Accessible Row Actions
Clicking `+` on a multi-Tab Page row SHALL add the new Tab to that Page's deterministic top-left Pane (`placement.mode = "top_left"`) regardless of which Pane currently holds focus. Clicking `+` on a host Workspace header SHALL create a new solo Page on that specific host. Every Page and Tab row MUST expose accessible hover and keyboard-focus-visible row actions (rename inline with drag disabled while editing, keyboard `Move to Page` / `New Page`, `Copy Tab ID`, `Copy Link` with unavailable reason fallback, and `Close`), reserving right-hand space on hover/`focus-within` so actions never overlap badges or unread pips. Closing any Page or Tab from the sidebar MUST invoke the common shell `closePage` / `closeTab` action (triggering active-work Cancel/Terminate confirmation when active terminal work exists; zero detach).

- **GIVEN** a split Page where the right Pane is focused
- **WHEN** the user clicks the sidebar Page row's `+` button
- **THEN** the new Tab is created in the top-left Pane (`children[0]`) and does not redirect to the right Pane
- **WHEN** the user clicks Close on an active-work terminal Tab from the sidebar row actions
- **THEN** the common shell active-work confirmation (`Cancel` / `Terminate`) appears and canceling keeps the terminal alive.

#### R6: Shared `application/x-grid-tab+json` Drag-and-Drop Tab Moves & Cross-Host Refusal
Tab drag sources (sidebar Tab rows, plus existing minimal solo Pane header / Pane Tab Bar pills in `GridV2Stage`) SHALL write `application/x-grid-tab+json` with `{ host_id, tab_id }` (and `text/plain` `tab_id`). Sidebar drop destinations (same-host Page rows, child Tab rows, and host `+` New Page buttons) SHALL read and validate `application/x-grid-tab+json` from `dataTransfer` (supporting both real sidebar drags and external/synthetic header payloads from `SHL-199`), resolve the source Tab's current Page from live host state, and validate `payload.host_id === targetHostId`:
- **Same host, different Page row / solo Page row**: issue `POST /api/grid/tabs/{tabId}/move` with `{ mode: "page_top_left", target_page_id }`, preserving `tab_<12>`, live terminal/process, and Operator binding, and focus the moved Tab.
- **Same host, child Tab row in a different Page**: issue move with `{ mode: "tab_pane", target_tab_id }`, preserving identity and bindings.
- **Same host, host `+` button**: issue move with `{ mode: "new_page", page_title }`, creating a new Page with the moved Tab and focusing it.
- **Same host, same Page**: no-op without issuing a move request.
- **Cross-host attempt**: display `"Tabs stay on <sourceHostName>"`, set `dropEffect = "none"`, and NEVER issue any move API request.

- **GIVEN** Tab `tab_7kf3m9x2qp4d` (`Operator`) on `aws-01` (`host_y8m4k2qx7n3p`)
- **WHEN** dragged from the sidebar (or dropped via a synthetic `application/x-grid-tab+json` header payload) onto `Scratch` on `aws-01`
- **THEN** `tab_7kf3m9x2qp4d` moves into `Scratch` with its Tab ID, live terminal, and Operator headset preserved and focused
- **WHEN** dragged onto `aws-01`'s `+` button
- **THEN** a new Page is created on `aws-01` holding `tab_7kf3m9x2qp4d` with its Tab ID and Operator binding preserved
- **WHEN** dragged toward or dropped onto any Page or `+` under `MacBook` (`host_9p3n7xq2k4m8`)
- **THEN** `"Tabs stay on aws-01"` is shown and zero `POST /api/grid/tabs/*/move` requests are sent.

### UI: Compact Footer & Resizable Shell Integration

#### R7: Compact Grid Pages Footer
The workspace shell SHALL include a compact footer (`GridV2Footer`) displaying live host-scoped context:
1. Active host (status dot + name, clickable to open a host-switcher popover).
2. Active `Page / Tab` titles with icons.
3. Focused terminal git branch (when present).
4. `gridd` health indicator (status dot + `gridd`, with zero private engine or terminal IDs).
5. Active host terminal Tab count (`<N> terminals`).
6. Live activity summary (`<N> waiting`, `<N> running`, or `Local` / `Idle`, clickable to list/jump to active Tabs).
7. Keyboard shortcuts trigger opening a concise shortcuts modal.

On desktop (`>= 640px`), the footer mounts in `<Shell statusBarChildren>` as full-width attached frame chrome; on mobile (`< 640px`), a compact single-row responsive footer shows host, Page/Tab, and activity with zero horizontal overflow at 375px.

- **GIVEN** `aws-01` is active on Page `Release` / Tab `Operator` with 3 terminal Tabs, 1 running agent, branch `main`, and healthy `gridd`
- **WHEN** the user switches Tabs, creates/closes a terminal, or switches to `MacBook`
- **THEN** the footer updates immediately to reflect the active host, Page / Tab, branch, `gridd` state, terminal count, and activity count.

#### R8: Resizable Sidebar & `<Shell>` Composition
`GridV2ShellEntry` SHALL compose with the shared `<Shell>` component and `useSidebarResize()` hook, preserving SHL-183's resizable sidebar contract (160–480 px width bounds, 220 px default, 45% viewport cap, primary-button drag with transient occlusion shielding, double-click reset, focusable `role="separator"` keyboard controls, `Cmd+B` toggle, `Cmd+K` Widen/Narrow/Reset width, and `absolute` mobile drawer below TopBar). `HostOverviewPage` and `PlanPage` SHALL continue rendering the upgraded `GridV2Sidebar` cleanly without regressions.

- **GIVEN** `/workspace` or `/__grid-v2` is open on a 1280×800 desktop viewport
- **WHEN** the user drags the sidebar separator or uses ArrowLeft/ArrowRight/Home/End/Enter on `role="separator"`
- **THEN** the sidebar resizes within `[160, min(480, floor(viewport * 0.45))]` and persists width on commit
- **WHEN** viewed on a 375×812 mobile viewport
- **THEN** the sidebar opens as an `absolute` drawer below TopBar and dismisses on backdrop click, Escape, or destination selection with zero horizontal overflow.

### Documentation & Verification

#### R9: Spec Updates & Comprehensive Verification
Update `docs/specs/surface-layout.md`, `docs/specs/status-pyramid.md`, and `docs/specs/ui-state.md` to match the delivered multi-host sidebar, collapsed rollup precedence, `application/x-grid-tab+json` drag contract, and footer. Verify via frontend Vitest unit tests, desktop & mobile Playwright E2E tests (with JSDoc **Proves**/**Steps** intent comments per Constitution), and a `just demo` recording (`app/frontend/tests/demo/grid-v2-sidebar-footer.demo.ts`).

- **GIVEN** the implementation is complete
- **WHEN** `just test-frontend`, Playwright E2E on desktop + mobile, and `just demo grid-v2-sidebar-footer` run
- **THEN** all unit, desktop/mobile E2E, and demo checks pass cleanly with zero `pane_` DOM leakage.

## Tasks

### Phase 1: Shared Drag Contract & View Adapters

- [x] T001 Create `app/frontend/src/lib/grid-v2-tab-drag.ts` implementing `GRID_TAB_DRAG_MIME` (`application/x-grid-tab+json`), `{ host_id, tab_id }` validation (rejecting `pane_` IDs), `writeGridTabDragPayload`, `readGridTabDragPayload`, `hasGridTabDragPayload`, and in-window `dragover` preview state, plus colocated unit tests in `app/frontend/src/lib/grid-v2-tab-drag.test.ts` <!-- R6 --> <!-- rework: strip issue-ID comment provenance and keep internal helper module-private -->
- [x] T002 [P] Extend `app/frontend/src/lib/grid-v2-view-adapters.ts` (and `app/frontend/src/lib/grid-v2-view-adapters.test.ts`) to project PR chip metadata and `gitBranch` from `ReconciledTerminalV2.labels` (plus optional `PlanContext` `plan_issue` PR lookup) into `WindowInfo`, expose `gitBranch` / `execution` / `pr` helpers on `GridV2SidebarTabItem`, and export pure `computeCollapsedPageRollup` enforcing `waiting` > `failed` > `working`, PR promotion, count, and unread aggregation <!-- R3, R4 -->

### Phase 2: Multi-Host State & Sidebar/Footer Components

- [x] T003 Extend `app/frontend/src/contexts/grid-v2-workspace-context.tsx` (and `app/frontend/src/contexts/grid-v2-workspace-context.test.tsx`) to support `hosts?: HostConnection[]` (with automatic `ShellHostsContext` host list integration when in desktop shell), per-host workspace prefetch & RTT latency / `isLocal` / unavailable classification, one-action `selectHostPage` / `selectHostTab`, strictly host-scoped `createSoloPageOnHost` / `createTopLeftTabOnHost` / `moveTabOnHost` / `renamePageOnHost` / `renameTabOnHost` / `closePageOnHost` / `closeTabOnHost`, and client-side cross-host refusal returning `"Tabs stay on <host>"` with zero network calls <!-- R1, R2, R5, R6 --> <!-- rework: remove zero-call-sites refreshHost & internal-only markTabRead from context value; strip issue-ID comment provenance -->
- [x] T004 Create `app/frontend/src/components/grid/v2/grid-v2-sidebar-rows.tsx` implementing solo flat rows, collapsible multi-Tab Page rows with collapsed-only rollup (hidden when expanded), independent status channels (`StatusDot` CLI glyph + lower-right badge, inline PR chip, Operator headset, host-scoped right-aligned unread pip, `current` vs `lit` states), top-left Page `+`, accessible hover/focus-within row actions (inline rename disabling drag, keyboard `Move to Page` / `New Page`, Copy Tab ID/Link, common shell Close), and `application/x-grid-tab+json` drag sources + drop destinations <!-- R3, R4, R5, R6 --> <!-- rework: gate mutation controls/draggable on canMutate when outside GridV2WorkspaceProvider; fix collapsed unread subscription; pass human host name to writeGridTabDragPayload -->
- [x] T005 Upgrade `app/frontend/src/components/grid/v2/grid-v2-sidebar.tsx` to render the full multi-host collapsible Workspace tree (collapse-all toggle, per-host local/latency/unavailable headers, host `+` new Page & drop target, persisted viewer fold/expand state in `localStorage`, live cross-host `"Tabs stay on <host>"` drag refusal note, `PlansSection`, and lower Host overview / Settings links) with colocated unit tests in `app/frontend/src/components/grid/v2/grid-v2-sidebar.test.tsx` covering real drags, synthetic header `application/x-grid-tab+json` drops, cross-host refusal, rollups, and accessible row actions <!-- R1, R2, R3, R4, R5, R6 --> <!-- rework: remove 11 unused override props/branches; gate standalone HostOverviewPage/PlanPage mounts with canMutate=Boolean(ctx); add section-level cross-host drag handlers for offline/folded/empty hosts; clear dragNote on window dragend; strip issue-ID comment provenance -->
- [x] T006 [P] Create `app/frontend/src/components/grid/v2/grid-v2-footer.tsx` and colocated unit tests in `app/frontend/src/components/grid/v2/grid-v2-footer.test.tsx` implementing the compact footer (`host` with host-picker popover, `Page / Tab`, `branch`, `gridd` health without private IDs, terminal count, live activity with jump popover, and keyboard shortcuts modal) with responsive desktop & 375px mobile presentation <!-- R7 --> <!-- rework: reuse HostSectionIcon from components/sidebar/icons.tsx instead of duplicating ActivityIcon; strip issue-ID comment provenance -->

### Phase 3: Shell Integration, Harness Fixtures & Callers

- [x] T007 Wire `app/frontend/src/components/grid/v2/grid-v2-entry.tsx` onto `<Shell>` + `useSidebarResize()` with the upgraded `GridV2Sidebar` and `GridV2Footer`, wire minimal `application/x-grid-tab+json` drag sources onto existing solo pane header & pane tab pills in `app/frontend/src/components/grid/v2/grid-v2-stage.tsx`, update `HostOverviewPage` (`app/frontend/src/components/host-overview-page.tsx`) and `PlanPage` (`app/frontend/src/components/plan/plan-page.tsx`) sidebar wiring for compatibility, and update `app/frontend/src/components/grid/v2/grid-v2-entry.test.tsx` <!-- R1, R2, R6, R7, R8 -->
- [x] T008 Enrich `app/frontend/src/test-utils/grid-v2-mock-server.ts`, `app/frontend/tests/e2e/_grid-v2-mock.ts`, and `DEFAULT_HARNESS_HOSTS` in `app/frontend/src/components/grid/v2/grid-v2-entry.tsx` so the `/__grid-v2` dev harness includes multi-host rich status data (`aws-01` remote with Codex Operator `working`, Claude `working` + PR, Pi `waiting` + PR + unread, git branch; `MacBook` local; and an identifiable offline host) while keeping existing `grid-v2-pages.spec.ts` assertions passing <!-- R1, R3, R4, R6, R7 -->

### Phase 4: Specs, Playwright E2E & Demo Recording

- [x] T009 [P] Update `docs/specs/surface-layout.md`, `docs/specs/status-pyramid.md`, and `docs/specs/ui-state.md` to document the multi-host sidebar sections, collapsed-only rollup precedence, `application/x-grid-tab+json` drag payload & cross-host refusal, and compact footer contract <!-- R9 -->
- [x] T010 Create desktop (1280×800) and mobile (375×812) Playwright E2E suite `app/frontend/tests/e2e/grid-v2-sidebar-footer.spec.ts` (with JSDoc **Proves**/**Steps** intent comments per Constitution) covering multi-host switching & layout preservation, unavailable host non-redirection, solo vs collapsed/expanded rollups, `current` vs `lit` & unread clearing, top-left Page `+`, actual sidebar drag-and-drop to existing/new Pages preserving Tab ID & Operator binding, synthetic header `application/x-grid-tab+json` payload drops, cross-host `"Tabs stay on <host>"` refusal with zero move requests, footer live updates, and resizable sidebar (drag + keyboard) <!-- R1, R2, R3, R4, R5, R6, R7, R8, R9 -->
- [x] T011 Create PR-evidence demo spec `app/frontend/tests/demo/grid-v2-sidebar-footer.demo.ts` exercising host switching, collapsed/expanded status rollups, same-host drags to existing & new Pages, cross-host refusal, and footer updates on desktop and mobile viewports <!-- R9 -->
- [x] T012 Run verification checks (`just test-frontend`, `pnpm --dir app/frontend exec tsc --noEmit`, targeted Playwright E2E specs `grid-v2-pages` and `grid-v2-sidebar-footer`, and `just demo grid-v2-sidebar-footer`) and confirm all pass with zero `pane_` DOM leakage <!-- R9 -->

## Execution Order

- T001 and T002 run first (parallelizable) and unblock T003–T005.
- T003 blocks T004, T005, T007.
- T004 blocks T005.
- T006 is independent of T004–T005 and can run alongside them.
- T005 and T006 block T007; T007 and T008 unblock T010–T012.
- T009 is independent and can run alongside Phase 3–4 before T012.

## Acceptance

### Functional Completeness

- [x] A-001 R1: Sidebar renders a collapsible Workspace section per registered host with local/latency/unavailable indicator, collapse-all toggle, and host `+` button; unavailable hosts stay identifiable and never redirect actions to another host
- [x] A-002 R2: Clicking any Page or Tab under another host switches hosts and focuses that destination in one action while preserving the outgoing host's `selected_page_id`, `focused_tab_id`, `visible_tab_ids`, and layout
- [x] A-003 R3: Solo Pages render as flat rows and multi-Tab Pages render as collapsible groups; Tab rows independently render CLI/kind glyph, lower-right execution badge, inline PR chip, Operator headset, host-scoped right-aligned unread pip, and distinct `current` vs `lit` states
- [x] A-004 R4: Collapsed multi-Tab Pages roll up highest-priority child (`waiting` > `failed` > `working`), PR chip, Tab count, and unread pip ONLY while collapsed and stop repeating the rollup on the parent row when expanded
- [x] A-005 R5: Sidebar Page `+` adds to the deterministic top-left Pane (`placement.mode = "top_left"`); rows expose accessible hover/focus-within actions (rename, keyboard Move to Page, Copy Tab ID/Link, Close) using the common shell close action
- [x] A-006 R6: Shared `application/x-grid-tab+json` (`{host_id, tab_id}`) drag contract works for real sidebar drags and synthetic header payloads onto same-host Pages, child rows, and `+` (new Page), preserving Tab ID, live process, and Operator binding
- [x] A-007 R7: Compact footer renders and updates live for host (with switcher), Page / Tab, git branch, `gridd` health (zero private IDs), terminal count, activity summary, and keyboard shortcuts on desktop and compact 375px mobile
- [x] A-008 R8: `GridV2ShellEntry` uses `<Shell>` + `useSidebarResize()` preserving 160–480 px bounds, 45% viewport cap, occlusion shielding, focusable `role="separator"` keyboard controls, and `absolute` mobile drawer; `HostOverviewPage` and `PlanPage` sidebars continue working cleanly
- [x] A-009 R9: `docs/specs/surface-layout.md`, `docs/specs/status-pyramid.md`, and `docs/specs/ui-state.md` are updated and unit, desktop/mobile Playwright E2E, and `just demo` specs pass

### Behavioral Correctness

- [x] A-010 R3: Focusing an unread Tab on the active host clears its unread pip without modifying its execution badge or PR chip; background host selection never clears unread on non-active hosts
- [x] A-011 R6: Dragging or dropping a Tab payload across hosts shows `"Tabs stay on <host>"` and issues zero `POST /api/grid/tabs/{tabId}/move` HTTP requests
- [x] A-012 R6: Drop handling resolves the source Tab's current Page from live host state (rejecting no-op same-Page drops and stale/invalid IDs) and never exposes internal `pane_<ULID>` IDs in DOM or drag payloads

### Scenario Coverage

- [x] A-013 R1: Unit and Playwright tests exercise host switching across `aws-01`, `MacBook`, and an offline/unavailable host, confirming layout preservation and non-redirection
- [x] A-014 R4: Unit and Playwright tests exercise collapsing and expanding a multi-Tab Page with both `waiting` and `working` children, verifying `waiting` wins while collapsed and rollup disappears when expanded
- [x] A-015 R6: Playwright E2E exercises both actual sidebar row drag-and-drop AND synthetic `application/x-grid-tab+json` header payload drops onto an existing Page and onto `+` (new Page), verifying preserved `tab_<12>` ID and Operator headset
- [x] A-016 R7: Desktop (1280×800) and mobile (375×812) Playwright tests verify live footer updates and zero horizontal overflow on mobile

### Edge Cases & Error Handling

- [x] A-017 R5: Inline rename disables `draggable` on the row, commits on Enter/blur, and cancels cleanly on Escape without triggering navigation or drag
- [x] A-018 R5: Closing an active-work terminal Tab or Page from the sidebar triggers the common shell active-work Cancel/Terminate confirmation (Cancel preserves the live Tab, Terminate closes it)
- [x] A-019 R6: Malformed `application/x-grid-tab+json` payloads, `pane_<ULID>` IDs, or drops onto an unavailable host are safely rejected without throwing or mutating state

### Code Quality

- [x] A-020 Pattern consistency: New code follows existing frontend TypeScript/React conventions (`if` narrowing over `as` casts, colocated `.test.ts(x)`, Tailwind theme tokens with zero hardcoded hex, keyboard-first accessibility)
- [x] A-021 No unnecessary duplication: Existing `StatusDot`, `CliIcon`, `pr-status-model.ts`, `tab-unread.ts`, `Shell`, `useSidebarResize`, and `GridV2WorkspaceProvider` primitives are reused directly
- [x] A-022 Comment and test hygiene: Every new Playwright `test()` carries JSDoc **Proves:** and **Steps:** intent comments; code comments explain invariants/constraints without narration or change-ID provenance; zero polling `setInterval` loops added

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/frontend/src/components/grid/v2/grid-v2-sidebar.tsx:182` (`GridV2SidebarProps.onSidebarResizeStart`) — pre-existing optional prop with zero callers now that `<Shell>` mounts `sidebarResizeHandle` via `useSidebarResize()`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Use `application/x-grid-tab+json` with `{ host_id, tab_id }` as the shared Tab drag payload across `SHL-200` and `SHL-199`, paired with an in-window `dragover` preview descriptor so hover refusal works despite Chromium's `dragover` `getData()` restriction. | Mandated by both issue briefs; `drop` always parses `dataTransfer.getData("application/x-grid-tab+json")` first so external/synthetic header payloads work identically. | S:95 R:90 A:95 D:95 |
| 2 | Confident | Read optional terminal PR chip fields (`pr_number`, `pr_url`, `pr_state`, `pr_checks`, `pr_review`, `pr_draft`) and `git_branch` from `ReconciledTerminalV2.labels` (with optional `PlanContext` `plan_issue` fallback) instead of altering Go `gridv2.ReconciledTerminal`. | Keeps frozen API v2 Go structs and shared fixtures untouched and avoids conflict with sibling `SHL-199`. | S:75 R:85 A:80 D:75 |
| 3 | Certain | Mount `GridV2Footer` in `<Shell statusBarChildren>` on desktop and render a compact single-row mobile footer inside `GridV2ShellEntry` below `<Shell>`'s stage (or in a non-overflowing mobile footer slot) at `< 640px` without interfering with `bottomBarChildren` (reserved for `SHL-199`'s `<ComposeStrip>`). | Preserves clean `<Shell>` separation on desktop and ensures 375×812 mobile views show live footer updates cleanly without colliding with `SHL-199`'s compose strip. | S:75 R:85 A:85 D:80 |

3 assumptions (2 certain, 1 confident, 0 tentative).
