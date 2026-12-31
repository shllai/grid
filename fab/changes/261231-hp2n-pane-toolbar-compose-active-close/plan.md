# Plan: Pane Tab Bar, Shared Tab Toolbar, Page Compose Targeting and Active-Work Close

**Change**: 261231-hp2n-pane-toolbar-compose-active-close
**Intake**: `intake.md`

## Requirements

### Grid Shell: Adaptive Pane Header & Tab Toolbar

#### R1: Solo vs Multi-Tab Adaptive Pane Header
Each Pane on a Page MUST derive its header state independently from `pane.tab_ids.length`. When `pane.tab_ids.length === 1`, the Pane Tab Bar SHALL be hidden and the single Tab Toolbar SHALL display a continuous draggable grip (`⋮⋮`), kind glyph, Tab title, Operator indicator when applicable, kind-projected controls, and shell-owned common actions. When `pane.tab_ids.length >= 2`, Row 1 SHALL render the Pane Tab Bar (draggable titled pills with kind glyph, title, Operator/unread cue, inline `×` close button, and trailing Pane `+`) and Row 2 SHALL render the shared Tab Toolbar at the same height without repeating the active Tab's title (showing terminal `cwd` + Operator badge for terminals, giving full space to the Plan bar for plans, showing the URL bar for webviews, and showing section controls for settings). Internal `pane_<ULID>` IDs SHALL never appear in the DOM or public callbacks.

- **GIVEN** a Page with a Pane containing 1 Tab (`pane.tab_ids.length === 1`)
- **WHEN** the Pane renders
- **THEN** no Pane Tab Bar element is mounted
- **AND** the Tab Toolbar displays the draggable grip (`⋮⋮`), kind glyph, Tab title, Operator indicator (if bound), kind controls, and shell-owned common actions
- **GIVEN** a second Tab is added to that Pane (`pane.tab_ids.length === 2`)
- **WHEN** the Pane re-renders
- **THEN** the Pane Tab Bar appears above the Tab Toolbar with draggable titled pills and a trailing `+` button
- **AND** the Tab Toolbar below does NOT repeat the active Tab's title, showing `cwd` for a terminal or full-width Plan bar for a plan

#### R2: Kind-Projected Controls & Removal of Terminal-Only Utility Bar
Tab kinds SHALL project their controls into the shell-owned Tab Toolbar, and Tab view bodies (`grid-v2-tab-view.tsx`) SHALL NOT render duplicated inner title bars or a separate terminal-only utility bar (`grid-terminal-utility-bar`). For `terminal` Tabs, the Tab Toolbar SHALL host context usage (`<TtyUsagePopover>` fed from parsed JSON or pipe-delimited `agent.context_usage`), Find (`Find in terminal` opening `<GridTerminal>`'s `FindBar`), and Export (`.txt` and `.md` transcript export wired to `<GridTerminal>`). For `webview` Tabs, the toolbar SHALL host the URL form; for `plan` Tabs, the `DAG | List` toggle and project metadata; for `settings` Tabs, the section switcher.

- **GIVEN** a live terminal Tab with reconciled `agent.context_usage`
- **WHEN** the Pane renders
- **THEN** the Tab Toolbar renders `<TtyUsagePopover>`, Find, and Export controls directly inside the toolbar
- **AND** zero `grid-terminal-utility-bar` or inner duplicate title bar elements exist inside the Tab body
- **WHEN** the user activates Find (toolbar button or `⌘F`)
- **THEN** `<GridTerminal>` opens its `FindBar` for that terminal Tab
- **WHEN** the user activates Export (`.txt` or `.md`)
- **THEN** `<GridTerminal>` exports the transcript via `exportGridTranscript` without requiring Find to be open first

#### R3: Shell-Owned Common Actions & Copy Tab ID / Copy Link Contract
The shell SHALL own Copy Tab ID, Copy Link, Split Right, Split Below, Maximize/Restore, Overflow (`…`), and Close (`×`) on every Tab Toolbar, folding secondary controls cleanly into Overflow on narrow Panes without wrapping or clipping. **Copy Tab ID** MUST copy the bare validated public ID (e.g. `tab_7kf3m9x2qp4d`). **Copy Link** MUST copy only the server-formatted `tab.canonical_url` validated against SHL-198's `parseCanonicalTabUrl` (`https://<fqdn>[:port]/tab_<12>`, default `:443` omitted) and MUST NEVER substitute a local alias, short hostname, IP literal, `window.location.origin`, `grid://` launch scheme, or extra path prefix. When no canonical HTTPS origin is registered on the host, Copy Tab ID SHALL remain available and Copy Link SHALL be marked unavailable with an explicit explanation. Both actions MUST remain unchanged after a same-host move.

- **GIVEN** a Tab on a host with a registered HTTPS FQDN origin (`https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d`)
- **WHEN** the user clicks Copy Tab ID and then Copy Link
- **THEN** Copy Tab ID writes `tab_7kf3m9x2qp4d` and Copy Link writes `https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d`
- **WHEN** the Tab is moved to another Page on the same host
- **THEN** Copy Tab ID and Copy Link still copy `tab_7kf3m9x2qp4d` and `https://hk-aws-01.bat-ordinal.ts.net/tab_7kf3m9x2qp4d`
- **GIVEN** a Tab on a host with no registered HTTPS FQDN origin (e.g., `MacBook` at `http://127.0.0.1:6133`)
- **WHEN** the user inspects the Tab Toolbar and Overflow menu
- **THEN** Copy Tab ID copies `tab_<12>` normally
- **AND** Copy Link is disabled/unavailable and displays the explanation (`NO_CANONICAL_ORIGIN_REASON`)

### Grid Shell: Shared Drag Payload & Tab Creation Targeting

#### R4: Shared Drag-and-Drop Payload (`application/x-grid-tab+json`) and Both Drag Sources
The frontend SHALL define a shared pure drag payload helper (`app/frontend/src/lib/grid-v2-tab-drag.ts`) using MIME `application/x-grid-tab+json` with JSON `{ host_id, tab_id }` (both strictly validated as `host_<12>` and `tab_<12>`). Both the solo Tab Toolbar grip/title caption and every multi-Tab Pane Tab Bar pill SHALL act as native drag sources emitting this payload (with `pinDragImage` and `TileDragContext` `"move"` posture; pill `×` buttons MUST NOT initiate a drag). Any drop handler consuming this payload SHALL resolve the Tab's current Page from live workspace state and validate `payload.host_id === workspace.host_id` before issuing a move, refusing cross-host drops with a clear host-boundary hint.

- **GIVEN** a solo Pane and a multi-Tab Pane on host `host_y8m4k2qx7n3p`
- **WHEN** a drag starts from the solo toolbar grip OR from a multi-Tab Pane pill
- **THEN** `dataTransfer` carries `application/x-grid-tab+json` equal to `{"host_id":"host_y8m4k2qx7n3p","tab_id":"tab_..."}` and `text/plain` equal to `tab_...`
- **GIVEN** a drop event carrying `application/x-grid-tab+json` with `host_id` from a different host
- **WHEN** the stage drop handler validates the payload against live workspace state
- **THEN** no move API call is sent and a host-boundary refusal message is surfaced

#### R5: `⌘T` and Pane `+` Focused-Pane Creation & Command Palette Actions
`⌘T` (`create-window`) SHALL create a new Tab in the selected Page's focused Pane, falling back to the top-left Pane when focus is unset (`createFocusedTab`), or creating a solo Page if the host has no Pages. Clicking Pane `+` (or Overflow `New Tab`) SHALL target that Pane (focused Pane with top-left fallback when unanchored) and allow choosing a Tab kind (`Terminal`, `Webview`, `Plan`, `Settings`). All primary Tab Toolbar actions (`New Tab`, `Split Right`, `Split Below`, `Maximize / Restore Pane`, `Copy Tab ID`, `Copy Link`, `Find in Terminal`, `Export Terminal`, `Close Tab`, `Focus Next/Prev Pane`) SHALL be registered in the Command Palette (`Cmd+K`) per Constitution Principle V.

- **GIVEN** a Page split into Left (top-left) and Right Panes, with the Right Pane focused
- **WHEN** the user presses `⌘T`
- **THEN** a new Terminal Tab is created in the Right (focused) Pane via `placement.mode = "focused"`
- **GIVEN** a Page whose focused Tab is unset
- **WHEN** the user presses `⌘T`
- **THEN** the new Tab falls back to the top-left Pane
- **WHEN** the user opens the Command Palette (`Cmd+K`) on a Grid Page
- **THEN** the v2 Tab Toolbar actions are discoverable and executable via keyboard

### Grid Shell: Unified Active-Work Close Confirmation

#### R6: Unified Active-Work Close Modal (Cancel or Terminate Only)
Every UI close entry point — solo toolbar `×`, multi-Tab pill `×`, Overflow menu `Close Tab`, `⌘W` keyboard shortcut, Command Palette `Close Tab`, and sidebar Tab/Page close controls — SHALL route through `GridV2WorkspaceContext.closeTab` / `closePage` and display the same modal `<GridV2CloseConfirmDialog>` (built on `<Dialog>`) whenever active terminal work is present. The dialog SHALL identify the affected session(s) (Tab/Page title, `tab_<12>`, host name, and Operator role warning when applicable) and offer **Cancel** or **Terminate** ONLY (no detach option). Non-active-work Tabs (idle terminals, webviews, plans, settings) SHALL close immediately without prompting.

- **GIVEN** a terminal Tab with `active_work: true`
- **WHEN** the user initiates close via toolbar `×`, pill `×`, Overflow `Close Tab`, `⌘W`, or sidebar close
- **THEN** the same modal `<GridV2CloseConfirmDialog>` opens identifying the session and offering only `Cancel` and `Terminate`
- **WHEN** the user clicks `Cancel` (or presses `Escape`)
- **THEN** the dialog closes and the terminal Tab remains open and live
- **WHEN** the user clicks `Terminate`
- **THEN** `closeTab(..., { confirmActiveWork: true })` runs and removes the Tab
- **GIVEN** a Plan Tab (or idle terminal with `active_work: false`)
- **WHEN** the user initiates close
- **THEN** it closes immediately without opening the confirmation dialog

### Grid Shell: Page-Level Docked ComposeStrip & Pre-Send Revalidation

#### R7: Single Page-Level Docked ComposeStrip with Visible-Terminal Target Picker
The Page shell SHALL mount at most one `ComposeStrip` docked at the bottom of the Page below `GridV2Stage` (never per-Pane or inside a terminal tile). It SHALL render a target picker listing every currently visible terminal Tab on the selected Page, defaulting to the last focused visible terminal Tab. When a sibling Plan, Webview, or Settings Tab gains focus while at least one terminal Tab remains visible on the Page, the strip SHALL stay mounted at a stable height without unmounting or triggering a PTY resize. The strip SHALL hide (`return null`) ONLY when zero terminal Tabs are visible on the Page. Drafts and sent-history SHALL stay scoped per host and target (`grid-v2:${hostId}:${tabId}`).

- **GIVEN** a Page with a visible terminal Tab in Pane A and a visible Plan (or Webview) Tab in Pane B
- **WHEN** focus moves from Pane A (terminal) to Pane B (Plan/Webview)
- **THEN** the Page-level `ComposeStrip` remains mounted with the exact same height and keeps Pane A's terminal selected as its target
- **GIVEN** a Page with two visible terminal Tabs (`Review` and `Tests`)
- **WHEN** the user selects `Tests` in the target picker chip
- **THEN** the target chip switches to `Tests`, swaps to `Tests`'s independent draft, and sends to `Tests`
- **GIVEN** a Page where zero terminal Tabs are visible (e.g., only Plan/Webview/Settings visible)
- **WHEN** the Page renders
- **THEN** the Page-level `ComposeStrip` is hidden (not mounted)

#### R8: Pre-Send Target Revalidation & Dual Delivery
Before sending any input (`submit`, `insert`, or `enter`) from the Page-level `ComposeStrip`, the controller MUST revalidate the target against live `GridV2WorkspaceContext` state: (1) active host matches `targetHostId`, (2) selected Page matches `targetPageId`, (3) `targetTabId` exists on that Page with `kind === "terminal"`, (4) `targetTabId` is currently in `selection.visible_tab_ids`, and (5) `reconciledTabs[targetTabId]?.terminal?.state === "live"`. If revalidation fails (moved, hidden, closed, exited, or host switched), delivery MUST be aborted before sending bytes, the unsent draft MUST be preserved in the textarea, and an error toast MUST explain why it was not sent. Valid sends SHALL deliver via the live HMXP owner stream handle when mounted, falling back to `POST /api/grid/terminals/send` (`sendGridV2Terminal`) when no WS mux handle is attached.

- **GIVEN** a Page-level `ComposeStrip` targeting a visible terminal `tab_A` with a typed draft
- **WHEN** `tab_A` is closed, moved to another Page, hidden behind another Tab in its Pane, or switched away from before send completes
- **THEN** pre-send revalidation rejects the send, zero bytes/API send requests reach `tab_A`, the user's draft is preserved, and an error toast is displayed

### Specifications & Verification

#### R9: Specification Updates & End-to-End Verification
`docs/specs/surface-layout.md` and `docs/specs/compose.md` SHALL be updated to reflect the `application/x-grid-tab+json` drag payload, Copy Tab ID / Copy Link unavailable-origin behavior, unified Cancel/Terminate active-work confirmation, and Page-level ComposeStrip target picker + pre-send revalidation. Verification SHALL include Vitest unit tests, desktop (1280×800) and mobile (375×812) Playwright E2E specs (with JSDoc `Proves:` and `Steps:` intent comments per Constitution § Test Intent Comments), and a `just demo` web recording covering solo and multi-Tab headers, both drag sources, split focus, stable compose height, target picker changes, Copy Tab ID/Link, and Cancel/Terminate close.

- **GIVEN** the completed SHL-199 implementation
- **WHEN** Vitest frontend tests, desktop+mobile Playwright E2E tests, and `just demo` run on the isolated rig
- **THEN** all checks pass cleanly and the demo produces desktop and mobile `.webm` recordings in `.demo/`

### Non-Goals

- Multi-host sidebar tree, sidebar Page/`+` drop targets, and footer status bar — owned by sibling `SHL-200`.
- Plan Operator role assignment UI — owned by `SHL-192` (SHL-199 only displays the read-only Operator indicator when already bound).
- Canonical `/tab_<12>` link routing and browser handoff — owned by `SHL-187`.
- The mock's "Tabs per pane" toggle — demo-only control, excluded from production UI.

### Design Decisions

#### Shared `application/x-grid-tab+json` Drag Payload Contract
**Decision**: Define `GRID_V2_TAB_DRAG_MIME = "application/x-grid-tab+json"` carrying `{ host_id, tab_id }` in `app/frontend/src/lib/grid-v2-tab-drag.ts`, resolving the Tab's current Page from live workspace state on drop rather than embedding `page_id` in the payload.
**Why**: Existing drag MIME types (`application/x-window-drag`, `application/x-grid-page-reorder`) lack v2 host + Tab identity. Omitting `page_id` prevents stale-source bugs if layout changes mid-drag and lets `SHL-199` and `SHL-200` build and test independently against one contract.
**Rejected**: Reusing `application/x-window-drag` or storing `source_page_id` in the payload — mixes legacy tmux window semantics with v2 Tabs and risks stale page references.
*Introduced by*: 261231-hp2n-pane-toolbar-compose-active-close

#### Imperative Export Handle & Per-Tab HMXP Registry for v2 Terminal Chrome
**Decision**: Expose an optional `onExportHandle` callback prop on `<GridTerminal>` and maintain a per-Tab HMXP stream registry (`grid-v2-terminal-registry.ts`) populated via a delegating `GridTerminalMux` Proxy in `GridV2TabView`, with `sendGridV2Terminal` fallback when no WS stream is mounted.
**Why**: Lets the shell-owned Tab Toolbar trigger transcript export directly and lets the single Page-level `ComposeStrip` write to any selected visible terminal Tab without opening duplicate observer streams (which would lose owner status) or duplicating scrollback fetching.
**Rejected**: Keeping export hidden inside `FindBar` or opening a second `mux.subscribe(...)` call from `ComposeStrip`.
*Introduced by*: 261231-hp2n-pane-toolbar-compose-active-close

### Deprecated Requirements

#### Terminal-Only Utility Bar (`grid-terminal-utility-bar`) and Duplicated Inner Tab Headers
**Reason**: Inner title rows and per-terminal utility bars waste vertical lines in split layouts and duplicate the shell-owned Tab Toolbar.
**Migration**: Terminal usage (`<TtyUsagePopover>`), Find, and Export project directly into `GridV2TabToolbar`, and `GridV2TabView` renders only Tab content below the toolbar.

#### Inline Close Confirmation Banner in `GridV2ShellEntry`
**Reason**: Placeholder inline amber banner lacked modal focus trapping, desktop native-guest occlusion (`useOccludes("modal", true)`), and full session/Operator identification.
**Migration**: Replaced by `<GridV2CloseConfirmDialog>` built on the shared `<Dialog>` primitive.

## Tasks

### Phase 1: Setup & Shared Primitives

- [x] T001 Create `app/frontend/src/lib/grid-v2-tab-drag.ts` defining `GRID_V2_TAB_DRAG_MIME = "application/x-grid-tab+json"`, `{ host_id, tab_id }` validation/serialization helpers, and `resolveGridV2TabDragMove` live-Page & source-host validation, with colocated unit tests in `app/frontend/src/lib/grid-v2-tab-drag.test.ts` <!-- R4 -->
- [x] T002 [P] Update `app/frontend/src/lib/grid-v2-view-adapters.ts` (`gridV2TabToWindowInfo`) to parse JSON and 15-field pipe-delimited `reconciled.terminal.agent.context_usage` into `PaneContextUsage`, and extend `app/frontend/src/lib/grid-v2-view-adapters.test.ts` <!-- R2 -->
- [x] T003 [P] Add an optional `onExportHandle?: (handle: { exportTranscript: (format: "txt" | "md") => Promise<void> } | null) => void` prop to `app/frontend/src/components/grid-terminal/grid-terminal.tsx` (calling the existing `handleExport`) and create `app/frontend/src/components/grid/v2/grid-v2-terminal-registry.ts` for per-Tab live HMXP owner stream registration (`${hostKey}:${tabId}`) with unit test coverage <!-- R2 -->
- [x] T004 [P] Extend `app/frontend/src/contexts/grid-v2-workspace-context.tsx` with a live snapshot getter (`getLiveSnapshot()`) for atomic pre-send compose revalidation, enrich `PendingCloseConfirmation` with host/Tab/Operator session metadata, and update `app/frontend/src/test-utils/grid-v2-mock-server.ts` to handle `POST /api/grid/terminals/send` (recording delivered sends for tests) and include sample `context_usage` on mock terminal fixtures <!-- R6 -->

### Phase 2: Core Implementation

- [x] T005 Create `app/frontend/src/components/grid/v2/grid-v2-pane-tab-bar.tsx` implementing the multi-Tab Pane Tab Bar (`pane.tab_ids.length >= 2`) with draggable titled pills (`application/x-grid-tab+json`, `pinDragImage`, Operator/unread cues, non-draggable inline `×` close button) and trailing Pane `+` button with Tab-kind chooser popover (`Terminal`, `Webview`, `Plan`, `Settings`) <!-- R1 -->
- [x] T006 Create `app/frontend/src/components/grid/v2/grid-v2-tab-toolbar.tsx` implementing the shared shell-owned Tab Toolbar for both solo (`pane.tab_ids.length === 1`: continuous draggable grip `⋮⋮` + glyph + title + Operator badge) and multi-Tab (`pane.tab_ids.length >= 2`: zero repeated title — terminal `cwd`, full-width Plan bar, Webview URL input, Settings section chips), projecting terminal usage (`<TtyUsagePopover>`), Find, and Export, plus shell-owned Copy Tab ID, Copy Link (server-formatted `canonical_url` with explicit unavailable explanation when origin absent), Split Right, Split Below, Maximize/Restore, Overflow (`…` with Rename, Move to Page, Copy Tab ID/Link, folded narrow-pane actions, Close — no role assignment), and Close (`×`) <!-- R3 -->
- [x] T007 Update `app/frontend/src/components/grid/v2/grid-v2-tab-view.tsx` to remove duplicated inner title headers and any terminal-only utility bar, wire controlled `findOpen`/`onFindOpenChange` + `onExportHandle` + delegating `GridTerminalMux` Proxy into `grid-v2-terminal-registry.ts`, and preserve SHL-183 flex-col / `min-h-0` / `my-auto` webview onboarding geometry <!-- R2 -->
- [x] T008 Update `app/frontend/src/components/grid/v2/grid-v2-stage.tsx` to render `GridV2PaneTabBar` (only when `pane.tab_ids.length >= 2`) + `GridV2TabToolbar` + `GridV2TabView`, measure per-Pane width via `ResizeObserver` for responsive toolbar folding, drive `TileDragContext` (`"move"` / `"resize"` / `"idle"`), and handle stage drops of `application/x-grid-tab+json` via `resolveGridV2TabDragMove` + `resolvePageDropTarget` <!-- R4 -->
- [x] T009 [P] Create `app/frontend/src/components/grid/v2/grid-v2-close-confirm-dialog.tsx` built on `<Dialog>` identifying the active-work session(s) (Tab/Page title, `tab_<12>`, host name, Operator warning when applicable) with `Cancel` and `Terminate` actions only, replacing the inline amber banner <!-- R6 -->
- [x] T010 Extend `app/frontend/src/components/compose-strip.tsx` with an optional `targetPicker?: ReactNode` slot and create `app/frontend/src/components/grid/v2/grid-v2-page-compose.tsx` implementing the single Page-level docked `ComposeStrip` with visible-terminal target picker, last-focused visible terminal default, stable mount across Plan/Webview/Settings focus, auto-hide only at 0 visible terminals, per-host/per-Tab draft scoping, live pre-send revalidation, and HMXP stream + `sendGridV2Terminal` dual delivery <!-- R7 -->

### Phase 3: Integration, Keyboard/Palette & Unit Tests

- [x] T011 Update `app/frontend/src/components/grid/v2/grid-v2-entry.tsx` to mount `<GridV2CloseConfirmDialog>` and `<GridV2PageCompose>`, remove the placeholder top header / inline close banner, wire `⌘T` (focused Pane with top-left fallback), `⌘W` (unified close confirmation), `⌘F` / `TERMINAL_FIND_OPEN_EVENT` (focused terminal Find), `Escape` (restore maximized Pane), and register Grid v2 Tab Toolbar & Pane actions in `PaletteActionsContext`, plus support mobile single-Pane rendering cleanly <!-- R5 -->
- [x] T012 Write comprehensive Vitest unit/component tests: `app/frontend/src/components/grid/v2/grid-v2-pane-header.test.tsx`, `app/frontend/src/components/grid/v2/grid-v2-close-confirm-dialog.test.tsx`, `app/frontend/src/components/grid/v2/grid-v2-page-compose.test.tsx`, and update `app/frontend/src/components/grid/v2/grid-v2-entry.test.tsx` covering solo/multi-Tab headers, usage/Find/Export projection, Copy Tab ID & Copy Link (registered origin, missing origin, post-move invariance), solo grip & pill drag payloads, cross-host drop refusal, `⌘T`/Pane `+` targeting, unified Cancel/Terminate close from every entry point, and ComposeStrip target picker + stable mount + pre-send revalidation <!-- R8 -->

### Phase 4: Specs, E2E & Demo Verification

- [x] T013 [P] Update `docs/specs/surface-layout.md` and `docs/specs/compose.md` with the `application/x-grid-tab+json` drag payload, Copy Tab ID / Copy Link unavailable-origin behavior, unified Cancel/Terminate confirmation, and Page-level ComposeStrip target picker + pre-send revalidation contract <!-- R9 -->
- [x] T014 Add desktop (1280×800) and mobile (375×812) Playwright E2E coverage in `app/frontend/tests/e2e/grid-v2-pane-shell.spec.ts` (and keep `app/frontend/tests/e2e/grid-v2-pages.spec.ts` green) with JSDoc `Proves:` + `Steps:` intent comments, plus add `app/frontend/tests/demo/grid-v2-pane-shell.demo.ts` and verify via `just test-frontend`, `just test-e2e`, and `just demo grid-v2-pane-shell` <!-- R9 -->

## Execution Order

- T001, T002, T003, T004 can run in parallel and unblock Phase 2.
- T005 (`grid-v2-pane-tab-bar.tsx`) and T006 (`grid-v2-tab-toolbar.tsx`) depend on T001–T003; T007 (`grid-v2-tab-view.tsx`) depends on T003; T008 (`grid-v2-stage.tsx`) integrates T005–T007.
- T009 (`grid-v2-close-confirm-dialog.tsx`) depends on T004; T010 (`grid-v2-page-compose.tsx`) depends on T003 and T004.
- T011 (`grid-v2-entry.tsx`) integrates T008, T009, and T010, followed by T012 (unit tests) and T013–T014 (specs, Playwright E2E, `just demo`).

## Acceptance

### Functional Completeness

- [x] A-001 R1: Solo Pane (`pane.tab_ids.length === 1`) hides the Pane Tab Bar and shows a draggable grip (`⋮⋮`), glyph, title, Operator badge (when bound), kind controls, and shell common actions on one Tab Toolbar row
- [x] A-002 R1: Multi-Tab Pane (`pane.tab_ids.length >= 2`) shows draggable titled pills with inline `×` and trailing Pane `+` above a same-height Tab Toolbar that never repeats the active Tab's title (showing terminal `cwd`, full-width Plan bar, Webview URL, or Settings sections)
- [x] A-003 R2: Terminal usage (`<TtyUsagePopover>` with JSON and pipe `context_usage` parsing), Find, and Export (`.txt`/`.md`) project into the Tab Toolbar and work directly without a separate `grid-terminal-utility-bar` or inner duplicate Tab headers
- [x] A-004 R3: Shell owns Copy Tab ID, Copy Link, Split Right, Split Below, Maximize/Restore, Overflow (`…`), and Close (`×`) on every Tab Toolbar, with Copy Tab ID copying bare `tab_<12>` and Copy Link copying only validated server-formatted `https://<fqdn>[:port]/tab_<12>` (never local alias, short host, `grid://`, or extra prefix)
- [x] A-005 R4: Both the solo toolbar grip and multi-Tab Pane pills emit `application/x-grid-tab+json` with `{ host_id, tab_id }`, and drops resolve the current Page from live state and validate `host_id` before moving
- [x] A-006 R5: `⌘T` and Pane `+` target the focused Pane (falling back to top-left), and v2 Tab Toolbar actions are registered in the Command Palette (`Cmd+K`)
- [x] A-007 R6: Every UI close entry point (toolbar `×`, pill `×`, Overflow `Close Tab`, `⌘W`, Command Palette, sidebar close) shares `<GridV2CloseConfirmDialog>` for active-work terminals, identifying the session and offering `Cancel` or `Terminate` only
- [x] A-008 R7: Exactly one Page-level `ComposeStrip` mounts below `GridV2Stage` with a visible-terminal target picker defaulting to the last focused visible terminal, stays mounted at stable height when a Plan/Webview/Settings Pane gains focus, hides only when 0 terminals are visible, and scopes drafts per host and target
- [x] A-009 R8: Pre-send revalidation rejects sends to moved, hidden, closed, exited, or other-host targets without transmitting bytes, preserves the draft, and surfaces an error toast

### Behavioral Correctness

- [x] A-010 R3: Copy Tab ID and Copy Link return identical `tab_<12>` and `https://<fqdn>[:port]/tab_<12>` values before and after a same-host Page move
- [x] A-011 R3: On a host without a registered HTTPS FQDN origin, Copy Tab ID works while Copy Link is disabled/unavailable and explains why (`NO_CANONICAL_ORIGIN_REASON`)
- [x] A-012 R1: Zero internal `pane_<ULID>` IDs appear anywhere in the DOM, drag payloads, or public callbacks, and no demo-only "Tabs per pane" switch or `SHL-192` role-assignment control is added

### Removal Verification

- [x] A-013 R2: Duplicated inner Tab headers in `grid-v2-tab-view.tsx`, placeholder inline close banner in `grid-v2-entry.tsx`, and any `grid-terminal-utility-bar` are absent from the v2 shell

### Scenario Coverage

- [x] A-014 R9: Vitest unit tests cover solo/multi-Tab headers, kind projection (usage/Find/Export), Copy Tab ID/Link (with/without origin & post-move), both drag sources & cross-host refusal, `⌘T`/Pane `+`, unified Cancel/Terminate close, and ComposeStrip target picker + pre-send revalidation
- [x] A-015 R9: Desktop (1280×800) and mobile (375×812) Playwright E2E tests pass (including JSDoc `Proves:`/`Steps:` intent comments), `just demo grid-v2-pane-shell` succeeds on both viewports, and `docs/specs/surface-layout.md` + `docs/specs/compose.md` are updated

### Edge Cases & Error Handling

- [x] A-016 R4: Cross-host drop with `application/x-grid-tab+json` is refused without mutating state, and dragging a pill's `×` close button does not initiate a drag
- [x] A-017 R7: Closing or moving the currently targeted terminal in `ComposeStrip` falls back to another visible terminal or hides the strip when none remain, without crashing or sending to a stale target
- [x] A-018 R6: Canceling active-work close leaves the terminal live and untouched; closing a Plan Tab removes only the view without prompting or clearing the binding

### Code Quality

- [x] A-019 Pattern consistency: New v2 components reuse existing primitives (`Dialog`, `TtyUsagePopover`, `FindBar`, `ComposeStrip`, `pinDragImage`, `copyToClipboard`, `useOccludes`, `TileDragContext`) and follow TypeScript type-narrowing conventions (no unnecessary `as` casts)
- [x] A-020 No unnecessary duplication: Shared drag payload logic lives in one pure module (`grid-v2-tab-drag.ts`) and Tab address validation delegates exclusively to `gridV2TabAddressView` / `parseCanonicalTabUrl`
- [x] A-021 Frontend typecheck and tests pass cleanly via `just test-frontend` and targeted `just test-e2e` without modifying production code to accommodate test fixtures

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/frontend/src/components/minimal-terminal.tsx:311` (`TtyOverflowMenu`) — now unused in production after terminal Find and Export projected directly into `GridV2TabToolbar` and the terminal-only utility bar was retired (referenced only by unit tests in `minimal-terminal.test.tsx` and `menu-occludes.test.tsx`).

## Deferred Findings

- should-fix — `app/frontend/src/components/grid/v2/grid-v2-tab-toolbar.tsx:100-750` — Split the ~650-line `GridV2TabToolbar` function into focused local subcomponents (Overflow menu popover, Rename dialog) per `fab/project/code-quality.md`.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Use `application/x-grid-tab+json` with `{ host_id, tab_id }` in `app/frontend/src/lib/grid-v2-tab-drag.ts` | Explicitly required by SHL-199 brief for independent SHL-199 / SHL-200 interop; resolves current Page from live state. | S:95 R:85 A:95 D:95 |
| 2 | Certain | Consume server-formatted `tab.canonical_url` via `gridV2TabAddressView` / `parseCanonicalTabUrl` for Copy Link and bare `tab_<12>` for Copy Tab ID | Explicitly required by SHL-199 and `docs/specs/grid-pages/api-v2.md` (SHL-198 formatter). | S:95 R:90 A:95 D:95 |
| 3 | Certain | Exclude `SHL-200` (sidebar/drop targets/footer), `SHL-192` (Operator role assignment), `SHL-187` (canonical link routing), and demo-only "Tabs per pane" toggle | Explicit scope boundaries in the SHL-199 brief. | S:95 R:90 A:95 D:95 |
| 4 | Certain | Build `<GridV2CloseConfirmDialog>` on existing `<Dialog>` primitive (`dialog.tsx`) with `Cancel` and `Terminate` only | Reuses `useFocusTrap` and `useOccludes("modal", true)` and enforces the unified Cancel/Terminate contract across all close entry points. | S:90 R:85 A:90 D:90 |
| 5 | Certain | Expose optional `onExportHandle` callback prop on `<GridTerminal>` to invoke `handleExport("txt" / "md")` from `GridV2TabToolbar` | Reuses `ScrollbackManager.loadAllForInspection` + `exportGridTranscript` directly without duplicating scrollback logic or keeping a terminal-only utility bar. | S:75 R:85 A:85 D:75 |
| 6 | Confident | Pane `+` opens a Tab-kind chooser popover (`Terminal`, `Webview`, `Plan`, `Settings`) targeting that Pane, while `⌘T` immediately creates a Terminal Tab in the focused Pane (top-left fallback) | Mirrors `mock.html` `tabChoices` on `+` while keeping `⌘T` instant; both satisfy focused-Pane targeting with top-left fallback. | S:70 R:85 A:80 D:65 |
| 7 | Confident | Add optional `targetPicker?: ReactNode` prop to `ComposeStrip` and deliver via `grid-v2-terminal-registry.ts` HMXP handle with `sendGridV2Terminal` fallback after live pre-send revalidation | Preserves existing `ComposeStrip` input contract and unit tests while enabling full E2E and `just demo` verification on `/__grid-v2` as well as live `gmuxd` terminals. | S:75 R:80 A:85 D:75 |
| 8 | Confident | Measure per-Pane width via `ResizeObserver` (`tileWidth`) to fold secondary toolbar actions into Overflow (`…`) cleanly on narrow splits and render focused Pane cleanly on mobile viewports | Prevents clipping/wrapping across split Panes and 375px mobile screens while keeping every action accessible. | S:70 R:80 A:80 D:70 |

8 assumptions (5 certain, 3 confident, 0 tentative).
