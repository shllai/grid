# Plan: 3-Layer Plan DAG Tab, Single-Issue State Controls & Pause/Retarget

**Change**: 270101-yu6n-plan-dag-milestones-state-retarget
**Intake**: `intake.md`

## Requirements

### Linear & Plan Machine Backend

#### R1: Linear Permission Error Classification & Superseded Derivation
The Linear client (`app/backend/internal/linear/client.go`) MUST return a typed `*linear.PermissionError` when Linear responds with HTTP `403` or GraphQL error extension codes `FORBIDDEN`, `PERMISSION_DENIED`, or `AUTHENTICATION_ERROR` (or explicit permission-denied messages), and `api/plans.go` MUST map `*linear.PermissionError` to HTTP `403 Forbidden` with structured JSON `{"code":"linear_permission_denied","error":"..."}`. `internal/linear` MUST also define `SupersededCommentPrefix = "Superseded by "` and `ExtractSupersededBy(iss Issue) string` so superseded issues (in default Linear `Canceled` state with a structured supersession comment) are distinguished from ordinary `Canceled` and `Done` issues without creating custom Linear workflow states.

- **GIVEN** a Linear GraphQL mutation fails with HTTP `403` or `extensions.code: "FORBIDDEN"`
- **WHEN** `POST /api/plans/{id}/issues/{key}/state`, `POST /api/plans/{id}/pause`, or `POST /api/plans/{id}/retarget` calls Linear
- **THEN** the endpoint returns HTTP `403` with `code: "linear_permission_denied"` and a sanitized diagnostic message naming the failure cleanly (not `502 Bad Gateway`)

- **GIVEN** an issue in `Canceled` state carries a comment starting with `Superseded by SHL-250:`
- **WHEN** `linear.ExtractSupersededBy(iss)` runs and `GET /api/plans/{id}` renders `planIssueView`
- **THEN** `superseded_by` is `"SHL-250"`, distinguishing it from ordinary `Canceled` issues (`superseded_by` omitted) and `Done` issues

#### R2: Additive Plan Detail Wire Metadata
`GET /api/plans/{id}` (`app/backend/api/plans_view.go`) MUST expose additive metadata fields without breaking existing consumers:
- `project.state` (`string` — Linear project status type) and `project.paused` (`bool` — derived via `linear.IsPlanPaused(g.Project)`).
- `team_states` (`[]linear.WorkflowState`, `omitempty` — team workflow states from `TeamSchema` so the UI renders team-native names like `Todo` vs `Ready`).
- Per-issue `state_name` (`string` — raw Linear team state name), `updated_at` (`time.Time`), and `superseded_by` (`string`, `omitempty`).

- **GIVEN** a Linear plan whose team uses default workflow states (`Backlog`, `Todo`, `In Progress`, `Done`, `Canceled`) and whose project status is `paused`
- **WHEN** a client calls `GET /api/plans/{id}`
- **THEN** the response includes `project.state: "paused"`, `project.paused: true`, `team_states` containing `Backlog`/`Todo`/`In Progress`/`Done`/`Canceled`, and each issue includes `state_name`, `updated_at`, and `superseded_by` (when superseded)

#### R3: Optimistic Concurrency & Non-Interrupting `In Progress → Backlog` State Transitions
`POST /api/plans/{id}/issues/{key}/state` (`app/backend/api/plans.go`) MUST:
1. Accept optional `expected_updated_at` (RFC3339/RFC3339Nano); reject malformed values with `400 invalid_request`.
2. Re-fetch live issue state via `client.GetIssue` before mutating; when `expected_updated_at` is provided and differs from live `fresh.UpdatedAt` at millisecond precision (`UTC().Truncate(time.Millisecond)`), abort without mutating Linear and return HTTP `409 Conflict` with `code: "stale_issue"`, `issue`, `current_state`, `current_canonical_state`, and `current_updated_at`.
3. Preserve manual `Done` refusal (`refuseManualPlanDone` — `409 manual_done_blocked` for non-`human` modes, `400` directing `human` mode to `/answer`) and reject manual `In Progress` / `In Review` claims.
4. Allow single-issue `In Progress → Backlog` transitions without killing, closing, or interrupting any live worker Tab/pane/worktree, returning additive `state_name`, `updated_at`, `worker_still_running`, and `live_tabs` in the response.
5. `planmachine.Tick` (`app/backend/internal/planmachine/tick.go`) MUST NEVER auto-repair, auto-retry, or dispatch an issue in `Backlog` even when a live or exited Autopilot attempt exists for it.

- **GIVEN** issue `SHL-191` was edited in Linear after the UI loaded it (`updated_at` advanced)
- **WHEN** the UI posts `POST /api/plans/{id}/issues/SHL-191/state` with the older `expected_updated_at`
- **THEN** the server makes zero Linear write mutations and returns HTTP `409` with `code: "stale_issue"`, `current_state`, and `current_updated_at`

- **GIVEN** issue `SHL-191` is `In Progress` with a live worker Tab running
- **WHEN** the user transitions `SHL-191` to `Backlog` via `POST /api/plans/{id}/issues/SHL-191/state` and `planmachine.Tick` runs afterwards
- **THEN** Linear transitions to `Backlog`, the response carries `worker_still_running: true` and `live_tabs: 1`, the live worker Tab stays untouched, and `Tick` schedules zero retries or new dispatches for `SHL-191`

#### R4: Pause & Resume Plan Dispatch Without Interrupting Running Workers
`internal/linear` MUST support `ProjectPolicy.Paused` / `PolicyPatch.Paused` and `IsPlanPaused(proj Project) bool` (`ParseProjectStatusType(proj.State) == ProjectStatusPaused || proj.Policy.Paused`). `planmachine.Tick` MUST gate new dispatch when `IsPlanPaused(g.Project)` is true — skipping all new `AIFrontier` dispatches, retries, and `ActionRepairClaim` spawns (`TickResult.DispatchPaused = true`) while still reconciling completion evidence (merged PRs, verified results) for already-running workers without killing or interrupting any live worker. `POST /api/plans/{id}/pause` (`app/backend/api/plans_retarget.go`, registered in `router.go` under `X-Grid-Api-Version: 2`) MUST accept `{ "paused": bool, "op_id"?: string }`, persist `ProjectStatusPaused` (or `ProjectStatusStarted`/`ProjectStatusPlanned` on resume) via `UpdateProjectStatus` (falling back to `## Policy` `paused` if the workspace lacks a `paused` project status), leave live workers untouched, broadcast `/ws/state` `event: plans`, and wake bound workspaces on resume.

- **GIVEN** an active plan with 1 running worker (`SHL-188`) and 1 eligible `Ready` leaf (`SHL-191`)
- **WHEN** the user calls `POST /api/plans/{id}/pause` with `{"paused": true}` and `planmachine.Tick` runs
- **THEN** `Project.State` becomes `paused`, `SHL-188`'s live worker continues undisturbed, `Tick` dispatches zero new workers (`DispatchPaused: true`), and `SHL-191` remains `Ready`

- **GIVEN** a paused plan with eligible `Ready` work
- **WHEN** the user calls `POST /api/plans/{id}/pause` with `{"paused": false}`
- **THEN** the plan resumes (`paused: false`), wakes bound workspaces, and subsequent `Tick` dispatches eligible work normally

#### R5: Active-Plan Retarget Preview (Tasks, Branches, PRs, Dirty/Unpushed Worktrees & Downstream Blockers)
`POST /api/plans/{id}/retarget/preview` (`app/backend/internal/planmachine/retarget.go`, `app/backend/api/plans_retarget.go`) MUST perform a strictly read-only inspection on the owning host using `exec.CommandContext` with bounded timeouts (Constitution I) for the requested `issue_keys` (defaulting to active `In Progress`, `In Review`, and `Ready`/`Todo` non-container leaves when omitted):
- Report per affected issue: metadata (`identifier`, `title`, `canonical_state`, `state_name`, `execution_mode`, `repo`, `milestone_id`, `milestone_name`, `updated_at`), `live_tabs`, `branch`, local `worktree` status (`path`, `exists`, `dirty`, `modified_count`, `untracked_count`, `unpushed_commits`, `has_upstream`, `sample_dirty_files`, `error`), open/known `pr` metadata, `direct_dependents`, and `recommended_strategy` (`keep_issue` or `replace_issue`).
- Compute plan-wide deduplicated `downstream_blockers` transitively blocked by targeted issues, annotating `would_move_to_backlog` when `keep_later_waves_backlog` is true and the downstream issue is `Ready`/`Todo`.
- Return summary counters (`live_worker_count`, `open_pr_count`, `dirty_worktree_count`, `unpushed_worktree_count`, `downstream_count`, `later_wave_backlog_count`, `already_paused`) with zero mutations to Linear, git, or running workers.

- **GIVEN** an active issue `SHL-191` with a local worktree containing 1 modified file, 1 untracked file, 2 unpushed commits, an open PR #99, a live worker Tab, and downstream `Todo` issue `SHL-195` blocked by `SHL-191`
- **WHEN** a client calls `POST /api/plans/{id}/retarget/preview` with `{"issue_keys": ["SHL-191"], "keep_later_waves_backlog": true}`
- **THEN** the response reports `worktree.dirty: true`, `modified_count: 1`, `untracked_count: 1`, `unpushed_commits: 2`, `pr.number: 99`, `live_tabs` length 1, and `downstream_blockers` containing `SHL-195` with `would_move_to_backlog: true`, while issuing zero Linear or git write operations

#### R6: Active-Plan Retarget Apply (Keep Same Issue vs Linked Replacement Issue)
`POST /api/plans/{id}/retarget` (`app/backend/internal/planmachine/retarget.go`, `app/backend/api/plans_retarget.go`) MUST support `op_id` idempotency (`beginPlanOp`), closed enum `RetargetStrategy` (`keep_issue`, `replace_issue`, parsed via `ParseRetargetStrategy`), and execute safely:
1. Pre-validate all targets, check optional `expected_updated_at` against live Linear issues (`409 stale_issue` before any write), and verify cycle-safety for `blocks` rewiring (`400`/`409` fail-closed before any write).
2. Pause dispatch first when `pause_dispatch` is true (leaving all live workers untouched).
3. For `keep_issue`: post a structured retarget comment (`Retargeted by Plan Machine: ...`) and transition the issue to `target_state` (`Backlog` default, or `Todo`/`Ready`), without interrupting live workers.
4. For `replace_issue`: create a linked replacement Linear issue (`CreateIssue`) in the same project preserving milestone, parent, and updated/inherited `repo:`/`exec:` labels (initial state `Backlog` by default, or `Todo` if requested); post an idempotent evidence-preservation consolidation comment on the replacement issue reusing `linear.PreservedConsolidationURLs` plus original issue URL, PR link(s), latest `## Result` excerpt, branch/worktree summary, and relation summary; rewire incoming `B blocks old` → `B blocks replacement` and outgoing `old blocks D` → `replacement blocks D` while deleting `old blocks D` (`DeleteRelation`) so superseding `old` does not trigger fail-closed `canceled_edge` on `D`; create a symmetric `related` relation between `old` and `replacement`; post `Superseded by <NEW-KEY>: <reason>` on `old` and move `old` to `Canceled`.
5. When `keep_later_waves_backlog` is true, move downstream non-terminal `Ready`/`Todo` issues (excluding targeted/replacement issues) to `Backlog` while leaving `In Progress` workers untouched.
6. Invalidate cache, broadcast `/ws/state` `event: plans`, and return a structured receipt.

- **GIVEN** `SHL-191` (`In Progress`, blocking `SHL-195` in `Todo`, carrying an open PR link in its comments) is retargeted with `strategy: "replace_issue"`, `pause_dispatch: true`, `keep_later_waves_backlog: true`
- **WHEN** `POST /api/plans/{id}/retarget` executes
- **THEN** dispatch is paused, a new issue `SHL-250` is created in `Backlog` with preserved PR/evidence URLs, `SHL-250 blocks SHL-195` is created, `SHL-191 blocks SHL-195` is deleted, `SHL-191` is linked via symmetric `related` to `SHL-250`, marked with `Superseded by SHL-250:` and moved to `Canceled`, and `SHL-195` is moved to `Backlog`

### Plan DAG Tab & Inspector Frontend

#### R7: 3-Layer DAG Layout, Milestone Collapse, Edge Bundling & Minimap
`app/frontend/src/components/plan/dag-layout.ts` and `dag-canvas.tsx` MUST implement the 3-layer DAG (`Milestone → Parent → Leaf`):
- When `detail.milestones` is non-empty, group visible issues into collapsible Milestone containers sorted in server order plus a trailing `No milestone` container when unassigned issues exist; when `detail.milestones` is empty, preserve the existing 2-layer Parent → Leaf layout without empty Milestone wrappers.
- Display Milestone header progress rollup (`done/total`, completion checkmark when all leaves Done, active/needs-you indicators) and toggle button (`▾`/`▸`).
- When a Milestone is collapsed, hide its internal leaf cards, internal Parent `CONTAINER` frames, and strictly internal `blocks` edges; render a compact clickable Milestone summary card; redirect cross-milestone `blocks` edges onto the collapsed summary card and deduplicate parallel edges between identical endpoint pairs into one bundled edge with `×N` badge (for `N > 1`) and worst-case status priority (`canceled` > `pending` > `stacked` > `satisfied`).
- Render dashed Parent (`CONTAINER`) frames and Leaf cards with distinct `Superseded → <KEY>` styling when `issue.superseded_by` is set.
- Never render execution arrows or wave constraints from `issue.related`.
- Render a clickable minimap overlay in `DagCanvas` showing milestones/nodes and the active viewport rectangle; clicking/dragging pans the viewport and fires `onViewportChange(..., "pan")`.
- Persist collapsed Milestone IDs independently per `kind: "plan"` Tab inside `PlanTabViewport.Filters["collapsed_milestones"]` (`app/frontend/src/lib/grid-v2-view-adapters.ts`, `grid-v2-plan-tab-view.tsx`) so two open Plan Tabs of the same plan collapse Milestones independently.

- **GIVEN** a plan with Milestones M0 (`SHL-1` Done, `SHL-2` Done) and M1 (`SHL-3` Todo blocked by both `SHL-1` and `SHL-2`)
- **WHEN** the user collapses M0 in Plan Tab A while Plan Tab B views the same plan
- **THEN** Plan Tab A hides `SHL-1`, `SHL-2`, and any internal M0→M0 edge, renders one bundled edge `M0 → SHL-3` with count badge `×2`, persists `collapsed_milestones` in Tab A's viewport filters, and leaves Plan Tab B's M0 expanded

#### R8: Inspector `related` Links, Milestone Metadata & Direct Single-Issue State Controls
`app/frontend/src/components/plan/issue-inspector.tsx`, `grid-v2-plan-tab-view.tsx`, and `plan-page.tsx` MUST:
- Display the issue's Milestone name, distinct `Superseded by <KEY>` clickable notice when `superseded_by` is set, and a dedicated **Related (context)** section in `IssueInspector` listing clickable `issue.related` links (with zero DAG arrows).
- Expose direct single-issue Linear state controls in `IssueInspector` (not hidden in `⋯ More actions`) and inline per-row single-issue controls in List mode (grouped by native Linear Milestones when milestones exist):
  - Support direct `Backlog ↔ Todo` (using team-native label `Todo` when present in `team_states`, else `Ready`) and `In Progress → Backlog` (showing clear notice that live worker Tabs continue running while future dispatch/retries stop).
  - Keep manual `Done` disabled with mode-specific explanation.
  - Strictly single-issue in v1 (no multi-select checkboxes or bulk state controls).
  - Pass `expected_updated_at: issue.updated_at` on every state write; surface `409 stale_issue` with live state/timestamp + one-click **Refresh** button and `403 linear_permission_denied` with a clear permission-failure alert.

- **GIVEN** an issue `SHL-191` with `related: ["SHL-179"]` and state `Todo`
- **WHEN** the user inspects `SHL-191` and clicks `Move to Backlog`, and the server returns `409 stale_issue`
- **THEN** `SHL-179` is shown as a clickable Related link in the Inspector (with no DAG arrow), and the Inspector renders a stale-edit conflict banner naming the live Linear state with a Refresh button without silently overwriting

#### R9: Pause Dispatch & Retarget Active Plan UI + Keyboard/Palette Registration
`grid-v2-tab-toolbar.tsx`, `grid-v2-plan-tab-view.tsx`, `plan-page.tsx`, `plan-retarget-modal.tsx`, and `src/lib/palette/plan.ts` MUST:
- Expose a Pause (`⏸`) / Resume (`▶`) dispatch control in the Plan Tab Toolbar, `/plan/$id` header, and Command Palette (Constitution V), showing a `Dispatch paused — running workers continue; no new launches.` banner when paused.
- Expose a `Retarget…` action in the Plan Tab Toolbar, `IssueInspector`, `/plan/$id` header, and Command Palette opening `PlanRetargetModal`:
  - Fetches `POST /api/plans/{id}/retarget/preview` and renders affected tasks, live worker Tabs, branches, open PRs, dirty/unpushed worktree warnings, and downstream blockers.
  - Lets the user select per-task **Keep same issue** vs **Create linked replacement issue** (title, repo, mode, reason), toggle **Pause new dispatch** (default on) and **Keep later waves in Backlog** (default on), confirm via `POST /api/plans/{id}/retarget` with a fresh `op_id`, and view the resulting receipt with links to created replacement issues.

- **GIVEN** a user clicks `Retarget…` on an active Plan Tab
- **WHEN** the modal opens and loads the preview, then the user chooses `Create linked replacement issue` and confirms
- **THEN** the preview displays branches, open PRs, dirty/unpushed worktree counts, and downstream blockers, and confirming calls `POST /api/plans/{id}/retarget`, refreshes the Plan DAG/Inspector, and shows the created replacement issue key

### Documentation & Verification

#### R10: Plan Spec Documentation
`docs/specs/plan-to-plan/spec-plan-machine.md` MUST document:
- 3-layer DAG grouping (native Linear Milestones, collapse & cross-milestone `blocks` bundling, dashed Parent `CONTAINER` frames, Leaf cards, `related` strictly in Inspector, per-Tab collapsed-milestone viewport persistence, clickable minimap).
- Direct single-issue Linear state controls (`Backlog ↔ Todo`, non-interrupting `In Progress → Backlog`, `expected_updated_at` stale-edit `409 stale_issue`, `403 linear_permission_denied`, manual `Done` block, no bulk changes in v1).
- Pause & retarget flow (pausing dispatch via Linear `paused` status while keeping live workers running; preview of affected tasks, branches, open PRs, dirty/unpushed worktrees, and downstream blockers; keep-same-issue vs linked-replacement issue with evidence preservation, cycle-safe `blocks` rewiring, distinct `Superseded` derivation, and keeping later waves in `Backlog`).

- **GIVEN** a reviewer reads `docs/specs/plan-to-plan/spec-plan-machine.md`
- **WHEN** they look up DAG grouping, single-issue state changes, or pause & retarget
- **THEN** all three contracts, invariants, and error behaviors are accurately documented in the spec

#### R11: Comprehensive Automated Tests & `just demo` PR Evidence
The change MUST ship with passing:
- Backend Go tests (`just test-backend`, `just test-backend-race`) covering R1–R6.
- Frontend Vitest unit tests (`just test-frontend`) covering R7–R9.
- Playwright E2E spec (`app/frontend/tests/e2e/plan-dag-controls.spec.ts`, with Constitution § Test Intent Comments) covering collapsed Milestones + bundled edges + `related` in Inspector only, single-issue state transitions + stale/permission errors, and Pause + Retarget preview/apply.
- `just demo` recording spec (`app/frontend/tests/demo/plan-dag-controls.demo.ts`) producing desktop & mobile evidence covering collapsed Milestones, state changes, and pause/retarget preview.

- **GIVEN** the repository test and demo rigs (`just lint`, `just test-backend-race`, `just test-frontend`, `just test-e2e`, `just demo`)
- **WHEN** verification runs for the touched backend, frontend, E2E, and demo suites
- **THEN** all targeted tests pass cleanly and desktop/mobile demo recordings render the full workflow

### Non-Goals

- Multi-select bulk issue state changes — explicitly deferred from v1 per SHL-191 and `spec-plan-machine.md`.
- Creating custom Linear workflow states (such as `Superseded` or `Needs Input`) — forbidden by SHL-189 default-state policy.
- SQLite `state.db` schema migration past v3 — per-Tab Milestone collapse persists inside existing `PlanTabViewport.Filters`.
- Graphical diff / batch undo system for arbitrary DAG editing — deferred per `spec-plan-machine.md`.

### Design Decisions

#### Durable Plan Pause via Linear Project Status `paused`
**Decision**: Persist dispatch pause through Linear's native `ProjectStatusPaused` (`UpdateProjectStatus`), with `## Policy` `paused` fallback only if a workspace has no `paused` project status, and gate `planmachine.Tick` dispatch via `linear.IsPlanPaused(g.Project)` while still reconciling live workers.
**Why**: Satisfies Constitution II ("Linear holds the plan" & Disposable Daemon) so pause survives daemon restarts and reflects directly in Linear, reusing `desiredProjectStatus`'s existing human-override preservation of `ProjectStatusPaused`.
**Rejected**: Storing pause only in daemon memory or local `state.db` (violates Linear-as-source-of-truth and would drift from Linear's project status).
*Introduced by*: 270101-yu6n-plan-dag-milestones-state-retarget

#### Per-Tab Collapsed Milestones in `PlanTabViewport.Filters`
**Decision**: Encode collapsed Milestone IDs per `kind: "plan"` Tab as sorted comma-separated IDs in `PlanTabViewport.Filters["collapsed_milestones"]`.
**Why**: Preserves independent read-many Plan Tab views across splits, Pages, and reloads using existing `POST /api/grid/tabs/{tabId}/update` and schema v3 without a wire-breaking or DB migration change.
**Rejected**: Global per-plan collapse state (breaks read-many Tab independence) or adding a new schema column (unnecessary migration churn).
*Introduced by*: 270101-yu6n-plan-dag-milestones-state-retarget

#### Derived `Superseded` Status Without Custom Linear Workflow States
**Decision**: Mark replaced issues with a structured `Superseded by <NEW-KEY>: <reason>` lifecycle comment, symmetric `related` relation, and default Linear `Canceled` state, and derive `superseded_by` on `GET /api/plans/{id}` via `linear.ExtractSupersededBy`.
**Why**: Preserves SHL-189's zero-custom-workflow-states invariant while giving the DAG, List, and Inspector a first-class visual distinction between superseded work, canceled work, and completed work.
**Rejected**: Provisioning a custom `Superseded` Linear workflow state (requires team-admin permissions and violates SHL-189).
*Introduced by*: 270101-yu6n-plan-dag-milestones-state-retarget

## Tasks

### Phase 1: Setup & Core Linear/Domain Types

- [x] T001 Extend `app/backend/internal/linear/` (`types.go`, `parse.go`, `client.go`, `consolidate.go`) with `*linear.PermissionError` detection (HTTP 403 & GraphQL `FORBIDDEN`/`PERMISSION_DENIED`/`AUTHENTICATION_ERROR`), `SupersededCommentPrefix` + `ExtractSupersededBy`, `ProjectPolicy.Paused` / `PolicyPatch.Paused` + `IsPlanPaused`, and unit tests in `client_test.go`, `parse_test.go`, `consolidate_test.go` <!-- R1 -->
- [x] T002 [P] Extend `app/backend/api/plans_view.go` (`planProjectView`, `planDetail`, `planIssueView`) and `app/frontend/src/api/client.ts` types to expose additive `project.state`, `project.paused`, `team_states`, `issue.state_name`, `issue.updated_at`, and `issue.superseded_by` <!-- R2 -->

### Phase 2: Backend State Controls, Pause Gating & Retarget Engine

- [x] T003 Upgrade `handlePlanState` and `writePlanError`/`planErrorStatus` in `app/backend/api/plans.go` to map `*linear.PermissionError` to `403 linear_permission_denied`, enforce optional `expected_updated_at` millisecond check against live `client.GetIssue` returning `409 stale_issue` with live state/timestamp, preserve manual `Done` refusal, and return `state_name`, `updated_at`, `worker_still_running`, and `live_tabs` for non-interrupting `In Progress → Backlog` <!-- R3 -->
- [x] T004 Gate new dispatch in `app/backend/internal/planmachine/tick.go` (`TickResult.DispatchPaused`) when `linear.IsPlanPaused(g.Project)` is true (while continuing completion reconciliation for running workers), and verify/test in `app/backend/internal/planmachine/tick_test.go` both paused dispatch gating and that `Backlog` issues with live/exited Autopilot attempts are never auto-repaired, retried, or re-dispatched <!-- R4 --> <!-- rework: gofmt tick.go -->
- [x] T005 Implement active-plan retarget preview and apply logic in `app/backend/internal/planmachine/retarget.go` (closed `RetargetStrategy` enum + `ParseRetargetStrategy`, bounded `exec.CommandContext` git worktree dirty/untracked/unpushed inspection, PR/tab/downstream-blocker aggregation, `keep_issue` & `replace_issue` with cycle-safe `blocks` rewiring, `DeleteRelation`, `linear.PreservedConsolidationURLs` evidence comment, symmetric `related` link, `Superseded by <KEY>` marker, and `keep_later_waves_backlog`) with comprehensive unit tests in `retarget_test.go` <!-- R5 --> <!-- rework: redact git stderr with RedactRepoCredentials (A-024); two-pass replace_issue creation & deduplicated edge rewiring for multi-target reverse-order [B, A] chains (A-013); gofmt retarget.go -->
- [x] T006 Wire HTTP handlers in `app/backend/api/plans_retarget.go` and register `POST /api/plans/{id}/pause`, `POST /api/plans/{id}/retarget/preview`, and `POST /api/plans/{id}/retarget` (with `op_id` idempotency, cache invalidation, `/ws/state` notifications, and wake-on-resume) in `app/backend/api/router.go`, plus API integration tests in `app/backend/api/plans_retarget_test.go` and `app/backend/api/plans_test.go` <!-- R6 --> <!-- rework: beginPlanOp singleflight follower error path uses writeRetargetError/error-aware writer for StaleIssueError and RetargetValidationError -->

### Phase 3: Frontend 3-Layer DAG, State Controls & Pause/Retarget UI

- [x] T007 Extend `app/frontend/src/api/client.ts` (and `client.plans.test.ts`) with upgraded `movePlanIssue` (`expected_updated_at`, structured `ApiError` conflict/permission fields, `PlanStateResponse`), `pausePlan`, `previewPlanRetarget`, and `applyPlanRetarget` <!-- R3 -->
- [x] T008 Upgrade `app/frontend/src/components/plan/dag-layout.ts` and `app/frontend/src/components/plan/dag-canvas.tsx` (plus `dag-layout.test.ts`, `dag-canvas.test.tsx`) for 3-layer Milestone → Parent → Leaf layout, unassigned fallback group, Milestone progress rollups, collapsible Milestone summary cards with hidden internal edges & bundled cross-milestone `blocks` edges (`×N` badge + priority status), distinct `Superseded` leaf badges, strict `related` edge exclusion, and clickable minimap panning <!-- R7 --> <!-- rework: include AI_READY/WAITING_CAPACITY/CANCELED counts in collapsed Milestone visibleKeys filter check in dag-canvas.tsx -->
- [x] T009 Wire per-Tab `collapsed_milestones` persistence in `app/frontend/src/lib/grid-v2-view-adapters.ts`, `app/frontend/src/components/grid/v2/grid-v2-plan-tab-view.tsx`, and `app/frontend/src/components/plan/plan-page.tsx`, and add Milestone grouping with collapsible headers + inline single-issue state controls to List mode (and `mobile-plan-view.tsx`) <!-- R7 -->
- [x] T010 Upgrade `app/frontend/src/components/plan/issue-inspector.tsx` (and `issue-inspector.test.tsx`) to display Milestone metadata, distinct `Superseded by <KEY>` notice, clickable **Related (context)** links (no DAG arrows), direct single-issue Linear state controls (`Backlog ↔ Todo` using team-native labels, non-interrupting `In Progress → Backlog` notice, disabled manual `Done` explanation), `409 stale_issue` refresh banner, `403 linear_permission_denied` banner, and a `Retarget…` action button <!-- R8 -->
- [x] T011 Implement `app/frontend/src/components/plan/plan-retarget-modal.tsx` (with `plan-retarget-modal.test.tsx`) and wire Pause/Resume (`⏸`/`▶`) + `Retarget…` controls into `app/frontend/src/components/grid/v2/grid-v2-tab-toolbar.tsx`, `grid-v2-pane.tsx`, `grid-v2-plan-tab-view.tsx`, `plan-page.tsx`, and Command Palette (`app/frontend/src/lib/palette/plan.ts`) <!-- R9 -->

### Phase 4: Spec Documentation, E2E Tests & `just demo` Verification

- [x] T012 Update `docs/specs/plan-to-plan/spec-plan-machine.md` to document 3-layer DAG grouping, single-issue Linear state changes, and the pause & retarget flow <!-- R10 -->
- [x] T013 Add Playwright E2E test `app/frontend/tests/e2e/plan-dag-controls.spec.ts` (with Constitution § Test Intent Comments) covering 3-layer Milestone collapse + cross-milestone bundled edges + `related` in Inspector only, single-issue state transitions (`Backlog ↔ Todo`, `In Progress → Backlog`, stale edit `409`, permission error `403`), and Pause + Retarget preview/apply (`keep_issue` & `replace_issue`), plus update `grid-v2-plan-tab-view.test.tsx` and `plan-page.test.tsx` <!-- R11 -->
- [x] T014 Add `just demo` recording spec `app/frontend/tests/demo/plan-dag-controls.demo.ts` exercising collapsed Milestones, single-issue state changes, and pause/retarget preview across desktop and mobile viewports, and verify `just lint`, `just test-backend-race`, `just test-frontend`, targeted `just test-e2e`, and `just demo plan-dag-controls` pass cleanly <!-- R11 -->

## Execution Order

- T001 and T002 establish backend/wire types and unblock T003–T007.
- T003, T004, T005 can progress sequentially/in parallel before T006 wires all HTTP routes and integration tests.
- T007 unblocks T008–T011; T008 (`dag-layout` + `dag-canvas`) unblocks T009; T010 and T011 can follow T007/T009.
- T012 (plan spec), T013 (Playwright E2E), and T014 (`just demo` + full verification) close out the change after Phase 2–3 complete.

## Acceptance

### Functional Completeness

- [x] A-001 R1: `*linear.PermissionError` detects HTTP 403 and GraphQL permission codes/messages and maps to HTTP `403` `linear_permission_denied`; `linear.ExtractSupersededBy` derives `superseded_by` from `Superseded by <KEY>` comments without custom Linear workflow states
- [x] A-002 R2: `GET /api/plans/{id}` exposes `project.state`, `project.paused`, `team_states`, `issue.state_name`, `issue.updated_at`, and `issue.superseded_by` additively
- [x] A-003 R3: `POST /api/plans/{id}/issues/{key}/state` enforces optional `expected_updated_at` (`409 stale_issue` with live state/timestamp), preserves manual `Done` refusal, allows non-interrupting `In Progress → Backlog` returning `worker_still_running`/`live_tabs`, and `Tick` never re-dispatches or retries `Backlog` issues
- [x] A-004 R4: `POST /api/plans/{id}/pause` durably pauses/resumes dispatch via Linear `paused` status (with `## Policy` fallback) without interrupting live workers, and `planmachine.Tick` skips new dispatches while still reconciling running workers when paused
- [x] A-005 R5: `POST /api/plans/{id}/retarget/preview` read-only reports affected tasks, live tabs, branches, open PRs, dirty/untracked/unpushed git worktree state, and transitive downstream blockers with later-wave `Backlog` preview
- [x] A-006 R6: `POST /api/plans/{id}/retarget` (`op_id` idempotent) supports `keep_issue` and `replace_issue` — pausing dispatch, creating linked replacement issues with preserved evidence URLs, cycle-safe `blocks` rewiring (removing stale `old blocks D`), symmetric `related` links, distinct `Superseded by <KEY>` marking, and moving later waves to `Backlog`
- [x] A-007 R7: 3-layer DAG renders collapsible native Linear Milestones with progress rollups, hides internal edges and bundles cross-milestone `blocks` edges (`×N` badge) when collapsed, renders dashed Parent `CONTAINER` frames and Leaf cards (with distinct Superseded badge), excludes `related` from DAG arrows, provides a clickable minimap, and persists collapsed milestones per Plan Tab in `PlanTabViewport.Filters`
- [x] A-008 R8: `IssueInspector` displays Milestone metadata, Superseded notice, clickable `related` context links, and direct single-issue Linear state controls; List mode groups by Milestone and exposes inline single-issue state controls (no multi-select bulk controls in v1), cleanly surfacing `409 stale_issue` and `403 linear_permission_denied`
- [x] A-009 R9: Pause/Resume dispatch and `Retarget…` actions are wired in the Plan Tab Toolbar, `/plan/$id`, `IssueInspector`, and Command Palette, with `PlanRetargetModal` rendering full preview warnings and applying keep/replace retargets
- [x] A-010 R10: `docs/specs/plan-to-plan/spec-plan-machine.md` documents 3-layer DAG grouping, single-issue state changes, and the pause & retarget flow

### Behavioral Correctness

- [x] A-011 R3: Moving `In Progress → Backlog` never kills or closes any live worker Tab/process and stops all subsequent `Tick` dispatch/retry actions for that issue until promoted back to `Todo`/`Ready`
- [x] A-012 R7: Plans with zero native Milestones continue rendering the existing 2-layer Parent → Leaf DAG without synthetic empty Milestone wrappers, and read-many Plan Tabs for the same plan collapse Milestones independently
- [x] A-013 R6: Superseding an issue with downstream dependents via `replace_issue` leaves zero fail-closed `canceled_edge` alerts on downstream issues because `old blocks D` is replaced by `replacement blocks D`

### Scenario Coverage

- [x] A-014 R11: Backend Go tests (`just test-backend-race`) pass for `internal/linear`, `internal/planmachine`, and `api` covering permission errors, stale `updatedAt`, `In Progress → Backlog`, pause gating, retarget preview (dirty/unpushed git worktrees), and retarget apply (keep & replace)
- [x] A-015 R11: Frontend Vitest unit tests (`just test-frontend`) pass for `dag-layout`, `dag-canvas`, `issue-inspector`, `grid-v2-plan-tab-view`, `plan-retarget-modal`, `plan-page`, and `client.plans`
- [x] A-016 R11: Playwright E2E spec `app/frontend/tests/e2e/plan-dag-controls.spec.ts` (carrying Constitution § Test Intent Comments) passes against the isolated rig
- [x] A-017 R11: `just demo plan-dag-controls` succeeds and produces desktop and mobile recordings covering collapsed Milestones, state changes, and pause/retarget preview

### Edge Cases & Error Handling

- [x] A-018 R3: Malformed `expected_updated_at` returns `400`; stale `expected_updated_at` returns `409 stale_issue` with zero Linear mutations; Linear 403/GraphQL permission failure returns `403 linear_permission_denied`
- [x] A-019 R5: Missing/deleted worktree directory or branch without upstream during retarget preview degrades gracefully with structured status fields and never errors out the entire preview
- [x] A-020 R6: Retarget `replace_issue` rejects cyclic `blocks` rewrites fail-closed before creating or mutating any Linear issues, and replaying the same `op_id` returns the committed receipt without duplicating the replacement issue

### Code Quality

- [x] A-021 Pattern consistency: New Go enums (`RetargetStrategy`) are closed named types with `Parse*` functions and exhaustive switches (`just lint` passes with 0 issues); frontend uses type narrowing without unnecessary `as` casts
- [x] A-022 No unnecessary duplication: Reuses existing `linear.PreservedConsolidationURLs`, `linear.DeleteRelation`, `beginPlanOp`, `PlanTabViewport.Filters`, and `controlClass` primitives
- [x] A-023 Comment & test standards: Comments explain invariants/constraints (no narration or PR/change IDs); Playwright E2E tests carry JSDoc **Proves:** + **Steps:** intent comments

### Security

- [x] A-024 R5: All git worktree inspection subprocess calls use `exec.CommandContext` with explicit argument slices and bounded timeouts (zero shell strings, Constitution I) and redact any sensitive tokens/credentials from error diagnostics

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/frontend/src/components/plan/issue-inspector.tsx:1291-1325` — `canMoveReady` (`▶ Move → Ready`) and `canMoveBacklog` (`⏸ Ready → Backlog`) menu items inside `⋯ More actions` are now redundant with the direct `Linear State` control above in `IssueInspector`
- `app/backend/api/plans_retarget.go:331-333` — `writeRetargetError` is now a 1-line pass-through to `s.writePlanError` after retarget error handling moved into `writePlanError`

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Store plan dispatch pause durably via Linear Project Status `paused` (`linear.ProjectStatusPaused`), with `## Policy` `paused` fallback only when a workspace lacks a `paused` project status | Constitution II ("Linear holds the plan" & Disposable Daemon); `tick.go` already preserves `ProjectStatusPaused` as a human override | S:80 R:85 A:90 D:85 |
| 2 | Certain | Persist per-Tab collapsed Milestone IDs in `PlanTabViewport.Filters["collapsed_milestones"]` | Keeps read-many Plan Tabs independent on existing SQLite schema v3 with zero wire or DB migration | S:75 R:90 A:90 D:85 |
| 3 | Certain | Derive `superseded_by` from structured `Superseded by <NEW-KEY>` comments paired with default Linear `Canceled` state and symmetric `related` relation | Complies with SHL-189 zero-custom-workflow-states invariant while visually separating Superseded from Canceled and Done | S:85 R:80 A:95 D:90 |
| 4 | Certain | Rewire outgoing `old blocks D` → `replacement blocks D` (deleting `old blocks D`) and incoming `B blocks old` → `B blocks replacement` after cycle validation on `replace_issue` | Explicitly required by SHL-191 and prevents fail-closed `canceled_edge` alerts on downstream work | S:90 R:70 A:85 D:85 |
| 5 | Certain | Enforce `expected_updated_at` stale-edit checks at millisecond precision only when provided | Protects UI edits against concurrent Linear changes while preserving backward compatibility for CLI callers | S:80 R:90 A:85 D:80 |
| 6 | Certain | Group unassigned issues under trailing `No milestone` only when a plan defines at least one native Milestone | Preserves existing 2-layer DAG cleanly for milestone-free plans and tests | S:70 R:90 A:85 D:75 |
| 7 | Confident | Default `pause_dispatch: true` and `keep_later_waves_backlog: true` in Retarget modal and API (both user-toggleable) | Fail-safe posture matching SHL-191 while permitting explicit overrides | S:75 R:90 A:75 D:70 |

7 assumptions (6 certain, 1 confident, 0 tentative).
