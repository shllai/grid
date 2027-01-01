# Intake: 3-Layer Plan DAG Tab, Single-Issue State Controls & Pause/Retarget

**Change**: 270101-yu6n-plan-dag-milestones-state-retarget
**Created**: 2027-01-01

## Origin

Initiated from Linear issue **SHL-191** (`SHL-191 — 3-layer Plan DAG Tab (Milestone -> Parent -> Leaf), single-issue state controls & pause/retarget`) under Plan **Grid Pages (`960a9fcf1722`)**, building directly on shipped upstream changes **SHL-188** (first-class read-many `kind: "plan"` Tabs with per-Tab `PlanTabViewport`, PR #44) and **SHL-189** (default Linear workflow states, native Project Milestones, and symmetric `related` links exposed additively on `GET /api/plans/{id}`, PR #23), as well as **SHL-190** (composable planning helpers including `linear.PreservedConsolidationURLs` and `DeleteRelation`) and **SHL-193** (single-field `ExecutionMode` and manual `Done` enforcement).

> Upgrade the Plan DAG Tab UI & API for the 3-layer model, direct Linear state controls, and active-plan retargeting per SHL-150:
> - **3-layer DAG:** Render collapsible native Linear **Milestones** (progress rollup; collapsed Milestones bundle cross-milestone `blocks` edges onto the summary card and hide internal edges), dashed **Parent** (`CONTAINER`) frames, and **Leaf** cards. Show `related` links in the Issue Inspector only (no execution arrow).
> - **Direct single-issue Linear state controls:** Expose team-state transitions directly in the Inspector and task list (starting with `Backlog ↔ Todo`; no multi-select bulk changes in v1). Moving `In Progress → Backlog` stops future dispatch/retries while leaving any live worker running as-is. Surface stale edits (`updatedAt`) and Linear permission failures cleanly.
> - **Pause & retarget active plan:** Pause new dispatch without interrupting running workers; preview affected tasks, branches, open PRs, dirty/unpushed worktrees, and downstream blockers; support keeping the same issue or creating a linked replacement issue that preserves evidence, rewires `blocks`, marks superseded distinctly, and keeps later waves in `Backlog`.
> - **Completion test:** Backend API tests + frontend unit/Playwright tests + `just demo` video covering collapsed Milestones, state changes, and pause/retarget preview.
> - **In this PR** — Document DAG grouping, state changes and the pause and retarget flow in the plan spec.

Reference visuals and scenarios live locally in `docs/specs/grid-pages/mock.html` (leads on UI) and `docs/specs/grid-pages/design-study.html` (scenarios). Policy: `authority: deliver`, `merge_mode: merge-auto`, `base_branch: main`.

## Why

1. **Plan DAG lacks Milestone structure and visual scale control**: Upstream SHL-189 already returns native Linear `milestones`, per-issue `milestone_id`/`milestone_name`, and symmetric `related` links on `GET /api/plans/{id}`, yet `dag-layout.ts`, `DagCanvas`, List mode, and `IssueInspector` still render a flat 2-layer graph (Parent `CONTAINER` + Leaf) with no Milestone grouping, no collapse/edge-bundling for completed or deferred chapters, no clickable minimap, and no `related` context links in the Inspector. Large multi-milestone plans quickly become unreadable without collapsible chapter rollups.
2. **Issue state edits are hidden, unsafe against concurrent edits, and block active-work deferral**: Today `IssueInspector` hides `Backlog ↔ Ready` inside `⋯ More actions`, List mode has zero inline state controls, `In Progress → Backlog` is not exposed in the UI, `POST /api/plans/{id}/issues/{key}/state` performs no `updatedAt` optimistic-concurrency check, and Linear permission errors collapse into a generic `502 Bad Gateway`. Users editing an active plan alongside Linear risk silent overwrites, opaque errors, or inability to stop future retries without killing a live worker.
3. **No safe way to pause dispatch or retarget an in-flight plan**: `planmachine.Tick` currently dispatches `AIFrontier` leaves even when a Linear project is in `paused` status, there is no `POST /api/plans/{id}/pause` endpoint or toolbar toggle, and retargeting a plan mid-flight requires manual git inspection and manual Linear issue/relation edits (risking forgotten dirty/unpushed worktrees, broken `blocks` edges triggering fail-closed `canceled_edge` holds, lost evidence URLs, or accidental dispatch of later waves).
4. **Plan spec parity**: `docs/specs/plan-to-plan/spec-plan-machine.md` needs the concrete contracts for 3-layer DAG grouping, single-issue state controls, and the pause/retarget flow documented alongside the implementation.

## What Changes

### 1. 3-Layer Plan DAG (Milestone → Parent → Leaf), Minimap & Inspector `related` Links

#### Backend (`app/backend/api/plans_view.go`, `app/backend/internal/linear/`)
- Expose additive read fields on `GET /api/plans/{id}` (`planDetail`, `planProjectView`, `planIssueView`):
  - `planProjectView.state` (`string` — Linear project status type e.g. `started`, `paused`, `planned`, `completed`, `canceled`) and `planProjectView.paused` (`bool` — `true` when `state == "paused"` or `policy.paused` is true).
  - `planDetail.team_states` (`[]linear.WorkflowState`, `omitempty` — cached team workflow states from `TeamSchema`, so the UI renders team-native labels such as `Todo` vs `Ready`).
  - `planIssueView.state_name` (`string` — raw Linear team state name), `planIssueView.updated_at` (`time.Time`, RFC3339Nano), and `planIssueView.superseded_by` (`string`, `omitempty` — replacement issue key derived via `linear.ExtractSupersededBy`).
- Add `linear.SupersededCommentPrefix = "Superseded by "` and `linear.ExtractSupersededBy(iss linear.Issue) string` in `app/backend/internal/linear/` to distinguish superseded issues (`superseded_by != ""` while in default Linear `Canceled` state) from ordinary `Canceled` and `Done` issues without creating any custom Linear workflow state.

#### Frontend Layout & Canvas (`app/frontend/src/components/plan/dag-layout.ts`, `dag-canvas.tsx`)
- Extend `computeDagLayout` with optional `milestones?: readonly PlanMilestone[]` and `collapsedMilestoneIds?: ReadonlySet<string>`:
  - **When `milestones` is non-empty**:
    - Group visible issues by `milestone_id` in server-provided `(sort_order, name, id)` order; place visible issues with no `milestone_id` in a trailing synthetic group (`id: "__unassigned__"`, `name: "No milestone"`). Empty milestones (after visibility/canceled filtering) are omitted or shown cleanly when non-empty.
    - Compute per-milestone progress rollup: `totalCount`, `doneCount`, `runningCount`, `inReviewCount`, `needsYouCount`, `backlogCount`, `blockedCount` (counting leaf issues, never double-counting `CONTAINER` parents).
    - **Expanded Milestone**: Render a labeled Milestone container frame with collapse button (`▾`), milestone name, optional `target_date`, progress rollup (`done/total`, completion checkmark when all leaves are Done), containing its dashed **Parent (`CONTAINER`)** frames and **Leaf** cards.
    - **Collapsed Milestone**: Hide all internal Leaf cards, internal Parent frames, and edges whose `from` and `to` both belong to that collapsed Milestone. Render a compact clickable Milestone summary card (`▸`, progress rollup, and bundled incoming/outgoing blocker count badges).
    - **Cross-milestone `blocks` edge bundling**: Redirect any directed `blocks` edge whose source or target resides inside a collapsed Milestone to that collapsed Milestone's summary card. Deduplicate parallel directed edges sharing the same `(effectiveFromId, effectiveToId)` into one bundled `DagEdgeLayout` carrying `bundledCount` (rendered as a `×N` badge when `> 1`), `bundledPairs` metadata for tooltip/inspection, and worst-case status priority (`canceled` > `pending` > `stacked` > `satisfied`).
  - **When `milestones` is empty**: Preserve the existing 2-layer Parent `CONTAINER` → Leaf layout with zero behavioral regressions.
  - **Strict `related` exclusion**: Never create DAG edges, wave constraints, or bundled edge counts from `issue.related`.
  - **Superseded leaf styling**: When `issue.superseded_by` is populated, render a distinct `Superseded → <KEY>` badge and visual treatment on the card (and in Inspector/List), clearly distinct from ordinary `Canceled` and `Done`.
- **Clickable Minimap** in `DagCanvas`: Render a compact floating minimap overlay displaying milestones/nodes and the active viewport rectangle; clicking (or dragging) in the minimap pans the canvas smoothly to the chosen coordinate/Milestone, firing `onViewportChange(..., "pan")` so per-Tab viewport persistence stays synchronized.
- **Independent per-Tab Milestone collapse persistence**: Store collapsed milestone IDs in `PlanTabViewport.Filters["collapsed_milestones"]` (sorted comma-separated IDs) via `serializePlanViewportFilters` / `adaptGridV2PlanView` in `app/frontend/src/lib/grid-v2-view-adapters.ts`, so multiple open read-many `kind: "plan"` Tabs of the same plan collapse/expand Milestones independently without changing schema v3 or `gridv2.PlanTabViewport`. Standalone `/plan/$id` keeps collapse state in local component state.
- **List Mode Milestone Grouping** (`GridV2PlanTabView` and `/plan/$id`): When the plan has native Milestones, group List mode rows under collapsible Milestone headers with progress rollups (plus trailing `No milestone` group if any unassigned issues exist), while continuing to respect active bucket filters.

#### Issue Inspector (`app/frontend/src/components/plan/issue-inspector.tsx`)
- Display **Milestone** metadata row (`issue.milestone_name`) when assigned, and **Superseded by `<KEY>`** clickable banner/link when `issue.superseded_by` is set.
- Add a dedicated **Related (context)** section under Dependencies showing `issue.related` links (clickable to select the related issue inside the plan DAG/Inspector, with clear caption that `related` links carry no execution arrow or blocking semantics).

### 2. Direct Single-Issue Linear State Controls

#### Backend (`app/backend/internal/linear/`, `app/backend/internal/planmachine/`, `app/backend/api/plans.go`)
- Add typed `linear.PermissionError` in `app/backend/internal/linear/client.go`:
  - Detect HTTP `403 Forbidden` and GraphQL errors carrying `FORBIDDEN`, `PERMISSION_DENIED`, `AUTHENTICATION_ERROR` extension codes or permission-denied messages, returning `*linear.PermissionError`.
  - Map `*linear.PermissionError` in `api/plans.go` (`planErrorStatus` / `writePlanError`) to HTTP `403 Forbidden` with structured JSON `{ "code": "linear_permission_denied", "error": "..." }`.
- Upgrade `POST /api/plans/{id}/issues/{key}/state` (`planStateBody` & `handlePlanState` in `app/backend/api/plans.go`):
  - Add optional `expected_updated_at` (`string`, RFC3339 / RFC3339Nano) to `planStateBody`.
  - Before calling `planmachine.MoveIssue`, fetch fresh live issue state (`client.GetIssue(ctx, issue.ID)`). If `expected_updated_at` is non-empty, parse it (invalid timestamp → `400 invalid_request`) and compare `expected.UTC().Truncate(time.Millisecond)` against `fresh.UpdatedAt.UTC().Truncate(time.Millisecond)`. On mismatch, abort without mutating Linear and return HTTP `409 Conflict` with:
    ```json
    {
      "code": "stale_issue",
      "error": "SHL-191 was modified in Linear since last loaded; refresh and retry",
      "issue": "SHL-191",
      "current_state": "In Progress",
      "current_canonical_state": "In Progress",
      "current_updated_at": "2027-01-01T01:26:00.123Z"
    }
    ```
  - Allow single-issue transitions across team default states permitted by the Plan Machine: `Backlog`, `Todo`/`Ready`, `Canceled` (plus legacy `Needs Input` when supported), while preserving `refuseManualPlanDone` (`409 manual_done_blocked` for non-`human` modes, `400` directing `human` mode to `/answer`) and rejecting manual `In Progress` / `In Review` claims.
  - **`In Progress → Backlog` non-interrupting invariant**:
    - Succeeds cleanly in Linear (`MoveIssue` → `Backlog`), never kills or closes any live worker Tab/pane/process, and never deletes its worktree.
    - Inspect live tabs / attempts for the issue and return additive fields on `planStateResponse`:
      ```json
      {
        "issue": "SHL-191",
        "state": "Backlog",
        "state_name": "Backlog",
        "updated_at": "2027-01-01T01:27:00Z",
        "worker_still_running": true,
        "live_tabs": 1,
        "woke": []
      }
      ```
    - Verify in `app/backend/internal/planmachine/tick.go` (with dedicated unit tests in `tick_test.go`) that a `Backlog` issue with an existing live or exited Autopilot attempt is NEVER auto-repaired to `In Progress`, NEVER auto-retried, and NEVER dispatched by `Tick`, while its live worker Tab continues uninterrupted.
  - No bulk / multi-select state mutation endpoint in v1.

#### Frontend (`app/frontend/src/api/client.ts`, `issue-inspector.tsx`, `grid-v2-plan-tab-view.tsx`, `plan-page.tsx`)
- Update `movePlanIssue` in `app/frontend/src/api/client.ts` to accept optional `expectedUpdatedAt?: string` and return typed `PlanStateResponse` (`state`, `state_name`, `updated_at`, `worker_still_running`, `live_tabs`), preserving structured `ApiError` fields (`code`, `current_state`, `current_canonical_state`, `current_updated_at`).
- **Issue Inspector direct state control**:
  - Render a prominent **Linear State** control directly in the Inspector (not buried in `⋯ More actions`) for non-container issues:
    - Shows the team-native state name (preferring `Todo` when team schema contains `Todo`, else `Ready`).
    - Provides direct one-click quick toggle for `Backlog ↔ Todo` and direct `→ Backlog` transition when `In Progress` (with inline helper text: *"Moving In Progress → Backlog stops future dispatch/retries; any live worker keeps running."*).
    - Keeps manual `Done` disabled with mode-specific explanation (matching `refuseManualPlanDone`).
    - Always sends `expected_updated_at: issue.updated_at`.
- **Task List inline single-issue state control**:
  - In `GridV2PlanTabView` List mode (and `/plan/$id` list/mobile rows), add an inline single-issue state button/select (`Backlog ↔ Todo`, and `→ Backlog` on `In Progress`) per non-container, non-terminal leaf row (stopping row-selection propagation on click). Strictly single-issue — no multi-select checkboxes or bulk toolbar in v1.
- **Clean conflict & permission UX**:
  - When `ApiError.code === "stale_issue"` (`409`): show an inline stale-edit alert with the server's `current_state` & `current_updated_at` and a **Refresh** action button (plus ability to re-apply after refreshing).
  - When `ApiError.code === "linear_permission_denied"` (`403`): show an inline permission error alert naming the Linear account and explaining the missing Linear team write permission.
  - When `worker_still_running === true` after `In Progress → Backlog`: display a clear toast/inline confirmation that future dispatch/retries are stopped while the live worker Tab continues running.

### 3. Pause & Retarget Active Plan

#### Backend — Pause Dispatch (`app/backend/internal/planmachine/tick.go`, `app/backend/internal/linear/`, `app/backend/api/plans.go`)
- Add `Paused bool` to `linear.ProjectPolicy` / `linear.PolicyPatch` (fallback when a Linear workspace lacks a `paused` project status) and `linear.IsPlanPaused(proj linear.Project) bool` returning `true` when `ParseProjectStatusType(proj.State) == ProjectStatusPaused || proj.Policy.Paused`.
- Gate new dispatch in `planmachine.Tick`:
  - When `linear.IsPlanPaused(g.Project)` is `true`:
    - Continue reconciling existing `In Progress` / `In Review` workers (PR merges, verified results, live tab stamping) so running workers are NEVER interrupted and completed work still reconciles cleanly.
    - Skip all new dispatches, retries, and `ActionRepairClaim` spawns (`TickResult.DispatchPaused = true`), logging zero spawns and touching zero running worker panes.
- Add `POST /api/plans/{id}/pause` (under `X-Grid-Api-Version: 2`, registered in `app/backend/api/router.go`):
  - Request: `{ "paused": true | false, "op_id"?: string }`.
  - Updates Linear Project status to `ProjectStatusPaused` (when pausing) or `ProjectStatusStarted` / `ProjectStatusPlanned` (when resuming — `started` if any issue is active/done, else `planned`). If `UpdateProjectStatus` fails because the workspace has no `paused` status, falls back to updating `## Policy` `paused: true|false` via `UpdateProjectContent`.
  - Never stops or kills running workers; returns `{ "project_slug", "paused", "project_state", "live_workers", "op_id", "idempotent_replay", "woke" }`.
  - Invalidates cache, broadcasts `/ws/state` `event: plans`, and wakes bound workspaces when resuming (`paused: false`).

#### Backend — Retarget Preview & Apply (`app/backend/internal/planmachine/retarget.go`, `app/backend/api/plans_retarget.go`)
- Add `POST /api/plans/{id}/retarget/preview` (read-only `POST` per Constitution IX):
  - Request:
    ```json
    {
      "issue_keys": ["SHL-191"],
      "keep_later_waves_backlog": true
    }
    ```
    When `issue_keys` is omitted/empty, previews all active (`In Progress`, `In Review`, `Ready`/`Todo`) non-container issues in the plan.
  - Inspects on the owning host (all git subprocesses via `exec.CommandContext` with bounded 5s timeout — Constitution I):
    - Per affected issue: `identifier`, `title`, `canonical_state`, `state_name`, `execution_mode`, `repo`, `milestone_id`, `milestone_name`, `updated_at`, `live_tabs` (`tab_id`, `name`, `agent_state`, `url`), `branch`, `worktree` (`path`, `exists`, `dirty`, `modified_count`, `untracked_count`, `unpushed_commits`, `has_upstream`, `sample_dirty_files`, `error`), `pr` (`number`, `url`, `state`, `is_draft`, `checks`, `review`), `direct_dependents`, and `recommended_strategy` (`"keep_issue"` | `"replace_issue"`).
    - Plan-wide `downstream_blockers`: deduplicated list of downstream non-terminal issues transitively blocked by the targeted issues (`identifier`, `title`, `canonical_state`, `milestone_name`, `blocked_by_targets`, `would_move_to_backlog`).
    - Summary counters: `live_worker_count`, `open_pr_count`, `dirty_worktree_count`, `unpushed_worktree_count`, `downstream_count`, `later_wave_backlog_count`, `already_paused`.
- Add `POST /api/plans/{id}/retarget` (mutating `POST`, `op_id` idempotent via `beginPlanOp`):
  - Request:
    ```json
    {
      "op_id": "op_...",
      "pause_dispatch": true,
      "keep_later_waves_backlog": true,
      "targets": [
        {
          "issue_key": "SHL-191",
          "strategy": "keep_issue",
          "expected_updated_at": "2027-01-01T01:26:00Z",
          "target_state": "Backlog",
          "reason": "Re-scope API contract before next attempt"
        },
        {
          "issue_key": "SHL-195",
          "strategy": "replace_issue",
          "expected_updated_at": "2027-01-01T01:26:00Z",
          "replacement_title": "New scoped deliverable",
          "replacement_description": "...",
          "replacement_repo": "grid",
          "replacement_mode": "fab",
          "replacement_state": "Backlog",
          "reason": "Deliverable identity changed"
        }
      ]
    }
    ```
  - Execution semantics:
    1. Validate all targets (`keep_issue` / `replace_issue` via closed Go enum `RetargetStrategy` with `ParseRetargetStrategy`), check `expected_updated_at` against live Linear issues (`409 stale_issue` on mismatch before writing), and verify cycle-safety for any `blocks` rewiring before mutating Linear.
    2. If `pause_dispatch` is `true` and the plan is not already paused, pause dispatch first (without interrupting any running workers).
    3. For `"keep_issue"`: post structured retarget comment (`Retargeted by Plan Machine: <reason>`), transition issue to `target_state` (`Backlog` or `Todo`/`Ready`; default `Backlog`), leaving any live worker Tab running untouched.
    4. For `"replace_issue"`:
       - Create linked replacement Linear issue in the same project (`CreateIssue`) with inherited or overridden milestone (`UpdateIssueMilestone`), parent (`ParentID`), labels (`repo:<name>`, `exec:<mode>`), and initial state (`Backlog` by default, or `Todo` if explicitly requested).
       - Post an idempotent evidence-preservation consolidation comment on the replacement issue reusing `linear.PreservedConsolidationURLs` plus original issue URL, open PR link(s), latest `## Result` excerpt, worktree/branch metadata, and original relation summary.
       - **Rewire `blocks` edges**: for every incoming `B blocks old`, create `B blocks replacement`; for every outgoing `old blocks D`, create `replacement blocks D` and remove `old blocks D` (`DeleteRelation` via `BlockRelationIDs`) so the superseded issue does NOT fail-closed block downstream work `D`.
       - Wire symmetric `related` relation between `old` and `replacement`.
       - Post structured supersession comment (`Superseded by <NEW-KEY>: <reason>`) on `old` and move `old` to `Canceled` (default Linear state; derived as `superseded_by: <NEW-KEY>` in `planIssueView`).
    5. If `keep_later_waves_backlog` is `true`: transition downstream non-terminal `Ready`/`Todo` issues (excluding targeted issues and their newly created replacements) to `Backlog` so later waves remain deferred until the user resumes and promotes them.
    6. Invalidate cache, broadcast `/ws/state` `event: plans`, and commit `op_id` receipt returning per-target outcomes, `deferred_to_backlog`, `paused`, and `live_workers`.

#### Frontend — Pause & Retarget UI (`grid-v2-tab-toolbar.tsx`, `grid-v2-plan-tab-view.tsx`, `plan-page.tsx`, `plan-retarget-modal.tsx`, `lib/palette/plan.ts`)
- **Pause/Resume Dispatch button**: Add Pause (`⏸`) / Resume (`▶`) control to the `kind: "plan"` section of `GridV2TabToolbar`, `/plan/$id` header, and Command Palette (`Pause Plan Dispatch` / `Resume Plan Dispatch`). When paused, render a clear status banner (`Dispatch paused — running workers continue; no new launches.`) in the DAG/List view.
- **Retarget Active Plan Modal** (`app/frontend/src/components/plan/plan-retarget-modal.tsx`):
  - Reachable from the Plan Tab Toolbar (`Retarget…`), Issue Inspector (`Retarget…`), `/plan/$id` header, and Command Palette (`Retarget Active Plan`, Constitution V).
  - Loads `POST /api/plans/{id}/retarget/preview` and renders:
    - Affected tasks table/cards with live worker Tab indicators, branch names, open PR badges, dirty/unpushed worktree warning badges (modified/untracked/unpushed commit counts), and downstream blocker list.
    - Per-task strategy toggle: **Keep same issue (new attempt)** vs **Create linked replacement issue** (revealing title, repo, mode, reason, and `blocks` rewiring summary).
    - Checkboxes for **Pause new dispatch** (default checked) and **Keep later waves in Backlog** (default checked).
    - Confirm action calling `POST /api/plans/{id}/retarget` with fresh `op_id`, surfacing stale-edit (`409`) or permission (`403`) errors cleanly, and showing the completion receipt (with links to created replacement issues and deferred later-wave keys).

### 4. Plan Specification Documentation (`docs/specs/plan-to-plan/spec-plan-machine.md`)
- Document in `docs/specs/plan-to-plan/spec-plan-machine.md`:
  - 3-layer DAG grouping (native Milestone containers, collapse & cross-milestone `blocks` bundling, dashed Parent `CONTAINER` frames, Leaf cards, `related` links in Inspector only, per-Tab collapsed-milestone viewport persistence, clickable minimap).
  - Direct single-issue state changes (`Backlog ↔ Todo`, non-interrupting `In Progress → Backlog`, `expected_updated_at` stale-edit `409 stale_issue` handling, `403 linear_permission_denied` handling, manual `Done` block, no bulk changes in v1).
  - Pause & retarget flow (pausing new dispatch via Linear `paused` status while leaving live workers running; preview of affected tasks, branches, open PRs, dirty/unpushed worktrees, and downstream blockers; keep-same-issue vs linked-replacement issue with evidence preservation, cycle-safe `blocks` rewiring, distinct `Superseded` derivation, and keeping later waves in `Backlog`).

### 5. Testing & PR Evidence (`just demo`)
- **Backend Go tests** (`just test-backend`, `just test-backend-race`):
  - `internal/linear`: `PermissionError` detection (HTTP 403 + GraphQL `FORBIDDEN`/`PERMISSION_DENIED`), `ExtractSupersededBy`, `IsPlanPaused`, `PolicyPatch.Paused`.
  - `internal/planmachine`: `Tick` pauses new dispatch when project is `paused` while continuing to reconcile live workers; `Backlog` issue with existing live/exited attempt is never re-dispatched or retried; retarget preview accurately reports dirty/unpushed git worktrees, open PRs, branches, live tabs, and downstream blockers; retarget apply (`keep_issue` and `replace_issue`) preserves evidence URLs, rewires `blocks` without leaving stale fail-closed edges, rejects cycles fail-closed, marks `Superseded by <KEY>`, and moves later waves to `Backlog`.
  - `api`: `GET /api/plans/{id}` returns `project.state`, `project.paused`, `team_states`, `issue.updated_at`, `issue.state_name`, `issue.superseded_by`; `POST .../state` enforces `expected_updated_at` (`409 stale_issue`), maps permission failures (`403 linear_permission_denied`), preserves manual `Done` block, handles `In Progress -> Backlog` with `worker_still_running: true`; `POST .../pause`, `POST .../retarget/preview`, `POST .../retarget` (including `op_id` idempotent replay).
- **Frontend unit tests** (Vitest):
  - `dag-layout.test.ts`: 3-layer Milestone grouping, unassigned fallback, collapse hiding internal edges, cross-milestone `blocks` bundling & dedupe counts, `related` strictly excluded from edges, superseded metadata.
  - `dag-canvas.test.tsx`: Milestone collapse toggle, bundled edge rendering, clickable minimap panning, superseded badge.
  - `issue-inspector.test.tsx`: `related` context links (clickable), Milestone display, direct `Backlog ↔ Todo` & `In Progress → Backlog` controls, `409 stale_issue` conflict banner, `403 linear_permission_denied` banner.
  - `grid-v2-plan-tab-view.test.tsx` & `plan-retarget-modal.test.tsx`: per-Tab independent Milestone collapse persistence in `PlanTabViewport.Filters`, List mode Milestone grouping + inline single-issue state toggle, Pause/Resume toolbar control, Retarget preview & apply modal (keep & replace).
- **Playwright E2E tests** (`app/frontend/tests/e2e/plan-dag-controls.spec.ts` with Constitution § Test Intent Comments):
  - 3-layer Milestone collapse + cross-milestone bundled `blocks` edge + `related` in Inspector only.
  - Direct single-issue `Backlog ↔ Todo` and `In Progress → Backlog` transitions in Inspector & List mode, plus stale-edit (`409`) and permission-denied (`403`) error surfacing.
  - Pause dispatch toggle + Retarget preview (showing branch, PR, dirty/unpushed worktree, downstream blockers) and apply (`keep_issue` & `replace_issue` marking superseded distinctly and keeping later waves in `Backlog`).
- **`just demo` PR Evidence** (`app/frontend/tests/demo/plan-dag-controls.demo.ts`):
  - Desktop & mobile Before/After recordings demonstrating collapsed Milestones with bundled edges, direct single-issue state changes, and the Pause & Retarget preview/apply flow.

## Affected Memory

- `grid/ui/plans`: (modify) Document 3-layer Milestone DAG layout & collapse edge-bundling, clickable minimap, per-Tab `collapsed_milestones` viewport persistence, List mode Milestone grouping, Inspector `related` links, direct single-issue state controls with stale/permission handling, and Pause/Retarget UI & Command Palette actions.
- `grid/automation/plan-machine`: (modify) Document dispatch pause gating (`ProjectStatusPaused` / `policy.paused`), `In Progress -> Backlog` non-interrupting invariant, `expected_updated_at` stale-edit `409` & `linear.PermissionError` `403` contracts, `Superseded by` derivation, and active-plan retarget preview/apply (`keep_issue` & `replace_issue` with evidence preservation, cycle-safe `blocks` rewiring, and later-wave `Backlog` deferral).
- `grid/api-and-sockets`: (modify) Document new/updated plan routes (`POST /api/plans/{id}/pause`, `POST /api/plans/{id}/retarget/preview`, `POST /api/plans/{id}/retarget`, and upgraded `POST /api/plans/{id}/issues/{key}/state` + `GET /api/plans/{id}` additive fields).

## Impact

- **Backend Go (`app/backend/`)**:
  - `internal/linear/`: `types.go`, `parse.go`, `client.go`, `consolidate.go`, `frontier.go`, plus tests
  - `internal/planmachine/`: `tick.go`, `types.go`, `retarget.go` (new), plus tests
  - `api/`: `router.go`, `plans.go`, `plans_view.go`, `plans_retarget.go` (new), plus tests
- **Frontend SPA (`app/frontend/`)**:
  - `src/api/client.ts` & `src/api/client.plans.test.ts`
  - `src/lib/grid-v2-view-adapters.ts` & `src/lib/palette/plan.ts`
  - `src/components/plan/`: `dag-layout.ts`, `dag-canvas.tsx`, `issue-inspector.tsx`, `plan-page.tsx`, `mobile-plan-view.tsx`, `plan-retarget-modal.tsx` (new), plus unit tests
  - `src/components/grid/v2/`: `grid-v2-plan-tab-view.tsx`, `grid-v2-tab-toolbar.tsx`, `grid-v2-pane.tsx`, plus unit tests
  - `tests/e2e/plan-dag-controls.spec.ts` (new) & `tests/demo/plan-dag-controls.demo.ts` (new)
- **Specs & Docs**:
  - `docs/specs/plan-to-plan/spec-plan-machine.md`
- **No schema migration**: Reuses SQLite schema v3 (`PlanTabViewport.Filters`) and default Linear workflow states (zero custom Linear workflow states).

## Open Questions

None — all design constraints are resolved by SHL-191, `docs/specs/plan-to-plan/spec-plan-machine.md`, `docs/specs/grid-pages/mock.html`, `docs/specs/grid-pages/design-study.html`, upstream PRs #23 and #44, and the Grid Constitution.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Store plan dispatch pause durably via Linear Project Status `paused` (`linear.ProjectStatusPaused`), with `## Policy` `paused` fallback only if a workspace lacks a `paused` project status | Constitution II ("Linear holds the plan" & Disposable Daemon); `tick.go` `desiredProjectStatus` already preserves `ProjectStatusPaused` as a human override and `client.go` already implements `UpdateProjectStatus` | S:80 R:85 A:90 D:85 |
| 2 | Certain | Persist per-Tab collapsed Milestone IDs inside `PlanTabViewport.Filters["collapsed_milestones"]` (sorted comma-separated IDs) | `PlanTabViewport.Filters` (`map[string]string`) already persists per-Tab on schema v3 via `POST /api/grid/tabs/{tabId}/update`, keeping read-many Plan Tabs independent without a schema migration | S:75 R:90 A:90 D:85 |
| 3 | Certain | Derive distinct `Superseded` status (`superseded_by`) from a structured `Superseded by <NEW-KEY>` comment paired with default Linear `Canceled` state and symmetric `related` link | Upstream SHL-189 forbids creating custom Linear workflow states (`EnsureTeamSchema` issues zero `workflowStateCreate`); structured lifecycle comments match existing derived Needs You / alert conventions | S:85 R:80 A:95 D:90 |
| 4 | Certain | Rewire outgoing `old blocks D` → `replacement blocks D` (deleting `old blocks D`) and incoming `B blocks old` → `B blocks replacement` after pre-validating cycle safety on `replace_issue` | Explicitly required by SHL-191 ("rewires `blocks`, marks superseded distinctly"); removing `old blocks D` prevents the canceled superseded issue from triggering fail-closed `canceled_edge` holds on downstream work | S:90 R:70 A:85 D:85 |
| 5 | Certain | Enforce `expected_updated_at` stale-edit checks at millisecond precision (`409 stale_issue` with live state & timestamp) only when the field is provided | Satisfies SHL-191 stale-edit surfacing for UI callers while remaining backward-compatible with existing CLI/test callers of `POST /api/plans/{id}/issues/{key}/state` | S:80 R:90 A:85 D:80 |
| 6 | Certain | Group unassigned issues under a trailing collapsible `No milestone` container only when a plan defines at least one Milestone; preserve the existing 2-layer DAG when a plan has zero Milestones | Progressive enhancement that keeps existing milestone-free plans and tests clean with zero empty wrapper noise | S:70 R:90 A:85 D:75 |
| 7 | Confident | Default `pause_dispatch: true` and `keep_later_waves_backlog: true` in the Retarget UI/API (both user-toggleable before confirmation) | Fail-safe default aligned with SHL-191 ("Pause & retarget active plan ... keeps later waves in `Backlog`") while still allowing advanced overrides | S:75 R:90 A:75 D:70 |
| 8 | Certain | Use `POST` under `X-Grid-Api-Version: 2` for `/api/plans/{id}/pause`, `/api/plans/{id}/retarget/preview`, and `/api/plans/{id}/retarget` | Constitution IX (Uniform HTTP Verb: `GET` for simple reads, `POST` for mutations and payload-bearing actions) and `docs/specs/grid-pages/api-v2.md` | S:85 R:85 A:95 D:90 |

8 assumptions (7 certain, 1 confident, 0 tentative, 0 unresolved).
