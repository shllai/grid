# Plan Machine decisions

[Workspace and Tabs](../grid-pages/index.md) · [Host API](../api.md) · [SHL-150](https://linear.app/shllai/issue/SHL-150)

**Scope.** The [idle fix](https://github.com/shllai/grid/pull/20), [Linear connection and discovery](https://github.com/shllai/grid/pull/22) and [default workflows](https://github.com/shllai/grid/pull/23) underpin this design. The role, mode, placement and control changes below are Grid Pages targets. Use the installed `grid skill plan` for the verbs and modes supported by a particular build.

## Who owns a plan?

**Linear holds the plan.** Use the project for goals, policy, decisions and scope, native issues for work, and comments for evidence. GitHub supplies PR, review and CI facts. The server joins these with local bindings and attempts. A private second task database would drift when someone edits Linear directly.

**One selected host coordinates and executes the whole plan** ([SHL-153](https://linear.app/shllai/issue/SHL-153)). Its `gridd` checks `owner_host` and dispatches locally. Multiple independent plans may share the host's singleton Grid Pages v2 Workspace (`host_<12>`) via `plan_bindings` with independent bindings, attempts and Operators. A desktop client with no local daemon can manage plans directly on several remote hosts. This supersedes a proposal to have one coordinator dispatch through another `gridd`. Separate worker pools, per-issue placement and load balancing would require distributed recovery before there is a demonstrated need.

- **Capabilities, `hop` auto-clone & missing-repo recovery:** Resolve host execution capabilities (`hop`, `git`, `gh`, `wt`, `fab`, `linearAuth` on `GET /api/health`) and repository paths on the owning host. When a repo is registered in `hop` with `Cloned: false`, `planmachine.ResolveRepoRoot` auto-clones via `hop clone <name>` locally; when `hop`, configuration, registration, or git/SSH/HTTPS credentials are missing, `Tick` escalates with a structured `RepoResolutionError` (`RepoMissingReason`), surfaced in `repo_recovery` and recoverable via scoped `POST /api/plans/{id}/issues/{key}/clone-and-retry` (`grid plan retry --clone / --clone-url`).
- **Disconnect stale state & start-once reconciliation:** When the client disconnects from a host (`/ws/state` or `HostConnection`), `/plan/$id` keeps the last snapshot readable behind a non-fatal disconnected stale banner (`plan-disconnected-stale-badge` / `mobile-plan-disconnected-stale-badge`) and disables execution-host handoff offline; the owning host keeps ticking. On reconnect or retry, `SpawnOperatorTab` checks `Store.LookupCommittedOp`, `autopilot` preserves `Spawning` + `DispatchOpID` across ambiguous launch errors so `reconcileSpawning` attaches committed Tabs before any retry, and `retry` / `clone-and-retry` / `execution-host` reuse `op_id` via `GET /api/grid/ops/{opId}` and refuse duplicate launches (`409 attempt_already_running`) when a live worker already exists. A timeout or disconnect never transfers ownership or authorizes a second worker.
- **Deliberate handoff:** Moving a plan between hosts requires explicit `POST /api/plans/{id}/execution-host` (or `bind --takeover`). Handoff checks active workers strictly for *that* plan (allowing sibling plans on the same host to remain active), stamps `owner_host` on the destination, best-effort unbinds the handed-off plan on the prior host, and keeps `owner_host` fencing fail-closed even if the prior host is unreachable. Clicking a Tab on another host changes what the user sees, leaving execution in place.

## How much structure belongs in the graph?

| Linear concept | Display | Execution |
|---|---|---|
| Native project milestone | Collapsible chapter with progress. Collapse hides internal edges and bundles external blockers. | No issue key, worker or independent completion rule. |
| Parent issue | Dashed container around a multi-PR or multi-repo deliverable | Never dispatch the container. |
| Leaf issue | Card with one owner | Atomic unit of work. Split independently deliverable changes into leaves. |
| `blocks` | Directed edge from prerequisite to dependent | Gates readiness. A canceled or duplicate prerequisite needs explicit resolution. |
| `related` | Symmetric context in the Inspector | No arrow, gating, unlock count or cancellation propagation. |

Milestone and list order suggest a sequence. Only explicit blockers constrain it. This lets independent branches proceed when another branch stalls. A satisfied dependency normally requires `Done`. A configured same-repository stack or cherry-pick ladder can allow downstream work in review before merge. That early start does not certify delivery.

A **Plan Tab** is one view of the project. The DAG offers pan, zoom, Fit and a clickable minimap. The grouped List fits a narrow split. Follow Prerequisites, Blocks or Related in the Inspector and jump to a live worker Tab. Linked artifacts can render previews without a separate prototype mode. Each view has independent filters and viewport. Closing every view leaves the plan active. See [SHL-188](https://linear.app/shllai/issue/SHL-188) and [SHL-191](https://linear.app/shllai/issue/SHL-191).

### 3-Layer DAG Grouping & Per-Tab Persistence

- **Native Milestones → Parent `CONTAINER` → Leaf**: When `GET /api/plans/{id}` includes native `milestones`, the DAG and List views group visible issues into collapsible Milestone chapters in server `(sort_order, name, id)` order (with a trailing `No milestone` group only when unassigned issues exist alongside Milestones). Plans with zero native Milestones preserve the existing 2-layer Parent → Leaf layout without empty wrappers.
- **Milestone collapse & cross-milestone edge bundling**: Each Milestone header displays a collapse toggle (`▾`/`▸`) and leaf progress rollup (`done/total`, completion checkmark, running/needs-you counts). Collapsing a Milestone hides its internal Leaf cards, internal Parent frames, and strictly internal `blocks` edges, renders a compact summary card, redirects cross-milestone `blocks` edges onto the summary card, and deduplicates parallel edges sharing `(effectiveFrom, effectiveTo)` into one bundled edge with a `×N` count badge and worst-case status priority (`canceled` > `pending` > `stacked` > `satisfied`).
- **Independent per-Tab collapse & clickable minimap**: Read-many `kind: "plan"` Tabs persist collapsed Milestone IDs independently inside `PlanTabViewport.Filters["collapsed_milestones"]` (sorted comma-separated IDs) without requiring a SQLite schema migration past v3. Clicking or dragging inside the floating minimap pans the DAG viewport smoothly and syncs the per-Tab viewport state.
- **Context links & Superseded styling**: Symmetric `related` links appear exclusively in the Issue Inspector's **Related (context)** section (never creating DAG arrows, waves, or unlock counts). Issues carrying `Superseded by <KEY>` comments in `Canceled` state expose `superseded_by` on `GET /api/plans/{id}` and render a distinct `Superseded → <KEY>` badge across DAG, List, and Inspector views.

## Which states need to exist in Linear?

[SHL-189](https://linear.app/shllai/issue/SHL-189) removes the team-admin prerequisite of creating custom states. Use `Backlog` for intentionally deferred work, `Todo` for eligible work subject to checks, `In Progress` for active work, `Done` for completion and `Canceled` or `Duplicate` for abandoned work. Map `In Review` when available. Otherwise derive review from an open GitHub PR without writing a synthetic Linear state or altering the cached graph.

**Needs You** combines unblocked human work in Todo with active escalation, missing-result, canceled-blocker and drift alerts. Record a specific, idempotent comment. Avoid creating or writing a custom `Needs Input` state. Legacy alerts can still be read. An explicit retry records a clearing comment. Fingerprint direct upstream results at dispatch so a changed answer pauses the affected work without stopping unrelated branches.

## Who operates the plan?

Deterministic scheduling, enqueueing and PR checks belong to `gridd`. An interactive chat may be busy, idle or gone. Making a hidden daemon terminal responsible for progress would tie scheduling to that chat's lifecycle.

| Role | Binding and behavior |
|---|---|
| Plan Operator | Zero or one terminal Tab (`plan_bindings.operator_tab_id`, `tab_<12>`) per bound plan. Assign any existing terminal Tab (`kind == "terminal"`; non-terminal Tabs fail with `400 invalid_request`) from the Tab Toolbar, the Plan Tab Toolbar, `Cmd+K`, or `grid plan bindings operator`. |
| Host Operator | Optional zero or one terminal Tab (`workspace.host_operator_tab_id`, `tab_<12>`) per host Workspace for host-wide operations and coordination across independently bound plans. Retires the hidden `rk-daemon/_rk-operator` tmux singleton; `grid operator` / `grid operator assign` and `POST /api/operator/start` bind visible terminal Tabs. |
| Automated chores | Run `fix-tab-name` and `HostLoop` headless triage as ephemeral one-shot `exec.CommandContext` (`gig run --stream`) chores inside `gridd` with bounded concurrency, per-chore timeouts, and restart-safe orphaned-run cleanup. Never inject automated prompts into interactive Plan or Host Operator Tabs. |

Atomic takeover checks `expected_rev` CAS (and optional `expected_operator_tab_id`, returning `409 rev_conflict` on mismatch) inside one SQLite `IMMEDIATE` transaction, demotes the prior Tab without killing or closing it, computes and returns a compact `OperatorHandoffSummary`, and delivers the summary text best-effort to the new Operator Tab only when idle/ready. Moving a Tab across Pages on the same host preserves both Plan and Host Operator bindings. Closing a worker Tab or Operator Tab reconciles SQLite bindings atomically and separately reconciles `operator/state.yaml` via `operator.ReconcileTabClose` — clearing live bindings / releasing Operator claims and stamping interruption alerts without ever setting `DoneAt` or marking work succeeded. Closing a `plan` view Tab leaves bindings and Operators untouched. See [SHL-192](https://linear.app/shllai/issue/SHL-192).

## What counts as done?

[SHL-147](https://linear.app/shllai/issue/SHL-147) and [SHL-193](https://linear.app/shllai/issue/SHL-193) supersede the four-mode proposal and the earlier mix of labels for actor, artifact and workflow. Show **one effective execution mode** per issue, resolved deterministically in strict precedence:

1. **Explicit issue choice:** `exec:<mode>` label (provisioned by `EnsureTeamSchema` with zero custom workflow states), `mode:<exec_mode>`, or explicit legacy `kind:` label (`kind:decision`/`kind:gate` → `human`, `kind:build` + `mode:plain` → `code`, `kind:build` → `fab`, `kind:research`/`kind:prototype` → `agent`). **Explicit `human` choices are always preserved**, even when `default_mode` is configured.
2. **Intentionally configured plan default:** `## Policy default_mode` (`fab | code | agent | operator | human`, updated via `POST /api/plans/{id}/policy` / `grid plan policy --default-mode`).
3. **Unset hold:** When neither the issue nor `## Policy default_mode` names a mode, resolution returns unset (`""`, `execution_mode_source: "unset"`), `ComputeFrontier` places the issue in `Needs You` (`BlockerChooseExecutionMode` / `"Choose execution mode"`), and `Tick` never dispatches it.

| Mode | Who works | Dispatch & claim behavior | Evidence required for completion (`VerifyCompletionEvidence`) |
|---|---|---|---|
| `fab` | Worker running the full Fab pipeline | `RunnerFab`, `Plain: false`, `DeliverablePR` (escalates fail-closed if repo lacks `fab/`) | Verify current attempt's PR merged or eligible auto-merge (`deliver`, `merge_mode`, `base_branch`, green CI, `canAutoReadyDraftPR`). |
| `code` | Direct coding worker without Fab stages | `RunnerPlain`, `Plain: true`, `DeliverablePR` | Same PR, `base_branch`, and merge checks. |
| `agent` | Non-PR worker for investigations, mocks or verification | `RunnerPlain`, `Plain: true`, `DeliverableResult` (allowed under `authority: explore`, exempt from `review_cap`) | Verify `## Result` belongs to the current attempt (`Result.UpdatedAt >= DispatchedAt`), worker finished (`IdleFloor`/no active sibling), no canceled blocker, and no upstream drift. |
| `operator` | Assigned Plan Operator in an existing terminal | Never spawns a worker Tab; stays queued in `Ready` while Operator is absent or busy | Active unreleased current-attempt claim (`grid plan claim <KEY>`) bound to the current Plan Operator Tab AND `--pass` report (`grid plan report <KEY> --pass <evidence>`) matching `AttemptSeq` with non-empty evidence, no canceled blocker, and no upstream drift. |
| `human` | Person resolving a decision, gate or discussion | Never auto-dispatched | Explicit human resolution (`grid plan answer` / `RecordAnswer`). |

For Operator work, leave the item queued in `Ready` while the Plan Operator is absent or busy (zero spawned worker Tab, zero escalation). `POST /api/plans/{id}/issues/{key}/claim` (`grid plan claim <KEY>`) durably persists `AttemptSeq`, `OperatorTabID`, and `ClaimedAt` in `operator/state.yaml` before moving Linear to `In Progress`. `POST /api/plans/{id}/issues/{key}/report` (`grid plan report <KEY> --pass|--hold`) requires an active claim matching the currently assigned Plan Operator Tab: `--pass` requires non-empty evidence and writes the `## Result` comment and attempt report before running `VerifyCompletionEvidence` and writing Linear `Done`; `--hold` requires a reason or `--missing` checks, never sets `DoneAt`, posts an idempotent `OperatorHoldCommentPrefix` alert (`Needs You` / `BlockerOperatorHold`), and keeps dependents blocked. Plan Operator takeover or clear (`POST /api/grid/plan-bindings/operator`) runs `operator.ReconcileOperatorTakeover` before delivering `OperatorHandoffSummary`, releasing active claims with `ClaimReleasedReason: "takeover"` while preserving `AttemptSeq` so late reports from the demoted Tab fail closed; `Tick` reconciles released claims back to reclaimable `Ready` (`ActionReconcileOperatorClaim`) without marking `Done`.

Linear `Done` is the outcome. **Before Grid writes `Done`, `gridd` checks the current attempt's evidence via `planmachine.VerifyCompletionEvidence`.** Block manual `Done` via `POST /api/plans/{id}/issues/{key}/state` (`grid plan issue state`) and in the Inspector for all non-`human` modes (`fab`, `code`, `agent`, `operator`, and unset). A prior attempt's report or `## Result`, arbitrary comment, Tab exit or idle observation cannot establish success. Failed or inconclusive checks keep dependents blocked. Record result evidence before changing workflow state so an interrupted write can be reconciled. Set or change an issue's explicit mode with `POST /api/plans/{id}/issues/{key}/mode` (`grid plan issue mode <KEY> <mode>`).

### Why idle caused a false alert

[SHL-167](https://linear.app/shllai/issue/SHL-167) concerned non-PR research and prototype workers. A brief idle sample between tool calls looked like the end of an attempt, prompting a premature missing-result alert. Keep three observations separate.

1. **Activity.** Active, working, waiting, unknown, unreadable or briefly idle workers stay in flight. An active sibling also prevents completion. Renewed activity overrides a stale finish timestamp for escalation and draft-PR readiness.
2. **Attempt end.** The delivered guard records a monotone `done_at` on exit, explicit stopped/exited state or timestamped idle of at least three minutes (`IdleFloor`) with no active sibling. A verified result can take the idle/stopped/exited path immediately. A finished attempt lacking its result raises a single alert.
3. **Outcome.** Reconcile a late `## Result` only against its own still-active missing-result alert once work has finished. Require a result at least as recent as the alert, no canceled blocker and no upstream drift. Preserve unrelated holds. Release eligible dependents once without rerunning the worker.

For example, working → idle → working → verified result must produce no early alert or duplicate dispatch. A long-lived Operator needs its explicit claim and report even when idle.

## What can a user change mid-flight?

| Control | Decision and reason |
|---|---|
| Issue state | Start with single-issue Backlog ↔ Todo in Inspector and List. Sending active work to Backlog stops future dispatch and retries while the live worker continues. Check `updatedAt` and surface conflicts or permission errors. Defer bulk edits. |
| Pause and retarget | Stop new dispatch, leave workers alone and preview affected tasks, branches, PRs, dirty or unpushed work and downstream blockers. Keep the issue with a new attempt for the same repo and deliverable. If either changes identity, link a replacement, preserve evidence, rewire blockers and distinguish supersession from delivery or cancellation. Keep later waves in Backlog. |
| Authority | `explore` permits investigation, `build` adds implementation and PRs, `deliver` allows eligible green PRs to merge. Preview immediate merges before confirming promotion in the toolbar. Releases require separate authorization. |
| Base branch | Snapshot `base_branch` at dispatch. Edits apply to future attempts. Flag existing old-base PRs for explicit review to avoid silently retargeting or merging them. |
| Recovery | Keep worker worktrees by default for testing and follow-up. Offer Resume, Fresh worktree and Safe cleanup. Protect uncommitted edits, untracked files and unpushed commits. |
| Launch | Show repo, base, mode and `WORKTREE_INIT_SCRIPT` before dispatch. Catch Fab initializer mismatches early. Preserve the first error separately from retry failures. The toolbar should explain why a plan is quiet and what to do next. |

For routine maintenance, propose overlap, stale-task and redundant-edge fixes before editing. A full graphical diff and batch undo system would add cost to small, reviewable changes. Prefer composable `grid plan` commands for project creation, milestone creation/listing/assignment, duplication, supersession and relating or unrelating issues. Show the Linear account, team and project, support `--dry-run` and `--json` on mutations and keep planning separate from dispatch. See [SHL-190](https://linear.app/shllai/issue/SHL-190), [SHL-191](https://linear.app/shllai/issue/SHL-191) and [SHL-194](https://linear.app/shllai/issue/SHL-194).

### Single-Issue Linear State Controls

- **Direct Inspector & List controls (v1 single-issue only)**: Non-container leaf issues expose direct single-issue transitions (`Backlog ↔ Todo/Ready` using team-native labels from `team_states`, plus `In Progress → Backlog`) directly in `IssueInspector` and inline per row in List mode. Multi-select bulk state changes are explicitly excluded from v1, and manual `Done` remains blocked for all non-`human` execution modes (`409 manual_done_blocked`).
- **Non-interrupting `In Progress → Backlog`**: Transitioning active work to `Backlog` updates Linear cleanly and returns `worker_still_running` and `live_tabs` without killing or closing any live worker Tab/process or deleting its worktree. `planmachine.Tick` never auto-repairs, auto-retries, or re-dispatches an issue in `Backlog` even when a live or exited Autopilot attempt exists.
- **Optimistic concurrency & permission surfacing**: State writes carry `expected_updated_at` (`issue.updated_at`). `POST /api/plans/{id}/issues/{key}/state` re-reads the live issue from Linear before mutating and aborts with HTTP `409 Conflict` (`code: "stale_issue"`, `current_state`, `current_canonical_state`, `current_updated_at`) on millisecond mismatch. Linear HTTP `403` and GraphQL `FORBIDDEN` / `PERMISSION_DENIED` / `AUTHENTICATION_ERROR` failures map to HTTP `403` (`code: "linear_permission_denied"`), surfaced cleanly in the UI with a Refresh action on stale edits.

### Pause & Retarget Flow

- **Durable dispatch pause (`POST /api/plans/{id}/pause`)**: Pauses or resumes dispatch via Linear's native `ProjectStatusPaused` (falling back to `## Policy paused: true` when a workspace lacks a `paused` project status) and broadcasts `/ws/state` `event: plans`; resuming wakes bound workspaces. When `linear.IsPlanPaused(project)` is true, `planmachine.Tick` sets `DispatchPaused: true` and skips all new `AIFrontier` dispatches, retries, and `ActionRepairClaim` spawns while continuing to reconcile merged PRs and verified results for already-running workers untouched.
- **Read-only Retarget preview (`POST /api/plans/{id}/retarget/preview`)**: Inspects affected issues (defaulting to active `In Progress`, `In Review`, and `Ready`/`Todo` leaves when `issue_keys` is omitted) on the owning host via bounded `exec.CommandContext` git calls, reporting live worker Tabs, branch names, open PRs, dirty/untracked/unpushed worktree counts, direct dependents, and transitive `downstream_blockers` (with `would_move_to_backlog` counts).
- **Retarget apply (`POST /api/plans/{id}/retarget`)**: Idempotent via `op_id` (`beginPlanOp`). Pre-validates all `RetargetStrategy` values (`keep_issue` | `replace_issue`), optional `expected_updated_at` (`409 stale_issue`), and cycle-safety for `blocks` rewiring (`409 retarget_cycle`) before mutating Linear:
  1. Pauses dispatch when `pause_dispatch` is true (default) without interrupting running workers.
  2. **`keep_issue`**: Posts a structured retarget comment and moves the issue to `Backlog` (or `Todo`/`Ready`) for a fresh attempt.
  3. **`replace_issue`**: Creates a linked replacement issue in Linear inheriting milestone, parent, and labels; posts a consolidation comment preserving `linear.PreservedConsolidationURLs`, open PR URL, branch/worktree context, and `## Result` excerpt; rewires incoming `B blocks old` → `B blocks replacement` and outgoing `old blocks D` → `replacement blocks D` while deleting `old blocks D` (`DeleteRelation`) so downstream work never hits a fail-closed `canceled_edge` hold; creates a symmetric `related` link; posts `Superseded by <NEW-KEY>` on `old`; and moves `old` to `Canceled` (derived as `superseded_by: <NEW-KEY>`).
  4. **`keep_later_waves_backlog`** (default true): Moves downstream non-terminal `Todo`/`Ready` issues to `Backlog` so later waves remain deferred until the user resumes and promotes them.

### Composable planning CLI

The pure-Linear planning verbs ([SHL-190](https://linear.app/shllai/issue/SHL-190)) route daemon-first through `/api/plans/*` (refreshing `MultiHostCache` and broadcasting `event: plans` when `gridd` is running) with direct Linear fallback when local `gridd` is unreachable (disabled under `--host` and MCP tool calls). Every mutating verb supports `--dry-run`, `--json`, and `--account <org>`, prints `target: account=... · team=... · project=...` before mutating in human mode (and embeds structured `result.target` in JSON envelopes), and **never** writes `state.db`, writes `operator/host.wake`, or triggers `tick` / workspace dispatch.

| Command | Behavior |
|---|---|
| `grid plan project create --name <name> [--team <KEY>] [--status <type>] [--authority ...] [--no-link] [--dry-run] [--json]` | Creates a Linear Project (auto-selecting the sole team or requiring `--team`), merges policy flags into `Project.content ## Policy`, and attaches the `plan` project label by default (`--no-link` opts out) without binding a workspace. |
| `grid plan milestone list [<project-id>] [--json]` | Lists native Linear Project Milestones sorted by `(SortOrder, Name, ID)`. |
| `grid plan milestone create [<project-id>] --name <name> [--desc ...] [--target-date YYYY-MM-DD] [--sort-order <n>] [--dry-run] [--json]` | Creates a native Project Milestone idempotently (reuses case-insensitive name match without duplicating). |
| `grid plan milestone assign <issue-key>... (--milestone <name-or-id> \| --clear) [--project <id>] [--dry-run] [--json]` | Batch-assigns or clears a Project Milestone across one or more issues after pre-validating every key and single-project membership. |
| `grid plan issue duplicate <source-key> <canonical-key> [--reason ...] [--no-preserve-links] [--dry-run] [--json]` | Posts an idempotent consolidation comment on `<canonical-key>` preserving `<source-key>`'s issue link, deduplicated `http(s)` URLs from description/comments, and source relation summary, wires Linear's `duplicate` relation, comments on `<source-key>`, and moves `<source-key>` to `Duplicate` (falling back to `Canceled` on default teams without `Duplicate`). Warns without auto-rewiring if `<source-key>` carries outgoing `blocks` edges. |
| `grid plan issue supersede <old-key> <replacement-key> [--reason ...] [--no-preserve-links] [--dry-run] [--json]` | Preserves `<old-key>`'s links and relations on `<replacement-key>` via an idempotent consolidation comment, wires a symmetric non-blocking `related` relation, comments on `<old-key>`, and moves `<old-key>` to `Canceled`. |
| `grid plan issue relate\|unrelate <issue-a> <issue-b> [--dry-run] [--json]` | Idempotently adds or removes symmetric non-blocking `related` links (matching forward and inverse relations in either direction) with zero impact on `blocks`. `grid plan issue show` prints `Milestone` and `Related` when present. |
