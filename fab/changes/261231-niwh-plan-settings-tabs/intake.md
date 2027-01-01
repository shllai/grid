# Intake: First-Class Plan and Settings Tabs

**Change**: 261231-niwh-plan-settings-tabs
**Created**: 2026-12-31

## Origin

> **Plan: Grid Pages (960a9fcf1722)** — One Workspace per host, multiple independent plans.
> **Issue: SHL-188 — First-class plan and settings Tabs (read-many DAG, independent viewport)**
>
> Turn Plan DAG and Settings into first-class Grid `Tab` kinds (`kind: plan`, `kind: settings`) per SHL-150 & SHL-161:
> - `kind: plan` **Tab:** Opens, splits, stacks in any Pane Tab Bar, or closes like any other Tab. Read-many (multiple open Tabs for the same `project_ref`, each persisting its own pan/zoom/filter viewport). Closing all Plan Tabs leaves the plan binding, `gridd` ticks, and Plan Operator running. Projects plan controls into the Tab Toolbar.
> - `kind: settings` **Tab:** Renders Grid's single registry-driven Settings surface inside a regular Tab (replacing or backing the overlay entry point without adding a second settings surface).
> - Evaluate/wire optional per-host `kind: host` overview Tab cleanly alongside SHL-159 onboarding placement.
>
> **Completion test:** Frontend unit + Playwright tests (web + desktop shell if touched) verifying split `[Plan Tab | Terminal Tab]`, multi-view viewport isolation, close-without-stopping-plan, and Settings Tab.
> **In this PR** — Document the Plan and Settings Tab lifecycle and independent per-view state.

One-shot invocation via `/fab-new` from the SHL-188 issue brief, building directly on the Grid Pages API v2 contract (`SHL-202`), schema v3 store (`SHL-204`), multi-plan bindings (`SHL-203`), multi-host sidebar (`SHL-200`), adaptive Pane Tab Bar & Tab Toolbar (`SHL-199`), role-based Operators (`SHL-192`), and canonical `/tab_<12>` routing (`SHL-187`).

## Why

The Grid Pages API v2 backend and schema v3 SQLite store already define `TabKind = "plan"` (`PlanTabSpec` with `project_ref` and `PlanTabViewport`) and `TabKind = "settings"` (`SettingsTabSpec` with `section`), and `GridV2Stage` / `GridV2TabToolbar` already manage Pane splitting, stacking, drag-and-drop moves, and canonical `/tab_<12>` addresses. However, the UI still falls back to legacy non-Tab surfaces and placeholder stubs:

1. **`GridV2TabView` renders 4-line text stubs for `plan` and `settings`** (`app/frontend/src/components/grid/v2/grid-v2-tab-view.tsx`) instead of the interactive Plan DAG / List / Inspector and the registry-driven Settings surface.
2. **Plans cannot be viewed side-by-side with terminals or opened read-many.** Clicking a plan in `GridV2Sidebar` navigates away to full-page `/plan/$id`, preventing `[Plan Tab | Terminal Tab]` splits or multiple independent views of the same `project_ref` with isolated pan/zoom/filter state. Creating a `plan` Tab via Pane `+` also sends an empty `project_ref: ""`, which violates backend `ValidatePlanProjectRef`.
3. **Settings is trapped in a full-screen modal overlay** (`SettingsDialog`, `app/frontend/src/components/settings-dialog.tsx`) with placeholder section buttons (`["hosts", "connections", "appearance"]`) in `GridV2TabToolbar` that do not match the canonical `SETTINGS_TABS` (`general`, `appearance`, `agents`, `hosts`, `shortcuts`, `all`). Per Constitution IV, Grid must keep strictly one registry-driven settings implementation.
4. **Optional `kind: host` Tab placement needs an explicit, non-breaking decision alongside SHL-159.** Schema v3 enforces `CHECK (kind IN ('terminal', 'webview', 'plan', 'settings'))` on `tabs.kind` (`app/backend/internal/gridpages/schema.go:83`), and `docs/specs/grid-pages/index.md` keeps per-host overview Tab placement open for SHL-159.

Promoting `kind: plan` and `kind: settings` to complete, first-class Tabs completes the unified Page/Pane/Tab model without duplicating either the Plan DAG/Inspector or the Settings registry surface.

## What Changes

### 1. First-Class `kind: plan` Tab (Read-Many DAG/List, Independent Viewport, Toolbar Projection)

- **Reusable Plan Tab Body (`app/frontend/src/components/grid/v2/grid-v2-plan-tab-view.tsx`)**:
  - Extract/compose the interactive Plan surface from `app/frontend/src/components/plan/plan-page.tsx` (`DagCanvas`, `computeDagLayout`, `filterVisiblePlanIssues`, `IssueInspector`, `usePlanInspectorResize`, `ArtifactPreviewModal`, `PlanMapDrawer`, `BUCKET_META`) so `GridV2TabView` renders a full interactive Plan view directly inside any Pane (`flex-1 min-h-0 min-w-0 overflow-hidden`) with zero duplicated `<Shell>`, `<GridV2Sidebar>`, or inner page chrome.
  - Resolve `project_ref` cleanly: accept both qualified `<org_slug>:<project_slug>` (e.g., `shllai:960a9fcf1722`) and bare `<project_slug>` (`960a9fcf1722`). Derive `slugId` for `GET /api/plans/{slugId}` / `usePlanDetail`, while matching `workspace.plan_bindings` by `b.plan_key === projectRef || b.project_slug === projectRef`.
  - Support both `mode: "dag"` (interactive `DagCanvas` + issue selection + collapsible/resizable `IssueInspector` + `ArtifactPreviewModal`) and `mode: "list"` (filter-respecting issue list grouped by milestone/bucket, sharing the same `IssueInspector` on row selection).
  - Support both live server data (`liveViews === true` via `usePlanDetail` / `PlanProvider` with `/ws/state` real-time refresh and disconnected stale badge) and harness/fixture mode (`liveViews === false` or stubbed `/api/plans/{id}` responses in `/__grid-v2` and unit tests) so DAG/List pan, zoom, and filter isolation work identically in live and isolated test rigs.
  - Ensure `GridV2PageCompose` stays hidden when only non-terminal Tabs (`plan`, `settings`, `webview`) are visible on a Page, and remains docked when a Plan Tab is split beside a Terminal Tab (`[Plan Tab | Terminal Tab]`).

- **Read-Many & Independent Per-Tab Viewport State (`DagCanvas` + `PlanTabViewport`)**:
  - Enhance `DagCanvas` (`app/frontend/src/components/plan/dag-canvas.tsx`) to accept optional persisted viewport hydration (`initialViewport?: { x?: number; y?: number; scale?: number }`), external zoom/fit commands, and an `onViewportChange?: (next: DagViewportTransform) => void` callback.
  - When a `plan` Tab carries a persisted viewport (`zoom > 0` or explicit `pan_x`/`pan_y`), hydrate `DagCanvas` from it on mount and Tab switch instead of overwriting with auto-`fitDag()`. On a fresh Tab with no persisted zoom, run initial `fitDag()`. Explicit `Fit` resets and persists the fitted transform.
  - Persist per-Tab `PlanTabViewport` (`mode: "dag" | "list"`, `pan_x`, `pan_y`, `zoom`, `filters: Record<string, string>` — e.g. `bucket`, `show_canceled`, optional `query`) to `POST /api/grid/tabs/{tabId}/update` (`{ viewport }`) through `ctx.updateTab`:
    - Immediate commit on discrete actions (`mode` toggle, filter changes, zoom `+`/`−`/`Fit` buttons).
    - Debounced commit (~250 ms, flushed on unmount) on continuous pointer pan and wheel zoom gestures so 60 fps interaction never thrashes CAS `expected_rev`.
  - Key each Plan Tab body strictly by `tab.id` so two or more open `plan` Tabs for the same `project_ref` (split side-by-side, stacked in one Pane, or across Pages) maintain completely isolated pan, zoom, mode, filter, and selected-issue state while sharing live plan data.

- **Plan Controls Projected into `GridV2TabToolbar` (`app/frontend/src/components/grid/v2/grid-v2-tab-toolbar.tsx`)**:
  - Keep all shell-owned controls (solo drag grip, Copy Tab ID / Copy Link, Split Right, Split Below, Maximize/Restore, Overflow, Close) in `GridV2TabToolbar` and project Plan controls into the toolbar's middle slot without repeating the Tab title in multi-Tab Panes:
    - `DAG | List` segmented mode switcher (`data-testid="grid-v2-plan-mode-<tabId>-dag|list"`).
    - Progress indicator (completed/total issues when plan detail is available).
    - Zoom controls (`−`, `<N>%`, `+`, `Fit`) wired to the Tab's `PlanTabViewport` (visible in `dag` mode; responsive folding on narrow panes).
    - Filter popover/button (`bucket` filter + `Show canceled` toggle, with active indicator badge) persisting into `viewport.filters`.
    - Plan Operator pill/menu (`OP: <tab>` / `No Operator` with Focus, Assign/Takeover via `GridV2OperatorHandoffDialog`, and Clear) — preserving existing `SHL-192` operator handoff behavior.
    - Plan policy / execution summary or Refresh/Pause controls as space permits, folding secondary controls cleanly into Overflow below narrow `paneWidth` thresholds so `[Plan Tab | Terminal Tab]` stays single-row and unclipped on desktop and mobile.

- **Plan Tab Creation, Opening, and Close-Without-Stopping-Plan**:
  - In `GridV2ShellEntry` (`app/frontend/src/components/grid/v2/grid-v2-entry.tsx`), clicking a plan in `GridV2Sidebar` (`PlansSection` `onOpenPlan` / `onOpenPlanQueue`) opens a `kind: plan` Tab on the host Workspace (creating a new `plan` Tab with the plan's qualified `project_ref` and human title, or focusing/opening as requested) rather than leaving the Workspace for `/plan/$id`.
  - Fix Pane `+` → `Plan`, Split with Plan, and Command Palette `Open Plan Tab` so they never send invalid `project_ref: ""`: open a lightweight Plan picker modal/menu populated from host `plan_bindings` and discovered/linked plans (or offer to link a Linear project when none exist), allowing the user to open a first or additional read-many `plan` Tab for any project.
  - Keep `/plan/$id` functional for direct URL visits and existing route-level E2E tests (`plan-dag.spec.ts`, `plan-clear-queue.spec.ts`, `plan-host-reconnect.spec.ts`).
  - Explicitly closing one or ALL `kind: plan` Tabs closes immediately without an active-work confirmation dialog and MUST leave `workspace.plan_bindings`, `plan_issue_links`, `gridd` scheduler ticks, active workers, and the bound Plan Operator terminal Tab running untouched. Verify this invariant in Go backend tests, frontend unit tests, and Playwright E2E tests.

### 2. First-Class `kind: settings` Tab (Single Registry-Driven Settings Surface)

- **Extract Single `SettingsSurface` (`app/frontend/src/components/settings-dialog.tsx` / `settings-surface.tsx`)**:
  - Factor the inner registry-driven settings implementation out of `SettingsDialogBody` into a single shared `SettingsSurface` component backed by `useSettingsRegistry`, `SettingsScopeProvider`, `SettingsScopeStrip`, `useSettingsAnchor`, and the 6 real panels (`GeneralPanel`, `AppearancePanel`, `AgentsTabPanel`, `SettingsRemotePanel`, `ShortcutsTabPanel`, `SettingsAllPanel`).
  - Make `SettingsDialog` (`?settings=` modal overlay) a thin modal wrapper around `SettingsSurface` (owning only `role="dialog"`, `aria-modal="true"`, `useFocusTrap`, `useOccludes("modal", true)`, header close button, and focus restore).
  - Render the exact same `SettingsSurface` inline inside `GridV2TabView` when `tab.kind === "settings"` — with zero `role="dialog"`, zero `aria-modal`, zero `useFocusTrap`, zero `useOccludes("modal")`, and zero duplicated outer header so sibling split Panes (e.g. `[Settings Tab | Terminal Tab]`) stay interactive and keyboard-accessible.
  - Thread `address` and `onNavigateAddress` props into `SettingsSurface` (including `AgentsTabPanel` and `SettingsRemotePanel` sub-navigation) so in-Tab navigation updates that Settings Tab's section/anchor locally instead of triggering a redundant `?settings=` modal overlay, while modal mode continues to bind to `useSettingsDialog()`.

- **Settings Section Alignment & Toolbar Projection**:
  - Replace the placeholder `["hosts", "connections", "appearance"]` buttons in `GridV2TabToolbar` with the canonical `SETTINGS_TABS` (`general`, `appearance`, `agents`, `hosts`, `shortcuts`, `all`) from `app/frontend/src/lib/settings-address.ts`.
  - Normalize `tab.settings?.section` via `parseSettingsAddress` in `adaptGridV2SettingsView` (`app/frontend/src/lib/grid-v2-view-adapters.ts`) so existing values (`"hosts"`, `"connections"`, `"appearance"`, `"hosts/linear"`, etc.) resolve cleanly to a valid `SettingsAddress`, and clicking a section pill persists via `POST /api/grid/tabs/{tabId}/update` (`{ section }`).
  - Default new `settings` Tabs (`defaultSpecForKind("settings")`) to `{ section: "general" }`.
  - When `GridV2TabToolbar` renders the Settings section chips, suppress the duplicate inner `SettingsTabList` inside `SettingsSurface` (or keep a single section switcher per Tab) so the Tab body maximizes content area and follows the no-duplicate-chrome rule.

- **Settings Entry Points**:
  - Inside `GridV2ShellEntry`: Sidebar footer `Settings` button, Workspace `⌘,` shortcut, Pane `+` → `Settings`, and Command Palette `Open Settings Tab` open or focus a `kind: settings` Tab on the active host Workspace (reusing an existing Settings Tab when appropriate, or creating one via `POST /api/grid/tabs`).
  - Keep `?settings=` URL search-param overlay (`SettingsDialog`) backed by the same `SettingsSurface` for direct deep links, non-workspace routes (`/` and `/plan/$id`), and existing `settings-*.spec.ts` compatibility — zero second settings surface is introduced (Constitution IV).

### 3. Evaluation of Optional Per-Host `kind: host` Overview Tab (Alongside SHL-159)

- **Evaluation & Decision**:
  - `app/backend/internal/gridpages/schema.go:83` enforces `CHECK (kind IN ('terminal', 'webview', 'plan', 'settings'))` on `tabs.kind` inside frozen schema v3, and `docs/specs/grid-pages/api-v2.md`, `app/backend/internal/gridv2/types.go`, `app/frontend/src/types/grid-v2.ts`, `app/desktop/src/grid-v2-contract.ts`, and `configs/fixtures/grid-v2/` all enforce the closed 4-member `TabKind` enum.
  - `docs/specs/grid-pages/index.md` explicitly leaves per-host overview Tab placement open for SHL-159 (*"A per-host overview Tab remains an onboarding option (SHL-159). Its placement is open."*).
  - `HostOverviewPage` is already cleanly wired on `/` and reachable from `GridV2Sidebar`'s lower `Host overview` button and Command Palette without forcing a premature schema v3 table migration or widening the closed API v2 `TabKind` contract before SHL-159 finalizes onboarding placement.
  - **Action in SHL-188**: Keep `TabKind` closed at `"terminal" | "webview" | "plan" | "settings"`, keep the sidebar/palette Host Overview navigation intact, and document the schema v3 `CHECK` constraint and Tab-adapter seam in `docs/memory/grid/ui/` so SHL-159 can either keep `/` or promote Host Overview into a Tab kind cleanly in one coordinated decision.

### 4. Verification, Tests, and Documentation

- **Backend tests (`app/backend/`)**:
  - Verify/extend Go tests in `app/backend/api/grid_v2_test.go` and `app/backend/internal/gridpages/` confirming:
    - Multiple `kind: plan` Tabs for the same `project_ref` persist independent `PlanTabViewport` (`mode`, `pan_x`, `pan_y`, `zoom`, `filters`) without cross-Tab interference.
    - Closing all `kind: plan` Tabs removes only the view Tabs and leaves `plan_bindings`, `plan_issue_links`, `operator_tab_id`, and `gridd` plan scheduling intact.
    - `kind: settings` Tabs persist `section` updates across all canonical `SETTINGS_TABS` sections and close cleanly without side effects.
- **Frontend unit tests (`app/frontend/src/`)**:
  - Unit tests for `GridV2PlanTabView`, `DagCanvas` viewport hydration/persistence, `SettingsSurface` inline Tab vs overlay parity, `GridV2TabToolbar` Plan & Settings controls, `GridV2TabView`, `GridV2ShellEntry` (Plan/Settings Tab opening, Picker flow, `⌘,`), and `GridV2WorkspaceProvider` viewport isolation & close-without-stopping-plan.
- **Playwright E2E tests (`app/frontend/tests/e2e/grid-v2-plan-settings-tabs.spec.ts`) + PR Demo (`app/frontend/tests/demo/grid-v2-plan-settings-tabs.demo.ts`)**:
  - Desktop (1280×800) and mobile (375×812) Playwright coverage verifying:
    1. Split `[Plan Tab | Terminal Tab]` with live Plan DAG + Terminal side-by-side, Pane Tab Bar stacking, and ComposeStrip docked strictly to the terminal.
    2. Read-many multi-view viewport isolation: two `kind: plan` Tabs for the same `project_ref` with independent `dag`/`list` mode, pan/zoom coordinates, and bucket filters persisted across Tab/Page switches.
    3. Close-without-stopping-plan: closing all Plan Tabs removes the views immediately (zero active-work modal) while leaving the plan binding, Plan Operator badge/terminal, and `gridd` ticks running.
    4. First-class `kind: settings` Tab: opens via sidebar / `⌘,` / Pane `+`, renders the single registry-driven Settings surface inline (no modal overlay), switches and persists sections (`general`, `appearance`, `agents`, `hosts`, `shortcuts`, `all`) via Tab Toolbar, splits beside a terminal, and closes cleanly.
  - Desktop shell check (`app/desktop/`): verify whether any `app/desktop/src/` path is touched (e.g., `onShellOpenSettings` menu handoff); if touched, add desktop unit + shell demo coverage per Constitution § PR Evidence.
- **Documentation & Memory**:
  - Document the `plan` and `settings` Tab lifecycle, independent per-view viewport persistence, single Settings surface architecture, and `kind: host` evaluation alongside SHL-159 in `docs/memory/grid/ui/` and `docs/specs/grid-pages/index.md` (if needed).

## Affected Memory

- `grid/ui/workspace`: (modify) Document first-class `GridV2PlanTabView` and inline `SettingsSurface` inside `GridV2TabView`, debounced per-Tab `PlanTabViewport` persistence, Plan picker creation flow, updated `GridV2TabToolbar` Plan & 6-tab Settings controls, and `kind: host` evaluation deferred to SHL-159.
- `grid/ui/plans`: (modify) Document read-many `kind: plan` Tab lifecycle, independent per-view pan/zoom/mode/filter persistence, `DagCanvas` viewport hydration, List view mode, and close-without-stopping-plan invariant alongside `/plan/$id`.
- `grid/ui/settings`: (modify) Document the extracted single `SettingsSurface` backing both inline `kind: settings` Tabs and the `?settings=` overlay, `SETTINGS_TABS` toolbar projection, in-Tab address navigation, and workspace `⌘,` / sidebar entry behavior.
- `grid/ui/routes-and-shell`: (modify) Document how Workspace Settings/Plan entry points open first-class Tabs while keeping `/`, `/plan/$id`, and `?settings=` intact, plus `HostOverviewPage` onboarding seam for SHL-159.

## Impact

- **Frontend components & state**:
  - `app/frontend/src/components/grid/v2/grid-v2-tab-view.tsx`
  - `app/frontend/src/components/grid/v2/grid-v2-plan-tab-view.tsx` *(new)*
  - `app/frontend/src/components/grid/v2/grid-v2-plan-picker-dialog.tsx` *(new, or inline picker)*
  - `app/frontend/src/components/grid/v2/grid-v2-tab-toolbar.tsx`
  - `app/frontend/src/components/grid/v2/grid-v2-stage.tsx`
  - `app/frontend/src/components/grid/v2/grid-v2-entry.tsx`
  - `app/frontend/src/components/grid/v2/grid-v2-sidebar.tsx`
  - `app/frontend/src/components/plan/dag-canvas.tsx`
  - `app/frontend/src/components/plan/plan-page.tsx`
  - `app/frontend/src/components/settings-dialog.tsx` (and extracted `settings-surface.tsx`)
  - `app/frontend/src/lib/grid-v2-view-adapters.ts`
  - `app/frontend/src/contexts/grid-v2-workspace-context.tsx`
- **Backend tests (and minor verification/hardening if any gaps surface)**:
  - `app/backend/api/grid_v2_test.go`
  - `app/backend/internal/gridpages/store_ops_test.go`
- **Tests & Demos**:
  - Colocated Vitest unit tests under `app/frontend/src/components/grid/v2/`, `app/frontend/src/components/plan/`, `app/frontend/src/components/`
  - `app/frontend/tests/e2e/grid-v2-plan-settings-tabs.spec.ts` *(new)*
  - `app/frontend/tests/e2e/grid-v2-pane-shell.spec.ts` (update expectations for canonical 6 Settings sections & live Plan Tab view)
  - `app/frontend/tests/demo/grid-v2-plan-settings-tabs.demo.ts` *(new)*
- **Desktop shell**: Check `onShellOpenSettings` handoff in `app/frontend/src/contexts/settings-dialog-context.tsx` — expected to stay frontend-only unless an Electron menu change is needed.

## Open Questions

None — all design boundaries are grounded in `docs/specs/grid-pages/index.md`, `docs/specs/grid-pages/api-v2.md`, `docs/specs/surface-layout.md`, `fab/project/constitution.md`, and the existing API v2 / schema v3 implementation.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Extract a single `SettingsSurface` component backing both inline `kind: settings` Tabs and the `?settings=` overlay | Constitution IV prohibits adding a second settings surface; SHL-188 explicitly calls for rendering the single registry-driven surface inside a regular Tab while backing or replacing the overlay entry point | S:90 R:95 A:95 D:95 |
| 2 | Certain | Persist per-Tab Plan viewport (`mode`, `pan_x`, `pan_y`, `zoom`, `filters`) and Settings `section` through existing API v2 `POST /api/grid/tabs/{tabId}/update` | Backend `gridv2.PlanTabViewport`, `SettingsTabSpec`, and `Store.UpdateTab` already implement schema v3 persistence and preserve `plan_bindings` / Operator / `gridd` ticks when Plan Tabs close | S:90 R:90 A:95 D:95 |
| 3 | Certain | Retain `/plan/$id` route and `?settings=` URL search-param overlay alongside first-class `plan` and `settings` Tabs | Preserves direct URL deep links, non-workspace routes (`/`), and existing `plan-*.spec.ts` / `settings-*.spec.ts` suites while workspace sidebar, Pane `+`, Command Palette, and `⌘,` open first-class Tabs | S:80 R:85 A:85 D:80 |
| 4 | Certain | Align `kind: settings` Tab sections with the 6 canonical `SETTINGS_TABS` (`general`, `appearance`, `agents`, `hosts`, `shortcuts`, `all`) and normalize legacy values via `parseSettingsAddress` | Replaces placeholder 3-button toolbar stub (`hosts`/`connections`/`appearance`) with the real settings registry tabs while keeping existing fixtures and legacy section names backward-compatible | S:75 R:85 A:85 D:80 |
| 5 | Confident | Defer adding a 5th `kind: host` enum member to SHL-159 and keep `TabKind` closed at `terminal`, `webview`, `plan`, `settings` | Schema v3 enforces `CHECK (kind IN ('terminal', 'webview', 'plan', 'settings'))` on `tabs.kind` (`schema.go:83`), `api-v2.md` defines the 4-member closed set, `index.md` leaves per-host overview Tab placement open for SHL-159, and `HostOverviewPage` is already cleanly reachable at `/` via sidebar and palette | S:70 R:75 A:85 D:75 |
| 6 | Confident | Debounce continuous Plan DAG pan/zoom updates (~250 ms, flushed on unmount) while committing discrete mode/filter/zoom-step/Fit actions immediately | Keeps pointer drag and wheel zoom at 60 fps without flooding `POST /api/grid/tabs/{tabId}/update` or triggering CAS `expected_rev` contention | S:75 R:80 A:80 D:75 |
| 7 | Confident | Show a Plan picker when creating a `kind: plan` Tab from Pane `+` or Command Palette without a preselected `project_ref` | Backend `ValidatePlanProjectRef` rejects empty `project_ref: ""`; picking from bound and discovered plans ensures every newly created Plan Tab has a valid project reference and enables opening multiple read-many views of any plan | S:70 R:80 A:85 D:70 |

7 assumptions (4 certain, 3 confident, 0 tentative, 0 unresolved).
