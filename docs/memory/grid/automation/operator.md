---
type: memory
description: "Host loop cadence, binding-aware work selection, single-writer state and the distinction between checks, wake signals and worker progress."
---
# Host Operator and runtime

**Domain**: grid/automation

## Scheduling

Both `gridd` and development `grid serve` construct the server runtime. `internal/serverruntime/host_loop.go` injects the singleton Grid service into `operatorloop.HostLoop`. It enumerates non-protected workspaces, resolves bound plans into `operatorloop.PlanTarget` values carrying qualified `operator.PlanKey` (`<org>:<project>`), and shares batched Linear revision probes grouped by organization. Bound plans enter a per-plan serialized [plan tick](/grid/automation/plan-machine.md) concurrently across distinct plans on the same host. Non-plan attempts run an independent per-workspace [Autopilot step](/grid/automation/autopilot.md). A UI window or interactive agent is unnecessary for this deterministic pass.

The defaults in `internal/operatorloop/host_loop.go` are a 30-second deterministic interval, two-second wake-file polling, at most four concurrent workspace workers and five minutes of startup grace before stale-workspace garbage collection. The concurrency bound applies to the scheduler's workspace passes. Project review and worker limits are separate.

## Durable state and observation

`internal/operator/store.go` resolves `operator/state.yaml` under Grid's state home. It records attempts, watches and branch mappings. Plan attempts carry `PlanKey` (`<org>:<project>`) and canonical IDs `plan:<org>:<project>:<KEY>` via `operator.AttemptID`. The process owner holds `state.yaml.lock`. Writers use `operator.Mutate` to serialize read, update and atomic replacement. Readers can load the ledger without locking. The state lock protects individual changes, while a per-plan or per-workspace pass lock protects an entire decision cycle.

- `grid operator check` calls `POST /api/operator/check` for the condition evaluation. `brief` supplies working context. Inspect the relevant attempt, pane evidence and PR state when diagnosing a quiet worker.
- `grid operator wake` uses `POST /api/operator/wake`. `operator/host.wake` is a scheduling signal supporting workspace scopes, `HostScope`, and plan scopes (`plan:<org>:<project>` via `operator.PlanWakeScope`), separate from the per-server [cron markers](/grid/automation/cron.md). Waking does not certify completion.
- `operator.RecordRunEnd` updates the attempts and watches from the completed run. Concurrently removed records must stay absent. `QuietReset` considers new notes and reports when deciding whether to keep a quiet streak.

`operator.Check` uses pane identity and lifecycle facts from [agent hooks](/grid/automation/agent-state.md). Consult the live activity snapshot alongside timestamps in the ledger, particularly when the agent has resumed after an idle interval.
