# Plan: 5 Execution Modes, Operator Claim/Report CLI & Evidence-Gated Done

**Change**: 261231-gtgb-execution-modes-claim-report-done
**Intake**: `intake.md`

## Requirements

### Linear Domain: Single-Field Execution Mode & Resolution

#### R1: Closed-Set Execution Mode, Policy Default & Resolution Precedence
The system SHALL define closed-set types `linear.ExecutionMode` (`fab | code | agent | operator | human`) and `linear.ExecutionModeSource` (`issue | plan_default | unset`) with strict `ParseExecutionMode` and `ParseExecutionModeSource` parsers. `linear.ProjectPolicy` and `linear.PolicyPatch` SHALL support an optional `default_mode` (`## Policy default_mode`) with zero implicit fallback when omitted. `linear.Client` SHALL parse `exec:<mode>` (and `mode:<exec_mode>` when the value parses as an `ExecutionMode`) into `Issue.ExecutionMode`, and `EnsureTeamSchema` SHALL provision the `exec` label group (`fab`, `code`, `agent`, `operator`, `human`) while issuing zero `workflowStateCreate` mutations. `linear.ResolveExecutionMode(iss, policy)` SHALL resolve in strict order: (1) explicit `iss.ExecutionMode`, (2) explicit legacy `iss.Kind` (`decision`/`gate` → `human`, `build`+`mode:plain` → `code`, `build` → `fab`, `research`/`prototype` → `agent`), (3) intentionally configured `policy.DefaultMode`, (4) unset `("", ExecutionModeSourceUnset)`. Explicit `human` choices MUST always be preserved even when `policy.DefaultMode` is configured.

- **GIVEN** an unlabeled issue (`ExecutionMode == ""`, `Kind == ""`) in a project with no `default_mode`
- **WHEN** `ResolveExecutionMode(iss, policy)` is called
- **THEN** it returns `("", ExecutionModeSourceUnset)` with no implicit fallback to AI execution
- **GIVEN** an unlabeled issue in a project with `default_mode: code` and a sibling issue labeled `exec:human` (or `kind:decision`)
- **WHEN** `ResolveExecutionMode` is called for both
- **THEN** the unlabeled issue resolves to `(ExecutionModeCode, ExecutionModeSourcePlanDefault)` and the human issue preserves `(ExecutionModeHuman, ExecutionModeSourceIssue)`

#### R2: Unset-Mode Hold & 5-Mode Frontier Classification
`linear.ComputeFrontierWithOptions` SHALL classify every non-backlog, non-terminal, non-container leaf using its resolved `ExecutionMode` and SHALL remove the implicit fall-through that previously placed unlabeled issues in `BucketAIReady`. Unset-mode unblocked leaves SHALL be placed in `BucketHITLActionable` (`HumanFrontier`) with `Reason: "Choose execution mode"`, `Explanation.Why: "Choose execution mode"`, and `BlockerChooseExecutionMode` (`choose_execution_mode`) in `ClearQueue`. `human` leaves SHALL stay in `HumanFrontier` and never auto-dispatch. `fab` and `code` leaves SHALL share PR-producing rules (`authority: explore` hold, `review_cap`, `base_branch`, same-repo stacking, derived `In Review`). `agent` leaves SHALL be eligible under `authority: explore` and exempt from `review_cap`. `operator` leaves SHALL be classified as ready/queued for the Plan Operator without ever spawning a worker Tab.

- **GIVEN** an unblocked `Ready` issue with unset execution mode
- **WHEN** `ComputeFrontier` and `ClearQueue` evaluate the graph
- **THEN** the issue lands in `HumanFrontier` with `Reason: "Choose execution mode"` and `BlockerType: choose_execution_mode`
- **AND** `AIFrontier` does not contain the issue
- **GIVEN** an unblocked `Ready` issue with `exec:code` under `authority: explore`
- **WHEN** `ComputeFrontier` evaluates the graph
- **THEN** it lands in `HumanFrontier` with `BlockerScopeException`, while an `exec:agent` issue in the same project lands in `AIFrontier`

### Plan Machine & Operator Domain: Dispatch, Claim/Report & Reconciliation

#### R3: 5-Mode Dispatch & Operator Busy/Absent Queuing
`planmachine.Tick` SHALL dispatch `fab` (`RunnerFab`, `Plain: false`, `DeliverablePR`), `code` (`RunnerPlain`, `Plain: true`, `DeliverablePR`), and `agent` (`RunnerPlain`, `Plain: true`, `DeliverableResult`) with mode-specific prompts and current-attempt `DispatchedAt`/`AttemptSeq` tracking. In `fab` mode, when `env.HasFab != nil && !env.HasFab(repoPath)`, `Tick` SHALL escalate rather than silently downgrading to `code`. `Tick` SHALL NEVER spawn an Autopilot worker Tab for `operator`, `human`, or unset modes. For `operator` mode, when the plan has no assigned Plan Operator Tab or the assigned Plan Operator Tab is busy, `Tick` SHALL leave the issue queued in `Ready` without escalating or dispatching; neither Operator Tab exit nor idle state SHALL ever count as completion.

- **GIVEN** ready issues in all 5 modes plus an unset-mode issue
- **WHEN** `planmachine.Tick` runs with an absent or busy Plan Operator Tab
- **THEN** `fab`, `code`, and `agent` enqueue with their respective `Runner`/`Plain`/`Deliverable` contracts
- **AND** `operator` stays queued in `Ready` with zero spawned worker Tab and zero escalation, while `human` and unset are not dispatched

#### R4: Durable Operator Claim & Report Protocol (`claim` / `report --pass|--hold`)
`operator.Attempt` (and `autopilot.QueueSnapshotItem`) SHALL durably persist `ExecutionMode`, `AttemptSeq`, `DispatchedAt`, `ClaimedAt`, `ClaimReleasedAt`, `ClaimReleasedReason`, closed-set `ReportStatus` (`pass | hold`, parsed by `ParseOperatorReportStatus`), `ReportEvidence`, `ReportMissingChecks`, `ReportedAt`, and `ReportAttemptSeq` in `operator/state.yaml` before acknowledging requests.
- `ClaimOperatorIssue` SHALL require effective mode `operator`, an assigned `plan_bindings.operator_tab_id` (matching caller `tab_id` if provided), an unblocked non-terminal issue, and owner-host fencing; it SHALL reconcile any released/stale prior claim by incrementing `AttemptSeq`, persist `state.yaml` first, and transition Linear to `In Progress`.
- `ReportOperatorIssue` SHALL require effective mode `operator` and an active unreleased claim matching the currently assigned Plan Operator Tab and current `AttemptSeq`. `--pass` SHALL require non-empty evidence, persist the `## Result` comment and attempt report BEFORE running `VerifyCompletionEvidence` and writing Linear `Done` + `DoneAt`. `--hold` SHALL require a non-empty reason or `--missing` checks, record `hold` without setting `DoneAt`, post an idempotent Plan Machine hold alert comment (`OperatorHoldCommentPrefix`) surfacing `Needs You` (`BlockerOperatorHold`), and keep dependents blocked.

- **GIVEN** an unblocked `operator`-mode issue and an assigned Plan Operator Tab `tab_a`
- **WHEN** `tab_a` runs claim, then reports `--pass` with non-empty evidence
- **THEN** claim persists `AttemptSeq: 1` + `OperatorTabID: tab_a` and moves Linear to `In Progress`
- **AND** `--pass` writes `## Result` and attempt report first, passes `VerifyCompletionEvidence`, and transitions Linear to `Done`
- **GIVEN** an active claim by `tab_a`
- **WHEN** `tab_a` reports `--hold` with missing checks (or `--pass` with empty evidence)
- **THEN** `--hold` records `hold`, posts a Needs You hold alert, leaves `DoneAt == nil`, and keeps dependents blocked; empty `--pass` is rejected with an error and does not write `Done`

#### R5: Plan Operator Takeover & Tab-Close Claim Reconciliation
`operator.ReconcileOperatorTakeover` SHALL release active non-done operator-mode claims held by `previous_operator_tab_id` for `planKey`, clearing `OperatorTabID`, stamping `ClaimReleasedAt` and `ClaimReleasedReason: "takeover"`, preserving `AttemptSeq`, and never setting `DoneAt`. `operator.ReconcileTabClose` SHALL likewise stamp `ClaimReleasedAt` and `ClaimReleasedReason: "tab_closed"` when releasing `OperatorTabID`. `POST /api/grid/plan-bindings/operator` SHALL invoke `ReconcileOperatorTakeover` whenever `previous_operator_tab_id` changes or clears, before building/delivering `OperatorHandoffSummary`. Subsequent reports from the demoted Tab MUST be rejected fail-closed. `Tick` SHALL reconcile `In Progress` operator issues with released claims (and no verified `--pass` or active hold) back to reclaimable `Ready` (`ActionReconcileOperatorClaim`) without spawning a worker or marking `Done`, and SHALL crash-reconcile a verified `--pass` whose Linear `Done` write was interrupted.

- **GIVEN** `SHL-10` (`operator` mode) claimed by `tab_old` (`AttemptSeq: 1`)
- **WHEN** Plan Operator takeover switches the plan to `tab_new`
- **THEN** `ReconcileOperatorTakeover` releases `tab_old`'s claim (`DoneAt == nil`, `ClaimReleasedReason: "takeover"`)
- **AND** a late `report --pass` from `tab_old` is rejected fail-closed
- **AND** `tab_new` can claim `SHL-10` (`AttemptSeq: 2`) and report `--pass` to verify and complete it

#### R6: Central Evidence-Gated `Done` & Manual `Done` Blocking
`planmachine.VerifyCompletionEvidence` (using an `//exhaustive:enforce` switch on `linear.ExecutionMode`) SHALL verify current-attempt evidence before `gridd` writes `Done`:
- `fab` / `code`: verified PR merged (or eligible auto-merge under `deliver` + `merge_mode` + `base_branch` + green checks + `canAutoReadyDraftPR`).
- `agent`: `## Result` belonging to the current attempt (`Result.UpdatedAt >= attempt start` when recorded) AND finished work (`workerFinishedWithResult` honoring SHL-167's `IdleFloor` and no active sibling) AND zero canceled blockers AND zero upstream drift.
- `operator`: active unreleased current-attempt claim bound to current Plan Operator Tab AND `--pass` report with matching `AttemptSeq` and non-empty evidence AND zero canceled blockers AND zero upstream drift.
- `human`: explicit human resolution (`HumanResolved == true`).
- unset (`""`): always rejected.

Failed or inconclusive checks MUST keep the issue non-`Done` and keep all dependents blocked. `POST /api/plans/{id}/issues/{key}/state` and `grid plan issue state` MUST refuse manual `Done` for all non-`human` modes (`fab`, `code`, `agent`, `operator`, unset) with a mode-specific evidence error; `RecordAnswer` SHALL accept any issue whose effective execution mode is `human` (including `exec:human` and legacy `decision`/`gate`) and reject all non-`human` modes.

- **GIVEN** a retried `agent`-mode issue with a stale `## Result` from a prior attempt (`UpdatedAt < DispatchedAt`) and a finished worker
- **WHEN** `VerifyCompletionEvidence` / `Tick` runs
- **THEN** verification fails (`OK: false`), `Done` is NOT written, and dependents remain blocked
- **GIVEN** a `fab`, `code`, `agent`, `operator`, or unset-mode issue
- **WHEN** a client calls `POST /api/plans/{id}/issues/{key}/state` with `{"state":"Done"}`
- **THEN** `gridd` refuses the request without mutating Linear

### API, CLI, Docs & Frontend Sync

#### R7: HTTP Endpoints, CLI Verbs, Frontend Type Sync & CLI Demo
`gridd` SHALL expose `POST /api/plans/{id}/issues/{key}/claim`, `POST /api/plans/{id}/issues/{key}/report`, and `POST /api/plans/{id}/issues/{key}/mode` (all `POST` per Constitution IX), extend `GET /api/plans/{id}` with additive `execution_mode`, `execution_mode_source`, and `operator_claim` fields, and support `default_mode` in `POST /api/plans/{id}/policy`. The `grid` CLI and `internal/gridclient` SHALL add `grid plan claim <KEY>`, `grid plan report <KEY> --pass|--hold`, `grid plan issue mode <KEY> <mode>`, `grid plan policy --default-mode`, `--mode` on `plan issue create` / `plan propose`, and display effective execution mode or `"Choose execution mode"` in `plan show` / `frontier` / `issue show`. Frontend TypeScript types (`app/frontend/src/api/client.ts`, `card-view.tsx`, `issue-inspector.tsx`) SHALL stay synchronized with the new `BlockerType` values (`choose_execution_mode`, `operator_hold`), `execution_mode` / `"Choose execution mode"` display, and `human`-mode answer eligibility. A CLI demo command list SHALL be added at `app/backend/tests/demo/plan-execution-modes.demo`.

- **GIVEN** a running `gridd` server and `grid` CLI
- **WHEN** an Operator runs `grid plan claim <KEY> --json` and `grid plan report <KEY> --pass "evidence" --json`
- **THEN** both route through `gridd`'s `POST` endpoints and return structured JSON receipts matching the state-machine outcome

#### R8: Spec, Skill Plan & Comprehensive Go `-race` State-Machine Tests
`docs/specs/plan-to-plan/spec-plan-machine.md`, `app/backend/cmd/grid/skill/plan.md`, and `docs/site/skill/plan.md` (kept byte-identical) SHALL be updated to document the 5 execution modes, unset-mode hold, `default_mode`, `grid plan claim`/`report`, takeover reconciliation, and evidence-gated `Done`. Go `-race` unit and integration tests SHALL cover all 5 modes, unset-mode hold, explicit `human` preservation, `claim`/`report` pass/hold/takeover reconciliation, and evidence-gated `Done` across `internal/linear`, `internal/operator`, `internal/autopilot`, `internal/planmachine`, `api`, and `cmd/grid`.

- **GIVEN** the updated docs and test suites
- **WHEN** `diff -q app/backend/cmd/grid/skill/plan.md docs/site/skill/plan.md`, `just lint`, `just test-backend-race`, and `just test-frontend` run
- **THEN** skill docs are byte-identical, lint reports 0 issues, and all backend/frontend tests pass

### Design Decisions

#### Single-Field Execution Mode with Explicit Legacy `kind:` Mapping and Zero Unlabeled Fallback
**Decision**: Introduce `linear.ExecutionMode` (`fab | code | agent | operator | human`) parsed from `exec:<mode>` (or `mode:<exec_mode>`), map explicit legacy `kind:` labels deterministically (`decision`/`gate`→`human`, `build`+`mode:plain`→`code`, `build`→`fab`, `research`/`prototype`→`agent`), fall back only to intentionally configured `ProjectPolicy.DefaultMode`, and hold unlabeled issues with `"Choose execution mode"`.
**Why**: Eliminates the dangerous implicit fall-through that dispatched unlabeled issues as AI workers while remaining 100% compatible with existing `kind:`-labeled plans and preserving explicit `human` choices unconditionally.
**Rejected**: Dropping legacy `kind:` recognition immediately (would break existing plans and tests mid-migration) or keeping an implicit AI default when `default_mode` is unset (violates SHL-147/SHL-193 safety invariant).
*Introduced by*: 261231-gtgb-execution-modes-claim-report-done

#### Attempt-Scoped Operator Claims & Central `VerifyCompletionEvidence` Gate
**Decision**: Store operator claim/report state (`AttemptSeq`, `OperatorTabID`, `ClaimedAt`, `ClaimReleasedAt/Reason`, `ReportStatus`, `ReportEvidence`, `ReportMissingChecks`, `ReportedAt`, `ReportAttemptSeq`) directly on `operator.Attempt` in `operator/state.yaml`, reconcile claims on Plan Operator takeover via `operator.ReconcileOperatorTakeover`, and route all `Done` checks through a single `planmachine.VerifyCompletionEvidence` function with an `//exhaustive:enforce` switch on `ExecutionMode`.
**Why**: Keeps all attempt durability in the single `state.yaml` store (Constitution II), prevents stale prior-attempt reports or results from satisfying a retried/taken-over attempt via monotonic `AttemptSeq` + `DispatchedAt`, and guarantees compile/lint-time exhaustiveness across all 5 execution modes.
**Rejected**: Trusting Linear comments alone without attempt sequence/timestamp binding (vulnerable to stale prior-attempt comments or demoted Operator Tabs falsely marking issues `Done`).
*Introduced by*: 261231-gtgb-execution-modes-claim-report-done

## Tasks

### Phase 1: Setup & Closed-Set Domain Models

- [x] T001 Add closed-set `ExecutionMode`, `ExecutionModeSource`, `ParseExecutionMode`, `ParseExecutionModeSource`, `ProjectPolicy.DefaultMode`, `PolicyPatch.DefaultMode`, `Issue.ExecutionMode`, `OperatorHoldCommentPrefix`/`AlertOperatorHold`, `ResolveExecutionMode`, `exec` label parsing & `EnsureTeamSchema` `exec` group provisioning in `app/backend/internal/linear/types.go`, `parse.go`, `client.go`, `router.go` with unit tests <!-- R1 -->
- [x] T002 [P] Add closed-set `OperatorReportStatus`, `ParseOperatorReportStatus`, additive `Attempt` execution-mode/claim/report fields (`ExecutionMode`, `AttemptSeq`, `DispatchedAt`, `ClaimedAt`, `ClaimReleasedAt`, `ClaimReleasedReason`, `ReportStatus`, `ReportEvidence`, `ReportMissingChecks`, `ReportedAt`, `ReportAttemptSeq`) in `app/backend/internal/operator/schema.go` and propagate them through `app/backend/internal/autopilot/enginefile.go` and `queue.go` with unit tests <!-- R4 -->

### Phase 2: Core State Machine, Claim/Report & Evidence Verification

- [x] T003 Update `app/backend/internal/linear/frontier.go`, `app/backend/internal/planmachine/blocker.go`, and `app/backend/internal/planmachine/capacity.go` for 5-mode classification, unset-mode `"Choose execution mode"` hold (`BlockerChooseExecutionMode`), `BlockerOperatorHold`, explicit `human` preservation, and `fab`/`code` shared PR/explore/review_cap/stacking rules with unit tests <!-- R2 -->
- [x] T004 Implement `operator.ReconcileOperatorTakeover` in `app/backend/internal/operator/reconcile_takeover.go` and update `app/backend/internal/operator/reconcile_tab_close.go` to stamp `ClaimReleasedAt`/`ClaimReleasedReason` with race-safe unit tests <!-- R5 -->
- [x] T005 Implement central `VerifyCompletionEvidence` (exhaustive over all 5 modes) in `app/backend/internal/planmachine/evidence.go` and update `app/backend/internal/planmachine/answer.go` (`checkAnswerable` for any `ExecutionModeHuman`) with unit tests <!-- R6 -->
- [x] T006 Implement `ClaimOperatorIssue` and `ReportOperatorIssue` (`--pass` / `--hold`) in `app/backend/internal/planmachine/operator_mode.go` with crash-safe write ordering and unit tests <!-- R4 -->
- [x] T007 Update `app/backend/internal/planmachine/tick.go`, `prompt.go`, `types.go`, and `app/backend/internal/serverruntime/plan_env.go` for 5-mode dispatch (`fab`/`code`/`agent`/`operator`/`human`/unset), Operator absent/busy queuing, takeover/tab-close claim reconciliation (`ActionReconcileOperatorClaim`), and evidence-gated `Done` via `VerifyCompletionEvidence` with comprehensive Go state-machine tests in `app/backend/internal/planmachine/modes_test.go` (and updates to existing tests) <!-- R3, R5, R6 -->

### Phase 3: HTTP API, Go Client, CLI & Frontend Sync

- [x] T008 Add `POST /api/plans/{id}/issues/{key}/{claim,report,mode}` in `app/backend/api/plans_operator_mode.go`, register routes in `app/backend/api/router.go`, wire `ReconcileOperatorTakeover` in `app/backend/api/plan_bindings_v2.go` / `operator_handoff.go`, enforce non-human manual `Done` refusal in `app/backend/api/plans.go`, extend `app/backend/api/plans_view.go` and `plans_sole_writer.go` (`default_mode`, `execution_mode`, `execution_mode_source`, `operator_claim`, `--mode` on create/propose) with HTTP integration tests <!-- R5, R6, R7 -->
- [x] T009 Extend `app/backend/internal/gridclient/plan.go` and add CLI verbs `grid plan claim <KEY>`, `grid plan report <KEY> --pass|--hold`, `grid plan issue mode <KEY> <mode>` in `app/backend/cmd/grid/plan_claim_report.go`, plus `--default-mode` in `plan_policy.go`, `--mode` in `plan_propose.go`/`plan.go`, and mode display in `plan show`/`frontier`/`issue show` with CLI unit tests <!-- R7 -->
- [x] T010 [P] Synchronize frontend TypeScript types and Inspector mode display in `app/frontend/src/api/client.ts`, `app/frontend/src/components/plan-clear-queue/card-view.tsx`, and `app/frontend/src/components/plan/issue-inspector.tsx` (adding `choose_execution_mode`/`operator_hold`, effective `execution_mode` / `"Choose execution mode"` display, and `human`-mode answer eligibility) with Vitest updates <!-- R7 -->

### Phase 4: Docs, Skill Plan, Demo & Verification

- [x] T011 Update `docs/specs/plan-to-plan/spec-plan-machine.md`, `app/backend/cmd/grid/skill/plan.md`, and `docs/site/skill/plan.md` (byte-identical) for explicit 5 modes, unset-mode hold, `default_mode`, `grid plan claim`/`report`, takeover reconciliation, and evidence-gated `Done`, and add CLI demo `app/backend/tests/demo/plan-execution-modes.demo` <!-- R7, R8 -->
- [x] T012 Run full qualification checks (`just lint`, `just test-backend-race ./internal/linear ./internal/operator ./internal/autopilot ./internal/planmachine ./internal/serverruntime ./internal/gridclient ./api ./cmd/grid`, `just test-frontend`, `diff -q app/backend/cmd/grid/skill/plan.md docs/site/skill/plan.md`) and fix any remaining issues <!-- R8 -->

## Execution Order

- T001 and T002 run first (independent packages, parallelizable).
- T003 depends on T001.
- T004 depends on T002.
- T005 and T006 depend on T001, T002, T003, T004.
- T007 depends on T003, T004, T005, T006.
- T008 depends on T004, T005, T006, T007.
- T009 and T010 depend on T008 (T010 can run in parallel with T009).
- T011 and T012 run after T008–T010.

## Acceptance

### Functional Completeness

- [x] A-001 R1: `linear.ExecutionMode` (`fab | code | agent | operator | human`), `ParseExecutionMode`, `ProjectPolicy.DefaultMode`, `exec:<mode>` parsing & `EnsureTeamSchema` provisioning (zero custom workflow states), and `ResolveExecutionMode` precedence are implemented and preserve explicit `human` over `default_mode`
- [x] A-002 R2: Unlabeled issues without `default_mode` land in `HumanFrontier` with `"Choose execution mode"` and `BlockerChooseExecutionMode` and never enter `AIFrontier`
- [x] A-003 R3: `planmachine.Tick` dispatches `fab` (`RunnerFab` + `DeliverablePR`), `code` (`RunnerPlain` + `DeliverablePR`), and `agent` (`RunnerPlain` + `DeliverableResult`), leaves `operator` queued when Plan Operator is absent/busy without spawning a worker, and never dispatches `human` or unset issues
- [x] A-004 R4: `grid plan claim <KEY>` and `grid plan report <KEY> --pass|--hold` route through `gridd`, persist claim/report fields durably in `operator/state.yaml`, enforce assigned Plan Operator Tab ownership, require non-empty `--pass` evidence, and surface `--hold` missing checks in `Needs You` while keeping dependents blocked
- [x] A-005 R5: Plan Operator takeover (`POST /api/grid/plan-bindings/operator`) invokes `operator.ReconcileOperatorTakeover` before retrying, rejects late reports from the demoted Tab, never marks released claims `Done`, and allows the new Plan Operator to claim and complete the issue
- [x] A-006 R6: `planmachine.VerifyCompletionEvidence` gates all `Done` writes across all 5 modes (`fab`/`code` PR & merge rules, `agent` current-attempt `## Result` + finished work, `operator` current-attempt claim + `--pass` evidence, `human` human resolution, unset rejected) and non-`human` manual `Done` is blocked
- [x] A-007 R7: API endpoints (`claim`, `report`, `mode`, `policy` `default_mode`, `GET /api/plans/{id}` view fields), CLI verbs, frontend TypeScript types/Inspector mode badge, and `app/backend/tests/demo/plan-execution-modes.demo` are implemented and consistent
- [x] A-008 R8: `docs/specs/plan-to-plan/spec-plan-machine.md` and byte-identical `app/backend/cmd/grid/skill/plan.md` + `docs/site/skill/plan.md` document explicit modes, claims, reports, takeover reconciliation, and completion evidence

### Behavioral Correctness

- [x] A-009 R1: An unlabeled issue with `default_mode: ""` is held (`"Choose execution mode"`); setting `default_mode: agent` applies to unlabeled issues while an explicit `exec:human` or `kind:decision` issue stays `human`
- [x] A-010 R3: Neither Operator Tab exit nor idle state marks an `operator`-mode issue `Done`
- [x] A-011 R6: A stale `## Result` from a prior attempt (`UpdatedAt < DispatchedAt`) does not satisfy `agent` completion, and a brief transient idle sample still honors SHL-167's `IdleFloor`

### Removal Verification

- [x] A-012 R2: The implicit fall-through in `internal/linear/frontier.go` and `internal/planmachine/prompt.go` that treated unlabeled issues as AI research workers is completely removed

### Scenario Coverage

- [x] A-013 R8: Go `-race` state-machine tests exercise all 5 modes, unset-mode hold, `claim`/`report` pass/hold/takeover reconciliation, and evidence-gated `Done` across `internal/linear`, `internal/operator`, `internal/autopilot`, `internal/planmachine`, `api`, and `cmd/grid`

### Edge Cases & Error Handling

- [x] A-014 R4: Empty `--pass` evidence, empty `--hold` reason/missing checks, unclaimed report, wrong-Tab claim/report, demoted-Tab report after takeover, and blocked-issue claim all fail closed without writing `Done`
- [x] A-015 R6: Failed or inconclusive evidence checks (red CI, wrong `base_branch`, closed unmerged PR, upstream drift, canceled blocker, unreadable panes) keep the issue non-`Done` and keep dependents blocked

### Code Quality

- [x] A-016 Pattern consistency: Closed-set types (`ExecutionMode`, `ExecutionModeSource`, `OperatorReportStatus`) have `Parse*` functions and `//exhaustive:enforce` switches where new values must force a decision (`just lint` passes with 0 issues)
- [x] A-017 No unnecessary duplication: Existing `operator.Mutate`, `linear.ActiveAlert`, `linear.FormatResultComment`, `planmachine.MoveIssue`, and `gridclient` helpers are reused cleanly
- [x] A-018 Disposable daemon & HTTP verb invariants: All mutating endpoints use `POST` only (Constitution IX), `state.yaml` writes commit durably before response (Constitution II), and no shell strings or un-timed `exec.Command` calls are introduced (Constitution I)

### Security

- [x] A-019 R4: `tab_id`, `issue_key`, and `plan_key` inputs on `claim`, `report`, and `mode` endpoints are validated strictly before state or Linear mutations

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/backend/internal/linear/frontier.go:422` (`IsEffectivelyInReview`) — existing wrapper now has zero callers after all sites migrated to `IsEffectivelyInReviewForPolicy`
- `app/backend/internal/planmachine/capacity.go:53` (`Capacity.Hold`) — existing method now has zero callers after `Tick` and `WaitingCapacity` migrated to `HoldForMode`

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Use `exec:<mode>` as the canonical Linear label group (provisioned by `EnsureTeamSchema` with zero custom workflow states) while also parsing `mode:<exec_mode>` and explicit legacy `kind:` labels | Preserves backward compatibility with existing plans and `mode:<merge_mode>` labels while cleanly separating execution mode from merge strategy | S:85 R:80 A:85 D:80 |
| 2 | Certain | Record `OperatorHoldCommentPrefix = "Escalated by Plan Machine (operator hold):"` and recognize it in `linear.ActiveAlert` as `AlertOperatorHold` (with `BlockerOperatorHold` in `ClearQueue`) | Makes `--hold` alerts immediately distinguishable from generic worker escalations while staying idempotent and using zero custom Linear states (SHL-189) | S:85 R:85 A:85 D:80 |
| 3 | Certain | Pass Plan Operator availability (`OperatorTabID` + `OperatorBusy` probe) into `planmachine.Env` from `serverruntime.BuildGridPlanMachineEnv` (defaulting cleanly in offline unit tests) | Keeps `planmachine.Tick` pure, fast, and testable offline with zero real `gmuxd`/SQLite dependencies while observing real Plan Operator busy/absent state in production | S:85 R:85 A:90 D:85 |
| 4 | Confident | Update frontend TypeScript types (`BlockerType`, `PlanIssue`, `TYPE_LABELS`) and Inspector read-only mode pill / `"Choose execution mode"` hint / `human` answer eligibility, leaving interactive mode-dropdown UI editing out of scope unless trivial | Keeps TypeScript compilation and Clear Queue rendering synchronized with the backend API contract without expanding SHL-193 beyond its core backend/CLI/spec/skill deliverable | S:70 R:85 A:75 D:65 |

4 assumptions (3 certain, 1 confident, 0 tentative).
