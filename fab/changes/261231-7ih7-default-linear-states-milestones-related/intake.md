# Intake: Default Linear Workflow States, Derived Needs You, Milestones & Related Links

**Change**: 261231-7ih7-default-linear-states-milestones-related
**Created**: 2026-12-31

## Origin

> Issue Brief: SHL-189 — Default Linear workflow states, derived Needs You, Milestones & related links
> - Kind: `build`
> - Repo: `grid`
> - Issue URL: https://linear.app/shllai/issue/SHL-189/default-linear-workflow-states-derived-needs-you-milestones-and
>
> **Scheduling** — Keep in Backlog until Grid Client–Server Architecture finishes with SHL-179 merged and Done. Verify before starting.
>
> Update `internal/linear` and `internal/planmachine` to work out of the box with any fresh default Linear workspace per SHL-150:
>
> * **Default Linear states only:** Use Linear's built-in `Backlog`, `Todo`, `In Progress`, `Done`, and `Canceled`/`Duplicate` states (mapping `In Review` automatically if present, else deriving from open GitHub PR state). Retire the custom `Needs Input` workflow state requirement from `plan init` and `Tick`.
> * **Derived Needs You:** Derive the **Needs You** frontier in Grid from unblocked `human` issues in `Todo` plus stuck/escalated/drifted AI issues flagged via escalation comment (or optional plain label).
> * **Milestones & `related` links:** Extend Linear GraphQL queries and `PlanGraph` types to fetch native Linear Project Milestones and `related` issue relations separately from `blocks`.
>
> **Completion test:** Go unit + fake-Linear integration tests covering a fresh default-state Linear team with zero custom states, Milestones, `blocks` vs `related` classification, and derived Needs You.
>
> **In this PR** — Update the plan spec and grid skill plan for default states, derived alerts, milestones and relation types.

Verified scheduling precondition before starting: `SHL-179` (`58572407`) and direct upstream `SHL-184` (`febe9758`) are both merged on `main`. Design decisions from `SHL-150` (`## Decisions (continued) — Plan structure, default Linear states, work modes, dependencies & tooling`) and sibling issue boundaries (`SHL-190`, `SHL-191`, `SHL-193`) were verified against the live codebase before authoring this intake.

## Why

1. **Onboarding friction on fresh Linear workspaces:** Today `EnsureTeamSchema` (`grid plan init`) runs a `workflowStateCreate` mutation to provision a custom amber `Needs Input` workflow state, and `planmachine.Tick` transitions unblocked human issues, escalated AI issues, drift pauses, and fail-closed `Canceled`-blocker dependents into `Needs Input`. On any fresh Linear workspace connected via OAuth (SHL-184), teams without admin schema edits — or without running `plan init` first — fail with `missing workflow state "Needs Input"`, and teams without Linear's optional `In Review` state lose `BucketInReview`, `review_cap` backpressure, and `stacked-prs` / `cherry-pick-ladder` readiness.
2. **Derived Needs You belongs in Grid, not custom Linear workflow states:** Per SHL-150, Linear's built-in workflow states (`Backlog`, `Todo`, `In Progress`, `Done`, `Canceled`/`Duplicate`) are sufficient for canonical plan state. Human attention (**Needs You** / `HITL_ACTIONABLE`) is a derived frontier: unblocked `human` issues in `Todo` plus AI issues carrying an active escalation/drift/fail-closed comment (or optional plain `needs-input`/`needs-you` label).
3. **Foundation for 3-layer plans and non-blocking context links:** Downstream Grid Pages work (`SHL-190` composable CLI verbs and `SHL-191` 3-layer `Milestone → Parent → Leaf` DAG Tab) requires `PlanGraph` to carry native Linear Project Milestones and to fetch symmetric `related` issue relations separately from execution-gating `blocks` edges.

## What Changes

### 1. Default Linear Workflow States Only (`internal/linear`, `internal/planmachine`, `cmd/grid`)

- **Retire `Needs Input` provisioning in `EnsureTeamSchema` (`app/backend/internal/linear/client.go`):**
  - Remove the `workflowStateCreate` call for `StateNeedsInput` from `EnsureTeamSchema`. `EnsureTeamSchema` now provisions only the `kind` label group (`kind:build`, `kind:research`, `kind:prototype`, `kind:decision`, `kind:gate`), issuing **zero** workflow-state mutations.
  - Keep `SchemaInitResult.CreatedStates` / `ExistedStates` fields for JSON backward compatibility (`CreatedStates` stays empty). `EnsurePlanSchema` continues ensuring the workspace `plan` project label (`project:plan`).
  - Update `grid plan init` Cobra `Short` help (`app/backend/cmd/grid/plan.go`) and `grid plan tick` `Long` help (`app/backend/cmd/grid/plan_tick.go`) to drop the `Needs Input` state requirement.
- **Built-in state resolution in `TeamSchema.FindStateID` (`app/backend/internal/linear/client.go`):**
  - Exact case-insensitive name match first.
  - Transparent aliases: `Ready` ↔ `Todo`, `Canceled` ↔ `Cancelled`.
  - For built-in canonical states (`Backlog`, `Ready`/`Todo`, `In Progress`, `Done`, `Canceled`), fall back to matching by `WorkflowState.Type` (`backlog`, `unstarted`, `started`, `completed`, `canceled`), excluding specialized states (`Needs Input` for `unstarted`, `In Review` for `started`, `Duplicate` for `canceled`).
  - Never fall back by type for optional/legacy states (`In Review`, `Needs Input`, `Duplicate`) — if a team has no `In Review` state, `FindStateID("In Review")` returns `("", false)`.
- **Legacy `Needs Input` backward compatibility:**
  - `CanonicalState("Needs Input", ...)` continues returning `StateNeedsInput`, and `ComputeFrontier` continues routing legacy `StateNeedsInput` issues to `BucketHITLActionable` so existing workspaces with pre-existing `Needs Input` issues keep working smoothly.
  - `MissingStateError.Error()` (`app/backend/internal/planmachine/answer.go`) updates its hint text so it does not claim `plan init` creates custom states.
- **Derived `In Review` from open GitHub PR state:**
  - Add `HasOpenPR bool` (`json:"has_open_pr,omitempty"`) on `linear.Issue` and `FrontierOptions{OpenPRKeys map[string]bool}` with `ComputeFrontierWithOptions(g *PlanGraph, opts FrontierOptions) FrontierSummary` (keeping `ComputeFrontier(g)` calling `ComputeFrontierWithOptions(g, FrontierOptions{})`).
  - An issue is effectively `In Review` (`isEffectivelyInReview`) when:
    - `iss.CanonicalState == StateInReview`, OR
    - `iss.CanonicalState == StateInProgress && iss.Kind == KindBuild && (iss.HasOpenPR || opts.OpenPRKeys[iss.Identifier])` (and the issue has no active Needs You alert).
  - When a team lacks an `In Review` workflow state:
    - `Tick` Stage 2 sees `PROpen` (with valid base branch, not auto-merged), leaves Linear state in `In Progress` without emitting a missing-state warning, and sets `g.Issues[i].HasOpenPR = true` on its working snapshot.
    - `ComputeFrontier` classifies the issue into `BucketInReview` (`out.InReview`) with `Explanation{Why: "PR open and under review (derived from GitHub PR)", ...}`.
    - `blockerSatisfied` (`internal/linear/frontier.go`), `resolveNeedsCodeFrom` (`internal/planmachine/tick.go`), and `planmachine.Capacity` (`review_cap`) all use effective `In Review` so `stacked-prs`, `cherry-pick-ladder`, and `review_cap` work identically on fresh default-state teams.
  - When a team *does* have an `In Review` state, `Tick` continues transitioning `PROpen` builds to `In Review` (`ActionMarkInReview`) automatically.
  - In `app/backend/api/plans_view.go`, `classifyPlanWithPRs(g, openPRKeys)` computes open PR keys from `s.planPRs()` (`prstatus` snapshot, matching open PRs for `build` issues in `In Progress`) and passes them via `FrontierOptions` so `GET /api/plans` and `GET /api/plans/{id}` derive `BucketInReview` / `counts.in_review` without mutating the shared `HostCache` `*PlanGraph`.

### 2. Derived Needs You (`internal/linear`, `internal/planmachine`, `api/plans_sole_writer.go`)

- **Alert derivation helpers in `internal/linear` (`parse.go` / `frontier.go`):**
  - Define canonical Plan Machine comment prefixes (shared between `internal/linear` and `internal/planmachine`, avoiding duplicated magic strings):
    - Alert prefixes (activate derived Needs You):
      - `DriftCommentPrefix = "Upstream ## Result drift detected by Plan Machine:"` (`AlertDrift`)
      - `EscalatedCommentPrefix = "Escalated by Plan Machine:"` (`AlertEscalated`, which includes `MissingResultCommentPrefix`)
      - `FailClosedCommentPrefix = "Fail-closed by Plan Machine:"` (`AlertFailClosed`)
    - Clear/resolution prefixes (supersede any earlier alert comment):
      - `RetryCommentPrefix = "Retry requested"`
      - `RetryHintCommentPrefix = "Retry hint:"`
      - `DispatchedCommentPrefix = "Dispatched in "`
  - `ActiveAlert(comments []Comment) (AlertKind, *Comment)`: scans `comments` chronologically (`UpdatedAt`, tie-break `CreatedAt`, tie-break slice index for equal/zero timestamps) across alert and clear prefixes; returns the active alert iff the latest lifecycle comment is an alert prefix.
  - `HasNeedsAttentionLabel(labels []string) bool`: returns true if an issue carries an optional plain (ungrouped) label matching `needs-input` or `needs-you` (case-insensitive, trimmed).
  - Add `IssueAlert` / helper method on `Issue` (or evaluate directly in `ComputeFrontier`) so derived Needs You is always computed fresh from `PlanGraph` (never stored in a local DB).
- **Updated `ComputeFrontier` classification (`app/backend/internal/linear/frontier.go`):**
  - Terminal states (`Done`, `Canceled`, `Duplicate`), `CONTAINER` (parent with sub-issues), and `Backlog` take precedence unchanged (moving an escalated issue to `Backlog`, `Done`, or `Canceled` immediately clears it from Needs You).
  - Before classifying an issue as `BucketAIRunning` (`In Progress`), `BucketInReview` (`In Review`), `BucketBlocked`, or `BucketAIReady`:
    1. Check fail-closed `Canceled`/`Duplicate` blockers across open non-`Backlog` issues → `BucketHITLActionable` (`CanceledBlockers` populated).
    2. Check active derived Needs You signals:
       - Legacy `iss.CanonicalState == StateNeedsInput`, OR
       - `ActiveAlert(iss.Comments)` is non-empty (stuck/escalated/drifted/fail-closed AI issue), OR
       - `HasNeedsAttentionLabel(iss.Labels)` (optional plain `needs-input` / `needs-you` label).
       → classify into `BucketHITLActionable` (`HumanFrontier`), preserving `UnmetBlockers` if any, with clear `Reason` and `Explanation` (e.g. drift vs escalation vs label). Because alerted `In Progress` issues land in `HumanFrontier` instead of `Running`, they do not consume `MaxWorkers` capacity and correctly contribute to `HITLQuiescent`.
    3. Otherwise `In Progress` → `BucketInReview` (if effectively in review via `HasOpenPR`/`OpenPRKeys`) or `BucketAIRunning`; `In Review` → `BucketInReview`.
    4. For `Todo`/`Ready`: unmet blockers → `BucketBlocked`; unblocked `ActorHuman` (`decision`/`gate`) → `BucketHITLActionable` (directly from `Todo`, no state transition needed!); unblocked `build` under `authority: explore` → `BucketHITLActionable`; remaining unblocked AI issues → `BucketAIReady`.
- **Retire `StateNeedsInput` transitions in `Tick` (`app/backend/internal/planmachine/tick.go`):**
  - **Stage 3 (`PROMOTE`):** Remove the `transitionIssue(..., linear.StateNeedsInput, ...)` loop. Unblocked `human` issues remain in `Todo`/`Ready` in Linear and are already in `HumanFrontier` (`BucketHITLActionable`); `notifyHuman` in Stage 6 continues sending deduped notifications and setting `HITLQuiescent`.
  - **Escalations, drift pauses, and fail-closed comments:** Introduce `flagIssueAlert(idx int, comment string, kind ActionKind, detail, prURL, tabURL string) bool`:
    - Idempotent: if `iss` already has an active alert (`linear.ActiveAlert(iss.Comments)` non-empty) or is in legacy `StateNeedsInput`, do not re-post a duplicate comment or repeat the action.
    - Posts `comment` via `env.Linear.CreateComment` (unless `DryRun`), appends the new `linear.Comment` to `g.Issues[idx].Comments` in memory so Stages 4–6 of the same pass immediately classify it as `BucketHITLActionable`, records the `Action` (`ActionDriftPause`, `ActionEscalate`, or `ActionFailClosed`), and sets `res.Changed = true`.
    - Issues **zero** `UpdateIssueState` calls to `Needs Input`; the issue stays in its existing built-in Linear state (`In Progress`, `In Review`, or `Todo`).
  - **Stage 2 interactions with alerted issues:**
    - Crash-recovery claim repair (`iss.CanonicalState == StateReady && ...`) skips issues with an active alert or attention label (`!isAttentionFlagged(*iss)`).
    - `retryKindFor` skips issues with an active alert or attention label until explicitly retried.
    - `isStaleMissingResultAlert` matches `research`/`prototype` issues in `StateReady`, `StateInProgress`, OR legacy `StateNeedsInput` whose `ActiveAlert(iss.Comments)` is `MissingResultCommentPrefix` (and `iss.Result` does not predate the alert), transitioning them to `Done` once the delayed `## Result` arrives and the worker finishes.
    - For `In Progress` / `In Review` issues that already carry an active alert: Stage 2 STILL checks `PRMerged` first (so a human manually merging a drifted/wrong-base PR on GitHub automatically marks it `Done`!), and then skips re-escalating or auto-merging while the alert is active.
  - **`BlockerCard` classification (`app/backend/internal/planmachine/blocker.go`):**
    - Update `blockerType` so `BlockerUpstreamDrift` matches any AI issue in `HumanFrontier` with `ActiveAlert == AlertDrift` (not gated on `iss.CanonicalState == linear.StateNeedsInput`).
    - Update `latestPlanMachineComment` / `hasLatestDriftComment` to delegate to `linear.ActiveAlert`.
  - **Clearing alerts on `grid plan retry` (`app/backend/api/plans_sole_writer.go`):**
    - In `handlePlanRetry`, always post a retry clear comment: `"Retry hint: " + hint` when `hint` is non-empty, or `"Retry requested."` when `hint` is empty (so `ActiveAlert(iss.Comments)` clears durably in Linear even when retrying without a hint), then transition the issue to `Ready`/`Todo` via `MoveIssue` (which resolves to `Todo` on default teams).
    - Return `HintCommentID` when a user hint was supplied (keep existing receipt contract intact).
  - **Worker prompt (`app/backend/internal/planmachine/prompt.go`):**
    - Update the base-branch warning text from ``escalated to `Needs Input` `` to ``escalated to Needs You``.

### 3. Native Linear Project Milestones & `related` Issue Relations (`internal/linear`, `api/plans_view.go`)

- **New & extended types in `app/backend/internal/linear/types.go`:**
  ```go
  // ProjectMilestone is one native Linear Project Milestone grouping issues in a plan.
  type ProjectMilestone struct {
      ID          string  `json:"id"`
      Name        string  `json:"name"`
      Description string  `json:"description,omitempty"`
      TargetDate  string  `json:"target_date,omitempty"`
      SortOrder   float64 `json:"sort_order,omitempty"`
  }
  ```
  - On `PlanGraph`: add `Milestones []ProjectMilestone` (`json:"milestones,omitempty"`).
  - On `Issue`:
    - Add `MilestoneID string` (`json:"milestone_id,omitempty"`) and `MilestoneName string` (`json:"milestone_name,omitempty"`).
    - Add `Related []string` (`json:"related,omitempty"`) and `RelatedRelationIDs []RelationRef` (`json:"related_relations,omitempty"`).
    - Add `HasOpenPR bool` (`json:"has_open_pr,omitempty"`).
- **GraphQL queries & parsing in `app/backend/internal/linear/client.go`:**
  - Extend `lookupProject` (or `GetProjectGraph`'s project lookup) to query `projectMilestones(first: 50) { nodes { id name description targetDate sortOrder } }` and populate `PlanGraph.Milestones` sorted deterministically by `(SortOrder, Name, ID)`. (Keep complexity tiny: `first: 1` project × `first: 50` milestones.)
  - Extend `fetchProjectIssuesPage`, `GetIssue`, and `CreateIssue` GraphQL projections to select `projectMilestone { id name }` and map to `Issue.MilestoneID` / `Issue.MilestoneName`.
  - Extend `rawIssue.toIssue()` relation parsing:
    - Keep `rel.Type == "blocks"` populating `iss.Blocks`, `iss.BlockRelationIDs` (from `relations`), and `iss.BlockedBy` (from `inverseRelations`).
    - Parse `strings.EqualFold(rel.Type, "related")` symmetrically from **both** `relations` (`rel.RelatedIssue`) and `inverseRelations` (`rel.Issue`), deduplicating by target identifier into sorted `iss.Related` and recording `iss.RelatedRelationIDs`.
    - Strictly isolate `related` from `Blocks`/`BlockedBy`: `related` links never block execution, never affect `unlock_count`, and never trigger fail-closed `Canceled` checks even if the related issue is `Canceled`.
- **Expose Milestones & `related` additively in `app/backend/api/plans_view.go`:**
  - Add `Milestones []linear.ProjectMilestone` (`json:"milestones,omitempty"`) to `planDetail`.
  - Add `MilestoneID string` (`json:"milestone_id,omitempty"`), `MilestoneName string` (`json:"milestone_name,omitempty"`), and `Related []string` (`json:"related,omitempty"`) to `planIssueView`.

### 4. Documentation: Plan Spec & `grid skill plan`

- **Update `docs/specs/plan-to-plan/spec-plan-machine.md`:**
  - § 3.4 Stored Workflow States: document built-in Linear states only (`Backlog`, `Todo`, `In Progress`, `Done`, `Canceled`/`Duplicate`), optional `In Review` (mapped automatically if present, else derived from open GitHub PR state), and retirement of the custom `Needs Input` workflow state requirement.
  - § 3 / § 4: document native Linear Project Milestones (`Milestone → Parent → Leaf` structure — grouping only, no worker/completion rule), `blocks` vs `related` relation types (`blocks` gates execution; `related` is non-blocking context), and derived **Needs You** (`HITL_ACTIONABLE`) from unblocked `human` issues in `Todo` plus escalation/drift/fail-closed comments (or optional plain `needs-input`/`needs-you` label) cleared via `grid plan retry`.
  - § 7.2 CLI table: update `grid plan init` description (label groups + `plan` project label, zero custom states).
- **Update `app/backend/cmd/grid/skill/plan.md` AND `docs/site/skill/plan.md` (kept byte-identical and within `skillTopicLineBudget`):**
  - Update drafting / workflow states / upstream drift / gate rejection / `plan init` sections to reflect default Linear workflow states only, derived Needs You alerts (escalation comment or optional plain label), derived `In Review` fallback, Milestones, and `blocks` vs `related` links.
  - Update `app/backend/cmd/grid/skill_test.go` (`TestPlanTopicRules`) to verify coverage of default states, derived Needs You, Milestones, and `blocks` vs `related`.

### 5. Completion Test Coverage

- **Go unit tests (`internal/linear`, `internal/planmachine`, `api`):**
  - `EnsureTeamSchema` on a fresh default-state Linear team (`Backlog`, `Todo`, `In Progress`, `Done`, `Canceled`, `Duplicate` — zero custom states): creates only `kind` labels, makes zero `workflowStateCreate` calls.
  - `FindStateID` on fresh default states, renamed states by `type`, `Ready`↔`Todo`, `Canceled`↔`Cancelled`, and returning `false` for absent `In Review`/`Needs Input`.
  - `GetProjectGraph` & `GetIssue` fake-Linear GraphQL tests parsing `projectMilestones` (sorted by `sortOrder`), `issue.projectMilestone`, and `blocks` vs `related` relations (both `relations` and `inverseRelations`, deduplicated and sorted).
  - `ComputeFrontier` / `ComputeFrontierWithOptions`:
    - Unblocked `human` (`decision`/`gate`) in `Todo` → `BucketHITLActionable` (`Needs You`) directly.
    - Blocked `human` in `Todo` → `BucketBlocked`.
    - AI issue with active `Escalated by Plan Machine:`, `DriftCommentPrefix`, or `Fail-closed by Plan Machine:` comment (in `Todo`, `In Progress`, or `In Review`) → `BucketHITLActionable`; cleared after `Retry requested.` / `Retry hint:` / `Dispatched in ` comment → returns to normal bucket (`AI_READY` / `AI_RUNNING`).
    - AI issue with optional plain `needs-input` or `needs-you` label → `BucketHITLActionable`.
    - Legacy `Needs Input` workflow state still maps to `BucketHITLActionable`.
    - Derived `In Review` from `HasOpenPR` / `FrontierOptions.OpenPRKeys` on a team without `In Review` state: classifies into `BucketInReview`, enforces `review_cap`, and satisfies same-repo `build → build` under `stacked-prs` / `cherry-pick-ladder`.
    - `related` links (including to an open or `Canceled` issue) never block dispatch, never add to `unlock_count`, and never trigger fail-closed `Canceled` escalation.
- **Fake-Linear integration tests (`internal/planmachine`, `api`):**
  - Full multi-pass `Tick` lifecycle on a **fresh default-state Linear team with zero custom states** (`Backlog`, `Todo`, `In Progress`, `Done`, `Canceled`, `Duplicate` — no `Needs Input` and no `In Review`):
    - Dispatches AI `build` (`Todo` → `In Progress`), derives `In Review` on open PR (unblocking same-repo stacked build + enforcing `review_cap`), merges PR → `Done`, surfaces unblocked `decision`/`gate` in `Todo` as Needs You + `HITLQuiescent` without writing `Needs Input`, escalates stuck/drifted/wrong-base/closed-PR/missing-result/canceled-blocker issues via comment idempotently (zero duplicate comments on repeat ticks, zero `Needs Input` transitions), auto-recovers stale missing-result alert on delayed `## Result`, and retries cleanly via `handlePlanRetry` posting the clear comment and moving to `Todo`.
  - Update existing `tick_test.go`, `client_test.go`, `blocker_test.go`, `plans_test.go`, `plans_sole_writer_test.go`, and `skill_test.go` assertions to match the new default-state contract while keeping legacy `Needs Input` compatibility tests covered.

## Affected Memory

- `hexokit/plan-machine`: (modify) Update schema provisioning (`EnsureTeamSchema` no longer creates `Needs Input`), default-state `FindStateID`, derived `In Review` from open GitHub PR state, derived **Needs You** from unblocked human `Todo` issues + active Plan Machine alert comments / optional plain label (`needs-input`/`needs-you`), idempotent comment-only `Tick` escalation, `handlePlanRetry` clear comments, and `PlanGraph` Milestones + `related` issue relations.
- `hexokit/api-and-sockets`: (modify) Document additive `milestones`, `milestone_id`/`milestone_name`, and `related` fields on `GET /api/plans/{id}`, derived `In Review` via `prstatus` on teams without an `In Review` state, and `POST /api/plans/{id}/issues/{key}/retry` posting a retry clear comment.

## Impact

- **Backend packages:**
  - `app/backend/internal/linear/` (`types.go`, `parse.go`, `client.go`, `frontier.go`, plus `*_test.go`)
  - `app/backend/internal/planmachine/` (`types.go`, `tick.go`, `blocker.go`, `answer.go`, `prompt.go`, plus `*_test.go`)
  - `app/backend/api/` (`plans_view.go`, `plans_sole_writer.go`, `plans.go`, plus `plans*_test.go`)
  - `app/backend/cmd/grid/` (`plan.go`, `plan_tick.go`, `skill/plan.md`, `skill_test.go`, plus `plan*_test.go`)
- **Docs:**
  - `docs/specs/plan-to-plan/spec-plan-machine.md`
  - `docs/site/skill/plan.md` (canonical mirror of `app/backend/cmd/grid/skill/plan.md`)
- **Out of scope (owned by downstream Grid Pages issues):**
  - `SHL-190`: New composable `grid plan` CLI commands (`project create`, `milestone create/assign`, `issue duplicate/supersede`, `issue relate`).
  - `SHL-191`: 3-layer frontend Plan DAG Tab UI (`Milestone → Parent → Leaf`), inspector `related` UI, and single-issue state picker.
  - `SHL-193`: Replacing `kind` labels with the 5 execution modes (`fab|code|agent|operator|human`) and claim/report CLI.
- **No frontend visual changes** — all API additions (`milestones`, `milestone_id`, `milestone_name`, `related`) are strictly additive JSON fields, existing `bucket` / `counts` contracts are unchanged, and `parsePlanTargetState` retains backwards-compatible acceptance of `"Needs Input"` for legacy teams.

## Open Questions

None — all design points are settled by `SHL-189`, `SHL-150`, and existing codebase conventions.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | `EnsureTeamSchema` (`grid plan init`) stops creating or requiring the custom `Needs Input` workflow state and provisions only `kind` labels (plus workspace `plan` project label in `EnsurePlanSchema`). | Explicitly required by SHL-189 and SHL-150 ("Retire the custom `Needs Input` workflow state requirement from `plan init` and `Tick`"). | S:95 R:90 A:95 D:95 |
| 2 | Certain | Keep read-side backwards compatibility for legacy `Needs Input` workflow state (`CanonicalState`, `ComputeFrontier`, `parsePlanTargetState`) while `Tick` never requires or transitions to `Needs Input`. | Existing connected Linear workspaces (including `SHL`) may still contain issues in `Needs Input`; preserving read compatibility prevents regressions while fresh workspaces work with zero custom states. | S:85 R:95 A:90 D:90 |
| 3 | Confident | Escalated/drifted/fail-closed AI issues remain in their existing built-in Linear workflow state (`In Progress`, `In Review`, or `Todo`) and are flagged idempotently via structured Plan Machine alert comments; `handlePlanRetry` clears alerts durably by always posting a retry comment (`Retry hint: ...` or `Retry requested.`) and moving to `Todo`/`Ready`. | Avoids custom states and extra Linear writes, lets Stage 2 still auto-complete if a drifted/wrong-base PR is manually merged on GitHub, keeps alert state durable in Linear per Constitution II, and integrates cleanly with existing `ClearQueue` Retry flow. | S:75 R:75 A:80 D:70 |
| 4 | Confident | Optional plain label trigger for derived Needs You matches case-insensitive ungrouped `needs-input` and `needs-you` labels on non-terminal, non-`Backlog` issues without provisioning them in `EnsureTeamSchema`. | Matches SHL-189 ("flagged via escalation comment (or optional plain label)") and the existing `spec-plan-machine.md` §3.4 mention of a `needs-input` fallback label. | S:70 R:85 A:80 D:65 |
| 5 | Certain | Derive `In Review` from open GitHub PR state (`Issue.HasOpenPR` in `Tick`, `FrontierOptions.OpenPRKeys` from `prstatus` in `api/plans_view.go`) when a team lacks an `In Review` state, feeding `BucketInReview`, `review_cap`, `stacked-prs`/`cherry-pick-ladder` blocker satisfaction, and `resolveNeedsCodeFrom` without mutating cached `PlanGraph`. | Directly satisfies SHL-189 ("mapping `In Review` automatically if present, else deriving from open GitHub PR state") while keeping `HostCache` snapshots thread-safe and pure. | S:85 R:80 A:85 D:80 |
| 6 | Certain | Fetch native Linear Project Milestones (`PlanGraph.Milestones` + `Issue.MilestoneID`/`MilestoneName`) and symmetric `related` relations (`Issue.Related` + `Issue.RelatedRelationIDs` from both `relations` and `inverseRelations`) separately from `blocks`, exposing them additively on `GET /api/plans/{id}` and ensuring `related` never gates execution, `unlock_count`, or fail-closed `Canceled` checks. | Directly specified by SHL-189 and SHL-150 and cleanly unblocks downstream `SHL-190` and `SHL-191`. | S:95 R:90 A:95 D:95 |
| 7 | Certain | Keep existing `kind` labels, CLI verb set, and frontend DAG UI out of scope for this change. | Sibling issues `SHL-190`, `SHL-191`, and `SHL-193` in Grid Pages explicitly own composable CLI verbs, 3-layer DAG Tab UI, and 5 execution modes respectively. | S:95 R:95 A:95 D:95 |

7 assumptions (5 certain, 2 confident, 0 tentative, 0 unresolved).
