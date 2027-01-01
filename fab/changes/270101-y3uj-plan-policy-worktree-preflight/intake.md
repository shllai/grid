# Intake: Direct Authority & Forward-Only Base Branch Controls, Worktree Retention & Launch Preflight

**Change**: 270101-y3uj-plan-policy-worktree-preflight
**Created**: 2027-01-01

## Origin

Initiated from Linear issue **SHL-194** in the **Grid Pages** (`960a9fcf1722`) plan (one-shot `/fab-new` invocation with full issue brief and upstream SHL-191 / SHL-193 handoffs):

> **SHL-194 — Direct authority & forward-only base_branch controls, worktree retention & launch preflight**
>
> Implement SHL-147's policy UI controls, default worktree retention, and launch preflight/recovery:
> - **Direct `authority` control:** Make `explore | build | deliver` changeable directly from the Plan Tab Toolbar with a confirmation preview listing any green PRs eligible to merge immediately when enabling `deliver` (keeping release authorization separate).
> - **Forward-only `base_branch` editing:** Allow editing `base_branch` from the Plan Tab Toolbar; snapshot `base` at dispatch; flag open PRs targeting the old base for an explicit decision without silently retargeting or merging them.
> - **Worktree retention by default:** Keep worker worktrees after completion for inspection/testing/follow-up (protecting uncommitted edits, untracked files, and unpushed commits) with manual cleanup and Retry options (**Resume / Fresh worktree / Safe cleanup**).
> - **Launch preflight & quiet-plan banner:** Before dispatch, show resolved repo, base, mode, and worktree initializer (`WORKTREE_INIT_SCRIPT` / Fab-vs-non-Fab mismatch check, fixing SHL-134); separate original launch failure from retry errors; show a one-line *"Why the plan is quiet / Next action"* banner in the Plan Tab Toolbar.
> - **Completion test:** Backend + frontend unit & Playwright tests covering `deliver` merge preview, forward-only `base_branch`, retained worktrees, and preflight mismatch detection.
> - **In this PR:** Update the plan spec (`docs/specs/plan-to-plan/spec-plan-machine.md`) and `grid skill plan` (`app/backend/cmd/grid/skill/plan.md` & byte-identical `docs/site/skill/plan.md`) with authority, base, worktree, and preflight behavior.

## Why

1. **Policy changes are currently CLI-only or opaque in the UI.** `POST /api/plans/{id}/policy` already persists `authority` and `base_branch` into Linear `Project.content ## Policy`, but `GridV2TabToolbar` exposes neither control and `PlanPage` renders them as read-only badges. Promoting a plan to `deliver` without previewing which green PRs will merge immediately risks surprise merges, while changing `base_branch` mid-flight currently triggers generic PR-base mismatch escalations without surfacing forward-only semantics or distinguishing snapshotted dispatch bases from newly edited policy bases.
2. **Worktree retention and recovery lack visibility and safe controls.** Completed or failed worker worktrees remain on disk without UI inspection or safe cleanup. Retrying a finished issue (`DropRetryable`) currently drops the attempt without returning its `Leftover`, leaving the prior worktree untracked so subsequent `wt create --name` launches can collide. Users have no way to inspect dirty/untracked/unpushed worktree state, safely clean up clean worktrees, or choose between **Resume**, **Fresh worktree**, and **Safe cleanup** while protecting uncommitted edits, untracked files, and unpushed commits.
3. **Launch failures (including SHL-134) happen too late and get obscured on retry.** Today `GridPlanSpawner` invokes `wt create` inheriting `os.Environ()`, which can carry a direnv-loaded `WORKTREE_INIT_SCRIPT="fab sync"` (or a repo `.envrc` setting a Fab initializer on a repo without `fab/`), causing `wt init` failures (exit 7) that leave broken worktrees behind. When a user retries, the secondary retry error overwrites or buries the original launch failure in `Attempt.Escalated`. Meanwhile, when a plan stops dispatching (paused, Needs You hold, unset execution mode, `authority: explore`, review cap, missing Plan Operator, or Backlog-only), the Plan Tab Toolbar gives no one-line explanation of why the plan is quiet or what to do next.

## What Changes

### 1. Direct `authority` Control & `deliver` Merge Confirmation Preview

#### Backend
- **Add `BaseRefName` to `prstatus.PRStatus` and `planPRView`**:
  - Extend the batched `gh api graphql` query in `app/backend/internal/prstatus/prstatus.go` (`ghPR`) to fetch `baseRefName`, store `BaseRefName string` on `prstatus.PRStatus`, and project `base_ref_name` onto `planPRView` in `app/backend/api/plans_view.go` alongside `base_mismatch` (true when `policy.BaseBranch != "" && pr.BaseRefName != "" && pr.BaseRefName != policy.BaseBranch`) and `expected_base_branch`.
- **Add read-only `POST /api/plans/{id}/policy/preview` (`app/backend/api/plans_policy_preview.go` + `app/backend/internal/planmachine/policy_preview.go`)**:
  - Accepts `linear.PolicyPatch` (strict JSON decoding, validated via `patch.Validate()`).
  - Never mutates Linear, `state.db`, or GitHub.
  - Computes the effective resulting `ProjectPolicy` and evaluates every open PR-producing issue (`fab` / `code`) against the exact same auto-merge eligibility rules used by `planmachine.Tick` (`VerifyCompletionEvidence` / `canAutoMergePR` / `canAutoReadyDraftPR`), using live PR metadata (`prstatus` + optional `PRProbe.FindIssuePR` on the owning host when PR base/checks are missing from `prstatus`).
  - Returns `PlanPolicyPreviewResponse`:
    ```json
    {
      "project_slug": "960a9fcf1722",
      "current_policy": { "authority": "build", "merge_mode": "merge-auto", "base_branch": "main", "review_cap": 3 },
      "proposed_policy": { "authority": "deliver", "merge_mode": "merge-auto", "base_branch": "main", "review_cap": 3 },
      "authority_preview": {
        "enabling_deliver": true,
        "eligible_immediate_merges": [
          {
            "issue_key": "SHL-185",
            "title": "...",
            "pr_number": 23,
            "pr_url": "https://github.com/...",
            "base_ref_name": "main",
            "is_draft": false,
            "would_ready_draft": false,
            "checks": "pass",
            "merge_mode": "merge-auto"
          }
        ],
        "ineligible_open_prs": [
          {
            "issue_key": "SHL-186",
            "pr_number": 24,
            "pr_url": "https://github.com/...",
            "base_ref_name": "release/v0.1",
            "reason": "PR targets release/v0.1, expected base_branch main"
          }
        ],
        "backlog_unchanged_count": 12,
        "release_authorization_note": "Enabling deliver authorizes auto-merging eligible green PRs under the plan's merge_mode and base_branch. Release/deploy authorization stays separate."
      },
      "base_branch_preview": {
        "changing": false,
        "previous_base": "main",
        "proposed_base": "main",
        "forward_only_note": "Edits apply to future dispatches only. In-flight workers keep their snapshotted base; open PRs on the old base are flagged for explicit decision and never silently retargeted or merged.",
        "in_flight_workers_unchanged": [],
        "old_base_open_prs": []
      }
    }
    ```
- **CLI**: Extend `grid plan policy <project-id>` (`app/backend/cmd/grid/plan_policy.go`) with `--preview` / `--dry-run` calling `POST /api/plans/{id}/policy/preview` so CLI users can also inspect eligible immediate merges and old-base PR impact before applying.

#### Frontend
- Add `previewPlanPolicy(planId, patch, account?)` in `app/frontend/src/api/client.ts` with full TypeScript types (`PlanPolicyPreview`, `PlanMergePreviewItem`, `PlanOldBasePRPreview`).
- Add direct `auth: <explore|build|deliver> ▾` button in:
  - `GridV2TabToolbar` (`app/frontend/src/components/grid/v2/grid-v2-tab-toolbar.tsx`) for active `kind: "plan"` Tabs,
  - `PlanPage` header (`app/frontend/src/components/plan/plan-page.tsx`, replacing the static `plan-authority-badge` while preserving `data-testid="plan-authority-badge"` / adding `plan-authority-trigger`),
  - `MobilePlanView` (`app/frontend/src/components/plan/mobile-plan-view.tsx`).
- Register **Change Plan Authority…** in the Command Palette (`lib/palette/plan.ts` & `grid-v2-entry.tsx`, Constitution V).
- Build `PlanAuthorityModal` (`app/frontend/src/components/plan/plan-authority-modal.tsx`):
  - Lets the user choose `explore`, `build`, or `deliver` with clear behavioral summaries.
  - Whenever `deliver` is selected (or previewed from a lower authority), fetches `POST /api/plans/{id}/policy/preview` (`{ authority: "deliver" }`) and displays a confirmation preview listing every green PR eligible to merge immediately (issue key, PR `#N` link, base branch, draft-ready indicator), any open PRs that will NOT auto-merge (and why), unchanged Backlog count, and an explicit callout that release authorization stays separate.
  - Requires explicit confirmation click (`Enable deliver` / `Apply authority`) before calling `POST /api/plans/{id}/policy`. Disabled cleanly while disconnected (`isDisconnected`).

---

### 2. Forward-Only `base_branch` Editing, Dispatch Snapshot & Old-Base PR Flagging

#### Backend
- **Dispatch-time base snapshot**:
  - Add `DispatchedBase string` (`yaml:"dispatched_base,omitempty" json:"dispatched_base,omitempty"`) to `operator.Attempt` (`app/backend/internal/operator/schema.go`) and `autopilot.QueueSnapshotItem` / `autopilot.Entry` (`app/backend/internal/autopilot/queue.go`), populated at dispatch in `planmachine.Tick` with the effective base snapshotted for that attempt (`policy.BaseBranch` when set, else the repo's resolved default branch or stack base) while keeping `Attempt.Base` for `wt create --base` / `fab status set-base-branch`.
  - Expose `dispatched_base` on `planIssueView` (`app/backend/api/plans_view.go`).
- **Forward-only old-base PR flagging (never silent retarget or merge)**:
  - Add closed blocker type `BlockerBaseBranchMismatch BlockerType = "base_branch_mismatch"` (updating `ParseBlockerType` and all `//exhaustive:enforce` switches) and structured `BaseBranchMismatch *BaseBranchMismatchView` (`pr_number`, `pr_url`, `pr_base`, `dispatched_base`, `policy_base`, `message`, `options`) on `planIssueView` and `BlockerCard`.
  - In `planmachine.Tick` (`app/backend/internal/planmachine/tick.go`) and `VerifyCompletionEvidence` (`app/backend/internal/planmachine/evidence.go`):
    - When `policy.BaseBranch != "" && pr.BaseRefName != "" && pr.BaseRefName != policy.BaseBranch`:
      - NEVER call `ReadyPR`, NEVER call `MergePR`, NEVER silently retarget the PR on GitHub, and NEVER mark `Done`.
      - Post an idempotent structured Linear comment (`BaseBranchMismatchCommentPrefix = "Old-base PR flagged by Plan Machine:"`) naming the PR `#N`, its current target base `pr.BaseRefName`, the snapshotted dispatch base (if recorded), and the updated plan `base_branch`, asking for an explicit decision (retarget PR base on GitHub, merge manually into the old base, or retry with a fresh worktree / supersede against the new base).
      - Classify the issue in `Needs You` (`HITL_ACTIONABLE`) with `BlockerBaseBranchMismatch` so it surfaces in the Clear Queue, DAG, List, and Inspector.
    - In-flight workers without an open PR yet keep running on their snapshotted `DispatchedBase` without interruption; only future dispatches use the new `policy.BaseBranch`.
  - `POST /api/plans/{id}/policy/preview` with `base_branch` lists every open PR whose `base_ref_name` differs from the proposed `base_branch` under `base_branch_preview.old_base_open_prs` and lists in-flight worker issues under `in_flight_workers_unchanged`.

#### Frontend
- Add direct `base: <branch|default> ▾` button in `GridV2TabToolbar`, `PlanPage`, and `MobilePlanView` (plus Command Palette **Edit Plan Base Branch…**).
- Build `PlanBaseBranchModal` (`app/frontend/src/components/plan/plan-base-branch-modal.tsx`):
  - Text input for the new `base_branch` (with quick-clear button to revert to repo default and branch-name validation matching server rules).
  - Debounced / on-preview call to `POST /api/plans/{id}/policy/preview` (`{ base_branch }`) showing:
    - Forward-only notice (only future dispatches use the new base; running workers stay on their snapshotted base),
    - Warning list of open PRs targeting the old base that will be flagged for explicit review (never silently retargeted or merged).
  - Commits via `POST /api/plans/{id}/policy` (`{ base_branch }`).
- In `IssueInspector`, DAG cards, and List rows: display a distinct amber **Old base** badge (`base: <pr_base> ≠ <policy_base>`) and explicit decision panel whenever `issue.pr?.base_mismatch` or `issue.base_branch_mismatch` is present, showing the snapshotted dispatch base, current PR base, and current plan `base_branch`.

---

### 3. Worktree Retention by Default, Safe Cleanup & Retry Options (`Resume` / `Fresh worktree` / `Safe cleanup`)

#### Backend
- **Retention by default invariant**:
  - Worker worktrees are retained on disk after completion (`Done`), worker exit, PR merge, `## Result` verification, and Tab close — never auto-deleted by `Tick`, `ReconcileTabClose`, or `GCStaleWorkspaces`.
  - Fix `autopilot.dropAttempt` (`app/backend/internal/autopilot/rm.go`) so `RemoveRetryable` also returns the recorded `Worktree`/`Branch` `Leftover` (instead of discarding it when `a.IsDone()`), controlled by the caller's chosen `RetryWorktreeMode`.
  - In `GridPlanSpawner.Spawn` (`app/backend/internal/serverruntime/plan_env.go`), parse `wt create --json` error receipts (specifically exit code 7 / `wt init failed` keeping the worktree) into `*riff.WtCreateError` with `Kept` populated (matching `internal/riff/riff.go`) so init-failed worktrees are retained and recorded in `Attempt.FailedWorktree` rather than lost or misclassified.
- **Worktree inspection on `GET /api/plans/{id}`**:
  - Add `PlanWorktreeView` on `planIssueView`:
    ```go
    type PlanWorktreeView struct {
        Path                 string   `json:"path,omitempty"`
        Name                 string   `json:"name,omitempty"`
        Branch               string   `json:"branch,omitempty"`
        Exists               bool     `json:"exists"`
        Retained             bool     `json:"retained"`
        LiveWorker           bool     `json:"live_worker"`
        Dirty                bool     `json:"dirty"`
        ModifiedCount        int      `json:"modified_count"`
        UntrackedCount       int      `json:"untracked_count"`
        UnpushedCommits      int      `json:"unpushed_commits"`
        HasUpstream          bool     `json:"has_upstream"`
        SampleDirtyFiles     []string `json:"sample_dirty_files,omitempty"`
        CanSafeCleanup       bool     `json:"can_safe_cleanup"`
        CleanupBlockedReason string   `json:"cleanup_blocked_reason,omitempty"`
        Error                string   `json:"error,omitempty"`
    }
    ```
  - Populated in `planDetailWithAccount` by joining `operator.Attempt` records (for the plan) + live tabs + `planmachine.DefaultInspectWorktree` on the owning host (bounded concurrent inspection, credential-redacted).
  - `CanSafeCleanup` is `true` **only** when `Exists && !LiveWorker && !Dirty && ModifiedCount == 0 && UntrackedCount == 0 && UnpushedCommits == 0 && Error == ""`. Any modified file, untracked file, unpushed commit, or active worker/pane sets `CanSafeCleanup = false` with an explicit `CleanupBlockedReason`.
- **Manual Safe Cleanup endpoint (`POST /api/plans/{id}/issues/{key}/worktree/cleanup`)**:
  - Owner-host fenced, `op_id` idempotent (`beginPlanOp`).
  - Re-inspects live Tabs/panes (cwd occupancy check) and git status via `DefaultInspectWorktree` right before deletion.
  - If `LiveWorker` or `ModifiedCount > 0 || UntrackedCount > 0 || UnpushedCommits > 0` (or git inspection errored): **refuses** with HTTP `409 Conflict`, `code: "worktree_protected"`, returning the full `worktree` status object (`dirty`, `modified_count`, `untracked_count`, `unpushed_commits`, `sample_dirty_files`, `cleanup_blocked_reason`) and touches nothing on disk.
  - If clean and unoccupied: removes the worktree via bounded `exec.CommandContext` (`wt delete --non-interactive <name>`, falling back to `git worktree remove <path>` only if `wt` is absent? No — Constitution III: call `wt delete --non-interactive <name>` via the existing `wt` wrapper), clears stale `Worktree` / `ReuseWorktree` / `FailedWorktree` pointers on non-active attempts in `state.yaml`, invalidates cache, broadcasts `/ws/state` `event: plans`, and returns `{ issue, removed: true, path, branch, op_id }`.
- **Retry options (`Resume` / `Fresh worktree` / `Safe cleanup`)**:
  - Define closed Go type `planmachine.RetryWorktreeMode` (`RetryWorktreeResume = "resume"`, `RetryWorktreeFresh = "fresh"`, parsed by `ParseRetryWorktreeMode`; empty defaults to `"resume"` for backwards compatibility).
  - Extend `POST /api/plans/{id}/issues/{key}/retry` (`app/backend/api/plans_sole_writer.go`) with optional `worktree_mode: "resume" | "fresh"` (and record `RetryWorktreeMode` on the attempt / retry metadata so `Tick` honors it):
    - **`resume`**: Keeps the retained worktree & branch on disk and reuses it on re-dispatch (`ReuseWorktree` / `ReuseBranch`), preserving uncommitted work and prior commits.
    - **`fresh`**: Inspects the existing retained worktree first. If it has uncommitted edits, untracked files, unpushed commits, or an active pane, **refuses** with HTTP `409 Conflict` (`code: "worktree_protected"`) + structured worktree status (also recording a `RetryError` without overwriting `LaunchError`) so user work is never destroyed. If the existing worktree is clean (or absent), safely cleans up the old worktree (`wt delete --non-interactive`), clears leftover worktree pointers on the dropped attempt, and queues a fresh worktree off the current `policy.BaseBranch`.
  - Extend `grid plan retry <KEY>` with `--worktree-mode resume|fresh` (default `resume`) and add `grid plan worktree cleanup <KEY> [--project <id>] [--op-id <op_id>] [--json]` CLI command.

#### Frontend
- Add `cleanupPlanIssueWorktree(planId, key, opts)` and `worktree_mode` option on `retryPlanIssue` in `app/frontend/src/api/client.ts`.
- Add a **Worktree & Recovery** section in `IssueInspector`:
  - Shows retained worktree name/path, branch, and status pills (`Clean` / `N modified` / `N untracked` / `N unpushed` / `Live worker`), plus sample dirty file list when protected.
  - Exposes three explicit recovery actions (where applicable to retryable/retained issues):
    1. **Resume** (`worktree_mode: "resume"`) — retries reusing the retained worktree,
    2. **Fresh worktree** (`worktree_mode: "fresh"`) — recreates a clean worktree off the current `base_branch` (guarded/blocked with explanation if dirty/untracked/unpushed),
    3. **Safe cleanup** (`POST .../worktree/cleanup`) — removes a clean retained worktree (disabled with `cleanup_blocked_reason` tooltip/note whenever modified files, untracked files, unpushed commits, or a live worker exist).

---

### 4. Launch Preflight (`WORKTREE_INIT_SCRIPT` / SHL-134), Launch-vs-Retry Error Separation & Quiet-Plan Banner

#### Backend
- **Launch Preflight evaluator (`app/backend/internal/planmachine/preflight.go`)**:
  - Define closed types:
    - `PreflightStatus`: `PreflightOK = "ok"`, `PreflightWarning = "warning"`, `PreflightError = "error"` (`ParsePreflightStatus`)
    - `WorktreeInitSource`: `WorktreeInitNone = "none"`, `WorktreeInitRepoEnvrc = "repo_envrc"`, `WorktreeInitHostEnv = "host_env"` (`ParseWorktreeInitSource`)
  - `EvaluateLaunchPreflight(ctx, g, iss, env)` resolves and validates before dispatch:
    1. **Repo**: resolves `iss.Repo` / `policy.DefaultRepo` via `env.ResolveRepo` (surfaces `RepoRecoveryView` on failure).
    2. **Base branch**: resolves effective base (`policy.BaseBranch` or repo default branch + stack parent if stacked).
    3. **Execution mode**: resolves `linear.ResolveExecutionMode(iss, policy)` (`fab | code | agent | operator | human | unset` + source); `unset` is a `PreflightError` (`code: "mode_unset"`).
    4. **Fab presence & `WORKTREE_INIT_SCRIPT` resolution (fixes SHL-134)**:
       - Checks `has_fab` (`<repo>/fab/` exists).
       - Inspects target repo's `.envrc` (parsing `WORKTREE_INIT_SCRIPT=...` / `export WORKTREE_INIT_SCRIPT=...` safely without executing any shell!) AND checks inherited daemon `os.Environ()` for `WORKTREE_INIT_SCRIPT`.
       - Detects **Fab-vs-non-Fab mismatches**:
         - **Error (`fab_dir_missing_for_fab_mode`)**: `execution_mode == "fab"` on a repo with `has_fab == false`. Remediation: switch issue mode to `code` or initialize `fab/` in the repo.
         - **Error (`worktree_init_fab_mismatch`)**: target repo's own `.envrc` configures a `WORKTREE_INIT_SCRIPT` invoking `fab` (e.g. `fab sync`, `fab ...`) on a repo with `has_fab == false`. Remediation: remove/fix `WORKTREE_INIT_SCRIPT` in `<repo>/.envrc` or initialize `fab/`.
         - **Warning / Auto-sanitized (`host_env_worktree_init_leaked`)**: daemon's own inherited `os.Environ()` carries `WORKTREE_INIT_SCRIPT` invoking `fab` while the target repo has `has_fab == false` and no repo `.envrc` setting it. **Fix in `GridPlanSpawner.Spawn`**: strip inherited `WORKTREE_INIT_SCRIPT` from `wt create`'s subprocess `Env` whenever the target repo is non-Fab and doesn't define its own `WORKTREE_INIT_SCRIPT` in `.envrc`, AND flag the leaked host env in preflight diagnostics so SHL-134 never crashes non-Fab dispatches!
         - **Warning (`fab_mode_without_init`)** (informational only, non-blocking): `execution_mode == "fab"` with `has_fab == true` and no `WORKTREE_INIT_SCRIPT` configured.
  - **Enforce preflight before dispatch in `planmachine.Tick`**:
    - Before calling `Enqueue` / `wt create`, `Tick` runs `EvaluateLaunchPreflight`. Any `PreflightError` (including `worktree_init_fab_mismatch` and `fab_dir_missing_for_fab_mode`) aborts dispatch cleanly before creating any worktree, records a structured `LaunchError` (`phase: "preflight"`), and posts an actionable idempotent escalation comment.
  - **Expose preflight on API**:
    - Include lightweight `preflight` (`PlanLaunchPreflightView`) on `planIssueView` in `GET /api/plans/{id}` for non-terminal leaf issues (on the owning host, bounded & cached per repo path during the request), plus an explicit `POST /api/plans/{id}/issues/{key}/preflight` endpoint (and `grid plan preflight <KEY> [--project <id>] [--json]` CLI verb) for on-demand re-check before launching or retrying.
- **Separate Original Launch Failure from Retry Errors**:
  - Add `AttemptError` struct (`app/backend/internal/operator/schema.go`):
    ```go
    type LaunchErrorPhase string
    const (
        LaunchErrorPhasePreflight      LaunchErrorPhase = "preflight"
        LaunchErrorPhaseWorktreeCreate LaunchErrorPhase = "worktree_create"
        LaunchErrorPhaseWorktreeInit   LaunchErrorPhase = "worktree_init"
        LaunchErrorPhaseSpawn          LaunchErrorPhase = "spawn"
        LaunchErrorPhaseRetry          LaunchErrorPhase = "retry"
    )

    type AttemptError struct {
        Code         string           `yaml:"code,omitempty" json:"code,omitempty"`
        Phase        LaunchErrorPhase `yaml:"phase,omitempty" json:"phase,omitempty"`
        Message      string           `yaml:"message" json:"message"`
        OccurredAt   string           `yaml:"occurred_at" json:"occurred_at"`
        AttemptSeq   int              `yaml:"attempt_seq,omitempty" json:"attempt_seq,omitempty"`
        WorktreePath string           `yaml:"worktree_path,omitempty" json:"worktree_path,omitempty"`
        RetryMode    string           `yaml:"retry_mode,omitempty" json:"retry_mode,omitempty"`
    }
    ```
  - Store `LaunchError *AttemptError` and `RetryError *AttemptError` separately on `operator.Attempt` (and project onto `autopilot.QueueSnapshotItem` and `planIssueView`).
  - **Preservation invariant**:
    - When an initial launch fails (preflight error, `wt create` failure, `wt init` exit 7, `prepareWorktree` failure, or `SpawnGrid` failure), write `Attempt.LaunchError` (only if `LaunchError == nil`, or when a fresh launch attempt starts after a successful prior spawn).
    - When a retry fails (e.g., `worktree_protected`, `stuck_spawn`, `attempt_already_running`, `enqueue_failed`, or a retry's own pre-check refusal), write **only** `Attempt.RetryError` — **never** overwrite or clear `Attempt.LaunchError`!
    - Clear both `LaunchError` and `RetryError` only when a worker successfully opens/attaches (`e.attach` succeeds) or completes (`Done`).
    - Return both `launch_error` and `retry_error` in `planIssueView` (`GET /api/plans/{id}`) and include `launch_error` alongside `error` when `POST /api/plans/{id}/issues/{key}/retry` returns a retry failure so the caller always sees both.
- **Server-derived Quiet-Plan / Next-Action Banner (`app/backend/internal/planmachine/quiet.go`)**:
  - Define closed enums `QuietPlanState` (`"complete" | "paused" | "active" | "quiet"`) and `QuietActionKind` (`"none" | "resume_dispatch" | "open_needs_you" | "promote_authority" | "review_old_base_prs" | "assign_operator" | "bind_host" | "promote_backlog" | "inspect_issue"`).
  - `ComputeQuietSummary(g, board, opts)` deterministically produces `PlanQuietSummary` (`state`, `why`, `next_action`, `next_action_kind`, `target_issue_key`, `eligible_deliver_prs`, `old_base_prs`), covering every quiet reason in priority order:
    1. Plan complete (`state: "complete"`),
    2. Dispatch paused (`state: "paused"`, `next_action_kind: "resume_dispatch"`),
    3. No execution host bound (`state: "quiet"`, `next_action_kind: "bind_host"`),
    4. Active workers running (`state: "active"` — still highlights Needs You / old-base PRs in `next_action` if present),
    5. Old-base PRs awaiting decision (`state: "quiet"`, `next_action_kind: "review_old_base_prs"`),
    6. Needs You holds — unset mode / preflight mismatch / escalated / human decision (`state: "quiet"`, `next_action_kind: "open_needs_you"`),
    7. Green PRs waiting to merge under `authority: build` (`state: "quiet"`, `next_action_kind: "promote_authority"`),
    8. `authority: explore` holding PR-producing builds (`state: "quiet"`, `next_action_kind: "promote_authority"`),
    9. Review cap reached (`state: "quiet"`, `next_action_kind: "inspect_issue"`),
    10. `operator` issues queued with no/busy Plan Operator (`state: "quiet"`, `next_action_kind: "assign_operator"`),
    11. Remaining work deferred in `Backlog` (`state: "quiet"`, `next_action_kind: "promote_backlog"`),
    12. Open PRs awaiting CI/review (`state: "quiet"`).
  - Attached as `quiet_summary` on `GET /api/plans/{id}` (`planDetail`) and surfaced in `grid plan show --json` / human output.

#### Frontend
- **Launch Preflight panel in `IssueInspector`**:
  - Displays resolved `repo` (name + host path), `base` (branch), `mode` (`fab|code|agent|operator|human|unset` + source), and `worktree init` (`WORKTREE_INIT_SCRIPT` + source `repo .envrc` / `host env` / `none`), plus status badges (`ok` / `warning` / `error`) and mismatch remediation banners (e.g. Fab-vs-non-Fab mismatch) with an on-demand **Re-check preflight** button.
- **Separate Launch Failure vs Retry Error blocks in `IssueInspector`**:
  - When `issue.launch_error` and/or `issue.retry_error` are present, render them in clearly separated labeled callouts (**Original launch failure** with phase/timestamp vs **Latest retry error** with retry mode/timestamp) so retrying never hides why the initial launch failed.
- **One-line *"Why the plan is quiet / Next action"* banner**:
  - Rendered as a compact single-line strip directly under the Plan Tab Toolbar inside `GridV2PlanTabView` (and in `PlanPage` / `MobilePlanView`), showing `why` and `next_action` with a clickable quick-action button wired to `next_action_kind` (Resume dispatch, Open authority modal, Open base/old-base issue, Select Needs You issue, Assign Plan Operator, etc.).

---

### 5. Specification, Skill & Memory Documentation

- Update `docs/specs/plan-to-plan/spec-plan-machine.md` with dedicated subsections documenting:
  - Direct `authority` control & `deliver` merge confirmation preview (keeping release authorization separate),
  - Forward-only `base_branch` editing, dispatch base snapshot, and old-base PR flagging,
  - Default worktree retention, dirty/untracked/unpushed protection, manual `Safe cleanup`, and Retry modes (`Resume` / `Fresh worktree` / `Safe cleanup`),
  - Launch preflight (`WORKTREE_INIT_SCRIPT` / Fab-vs-non-Fab mismatch check), original launch-vs-retry error separation, and the quiet-plan / next-action banner.
- Update `app/backend/cmd/grid/skill/plan.md` and `docs/site/skill/plan.md` (strictly **byte-identical**) with the new `policy --preview`, `worktree cleanup`, `retry --worktree-mode`, `preflight`, authority/base/worktree/preflight invariants, and CLI reference lines.
- Hydrate memory files on completion (see § Affected Memory).

### 6. Verification & PR Evidence

- **Backend tests (`just test-backend-race`)**:
  - `internal/planmachine`: policy preview (`deliver` immediate-merge eligibility, draft auto-ready, ineligible open PRs, release authorization note, `base_branch` forward-only impact), dispatch `DispatchedBase` snapshot & old-base PR flagging (never auto-merged or silently retargeted), `EvaluateLaunchPreflight` (`WORKTREE_INIT_SCRIPT` in `.envrc`, leaked host env, Fab-vs-non-Fab mismatch SHL-134), `ComputeQuietSummary` across all quiet/active/paused/complete states.
  - `internal/autopilot` & `internal/operator` & `internal/serverruntime`: `LaunchError` preserved across `RetryError`, `GridPlanSpawner` stripping leaked host-env `WORKTREE_INIT_SCRIPT` for non-Fab repos & preserving `WtCreateError` exit-7 kept worktrees, `RemoveRetryable` returning `Leftover` on `resume` vs clean removal on `fresh`.
  - `internal/prstatus`: `baseRefName` parsed in batched GraphQL query and stored on `PRStatus`.
  - `api`: `POST /api/plans/{id}/policy/preview`, `POST /api/plans/{id}/issues/{key}/worktree/cleanup` (`409 worktree_protected` on dirty/untracked/unpushed/live pane vs clean delete), `POST /api/plans/{id}/issues/{key}/retry` (`worktree_mode: resume|fresh`, `launch_error` + `retry_error` separation), `POST /api/plans/{id}/issues/{key}/preflight`, `GET /api/plans/{id}` (`quiet_summary`, `worktree`, `preflight`, `launch_error`, `retry_error`, `pr.base_ref_name`, `pr.base_mismatch`).
- **Frontend unit tests (`just test-frontend`)**:
  - `plan-authority-modal.test.tsx`, `plan-base-branch-modal.test.tsx`, updated `issue-inspector.test.tsx`, `grid-v2-tab-toolbar.test.tsx`, `grid-v2-plan-tab-view.test.tsx`, `plan-page.test.tsx`, `client.plans.test.ts`.
- **Playwright E2E tests (`just test-e2e`)**:
  - `app/frontend/tests/e2e/plan-policy-preflight.spec.ts` (with full Constitution § Test Intent Comments) exercising:
    1. Plan Tab Toolbar `auth:` control opening `deliver` confirmation preview with eligible green PRs & release-auth separation note, then confirming promotion,
    2. Plan Tab Toolbar `base:` forward-only editor previewing & flagging open PRs targeting the old base without silently retargeting/merging,
    3. Retained worktree display in `IssueInspector`, protected cleanup guard on dirty/unpushed worktree, clean **Safe cleanup**, and **Resume** vs **Fresh worktree** retry flows,
    4. Launch preflight mismatch check (`WORKTREE_INIT_SCRIPT` / Fab-vs-non-Fab), separate **Original launch failure** vs **Latest retry error** rendering, and the one-line *"Why the plan is quiet / Next action"* banner.
- **PR Evidence (`just demo`)**:
  - Web demo `app/frontend/tests/demo/plan-policy-preflight.demo.ts` (desktop + mobile Before/After recordings via `just demo plan-policy-preflight --before main`).
  - CLI demo `app/backend/tests/demo/plan-policy-preflight.demo` if CLI help/output surface changes.

## Affected Memory

- `grid/automation/plan-machine`: (modify) Document `POST /api/plans/{id}/policy/preview` (`deliver` merge preview & forward-only `base_branch` preview), dispatch `DispatchedBase` snapshot & `BlockerBaseBranchMismatch` old-base PR flagging, `EvaluateLaunchPreflight` (`WORKTREE_INIT_SCRIPT` / Fab-vs-non-Fab mismatch check, SHL-134), and server-derived `ComputeQuietSummary`.
- `grid/automation/autopilot`: (modify) Document default worktree retention, `RemoveRetryable` leftover preservation for `resume` vs clean `fresh` recreation, `GridPlanSpawner` `WORKTREE_INIT_SCRIPT` host-env sanitization and exit-7 `WtCreateError` kept-worktree parsing, and separate `Attempt.LaunchError` vs `Attempt.RetryError` fields.
- `grid/ui/plans`: (modify) Document Plan Tab Toolbar direct `authority` (`PlanAuthorityModal` with `deliver` merge preview) and forward-only `base_branch` (`PlanBaseBranchModal`) controls, Command Palette registrations, `IssueInspector` Worktree & Recovery (`Resume` / `Fresh worktree` / `Safe cleanup`), Launch Preflight + separated Launch/Retry error callouts, and the one-line quiet-plan / next-action banner.
- `grid/api-and-sockets`: (modify) Document new uniform-`POST` plan endpoints (`POST /api/plans/{id}/policy/preview`, `POST /api/plans/{id}/issues/{key}/worktree/cleanup`, `POST /api/plans/{id}/issues/{key}/preflight`), extended `POST /api/plans/{id}/issues/{key}/retry` (`worktree_mode`), and new `GET /api/plans/{id}` fields (`quiet_summary`, `worktree`, `preflight`, `launch_error`, `retry_error`, `pr.base_ref_name`, `pr.base_mismatch`).
- `grid/cli`: (modify) Document `grid plan policy --preview`, `grid plan retry --worktree-mode`, `grid plan worktree cleanup`, `grid plan preflight`, and updated `grid skill plan`.

## Impact

- **Backend Go (`app/backend/`)**:
  - `internal/prstatus/prstatus.go` (add `BaseRefName` to GraphQL query & `PRStatus`)
  - `internal/operator/schema.go` (add `DispatchedBase`, `LaunchError`, `RetryError`, `LaunchErrorPhase`, `AttemptError`)
  - `internal/autopilot/{queue,rm,spawn,rules,reconcile}.go` (preserve `Leftover` on `RemoveRetryable`, separate `LaunchError` vs `RetryError`, `DispatchedBase`)
  - `internal/serverruntime/plan_env.go` (strip leaked host-env `WORKTREE_INIT_SCRIPT` for non-Fab repos; parse `wt create --json` exit-7 kept-worktree receipts into `*riff.WtCreateError`)
  - `internal/planmachine/{policy_preview,preflight,quiet,worktree}.go` (new files) + `internal/planmachine/{tick,evidence,blocker,retarget,types}.go`
  - `api/{router,plans,plans_view,plans_sole_writer}.go` + `api/plans_policy_preflight.go` (new file)
  - `internal/gridclient/` + `cmd/grid/{plan_policy,plan_retry,plan_worktree,plan_preflight}.go`
  - `cmd/grid/skill/plan.md` & `docs/site/skill/plan.md` (byte-identical)
- **Frontend SPA (`app/frontend/src/`)**:
  - `api/client.ts` (new endpoints & response types)
  - `components/plan/{plan-authority-modal,plan-base-branch-modal,plan-quiet-banner}.tsx` (new components)
  - `components/plan/{issue-inspector,plan-page,mobile-plan-view,dag-canvas,plan-buckets}.tsx`
  - `components/grid/v2/{grid-v2-tab-toolbar,grid-v2-plan-tab-view,grid-v2-entry}.tsx`
  - `lib/palette/plan.ts`
- **Specs & Tests**:
  - `docs/specs/plan-to-plan/spec-plan-machine.md`
  - `app/frontend/tests/e2e/plan-policy-preflight.spec.ts`
  - `app/frontend/tests/demo/plan-policy-preflight.demo.ts`
  - `app/backend/tests/demo/plan-policy-preflight.demo`

## Open Questions

None — all requirements, invariants, error codes, and UI placements are fully specified by SHL-194, `docs/specs/plan-to-plan/spec-plan-machine.md`, `docs/specs/grid-pages/design-study.html`, and the Grid Constitution.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Use uniform HTTP `POST` for `POST /api/plans/{id}/policy/preview`, `POST /api/plans/{id}/issues/{key}/worktree/cleanup`, and `POST /api/plans/{id}/issues/{key}/preflight` | Mandated by Constitution IX (Uniform HTTP Verb: `GET` reads, `POST` for all mutations and parameterized previews; mirrors `POST /api/plans/{id}/retarget/preview`). | S:90 R:90 A:95 D:95 |
| 2 | Certain | Model all new closed sets (`RetryWorktreeMode`, `PreflightStatus`, `WorktreeInitSource`, `LaunchErrorPhase`, `QuietPlanState`, `QuietActionKind`) as typed Go enums with `Parse*` functions and `//exhaustive:enforce` switches | Mandated by `fab/project/code-quality.md` and `fab/project/code-review.md` (`just lint` exhaustiveguard rules). | S:85 R:90 A:95 D:95 |
| 3 | Certain | Reuse `planmachine.DefaultInspectWorktree` (`exec.CommandContext` + `RedactRepoCredentials`) and `wt delete --non-interactive` for retained worktree inspection and Safe cleanup | Mandated by Constitution I (Security First) and III (Wrap, Don't Reinvent); avoids duplicating git inspection logic introduced in SHL-191. | S:85 R:90 A:95 D:90 |
| 4 | Certain | Serve both `deliver` immediate-merge preview and forward-only `base_branch` old-base PR preview through one read-only `POST /api/plans/{id}/policy/preview` accepting `linear.PolicyPatch` | Matches the existing `POST /api/plans/{id}/policy` patch contract and lets both toolbar modals share one tested preview path. | S:80 R:80 A:85 D:80 |
| 5 | Certain | Fail closed with HTTP `409 worktree_protected` on both `Safe cleanup` and `Fresh worktree` retry whenever the retained worktree has uncommitted edits, untracked files, unpushed commits, or an active occupying pane | Directly enforces SHL-194's protection of uncommitted edits, untracked files, and unpushed commits with zero silent data loss or orphaned duplicate worktrees. | S:85 R:85 A:85 D:80 |
| 6 | Confident | Inspect `WORKTREE_INIT_SCRIPT` statically from target repo `.envrc` and inherited daemon `os.Environ()`; fail preflight when a non-Fab repo's own `.envrc` invokes `fab`, and strip leaked daemon-env `WORKTREE_INIT_SCRIPT` when spawning non-Fab repos while surfacing a preflight warning | Fixes both root causes of SHL-134 without ever executing untrusted `.envrc` shell code (Constitution I). | S:75 R:80 A:80 D:75 |
| 7 | Certain | Derive `quiet_summary` server-side in `internal/planmachine` on `GET /api/plans/{id}` and render it as a single-line banner under the Plan Tab Toolbar (`GridV2PlanTabView`, `PlanPage`, `MobilePlanView`) | Satisfies Constitution II (server-side derivation so CLI and UI stay 1:1) and matches `docs/specs/grid-pages/design-study.html` `.quiet-bar`. | S:80 R:85 A:85 D:80 |
| 8 | Certain | Add `baseRefName` to `prstatus`'s batched GraphQL query (`PRStatus.BaseRefName`) and `planPRView.base_ref_name`, falling back to `PRProbe.FindIssuePR` on explicit policy preview if needed | Keeps `GET /api/plans/{id}` O(1) in `gh` calls while immediately surfacing `base_mismatch` flags across DAG, List, Inspector, and policy previews. | S:75 R:80 A:85 D:80 |
| 9 | Certain | Register **Change Plan Authority…** and **Edit Plan Base Branch…** in the Command Palette (`Cmd+K`) alongside the Plan Tab Toolbar buttons | Mandated by Constitution V (Keyboard-First: every UI control must be registered in the command palette). | S:85 R:95 A:95 D:95 |
| 10 | Certain | Update `app/backend/cmd/grid/skill/plan.md` and `docs/site/skill/plan.md` byte-identically alongside `docs/specs/plan-to-plan/spec-plan-machine.md` | Explicitly required by SHL-194 ("Update the plan spec and grid skill plan") and preserves the byte-identical skill doc invariant verified in SHL-193. | S:90 R:95 A:95 D:95 |

10 assumptions (9 certain, 1 confident, 0 tentative, 0 unresolved).
