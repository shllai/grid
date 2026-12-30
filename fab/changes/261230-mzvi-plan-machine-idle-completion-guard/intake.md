# Intake: Plan Machine Idle Completion Guard & Stale Missing-Result Recovery

**Change**: 261230-mzvi-plan-machine-idle-completion-guard
**Created**: 2026-12-30

## Origin

Initiated via `/fab-new` from Linear issue **SHL-167** (*Plan Machine · Briefly idle workers trigger a false “Needs You” alert and stall dependent tasks*) under Plan **Grid Pages** (`960a9fcf1722`, `authority: deliver`, `merge_mode: merge-auto`, `base_branch: main`). One-shot invocation with full incident timeline, code pointers, and regression requirements.

> ## Issue Brief: SHL-167 — Plan Machine · Briefly idle workers trigger a false “Needs You” alert and stall dependent tasks
> - Kind: `build`
> - Repo: `grid`
> - Issue URL: https://linear.app/shllai/issue/SHL-167/plan-machine-briefly-idle-workers-trigger-a-false-needs-you-alert-and
>
> ### What happened
> During SHL-141, the Grid v0.1.0 verification worker briefly appeared idle, then continued checking the release. The DAG showed **Needs You** and an active worker on the same card. SHL-143 stayed blocked even after the worker posted successful verification.
>
> On 30 Dec 2026 (UTC) in `grid-cutover`, tab `@11`, pane `%11`:
> - 05:28:36 — Autopilot recorded `done_at` while the worker was idle.
> - 05:28:44 — Plan Machine escalated for a missing result. Returning the issue to In Progress while the worker was active triggered the same escalation again at 05:30:05.
> - 05:35:23 — The same worker posted its verified result. SHL-141 stayed in Needs Input until manually restored to In Progress. The next tick verified the result and dispatched SHL-143.
>
> ### Where to investigate
> Observed on HexoKit’s Plan Machine. Grid v0.1.0 shares the relevant logic. `resultDeliverableDone` (`app/backend/internal/autopilot/status.go#L66-L79`) treats a single idle sample as completion. `Tick` (`app/backend/internal/planmachine/tick.go#L399-L410`) can then escalate on a recorded completion even when the worker is active again.
>
> ### Regression cases
> - Simulate a research or prototype worker going active → idle → active before posting `## Result`. No premature completion, human alert, retry or duplicate worker.
> - Once the result is present and the worker finishes, reconcile automatically and unblock eligible dependents exactly once. Test a delayed result after a missing-result escalation without clearing unrelated human decisions.
> - A worker that genuinely exits without a result should still escalate once. Never repeat a release to recover a stale alert.
>
> **In this PR** — Document how the scheduler distinguishes activity, attempt completion and a stale missing-result alert in the plan spec.

## Why

1. **Transient idle triggers irrevocable false completion**: Interactive agent CLIs (`claude`, `codex`, `pi`, etc.) regularly report brief `idle` samples right after boot (`SessionStart`) or between turns, tool calls, and sub-agent runs. `autopilot.facts.resultDeliverableDone` (`app/backend/internal/autopilot/status.go:66-79`) currently returns `true` on any single `AgentState == "idle"` sample, causing Autopilot `Q1` to stamp durable `Attempt.DoneAt` (`done_at`) while the worker is still running.
2. **Stale `done_at` overrides live worker activity**: `planmachine.Tick` (`app/backend/internal/planmachine/tick.go:399-410`) computes `resultWorkerDone := hasAP && (apItem.Done || (panesKnown && apItem.Pane != "" && !paneAlive(apItem, panes)))`. Because `apItem.Done` is checked without consulting whether the live pane is actively working, any premature or stale `done_at` triggers a false `Needs Input` escalation ("worker finished without posting a `## Result` comment") — and even manually returning the issue to `In Progress` while the worker is active immediately re-triggers the same escalation, leaving the DAG showing **Needs You** alongside an active worker on the same card.
3. **Delayed `## Result` cannot clear a stale missing-result alert**: `Tick` Stage 2 skips every issue not in `In Progress` or `In Review` (`tick.go:258`). Even though the missing-result escalation comment explicitly tells the operator *"Post `## Result` or move to Ready to retry"*, posting `## Result` (either by the still-running worker finishing later or by a human) leaves the issue stuck in `Needs Input` and stalls all downstream dependents (`SHL-143`) until manual state intervention — or risks someone retrying/repeating an already-completed release to clear the alert.
4. **Why this approach over alternatives**:
   - **Reuse `operator.IdleFloor` (3m) + `!hasActiveSibling` rather than dropping `idle` completion entirely**: Interactive CLIs stay open at their prompt when a turn ends without exiting the process. Ignoring `idle` forever would fail to escalate a worker that genuinely stopped at its prompt without posting `## Result`; requiring sustained idle (`>= operator.IdleFloor` with a valid epoch and no active sibling pane) eliminates transient `active → idle → active` blips while preserving genuine stuck-at-prompt escalation and matching `operator.Check`'s existing `idleStopped` convention.
   - **Keep `Attempt.DoneAt` monotone and guard live activity in `Tick`**: Clearing `DoneAt` backwards in `autopilot` could regress already-`Done` tabs if a user later chats in that tab. Keeping `DoneAt` monotone while making `Tick` trust live pane activity over a stale `apItem.Done` prevents repeat escalations safely.
   - **Use Linear comment provenance (`MissingResultCommentPrefix`) for stale-alert recovery**: Mirroring `hasLatestDriftComment` in `blocker.go`, inspecting the latest Plan Machine status comment on Linear keeps recovery 100% deterministic and restart-safe with zero new local state (Constitution II) while guaranteeing unrelated human `decision`/`gate` issues, drift pauses, canceled-edge blockers, and other escalations in `Needs Input` are never cleared.

## What Changes

### 1. Export `operator.IdleFloor` and propagate epoch & window/tab ID on `operator.PaneInfo`

- **`app/backend/internal/operator/check_conditions.go`**: Export `const IdleFloor = idleFloor` (`3 * time.Minute`) so `operator.Check`, `autopilot`, and `planmachine` share one canonical sustained-idle threshold.
- **`app/backend/internal/operator/export.go`**: Extend `operator.PaneInfo` with two fields:
  ```go
  type PaneInfo struct {
      PaneID          string
      WindowID        string
      Cwd             string
      Command         string
      AgentState      string
      AgentStateEpoch int64
      Change          string
      Stage           string
      DisplayState    string
      PRURL           string
  }
  ```
  Populate `WindowID: r.WindowID` and `AgentStateEpoch: r.AgentEpoch` in `operator.SnapshotPanes`.
- **`app/backend/internal/serverruntime/plan_env.go`**: Populate `WindowID: wp.TabID` and `AgentStateEpoch: wp.StateAt` in `GridSnapshotPanes` (and align any test pane snapshot converters such as `app/backend/internal/autopilot/reconcile_test.go`).

### 2. Sustained-idle & exit completion in `internal/autopilot`

- **`app/backend/internal/autopilot/status.go` & `observe.go`**:
  - Carry `now time.Time` on `facts` (populated from `e.env.now()` in `observe`, falling back to `time.Now()` if zero) so `resultDeliverableDone` is pure and deterministic under `Env.Now`.
  - Add helper `hasActiveSibling(row operator.PaneInfo, panes map[string]operator.PaneInfo) bool`: returns `false` when `row.WindowID == ""`, else `true` iff any other pane `id != row.PaneID` with `p.WindowID == row.WindowID` has normalized `AgentState` in `{"active", "working"}`.
  - Update `facts.resultDeliverableDone(pane string) bool`:
    ```go
    func (f *facts) resultDeliverableDone(pane string) bool {
        if !f.panesKnown {
            return false
        }
        row, ok := f.panes[pane]
        if !ok {
            return true
        }
        switch strings.ToLower(strings.TrimSpace(row.AgentState)) {
        case "stopped", "exited":
            return true
        case "idle":
            if row.AgentStateEpoch <= 0 {
                return false
            }
            if f.now().Sub(time.Unix(row.AgentStateEpoch, 0)) < operator.IdleFloor {
                return false
            }
            return !hasActiveSibling(row, f.panes)
        }
        return false
    }
    ```
  - Result: pane exit (`!ok`) and explicit `stopped`/`exited` complete immediately; a single brief or un-timestamped `idle` sample (or `idle` with an active sibling pane) never stamps `DoneAt`; sustained `idle` ≥ `operator.IdleFloor` (3m) with no active sibling completes cleanly. `Attempt.DoneAt` remains monotone once written.

### 3. Live-activity guard & accurate missing-result escalation in `internal/planmachine`

- **`app/backend/internal/planmachine/types.go`**: Export:
  ```go
  // MissingResultCommentPrefix begins Plan Machine's escalation comment when a
  // research/prototype worker finishes without posting a ## Result comment.
  const MissingResultCommentPrefix = "Escalated by Plan Machine: worker finished without posting a ## Result comment."
  ```
- **`app/backend/internal/planmachine/tick.go`**:
  - Add optional `Now func() time.Time` clock seam to `planmachine.Env` (with `func (e Env) now() time.Time` defaulting to `time.Now()`).
  - Add explicit live-pane classification helpers:
    - `paneActive(row operator.PaneInfo) bool`: `true` when normalized `row.AgentState` is NOT in `{"idle", "stopped", "exited"}` (covers `"active"`, `"working"`, `"waiting"`, and `""` unknown on a live pane).
    - `paneHasActiveSibling(row operator.PaneInfo, panes map[string]operator.PaneInfo) bool`: `true` when `row.WindowID != ""` and another pane in the same `WindowID` has normalized `AgentState` in `{"active", "working"}`.
    - `workerFinishedWithResult(ap autopilot.QueueSnapshotItem, hasAP bool, panes map[string]operator.PaneInfo, panesKnown, hasLivePanes bool) bool`:
      - Used when `iss.Result != nil` (the verified `## Result` deliverable is already posted).
      - If `!hasAP || ap.Pane == ""`: `true`.
      - If `hasLivePanes && !panesKnown`: `false` (unreadable snapshot — do not race a live worker).
      - If `panesKnown`: if pane is gone (`!alive`) → `true`; if `paneActive(row) || paneHasActiveSibling(row, panes)` → `false` (live activity overrides stale `ap.Done`); otherwise (`idle`/`stopped`/`exited` with no active sibling) → `true` (reconciles immediately with zero 3-minute wait once `## Result` is present).
      - If `!hasLivePanes`: `ap.Done || workerIdleOrGone(ap, panes)`.
    - `workerFinishedWithoutResult(ap autopilot.QueueSnapshotItem, hasAP bool, panes map[string]operator.PaneInfo, panesKnown, hasLivePanes bool, now time.Time) bool`:
      - Used when `iss.Result == nil` (deciding whether to escalate a missing `## Result`).
      - If `!hasAP`: `false`.
      - If `hasLivePanes && !panesKnown`: `false` (unreadable snapshot — fail-safe, never escalate).
      - If `panesKnown && ap.Pane != ""`:
        - `row, alive := panes[ap.Pane]`
        - If `!alive`: `true` (worker genuinely exited without `## Result`).
        - If `paneActive(row) || paneHasActiveSibling(row, panes)`: `false` (**live activity overrides any stale `ap.Done`**).
        - If normalized `row.AgentState` is `"stopped"` or `"exited"`: `true`.
        - If normalized `row.AgentState == "idle"`: `row.AgentStateEpoch > 0 && now.Sub(time.Unix(row.AgentStateEpoch, 0)) >= operator.IdleFloor` (rejects brief/un-timestamped idle even if `ap.Done` was previously stamped!).
        - Otherwise: `false`.
      - If `!hasLivePanes || ap.Pane == ""`: `ap.Done`.
  - Update `research`/`prototype` reconciliation in `Tick` Stage 2 to use `workerFinishedWithResult` (when `iss.Result != nil`) and `workerFinishedWithoutResult` (when `iss.Result == nil`), emitting `MissingResultCommentPrefix + " Post ## Result or move to Ready to retry."`.
  - Also guard `canAutoReadyDraftPR` (`tick.go:938`) for live plain panes so a stale `apItem.Done` cannot override an actively running pane (`if paneActive(p) || paneHasActiveSibling(p, panes) { return false }`).

### 4. Automatic reconciliation of stale missing-result alerts (`Needs Input` → `Done`)

- **`app/backend/internal/planmachine/blocker.go` & `tick.go`**:
  - Extract shared helper `latestPlanMachineComment(comments []linear.Comment) *linear.Comment` in `blocker.go` (reused by both `hasLatestDriftComment` and `tick.go`) that selects the newest Plan Machine status comment (`DriftCommentPrefix`, `"Escalated by Plan Machine:"`, or `"Fail-closed by Plan Machine:"`) by `(UpdatedAt, CreatedAt)`.
  - Add helper `hasCanceledBlocker(g *linear.PlanGraph, iss linear.Issue) bool` checking if any direct `iss.BlockedBy` issue has `CanonicalState` in `{StateCanceled, StateDuplicate}`.
  - Add `isStaleMissingResultAlert(g *linear.PlanGraph, iss linear.Issue, apItem autopilot.QueueSnapshotItem, hasAP bool) bool` requiring ALL of:
    1. `iss.CanonicalState == linear.StateNeedsInput`
    2. `iss.Kind == linear.KindResearch || iss.Kind == linear.KindPrototype` (strictly AI result deliverables — never human `decision`/`gate`, never `build`)
    3. `iss.Result != nil`
    4. `!hasCanceledBlocker(g, iss)` (fail-closed preserved)
    5. No direct upstream `## Result` drift (`!(hasAP && len(apItem.UpstreamResults) > 0 && len(detectUpstreamDrift(g, apItem.UpstreamResults)) > 0)`)
    6. `latest := latestPlanMachineComment(iss.Comments); latest != nil && strings.HasPrefix(strings.TrimSpace(latest.Body), MissingResultCommentPrefix)`
    7. Timestamp sanity guard when both timestamps are non-zero: `!( !iss.Result.UpdatedAt.IsZero() && !latest.CreatedAt.IsZero() && iss.Result.UpdatedAt.Before(latest.CreatedAt) )`
  - In `Tick` Stage 2 (before the `StateInProgress`/`StateInReview` skip at line 258): when `isStaleMissingResultAlert(...)` holds AND `workerFinishedWithResult(...)` holds, call:
    ```go
    transitionIssue(i, linear.StateDone, "", ActionMarkDone, "verified ## Result handoff comment (cleared stale missing-result alert)", "", "")
    ```
    Because `transitionIssue` updates `g.Issues[i].CanonicalState = linear.StateDone` in memory before Stages 4–5, eligible downstream dependents are unblocked and dispatched **exactly once** in the same tick without retrying or re-running the recovered worker. If `isStaleMissingResultAlert` holds while the worker is still active, wait until the worker finishes without spawning or re-escalating.

### 5. Plan Spec Documentation & Regression Tests

- **`docs/specs/plan-to-plan/spec-plan-machine.md`**:
  - Add a dedicated subsection under § 4.3 documenting how the scheduler distinguishes:
    1. **Activity** (live `active`/`working`/`waiting`/unknown pane, active sibling pane in the same window/tab, or transient `idle` below `idleFloor` = 3m / without epoch; overrides stale `done_at`),
    2. **Attempt completion** (pane exit/disappearance, explicit `stopped`/`exited`, sustained `idle` ≥ `idleFloor` with no active sibling; plus immediate completion when `## Result` is already posted and the worker is idle/stopped/exited/gone with no active sibling), and
    3. **Stale missing-result alert recovery** (auto-reconciling a `Needs Input` `research`/`prototype` issue whose latest Plan Machine status comment is a missing-result escalation once a delayed `## Result` arrives and the worker finishes, without clearing unrelated human decisions/gates, drift pauses, canceled-edge blockers, or other escalations, and never re-running a worker/release).
  - Update § 4.3 Step 2 bullets and § 7.3 `deliverable: "result"` contract row accordingly.
- **Regression tests**:
  - `app/backend/internal/autopilot/spawn_test.go` / `status_test.go`:
    - `active → brief idle (< 3m) → active` before `## Result`: `DoneAt` remains nil, no escalation, no respawn.
    - Un-timestamped `idle` (`AgentStateEpoch == 0`) and `idle` with an active sibling pane in the same `WindowID`: `DoneAt` remains nil.
    - Sustained `idle` (`>= 3m`, no active sibling), explicit `stopped`/`exited`, and pane exit: stamps `DoneAt`.
  - `app/backend/internal/planmachine/tick_test.go`:
    - `research` and `prototype` workers going `active → brief idle → active` before posting `## Result`: no premature completion, no `Needs Input` alert, no retry, no duplicate worker.
    - Stale `apItem.Done == true` while worker pane is live and `active` (reproducing returning the issue to `In Progress` while the worker is active): does NOT re-escalate.
    - Once `## Result` is posted and worker finishes (`idle` or exited): reconciles to `Done` and dispatches eligible dependent (`SHL-143`) **exactly once** across repeated ticks.
    - Delayed `## Result` after a missing-result escalation (`Needs Input` with `MissingResultCommentPrefix`): auto-reconciles to `Done` once worker finishes and unblocks eligible dependent **exactly once** without re-running the worker, while unrelated `Needs Input` human `decision`/`gate` issues, drift-paused issues, canceled-edge issues, and other-escalation issues in the same graph stay untouched in `Needs Input`.
    - Delayed `## Result` while worker is still `active` after a missing-result escalation: waits until worker finishes before marking `Done`.
    - Worker that genuinely exits (`!paneAlive` or `stopped`/`exited`) without `## Result`: escalates **once** to `Needs Input` (repeated ticks do not post duplicate comments or respawn).
    - Worker that genuinely sits `idle` ≥ `IdleFloor` without `## Result`: escalates **once** to `Needs Input`.
    - `canAutoReadyDraftPR`: live active plain pane with stale `apItem.Done == true` does not prematurely un-draft the PR.
  - `app/backend/internal/operator/` & `app/backend/internal/serverruntime/`: verify `WindowID` and `AgentStateEpoch` populate on `operator.PaneInfo`.

## Affected Memory

- `hexokit/operator-autopilot`: (modify) Document sustained-idle (`operator.IdleFloor`, `AgentStateEpoch > 0`, `!hasActiveSibling`) vs pane-exit / `stopped`/`exited` completion semantics in `resultDeliverableDone` and `PaneInfo` epoch/window propagation.
- `hexokit/plan-machine`: (modify) Document live-activity precedence over stale `done_at`, sustained-idle missing-result escalation (`MissingResultCommentPrefix`), and automatic delayed-`## Result` recovery of stale missing-result alerts without clearing unrelated `Needs Input` blockers.

## Impact

- `app/backend/internal/operator/check_conditions.go` — export `IdleFloor`
- `app/backend/internal/operator/export.go` — extend `PaneInfo` (`WindowID`, `AgentStateEpoch`) and populate in `SnapshotPanes`
- `app/backend/internal/serverruntime/plan_env.go` — populate `WindowID` (`wp.TabID`) and `AgentStateEpoch` (`wp.StateAt`) in `GridSnapshotPanes`
- `app/backend/internal/autopilot/status.go`, `observe.go`, `spawn_test.go`, `status_test.go`, `reconcile_test.go` — sustained-idle + sibling-aware `resultDeliverableDone`
- `app/backend/internal/planmachine/types.go`, `blocker.go`, `tick.go`, `tick_test.go` — `MissingResultCommentPrefix`, `Env.Now`, live-activity guard, `canAutoReadyDraftPR` guard, stale missing-result alert reconciliation, regression tests
- `docs/specs/plan-to-plan/spec-plan-machine.md` — document activity vs attempt completion vs stale missing-result alert semantics
- `docs/memory/hexokit/operator-autopilot.md`, `docs/memory/hexokit/plan-machine.md` — hydrated post-apply

## Open Questions

None — all requirements, incident evidence, and regression cases are specified in SHL-167 and grounded in existing `operator`/`autopilot`/`planmachine` conventions.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Reuse `operator.IdleFloor` (3 minutes) and `!hasActiveSibling` for sustained-idle completion of `deliverable: "result"` attempts | Matches `operator/check_pane.go`'s existing `idleStopped` convention for distinguishing brief idle blips from stopped interactive agents without inventing a second threshold | S:80 R:90 A:90 D:85 |
| 2 | Certain | Require `AgentStateEpoch > 0` and sustained `idle` (`>= IdleFloor`) for `resultDeliverableDone` and missing-result escalation, while reconciling immediately when `## Result` is already posted and the worker is `idle`/`stopped`/`exited`/gone with no active sibling | Both tmux `@rk_pane_agent_state` and Grid `WorkspacePane.StateAt` carry Unix epochs; deliverable-missing paths fail safe on un-timestamped or brief idle, while deliverable-present paths unblock dependents immediately | S:85 R:85 A:90 D:80 |
| 3 | Certain | Keep `Attempt.DoneAt` monotone in `autopilot` and let `planmachine.Tick` override stale `apItem.Done` whenever the worker's live pane is actively running | Clearing `DoneAt` backwards in `autopilot` risks regressing already-`Done` tabs if reopened later by a human; checking live pane activity in `Tick` prevents repeat escalation safely | S:85 R:85 A:85 D:80 |
| 4 | Certain | Identify stale missing-result alerts strictly via the latest Plan Machine status comment matching `MissingResultCommentPrefix` on AI `research`/`prototype` issues with no canceled blocker and no upstream drift | Mirrors `hasLatestDriftComment` in `blocker.go`, requires zero new local state (Constitution II), and guarantees unrelated human `decision`/`gate`, drift, canceled-edge, and other `Needs Input` blockers are never cleared | S:90 R:85 A:90 D:85 |
| 5 | Certain | No UI/CLI `just demo` recording is required; verify with `just test-backend-race` and `just lint` | Change is scoped to internal backend scheduler logic (`operator`, `serverruntime`, `autopilot`, `planmachine`) and plan spec/memory docs with no UI layout or CLI stdout/exit-code contract change | S:80 R:95 A:90 D:85 |

5 assumptions (5 certain, 0 confident, 0 tentative, 0 unresolved).
