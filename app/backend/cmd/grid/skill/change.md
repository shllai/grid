# Grid skill: change

Use when the user wants a large repository change coordinated through one operator:
**Host/Plan Operator Tab (`tab_<12>`) → worker worktrees → integration branch → PR → main**.
This is a workflow for operating Grid, shipped as `grid skill change` with the binary.
Honor the repository's instructions and the user's existing authorization throughout.

## Establish the change

Derive or confirm the host, absolute repository path, target remote/branch, scope and
acceptance checks. Use the user's target branch; otherwise derive the remote default.
Check live `grid operator status --json` and `grid_workspace` / `panes` first for an
operator already coordinating this same change. Reuse that work instead of spawning a
duplicate. Each host has one singleton Workspace (`host_<12>`) and one lazy `gmuxd`
engine; tools on one MCP endpoint operate only on that host.

Assign a unique change label and integration branch, such as `payments-retry` and
`change/payments-retry`. Labels allow 1–64 letters, digits, underscores or hyphens.
Record the actual identities; examples here are placeholders, never facts to assume.

## Bootstrap through MCP or CLI

| Step | Tool and inputs | Evidence to retain |
|------|-----------------|--------------------|
| Discover | `grid_workspace()` and `panes()` | Observation time, live Pages/Tabs, Host Operator Tab (`host_operator_tab_id`) if present |
| Start/locate operator | `operator(dir)` | `{host_id, page_id, tab_id, created, url?, dir?, dir_rung?}` |
| Check operator | `panes()` and `capture(target, lines)` if needed | Live agent evidence and any boot/trust/login wall; creation alone is not readiness |
| Hand off | `send(target, message)` (or `operator_request(template, text)`) | Delivery or request receipt; pass the returned `tab_<12>` target |
| Wait / inspect | `await(target, until, timeout)` and `panes()` | Live `tab_<12>` identities, cwd, lifecycle, and errors |
| Ask for status | `operator_request(template)` (`template: "brief-me"`) | Submission receipt; operator's subsequent report is separate |

Inspect before retrying creation or a timed-out operator launch (or check an interrupted
API v2 mutation with hidden `grid op <op_id> --json`): it may already exist.
An existing Host Operator Tab is returned idempotently with `created:false`; `dir` does
not relocate it. Verify its cwd and existing assignment before handing it a new project.
Operator creation receipts do not certify boot or kickoff delivery. MCP can time
out at 45s while the CLI's kickoff wait is longer; inspect the existing Tab
before retrying. Wait for a live agent and judge any wall with `capture(target, lines)`
before handoff. Resolve trust/geometry issues (`answer(target, key)`); escalate login
walls to the human. Do not run a readiness sentinel after the CLI may already have
delivered its kickoff.
Launching the operator needs fab and its configured provider; `operator_request` needs
`gridd`. Report a missing dependency or login wall precisely; do not create credentials
or silently redirect the job to another host.

CLI equivalents (JSON receipts have the standard `ok`/`result` envelope):

```sh
grid operator status --json
grid operator --dir /abs/repo --json
grid workspace show --json
grid term list --json
grid term send tab_<12> '<handoff>' --json
```

## Handoff contract

Send one work item with resolved identities, scope, checks, worker budget, artifact
path and one completion mode. Derive values from the user and repository; choose a
small worker cap from available capacity when none was supplied. Resolve all
placeholders before delivery. Default to `prepare-pr` when merge permission is
absent; use `merge-after-checks` only when the user has authorized that merge.
Preserve authorization already given; do not ask again merely to repeat it.

> Coordinate this change through completion. Read `grid skill change`.
> Change ID: <stable identity>; host: <host>; operator tab: <tab_id or url>.
> Repository: <absolute repository path>; target: <remote>/<branch>.
> Integration branch: <branch>; status artifact: <absolute file path>.
> Scope: <requested behavior and relevant exclusions>.
> Acceptance: <observable outcomes and required validation>.
> Worker limit: <maximum concurrent workers>.
> Completion mode: <prepare-pr OR merge-after-checks, choose one>.
> Merge authorization: <user's instruction granting this merge, or not granted>.
>
> Inspect existing work and instructions, record the target SHA, and create or
> resume the isolated integration worktree without resetting existing work.
> Report the plan and identities, then continue; a plan alone is not completion.
> Give each useful worker a bounded task, base SHA, worktree, checks and result
> path. Workers return committed branches and evidence to you; they must not
> merge the target branch. Coordinate overlaps and dependencies. Collect results,
> integrate ready work, resolve conflicts and validate the combined PR head.
> Push the integration branch and create/update one integration PR. In prepare-pr
> mode, return it for review. In merge-after-checks mode, follow repository merge
> policy after required checks/reviews pass and verify the merge in the remote target.
> Update the status artifact at milestones. Report branch/head, worker outcomes,
> exact checks and results, PR URL, blockers and the next action; after a merge,
> include its verified target commit. Report missing prerequisites precisely.
> Keep server, panes and worktrees until cleanup is requested. Include archive
> changes only when requested.

After bootstrap the user steers the operator; the operator coordinates workers.
Do not send the same request to worker panes as well. Use `user-message` for
conversation; it is never queued. Other fitting templates protect a busy operator
by queueing. A successful request means accepted/queued, not that the work finished.

## Operator execution

1. Inspect git status, repository instructions and existing worktrees. Fetch the
   selected remote and record the target head SHA. Create a separate integration
   worktree/branch from that SHA using the repository's supported worktree tool.
   Keep the user's checkout intact. Operate with explicit worktree paths.
   If the integration branch or artifact directory already exists, reconcile its
   recorded target and worker state before resuming; never reset it or duplicate it.
2. Create only useful workers, with bounded tasks and separate worktrees/branches
   based on the integration branch. Give each worker scope, acceptance checks and
   an absolute result-file path. Use `grid riff`/fab per repository conventions;
   verify readiness before delivery (`grid skill messaging`). A parked login needs
   human attention. After delivery, use lifecycle/file waits, not readiness probes.
3. Track ownership and dependencies. A worker result names its branch, commit SHA,
   changed files, checks run and blockers. Commit and inspect the result before
   integrating; `idle` alone does not mean ready to merge. Coordinate overlapping
   changes before integration and keep uncommitted work out of merges.
4. Integrate ready branches into the integration worktree, following the repo's
   merge policy. Resolve conflicts there, verify the intended commits and inspect
   the combined diff against the current target. Run required combined checks.
   Changes to the target branch or integration diff invalidate affected checks.
5. Push the integration branch and create/update one PR against the target. Its
   description covers the final behavior, worker contributions and validation.
   Archive completed changes only when requested and according to repo rules;
   review and validate the combined archive diff in the integration PR too.
6. In authorized `merge-after-checks` mode, verify the current PR head, required checks/reviews,
   branch policy and conflicts, then use the repository's normal merge method.
   Record the merged commit and verify it is in the remote target. Otherwise
   report the reviewable PR and the exact remaining action. Never force push main.

## Durable status and completion

Keep coordination artifacts outside the committed product diff, for example under
the absolute git common directory at `grid/change/<label>/`. Record scope,
target SHA, integration branch/worktree, operator identity, each worker's identities,
result paths/commits/checks, integration checks, PR URL, blockers and observation time.
Update the artifact at milestones and report a short summary in the operator chat.

Read result files with the available host/file tools; `panes()` reports lifecycle,
not task completion or merge readiness, and MCP request receipts contain no reply.
Use `capture(target, lines)` to judge a stuck screen, not to parse a transcript or proof of success.
A partial fleet read is incomplete evidence: retain errors and follow up on that host.

The final report names the PR, checks, integration head and remaining blockers.
Claim merged only after verifying the remote target contains the merge. Preserve
panes/worktrees for follow-up; committing archives never implies runtime cleanup.
