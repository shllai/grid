# Plan: Direct Authority & Forward-Only Base Branch Controls, Worktree Retention & Launch Preflight

**Change**: 270101-y3uj-plan-policy-worktree-preflight
**Intake**: `intake.md`

## Requirements

### Backend: PR Base Metadata & Policy Preview

#### R1: PR `baseRefName` Tracking & Mismatch Projection
`internal/prstatus` SHALL fetch `baseRefName` in its batched viewer GraphQL query and store `BaseRefName string` on `prstatus.PRStatus`. `api/plans_view.go` SHALL expose `base_ref_name`, `base_mismatch` (true when `policy.BaseBranch != ""` and `pr.BaseRefName != ""` and `pr.BaseRefName != policy.BaseBranch`), and `expected_base_branch` on `planPRView` in `GET /api/plans/{id}`.

- **GIVEN** an open GitHub PR targeting `release/v0.1` for an issue in a plan whose `## Policy base_branch` is `main`
- **WHEN** `prstatus.Collector` refreshes and a client calls `GET /api/plans/{id}`
- **THEN** `prstatus.PRStatus.BaseRefName` equals `"release/v0.1"`
- **AND** `planIssueView.pr` includes `base_ref_name: "release/v0.1"`, `base_mismatch: true`, and `expected_base_branch: "main"`

#### R2: Read-Only Policy Preview (`POST /api/plans/{id}/policy/preview` & CLI)
The server SHALL expose `POST /api/plans/{id}/policy/preview` (uniform HTTP `POST`, strict JSON `linear.PolicyPatch` validation, zero Linear/GitHub/`state.db` writes) computing:
1. `authority_preview`: when promoting to `authority: "deliver"`, `eligible_immediate_merges` (every open PR-producing issue that satisfies `planmachine.VerifyCompletionEvidence` / `canAutoMergePR` / `canAutoReadyDraftPR` under the proposed policy), `ineligible_open_prs` (open PRs that will not auto-merge, with explicit reasons), `backlog_unchanged_count`, and `release_authorization_note` explicitly stating release/deploy authorization stays separate.
2. `base_branch_preview`: when `base_branch` changes, `previous_base`, `proposed_base`, `forward_only_note`, `in_flight_workers_unchanged` (active workers keeping their snapshotted base), and `old_base_open_prs` (existing open PRs targeting a different base that will be flagged for explicit decision without silent retargeting or merging).

`grid plan policy <project-id>` SHALL accept `--preview` (and `--dry-run`) calling `POST /api/plans/{id}/policy/preview` without mutating Linear.

- **GIVEN** a plan at `authority: build`, `merge_mode: merge-auto`, `base_branch: main` with one green non-draft PR on `main`, one red/old-base PR on `release/v0.1`, and three Backlog issues
- **WHEN** a client sends `POST /api/plans/{id}/policy/preview` with `{"authority":"deliver"}`
- **THEN** the response lists only the green `main` PR under `authority_preview.eligible_immediate_merges`, lists the `release/v0.1` PR under `ineligible_open_prs` with its reason, reports `backlog_unchanged_count: 3`, includes `release_authorization_note`, and leaves Linear `Project.content` untouched

### Backend: Forward-Only `base_branch` Dispatch Snapshot & Old-Base PR Flagging

#### R3: Dispatch Base Snapshot & Old-Base PR Flagging
`operator.Attempt` and `autopilot.Entry` / `QueueSnapshotItem` SHALL persist `DispatchedBase string` snapshotted at dispatch in `planmachine.Tick`, exposed as `dispatched_base` on `planIssueView`. When `policy.BaseBranch` is non-empty and an open PR has `pr.BaseRefName != ""` and `pr.BaseRefName != policy.BaseBranch`, `planmachine.Tick` and `VerifyCompletionEvidence` SHALL NEVER call `ReadyPR`, NEVER call `MergePR`, NEVER silently retarget the PR on GitHub, and NEVER mark `Done`; instead `Tick` SHALL post an idempotent `BaseBranchMismatchCommentPrefix` comment naming the PR base, snapshotted dispatch base, and updated policy base, and classify the issue in `Needs You` with closed enum `BlockerBaseBranchMismatch` (`base_branch_mismatch`) and structured `BaseBranchMismatchView` on `planIssueView` and `BlockerCard`. In-flight workers without a mismatched PR SHALL keep running on their snapshotted base untouched.

- **GIVEN** a plan whose `base_branch` was changed from `main` to `release/v0.2` while SHL-180 already has an open green PR targeting `main` and SHL-181 has a live worker snapshotted at `main`
- **WHEN** `planmachine.Tick` runs under `authority: deliver` and `merge_mode: merge-auto`
- **THEN** SHL-180's PR is neither auto-merged nor retargeted; SHL-180 is flagged in `Needs You` (`BlockerBaseBranchMismatch`) with `pr_base: "main"`, `dispatched_base: "main"`, and `policy_base: "release/v0.2"`
- **AND** SHL-181's live worker continues undisturbed while any newly dispatched issue snapshots `release/v0.2`

### Backend: Worktree Retention, Safe Cleanup & Retry Modes

#### R4: Default Worktree Retention & Inspection
Completed (`Done`), exited, and failed worker worktrees SHALL remain on disk by default for inspection, testing, and follow-up; neither `planmachine.Tick`, `operator.ReconcileTabClose`, nor `operator.GCStaleWorkspaces` SHALL auto-delete worker worktrees. `autopilot.dropAttempt` (`RemoveRetryable`) SHALL return the recorded `Worktree`/`Branch` `Leftover` even when `a.IsDone()` so callers can explicitly resume or clean up. `serverruntime.GridPlanSpawner.Spawn` SHALL decode `wt create --json` error receipts (including exit code 7 `wt init failed` kept worktrees) into `*riff.WtCreateError` with `Kept` populated. `GET /api/plans/{id}` SHALL attach `worktree` (`PlanWorktreeView`) on `planIssueView` reusing `planmachine.DefaultInspectWorktree` (`exec.CommandContext` + `RedactRepoCredentials`), setting `can_safe_cleanup: true` ONLY when `exists && !live_worker && !dirty && modified_count == 0 && untracked_count == 0 && unpushed_commits == 0 && error == ""`.

- **GIVEN** a completed or exited worker attempt whose worktree on disk has 1 modified file or 1 untracked file or 1 unpushed commit
- **WHEN** `GET /api/plans/{id}` is fetched on the owning host
- **THEN** `issue.worktree.exists` is `true`, `issue.worktree.retained` is `true`, `issue.worktree.can_safe_cleanup` is `false`, and `issue.worktree.cleanup_blocked_reason` explains the exact uncommitted/untracked/unpushed state

#### R5: Manual Safe Cleanup (`POST /api/plans/{id}/issues/{key}/worktree/cleanup` & CLI)
The server SHALL expose owner-host-fenced, `op_id`-idempotent `POST /api/plans/{id}/issues/{key}/worktree/cleanup` (and CLI `grid plan worktree cleanup <KEY>`). Before deleting, it SHALL re-inspect live panes/Tabs (cwd occupancy) and git state via `DefaultInspectWorktree`. If a live worker/pane occupies the worktree OR `modified_count > 0 || untracked_count > 0 || unpushed_commits > 0` OR git inspection fails, it SHALL refuse with HTTP `409 Conflict` (`code: "worktree_protected"`) returning the structured `worktree` status and making zero filesystem mutations. When clean and unoccupied, it SHALL invoke `wt delete --non-interactive <name>` via bounded `exec.CommandContext`, clear stale worktree pointers on non-active attempts in `state.yaml`, invalidate cache, and broadcast `event: plans`.

- **GIVEN** a retained worktree with untracked files or unpushed commits
- **WHEN** a client calls `POST /api/plans/{id}/issues/{key}/worktree/cleanup`
- **THEN** the server returns HTTP `409` with `code: "worktree_protected"` and the worktree remains untouched on disk
- **WHEN** the worktree is clean and has no live occupying pane
- **THEN** `wt delete --non-interactive` removes the worktree, non-active attempt worktree pointers are cleared, and the server returns HTTP `200` with `removed: true`

#### R6: Explicit Retry Worktree Modes (`Resume` / `Fresh worktree`)
The backend SHALL define closed enum `planmachine.RetryWorktreeMode` (`resume` | `fresh`, parsed via `ParseRetryWorktreeMode`, default `resume`). `POST /api/plans/{id}/issues/{key}/retry` (and `grid plan retry --worktree-mode resume|fresh`) SHALL accept `worktree_mode`:
- `resume`: preserves the retained worktree and branch so `Tick` reuses them (`ReuseWorktree`/`ReuseBranch`) on re-dispatch.
- `fresh`: inspects any existing retained worktree first; if it has modified files, untracked files, unpushed commits, or an active occupying pane, refuses with HTTP `409` (`code: "worktree_protected"`) while recording `RetryError` without overwriting `LaunchError`; if clean (or absent), deletes the old worktree via `wt delete --non-interactive`, clears leftover worktree pointers, and queues a fresh worktree off the current `policy.BaseBranch`.

- **GIVEN** an escalated issue with a retained worktree containing uncommitted edits
- **WHEN** a user calls `POST /api/plans/{id}/issues/{key}/retry` with `worktree_mode: "fresh"`
- **THEN** the request fails closed with HTTP `409 worktree_protected` and leaves the worktree and `launch_error` intact
- **WHEN** the user calls retry with `worktree_mode: "resume"`
- **THEN** the issue moves to `Ready` preserving the retained worktree for reuse

### Backend: Launch Preflight (SHL-134), Launch-vs-Retry Error Separation & Quiet-Plan Banner

#### R7: Launch Preflight & `WORKTREE_INIT_SCRIPT` / Fab-vs-non-Fab Mismatch Detection
`internal/planmachine/preflight.go` SHALL define closed enums `PreflightStatus` (`ok | warning | error`) and `WorktreeInitSource` (`none | repo_envrc | host_env`) with `Parse*` functions and `EvaluateLaunchPreflight(ctx, g, iss, env)`. Before dispatch (in `Tick`), on `GET /api/plans/{id}` (`planIssueView.preflight`), on `POST /api/plans/{id}/issues/{key}/preflight`, and via `grid plan preflight <KEY>`, it SHALL report:
- resolved `repo` (name + host path or structured missing-repo diagnostics),
- resolved `base_branch` (effective target base),
- resolved `execution_mode` + `execution_mode_source` (`unset` → error `mode_unset`),
- `has_fab` (`<repo>/fab/` presence),
- resolved `worktree_init_script` and `worktree_init_source` parsed statically from `<repo>/.envrc` (zero shell execution, Constitution I) and inherited daemon `os.Environ()`.

It SHALL detect Fab-vs-non-Fab mismatches (fixing SHL-134):
- `fab_dir_missing_for_fab_mode` (error): `execution_mode == fab` on a repo with `has_fab == false`.
- `worktree_init_fab_mismatch` (error): target repo's `.envrc` configures a `WORKTREE_INIT_SCRIPT` invoking `fab` (e.g. `fab sync`) while `has_fab == false`.
- `host_env_worktree_init_leaked` (warning, auto-sanitized at spawn): daemon's `os.Environ()` carries a Fab `WORKTREE_INIT_SCRIPT` while the target repo has `has_fab == false` and defines no `WORKTREE_INIT_SCRIPT` in its own `.envrc`. `GridPlanSpawner.Spawn` SHALL strip inherited `WORKTREE_INIT_SCRIPT` from `wt create`'s subprocess `Env` in this case.

`planmachine.Tick` SHALL run `EvaluateLaunchPreflight` before `Enqueue`/`wt create` and abort fail-closed on any `PreflightError`, recording `LaunchError` (`phase: "preflight"`) and posting an idempotent escalation comment without creating a broken worktree.

- **GIVEN** a non-Fab repo (no `fab/` directory) whose `.envrc` exports `WORKTREE_INIT_SCRIPT="fab sync"`
- **WHEN** preflight is evaluated or `planmachine.Tick` attempts to dispatch an issue in that repo
- **THEN** preflight reports `status: "error"`, `code: "worktree_init_fab_mismatch"`, and `Tick` escalates before running `wt create`
- **GIVEN** a non-Fab repo with no `.envrc` while `gridd`'s inherited environment has `WORKTREE_INIT_SCRIPT="fab sync"`
- **WHEN** preflight runs and `GridPlanSpawner.Spawn` runs `wt create`
- **THEN** preflight reports `host_env_worktree_init_leaked` warning and `GridPlanSpawner.Spawn` strips `WORKTREE_INIT_SCRIPT` from `wt create`'s environment

#### R8: Original Launch Failure vs Retry Error Separation
`operator.Attempt` (and `autopilot.QueueSnapshotItem` and `planIssueView`) SHALL persist `LaunchError *operator.AttemptError` and `RetryError *operator.AttemptError` as distinct fields using closed enum `operator.LaunchErrorPhase` (`preflight | worktree_create | worktree_init | spawn | retry`, parsed by `ParseLaunchErrorPhase`). Initial launch failures SHALL populate `LaunchError` (when unset for the current launch); subsequent failed retry attempts SHALL populate only `RetryError` and SHALL NEVER overwrite or clear `LaunchError`. Both fields SHALL clear only when a worker successfully opens/attaches or the issue completes (`Done`). Failed `POST /api/plans/{id}/issues/{key}/retry` responses SHALL include any existing `launch_error` alongside the retry error.

- **GIVEN** an attempt whose initial launch failed at `worktree_init` (`wt init failed`, recorded in `LaunchError`)
- **WHEN** a subsequent `Fresh worktree` retry fails with `worktree_protected`
- **THEN** `Attempt.LaunchError` still contains the original `worktree_init` error and `Attempt.RetryError` separately records the `worktree_protected` retry error

#### R9: Server-Derived Quiet-Plan / Next-Action Summary
`internal/planmachine/quiet.go` SHALL define closed enums `QuietPlanState` (`complete | paused | active | quiet`) and `QuietActionKind` (`none | resume_dispatch | open_needs_you | promote_authority | review_old_base_prs | assign_operator | bind_host | promote_backlog | inspect_issue`) with `Parse*` functions and `ComputeQuietSummary`, returning `PlanQuietSummary` (`state`, `why`, `next_action`, `next_action_kind`, `target_issue_key`, `eligible_deliver_prs`, `old_base_prs`). `GET /api/plans/{id}` SHALL include `quiet_summary`, and `grid plan show` SHALL include it in JSON and human output.

- **GIVEN** a plan with 0 running workers, 2 Backlog issues, and 1 issue waiting for execution mode (or paused, or `authority: build` with 1 green PR ready)
- **WHEN** `GET /api/plans/{id}` is requested
- **THEN** `quiet_summary` explains in one concise `why` line why no worker is launching and provides a concrete `next_action` and `next_action_kind`

### Frontend: Plan Tab Toolbar Controls, Modals, Inspector & Quiet Banner

#### R10: Direct `authority` & Forward-Only `base_branch` Toolbar Controls + Command Palette
`GridV2TabToolbar`, `PlanPage`, and `MobilePlanView` SHALL expose direct interactive `auth: <explore|build|deliver> ▾` and `base: <branch|default> ▾` triggers, and `lib/palette/plan.ts` + `grid-v2-entry.tsx` SHALL register **Change Plan Authority…** and **Edit Plan Base Branch…** in `Cmd+K` (Constitution V).
- `PlanAuthorityModal` SHALL call `POST /api/plans/{id}/policy/preview` when previewing `deliver`, display all `eligible_immediate_merges` (issue key, PR `#N` link, base, draft-ready badge), ineligible open PRs, unchanged Backlog count, and the release-authorization separation notice, and require confirmation before calling `POST /api/plans/{id}/policy`.
- `PlanBaseBranchModal` SHALL validate branch names, call `POST /api/plans/{id}/policy/preview` to preview forward-only impact and any `old_base_open_prs` that will be flagged (never silently retargeted/merged), and commit via `POST /api/plans/{id}/policy`.

- **GIVEN** a Plan Tab open on a `build` plan with 1 eligible green PR on `main`
- **WHEN** the user clicks `auth: build ▾` in the Plan Tab Toolbar and selects `deliver`
- **THEN** `PlanAuthorityModal` renders the green PR in the immediate-merge confirmation preview and states release authorization stays separate; clicking confirm applies `authority: "deliver"`

#### R11: `IssueInspector` Worktree & Recovery, Launch Preflight, Separated Errors & Old-Base PR UI
`IssueInspector` (and DAG/List badges for old-base PRs) SHALL render:
1. **Old-base PR flag**: distinct amber badge + decision callout when `issue.pr?.base_mismatch` or `issue.base_branch_mismatch` is set, showing snapshotted `dispatched_base`, PR `base_ref_name`, and current `policy.base_branch`.
2. **Worktree & Recovery section**: displays retained worktree path/name, branch, and status pills (`Clean` / `N modified` / `N untracked` / `N unpushed` / `Live worker`), sample dirty files, and explicit **Resume**, **Fresh worktree**, and **Safe cleanup** buttons (with `Safe cleanup` and `Fresh worktree` guarded/disabled with `cleanup_blocked_reason` when protected).
3. **Launch Preflight section**: shows resolved `repo`, `base`, `mode`, and `WORKTREE_INIT_SCRIPT` (plus source), status badges (`ok` / `warning` / `error`), Fab-vs-non-Fab mismatch remediation, and a **Re-check preflight** button calling `POST /api/plans/{id}/issues/{key}/preflight`.
4. **Separated Error callouts**: distinct **Original launch failure** (`issue.launch_error`) and **Latest retry error** (`issue.retry_error`) blocks so retry errors never obscure the initial launch cause.

- **GIVEN** an issue with a retained dirty worktree, a Fab-vs-non-Fab preflight error, an original launch failure, and a subsequent retry error
- **WHEN** the user inspects that issue in `IssueInspector`
- **THEN** all four blocks render simultaneously with **Safe cleanup** disabled explaining the dirty files, and both original launch failure and latest retry error visible separately

#### R12: One-Line Quiet-Plan / Next-Action Banner
`PlanQuietBanner` (`app/frontend/src/components/plan/plan-quiet-banner.tsx`) SHALL render a compact single-line *"Why the plan is quiet / Next action"* bar directly under the Plan Tab Toolbar in `GridV2PlanTabView`, `PlanPage`, and `MobilePlanView`, displaying `detail.quiet_summary.why` and `detail.quiet_summary.next_action` with a clickable quick-action trigger mapped to `next_action_kind`.

- **GIVEN** a quiet or paused plan loaded in a Plan Tab or `/plan/$id`
- **WHEN** the Plan view renders
- **THEN** the single-line quiet banner displays both the reason the plan is quiet and the next action without wrapping or clipping, and clicking its action chip triggers the corresponding control (e.g. Resume, Authority modal, Needs You issue selection)

### Documentation & Verification

#### R13: Spec & Skill Plan Documentation Updates
`docs/specs/plan-to-plan/spec-plan-machine.md` SHALL document direct `authority` preview/controls, forward-only `base_branch` snapshot & old-base PR flagging, default worktree retention / Safe cleanup / Retry modes, and launch preflight / error separation / quiet-plan banner. `app/backend/cmd/grid/skill/plan.md` and `docs/site/skill/plan.md` SHALL be updated identically (verified byte-identical via `diff -q`).

- **GIVEN** the completed PR diff
- **WHEN** `diff -q app/backend/cmd/grid/skill/plan.md docs/site/skill/plan.md` runs and `docs/specs/plan-to-plan/spec-plan-machine.md` is inspected
- **THEN** the two skill files are byte-identical and both spec and skill document authority, base, worktree, and preflight contracts

#### R14: Backend, Frontend Unit, Playwright E2E & Demo Verification
All new backend behavior SHALL have Go `-race` unit/API tests (`just test-backend-race`), all new frontend components/API methods SHALL have Vitest unit tests (`just test-frontend`), and `app/frontend/tests/e2e/plan-policy-preflight.spec.ts` (with Constitution § Test Intent Comments) + `app/frontend/tests/demo/plan-policy-preflight.demo.ts` SHALL exercise `deliver` merge preview, forward-only `base_branch`, retained worktrees & recovery, preflight mismatch detection, separated launch/retry errors, and the quiet-plan banner. `just lint` and `tsc --noEmit` SHALL pass with 0 errors.

- **GIVEN** the completed implementation
- **WHEN** `just lint`, `just test-backend-race`, `just test-frontend`, and `just test-e2e plan-policy-preflight` run
- **THEN** all checks pass cleanly with 0 lint issues and 0 test failures

### Design Decisions

#### Unified Read-Only Policy Preview Endpoint (`POST /api/plans/{id}/policy/preview`)
**Decision**: Handle both `authority` (especially `deliver` immediate-merge preview) and `base_branch` (forward-only old-base PR & in-flight worker preview) inside one read-only `POST /api/plans/{id}/policy/preview` endpoint accepting `linear.PolicyPatch`.
**Why**: Keeps the preview contract 1:1 with `POST /api/plans/{id}/policy`, honors Constitution IX (uniform HTTP `POST`), and guarantees the preview reuses `planmachine`'s exact `VerifyCompletionEvidence` / `canAutoMergePR` / `canAutoReadyDraftPR` eligibility logic without duplication.
**Rejected**: Separate `/authority/preview` and `/base-branch/preview` endpoints (duplicates policy-loading and PR-overlay joins) or client-side-only preview estimation (would drift from server-side `VerifyCompletionEvidence`).
*Introduced by*: 270101-y3uj-plan-policy-worktree-preflight

#### Static `.envrc` Parsing + Host-Env Sanitization for `WORKTREE_INIT_SCRIPT` (SHL-134)
**Decision**: Parse `WORKTREE_INIT_SCRIPT` statically from `<repo>/.envrc` without executing shell code, check inherited daemon `os.Environ()`, fail preflight when a non-Fab repo's own `.envrc` invokes `fab`, and strip leaked daemon-env `WORKTREE_INIT_SCRIPT` when `GridPlanSpawner.Spawn` runs `wt create` on a non-Fab repo.
**Why**: Eliminates both failure modes behind SHL-134 while strictly honoring Constitution I (zero shell execution of untrusted `.envrc` files).
**Rejected**: Running `direnv export` or `sh -c` on `.envrc` inside `gridd` (shell-injection/execution hazard violating Constitution I) or disabling `wt` init globally (would break Fab repos that need `fab sync`).
*Introduced by*: 270101-y3uj-plan-policy-worktree-preflight

#### Separate `Attempt.LaunchError` and `Attempt.RetryError` Fields in `state.yaml`
**Decision**: Persist `LaunchError` and `RetryError` as distinct `*AttemptError` fields on `operator.Attempt` rather than concatenating into `Attempt.Escalated` map keys.
**Why**: Keeps all attempt durability in `state.yaml` (Constitution II) while guaranteeing retry failures (`worktree_protected`, `stuck_spawn`, `attempt_already_running`) never erase or bury the original launch failure (`preflight`, `worktree_create`, `worktree_init`, `spawn`).
**Rejected**: Storing both inside `Attempt.Escalated` strings and parsing them back in the UI (fragile string matching and loses phase/timestamp/retry-mode structure).
*Introduced by*: 270101-y3uj-plan-policy-worktree-preflight

## Tasks

### Phase 1: Setup & Core Types

- [x] T001 Run `just setup` (if `app/frontend/node_modules` is absent) to provision frontend dependencies, Playwright browsers, and pinned `tmux`/`gmux` binaries <!-- R14 -->
- [x] T002 [P] Extend `app/backend/internal/prstatus/prstatus.go` (`ghPR` GraphQL query + `PRStatus.BaseRefName`) and add unit tests in `app/backend/internal/prstatus/prstatus_test.go` <!-- R1 -->
- [x] T003 [P] Add `DispatchedBase`, `LaunchErrorPhase` (`ParseLaunchErrorPhase`), `AttemptError`, `LaunchError`, and `RetryError` to `app/backend/internal/operator/schema.go` and project them onto `app/backend/internal/autopilot/queue.go` (`Entry`, `QueueSnapshotItem`, `SnapshotPlanQueue`) with unit tests <!-- R3, R8 -->

### Phase 2: Backend Core Implementation

- [x] T004 Add `app/backend/internal/planmachine/policy_preview.go` (`PreviewPolicy`, `PolicyPreviewResult`, `MergePreviewItem`, `OldBasePRPreview`) reusing `VerifyCompletionEvidence` / `canAutoMergePR` / `canAutoReadyDraftPR` and add unit tests in `app/backend/internal/planmachine/policy_preview_test.go` <!-- R2 -->
- [x] T005 Implement forward-only `DispatchedBase` snapshotting and `BlockerBaseBranchMismatch` (`BaseBranchMismatchView`, `BaseBranchMismatchCommentPrefix`) across `app/backend/internal/planmachine/{blocker,evidence,tick,types}.go` (updating all `//exhaustive:enforce` switches) with unit tests <!-- R3 -->
- [x] T006 Implement `app/backend/internal/planmachine/preflight.go` (`PreflightStatus`, `WorktreeInitSource`, `EvaluateLaunchPreflight`, static `.envrc` `WORKTREE_INIT_SCRIPT` parser, Fab-vs-non-Fab mismatch checks for SHL-134) and wire the pre-dispatch preflight gate in `app/backend/internal/planmachine/tick.go`, plus unit tests in `app/backend/internal/planmachine/preflight_test.go` <!-- R7 -->
- [x] T007 Update `app/backend/internal/autopilot/{rm,spawn,rules,reconcile}.go` and `app/backend/internal/serverruntime/plan_env.go` for default worktree retention (`RemoveRetryable` returning `Leftover`), `GridPlanSpawner` stripping leaked host-env `WORKTREE_INIT_SCRIPT` on non-Fab repos and decoding exit-7 `WtCreateError` kept worktrees, and preserving `Attempt.LaunchError` separately from `Attempt.RetryError`, with unit tests <!-- R4, R7, R8 --> <!-- rework: strip host-env Fab WORKTREE_INIT_SCRIPT on non-Fab repos even when .envrc sets a non-Fab script; reuse riff receipt decoding helper if practical -->
- [x] T008 Add `app/backend/internal/planmachine/worktree.go` (`RetryWorktreeMode`, `ParseRetryWorktreeMode`, `PlanWorktreeView`, `BuildWorktreeView`, `SafeCleanupWorktree` reusing `DefaultInspectWorktree` and bounded `wt delete --non-interactive`) and `app/backend/internal/planmachine/quiet.go` (`QuietPlanState`, `QuietActionKind`, `PlanQuietSummary`, `ComputeQuietSummary`) with unit tests <!-- R4, R5, R6, R9 -->

### Phase 3: Backend API & CLI Integration

- [x] T009 Wire `POST /api/plans/{id}/policy/preview`, `POST /api/plans/{id}/issues/{key}/worktree/cleanup`, and `POST /api/plans/{id}/issues/{key}/preflight` in `app/backend/api/router.go` and `app/backend/api/plans_policy_preflight.go`; extend `POST /api/plans/{id}/issues/{key}/retry` in `app/backend/api/plans_sole_writer.go` (`worktree_mode: resume|fresh`, `409 worktree_protected`, `launch_error`/`retry_error` separation); extend `GET /api/plans/{id}` in `app/backend/api/plans_view.go` (`pr.base_ref_name`, `pr.base_mismatch`, `dispatched_base`, `base_branch_mismatch`, `worktree`, `preflight`, `launch_error`, `retry_error`, `quiet_summary`), with API tests in `app/backend/api/plans_policy_preflight_test.go` <!-- R1, R2, R3, R4, R5, R6, R7, R8, R9 --> <!-- rework: gate prView.BaseMismatch & view.BaseBranchMismatch on isOpenPRState(prView.State); return structured 409 worktree_protected for singleflight followers in plans_idempotency.go -->
- [x] T010 Extend `app/backend/internal/gridclient/` and `app/backend/cmd/grid/{plan_policy,plan_retry,plan_worktree,plan_preflight,plan}.go` for `grid plan policy --preview`, `grid plan retry --worktree-mode`, `grid plan worktree cleanup`, `grid plan preflight`, and `quiet_summary` in `grid plan show`, with CLI tests <!-- R2, R5, R6, R7, R9 -->

### Phase 4: Frontend Implementation & E2E / Docs

- [x] T011 Add API client methods and TypeScript types (`previewPlanPolicy`, `cleanupPlanIssueWorktree`, `preflightPlanIssue`, `worktree_mode` on `retryPlanIssue`, extended `PlanDetail` / `PlanIssue` / `PlanPR`) in `app/frontend/src/api/client.ts` with tests in `app/frontend/src/api/client.plans.test.ts` <!-- R1, R2, R3, R4, R5, R6, R7, R8, R9 -->
- [x] T012 [P] Build `app/frontend/src/components/plan/plan-authority-modal.tsx`, `app/frontend/src/components/plan/plan-base-branch-modal.tsx`, and `app/frontend/src/components/plan/plan-quiet-banner.tsx` with colocated Vitest unit tests <!-- R10, R12 --> <!-- rework: deduplicate double loadDeliverPreview on mount when currentAuthority === deliver and add stale-response cancellation guard -->
- [x] T013 Integrate direct `auth:` / `base:` controls, modals, quiet-plan banner, and Command Palette registrations across `app/frontend/src/components/grid/v2/{grid-v2-tab-toolbar,grid-v2-plan-tab-view,grid-v2-entry}.tsx`, `app/frontend/src/components/plan/{plan-page,mobile-plan-view}.tsx`, and `app/frontend/src/lib/palette/plan.ts`, updating unit tests <!-- R10, R12 --> <!-- rework: handle bind_host and assign_operator in PlanQuietBanner onAction callbacks in grid-v2-plan-tab-view.tsx and plan-page.tsx so banner buttons are never no-ops -->
- [x] T014 Update `app/frontend/src/components/plan/issue-inspector.tsx` (plus old-base PR indicators in `dag-canvas.tsx` / `plan-buckets.tsx`) with Worktree & Recovery (**Resume / Fresh worktree / Safe cleanup**), Launch Preflight (+ **Re-check preflight**), separated **Original launch failure** vs **Latest retry error** blocks, and Old-base PR decision callout, updating `issue-inspector.test.tsx` <!-- R11 -->
- [x] T015 Update `docs/specs/plan-to-plan/spec-plan-machine.md`, `app/backend/cmd/grid/skill/plan.md`, and byte-identical `docs/site/skill/plan.md` with authority, base, worktree, and preflight behavior <!-- R13 --> <!-- rework: fix [--preview|--dry-run] -> [--preview] [--dry-run] in both skill/plan.md files so TestSkillTopicCommandsResolve/plan passes -->
- [x] T016 Add Playwright E2E spec `app/frontend/tests/e2e/plan-policy-preflight.spec.ts` (with Constitution § Test Intent Comments) and demo spec `app/frontend/tests/demo/plan-policy-preflight.demo.ts` (and CLI demo `app/backend/tests/demo/plan-policy-preflight.demo` if applicable), then run `just lint`, `just test-backend-race`, `just test-frontend`, and `just test-e2e plan-policy-preflight` <!-- R14 --> <!-- rework: verify TestSkillTopicCommandsResolve/plan + all affected backend-race, frontend, lint, and E2E tests pass -->

## Execution Order

- T002 and T003 run before T004–T008.
- T004–T008 complete before T009 (API wiring) and T010 (CLI).
- T011 runs before T012–T014 (frontend components).
- T012 can run alongside T011's types once finalized; T013 and T014 depend on T011–T012.
- T016 runs after T009–T015 to verify the integrated stack end-to-end.

## Acceptance

### Functional Completeness

- [x] A-001 R1: `prstatus.PRStatus` captures `baseRefName` from the batched GraphQL query and `GET /api/plans/{id}` exposes `pr.base_ref_name`, `pr.base_mismatch`, and `pr.expected_base_branch`.
- [x] A-002 R2: `POST /api/plans/{id}/policy/preview` and `grid plan policy --preview` return accurate read-only `authority_preview` (`eligible_immediate_merges`, `ineligible_open_prs`, `backlog_unchanged_count`, `release_authorization_note`) and `base_branch_preview` (`old_base_open_prs`, `in_flight_workers_unchanged`) without mutating Linear.
- [x] A-003 R3: `planmachine.Tick` snapshots `DispatchedBase` on `Attempt`, flags open PRs targeting an old base via `BlockerBaseBranchMismatch` (`BaseBranchMismatchView` + idempotent Linear alert) without silently retargeting or auto-merging them, and leaves in-flight workers on their snapshotted base untouched.
- [x] A-004 R4: Worker worktrees are retained by default after completion/exit/failure, `RemoveRetryable` returns `Leftover`, `GridPlanSpawner` decodes exit-7 `WtCreateError` kept worktrees, and `GET /api/plans/{id}` surfaces `PlanWorktreeView` with accurate `can_safe_cleanup` and `cleanup_blocked_reason`.
- [x] A-005 R5: `POST /api/plans/{id}/issues/{key}/worktree/cleanup` and `grid plan worktree cleanup` refuse protected worktrees (`409 worktree_protected`) and cleanly delete unoccupied clean worktrees via `wt delete --non-interactive`.
- [x] A-006 R6: `POST /api/plans/{id}/issues/{key}/retry` and `grid plan retry --worktree-mode` support `resume` (reuse retained worktree) and `fresh` (guard dirty/unpushed with `409 worktree_protected`, clean-delete & recreate when clean).
- [x] A-007 R7: `EvaluateLaunchPreflight` (`POST .../preflight`, `grid plan preflight`, `planIssueView.preflight`, and `Tick` pre-dispatch gate) resolves repo, base, mode, and `WORKTREE_INIT_SCRIPT` (statically parsed from `.envrc` + daemon env), catches Fab-vs-non-Fab mismatches (SHL-134), and strips leaked host-env `WORKTREE_INIT_SCRIPT` in `GridPlanSpawner` for non-Fab repos.
- [x] A-008 R8: `Attempt.LaunchError` and `Attempt.RetryError` are stored and exposed independently so retry failures never overwrite or hide the original launch failure.
- [x] A-009 R9: `ComputeQuietSummary` deterministically derives `quiet_summary` (`state`, `why`, `next_action`, `next_action_kind`) on `GET /api/plans/{id}` and `grid plan show`.
- [x] A-010 R10: Plan Tab Toolbar (`GridV2TabToolbar`), `PlanPage`, `MobilePlanView`, and Command Palette expose direct `authority` (`PlanAuthorityModal` with `deliver` merge confirmation preview) and forward-only `base_branch` (`PlanBaseBranchModal`) controls.
- [x] A-011 R11: `IssueInspector` displays Worktree & Recovery (**Resume / Fresh worktree / Safe cleanup**), Launch Preflight (+ **Re-check preflight**), separated **Original launch failure** vs **Latest retry error** blocks, and Old-base PR decision callouts.
- [x] A-012 R12: `PlanQuietBanner` renders a compact single-line *"Why the plan is quiet / Next action"* bar under the Plan Tab Toolbar with working quick-action triggers.
- [x] A-013 R13: `docs/specs/plan-to-plan/spec-plan-machine.md` and byte-identical `app/backend/cmd/grid/skill/plan.md` & `docs/site/skill/plan.md` document authority, base, worktree, and preflight behavior.

### Behavioral Correctness

- [x] A-014 R3: Promoting `authority` to `deliver` never auto-merges or auto-readies an open PR whose `base_ref_name` mismatches `policy.BaseBranch`, and changing `base_branch` never interrupts running workers or retargets open PRs on GitHub.
- [x] A-015 R7: Dispatching a non-Fab repo when `gridd`'s host environment carries `WORKTREE_INIT_SCRIPT="fab sync"` succeeds cleanly without running `fab sync`, whereas a non-Fab repo whose own `.envrc` sets `WORKTREE_INIT_SCRIPT="fab sync"` fails preflight before creating a worktree.

### Scenario Coverage

- [x] A-016 R14: Backend Go `-race` tests pass across `internal/{prstatus,operator,autopilot,serverruntime,planmachine,gridclient}`, `api`, and `cmd/grid`.
- [x] A-017 R14: Frontend `tsc --noEmit` and Vitest unit tests pass covering `PlanAuthorityModal`, `PlanBaseBranchModal`, `PlanQuietBanner`, `IssueInspector`, `GridV2TabToolbar`, `GridV2PlanTabView`, `PlanPage`, and `client.ts`.
- [x] A-018 R14: Playwright E2E spec `app/frontend/tests/e2e/plan-policy-preflight.spec.ts` (with complete Constitution § Test Intent Comments) passes on the isolated rig via `just test-e2e plan-policy-preflight`.

### Edge Cases & Error Handling

- [x] A-019 R5: Safe cleanup and Fresh worktree retry reject worktrees with any single modified file, untracked file, unpushed commit, unreadable git status, or live occupying pane with HTTP `409 worktree_protected` and zero data loss.
- [x] A-020 R8: Repeated failed retries update only `retry_error` while keeping the original `launch_error` verbatim until a new worker attaches or the issue completes.
- [x] A-021 R10: Offline/disconnected Plan views disable authority, base_branch, cleanup, retry, and preflight mutations gracefully without crashing.

### Code Quality

- [x] A-022 Pattern consistency: New Go closed sets use named types, constants, `Parse*` functions, and `//exhaustive:enforce` switches passing `just lint` with 0 issues.
- [x] A-023 No unnecessary duplication: Worktree inspection reuses `planmachine.DefaultInspectWorktree`, worktree deletion uses `wt delete --non-interactive`, and policy preview reuses `VerifyCompletionEvidence` / `canAutoMergePR` / `canAutoReadyDraftPR`.
- [x] A-024 Uniform HTTP verbs: Every new mutating or preview endpoint under `/api/plans/*` uses `POST` (Constitution IX).
- [x] A-025 Keyboard-first: New toolbar actions (`Change Plan Authority…`, `Edit Plan Base Branch…`) are registered in the Command Palette (Constitution V).
- [x] A-026 Test intent comments: Every `test()` in `app/frontend/tests/e2e/plan-policy-preflight.spec.ts` carries a JSDoc block with **Proves:** and **Steps:** plus a file-header setup comment.

### Security

- [x] A-027 R5, R7: All Go subprocess calls (`git`, `wt`, `gh`) use `exec.CommandContext` with explicit argument slices and timeouts, `.envrc` is parsed statically with zero shell execution, and stderr/URL diagnostics pass through `RedactRepoCredentials` (Constitution I).

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

None — this change adds new functionality without making existing code redundant

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Use uniform HTTP `POST` for `policy/preview`, `worktree/cleanup`, and `preflight` endpoints | Mandated by Constitution IX and consistent with `retarget/preview`. | S:90 R:90 A:95 D:95 |
| 2 | Certain | Model all new closed sets as typed Go enums with `Parse*` functions and `//exhaustive:enforce` switches | Mandated by `fab/project/code-quality.md` and `code-review.md`. | S:85 R:90 A:95 D:95 |
| 3 | Certain | Refuse both `Safe cleanup` and `Fresh worktree` retry with `409 worktree_protected` when dirty/untracked/unpushed/occupied | Guarantees zero silent loss of uncommitted edits, untracked files, or unpushed commits. | S:85 R:85 A:85 D:80 |
| 4 | Confident | Parse `.envrc` `WORKTREE_INIT_SCRIPT` statically and strip leaked host-env `WORKTREE_INIT_SCRIPT` on non-Fab repos in `GridPlanSpawner` | Fixes both root causes of SHL-134 without shell execution (Constitution I). | S:75 R:80 A:80 D:75 |
| 5 | Certain | Compute `quiet_summary` server-side in `internal/planmachine` and surface on `GET /api/plans/{id}` and `grid plan show` | Follows Constitution II (server-side derivation) so CLI and UI never diverge. | S:80 R:85 A:85 D:80 |

5 assumptions (4 certain, 1 confident, 0 tentative).
