---
type: memory
description: "Cobra command construction, Grid host API vs MCP dispatch, canonical Tab URL resolution, non-replayable operations and CLI skill sources."
---
# CLI dispatch

**Domain**: grid

`app/backend/cmd/grid/root.go` builds the Cobra tree with `newRootCmd`. The persistent `--host` flag can reach different handlers depending on the command. Check `host_dispatch.go` and the command's own target resolver together. An operation routed through the API can still require a local service for setup.

| Entry point | Routing |
|---|---|
| `grid grid …` and `grid riff` | Native Grid host client. [Host resolution](/grid/hosts.md) applies before a request. Canonical Tab URL resolution (`grid grid resolve`, `grid grid tab *`) matches registered origins strictly without falling back to unrelated default or active hosts (261231-zt4b-https-tab-links-handoff-cleanup). `internal/gridclient.Client.MoveTab` and `grid grid tab move --json` decode and emit `gridv2.MoveTabResp` (`source_page_id`, `source_page_removed`, `target_page_id`, `tab`, `workspace`, `selection`, `idempotent_replay`) without a fabricated `page` field. |
| `grid tab url` | Emits canonical `https://<fqdn>[:port]/tab_<12>` for Grid Pages Tabs when the host has a registered HTTPS origin, or bare `tab_<12>` when none is configured — never `grid://` or legacy `/workspace/...` URLs. |
| `grid mux send/capture/kill/await/panes` | `isGridMuxInvocation` distinguishes Grid terminals from the tmux path (including canonical HTTPS Tab URLs and bare `tab_<12>` via `mux_grid.go`). Check [agent delivery](/grid/automation/agent-messaging.md) for stale-target protection. |
| `grid plan …` | Plan commands take the host API path except `init` and `auth`. `grid plan claim <KEY>` and `grid plan report <KEY> --pass\|--hold` manage `operator`-mode task acceptance and evidence (`--tab`, `--missing`, `--evidence`, `--op-id`), `grid plan issue mode <KEY> <mode>` sets explicit `exec:<mode>` labels, `grid plan policy` supports `--default-mode`, `--base-branch`, `--preview`, and `--dry-run`, `--mode` attaches `exec:<mode>` on `plan issue create`/`plan propose`, `plan show`/`frontier`/`issue show` surface effective execution mode or `"Choose execution mode"` and `quiet_summary`, `grid plan worktree cleanup <KEY>` safely removes clean retained worktrees, `grid plan preflight <KEY>` evaluates launch preflight checks, and `grid plan retry` supports `--worktree-mode resume\|fresh`, `--hint`, `--clone`, `--clone-url`, `--group`, and `--op-id` via `gridclient` (`doIdempotentPost` + `GET /api/grid/ops/{opId}` receipt reconciliation) (`270101-y3uj-plan-policy-worktree-preflight`). A bounded set of [planning operations](/grid/automation/planning.md) supports direct Linear access when the local service is unreachable. |
| `grid operator …` and `grid cron …` | API dispatch covers `grid operator` (resolving/spawning the visible `host_operator_tab_id` terminal Tab), `grid operator assign --tab <tab_id> \| --clear`, `grid operator status`, `grid plan bindings operator` (`--handoff-note`, `--expect-operator`, `--deliver-handoff`), check, brief, adopt, wake, request, Autopilot, tracking, and cron (`261231-lxsu-role-based-operators-headless-chores`). |
| `grid mcp tools/call` | Resolve the explicit MCP target. Commands forwarded as tools go through the [MCP policy](/grid/automation/mcp.md). A nested tool invocation cannot redirect itself with another `--host`. |
| `grid daemon`, `grid doctor`, desktop and update commands | Local lifecycle, installation or diagnostics. The configured remote default does not relocate them. |

## Canonical Tab URL & Bare ID Resolution

`resolveTabTargetAndClient` (`app/backend/cmd/grid/grid.go`) and `mux_grid.go` share the canonical URL contract (`gridv2.ParseCanonicalTabURL`) for `grid grid resolve`, `grid grid tab *`, `grid mux *`, and `grid tab url`:

- **Canonical HTTPS Tab URLs (`https://<fqdn>[:port]/tab_<12>`)**: Reject short names, `/_grid/`, query strings, fragments, IP literals, non-HTTPS schemes, and `grid://` launcher URLs. Match the origin strictly against registered remote HTTPS entries in `hosts.yaml` (`url`, verifying `host_id` on probe) or an explicitly matched local daemon `canonical_origin` (only when `--host`, `default_host`, and unresolved legacy defaults do not point elsewhere), failing visibly without fallback on unregistered origins, conflicting `--host`, identity mismatches, offline hosts, or missing/retired Tabs.
- **Bare Tab IDs (`tab_<12>`)**: Resolve against an unambiguous host context (`--host`, `default_host`, or local daemon) and fail closed on ambiguous or unknown host targets.

## Transport diagnostics

`internal/gridclient/client.go` defines request deadlines per operation. A terminal call gets 15 seconds by default, a riff launch 90 seconds, and a plan tick 300 seconds. Before retrying a timed-out launch, consult the receipt and [Autopilot state](/grid/automation/autopilot.md). Repeating an uncertain terminal send could execute the same input twice.

The embedded help topics in `app/backend/cmd/grid/skill/` back `grid skill` (including `operator.md`, `plan.md`, `address.md`, `tutorial.md`, `skill.md`, and `mux.md`, documenting the 5 execution modes `fab | code | agent | operator | human`, unset `"Choose execution mode"` hold, `default_mode`, `grid plan claim`/`report`/`issue mode`, evidence-gated `Done`, role-based `tab_<12>` Host & Plan Operators, atomic takeover/handoff, Tab-close and takeover claim reconciliation, ephemeral headless chores, canonical `https://<fqdn>[:port]/tab_<12>` links, `grid://open?url=...` browser handoff, whole-plan placement on multi-plan `plan_bindings`, `owner_host` fencing, deliberate handoff, `hop` missing-repo recovery, `op_id` retry reconciliation, and disconnect stale state). Keep their published counterparts in `docs/site/skill/` byte-identical and within the topic line budget (`skill_test.go`), alongside `internal/mcp/policy.go` tool descriptions. The CLI and `cmd/gridd` use separate entrypoints and the same Go module (`261231-jobx-plan-host-execution-reconnect-reconciliation`, `261231-lxsu-role-based-operators-headless-chores`, `261231-zt4b-https-tab-links-handoff-cleanup`, `261231-gtgb-execution-modes-claim-report-done`).
