---
type: memory
description: "Cobra command construction, Grid host API vs MCP dispatch, non-replayable operations and CLI skill sources."
---
# CLI dispatch

**Domain**: grid

`app/backend/cmd/grid/root.go` builds the Cobra tree with `newRootCmd`. The persistent `--host` flag can reach different handlers depending on the command. Check `host_dispatch.go` and the command's own target resolver together. An operation routed through the API can still require a local service for setup.

| Entry point | Routing |
|---|---|
| `grid grid …` and `grid riff` | Native Grid host client. [Host resolution](/grid/hosts.md) applies before a request. |
| `grid mux send/capture/kill/await/panes` | `isGridMuxInvocation` distinguishes Grid terminals from the tmux path. Check [agent delivery](/grid/automation/agent-messaging.md) for stale-target protection. |
| `grid plan …` | Plan commands take the host API path except `init` and `auth`. `grid plan retry` supports `--hint`, `--clone`, `--clone-url`, `--group`, and `--op-id` via `gridclient.RetryPlanIssueWithOptions` / `CloneAndRetryPlanIssue` (`doIdempotentPost` + `GET /api/grid/ops/{opId}` receipt reconciliation). A bounded set of [planning operations](/grid/automation/planning.md) supports direct Linear access when the local service is unreachable. |
| `grid operator …` and `grid cron …` | API dispatch covers `grid operator` (resolving/spawning the visible `host_operator_tab_id` terminal Tab), `grid operator assign --tab <tab_id> \| --clear`, `grid operator status`, `grid plan bindings operator` (`--handoff-note`, `--expect-operator`, `--deliver-handoff`), check, brief, adopt, wake, request, Autopilot, tracking, and cron (`261231-lxsu-role-based-operators-headless-chores`). |
| `grid mcp tools/call` | Resolve the explicit MCP target. Commands forwarded as tools go through the [MCP policy](/grid/automation/mcp.md). A nested tool invocation cannot redirect itself with another `--host`. |
| `grid daemon`, `grid doctor`, desktop and update commands | Local lifecycle, installation or diagnostics. The configured remote default does not relocate them. |

## Transport diagnostics

`internal/gridclient/client.go` defines request deadlines per operation. A terminal call gets 15 seconds by default, a riff launch 90 seconds, and a plan tick 300 seconds. Before retrying a timed-out launch, consult the receipt and [Autopilot state](/grid/automation/autopilot.md). Repeating an uncertain terminal send could execute the same input twice.

The embedded help topics in `app/backend/cmd/grid/skill/` back `grid skill` (including `operator.md`, `plan.md`, `skill.md`, and `mux.md`, documenting role-based `tab_<12>` Host & Plan Operators, atomic takeover/handoff, Tab-close reconciliation, ephemeral headless chores, whole-plan placement on multi-plan `plan_bindings`, `owner_host` fencing, deliberate handoff, `hop` missing-repo recovery, `op_id` retry reconciliation, and disconnect stale state). Keep their published counterparts in `docs/site/skill/` byte-identical and within the topic line budget (`skill_test.go`), alongside `internal/mcp/policy.go` tool descriptions. The CLI and `cmd/gridd` use separate entrypoints and the same Go module (`261231-jobx-plan-host-execution-reconnect-reconciliation`, `261231-lxsu-role-based-operators-headless-chores`).
