---
type: memory
description: "Role-based Host/Plan Operator tab bindings, HostLoop cadence, ephemeral headless chores inside gridd, single-writer state, and Tab-close reconciliation."
---
# Host Operator and runtime

**Domain**: grid/automation

## Scheduling

Both `gridd` and development `grid serve` construct the server runtime. `internal/serverruntime/host_loop.go` injects the singleton Grid service into `operatorloop.HostLoop`. It enumerates non-protected workspaces, resolves bound plans into `operatorloop.PlanTarget` values carrying qualified `operator.PlanKey` (`<org>:<project>`), and shares batched Linear revision probes grouped by organization. Bound plans enter a per-plan serialized [plan tick](/grid/automation/plan-machine.md) concurrently across distinct plans on the same host. Non-plan attempts run an independent per-workspace [Autopilot step](/grid/automation/autopilot.md). A UI window or interactive agent is unnecessary for this deterministic pass.

The defaults in `internal/operatorloop/host_loop.go` are a 30-second deterministic interval, two-second wake-file polling, at most four concurrent workspace workers and five minutes of startup grace before stale-workspace garbage collection. The concurrency bound applies to the scheduler's workspace passes. Project review and worker limits are separate.

## Durable state and observation

`internal/operator/store.go` resolves `operator/state.yaml` under Grid's state home. It records attempts, watches and branch mappings. Plan attempts carry `PlanKey` (`<org>:<project>`), canonical IDs `plan:<org>:<project>:<KEY>` via `operator.AttemptID`, and attempt/operator claim-report fields (`ExecutionMode`, `AttemptSeq`, `DispatchedAt`, `OperatorTabID`, `ClaimedAt`, `ClaimReleasedAt`, `ClaimReleasedReason`, closed-set `OperatorReportStatus` `pass | hold` parsed by `ParseOperatorReportStatus`, `ReportEvidence`, `ReportMissingChecks`, `ReportedAt`, `ReportAttemptSeq`, propagated to `autopilot.QueueSnapshotItem` via `autopilot.QueueSnapshotItemFromAttempt`) (`261231-gtgb-execution-modes-claim-report-done`). The process owner holds `state.yaml.lock`. Writers use `operator.Mutate` to serialize read, update and atomic replacement. Readers can load the ledger without locking. The state lock protects individual changes, while a per-plan or per-workspace pass lock protects an entire decision cycle.

- `grid operator check` calls `POST /api/operator/check` for the condition evaluation. `brief` supplies working context. Inspect the relevant attempt, pane evidence and PR state when diagnosing a quiet worker.
- `grid operator wake` uses `POST /api/operator/wake`. `operator/host.wake` is a scheduling signal supporting workspace scopes, `HostScope`, and plan scopes (`plan:<org>:<project>` via `operator.PlanWakeScope`), separate from the per-server [cron markers](/grid/automation/cron.md). Waking does not certify completion.
- `operator.RecordRunEnd` updates the attempts and watches from the completed run. Concurrently removed records must stay absent. `QuietReset` considers new notes and reports when deciding whether to keep a quiet streak.

`operator.Check` uses pane identity and lifecycle facts from [agent hooks](/grid/automation/agent-state.md). Consult the live activity snapshot alongside timestamps in the ledger, particularly when the agent has resumed after an idle interval.

## Role-based Operators and Tab-close reconciliation

Grid binds Host Operator (`workspace.host_operator_tab_id`) and Plan Operator (`plan_bindings.operator_tab_id`) roles to visible `tab_<12>` Grid terminal Tabs (`0..1` per host or bound plan) without creating a hidden `_rk-operator` tmux session (`261231-lxsu-role-based-operators-headless-chores`). `POST /api/operator/start` and `grid operator` resolve or spawn a visible terminal Tab on the host Workspace and bind `host_operator_tab_id`.

When a Grid terminal Tab closes (`CloseTab` or `ClosePage` commit, non-replay), `gridpages.Service` passes that Tab's own `TabBindingCleanupResult` to `operator.ReconcileTabClose` (`internal/operator/reconcile_tab_close.go`):

- **Worker Tab reconciliation**: Non-done `Attempt` records matching the closed `TabID` (or legacy `Pane`) clear their live terminal fields (`TabID`, `Pane`, `PanePID`, `Spawning`), stamp `Interrupted` / `InterruptedAt`, record `EscalationTabClosed` and an interruption note, and never set `DoneAt` or mark work succeeded.
- **Operator Tab reconciliation**: When a closed Tab held `ClearedHostOperator` or `ClearedOperatorPlanKeys`, active operator-mode claims bound to `OperatorTabID` release that claim independently (`ClaimReleasedAt` + `ClaimReleasedReason: "tab_closed"`, preserving `AttemptSeq` and never setting `DoneAt`) so another Operator can take over without marking claimed work succeeded. Closing a `plan` view Tab skips `TabCloseHook` and leaves attempts and Operator bindings untouched.
- **Plan Operator takeover reconciliation**: `operator.ReconcileOperatorTakeover` (`internal/operator/reconcile_takeover.go`, invoked by `POST /api/grid/plan-bindings/operator` whenever `previous_operator_tab_id` changes or clears, prior to `OperatorHandoffSummary`) releases active non-done operator-mode claims held by `previous_operator_tab_id` for `planKey`, clearing `OperatorTabID`, stamping `ClaimReleasedAt` and `ClaimReleasedReason: "takeover"`, preserving `AttemptSeq` so late reports from the demoted Tab fail closed, and never setting `DoneAt` (`261231-gtgb-execution-modes-claim-report-done`).

## Ephemeral headless chores

`internal/operatorloop/headless_chore.go` (`HeadlessChoreRunner`) executes automated background chores (`HeadlessChoreKind`: `fix-tab-name` and `triage`, parsed via `ParseHeadlessChoreKind`) as ephemeral one-shot subprocesses directly inside `gridd` via `exec.CommandContext` and `gig run --stream` (`riff.ResolveHeadlessPreset`, `riff.RoleFast`) — never creating `_rk-operator` tmux windows and never injecting automated prompts into interactive Plan or Host Operator Tabs (`261231-lxsu-role-based-operators-headless-chores`).

- Runs are bounded by `settings.EffectiveOperatorMaxConcurrentRuns()`, per-chore timeouts (`DefaultFixTabNameTimeout = 45s`, `DefaultHeadlessTriageTimeout = 10m`), and durable run records under `$XDG_STATE_HOME/grid/operator/runs/`.
- `HostLoop.Start` calls `ReconcileOrphanedRuns` to mark unfinished pre-restart records lost cleanly without querying tmux.
- `reserveRun` increments the runner `WaitGroup` under `mu` (`releaseRun` decrements on release), and `Shutdown()` (invoked from `serverboot.shutdownCleanup` via `Server.ShutdownHeadlessChores` and `HostLoop.Wait`) cancels active runs and waits for clean exit.

## Design Decisions

### Dedicated In-Process Headless Chore Runner Inside `gridd`
**Decision**: Execute `fix-tab-name` and `HostLoop` triage through `operatorloop.HeadlessChoreRunner` (`exec.CommandContext` with explicit argument slices, `gig run --stream`, bounded concurrency, per-chore timeouts, and durable JSON run records) inside `gridd` rather than tmux windows or interactive Operator Tab injection.
**Why**: Satisfies `exec.CommandContext` security and `gig` delegation rules, keeps `gridd` disposable across restarts, and isolates interactive Plan/Host Operator conversations from automated background prompts.
**Rejected**: Spawning `tmux.LaunchHostOperatorRunWindow` on `rk-daemon/_rk-operator` (violates singleton retirement) or queuing automated chores into `host_operator_tab_id` (pollutes interactive Operator chats).
*Introduced by*: 261231-lxsu-role-based-operators-headless-chores
