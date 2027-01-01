---
type: memory
description: "Plans sidebar, multi-account project discovery, Link Linear project dialog, first-class kind:plan Tabs with read-many per-Tab viewports, /plan/$id DAG route, issue inspector, and execution-host controls."
---
# Plan navigation and inspection

**Domain**: grid/ui

## Discovery and linking

`app/frontend/src/contexts/plan-context.tsx` coordinates Plan actions and the link dialog. The sidebar offers a shortcut to [Linear settings](/grid/ui/settings.md) when unconfigured. With a configured account, the Plans header exposes **Link Linear project** and the empty state offers **Link plan…**. The command palette also offers project linking and project-specific Open actions.

`components/plan/link-plan-dialog.tsx` lists projects from discovery, including projects outside the normal labeled list. Selecting an unlinked project passes its organization slug when present to `linkPlan`. The server applies the project label via `POST /api/plans/{id}/link`. The dialog marks the row linked and the sidebar refreshes. A local binding and a discovery label have distinct effects. A linked but unbound project can open its DAG before the user selects an execution workspace.

The list uses bound and unbound glyphs, multi-account identifiers, progress and per-plan alerts. A missing account, empty list, stale response and individual project failure have separate presentations. Check `plans-link-filter.spec.ts` and `components/sidebar/plans-section.test.tsx` for coverage.

## Plan route

`components/plan/plan-page.tsx` owns the project view on `/plan/$id`. The page coordinates detail refresh, policy edits, the operator target, issue selection, and execution-host and workspace data.

- `dag-layout.ts` computes wave geometry and container frames. `DagCanvas` handles pan, zoom and selection. Keep DOM overlays and the canvas transform in sync so clicking a scaled card selects the intended issue.
- `IssueInspector` and `usePlanInspectorResize` manage the side panel. `MobilePlanView` and `PlanMapDrawer` cover smaller screens. The inspector can display result artifacts through `ArtifactPreviewModal`. On escalated issues carrying `repo_recovery` metadata, `IssueInspector` explains missing `hop`, config, registration, or credentials on the owning host and offers a scoped **Clone & Retry** action (by registered name or validated git URL), retaining the exact `op_id` across ambiguous retries and reconciling pending operations via `GET /api/grid/ops/{opId}` on reconnect (independent of launch preflight UI).
- The execution-host selector targets the whole plan. During a save, while active workers exist for that plan, or while disconnected, the selector is disabled without failing over automatically. The page tracks optimistic host selection separately from the saved detail and displays write failures. Switching desktop hosts alone does not transfer a running plan.
- `hooks/use-plan.ts` (`useIsPlanHostDisconnected`, `usePlanDetail`, `usePlanList`) and `PlanProvider` preserve the last `PlanDetail` snapshot when `/ws/state` is reconnecting or `HostConnection` is disconnected/offline, render dedicated non-fatal disconnected stale indicators (`plan-disconnected-stale-badge` / `mobile-plan-disconnected-stale-badge` naming `owner_host`, distinct from Linear rate-limit `plan-stale-badge`), guard offline mutations, and automatically refetch `GET /api/plans/{id}` on reconnect (261231-jobx-plan-host-execution-reconnect-reconciliation).
- Terminal hyperlink classification recognizes same-host and registered-host Plan URLs. The [terminal link handler](/grid/ui/terminal-input.md) sends the action through the shell so a remote plan opens in the correct host context.

`plan-dag.spec.ts`, `plan-clear-queue.spec.ts`, and `plan-host-reconnect.spec.ts` exercise graph, human queue, disconnect/reconnect stale state, and missing-repo recovery interactions. The UI displays server classifications. Scheduling and workflow writes remain server responsibilities.

## First-class Plan Tabs

Inside a Grid Workspace (`GridV2ShellEntry`), `GridV2PlanTabView` (`app/frontend/src/components/grid/v2/grid-v2-plan-tab-view.tsx`) renders an interactive Plan surface directly inside any Pane (`kind: "plan"`) without duplicating `<Shell>` or `<GridV2Sidebar>`. `adaptGridV2PlanView` and `findPlanBindingForProjectRef` (`app/frontend/src/lib/grid-v2-view-adapters.ts`) resolve both qualified `<org_slug>:<project_slug>` and bare `<project_slug>` `project_ref` values against `workspace.plan_bindings`.

- **Modes & inspection**: Supports both `dag` (`DagCanvas` + `IssueInspector` + `ArtifactPreviewModal`) and `list` (filter-respecting issues grouped by `PLAN_BUCKETS_ORDER`), switching between side-by-side (`>= 720 px`) and bottom-docked (`< 720 px`) `IssueInspector` layout based on measured Pane width. Discussing an issue pre-populates the Grid v2 compose draft (`setComposeText("grid-v2:...")`) for the bound Plan Operator or Host Operator terminal Tab and focuses it.
- **Read-many & per-Tab viewport isolation**: Multiple open `kind: plan` Tabs can reference the same `project_ref` simultaneously across splits, stacked Panes, or Pages. State is keyed by `tab.id`; `DagCanvas` accepts `initialViewport`, `zoomCommand`, and `onViewportChange` so persisted `PlanTabViewport` (`pan_x`, `pan_y`, `zoom`) hydrates without auto-`fitDag()` clobbering, while fresh Tabs without persisted coordinates fit once on mount. Continuous pan and wheel zoom persist via a ~250 ms debounce (flushed synchronously on unmount) while discrete `mode`, `filter`, zoom-step, and `Fit` updates commit immediately through `POST /api/grid/tabs/{tabId}/update`.
- **Opening & close-without-stopping-plan**: Clicking a plan in `GridV2Sidebar` (`PlansSection`) opens a read-many `kind: plan` Tab on the active host Workspace; Pane `+ → Plan` and Command Palette `Open Plan Tab` open `<GridV2PlanPickerDialog>` (`grid-v2-plan-picker-dialog.tsx`) populated from `plan_bindings` and discovered/linked plans so `project_ref` is never empty. Closing one or all `kind: plan` Tabs closes immediately without an active-work confirmation dialog and leaves `plan_bindings`, `plan_issue_links`, `gridd` scheduler ticks, and bound Plan Operator terminal Tabs running untouched. See [workspace state](/grid/ui/workspace.md).

`grid-v2-plan-tab-view.test.tsx`, `dag-canvas.test.tsx`, `app/backend/internal/gridpages/store_ops_test.go`, `app/backend/api/grid_v2_test.go`, `grid-v2-plan-settings-tabs.spec.ts`, and `grid-v2-plan-settings-tabs.demo.ts` cover read-many viewport isolation, Plan picker creation, and close-without-stopping-plan behavior.

## Design Decisions

### Debounced Per-Tab `PlanTabViewport` Persistence with Non-Clobbering Hydration
**Decision**: Key `GridV2PlanTabView` strictly by `tab.id`, hydrate `DagCanvas` directly from `tab.plan.viewport` whenever persisted zoom/pan is present (skipping auto-`fitDag()` overwrite), commit discrete toolbar actions immediately, and debounce continuous pan/zoom updates (~250 ms, flushed on unmount) to `POST /api/grid/tabs/{tabId}/update`.
**Why**: Preserves smooth 60 fps pointer/wheel manipulation without flooding CAS `expected_rev` mutations while guaranteeing true per-Tab viewport isolation across splits, stacks, Page switches, and reloads.
**Rejected**: Persisting every pointermove/wheel tick directly to HTTP (causes CAS contention and jank) or keeping viewport only in local React state (loses per-Tab pan/zoom/filter state on Tab/Page switch or reload).
*Introduced by*: 261231-niwh-plan-settings-tabs
