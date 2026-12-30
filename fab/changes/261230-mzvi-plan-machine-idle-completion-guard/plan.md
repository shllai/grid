# Plan: Plan Machine Idle Completion Guard & Stale Missing-Result Recovery

**Change**: 261230-mzvi-plan-machine-idle-completion-guard
**Intake**: `intake.md`

## Requirements

### Operator & Runtime: Pane Snapshot Metadata

#### R1: Export sustained-idle floor and propagate pane epoch and window/tab identity
`internal/operator` MUST export `IdleFloor` (`3 * time.Minute`, matching `operator.Check`'s existing `idleFloor`) and `operator.PaneInfo` SHALL carry `WindowID string` and `AgentStateEpoch int64`. `operator.SnapshotPanes` (tmux) MUST populate `WindowID` from `paneRow.WindowID` and `AgentStateEpoch` from `paneRow.AgentEpoch`, and `serverruntime.GridSnapshotPanes` (Grid) MUST populate `WindowID` from `WorkspacePane.TabID` and `AgentStateEpoch` from `WorkspacePane.StateAt`.

- **GIVEN** a live tmux pane or Grid terminal surface with a recorded agent state timestamp and window/tab ID
- **WHEN** `operator.SnapshotPanes` or `serverruntime.GridSnapshotPanes` runs
- **THEN** the returned `operator.PaneInfo` carries that pane's `WindowID` and `AgentStateEpoch`

### Autopilot: Result-Deliverable Completion

#### R2: Distinguish transient idle from terminal attempt completion in `resultDeliverableDone`
For an attempt with `EffectiveDeliverable() == DeliverableResult`, `autopilot`'s `facts.resultDeliverableDone(pane)` MUST return `false` when `panesKnown` is `false`. When `panesKnown` is `true`, it MUST return `true` immediately when the pane is absent (`!ok`) or its normalized `AgentState` is `"stopped"` or `"exited"`. When `AgentState` is `"idle"`, it MUST return `true` if and only if `AgentStateEpoch > 0`, `now.Sub(time.Unix(AgentStateEpoch, 0)) >= operator.IdleFloor` (using `Env.Now` via `facts.now()`), and no sibling pane in the same non-empty `WindowID` has normalized `AgentState` in `{"active", "working"}`. All other live states (`active`, `working`, `waiting`, `""` unknown) MUST return `false`. Once written, `Attempt.DoneAt` SHALL remain monotone.

- **GIVEN** a spawned `deliverable: "result"` attempt whose live pane transitions `active` → `idle` (for less than `operator.IdleFloor`, or with `AgentStateEpoch == 0`, or alongside an active sibling pane) → `active`
- **WHEN** `autopilot.Step` observes each state
- **THEN** `Attempt.DoneAt` remains `nil`, no `ActDone` action fires, and no respawn or escalation occurs
- **AND** when the pane later exits, reports `"stopped"`/`"exited"`, or remains `"idle"` continuously for at least `operator.IdleFloor` with no active sibling, `autopilot.Step` records `Attempt.DoneAt`

### Plan Machine: Live-Activity Guard & Missing-Result Escalation

#### R3: Guard `Tick` against stale `done_at` and transient idle on live workers
`planmachine` MUST export `MissingResultCommentPrefix` (`"Escalated by Plan Machine: worker finished without posting a ## Result comment."`) and expose an optional `Now func() time.Time` clock seam on `planmachine.Env`. When reconciling an `In Progress` AI `research` or `prototype` issue:
1. When `iss.Result != nil`, `Tick` SHALL mark the issue `Done` once the worker is not actively running (`workerFinishedWithResult`: no attempt or empty pane, or when `LivePanes` is wired and `panesKnown`, the pane is gone or in `{"idle", "stopped", "exited"}` with no active sibling pane — never overriding a live active/waiting/unknown pane or active sibling with a stale `apItem.Done`, and never delaying 3 minutes once `## Result` is already posted).
2. When `iss.Result == nil`, `Tick` SHALL escalate to `Needs Input` with `MissingResultCommentPrefix` if and only if `workerFinishedWithoutResult` holds: the attempt exists, pane probes are healthy (when `LivePanes != nil`), and either the recorded pane is absent, reports `"stopped"`/`"exited"`, or reports `"idle"` with `AgentStateEpoch > 0`, `now.Sub(time.Unix(AgentStateEpoch, 0)) >= operator.IdleFloor`, and no active sibling pane. A live active/working/waiting/unknown pane, active sibling, or transient idle MUST override any stale `apItem.Done == true` and MUST NOT escalate.
3. In `canAutoReadyDraftPR`, a live plain pane that is active or has an active sibling MUST NOT be treated as finished merely because `apItem.Done == true`.

- **GIVEN** an `In Progress` `research` or `prototype` issue whose worker pane is live and `active` (even if `apItem.Done == true` from a stale record) or briefly `idle` (`< operator.IdleFloor`) without `## Result`
- **WHEN** `planmachine.Tick` runs
- **THEN** the issue stays `In Progress` with zero escalations, retries, or duplicate dispatches
- **AND** when the worker genuinely exits (`!paneAlive` or `stopped`/`exited`) or stays `idle` ≥ `operator.IdleFloor` without `## Result`, `Tick` escalates once to `Needs Input`

### Plan Machine: Stale Missing-Result Alert Recovery

#### R4: Auto-reconcile delayed `## Result` after a stale missing-result escalation without clearing unrelated blockers
`planmachine` SHALL share `latestPlanMachineComment` between `blocker.go` and `tick.go`. During Stage 2 (`RECONCILE`), for an issue in `Needs Input`, `Tick` MUST automatically transition it to `Done` (`ActionMarkDone`) and allow Stage 4–5 to unblock and dispatch eligible dependents **exactly once** (without retrying or re-running the recovered issue) when ALL of the following hold:
1. `iss.Kind` is `research` or `prototype` (never human `decision`/`gate`, never `build`),
2. `iss.Result != nil`,
3. `iss` has no `Canceled` or `Duplicate` direct blocker,
4. `iss` has no direct upstream `## Result` drift,
5. `latestPlanMachineComment(iss.Comments)` is non-nil and starts with `MissingResultCommentPrefix` (and when both `iss.Result.UpdatedAt` and `latest.CreatedAt` are non-zero, `!iss.Result.UpdatedAt.Before(latest.CreatedAt)`), and
6. `workerFinishedWithResult` holds.

Unrelated `Needs Input` issues (human `decision`/`gate`, upstream drift pauses, canceled-edge pauses, other AI escalations, or manual `Needs Input` issues without a missing-result comment) MUST remain untouched in `Needs Input`.

- **GIVEN** a `research` or `prototype` issue in `Needs Input` whose latest Plan Machine status comment is `MissingResultCommentPrefix`, a dependent `AI` issue blocked by it, and unrelated `Needs Input` human `decision`/`gate` and drift/canceled-edge blockers in the same plan
- **WHEN** the worker posts a delayed `## Result` comment and finishes, and `planmachine.Tick` runs
- **THEN** the recovered issue transitions to `Done`, the eligible dependent is dispatched exactly once (and not duplicated on subsequent ticks), no duplicate worker or release is spawned for the recovered issue, and all unrelated `Needs Input` blockers remain in `Needs Input`

### Specification: Plan Machine Scheduler Semantics

#### R5: Document activity, attempt completion, and stale missing-result alert semantics in the plan spec
`docs/specs/plan-to-plan/spec-plan-machine.md` MUST document how the scheduler distinguishes live worker activity, attempt completion for `deliverable: "result"` workers, and stale missing-result alert recovery, keeping § 4.3 and § 7.3 consistent with R1–R4.

- **GIVEN** `docs/specs/plan-to-plan/spec-plan-machine.md`
- **WHEN** an operator or contributor reads § 4.3 and § 7.3
- **THEN** the spec clearly defines activity vs attempt completion (`operator.IdleFloor`, active sibling check, exit/`stopped`/`exited`, fast-path with `## Result`), live-activity precedence over stale `done_at`, and bounded recovery of stale missing-result alerts

### Design Decisions

#### Sustained idle floor (`operator.IdleFloor`) over ignoring idle or trusting single samples
**Decision**: Export `operator.IdleFloor` (`3m`) and require `AgentStateEpoch > 0 && held >= operator.IdleFloor && !hasActiveSibling` before treating a live `"idle"` pane as completed without `## Result`, while reconciling immediately once `## Result` is already posted and the pane is idle/stopped/exited/gone with no active sibling.
**Why**: Interactive CLIs stay alive at their prompt after finishing a turn, so dropping `idle` completion entirely would miss workers that stop without posting `## Result`. Reusing `operator.Check`'s existing 3-minute floor and sibling-activity check eliminates transient `active → idle → active` false positives with zero new threshold constants.
**Rejected**: Single-sample `idle` completion (caused SHL-141 false alerts) or exit-only completion (fails to escalate interactive CLIs stuck at an idle prompt).
*Introduced by*: 261230-mzvi-plan-machine-idle-completion-guard

#### Monotone `Attempt.DoneAt` with live-activity override in `planmachine.Tick`
**Decision**: Keep `Attempt.DoneAt` monotone once written in `autopilot`, and have `planmachine.Tick` evaluate live pane activity first so an actively running worker pane overrides any stale `apItem.Done == true`.
**Why**: Clearing `DoneAt` backwards in `autopilot` risks regressing already-`Done` worker tabs if a human later chats in them, whereas guarding live pane activity in `Tick` prevents repeat escalations safely across old and new `state.yaml` records.
**Rejected**: Clearing `Attempt.DoneAt` in `autopilot.observeCompletion`.
*Introduced by*: 261230-mzvi-plan-machine-idle-completion-guard

#### Comment-provenance stale missing-result alert recovery
**Decision**: Identify stale missing-result alerts in `Tick` Stage 2 via `latestPlanMachineComment` matching `MissingResultCommentPrefix` (reusing `blocker.go`'s status-comment ordering) on `research`/`prototype` issues with no canceled blocker and no upstream drift.
**Why**: Keeps recovery 100% restart-safe and grounded in Linear's own comment history (Constitution II) with zero new local state, while strictly excluding human `decision`/`gate` blockers, drift pauses, canceled-edge blockers, and other escalations.
**Rejected**: Auto-clearing all `Needs Input` AI issues with a `## Result` (could bypass drift or human pauses) or adding local escalation-tracking state in `state.yaml`.
*Introduced by*: 261230-mzvi-plan-machine-idle-completion-guard

## Tasks

### Phase 1: Setup

- [x] T001 Export `IdleFloor` in `app/backend/internal/operator/check_conditions.go`, add `WindowID` and `AgentStateEpoch` to `operator.PaneInfo` and populate them in `app/backend/internal/operator/export.go` (`SnapshotPanes`) and `app/backend/internal/serverruntime/plan_env.go` (`GridSnapshotPanes`), plus unit tests covering both snapshot paths <!-- R1 -->

### Phase 2: Core Implementation

- [x] T002 Thread `Env.Now` into `facts`, implement sustained-idle + sibling-aware `resultDeliverableDone` in `app/backend/internal/autopilot/status.go` and `app/backend/internal/autopilot/observe.go`, and add/update unit tests in `app/backend/internal/autopilot/spawn_test.go`, `status_test.go`, and `reconcile_test.go` <!-- R2 -->
- [x] T003 Export `MissingResultCommentPrefix` in `app/backend/internal/planmachine/types.go`, add `Env.Now` and live-activity-guarded `workerFinishedWithResult` / `workerFinishedWithoutResult` + `canAutoReadyDraftPR` guard in `app/backend/internal/planmachine/tick.go` <!-- R3 -->

### Phase 3: Integration & Edge Cases

- [x] T004 Extract shared `latestPlanMachineComment` in `app/backend/internal/planmachine/blocker.go`, implement `hasCanceledBlocker` and `isStaleMissingResultAlert` recovery in `app/backend/internal/planmachine/tick.go`, and add comprehensive SHL-167 regression tests in `app/backend/internal/planmachine/tick_test.go` <!-- R4 -->

### Phase 4: Polish

- [x] T005 [P] Document scheduler distinction between live activity, attempt completion, and stale missing-result alert recovery in `docs/specs/plan-to-plan/spec-plan-machine.md` (§ 4.3 and § 7.3) <!-- R5 -->

## Acceptance

### Functional Completeness

- [x] A-001 R1: `operator.IdleFloor` is exported (`3m`), `operator.PaneInfo` carries `WindowID` and `AgentStateEpoch`, and both `operator.SnapshotPanes` and `serverruntime.GridSnapshotPanes` populate them (verified by unit tests)
- [x] A-002 R2: `autopilot.facts.resultDeliverableDone` requires pane exit, explicit `stopped`/`exited`, or timestamped sustained `idle` (`>= operator.IdleFloor` with no active sibling in the same `WindowID`)
- [x] A-003 R3: `planmachine.Tick` exports `MissingResultCommentPrefix` and `Env.Now`, reconciles immediately when `## Result` is posted and worker is not actively running, and never escalates a missing `## Result` while a live pane is active/working/waiting/unknown, has an active sibling, or is transiently idle (even when `apItem.Done == true`)
- [x] A-004 R4: `planmachine.Tick` automatically reconciles a `Needs Input` `research`/`prototype` issue whose latest Plan Machine status comment is `MissingResultCommentPrefix` (with no canceled blocker and no upstream drift) to `Done` once a delayed `## Result` is present and the worker finishes, unblocking eligible dependents exactly once without re-running the worker
- [x] A-005 R5: `docs/specs/plan-to-plan/spec-plan-machine.md` clearly documents activity, attempt completion, and stale missing-result alert recovery in § 4.3 and § 7.3

### Behavioral Correctness

- [x] A-006 R2: A single brief or un-timestamped `idle` sample on a `deliverable: "result"` pane no longer stamps `Attempt.DoneAt`
- [x] A-007 R3: Returning an issue to `In Progress` while its worker is active with a stale `apItem.Done == true` no longer triggers a repeat missing-result escalation, and `canAutoReadyDraftPR` does not un-draft a PR while a live plain pane is active

### Scenario Coverage

- [x] A-008 R2, R3: Regression tests simulate `research` and `prototype` workers going `active → brief idle → active` before posting `## Result` and assert zero premature completion, zero human alert, zero retry, and zero duplicate worker
- [x] A-009 R4: Regression tests cover delayed `## Result` after a missing-result escalation reconciling automatically and dispatching an eligible dependent exactly once, while leaving unrelated `Needs Input` human `decision`/`gate`, drift-paused, canceled-edge, and other-escalation issues untouched
- [x] A-010 R2, R3: Regression tests verify that a worker genuinely exiting (`!paneAlive` or `stopped`/`exited`) or sitting idle `>= operator.IdleFloor` without `## Result` still escalates once (and does not duplicate comments or respawn on later ticks)

### Edge Cases & Error Handling

- [x] A-011 R1, R2, R3: Unreadable pane snapshots (`panesKnown == false`) fail safe (never stamp `DoneAt`, never escalate missing result, never falsely clear a stale missing-result alert for a live-recorded pane)
- [x] A-012 R4: A delayed `## Result` posted while the worker is still `active` waits until the worker finishes before transitioning `Needs Input` → `Done`, and a pre-escalation `## Result` timestamp earlier than the escalation comment does not clear a newer alert

### Code Quality

- [x] A-013 Pattern consistency: New helpers and constants follow surrounding Go conventions (`internal/operator`, `internal/autopilot`, `internal/planmachine`) with focused functions and no magic durations
- [x] A-014 No unnecessary duplication: `operator.IdleFloor` is shared as one constant and `latestPlanMachineComment` is shared between `blocker.go` and `tick.go`
- [x] A-015 Verification: `just test-backend-race` and `just lint` pass cleanly

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/backend/internal/operator/check_conditions.go:54` (`idleFloor`) — unexported alias made redundant by exporting `IdleFloor`; internal references in `check_pane.go` and `check_pane_test.go` can use `IdleFloor` directly.

## Deferred Findings

- should-fix — `app/backend/internal/planmachine/tick.go:1019-1033` — `hasCanceledBlocker` rebuilds a `byKey` map and walks `iss.BlockedBy` instead of reusing `directUpstream(g, iss)` (`app/backend/internal/planmachine/prompt.go:142`) (`reuse-existing-utility`).

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Export `operator.IdleFloor` (`3m`) and reuse it across `operator.Check`, `autopilot.resultDeliverableDone`, and `planmachine.Tick` | Single source of truth for sustained idle matching existing `operator/check_pane.go` convention | S:80 R:90 A:90 D:85 |
| 2 | Certain | Treat `AgentState` values outside `{"idle", "stopped", "exited"}` on a live pane (including `""` unknown) as active/in-flight for result-deliverable guards | Prevents false escalations when a pane is still booting, waiting on permissions, or missing a hook stamp | S:85 R:85 A:85 D:85 |
| 3 | Certain | Share `latestPlanMachineComment` in `planmachine/blocker.go` and guard against pre-escalation `## Result` timestamps when both timestamps are non-zero | Avoids duplicating comment-ordering logic with `hasLatestDriftComment` while staying tolerant of zero timestamps in unit tests | S:85 R:90 A:90 D:85 |

3 assumptions (3 certain, 0 confident, 0 tentative).
