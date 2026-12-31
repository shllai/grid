---
type: memory
description: "Server tick, frontier classification, Linear default states, PR and result verification, drift, recovery and human decisions."
---
# Plan Machine

**Domain**: grid/automation

## Runtime and ownership

Linear owns project policy, issues, results and dependency edges. `internal/serverruntime/plan_runtime.go` resolves bound plans into qualified `operator.PlanKey` (`<org>:<project>`) values, serializes ticks per `PlanKey` across `HostLoop`, background `planKicker` kicks, and `POST /api/plans/{id}/tick` via `LockPlanTick`, and resolves the [account client](/grid/automation/linear-accounts.md). `owner_host` fences execution. Distinct plans on the same host progress concurrently while competing ticks for one plan serialize. The host loop runs independently of a Plan view. Human answers and policy changes can wake the loop and kick the plan's tick.

`internal/planmachine/tick.go` snapshots the graph, plan-scoped [Autopilot](/grid/automation/autopilot.md) queue (`autopilot.SnapshotPlanQueue`), and live panes. Plan worktrees and branches use `operator.PlanWorktreeName` (`plan-<org>_<project>_<lower(key)>`, compacted deterministically with `__<digest>_` above 128 bytes). `GHPRProbe.FindIssuePR` checks the recorded branch, canonical plan branch, and plan-qualified title search (`Plan: <org>:<project>` or Linear URL) so identical issue keys across Linear organizations never share workers or PRs. It reconciles evidence, classifies the frontier, dispatches eligible leaves and deduplicates notifications per `PlanKey` for human work, quiescence and completion. A quiet plan can still have blocked or deferred work.

## Derived state

`internal/linear/frontier.go` computes fresh buckets on each pass. `GetProjectGraph` loads native project milestones and issue membership. A milestone groups work. A parent with children is a container unless already terminal. Only directed `blocks` edges affect readiness and transitive unlock counts. Symmetric `related` links stay out of dependency checks.

- `Backlog` defers work. `Todo` maps to Ready. Unblocked decision and gate issues go to the human frontier. AI kinds include `build`, `research` and `prototype`. Authority, capacity and review backlog can hold otherwise ready work.
- `Done` satisfies dependencies. Canceled and duplicate prerequisites cause a hold. Same-repository build stacks and cherry-pick ladders can allow downstream work at review under the configured merge policy.
- If the team has `In Review`, Grid can use it. Otherwise an unalerted in-progress build with an open PR can derive review via `FrontierOptions.OpenPRKeys` or `Issue.HasOpenPR` without changing the cached graph.
- Needs You includes actionable human work and escalation, canceled-edge and drift alerts. `flagIssueAlert` uses idempotent comments without provisioning a custom workflow state. The reader also recognizes a plain attention label and existing Needs Input records. `grid plan retry` posts a clear comment even without a hint.

## Completion checks

Merged PR evidence can resolve an alerted build. A closed unmerged PR requires attention. Auto-merge requires deliver authority, green checks, a ready PR and eligible merge mode. The PR must match a configured base. Integration-branch mode additionally requires an explicit base. Promoting a draft also requires a posted `## Result` and a completed worker or Fab ship evidence.

For research and prototype work, a result and a finished worker are separate observations. A result with an idle or ended worker and no active sibling can complete immediately. Without a result the [worker completion guard](/grid/automation/autopilot.md) must establish sustained inactivity or exit before raising one missing-result alert. A later result can resolve that alert when the latest active lifecycle comment matches `MissingResultCommentPrefix`, the result is at least as recent, work is finished, and there is no canceled blocker or upstream drift. Unrelated holds remain intact.

Dispatch records snapshots of direct upstream results. Changes to an answer flag affected work for review. Queue insertion precedes the Linear claim update, so `ActionRepairClaim` can restore In Progress without spawning another worker. The CLI and Inspector share `planmachine.ClearQueue` for actionable cards. The answer path records evidence before changing state. A rejection cancels the decision or gate and holds dependents. See [planning commands](/grid/automation/planning.md) for graph edits.
