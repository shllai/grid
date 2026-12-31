---
type: memory
description: "Plans sidebar, multi-account project discovery, Link Linear project dialog, DAG navigation, issue inspector and execution-host controls."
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
- `IssueInspector` and `usePlanInspectorResize` manage the side panel. `MobilePlanView` and `PlanMapDrawer` cover smaller screens. The inspector can display result artifacts through `ArtifactPreviewModal`.
- The execution-host selector targets the whole plan. During a save or while active workers exist the selector is disabled. The page tracks optimistic host selection separately from the saved detail and displays write failures. Switching desktop hosts alone does not transfer a running plan.
- Terminal hyperlink classification recognizes same-host and registered-host Plan URLs. The [terminal link handler](/grid/ui/terminal-input.md) sends the action through the shell so a remote plan opens in the correct host context.

`plan-dag.spec.ts` and `plan-clear-queue.spec.ts` exercise graph and human queue interactions. The UI displays server classifications. Scheduling and workflow writes remain server responsibilities.
