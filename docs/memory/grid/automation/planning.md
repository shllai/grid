---
type: memory
description: "Composable grid plan commands, preview and routing rules, milestones, issue consolidation and relation handling."
---
# Planning commands and mutations

**Domain**: grid/automation

## Request path

`app/backend/cmd/grid/plan_project.go`, `plan_milestone.go` and `plan_issue_planning.go` validate flags and forward requests through `internal/gridclient` to `api/plans_planning.go`. The shared workflows live in `internal/linear/planning.go` and `consolidate.go`. Server writes invalidate the relevant [account cache](/grid/automation/linear-accounts.md) and notify live plan viewers. Planning commands do not dispatch workers.

These pure Linear commands can call Linear directly when the server is unreachable. `canFallbackPlanLinkDirect` requires a typed `ErrKindUnreachable` and refuses an explicit `--host` or an MCP tool child. Authentication, validation and API errors propagate. The direct path never writes Grid's store or host wake marker. Binding, retry and tick rely on the server.

Mutating planning verbs accept `--dry-run` for target and action previews and `--json` for structured receipts. Verify the account, team and project before using a mutation. Dry runs can still read Linear to resolve identifiers.

## Project and milestone operations

- `grid plan project create` validates name, description, content and policy inputs. Only one of description and content can consume stdin. Creation attaches the `plan` project label unless `--no-link` is set.
- `grid plan bindings {list,bind,unbind,operator}` targets the API v2 host plan-binding routes (`GET /api/grid/plan-bindings`, `POST /api/grid/plan-bindings/{bind,unbind,operator}`) with qualified `<org>:<project>` plan keys, optional opaque `--operator` / `--tab` (`tab_<12>`) or `--clear`, CAS `--expected-rev`, and `--op-id`.
- `grid plan milestone list` returns native milestones in sort order, then name and ID. Creation resolves an existing case-insensitive name to avoid duplicate milestones. `grid plan milestone assign <issue-key>...` takes either `--milestone <name-or-id>` or `--clear`. Keeping the milestone out of positional arguments makes issue-shaped names unambiguous.
- `grid plan propose` creates a Backlog item and can record a parent and native dependency edges. A parent with children becomes a container. Explicit workflow state and dependency checks determine readiness.

## Consolidating work

`grid plan issue duplicate <source-key> <canonical-key>` and `grid plan issue supersede <old-key> <replacement-key>` write an idempotent consolidation comment on the destination by default. The flag `--no-preserve-links` skips this comment. The comment includes the source issue link, unique HTTP(S) links from descriptions and comments, and a relation summary. Duplicate uses the team’s Duplicate state if available, falling back to Canceled. Supersede closes the source as Canceled. Review dependency warnings before closing work. The commands leave existing blocker edges in place because silently moving an edge can introduce a cycle.

`grid plan issue relate` and `unrelate` manage symmetric context links. The [scheduler](/grid/automation/plan-machine.md) follows directed `blocks` edges only. To split a leaf, establish the child dependencies before removing parent edges. Otherwise downstream work can become eligible too early or remain blocked by a container.
