# Plan: First-Class Plan and Settings Tabs

**Change**: 261231-niwh-plan-settings-tabs
**Intake**: `intake.md`

## Requirements

### Grid Pages UI: First-Class `kind: plan` Tab

#### R1: Interactive Plan DAG and List Tab Rendering
`GridV2TabView` SHALL render a reusable, interactive Plan surface (`GridV2PlanTabView`) for every `kind: "plan"` Tab inside any Pane (solo, split side-by-side such as `[Plan Tab | Terminal Tab]`, or stacked in a multi-Tab Pane Tab Bar) without duplicating `<Shell>`, `<GridV2Sidebar>`, or an inner page header. It SHALL resolve both qualified `<org_slug>:<project_slug>` and bare `<project_slug>` `project_ref` values, support both `dag` (`DagCanvas` + `IssueInspector` + `ArtifactPreviewModal`) and `list` (grouped/filterable issue list + `IssueInspector`) modes, and keep `GridV2PageCompose` hidden when zero terminal Tabs are visible on the Page.

- **GIVEN** a Page split into `[Plan Tab | Terminal Tab]`
- **WHEN** the Page renders in `GridV2Stage`
- **THEN** the Plan Pane renders the interactive DAG (or List) and `IssueInspector` within its flex bounds with zero duplicated sidebar/top-bar chrome
- **AND** `GridV2PageCompose` stays docked targeting the visible terminal Tab, while switching to a Page showing only Plan/Settings Tabs hides `GridV2PageCompose`

#### R2: Read-Many Multi-View and Independent Per-Tab Viewport Persistence
Multiple open `kind: plan` Tabs MAY reference the same `project_ref` simultaneously (split side-by-side, stacked in one Pane, or across Pages). Each Plan Tab SHALL own and persist its own independent `PlanTabViewport` (`mode: "dag" | "list"`, `pan_x`, `pan_y`, `zoom`, `filters`) via `POST /api/grid/tabs/{tabId}/update`. `DagCanvas` SHALL hydrate from a persisted viewport without overwriting it with auto-fit, debounce continuous pan/zoom persistence (~250 ms, flushed on unmount) while committing discrete mode/filter/zoom-step/Fit actions immediately, and keep each Tab's viewport isolated by `tab.id`.

- **GIVEN** two open `kind: plan` Tabs (`Plan A` and `Plan B`) referencing the same `project_ref`
- **WHEN** the user pans/zooms `Plan A`, switches `Plan A` to `list` mode or applies a bucket filter, and leaves `Plan B` in `dag` mode at default zoom/filter
- **THEN** `Plan A` persists its updated `PlanTabViewport` via `POST /api/grid/tabs/{tabId}/update` while `Plan B` retains its own independent `mode`, `pan_x`, `pan_y`, `zoom`, and `filters`
- **AND** switching Pages/Tabs and returning restores each Tab's persisted viewport intact

#### R3: Plan Controls Projected into Shared `GridV2TabToolbar`
`GridV2TabToolbar` SHALL project Plan controls into the shell-owned toolbar row without repeating the active Tab's title in multi-Tab Panes: `DAG | List` segmented mode toggle, progress summary (completed/total issues when loaded), zoom/fit controls (`−`, `<N>%`, `+`, `Fit`) synchronized with `DagCanvas`, a filter popover (`bucket` filter and `Show canceled` toggle persisted in `viewport.filters`), and the Plan Operator pill/menu (Focus, Assign/Takeover via `GridV2OperatorHandoffDialog`, Clear). Secondary controls SHALL fold cleanly into Overflow on narrow splits so the toolbar stays single-row and unclipped on desktop and mobile.

- **GIVEN** a `kind: plan` Tab displayed in a solo Pane or a multi-Tab Pane
- **WHEN** the user interacts with `DAG`/`List`, zoom/fit, filter controls, or the Plan Operator menu in `GridV2TabToolbar`
- **THEN** the Tab body updates immediately and persists the corresponding `PlanTabViewport` or Operator binding without rendering a duplicate inner utility bar

#### R4: Plan Tab Opening, Creation Picker, and Close-Without-Stopping-Plan
Clicking a plan in `GridV2Sidebar` (`PlansSection`) SHALL open a `kind: plan` Tab on the active host Workspace. Creating a `kind: plan` Tab from Pane `+`, Split, or Command Palette without a preselected `project_ref` SHALL open a Plan picker populated from host `plan_bindings` and discovered/linked plans so `POST /api/grid/tabs` never sends an empty `project_ref: ""`. The direct `/plan/$id` route SHALL remain functional. Explicitly closing one or ALL `kind: plan` Tabs SHALL close immediately without an active-work confirmation modal and SHALL leave `workspace.plan_bindings`, `plan_issue_links`, `gridd` scheduler ticks, active workers, and bound Plan Operator terminal Tabs completely intact.

- **GIVEN** a host with an active plan binding, a bound Plan Operator terminal Tab, and one or more open `kind: plan` Tabs for that plan
- **WHEN** the user closes every open `kind: plan` Tab for that `project_ref`
- **THEN** each Plan Tab closes immediately with no active-work confirmation dialog
- **AND** `workspace.plan_bindings`, `plan_issue_links`, the Plan Operator terminal Tab, its `Plan OP` badge, and `gridd` ticks remain active and unaltered

### Grid Pages UI: First-Class `kind: settings` Tab

#### R5: Single Registry-Driven `SettingsSurface` Shared Across Tab and Overlay
Grid SHALL extract the inner registry-driven settings implementation from `SettingsDialogBody` (`useSettingsRegistry`, `SettingsScopeProvider`, `SettingsScopeStrip`, `useSettingsAnchor`, and the 6 real panels: `General`, `Appearance`, `Agents`, `Hosts`, `Shortcuts`, `All`) into one shared `SettingsSurface` component. `GridV2TabView` SHALL render `SettingsSurface` inline inside `kind: settings` Tabs with no `role="dialog"`, no `aria-modal`, no `useFocusTrap`, no `useOccludes("modal")`, and in-Tab address navigation; `SettingsDialog` (`?settings=` overlay) SHALL wrap the exact same `SettingsSurface`, guaranteeing strictly one settings implementation per Constitution IV.

- **GIVEN** a Page split into `[Settings Tab | Terminal Tab]`
- **WHEN** the user interacts with settings rows inside the Settings Tab and then clicks the adjacent Terminal Tab
- **THEN** the Settings Tab renders the real registry-driven Settings controls inline with no modal backdrop or focus trap blocking the Terminal Tab
- **AND** editing a setting reads/writes through the same `useSettingsRegistry` seam used by `?settings=`

#### R6: Settings Section Alignment, Toolbar Projection, and Entry Points
`GridV2TabToolbar` SHALL project the canonical 6 `SETTINGS_TABS` (`general`, `appearance`, `agents`, `hosts`, `shortcuts`, `all`) for `kind: settings` Tabs and suppress duplicate inner tab lists inside `SettingsSurface`. `adaptGridV2SettingsView` SHALL normalize `tab.settings.section` via `parseSettingsAddress` (preserving backward compatibility for legacy `"connections"` and `"remote"` values), default newly created Settings Tabs to `"general"`, and persist section changes via `POST /api/grid/tabs/{tabId}/update`. Inside `GridV2ShellEntry`, clicking Sidebar `Settings`, pressing `⌘,`, choosing Pane `+ → Settings`, or invoking Command Palette `Open Settings Tab` SHALL open or focus a `kind: settings` Tab, while `?settings=` deep links and non-workspace routes continue to open `SettingsDialog`.

- **GIVEN** a user in the Grid Workspace
- **WHEN** the user opens Settings via Sidebar `Settings`, `⌘,`, Pane `+ → Settings`, or Command Palette, and clicks `Appearance` or `Hosts` in `GridV2TabToolbar`
- **THEN** a `kind: settings` Tab opens/focuses inline, switches to the selected section, persists `{ section }` via `POST /api/grid/tabs/{tabId}/update`, and closes cleanly without active-work confirmation

### Grid Pages Architecture: Optional `kind: host` Tab Evaluation

#### R7: Keep `TabKind` Closed and Preserve `HostOverviewPage` Seam for SHL-159
`TabKind` SHALL remain strictly closed at `"terminal" | "webview" | "plan" | "settings"` matching schema v3's SQLite `tabs.kind CHECK` constraint (`app/backend/internal/gridpages/schema.go`) and `docs/specs/grid-pages/api-v2.md`. `HostOverviewPage` SHALL remain cleanly reachable at `/` via `GridV2Sidebar`'s `Host overview` entry and Command Palette, and documentation/memory SHALL record the evaluation and seam so SHL-159 can finalize onboarding placement without premature schema migration.

- **GIVEN** the Grid Workspace sidebar and Command Palette
- **WHEN** a user navigates to `Host overview` or inspects `TabKind` across backend, frontend, and desktop contracts
- **THEN** `HostOverviewPage` opens cleanly on `/` and `TabKind` remains the 4-member closed set without breaking schema v3 stores

### Verification & Evidence

#### R8: Multi-Layer Verification and PR Evidence
The change SHALL be verified by Go backend tests (multi-view `PlanTabViewport` persistence, close-all-Plan-Tabs preserving bindings/operator, Settings section persistence), Vitest frontend unit tests, desktop (1280×800) and mobile (375×812) Playwright E2E tests (`grid-v2-plan-settings-tabs.spec.ts` with JSDoc intent comments), and a `just demo` recording spec (`app/frontend/tests/demo/grid-v2-plan-settings-tabs.demo.ts`).

- **GIVEN** the implemented `kind: plan` and `kind: settings` Tabs
- **WHEN** backend Go tests, frontend Vitest suites, and Playwright E2E tests run via `just` recipes
- **THEN** split `[Plan Tab | Terminal Tab]`, multi-view viewport isolation, close-without-stopping-plan, and Settings Tab lifecycle all pass without regressions

### Non-Goals

- Adding a 5th `kind: host` enum value or migrating SQLite schema v3 `tabs.kind CHECK` constraint — deferred to SHL-159 once onboarding placement is finalized.
- Removing the direct `/plan/$id` route or `?settings=` search-param overlay — both remain supported for deep links, non-workspace routes, and backward compatibility.
- Introducing a second settings registry or settings panel implementation — prohibited by Constitution IV.

### Design Decisions

#### Single Shared `SettingsSurface` Component
**Decision**: Extract the inner registry-driven settings panels, scope provider, and anchor handling from `SettingsDialogBody` into one `SettingsSurface` component rendered inline inside `kind: settings` Tabs and wrapped in modal chrome by `SettingsDialog` (`?settings=`).
**Why**: Constitution IV mandates strictly one registry-driven settings surface; sharing one component guarantees zero drift between Tab and overlay entry points while avoiding modal focus traps and occlusion when Settings is split beside a Terminal Tab.
**Rejected**: Rendering a second simplified settings UI inside `kind: settings` Tabs (violates Constitution IV and drifts from the registry) or mounting `SettingsDialog` as an absolute overlay inside a Pane (focus trap and `useOccludes("modal")` break sibling split Panes).
*Introduced by*: 261231-niwh-plan-settings-tabs

#### Debounced Per-Tab `PlanTabViewport` Persistence with Non-Clobbering Hydration
**Decision**: Key `GridV2PlanTabView` strictly by `tab.id`, hydrate `DagCanvas` directly from `tab.plan.viewport` whenever persisted zoom/pan is present (skipping auto-`fitDag()` overwrite), commit discrete toolbar actions immediately, and debounce continuous pan/zoom updates (~250 ms, flushed on unmount) to `POST /api/grid/tabs/{tabId}/update`.
**Why**: Preserves smooth 60 fps pointer/wheel manipulation without flooding CAS `expected_rev` mutations while guaranteeing true per-Tab viewport isolation across splits, stacks, Page switches, and reloads.
**Rejected**: Persisting every pointermove/wheel tick directly to HTTP (causes CAS contention and jank) or keeping viewport only in local React state (loses per-Tab pan/zoom/filter state on Tab/Page switch or reload).
*Introduced by*: 261231-niwh-plan-settings-tabs

#### Defer `kind: host` Tab Enum to SHL-159
**Decision**: Keep `TabKind` closed at `"terminal" | "webview" | "plan" | "settings"` and retain `HostOverviewPage` at `/` via sidebar/palette navigation rather than adding a 5th `kind: host` value in SHL-188.
**Why**: Schema v3 enforces `CHECK (kind IN ('terminal', 'webview', 'plan', 'settings'))` on `tabs.kind` (`app/backend/internal/gridpages/schema.go:83`), API v2 fixtures freeze the 4-member closed set, and `docs/specs/grid-pages/index.md` leaves per-host overview Tab placement open for SHL-159.
**Rejected**: Expanding `TabKind` and migrating schema v3 `tabs` prematurely before SHL-159 settles onboarding placement.
*Introduced by*: 261231-niwh-plan-settings-tabs

## Tasks

### Phase 1: Core Surface Extractions & Adapters

- [x] T001 Extract `SettingsSurface` from `app/frontend/src/components/settings-dialog.tsx` (exporting `SettingsSurface` from `app/frontend/src/components/settings-surface.tsx` or `settings-dialog.tsx`) with `address`, `onNavigateAddress`, `hideTabList`, and `mode: "tab" | "dialog"` props so `SettingsDialog` wraps it as a thin modal and inline `kind: settings` Tabs mount without `role="dialog"`, `aria-modal`, `useFocusTrap`, or `useOccludes("modal")`. <!-- R5 -->
- [x] T002 [P] Enhance `app/frontend/src/components/plan/dag-canvas.tsx` to accept optional `initialViewport`, external zoom/fit trigger handles or props, and `onViewportChange` so persisted `PlanTabViewport` (`pan_x`, `pan_y`, `zoom`) hydrates cleanly without auto-`fitDag()` overwrite while explicit Fit and button/wheel zoom stay synchronized. <!-- R1, R2 -->
- [x] T003 [P] Update `app/frontend/src/lib/grid-v2-view-adapters.ts` so `adaptGridV2SettingsView` normalizes `tab.settings?.section` through `parseSettingsAddress` (default `"general"`, preserving legacy `"connections"` / `"remote"` mapping) and `adaptGridV2PlanView` resolves both qualified `<org>:<project>` and bare `<project_slug>` `project_ref` against `workspace.plan_bindings` alongside typed filter/viewport helpers. <!-- R1, R2, R6 -->

### Phase 2: Plan & Settings Tab Views and Toolbar Projection

- [x] T004 Implement `app/frontend/src/components/grid/v2/grid-v2-plan-tab-view.tsx` rendering interactive Plan DAG (`DagCanvas` + `IssueInspector` + `ArtifactPreviewModal`) and grouped/filterable Plan List mode inside a Pane, backed by `usePlanDetail` / `PlanProvider` (with graceful fixture/fallback plan support when `liveViews === false` or API is mocked), isolated per `tab.id`, with debounced (~250 ms + unmount flush) pan/zoom and immediate mode/filter persistence. <!-- R1, R2 -->
- [x] T005 Wire `GridV2PlanTabView` and inline `SettingsSurface` into `app/frontend/src/components/grid/v2/grid-v2-tab-view.tsx` (replacing both placeholder stubs) and thread viewport update, zoom/fit, filter, and Settings section/address callbacks cleanly through `app/frontend/src/components/grid/v2/grid-v2-stage.tsx`. <!-- R1, R2, R5, R6 -->
- [x] T006 Update `app/frontend/src/components/grid/v2/grid-v2-tab-toolbar.tsx` to project Plan controls (`DAG | List` mode toggle, progress summary, zoom `−`/`%`/`+`/`Fit`, bucket & `Show canceled` filter popover, existing Plan Operator pill/menu, responsive narrow-pane folding) and canonical 6-tab Settings section buttons (`general`, `appearance`, `agents`, `hosts`, `shortcuts`, `all`) without duplicating Tab titles or inner headers. <!-- R3, R6 -->

### Phase 3: Workspace Entry Points, Plan Picker, & Backend Verification

- [x] T007 Implement `app/frontend/src/components/grid/v2/grid-v2-plan-picker-dialog.tsx` and update `app/frontend/src/components/grid/v2/grid-v2-entry.tsx` and `app/frontend/src/components/grid/v2/grid-v2-sidebar.tsx` so: sidebar plan clicks open `kind: plan` Tabs; Pane `+ → Plan` and Command Palette `Open Plan Tab` open the picker with valid `project_ref` (never `""`); Sidebar `Settings`, Workspace `⌘,`, Pane `+ → Settings`, and Command Palette `Open Settings Tab` open/focus a `kind: settings` Tab (defaulting to `"general"`); and `/plan/$id`, `?settings=`, and Host Overview (`/`, `kind: host` deferred to SHL-159) stay intact. <!-- R4, R6, R7 -->
- [x] T008 [P] Add/extend Go backend tests in `app/backend/api/grid_v2_test.go` and `app/backend/internal/gridpages/store_ops_test.go` proving independent `PlanTabViewport` persistence across multiple read-many `kind: plan` Tabs for the same `project_ref`, closing all `kind: plan` Tabs leaves `plan_bindings`, `plan_issue_links`, `operator_tab_id`, and scheduler state intact, and `kind: settings` Tabs persist canonical `SETTINGS_TABS` sections and close cleanly. <!-- R2, R4, R6, R8 -->

### Phase 4: Unit Tests, Playwright E2E, & PR Demo Verification

- [x] T009 Add/update Vitest unit tests in `app/frontend/src/components/grid/v2/` (`grid-v2-tab-view.test.tsx`, `grid-v2-pane-header.test.tsx`, `grid-v2-entry.test.tsx`, `grid-v2-plan-tab-view.test.tsx`), `app/frontend/src/components/plan/dag-canvas.test.tsx`, and `app/frontend/src/components/settings-dialog.test.tsx` covering Plan DAG/List Tab rendering, read-many viewport isolation, Plan picker creation, close-without-stopping-plan, inline SettingsSurface vs dialog parity, and canonical 6-section Settings toolbar. <!-- R1, R2, R3, R4, R5, R6, R8 -->
- [x] T010 Update `app/frontend/tests/e2e/_grid-v2-mock.ts` and `app/frontend/tests/e2e/grid-v2-pane-shell.spec.ts` for real Plan/Settings Tabs, and create `app/frontend/tests/e2e/grid-v2-plan-settings-tabs.spec.ts` (desktop 1280×800 and mobile 375×812, with JSDoc intent comments per Constitution) verifying `[Plan Tab | Terminal Tab]` split, multi-view viewport isolation, close-without-stopping-plan, and Settings Tab lifecycle. <!-- R1, R2, R3, R4, R5, R6, R8 -->
- [x] T011 Author `app/frontend/tests/demo/grid-v2-plan-settings-tabs.demo.ts` for `just demo` PR evidence and run verification checks (`just lint`, `just test-backend`, `just check`, targeted `just test-frontend`, and targeted `just test-e2e` for `grid-v2-plan-settings-tabs`, `grid-v2-pane-shell`, `plan-dag`, and `settings-dialog`), fixing any issues until all pass green. <!-- R8 -->

## Execution Order

- T001, T002, and T003 are independent and can execute before Phase 2.
- T004 depends on T002 and T003.
- T005 and T006 depend on T001, T003, and T004.
- T007 depends on T005 and T006.
- T008 is independent of frontend tasks and can run anytime before T011.
- T009 and T010 depend on T005–T007; T011 runs final qualification and demo verification.

## Acceptance

### Functional Completeness

- [x] A-001 R1: `GridV2TabView` renders an interactive Plan DAG (`DagCanvas` + `IssueInspector` + `ArtifactPreviewModal`) and grouped/filterable Plan List view for `kind: "plan"` Tabs inside solo, split (`[Plan Tab | Terminal Tab]`), and stacked Panes with zero duplicated sidebar/top-bar chrome, and hides `GridV2PageCompose` when zero terminal Tabs are visible.
- [x] A-002 R2: Multiple open `kind: plan` Tabs referencing the same `project_ref` hydrate and persist independent `PlanTabViewport` state (`mode`, `pan_x`, `pan_y`, `zoom`, `filters`) via `POST /api/grid/tabs/{tabId}/update` without mutating sibling Plan Tabs.
- [x] A-003 R3: `GridV2TabToolbar` projects Plan controls (`DAG | List`, progress, zoom/fit, bucket & canceled filter popover, and Plan Operator pill/menu) into the shared toolbar row with responsive folding on narrow splits.
- [x] A-004 R4: Sidebar plan clicks, Pane `+ → Plan`, and Command Palette `Open Plan Tab` open valid `kind: plan` Tabs (via Plan picker when no `project_ref` is preselected, never sending `project_ref: ""`), `/plan/$id` remains functional, and closing one or all `kind: plan` Tabs closes immediately without prompting while leaving `plan_bindings`, `plan_issue_links`, `gridd` ticks, and Plan Operator running.
- [x] A-005 R5: One shared `SettingsSurface` component renders inline inside `kind: settings` Tabs (without modal backdrop, focus trap, or `useOccludes("modal")`) and also backs the `?settings=` `SettingsDialog` overlay with zero second settings surface.
- [x] A-006 R6: `GridV2TabToolbar` exposes all 6 canonical `SETTINGS_TABS` (`general`, `appearance`, `agents`, `hosts`, `shortcuts`, `all`), normalizes and persists `section` updates via `POST /api/grid/tabs/{tabId}/update`, defaults new Settings Tabs to `"general"`, and Workspace Sidebar Settings / `⌘,` / Pane `+` / Command Palette open or focus a `kind: settings` Tab.
- [x] A-007 R7: `TabKind` remains closed at `"terminal" | "webview" | "plan" | "settings"` matching schema v3 and `api-v2.md`, `HostOverviewPage` remains reachable at `/`, and the `kind: host` evaluation for SHL-159 is documented.

### Behavioral Correctness

- [x] A-008 R2: `DagCanvas` honors persisted `PlanTabViewport` (`pan_x`, `pan_y`, `zoom`) on mount/Tab switch without clobbering it via auto-fit, debounces continuous pan/zoom writes (~250 ms, flushed on unmount), and commits discrete toolbar actions immediately.
- [x] A-009 R5: In-Tab sub-navigation inside `SettingsSurface` (e.g., Agents preset selection, Hosts sections, All-settings search) stays within the Settings Tab without opening a duplicate `?settings=` modal overlay.

### Scenario Coverage

- [x] A-010 R8: Backend Go tests (`just test-backend`) verify multi-view `PlanTabViewport` independence, close-all-Plan-Tabs preserving bindings/operator, and Settings Tab `section` persistence.
- [x] A-011 R8: Frontend Vitest unit tests (`just test-frontend`) verify `GridV2PlanTabView`, `DagCanvas` viewport hydration/persistence, `SettingsSurface` Tab/overlay parity, `GridV2TabToolbar`, `GridV2PlanPickerDialog`, and `GridV2ShellEntry`.
- [x] A-012 R8: Playwright E2E tests (`grid-v2-plan-settings-tabs.spec.ts` on desktop 1280×800 and mobile 375×812, plus updated `grid-v2-pane-shell.spec.ts`, `plan-dag.spec.ts`, `settings-dialog.spec.ts`) verify split `[Plan Tab | Terminal Tab]`, multi-view viewport isolation, close-without-stopping-plan, and Settings Tab lifecycle, and `app/frontend/tests/demo/grid-v2-plan-settings-tabs.demo.ts` exists for `just demo`.

### Edge Cases & Error Handling

- [x] A-013 R1: `GridV2PlanTabView` handles disconnected/offline host stale state, missing/unbound plan bindings, bare vs qualified `project_ref`, and empty/zero-issue plans gracefully without crashing or exposing internal `pane_<ULID>` or private engine IDs.
- [x] A-014 R6: Legacy `settings.section` values (`"connections"`, `"remote"`, unknown strings) normalize cleanly via `parseSettingsAddress` without breaking existing fixtures or Tabs.

### Code Quality

- [x] A-015 Pattern consistency: New components, hooks, and tests follow Grid v2 naming, `data-testid`, TypeScript type narrowing (no unnecessary `as` casts), and Tailwind conventions.
- [x] A-016 No unnecessary duplication: Existing `DagCanvas`, `IssueInspector`, `ArtifactPreviewModal`, `useSettingsRegistry`, and `SettingsSurface` panels are reused rather than duplicated.
- [x] A-017 Test intent comments: Every new or modified Playwright `test()` in `app/frontend/tests/e2e/*.spec.ts` carries a JSDoc `Proves:` + `Steps:` block and file-header setup comment per Constitution § Test Intent Comments.
- [x] A-018 Lint and typecheck clean: `just lint` and `just check` pass with zero errors.

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/frontend/src/components/grid/v2/grid-v2-entry.tsx:513-520` — `handleUpdatePlanMode` can be folded into `handleUpdatePlanViewport` since `GridV2TabToolbar` already falls back to `onUpdatePlanViewport(tab.id, { ...planView.viewport, mode })`.

## Deferred Findings

- should-fix — `app/frontend/src/components/grid/v2/grid-v2-plan-picker-dialog.tsx:64`, `app/frontend/src/components/grid/v2/grid-v2-entry.tsx:364`, `app/frontend/src/components/sidebar/plans-section.tsx:545` — Hardcoded fixture project slug `"960a9fcf1722" ? "Grid Pages"` magic string leaks test fixture naming into three production components.
- should-fix — `app/frontend/src/components/grid/v2/grid-v2-plan-tab-view.tsx:64-179` — `buildFallbackPlanDetail` embeds 115 lines of mock SHL-188/192/199/159 issue fixtures in production code, duplicating `GridV2MockServer`'s `/api/plans/:slugId` fixture in `app/frontend/src/test-utils/grid-v2-mock-server.ts:789-893`; prefer sharing or fetching fixture data only in test/harness mode.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Reuse `usePlanDetail` / `PlanProvider` for live Plan Tabs and provide graceful fixture/stub fallback when `liveViews === false` (harness mode) | Keeps `/__grid-v2` deterministic in Playwright and unit tests while connecting directly to live `/api/plans/{id}` + `/ws/state` in production | S:85 R:90 A:90 D:85 |
| 2 | Certain | Suppress inner `SettingsTabList` inside `SettingsSurface` when `hideTabList` is enabled by `GridV2TabView` | `GridV2TabToolbar` owns the canonical 6-tab Settings section switcher in Tab mode, avoiding duplicate tab strips per `docs/specs/surface-layout.md` | S:85 R:90 A:90 D:85 |
| 3 | Confident | Open a new Plan Tab on Pane `+ → Plan` or sidebar click via `createTabInPane` / `createTopLeftTab` (defaulting to focused/top-left Pane) and support opening additional read-many views of the same `project_ref` | Matches SHL-188 read-many semantics so users can deliberately open two views of the same plan without clicking a sidebar plan silently hijacking an existing Tab's viewport | S:75 R:85 A:85 D:75 |
| 4 | Confident | Reuse an existing `kind: settings` Tab on the active Page when triggered via `⌘,` or Sidebar `Settings`, while Pane `+ → Settings` or Split allows creating another Settings Tab | Prevents `⌘,` from cluttering a Page with duplicate Settings Tabs while still allowing explicit multi-Tab or split Settings layouts | S:75 R:85 A:85 D:75 |

4 assumptions (2 certain, 2 confident, 0 tentative).
