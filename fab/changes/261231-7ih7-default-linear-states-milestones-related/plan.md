# Plan: Default Linear Workflow States, Derived Needs You, Milestones & Related Links

**Change**: 261231-7ih7-default-linear-states-milestones-related
**Intake**: `intake.md`

## Requirements

### Linear Schema & Workflow States (`internal/linear`)

#### R1: Default Linear Workflow States Only (Retire `Needs Input` Provisioning)
`Client.EnsureTeamSchema` MUST NOT create or require the custom `Needs Input` workflow state; it SHALL provision only the `kind` label group (`kind:build`, `kind:research`, `kind:prototype`, `kind:decision`, `kind:gate`) while `Client.EnsurePlanSchema` continues ensuring the workspace `plan` project label (`project:plan`). `SchemaInitResult` SHALL retain its JSON fields (`CreatedStates` empty on fresh default teams). `TeamSchema.FindStateID` SHALL resolve names case-insensitively with `Ready`↔`Todo` and `Canceled`↔`Cancelled` aliases, falling back to `WorkflowState.Type` (`backlog`, `unstarted`, `started`, `completed`, `canceled`) for built-in canonical states while excluding specialized states (`Needs Input` for `unstarted`, `In Review` for `started`, `Duplicate` for `canceled`) and NEVER falling back by type for optional/legacy states (`In Review`, `Needs Input`, `Duplicate`).

- **GIVEN** a fresh default Linear team whose workflow states are only `Backlog` (`backlog`), `Todo` (`unstarted`), `In Progress` (`started`), `Done` (`completed`), `Canceled` (`canceled`), and `Duplicate` (`canceled`)
- **WHEN** `Client.EnsureTeamSchema` (or `EnsurePlanSchema`) runs against that team
- **THEN** zero `workflowStateCreate` mutations are issued, `CreatedStates` is empty, and the `kind` label group (and `project:plan` label for `EnsurePlanSchema`) is ensured
- **AND** `FindStateID("Ready")` resolves to `Todo`'s ID, `FindStateID("In Progress")` resolves to `In Progress`'s ID, and `FindStateID("In Review")` / `FindStateID("Needs Input")` return `("", false)`

#### R2: Derived `In Review` From Open GitHub PR State
`linear.Issue` SHALL carry an additive ephemeral field `HasOpenPR bool` (`json:"has_open_pr,omitempty"`), and `internal/linear` SHALL provide `FrontierOptions{OpenPRKeys map[string]bool}` with `ComputeFrontierWithOptions(g *PlanGraph, opts FrontierOptions) FrontierSummary` (with `ComputeFrontier(g)` delegating with empty options). An unalerted `build` issue in `StateInProgress` whose `HasOpenPR` is true or whose identifier is in `opts.OpenPRKeys` MUST classify into `BucketInReview` (`FrontierSummary.InReview`), count toward `review_cap` in `planmachine.Capacity`, and satisfy same-repo `build → build` blockers under `stacked-prs` and `cherry-pick-ladder` (including `resolveNeedsCodeFrom` in `Tick`). When a team has an `In Review` workflow state, `CanonicalState` and `Tick` SHALL continue using it automatically; when absent, `Tick` MUST NOT emit a missing-state warning and SHALL set `HasOpenPR = true` on its working snapshot.

- **GIVEN** a fresh default-state Linear team without an `In Review` workflow state and a same-repo `build` issue `SHL-1` in `In Progress` with an open GitHub PR blocking `SHL-2` (`Todo`, `kind:build`) under `merge_mode: stacked-prs`
- **WHEN** `Tick` reconciles `SHL-1`'s open PR and evaluates the frontier
- **THEN** `Tick` leaves `SHL-1` in `In Progress` in Linear with zero missing-state warnings, sets `HasOpenPR = true` on its snapshot, classifies `SHL-1` into `BucketInReview` (counting against `review_cap`), and treats `SHL-2` as `BucketAIReady` with `SHL-1`'s branch in `needs_code_from`

#### R3: Derived Needs You From Unblocked Human `Todo`, Alert Comments & Optional Plain Label
`internal/linear` SHALL define a closed-set `AlertKind` named type (`AlertEscalated`, `AlertDrift`, `AlertFailClosed`, parsed by `ParseAlertKind`), shared canonical Plan Machine lifecycle comment prefixes (`DriftCommentPrefix`, `EscalatedCommentPrefix`, `MissingResultCommentPrefix`, `FailClosedCommentPrefix`, `RetryCommentPrefix`, `RetryHintCommentPrefix`, `DispatchedCommentPrefix`), `ActiveAlert(comments []Comment) (AlertKind, *Comment)`, and `HasNeedsAttentionLabel(labels []string) bool` (case-insensitive ungrouped `needs-input` or `needs-you`). For every non-terminal, non-container, non-`Backlog` issue, `ComputeFrontierWithOptions` MUST classify the issue into `BucketHITLActionable` (`HumanFrontier`) when ANY of these hold: (a) a `Canceled`/`Duplicate` blocker exists (fail-closed), (b) legacy `CanonicalState == StateNeedsInput`, (c) `ActiveAlert(iss.Comments)` is non-empty, (d) `HasNeedsAttentionLabel(iss.Labels)` is true, (e) unblocked `ActorHuman` (`decision`/`gate`) in `Todo`/`Ready`, or (f) unblocked `build` under `authority: explore`. Chronologically newer clear comments (`Retry requested`, `Retry hint:`, `Dispatched in `) MUST supersede earlier alert comments so retried/dispatched issues return to normal classification. Alerted `In Progress` issues MUST NOT occupy `Running` capacity or block `HITLQuiescent`.

- **GIVEN** a fresh default-state Linear team where `SHL-1` (`kind:decision`, `Todo`, unblocked), `SHL-2` (`kind:build`, `In Progress`, latest lifecycle comment `"Escalated by Plan Machine: ..."`), and `SHL-3` (`kind:research`, `Todo`, plain label `"needs-you"`) are open
- **WHEN** `ComputeFrontier` runs
- **THEN** `SHL-1`, `SHL-2`, and `SHL-3` all classify into `BucketHITLActionable` (`HumanFrontier`), `Running` is empty, and `HITLQuiescent` is `true`
- **AND** once a newer `"Retry requested."` or `"Retry hint: ..."` comment is added to `SHL-2` and its state is `Todo`, `ActiveAlert` returns empty and `SHL-2` classifies into `BucketAIReady`

### Plan Machine Execution & Retry (`internal/planmachine`, `api`, `cmd/grid`)

#### R4: Retire `Needs Input` Transitions in `Tick`, `BlockerCard` & Prompt
`planmachine.Tick` MUST NEVER require or transition issues to `linear.StateNeedsInput`. Stage 3 MUST NOT mutate Linear state for unblocked human `decision`/`gate` issues (they remain in `Todo`/`Ready` and are already derived as `BucketHITLActionable` for `notifyHuman` and `HITLQuiescent`). All escalation, drift-pause, and fail-closed paths in `Tick` SHALL call an idempotent comment-flagging helper (`flagIssueAlert`) that posts the structured Plan Machine alert comment once (skipping if `ActiveAlert` is already set or the issue is in legacy `StateNeedsInput`), updates the in-memory `g.Issues[idx].Comments`, records the `Action`, and leaves Linear workflow state unchanged. Stage 2 MUST still verify `PRMerged` → `Done` even on alerted `In Progress`/`In Review` builds, MUST skip re-escalating or auto-merging alerted issues, MUST skip crash-recovery claim repair and `retryKindFor` on alerted/labeled issues, and MUST auto-recover stale missing-result alerts (`isStaleMissingResultAlert`) across `Ready`, `In Progress`, and legacy `Needs Input`. `blockerType` in `blocker.go` MUST classify `BlockerUpstreamDrift` using `ActiveAlert == AlertDrift` regardless of whether `CanonicalState` is `StateNeedsInput`. `prompt.go`, `answer.go` (`MissingStateError`), `cmd/grid/plan.go` (`init`), and `cmd/grid/plan_tick.go` help strings MUST reflect default states and derived Needs You.

- **GIVEN** a fresh default-state Linear team with zero custom states (`Backlog`, `Todo`, `In Progress`, `Done`, `Canceled`, `Duplicate`)
- **WHEN** `Tick` runs across AI dispatch, open PR, merged PR, unblocked human decision/gate, upstream drift, wrong-base PR, closed PR, missing-result escalation, delayed-result recovery, orphan `In Progress`, and `Canceled` blocker
- **THEN** `Tick` issues zero `UpdateIssueState` calls targeting `Needs Input` or `In Review`, emits zero missing-state warnings, flags each failure idempotently with one escalation/drift/fail-closed comment (no duplicates on repeat ticks), auto-completes merged PRs and delayed-result recoveries, and enters `HITLQuiescent` cleanly

#### R5: Durable Alert Clearing on `grid plan retry` & Derived `In Review` in HTTP API
`Server.handlePlanRetry` (`POST /api/plans/{id}/issues/{key}/retry` in `app/backend/api/plans_sole_writer.go`) MUST always post a recognized retry clear comment — `"Retry hint: " + hint` when `hint` is non-empty, or `"Retry requested."` when `hint` is empty — before moving the issue to `Ready`/`Todo`, returning `HintCommentID` only when a user hint was supplied. `app/backend/api/plans_view.go` MUST derive `OpenPRKeys` from `s.planPRs()` for `build` issues in `In Progress` and pass them via `linear.ComputeFrontierWithOptions` (never mutating cached `*linear.PlanGraph`) so `GET /api/plans` and `GET /api/plans/{id}` accurately report `BucketInReview` and `counts.in_review` on default-state teams.

- **GIVEN** an AI build issue in `In Progress` flagged with `"Escalated by Plan Machine: PR #9 closed without merging."` on a default-state team
- **WHEN** a user calls `POST /api/plans/{id}/issues/{key}/retry` with an empty hint
- **THEN** the server posts `"Retry requested."` to Linear and transitions the issue to `Todo`, clearing `ActiveAlert` so the next `Tick` sees `BucketAIReady` and dispatches a fresh attempt

### Native Project Milestones & `related` Issue Relations (`internal/linear`, `api`)

#### R6: Fetch Linear Project Milestones Into `PlanGraph` & API
`internal/linear` SHALL define `ProjectMilestone{ID, Name, Description, TargetDate, SortOrder}`, add `Milestones []ProjectMilestone` (`json:"milestones,omitempty"`) to `PlanGraph`, and add `MilestoneID string` (`json:"milestone_id,omitempty"`) and `MilestoneName string` (`json:"milestone_name,omitempty"`) to `Issue`. `Client.GetProjectGraph` SHALL fetch project milestones via `projectMilestones(first: 50) { nodes { id name description targetDate sortOrder } }`, sort them deterministically by `(SortOrder, Name, ID)`, and populate `PlanGraph.Milestones`. `fetchProjectIssuesPage`, `GetIssue`, and `CreateIssue` SHALL select `projectMilestone { id name }` and map them onto `Issue`. `api/plans_view.go` SHALL expose `milestones` on `planDetail` and `milestone_id` / `milestone_name` on `planIssueView`.

- **GIVEN** a Linear Project with two milestones (`sortOrder: 2.0` `"Wave 2"` and `sortOrder: 1.0` `"Wave 1"`) and an issue linked to `"Wave 1"`
- **WHEN** `Client.GetProjectGraph` and `GET /api/plans/{id}` run
- **THEN** `PlanGraph.Milestones` and `planDetail.Milestones` list `"Wave 1"` before `"Wave 2"` with ID, name, description, target date, and sort order, and the issue carries `MilestoneID` and `MilestoneName` for `"Wave 1"`

#### R7: Fetch Symmetric `related` Relations Separately From `blocks`
`linear.Issue` SHALL carry `Related []string` (`json:"related,omitempty"`) and `RelatedRelationIDs []RelationRef` (`json:"related_relations,omitempty"`). `rawIssue.toIssue()` SHALL parse `type == "related"` (case-insensitive) from BOTH `relations` (`relatedIssue`) and `inverseRelations` (`issue`), deduplicating by target identifier into sorted `Issue.Related` and preserving `RelationRef` entries in `Issue.RelatedRelationIDs`. `related` relations MUST NEVER populate `Blocks` or `BlockedBy`, MUST NEVER block execution in `ComputeFrontier`, MUST NEVER contribute to `unlock_count`, and MUST NEVER trigger fail-closed `Canceled` blocker escalations even when the related issue is `Canceled`/`Duplicate`. `api/plans_view.go` SHALL expose `related` on `planIssueView`.

- **GIVEN** issue `SHL-1` with a `blocks` edge to `SHL-2`, a `related` edge to `SHL-3` (in `Backlog`), and an inverse `related` edge from `SHL-4` (`Canceled`)
- **WHEN** `rawIssue.toIssue()` parses the relations and `ComputeFrontier` evaluates `SHL-1`
- **THEN** `SHL-1.Blocks` contains only `["SHL-2"]`, `SHL-1.Related` contains `["SHL-3", "SHL-4"]`, `SHL-1.BlockedBy` is empty, `SHL-1` classifies as `BucketAIReady` (not blocked or fail-closed), and `SHL-1`'s `UnlockCount` counts only `SHL-2`

### Documentation & Completion Tests

#### R8: Update Plan Machine Spec & `grid skill plan`
`docs/specs/plan-to-plan/spec-plan-machine.md`, `app/backend/cmd/grid/skill/plan.md`, and `docs/site/skill/plan.md` (kept byte-identical and within `skillTopicLineBudget`) SHALL be updated to document: default Linear workflow states only (`Backlog`, `Todo`, `In Progress`, `Done`, `Canceled`/`Duplicate`), optional `In Review` with open-PR derivation fallback, retirement of `Needs Input` from `plan init` and `Tick`, derived Needs You (unblocked human `Todo` + escalation/drift/fail-closed comments or optional plain label, cleared by `plan retry`), native Project Milestones, and `blocks` vs `related` relation types. `app/backend/cmd/grid/skill_test.go` (`TestPlanTopicRules`) SHALL assert coverage of these updated contracts.

- **GIVEN** `app/backend/cmd/grid/skill/plan.md` and `docs/site/skill/plan.md`
- **WHEN** `just test-backend` runs `cmd/grid` skill tests
- **THEN** `TestSkillTopicsMatchCanonical`, line-budget checks, and `TestPlanTopicRules` all pass

#### R9: Go Unit & Fake-Linear Integration Tests
Go unit tests and fake-Linear integration tests across `internal/linear`, `internal/planmachine`, `api`, and `cmd/grid` MUST verify: a fresh default-state Linear team with zero custom states (`plan init`, `FindStateID`, full multi-pass `Tick` lifecycle, `handlePlanRetry`, and `/api/plans` derived `In Review`), Project Milestones parsing/ordering, `blocks` vs `related` parsing and non-blocking frontier classification, derived Needs You (unblocked human `Todo`, alert comments, retry clear, plain label, legacy `Needs Input`), and `just lint` + `just test-backend` green.

- **GIVEN** the updated backend packages
- **WHEN** `just lint` and `just test-backend` run
- **THEN** all unit, fake-Linear integration, and exhaustive-switch lint checks pass with zero failures

### Non-Goals
- Composable `grid plan` mutation CLI verbs (`project create`, `milestone create/assign`, `issue duplicate/supersede`, `issue relate`) — owned by `SHL-190`.
- 3-layer frontend Plan DAG Tab UI (`Milestone → Parent → Leaf`), inspector `related` links UI, and single-issue state picker — owned by `SHL-191`.
- Replacing `kind` labels with the 5 execution modes (`fab|code|agent|operator|human`) and claim/report CLI — owned by `SHL-193`.

### Design Decisions

#### Comment-Flagged Derived Needs You Without Workflow State Mutation
**Decision**: Keep escalated/drifted/fail-closed AI issues in their existing built-in Linear workflow state (`In Progress`, `In Review`, or `Todo`) and flag them idempotently via structured Plan Machine alert comments (`ActiveAlert`), cleared durably by `Retry requested.` / `Retry hint:` / `Dispatched in ` comments.
**Why**: Eliminates custom Linear workflow states (`Needs Input`), avoids extra Linear writes, persists alert state durably in Linear (Constitution II), allows Stage 2 to still auto-complete if a drifted/wrong-base PR is manually merged on GitHub, and ensures alerted `In Progress` issues do not consume worker slots because `ComputeFrontier` routes them to `HumanFrontier` instead of `Running`.
**Rejected**: Transitioning escalated AI issues to a custom `Needs Input` state (breaks fresh default Linear workspaces without admin schema edits) or storing alert flags in a local Grid database (violates Constitution II and Plan Machine's single-canonical-state principle).
*Introduced by*: 261231-7ih7-default-linear-states-milestones-related

#### Non-Mutating Derived `In Review` via `FrontierOptions` and `Issue.HasOpenPR`
**Decision**: Support derived `In Review` through both `Issue.HasOpenPR` (set by `Tick` on its private snapshot when a team has no `In Review` state and GitHub reports `PROpen`) and `FrontierOptions.OpenPRKeys` (passed by `api/plans_view.go` from `prstatus` without mutating `HostCache`'s shared `*PlanGraph`).
**Why**: Preserves full `BucketInReview`, `review_cap`, `stacked-prs`, and `cherry-pick-ladder` behavior on fresh default-state Linear teams without writing custom states to Linear or introducing data races on `HostCache`.
**Rejected**: Mutating the cached `*PlanGraph` in HTTP handlers (unsafe under concurrent reads) or requiring Linear's optional `In Review` state (breaks fresh default teams).
*Introduced by*: 261231-7ih7-default-linear-states-milestones-related

### Deprecated Requirements

#### Provisioning and Requiring Custom `Needs Input` Workflow State
**Reason**: Fresh Linear teams connected via OAuth have only the 6 built-in states (`Backlog`, `Todo`, `In Progress`, `Done`, `Canceled`, `Duplicate`); requiring team-admin `workflowStateCreate` mutations blocks zero-config onboarding (SHL-150).
**Migration**: `EnsureTeamSchema` no longer creates `Needs Input`, and `Tick` derives Needs You from unblocked human `Todo` issues plus structured Plan Machine alert comments (or optional plain `needs-input`/`needs-you` label). Legacy issues already in `Needs Input` remain readable and actionable in `ComputeFrontier`.

## Tasks

### Phase 1: Linear Types, Parsing, Schema & GraphQL (`internal/linear`)

- [x] T001 Extend `app/backend/internal/linear/types.go` with `AlertKind` closed-set type + constants (`AlertEscalated`, `AlertDrift`, `AlertFailClosed`), canonical Plan Machine lifecycle comment prefix constants, `ProjectMilestone`, `PlanGraph.Milestones`, and `Issue` fields (`MilestoneID`, `MilestoneName`, `Related`, `RelatedRelationIDs`, `HasOpenPR`) <!-- R1, R2, R3, R6, R7 -->
- [x] T002 Implement `ParseAlertKind`, `ActiveAlert`, and `HasNeedsAttentionLabel` in `app/backend/internal/linear/parse.go`, and update `EnsureTeamSchema` (retire `Needs Input` creation), `FindStateID` (built-in type fallback excluding specialized states), `lookupProject` (`projectMilestones`), and `rawIssue` / `fetchProjectIssuesPage` / `GetIssue` / `CreateIssue` (`projectMilestone` + symmetric `related` relations) in `app/backend/internal/linear/client.go` <!-- R1, R3, R6, R7 -->
- [x] T003 Update `app/backend/internal/linear/frontier.go` with `FrontierOptions` / `ComputeFrontierWithOptions`, derived Needs You (`ActiveAlert`, `HasNeedsAttentionLabel`, unblocked human `Todo`, fail-closed `Canceled` blockers, legacy `Needs Input`), derived `In Review` (`isEffectivelyInReview` across classification and `blockerSatisfied`), and strict isolation of `Related` from blocking/`unlock_count` <!-- R2, R3, R7 --> <!-- rework: export IsAttentionFlagged and IsEffectivelyInReview from internal/linear to eliminate duplicated helpers in planmachine/tick.go -->

### Phase 2: Plan Machine Tick, Blocker Cards & API Wiring (`internal/planmachine`, `api`, `cmd/grid`)

- [x] T004 Update `app/backend/internal/planmachine/types.go`, `app/backend/internal/planmachine/tick.go`, `app/backend/internal/planmachine/blocker.go`, `app/backend/internal/planmachine/answer.go`, and `app/backend/internal/planmachine/prompt.go`: re-export/reuse shared `linear` comment prefix constants, retire Stage 3 `Needs Input` promotion and all `transitionIssue(..., StateNeedsInput, ...)` calls in favor of idempotent `flagIssueAlert`, set `HasOpenPR` when team lacks `In Review` and use effective `In Review` in `resolveNeedsCodeFrom`, keep `PRMerged` and stale missing-result recovery working on alerted issues, skip repair/retry on alerted/labeled issues, update `blockerType` drift detection via `ActiveAlert`, and refresh `MissingStateError`/prompt text <!-- R2, R3, R4 --> <!-- rework: reuse linear.IsAttentionFlagged/IsEffectivelyInReview, default zero timestamps in flagIssueAlert to env.now(), add ClearQueueForFrontier helper -->
- [x] T005 Update `app/backend/api/plans_view.go` (pass `OpenPRKeys` from `prstatus` to `ComputeFrontierWithOptions` without mutating cached `PlanGraph`; expose `milestones`, `milestone_id`, `milestone_name`, and `related`), `app/backend/api/plans_sole_writer.go` (`handlePlanRetry` always posts a retry clear comment before moving to `Ready`/`Todo`), and `app/backend/cmd/grid/plan.go` / `app/backend/cmd/grid/plan_tick.go` CLI help text <!-- R1, R2, R5, R6, R7 --> <!-- rework: pass board.frontier to ClearQueueForFrontier in plans_view.go and use classifyPlanWithPRs in plans_execution_host.go -->

### Phase 3: Tests — Unit & Fake-Linear Integration

- [x] T006 [P] Add and update Go unit tests in `app/backend/internal/linear/parse_test.go`, `app/backend/internal/linear/client_test.go`, and `app/backend/internal/linear/frontier_test.go` covering `ParseAlertKind`, `ActiveAlert` chronology + clear comments, `HasNeedsAttentionLabel`, `EnsureTeamSchema` with zero custom states, `FindStateID` default/type-fallback rules, `projectMilestones` sorting, symmetric `related` vs `blocks` parsing, derived Needs You, derived `In Review` + `stacked-prs` satisfaction, and non-blocking `related` classification <!-- R1, R2, R3, R6, R7, R9 -->
- [x] T007 [P] Add and update Go unit and fake-Linear integration tests in `app/backend/internal/planmachine/tick_test.go`, `app/backend/internal/planmachine/tick_retry_test.go`, `app/backend/internal/planmachine/blocker_test.go`, `app/backend/internal/planmachine/notify_test.go`, `app/backend/api/plans_test.go`, and `app/backend/api/plans_sole_writer_test.go` covering a full fresh default-state Linear team with zero custom states (no `Needs Input`, no `In Review`), idempotent comment escalation, `PRMerged` & delayed-result recovery on alerted issues, `handlePlanRetry` clear comment with and without hint, derived `In Review` via `prstatus`, Milestones + `related` API exposure, and legacy `Needs Input` backward compatibility <!-- R2, R3, R4, R5, R6, R7, R9 --> <!-- rework: add manual-merge PRMerged test on already-alerted PR, ClearQueueForFrontier parity test, and execution-host derived In Review test -->

### Phase 4: Spec, Skill Docs & Verification

- [x] T008 Update `docs/specs/plan-to-plan/spec-plan-machine.md`, `app/backend/cmd/grid/skill/plan.md`, `docs/site/skill/plan.md` (byte-identical and within `skillTopicLineBudget`), and `app/backend/cmd/grid/skill_test.go` (`TestPlanTopicRules`) for default Linear states, derived Needs You alerts, derived `In Review`, Milestones, and `blocks` vs `related` links <!-- R8 -->
- [x] T009 Run `just lint` and `just test-backend` (including `-race` on touched packages) and fix any lint, exhaustive-switch, or test issues <!-- R9 --> <!-- rework: re-verify after Cycle 1 fixes -->

## Execution Order

- T001 blocks T002, T003, T004, T005
- T002 and T003 block T004, T005, and T006
- T004 and T005 block T007
- T006, T007, and T008 can proceed in parallel once their code dependencies complete; T009 runs last

## Acceptance

### Functional Completeness

- [x] A-001 R1: `EnsureTeamSchema` and `EnsurePlanSchema` provision only `kind` labels (and `project:plan` label) with zero `workflowStateCreate` calls, and `FindStateID` resolves built-in states on fresh default Linear teams while returning `false` for absent optional/legacy states
- [x] A-002 R2: Open GitHub PR state derives `BucketInReview` on teams without an `In Review` state across `Tick` (`HasOpenPR`), `ComputeFrontierWithOptions` (`OpenPRKeys`), `Capacity` (`review_cap`), `blockerSatisfied`, and `resolveNeedsCodeFrom`, while teams with `In Review` continue using it automatically
- [x] A-003 R3: `ComputeFrontier` derives `BucketHITLActionable` (Needs You) from unblocked human `Todo` issues, fail-closed `Canceled`/`Duplicate` blockers, active Plan Machine alert comments (`ActiveAlert`), optional plain `needs-input`/`needs-you` labels, `authority: explore` builds, and legacy `Needs Input`, clearing alert comments when superseded by retry/dispatch comments
- [x] A-004 R4: `Tick` executes end-to-end on a fresh default-state team with zero `Needs Input` state writes, flagging escalations/drift/fail-closed idempotently via comment and preserving `PRMerged` completion, stale missing-result recovery, and `BlockerUpstreamDrift` card typing
- [x] A-005 R5: `handlePlanRetry` always posts a retry clear comment (`Retry hint: ...` or `Retry requested.`) before moving to `Todo`/`Ready`, and `api/plans_view.go` derives `In Review` from `prstatus` without mutating cached `PlanGraph`
- [x] A-006 R6: `PlanGraph.Milestones` (sorted by `(SortOrder, Name, ID)`), `Issue.MilestoneID`/`MilestoneName`, and `GET /api/plans/{id}` carry native Linear Project Milestones
- [x] A-007 R7: `Issue.Related` and `Issue.RelatedRelationIDs` parse symmetric `related` links from both `relations` and `inverseRelations`, exposed on `GET /api/plans/{id}`, strictly separate from `Blocks`/`BlockedBy`
- [x] A-008 R8: `docs/specs/plan-to-plan/spec-plan-machine.md`, `app/backend/cmd/grid/skill/plan.md`, and `docs/site/skill/plan.md` are updated, byte-identical, within line budget, and verified by `TestPlanTopicRules`

### Behavioral Correctness

- [x] A-009 R3: Alerted `In Progress` AI issues route to `HumanFrontier` (not `Running`), so they neither consume `MaxWorkers` capacity nor prevent `HITLQuiescent`
- [x] A-010 R7: A `related` link to an incomplete or `Canceled`/`Duplicate` issue never blocks dispatch, never increments `unlock_count`, and never triggers fail-closed `Canceled` escalation

### Removal Verification

- [x] A-011 R1: `workflowStateCreate` for `Needs Input` is removed from `EnsureTeamSchema` and `Tick` contains zero `UpdateIssueState` transitions targeting `linear.StateNeedsInput`

### Scenario Coverage

- [x] A-012 R9: Fake-Linear integration test exercises a full multi-pass `Tick` + `handlePlanRetry` + `/api/plans` lifecycle on a fresh default-state Linear team with zero custom states, Milestones, `blocks` vs `related` links, and derived Needs You

### Edge Cases & Error Handling

- [x] A-013 R4: Repeat `Tick` passes on an already-escalated or drifted issue post zero duplicate comments; merging a drifted/wrong-base PR on GitHub still transitions the issue to `Done`; delayed `## Result` clears a stale missing-result alert regardless of `Todo`/`In Progress`/`Needs Input` state
- [x] A-014 R1: Legacy Linear workspaces that still have issues in a `Needs Input` workflow state continue surfacing them in `HumanFrontier` and `ClearQueue` without regression

### Code Quality

- [x] A-015 Pattern consistency: New code follows surrounding Go naming, error-handling, and test patterns with no comment narration
- [x] A-016 No unnecessary duplication: Plan Machine comment prefixes and alert-chronology logic are defined once in `internal/linear` and reused by `internal/planmachine`
- [x] A-017 Closed-set enum discipline: `AlertKind` is a named type with constants, `ParseAlertKind`, and exhaustive switches passing `just lint` (`exhaustive` + `exhaustiveguard`)
- [x] A-018 Disposable daemon: Derived Needs You and derived `In Review` are computed fresh from Linear + GitHub truth with zero local alert persistence and zero mutation of `HostCache` shared graphs
- [x] A-019 Verification green: `just lint` and `just test-backend` pass with zero errors

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/backend/internal/planmachine/types.go:44` (`ActionPromoteHITL`) — no production code in `Tick` emits `ActionPromoteHITL` after retiring Stage 3 `Needs Input` promotion (only referenced as a render fixture in `app/backend/cmd/grid/plan_tick_test.go:29`).
- `app/backend/internal/linear/types.go:325-326` (`SchemaInitResult.CreatedStates`, `SchemaInitResult.ExistedStates`) — always empty now that `EnsureTeamSchema` issues zero workflow-state checks or mutations (retained only for JSON backward compatibility).

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Export `AlertKind` (`ParseAlertKind`) and shared Plan Machine comment prefix constants in `internal/linear`, re-exporting `DriftCommentPrefix` and `MissingResultCommentPrefix` as aliases in `internal/planmachine`. | Honors `code-quality.md` closed-set enum principle, avoids circular imports (`planmachine` imports `linear`), and preserves any existing references to `planmachine.DriftCommentPrefix` / `MissingResultCommentPrefix`. | S:90 R:95 A:95 D:95 |
| 2 | Confident | `handlePlanRetry` posts `"Retry requested."` when called without `--hint` and leaves `HintCommentID` empty in the response unless the caller supplied a non-empty hint. | Always clears active Plan Machine alert comments durably in Linear while keeping existing CLI/API receipt semantics for `HintCommentID` backward-compatible. | S:80 R:90 A:85 D:80 |
| 3 | Certain | `Client.GetProjectGraph` fetches `projectMilestones(first: 50)` inside the single-project lookup (`lookupProject` with `withMilestones: true`), sorting by `(SortOrder, Name, ID)`. | Adds minimal query complexity (`1 * 50`) with zero extra HTTP round-trips and gives deterministic ordering for downstream DAG and CLI consumers. | S:90 R:95 A:95 D:90 |

3 assumptions (2 certain, 1 confident, 0 tentative).
