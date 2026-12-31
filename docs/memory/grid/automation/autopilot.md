---
type: memory
description: "Workspace pass locks, Q1–Q5 decisions, restart-safe worktree and tab reconciliation, and result worker completion."
---
# Autopilot execution and recovery

**Domain**: grid/automation

## Deterministic pass

`grid operator autopilot` routes queue, step, stop, status, rm, resume and pause through `internal/gridclient` to `/api/operator/autopilot/*`. The server's `internal/autopilot` package uses the [Operator ledger](/grid/automation/operator.md) and exclusive pass locks beside it: `pass-plan.<org>_<project>.lock` for plan-scoped passes (`Env.PlanKey` set) and `pass-<workspace>.lock` for non-plan passes (`Env.PlanKey` zero). Because `ValidateServerName` forbids `.`, plan and workspace lock namespaces are disjoint and concurrent plans on one host never block each other. A writing pass observes live panes and PRs strictly within its plan or non-plan scope, reconciles interrupted launches, derives queue status and selects at most one action per attempt. Executors run in attempt order. A successor sees the new state on a subsequent pass.

| Rule in `rules.go` | Action |
|---|---|
| Q1, done | Record completion when eligible or maintain outstanding PR tracking. |
| Q2, pending | Spawn the worker. |
| Q3, unknown launch | Escalate a distinct interrupted spawn once. |
| Q4, dead | Respawn once. |
| Q5, dead after respawn | Skip. |

Paused, live, already handled or already escalated entries wait. Pausing a queue and killing a process are separate operations.

## Crash boundaries

Before worktree creation, persist `Spawning` and `DispatchOpID`. Record worktree and branch information for recovery and pass the operation ID into [Grid spawn](/grid/automation/riff.md) and `gridpages.Service.SpawnOperatorTab`. `SpawnOperatorTab` checks `Store.LookupCommittedOp(ctx, spec.OpID)` before reading `doc.Rev` or minting wall-clock timestamps so retries with the same `op_id` replay the committed Tab across revision or clock changes. In `launchWithPolicy` (`spawn.go`), definite pre-spawn failures (`*riff.WtCreateError`, `gridpages.ErrValidation`, `wt create`, or `prepare worktree` errors) clear `Spawning` and `DispatchOpID`, while ambiguous launch errors (`context.Canceled`, `context.DeadlineExceeded`, `net.Error`, transport drops, or post-`WorktreeCreated` errors) keep `Spawning` and `DispatchOpID` intact.

On restart, `Step`, exported `autopilot.Reconcile`, and `dropAttempt` (`rm.go`) run `reconcileSpawning` in `reconcile.go` before the Q1–Q5 rules or retry/drop checks (261231-jobx-plan-host-execution-reconnect-reconciliation).

1. If the store committed the operation under `DispatchOpID` (`Store.LookupCommittedOp`) but the ledger lacks its pane, or if a unique matching Operator-owned Tab exists (matched for plan attempts by canonical `operator.WorktreeNameFor` title or `Attempt.ID` note prefix, never by bare `PlanIssue` alone), attach the existing worker and clear stale spawn escalations.
2. With only a worktree present, check its repository and branch before marking it for reuse.
3. If neither operation nor checkout exists, clear the interrupted marker so a pending attempt can launch once.
4. If there are several candidates or the evidence cannot be read, preserve the marker for Q3. Blind retries can create duplicate branches and terminals.

## Result workers

`operator.PaneResultCompleted` accepts a gone pane, an explicit stopped or exited state, or timestamped idle for at least `operator.IdleFloor` (three minutes) without an active sibling. Interactive agents can briefly idle at startup and between tool calls. An unknown epoch cannot prove sustained idle. `done_at` is monotone, but live activity overrides stale completion observations for missing-result escalation and draft readiness. [Plan Machine](/grid/automation/plan-machine.md) verifies the Linear result separately.

## Design Decisions

### Preserving `DispatchOpID` across ambiguous launch errors & early `LookupCommittedOp` in `SpawnOperatorTab`
**Decision**: Check `Store.LookupCommittedOp(ctx, spec.OpID)` at the top of `SpawnOperatorTab` before reading `doc.Rev` or minting wall-clock timestamps, and classify spawn errors in `autopilot/spawn.go` so definite pre-spawn failures clear `Spawning` while ambiguous transport/context/post-commit errors keep `Spawning` + `DispatchOpID` for `reconcileSpawning`.
**Why**: A fresh `doc.Rev` or wall-clock `note.At` changed the request digest on retry, triggering `IdempotencyConflictError` instead of replay, and unconditional `clearSpawning` erased the `DispatchOpID` needed to prove whether a tab already committed.
**Rejected**: Re-querying only by Tab title/worktree name without `op_id` receipts — title heuristics can miss freshly spawned tabs or collide when a user renames a tab, whereas `state.db`'s idempotency table is transactional and exact.
*Introduced by*: 261231-jobx-plan-host-execution-reconnect-reconciliation
