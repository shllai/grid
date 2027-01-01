# Intake: 5 Execution Modes, Operator Claim/Report CLI & Evidence-Gated Done

**Change**: 261231-gtgb-execution-modes-claim-report-done
**Created**: 2026-12-31

## Origin

> Issue Brief: **SHL-193** — 5 execution modes (`fab|code|agent|operator|human`), claim/report CLI & evidence-gated `Done`
> (Plan: Grid Pages `960a9fcf1722`, Authority: `deliver`, Merge mode: `merge-auto`, Base branch: `main`)
>
> Implement SHL-147's explicit 5-mode dispatch model and evidence-gated completion:
> - **Single-field execution mode (`fab | code | agent | operator | human`):** Remove any implicit fallback for unlabeled issues. Mode comes from an explicit issue choice or an intentionally configured plan default; otherwise show *"Choose execution mode"* and do not dispatch. Preserve explicit `human` choices.
> - **`operator` mode claim/report protocol:** Add `grid plan claim <KEY>` (accept attempt) and `grid plan report <KEY> --pass|--hold` (record evidence or missing checks) for the assigned Plan Operator Tab. Leave work queued when the Operator is busy/absent; takeover reconciles outstanding claims before retrying; neither Tab exit nor idle state counts as completion.
> - **Evidence-gated `Done`:** `gridd` checks evidence for the current attempt before writing `Done` (`fab`/`code` PR & merge rules; `agent` verified attempt result + finished work; `operator` `--pass` with evidence; `human` resolved by human). Failed or inconclusive checks keep dependents blocked.
> - **Completion test:** Go state-machine tests covering all 5 modes, unset-mode hold, `claim`/`report` pass/hold/takeover reconciliation, and evidence-gated `Done`.
> - **In this PR:** Update the plan spec (`docs/specs/plan-to-plan/spec-plan-machine.md`) and grid skill plan (`app/backend/cmd/grid/skill/plan.md` + `docs/site/skill/plan.md`) for explicit modes, claims, reports and completion evidence.

Direct upstream invariants this change builds on and MUST preserve:
- **SHL-167 (PR #20):** `operator.PaneResultCompleted` requires pane exit, explicit `stopped`/`exited`, or timestamped sustained `idle` (`>= operator.IdleFloor` = 3m, no active sibling); `Attempt.DoneAt` stays monotone while `planmachine.Tick` and `canAutoReadyDraftPR` let live pane activity override stale `apItem.Done`; stale missing-result alerts auto-reconcile only when the latest lifecycle comment matches `MissingResultCommentPrefix` with no canceled blocker and no upstream drift.
- **SHL-189 (PR #23):** Built-in Linear workflow states only (`EnsureTeamSchema` issues zero `workflowStateCreate` mutations); `Tick` never writes custom `Needs Input` (flags escalations/drift/fail-closed idempotently via comment); `In Review` derives from open GitHub PRs when absent; `related` links stay isolated from `blocks` / `unlock_count` / fail-closed checks.
- **SHL-192 (PR #41):** Role-based Plan Operator (`plan_bindings.operator_tab_id`, `tab_<12>`) via `POST /api/grid/plan-bindings/operator` with CAS `expected_rev` + `expected_operator_tab_id`, atomic takeover demoting prior Tab without killing it, `OperatorHandoffSummary` idle-only delivery, and `operator.ReconcileTabClose` reconciling interrupted worker attempts and released `Attempt.OperatorTabID` claims separately without ever setting `DoneAt`.

## Why

1. **Implicit unlabeled-issue fallback launches unintended AI workers.** In `internal/linear/frontier.go`, any non-backlog leaf issue without a `kind:` label has `iss.Actor == ""` (not `ActorHuman`) and `iss.Kind == ""` (not `KindBuild`), so it falls straight through into `BucketAIReady` and gets dispatched as an AI worker (`prompt.go` defaults unknown kinds to `research`). A human decision, gate, or draft task missing a label can be silently executed by an agent.
2. **Actor, artifact, and workflow are conflated across `kind:` and `mode:plain`.** Callers must reason over five `kind` values (`build`, `research`, `prototype`, `decision`, `gate`) plus `mode:plain` plus `hasFab` filesystem heuristics to know who executes an issue and what proves it done. SHL-147 replaces this with a single explicit execution mode (`fab | code | agent | operator | human`).
3. **`operator` mode has no task-level acceptance or reporting protocol.** SHL-192 wired `plan_bindings.operator_tab_id`, `Attempt.OperatorTabID`, and Tab-close release, but the assigned Plan Operator Tab has no `grid plan claim <KEY>` or `grid plan report <KEY> --pass|--hold` verb, `Tick` does not leave `operator` work queued when the Operator is absent/busy, and Plan Operator takeover does not yet reconcile outstanding operator claims before retrying.
4. **Completion evidence checks are scattered and lack a current-attempt gate across all 5 modes.** `agent` completion checks `iss.Result != nil` without verifying the `## Result` comment belongs to the current attempt (a stale comment from an earlier failed attempt can satisfy a retried attempt); `operator` has no claim + `--pass` evidence verification; and manual `Done` blocking needs to align with `execution_mode == human` across API, CLI, and Inspector.

## What Changes

### 1. Single-Field Execution Mode (`fab | code | agent | operator | human`) & Unset-Mode Hold

- **Closed-set type (`internal/linear/types.go`, `internal/linear/parse.go`)**:
  ```go
  type ExecutionMode string

  const (
      ExecutionModeFab      ExecutionMode = "fab"
      ExecutionModeCode     ExecutionMode = "code"
      ExecutionModeAgent    ExecutionMode = "agent"
      ExecutionModeOperator ExecutionMode = "operator"
      ExecutionModeHuman    ExecutionMode = "human"
  )

  type ExecutionModeSource string

  const (
      ExecutionModeSourceIssue       ExecutionModeSource = "issue"
      ExecutionModeSourcePlanDefault ExecutionModeSource = "plan_default"
      ExecutionModeSourceUnset       ExecutionModeSource = "unset"
  )
  ```
  Add `ParseExecutionMode(raw string) (ExecutionMode, error)` and `ParseExecutionModeSource(raw string) (ExecutionModeSource, error)`. Every `switch` over `ExecutionMode` that must not silently absorb a new mode carries `//exhaustive:enforce` with no `default` (per `fab/project/code-review.md`).

- **Policy plan default (`ProjectPolicy` & `PolicyPatch`)**:
  - Add `DefaultMode ExecutionMode` (`json:"default_mode,omitempty"`) to `linear.ProjectPolicy` and `DefaultMode *string` (`json:"default_mode,omitempty"`) to `linear.PolicyPatch`.
  - Parse `default_mode` in `ParseProjectPolicy` (validated via `ParseExecutionMode`; omitted or empty stays `""` — zero implicit default).
  - Support setting/clearing `default_mode` in `UpdateProjectPolicy`, `PolicyPatch.Validate()`, `POST /api/plans/{id}/policy`, and `grid plan policy <id> --default-mode <fab|code|agent|operator|human|"">`.

- **Issue label parsing & schema provisioning (`internal/linear/client.go`)**:
  - Add `ExecutionMode ExecutionMode` (`json:"execution_mode,omitempty"`) to `linear.Issue`.
  - Parse Linear grouped label `exec:<mode>` (canonical mutually-exclusive group) into `iss.ExecutionMode`. Also accept `mode:<value>` as `iss.ExecutionMode` when `ParseExecutionMode(value)` succeeds (while preserving `mode:<merge_mode>` values in `iss.Mode` for `cherry-pick-ladder | stacked-prs | merge-auto | integration-branch | plain`).
  - Extend `EnsureTeamSchema` to provision the `exec` label group (`fab`, `code`, `agent`, `operator`, `human`) alongside `kind` — still issuing zero `workflowStateCreate` mutations (SHL-189 invariant).

- **Deterministic mode resolution (`linear.ResolveExecutionMode(iss Issue, policy ProjectPolicy) (ExecutionMode, ExecutionModeSource)`)**:
  1. If `iss.ExecutionMode != ""` (parsed from explicit `exec:<mode>` or `mode:<exec_mode>`): return `(iss.ExecutionMode, ExecutionModeSourceIssue)`. **Explicit `human` is ALWAYS preserved**, even when `policy.DefaultMode` is configured.
  2. Legacy `kind:` explicit compatibility mapping (only when `iss.Kind != ""`):
     - `kind:decision` or `kind:gate` → `(ExecutionModeHuman, ExecutionModeSourceIssue)` (preserves explicit human choice).
     - `kind:build` → if `iss.Mode == MergeModePlain` then `(ExecutionModeCode, ExecutionModeSourceIssue)` else `(ExecutionModeFab, ExecutionModeSourceIssue)`.
     - `kind:research` or `kind:prototype` → `(ExecutionModeAgent, ExecutionModeSourceIssue)`.
  3. If the issue has NO explicit mode and NO `kind:` label:
     - If `policy.DefaultMode != ""` (valid intentionally configured plan default): return `(policy.DefaultMode, ExecutionModeSourcePlanDefault)`.
     - Otherwise: return `("", ExecutionModeSourceUnset)`. **Zero implicit fallback to AI work.**

- **Frontier classification & unset-mode hold (`internal/linear/frontier.go`, `internal/planmachine/blocker.go`)**:
  - Add `EffectiveMode ExecutionMode` and `ModeSource ExecutionModeSource` on `ClassifiedIssue` (or resolved via helper and surfaced on `planIssueView` / `BlockerCard`).
  - For an unblocked non-backlog, non-terminal, non-container leaf in `Ready`/`Todo`:
    - `""` (unset): classify into `BucketHITLActionable` (`HumanFrontier`) with `Reason: "Choose execution mode"`, `Explanation: {Why: "Choose execution mode", NextToRun: "choose an execution mode (fab, code, agent, operator, human) before dispatching"}`. In `blocker.go`, add `BlockerChooseExecutionMode BlockerType = "choose_execution_mode"` (and `BlockerOperatorHold BlockerType = "operator_hold"`). **Never dispatched.**
    - `ExecutionModeHuman`: classify into `BucketHITLActionable` (`HumanFrontier`). Never auto-dispatched.
    - `ExecutionModeFab` / `ExecutionModeCode`: PR-producing modes. Respect `authority: explore` hold (`BlockerScopeException`), `review_cap` (`capacity.go`), `base_branch`, same-repo stacking (`blockerSatisfied` / `allSameRepoBuildStackable`), and `IsEffectivelyInReview` (derived open PR).
    - `ExecutionModeAgent`: non-PR AI mode (`BucketAIReady`), allowed under `authority: explore`, not subject to `review_cap`.
    - `ExecutionModeOperator`: assigned-Operator mode. When unblocked in `Ready`, classify into `BucketAIReady` (or queued with operator explanation) — `Tick` NEVER spawns a worktree/worker Tab for `operator` mode! When the Plan Operator is absent or busy, `Tick` leaves it queued in `Ready` with a clear explanation (`Why: "queued for Plan Operator (...)"`, `NextToRun: "Plan Operator accepts with grid plan claim <KEY>"`) without escalating or dispatching.

- **Dispatch behavior per mode (`internal/planmachine/tick.go`, `internal/planmachine/prompt.go`, `internal/planmachine/capacity.go`)**:
  - `fab`: `Runner: RunnerFab`, `Plain: false`, `Deliverable: DeliverablePR`, `ExecutionMode: "fab"`, full Fab pipeline prompt. If `env.HasFab != nil && !env.HasFab(repoPath)`, fail-closed with an actionable escalation (missing `fab/` in repo — initialize fab or switch mode to `code`) rather than silently switching modes. (When `env.HasFab == nil`, keep `RunnerFab` for test compatibility.)
  - `code`: `Runner: RunnerPlain`, `Plain: true`, `Deliverable: DeliverablePR`, `ExecutionMode: "code"`, direct coding PR prompt (same PR, base-branch, and merge-mode rules as `fab`, without `/fab-new` stages).
  - `agent`: `Runner: RunnerPlain`, `Plain: true`, `Deliverable: DeliverableResult`, `ExecutionMode: "agent"`, non-PR investigation/artifact prompt instructing `grid plan result <KEY> -` and clean exit.
  - `operator`: NEVER spawns an Autopilot worker Tab. `Tick` checks operator binding/availability (`env.PlanOperator`), leaves ready work queued when Operator is absent or busy, and reconciles active claims / `--pass` / `--hold` / takeover releases (see § 2).
  - `human` / unset (`""`): NEVER dispatched by `Tick`.

### 2. `operator` Mode Claim / Report Protocol & Takeover Reconciliation

- **Durable attempt fields (`internal/operator/schema.go`, `internal/autopilot/enginefile.go`)**:
  Extend `operator.Attempt` (additive YAML/JSON fields — backwards-compatible with existing `state.yaml` v2) and `autopilot.QueueSnapshotItem`:
  ```go
  type OperatorReportStatus string

  const (
      OperatorReportPass OperatorReportStatus = "pass"
      OperatorReportHold OperatorReportStatus = "hold"
  )
  ```
  Add `ParseOperatorReportStatus(raw string) (OperatorReportStatus, error)`.
  Fields on `operator.Attempt`:
  - `ExecutionMode string` (`yaml:"execution_mode,omitempty" json:"execution_mode,omitempty"`)
  - `AttemptSeq int` (`yaml:"attempt_seq,omitempty" json:"attempt_seq,omitempty"`) — monotonically incremented on each claim/dispatch so prior-attempt reports/results cannot satisfy a later attempt.
  - `DispatchedAt string` (`yaml:"dispatched_at,omitempty" json:"dispatched_at,omitempty"`) — RFC3339 timestamp when current attempt was dispatched/claimed.
  - `OperatorTabID string` (already exists from SHL-192)
  - `ClaimedAt string` (`yaml:"claimed_at,omitempty" json:"claimed_at,omitempty"`)
  - `ClaimReleasedAt string` (`yaml:"claim_released_at,omitempty" json:"claim_released_at,omitempty"`)
  - `ClaimReleasedReason string` (`yaml:"claim_released_reason,omitempty" json:"claim_released_reason,omitempty"`)
  - `ReportStatus OperatorReportStatus` (`yaml:"report_status,omitempty" json:"report_status,omitempty"`)
  - `ReportEvidence string` (`yaml:"report_evidence,omitempty" json:"report_evidence,omitempty"`)
  - `ReportMissingChecks []string` (`yaml:"report_missing_checks,omitempty" json:"report_missing_checks,omitempty"`)
  - `ReportedAt string` (`yaml:"reported_at,omitempty" json:"reported_at,omitempty"`)
  - `ReportAttemptSeq int` (`yaml:"report_attempt_seq,omitempty" json:"report_attempt_seq,omitempty"`)

- **Claim operation (`internal/planmachine/operator_mode.go`, `POST /api/plans/{id}/issues/{key}/claim`, `grid plan claim <KEY>`)**:
  - CLI signature: `grid plan claim <KEY> [--project <id>] [--tab <tab_id>] [--account <org>] [--op-id <op_id>] [--json]`
  - Resolves `<tab_id>` from `--tab` (or `GRID_TAB_ID` env if set, else the bound Plan Operator Tab when unambiguous).
  - Preconditions enforced server-side inside `gridd`:
    1. Issue exists in plan and resolves to effective execution mode `operator` (rejects other modes / unset with `400`).
    2. Plan has an assigned Plan Operator Tab (`plan_bindings.operator_tab_id != ""`; otherwise `409 operator_unassigned`). If caller specifies a `tab_id`, it MUST equal the assigned `plan_bindings.operator_tab_id` (otherwise `403`/`409` — non-operator or demoted Tab cannot claim).
    3. Issue is not terminal (`Done`/`Canceled`/`Duplicate`) and has zero unmet or canceled blockers (`409` if blocked).
    4. Owner-host fencing honored (`owner_host` mismatch rejected).
    5. If an existing attempt for this issue has a **released/stale claim** (e.g. from Plan Operator takeover or prior Operator Tab close), claim reconciles it cleanly: increments `AttemptSeq`, binds the new `OperatorTabID`, clears stale `ClaimReleasedAt`/`ClaimReleasedReason`/`Report*`, stamps `ClaimedAt`/`DispatchedAt`, captures fresh `UpstreamResults`, and keeps `DoneAt == nil`.
    6. If the same `OperatorTabID` already holds the active claim on this issue, return idempotent replay (or `op_id` receipt). If a different live Operator Tab holds an unreleased claim, reject with `409 claim_conflict`.
  - Write order (Constitution II — durable before acknowledged):
    1. Persist claimed attempt in `operator/state.yaml` via `operator.Mutate`.
    2. Move Linear issue to `In Progress` (and post concise claim comment `Claimed by Plan Operator (<tab_id>, attempt #<seq>)` if not already `In Progress`).
    3. Invalidate plan cache, emit `event: plans`, return structured JSON receipt `{issue, plan_key, operator_tab_id, attempt_seq, claimed_at, state}`.

- **Report operation (`internal/planmachine/operator_mode.go`, `POST /api/plans/{id}/issues/{key}/report`, `grid plan report <KEY> --pass|--hold`)**:
  - CLI signature: `grid plan report <KEY> (--pass | --hold) [evidence-or-reason] [--evidence <text>] [--missing <check>...] [--project <id>] [--tab <tab_id>] [--account <org>] [--op-id <op_id>] [--json]`
  - Exactly one of `--pass` or `--hold` is required (usage error exit 2 if neither or both).
  - Preconditions enforced server-side inside `gridd`:
    1. Effective execution mode is `operator`.
    2. Attempt exists, is not done, has an active (unreleased) `OperatorTabID` matching the plan's currently assigned `plan_bindings.operator_tab_id` (and matching caller `--tab` if supplied). A report from a demoted/prior Operator Tab, an unclaimed issue, or a released claim is rejected fail-closed (`409`).
  - **`--pass` path**:
    1. Requires non-empty evidence text (positional arg or `--evidence`). Reject empty `--pass` with `400`.
    2. Write order (evidence before workflow state):
       - Post canonical `## Result` comment to Linear with the evidence (including attempt marker/seq so `Tick` can reconcile an interrupted state write).
       - Record `ReportStatus: pass`, `ReportEvidence`, `ReportedAt`, `ReportAttemptSeq: AttemptSeq` in `operator/state.yaml`.
       - Run `VerifyCompletionEvidence` (checks active claim, matching `AttemptSeq`, non-empty evidence, no canceled blocker, no upstream drift).
       - If verification passes: write Linear `Done`, set `Attempt.DoneAt`, return `{issue, status: "pass", state: "Done", attempt_seq, verified: true}`.
       - If verification fails (e.g., upstream drift or canceled blocker discovered): do NOT write `Done`, keep `DoneAt == nil`, flag alert if appropriate, keep dependents blocked, return failure/inconclusive verdict.
  - **`--hold` path**:
    1. Requires non-empty reason or at least one `--missing <check>`. Reject empty `--hold` with `400`.
    2. Persist `ReportStatus: hold`, `ReportMissingChecks`, `ReportEvidence` (reason), `ReportedAt`, `ReportAttemptSeq: AttemptSeq` in `operator/state.yaml` (**NEVER** sets `DoneAt`).
    3. Post idempotent Plan Machine hold alert comment (`OperatorHoldCommentPrefix = "Escalated by Plan Machine (operator hold):"` — recognized by `linear.ActiveAlert` as `AlertOperatorHold` or `AlertEscalated` so `Needs You` / `BlockerOperatorHold` surfaces immediately with the named missing checks).
    4. Leave Linear state non-`Done` so all dependents remain blocked. Return `{issue, status: "hold", state, missing_checks, attempt_seq}`.

- **Takeover & Tab-close claim reconciliation (`internal/operator/reconcile_tab_close.go` / `reconcile_takeover.go`, `api/plan_bindings_v2.go`, `internal/planmachine/tick.go`)**:
  - Add `operator.ReconcileOperatorTakeover(statePath string, planKey PlanKey, previousTabID, newTabID string, now func() time.Time) (OperatorTakeoverReconcileResult, error)`:
    - Releases active non-done operator-mode claims (`a.PlanKey == planKey && a.OperatorTabID == previousTabID && !a.IsDone()`) by clearing `a.OperatorTabID = ""`, stamping `a.ClaimReleasedAt` and `a.ClaimReleasedReason = "takeover"`, appending an audit note, preserving `a.AttemptSeq` (so late reports from the demoted Tab fail closed), and NEVER setting `a.DoneAt`.
  - Wire `ReconcileOperatorTakeover` into `POST /api/grid/plan-bindings/operator` (`api/plan_bindings_v2.go` / `api/operator_handoff.go`) whenever `resp.PreviousOperatorTabID != ""` and `resp.PreviousOperatorTabID != req.OperatorTabID` (both takeover to a new Tab and `--clear`), BEFORE building/delivering `OperatorHandoffSummary` (and update `ReconcileTabClose` to also stamp `ClaimReleasedAt` / `ClaimReleasedReason = "tab_closed"` when releasing `a.OperatorTabID`).
  - In `planmachine.Tick` for `operator`-mode issues:
    - Neither Operator Tab exit nor idle state EVER counts as completion (NEVER calls `PaneResultCompleted` or marks `Done` on idle/exit).
    - If an `In Progress` `operator`-mode issue has a **verified `--pass` report** matching the current attempt (crash recovery when evidence was recorded before Linear `Done` write finished) and passes `VerifyCompletionEvidence`: transition to `Done`.
    - If an `In Progress` `operator`-mode issue has a **released claim** (from takeover or Tab close) with no `--pass` and no active `--hold`/alert: reconcile cleanly back to `Ready` (with a concise note/action `ActionReconcileOperatorClaim`) so the newly assigned Plan Operator can reclaim via `grid plan claim <KEY>` without spawning a worker Tab and without marking `Done`.
    - If a `Ready` `operator`-mode issue has an absent or busy Plan Operator Tab: leave queued in `Ready` (record in `TickResult` / explanation, never escalate, never spawn a worker).

### 3. Evidence-Gated `Done` Verification Across All 5 Modes

- **Central verifier (`internal/planmachine/evidence.go`)**:
  ```go
  type EvidenceContext struct {
      PlanKey     operator.PlanKey
      Policy      linear.ProjectPolicy
      Attempt     *autopilot.QueueSnapshotItem
      PR          *PRInfo
      PRKnown     bool
      Panes       map[string]operator.PaneInfo
      PanesKnown  bool
      HasLivePanes bool
      OperatorTabID string // currently assigned Plan Operator Tab
      HumanResolved bool
      Now         time.Time
  }

  type EvidenceVerdict struct {
      OK     bool
      Reason string
  }

  func VerifyCompletionEvidence(g *linear.PlanGraph, iss linear.Issue, mode linear.ExecutionMode, ectx EvidenceContext) EvidenceVerdict
  ```
  Enforced with `//exhaustive:enforce` switch on `linear.ExecutionMode`:
  - **`fab` / `code`**:
    - Reject if canceled blocker exists (unless PR already immutably merged on GitHub).
    - Require verified current-attempt PR evidence: either `PR.State == PRMerged` OR auto-merge succeeded under `deliver` + eligible `merge_mode` (`merge-auto` or `integration-branch` with matching `base_branch`) + green checks + `canAutoReadyDraftPR` when draft + no upstream drift.
    - Closed unmerged PR, missing PR, wrong base branch, red checks, or inconclusive probe → `OK: false` (dependents stay blocked).
  - **`agent`**:
    - Require zero canceled blockers and zero upstream drift.
    - Require `iss.Result != nil` **belonging to the current attempt**: when the current attempt records `DispatchedAt` (or `AddedAt`), require `iss.Result.UpdatedAt` to be at or after the attempt's start timestamp (rejects stale `## Result` left over from a prior failed/retried attempt!).
    - Require finished worker (`workerFinishedWithResult` honoring SHL-167's `operator.IdleFloor` / no active sibling; never a single transient idle observation when pane is active or unreadable).
  - **`operator`**:
    - Require zero canceled blockers and zero upstream drift.
    - Require an active (unreleased) current-attempt claim (`Attempt != nil`, `Attempt.OperatorTabID != ""`, matches `ectx.OperatorTabID`, `Attempt.ClaimReleasedAt == ""`) AND an explicit `--pass` report matching the same attempt (`Attempt.ReportStatus == operator.OperatorReportPass`, `Attempt.ReportAttemptSeq == Attempt.AttemptSeq`, non-empty `Attempt.ReportEvidence`).
    - Tab exit, idle state, arbitrary comment, `--hold` report, released claim, or a prior attempt's `--pass` (`ReportAttemptSeq != AttemptSeq`) → `OK: false` (dependents stay blocked).
  - **`human`**:
    - Passes ONLY when `ectx.HumanResolved == true` (explicit human resolution via `RecordAnswer` / human `Done`). `Tick` never passes `HumanResolved: true`.
  - **unset (`""`)**:
    - Always `OK: false` (`"execution mode is unset — Choose execution mode"`).

- **Manual `Done` blocking (`api/plans.go`, `internal/planmachine/answer.go`, `cmd/grid/plan.go`)**:
  - `POST /api/plans/{id}/issues/{key}/state` (`handlePlanState`): allow manual `Done` ONLY when `iss` resolves to `ExecutionModeHuman` (or direct callers to `/answer` for decisions/gates); for `fab`, `code`, `agent`, `operator`, and unset mode, refuse `Done` with HTTP `400`/`409` explaining that `gridd` requires verified current-attempt evidence for that mode.
  - `planmachine.RecordAnswer` / `checkAnswerable`: allow any issue whose resolved effective mode is `ExecutionModeHuman` (both `exec:human` and legacy `kind:decision`/`kind:gate`), and reject all non-`human` modes.
  - `grid plan issue state <KEY> Done`: enforces the same non-human `Done` block through the daemon (and in any direct-Linear fallback path).
  - Also add `POST /api/plans/{id}/issues/{key}/mode` + `grid plan issue mode <KEY> <fab|code|agent|operator|human>` (or `--mode` on `grid plan issue create` / `grid plan propose`) so users/CLIs can explicitly set or update an issue's execution mode cleanly via `exec:<mode>` label!

### 4. API Views, CLI Surface & Frontend Type Sync

- **`GET /api/plans/{id}` (`api/plans_view.go`, `internal/gridclient/plan.go`)**:
  - Add additive fields to `planIssueView` and `gridclient.PlanIssueView`:
    - `ExecutionMode linear.ExecutionMode` (`json:"execution_mode,omitempty"`)
    - `ExecutionModeSource linear.ExecutionModeSource` (`json:"execution_mode_source,omitempty"`)
    - `OperatorClaim *planOperatorClaimView` (`json:"operator_claim,omitempty"` — `{operator_tab_id, attempt_seq, claimed_at, released_at, released_reason, report_status, report_evidence, missing_checks, reported_at}`)
- **CLI (`cmd/grid/plan.go`, `cmd/grid/plan_claim_report.go`, `cmd/grid/plan_policy.go`, `cmd/grid/plan_propose.go`)**:
  - New verbs:
    - `grid plan claim <KEY> [--project <id>] [--tab <tab_id>] [--account <org>] [--op-id <op_id>] [--json]`
    - `grid plan report <KEY> (--pass | --hold) [text] [--evidence <text>] [--missing <check>...] [--project <id>] [--tab <tab_id>] [--account <org>] [--op-id <op_id>] [--json]`
    - `grid plan issue mode <KEY> <fab|code|agent|operator|human> [--project <id>] [--account <org>] [--json]`
  - Update `grid plan policy` with `--default-mode <fab|code|agent|operator|human|"">`.
  - Update `grid plan issue create` and `grid plan propose` with `--mode <fab|code|agent|operator|human>` (attaching `exec:<mode>` label).
  - Update `grid plan show`, `grid plan frontier`, and `grid plan issue show` human output to display effective execution mode (or `"Choose execution mode"` when unset) and active operator claim/report status when present.
  - Add CLI demo at `app/backend/tests/demo/plan-execution-modes.demo` for Before/After transcript verification (Constitution § PR Evidence).
- **Frontend type sync (`app/frontend/src/api/client.ts`, `app/frontend/src/components/plan-clear-queue/card-view.tsx`, `app/frontend/src/components/plan/issue-inspector.tsx`)**:
  - Add `"choose_execution_mode"` and `"operator_hold"` to `BlockerType` and `TYPE_LABELS`.
  - Add optional `execution_mode`, `execution_mode_source`, `operator_claim` fields to `PlanIssue` and `default_mode` to `PlanPolicy`.
  - In `issue-inspector.tsx`, display the single effective execution mode badge (or `"Choose execution mode"` warning pill when unset), allow `human`-mode issues (`execution_mode === "human"`) to resolve via the answer composer, and ensure non-`human` modes never expose a manual `Done` button.

### 5. Spec & Skill Documentation (Required in This PR)

- Update **`docs/specs/plan-to-plan/spec-plan-machine.md`** to document exact 5-mode resolution precedence (`exec:<mode>` / legacy `kind:` → `## Policy default_mode` → unset `"Choose execution mode"`), explicit `human` preservation, `grid plan claim <KEY>` and `grid plan report <KEY> --pass|--hold` CLI/API contracts, Plan Operator busy/absent queuing, takeover claim reconciliation, and `gridd`'s current-attempt `VerifyCompletionEvidence` gate across all 5 modes.
- Update **`app/backend/cmd/grid/skill/plan.md`** and **`docs/site/skill/plan.md`** (keeping both files **byte-identical**, verified by `diff -q`) with the 5 execution modes table, `default_mode` policy key, `grid plan claim`, `grid plan report --pass|--hold`, `grid plan issue mode`, unset-mode hold, and evidence-gated `Done` rules.

### 6. Completion Tests (Go State-Machine & Integration Suite)

- Comprehensive Go `-race` tests covering:
  - All 5 modes (`fab`, `code`, `agent`, `operator`, `human`) across frontier classification, capacity holds, dispatch (`Runner`/`Plain`/`Deliverable`/prompt), and completion.
  - Unlabeled / unset-mode hold: never falls back implicitly to AI work, surfaces `"Choose execution mode"` in `HumanFrontier` / `ClearQueue`, does not dispatch; intentionally configured `default_mode` applies to unlabeled issues while **preserving explicit `human` choices**.
  - `operator` mode lifecycle: queued when Operator absent or busy (no worker spawn, no escalation); `grid plan claim <KEY>` accepts attempt and moves to `In Progress`; Tab exit or idle state does NOT mark `Done`; `grid plan report <KEY> --pass` with evidence passes verification and marks `Done`; empty `--pass` fails closed; `grid plan report <KEY> --hold` records missing checks, surfaces `Needs You`, and keeps dependents blocked; Plan Operator takeover reconciles outstanding claims before retrying, rejects stale reports from the demoted Tab, and allows the new Operator to claim and pass.
  - Evidence-gated `Done`: `VerifyCompletionEvidence` unit matrix + `Tick` + `api` + `cmd/grid` tests verifying stale prior-attempt `## Result` rejection for `agent`, SHL-167 transient-idle protection, PR/base-branch/merge-mode verification for `fab`/`code`, prior-attempt `--pass` rejection for `operator`, and manual `Done` refusal for all non-`human` modes while keeping dependents blocked on failed/inconclusive checks.

## Affected Memory

- `grid/automation/plan-machine`: (modify) Document single-field 5-mode execution resolution (`fab|code|agent|operator|human`), unset-mode `"Choose execution mode"` hold, `default_mode` policy key, `operator` mode queuing/claim/report lifecycle, and central `VerifyCompletionEvidence` gate across all 5 modes.
- `grid/automation/operator`: (modify) Document `Attempt` execution-mode, `AttemptSeq`, claim/report fields, `ReconcileOperatorTakeover`, and Tab-close vs takeover claim release invariants.
- `grid/cli`: (modify) Document `grid plan claim`, `grid plan report --pass|--hold`, `grid plan issue mode`, and `grid plan policy --default-mode`.
- `grid/api-and-sockets`: (modify) Document `POST /api/plans/{id}/issues/{key}/{claim,report,mode}`, takeover claim reconciliation on `POST /api/grid/plan-bindings/operator`, and evidence-gated `Done` on `POST /api/plans/{id}/issues/{key}/state`.

## Impact

- **Backend (`app/backend/`)**:
  - `internal/linear/`: `types.go`, `parse.go`, `frontier.go`, `client.go`, `router.go` + tests
  - `internal/operator/`: `schema.go`, `reconcile_tab_close.go`, new `reconcile_takeover.go` + tests
  - `internal/autopilot/`: `enginefile.go`, `queue.go` (propagate `ExecutionMode`, `AttemptSeq`, `DispatchedAt`, operator claim/report fields on `QueueSnapshotItem`) + tests
  - `internal/planmachine/`: `types.go`, `tick.go`, `prompt.go`, `capacity.go`, `blocker.go`, `answer.go`, new `evidence.go`, new `operator_mode.go` + comprehensive state-machine tests
  - `internal/serverruntime/`: `plan_env.go` (wire Plan Operator binding/busy snapshot into `planmachine.Env`)
  - `internal/gridclient/`: `plan.go` (claim, report, mode client methods & additive view fields)
  - `api/`: `router.go`, `plans.go`, `plans_view.go`, `plans_sole_writer.go`, `plan_bindings_v2.go`, `operator_handoff.go`, new `plans_operator_mode.go` + tests
  - `cmd/grid/`: `plan.go`, `plan_policy.go`, `plan_propose.go`, new `plan_claim_report.go`, `skill/plan.md` + tests
  - `app/backend/tests/demo/plan-execution-modes.demo`
- **Frontend (`app/frontend/src/`)**:
  - `api/client.ts`, `components/plan-clear-queue/card-view.tsx`, `components/plan/issue-inspector.tsx` + Vitest tests (and Playwright demo if UI output changes)
- **Docs**:
  - `docs/specs/plan-to-plan/spec-plan-machine.md`
  - `docs/site/skill/plan.md` (byte-identical mirror of `app/backend/cmd/grid/skill/plan.md`)

## Open Questions

None — SHL-193, `docs/specs/plan-to-plan/spec-plan-machine.md`, and upstream PRs #20/#23/#41 specify the 5 modes, unset-mode hold, claim/report protocol, takeover reconciliation, and evidence-gated `Done` contract directly.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Parse explicit execution mode from Linear `exec:<mode>` (provisioned by `EnsureTeamSchema`) or `mode:<exec_mode>`, keep legacy `kind:` compatibility mapping when explicitly labeled, fall back only to intentionally configured `## Policy default_mode`, preserve explicit `human`, and hold unlabeled issues with `"Choose execution mode"` | Directly satisfies SHL-193 ("Remove any implicit fallback for unlabeled issues... Preserve explicit human choices") while keeping existing `kind:`-labeled plans and tests compatible without breaking schema conventions | S:85 R:80 A:85 D:80 |
| 2 | Certain | Persist operator claim and report evidence (`ExecutionMode`, `AttemptSeq`, `OperatorTabID`, `ClaimedAt`, `ClaimReleasedAt/Reason`, `ReportStatus`, `ReportEvidence`, `ReportMissingChecks`, `ReportedAt`, `ReportAttemptSeq`) on `operator.Attempt` in `operator/state.yaml`, exposed via `POST /api/plans/{id}/issues/{key}/{claim,report}` | Follows Constitution II (durable before acknowledged, no extra database), Constitution IX (all mutating APIs use `POST`), and SHL-192's existing `Attempt.OperatorTabID` field | S:90 R:80 A:90 D:85 |
| 3 | Certain | Reconcile outstanding operator claims during Plan Operator takeover (`POST /api/grid/plan-bindings/operator`) via `operator.ReconcileOperatorTakeover` (sibling to `ReconcileTabClose`), preserving `AttemptSeq` to reject stale demoted-Tab reports, and reconcile released claims on next `grid plan claim` or `Tick` back to reclaimable `Ready` without marking `Done` | Satisfies SHL-193 ("takeover reconciles outstanding claims before retrying; neither Tab exit nor idle state counts as completion") and aligns directly with SHL-192's `ReconcileTabClose` pattern | S:85 R:85 A:85 D:80 |
| 4 | Certain | Gate `agent` mode completion on current-attempt `## Result` (`Result.UpdatedAt >= attempt start` when recorded) plus SHL-167's finished-work guard (`IdleFloor` / exited / stopped, no active sibling), zero canceled blockers, and zero upstream drift | Directly implements SHL-193 ("`agent` verified attempt result + finished work") while preserving all SHL-167 transient-idle invariants | S:85 R:85 A:85 D:80 |
| 5 | Certain | Enforce manual `Done` blocking for all non-`human` modes (`fab`, `code`, `agent`, `operator`, unset) in `POST /api/plans/{id}/issues/{key}/state` and `grid plan issue state`, while allowing `RecordAnswer` and human resolution for any issue whose effective mode is `human` | Directly implements `spec-plan-machine.md` ("Block manual Done in the Inspector for non-human modes") and SHL-193 (`human` resolved by human) | S:85 R:80 A:85 D:75 |
| 6 | Certain | Leave unblocked `Ready` `operator`-mode work queued in `Ready` (never spawning a worker Tab, never escalating) when no Plan Operator Tab is assigned or the assigned Plan Operator Tab is busy | Directly implements SHL-193 ("Leave work queued when the Operator is busy/absent") and `spec-plan-machine.md` | S:80 R:85 A:80 D:75 |
| 7 | Confident | Synchronize frontend TypeScript types (`BlockerType`, `PlanIssue`, `TYPE_LABELS`) and surface the single effective execution mode / `"Choose execution mode"` badge and `human`-mode answer eligibility in `issue-inspector.tsx`, keeping the primary implementation and test focus on the Go state machine, API, CLI, plan spec, and skill plan | Keeps frontend type-safe and aligned with `GET /api/plans/{id}` wire additions without expanding SHL-193 into an unrelated UI redesign; verified with Vitest/Playwright if Inspector DOM changes | S:70 R:85 A:75 D:65 |

7 assumptions (6 certain, 1 confident, 0 tentative, 0 unresolved).
