# Intake: Run each plan on its selected host and reconcile reconnects

**Change**: 261231-jobx-plan-host-execution-reconnect-reconciliation
**Created**: 2026-12-31

## Origin

Initiated via `/fab-new` from Linear issue **SHL-153** under Plan **Grid Pages (`960a9fcf1722`)** (`authority: deliver`, `merge_mode: merge-auto`, `base_branch: main`).

> **SHL-153 — Run each plan on its selected host and reconcile reconnects**
>
> After SHL-184 and SHL-185 merge, use the plan host selector and the new multi-plan bindings. Work independently of SHL-194’s launch preflight UI.
>
> - Selecting one host for the whole plan makes its gridd the sole coordinator and local executor. Fence scheduling using owner_host. Resolve repositories, worktrees, tools and credentials on that host. A desktop with no local daemon can manage plans on several hosts.
> - Use configured host capabilities and hop for a missing clone. If configuration or credentials are missing, explain what is missing and offer a scoped clone and retry action. Reuse the same operation ID on an ambiguous retry.
> - On client disconnect, keep the plan running and show stale state until reconnect. Reconcile existing attempts before any retry. Never fail over automatically. Require deliberate ownership handoff before another host can schedule the plan.
> - Per-issue placement, dispatch between daemons and worker pools are out of scope.
>
> **Completion test** — Run two plans on one host and another on a second host. Verify local-only launches, missing repo recovery, owner fencing and reconnect after a dropped launch response. Prove each attempt starts once.
>
> **In this PR** — Update the plan and client–server specs and grid skill plan for whole-plan placement, handoff and recovery.

## Why

Grid Pages cut over `gridd`, CLI, MCP, UI, and `Grid.app` to the one-Workspace-per-host model (`host_<12>`) with multi-plan host bindings (`plan_bindings` in schema v3, SHL-203/SHL-206) and ported the execution-host selector (`POST /api/plans/{id}/execution-host`, SHL-184). However, several holdovers and gaps prevent whole-plan execution on a selected host from working reliably end-to-end:

1. **Multi-plan placement & handoff still enforce the legacy single-plan-per-workspace constraint.** `app/backend/api/plans.go` (`planBindings`) collapses `plan_bindings` into `map[hostID]planRef`, overwriting earlier plans whenever >1 plan is bound to the host. `app/backend/api/plans_execution_host.go` (`pickEligibleWorkspace`, `probeRemotePlanExecutionTarget`) treats `boundToOther` as a fatal conflict, blocking a user from binding or handing off a second plan onto the same Grid Pages v2 host Workspace (`host_<12>`). Handoff also leaves stale local bindings on the previous owner host.
2. **Missing checkouts and missing host configuration/credentials are not diagnosed or recoverable.** `app/backend/internal/planmachine/repo.go` (`ResolveRepoRoot`) checks only `r.Path != ""` and ignores `hop.Repo.Cloned == false`, returning a nonexistent directory path that fails later during `wt create`. When `hop` is missing, `hop.yaml` is unconfigured, a repo is unregistered, or git/SSH/HTTPS credentials are missing, `gridd` emits an opaque error instead of explaining what is missing on the owner host and offering a scoped clone-and-retry action. `GET /api/health` also omits execution-readiness capabilities (`hop`, `git`, `gh`, `wt`, `fab`, `linearAuth`).
3. **Ambiguous retries after dropped launch responses can duplicate work or fail with idempotency conflicts.**
   - `gridpages.Service.SpawnOperatorTab` reads a fresh `doc.Rev` and wall-clock `note.At` timestamp before calling `CreateTab`, so retrying with the same `op_id` after a dropped response or restart computes a different digest and fails with `IdempotencyConflictError` instead of replaying the committed `OperatorTabResult`.
   - `autopilot/spawn.go` (`launchWithPolicy`) clears `Spawning` and `DispatchOpID` on any `err != nil && !opened`, erasing the operation ID even when the error was ambiguous (dropped response / canceled context after store commit).
   - `POST /api/plans/{id}/issues/{key}/retry` neither accepts an `op_id` for idempotent replay nor reconciles existing in-flight/committed attempts before resetting an issue to `Ready`.
4. **Client disconnects do not render stale plan state or reconcile cleanly on reconnect.** On `/plan/$id` (desktop and mobile), `detail.stale` only reflects Linear rate-limiting; when the client's `/ws/state` socket or `HostConnection` disconnects from `gridd`, the UI does not clearly distinguish stale disconnected state from live state, does not guard offline handoff mutations, and does not reconcile pending ambiguous operations on reconnect.
5. **Specs and `grid skill plan` lag behind Grid Pages placement, handoff, and recovery.** `app/backend/cmd/grid/skill/plan.md` still documents the legacy `xk` / tmux `@rk_srv_plan_project` model, and `docs/specs/plan-to-plan/spec-plan-machine.md`, `docs/specs/client-server.md`, and `docs/specs/api.md` need concrete placement, handoff, missing-repo recovery, and reconnect reconciliation contracts.

## What Changes

### 1. Whole-Plan Multi-Plan Placement, Owner Fencing & Deliberate Handoff

- **Fix multi-plan binding enumeration (`app/backend/api/plans.go`, `app/backend/api/plan_bindings_v2.go`)**:
  - Replace single-plan-per-workspace `planBindings(ctx)` usage in Grid Pages v2 paths with `planBindingsByRef(ctx)` (or a multi-plan slice map `map[string][]string`) so multiple independent plans bound to the singleton `host_<12>` Workspace never overwrite each other.
  - Ensure `GET /api/plans`, `GET /api/plans/{id}`, `POST /api/plans/{id}/bind`, `POST /api/plans/{id}/execution-host`, and `POST /api/plans/unbind` operate cleanly when 2+ plans share one host Workspace.
- **Update execution-host selection & handoff for Grid Pages v2 (`app/backend/api/plans_execution_host.go`)**:
  - Recognize Grid Pages v2 hosts (where `GET /api/grid/workspace` returns `host_<12>`) as multi-plan hosts: NEVER reject binding/switching a plan to a host Workspace just because another plan is already bound to that same `host_<12>`. Retain single-plan-per-workspace collision checks only for legacy non-Grid tmux peers (if still probed via `/api/servers` fallback).
  - Enforce deliberate ownership handoff:
    - Refuse handoff (`409 Conflict`) whenever active workers or local/remote active attempts exist for *this* plan (while allowing independent sibling plans on the same host to have active workers without blocking this plan's handoff!).
    - Require explicit `POST /api/plans/{id}/execution-host` (or `POST /api/plans/{id}/bind` with `takeover: true`) to move `owner_host`; never transfer `owner_host` automatically on timeout, disconnect, or peer outage.
    - On successful handoff from Host A to Host B, bind on Host B (stamping `owner_host: <Host B>` in Linear `## Policy`), and best-effort unbind *this* plan's `plan_bindings` row on the previous owner host (`POST /api/plans/unbind` with `plan_key` or local `PlanBindingsService().Unbind`) so the former host stops polling/ticking the handed-off plan, while `owner_host` fencing in `planmachine.Tick` remains the fail-closed guarantee even if the previous host is temporarily unreachable.
  - Enforce local-only execution and `owner_host` fencing:
    - Verify `planmachine.Tick` strictly fences on `owner_host`: when `owner_host` names a different host, skip all mutations, dispatches, worktree creations, and spawns (`Skipped: true`). Never dispatch workers to another `gridd`.
    - When `plan_bindings/bind` (`POST /api/grid/plan-bindings/bind`) or `POST /api/plans/{id}/bind` binds a plan, document and enforce that `owner_host` controls scheduling authority; `HostLoop` only runs local ticks against local `gridpages.Service` / local `gmuxd` / local repos/tools/credentials.
  - Support a **desktop with no local daemon managing plans on several hosts**:
    - Ensure `/plan/$id`, execution-host options, and plan mutations work when `Grid.app` (or browser/CLI) connects directly to remote `gridd` hosts without a local `gridd` running — `buildPlanExecutionHostView` surfaces the connected host (`IsLocal: true` relative to that `gridd`) plus configured peer hosts from `hosts.yaml`, and switching hosts targets the bound host API directly without invoking any local daemon.
  - Support optional `op_id` on `POST /api/plans/{id}/execution-host` for idempotent handoff retries.

### 2. Host Capabilities & `hop` Missing-Repo Resolution and Scoped Clone-and-Retry

- **Host execution capabilities on `GET /api/health` (`app/backend/api/health.go`, `app/frontend/src/api/client.ts`, `app/backend/internal/gridclient/`)**:
  - Extend `HealthCapabilities` (additive boolean fields + optional structured `execution` readiness detail if needed) with request-derived probes (with bounded timeouts via `exec.CommandContext`):
    - `hop` (`bool` — `hop` binary present and `hop.yaml` status)
    - `git` (`bool` — `git` binary present)
    - `gh` (`bool` — `gh` binary present)
    - `wt` (`bool` — `wt` binary present)
    - `fab` (`bool` — `fab` binary present)
    - `linearAuth` (`bool` — at least one Linear account configured on this host)
  - Use injectable probe function hooks (matching `probeHealthGmuxFn` / `probeHealthTmuxFn`) so unit tests never shell out to host binaries unpredictably.
- **Upgrade repo resolution & auto-clone in `planmachine` (`app/backend/internal/planmachine/repo.go`, `app/backend/internal/serverruntime/plan_env.go`, `app/backend/internal/planmachine/tick.go`)**:
  - Define a closed `RepoMissingReason` enum (`hop_missing`, `hop_unconfigured`, `repo_unregistered`, `repo_not_cloned`, `clone_auth_failed`, `clone_failed`, `no_repo_configured`) with `ParseRepoMissingReason` (per `fab/project/code-quality.md`) and a structured `RepoResolutionError` type carrying `Reason`, `RepoName`, `Host`, `Missing` (human-readable explanation of what config or credentials are missing), `CanClone` (`bool`), `CloneURL` (when known from `hop`), and `Remediation` hint.
  - Extend `RepoSources` with `CloneRepo func(ctx context.Context, name string) (hop.CloneResult, error)` (wired in `BuildGridPlanMachineEnv` to `hop.NewClient().Clone`).
  - Resolution algorithm on the owning host:
    1. Determine target repo name (`repoLabel`, else `defaultRepo`).
    2. If absolute path: verify it exists on disk as a git checkout; otherwise return `RepoResolutionError{Reason: RepoMissingNotCloned}`.
    3. Query `hop` (`ListRepos`):
       - If `hop.StatusReady` and repo matches `want`:
         - If `r.Cloned` (and directory exists): return `r.Path`.
         - If `!r.Cloned`: if `src.CloneRepo != nil` (and not dry-run), run `hop clone <name>` locally on the owning host! On success, return the cloned path. On failure, classify stderr/error (`permission denied`, `publickey`, `could not read Username`, `Authentication failed`, `403`, `401`, `Host key verification failed` → `clone_auth_failed` explaining missing SSH/HTTPS git credentials; otherwise `clone_failed` explaining the clone error) and return `RepoResolutionError` with `CanClone: true`.
       - If `hop.StatusMissing`: if no matching fallback `OperatorRoot`, return `RepoResolutionError{Reason: RepoMissingHopMissing}` explaining `hop` is not installed on `<host>`.
       - If `hop.StatusUnconfigured`: if no matching fallback `OperatorRoot`, return `RepoResolutionError{Reason: RepoMissingHopUnconfigured}` explaining `~/.config/hop/hop.yaml` is not configured on `<host>`.
       - If `hop.StatusReady` and repo is not registered: if `want == ""` fall back to `OperatorRoot`; if `want != ""`, fall back to `OperatorRoot` ONLY when `OperatorRoot` basename matches `want` or when `want == ""` (avoiding silent dispatch into the wrong repository when an explicit `repo:<name>` label names a missing repo — verify existing `repo_test.go` expectations and update cleanly). Otherwise return `RepoResolutionError{Reason: RepoMissingUnregistered}` explaining repo `<want>` is not registered in `hop` on `<host>` and can be cloned via a git URL.
  - When `Tick` fails repo resolution, include the structured missing-config/credentials explanation in the escalation comment (using a deterministic prefix/marker so `BlockerCard` / `PlanIssueView` can surface structured `RepoRecovery` metadata cleanly without guessing from free-form text).
- **Scoped clone-and-retry API, CLI & UI (`app/backend/api/plans_sole_writer.go`, `app/backend/api/plans_view.go`, `app/backend/cmd/grid/`, `app/frontend/src/components/plan/issue-inspector.tsx`)**:
  - Add `POST /api/plans/{id}/issues/{key}/clone-and-retry` (POST per Constitution IX, `X-Grid-Api-Version: 2`):
    - Request body: `{ "repo"?: string, "url"?: string, "group"?: string, "hint"?: string, "op_id"?: string }`.
    - Enforces `owner_host` fencing (refuses with `409 Conflict` if this host is not the plan's owner host — never clones/retries on a non-owning host).
    - Checks `op_id` idempotency first (`CheckOpReplay` + in-flight dedup) and persists the committed receipt under `op_id` so `GET /api/grid/ops/{opId}` and ambiguous retries return `idempotent_replay: true` without re-cloning or double-retrying.
    - Reconciles existing attempts BEFORE cloning/retrying (if a live worker is already running for `{key}`, refuses with `409 Conflict`).
    - Performs scoped clone on the owner host via `s.hopOps()`:
      - If `url` is supplied: validates via `hop.ValidateCloneURL` (and optional `group` / `overrideName: repo`), runs `hop clone <url>`.
      - Else: clones registered repo name (`body.Repo` or the issue's `repo` label / project `default_repo`) via `hop clone <name>` (if already cloned on disk, treats clone as satisfied and proceeds directly to retry).
      - On clone failure (e.g., missing credentials or unconfigured `hop`), returns a structured JSON error (`code`, `reason`, `missing`, `remediation`) without mutating Linear state so the user sees exactly what credentials/config are missing on the owner host.
    - On clone success: posts the retry clear comment, moves the issue to `Ready`, invalidates cache, wakes/kicks the local plan tick, records the `op_id` receipt, and returns `{ issue, state, cloned_repo, cloned_path, op_id, idempotent_replay, woke }`.
  - Expose structured `repo_recovery` metadata on `PlanIssueView` / `BlockerCard` (when an issue is escalated due to missing repo/clone/config/credentials) with `{ reason, repo, host, missing, remediation, can_clone_by_name, needs_url }`.
  - In `IssueInspector` (and Clear Queue card where applicable — strictly scoped to missing-repo recovery on escalated issues, completely independent of SHL-194's launch preflight UI):
    - Display what is missing on the owner host (config, `hop`, checkout, or git/SSH credentials).
    - Offer a scoped **Clone & Retry** action (one-click when registered in `hop`, or with an inline git URL input when unregistered) that generates and retains a stable `op_id` across ambiguous retries.
  - Extend `grid plan retry <KEY>` with optional `--clone` / `--clone-url <url>` / `--op-id <op_id>` flags routing through the host API so CLI users and operators have the same scoped clone-and-retry + idempotent `op_id` capability.

### 3. Reconcile-Before-Retry, `op_id` Reuse & Prove Each Attempt Starts Once

- **Idempotent `SpawnOperatorTab` (`app/backend/internal/gridpages/operator_bridge.go`)**:
  - When `spec.OpID != ""`, call `sv.store.LookupCommittedOp(ctx, spec.OpID)` BEFORE reading `doc.Rev` or minting a fresh `note.At` timestamp. If `Status == OpStatusCommitted`, decode the stored `TabMutationResp` (or `OperatorTabResult`) and return the existing `{HostID, PageID, TabID, CanonicalURL}` immediately without re-executing `CreateTab` or hitting `IdempotencyConflictError`.
  - Also normalize `note.At` (or reuse deterministic timestamp) across CAS retries inside the 5-attempt loop so `DigestOperation` is stable.
- **Ambiguous-error preservation in Autopilot (`app/backend/internal/autopilot/spawn.go`, `app/backend/internal/autopilot/reconcile.go`)**:
  - Distinguish **definite pre-spawn failures** (e.g., `wt create` exited non-zero before `SpawnOperatorTab` was ever called, or validation failed) from **ambiguous launch errors** (context canceled/deadline exceeded, dropped response, post-commit error where `SpawnOperatorTab` may have committed `DispatchOpID`).
  - On ambiguous launch errors, DO NOT call `clearSpawning` — keep `Spawning` and `DispatchOpID` intact in `state.yaml` so the next tick/reconnect runs `reconcileSpawning` FIRST:
    1. Checks `Store.LookupCommittedOp(ctx, a.DispatchOpID)` — if committed, attaches the existing live Tab (`ActResumed`) instead of spawning a second worker!
    2. Checks matching Operator Tabs in `state.db` (`findMatchingOperatorTabs`) and existing worktrees on disk (`spawningWorktreeCandidates`).
    3. Only when neither committed Tab nor worktree exists, clears `Spawning` (while allowing retry with the same or reconciled operation) so the attempt starts at most once.
  - Ensure `reconcileSpawning` runs before ANY retry path as well as every `autopilot.Step` pass.
- **Idempotent `op_id` & pre-retry reconciliation on Plan Retry (`app/backend/api/plans_sole_writer.go`, `app/backend/api/grid_v2.go`)**:
  - Add optional `op_id` to `POST /api/plans/{id}/issues/{key}/retry` (matching `clone-and-retry` and `POST /api/grid/riff`):
    - Validate `op_id` with `gridv2.ValidateOpID`.
    - Deduplicate in-flight requests and check `sv.Store().CheckOpReplay` before mutating; record committed receipts via `RecordExternalOp` so `GET /api/grid/ops/{opId}` reports `in_flight` → `committed` and retries with the same `op_id` replay idempotently (`idempotent_replay: true`) without double-posting comments or double-launching.
    - Before moving the issue to `Ready`, run local attempt reconciliation (`reconcilePlanIssueBeforeRetry`): reconcile any `Spawning` attempt for `(planKey, issueKey)` against `state.db` (`LookupCommittedOp` + live Tabs + worktrees). If reconciliation finds an already-live worker Tab for this attempt, attach/repair it and return `409 Conflict` (`attempt_already_running`, including the existing `tab_id`) rather than launching a duplicate worker!
- **Client-side `op_id` retention & ambiguous retry (`app/frontend/src/api/client.ts`, `app/backend/internal/gridclient/`)**:
  - Generate an `op_id` (`op_<...>`) per user-initiated retry / clone-and-retry / riff launch action and retain it in component state across network/timeout failures for the same payload so clicking Retry again after a dropped response sends the **exact same `op_id`** (and on reconnect checks `GET /api/grid/ops/{opId}` before re-submitting).

### 4. Client Disconnect Stale State & Reconnect Reconciliation

- **Preserve snapshot & render disconnected stale state (`app/frontend/src/components/plan/plan-page.tsx`, `app/frontend/src/components/plan/mobile-plan-view.tsx`, `app/frontend/src/hooks/use-plan.ts`, `app/frontend/src/contexts/plan-context.tsx`)**:
  - Derive client connection state from `useSessionContext().reconnecting` and `useHostConnection().status` (`"disconnected"` / `"connecting"` after a prior snapshot was loaded).
  - When disconnected:
    - Retain the last loaded `PlanDetail` and `PlanRow` snapshot so the user can still inspect the graph, frontier, and issue details (never blank the page or silently fail over to another host).
    - Render a prominent, non-fatal **stale / disconnected** badge/banner on both desktop (`data-testid="plan-disconnected-stale-badge"`) and mobile (`data-testid="mobile-plan-disconnected-stale-badge"`), e.g., `Disconnected · stale (plan continues running on <owner_host>)`, distinct from the Linear rate-limit `plan-stale-badge`.
    - Disable execution-host handoff (`plan-execution-host-select`) and guard mutating actions while disconnected so no unverified failover or blind retry occurs offline.
  - On reconnect:
    - Automatically reconcile by triggering a fresh `GET /api/plans/{id}` refetch (via `usePlansGen()` + reconnect transition effect) and resolving any pending ambiguous `op_id` via `GET /api/grid/ops/{opId}` before enabling retry.
    - Clear the disconnected stale indicator once fresh server state arrives.
- **No automatic failover**:
  - Neither `Grid.app`, the browser SPA, CLI, nor `gridd` ever switches `owner_host` or re-targets plan execution to localhost/another host when the owning host disconnects or times out.

### 5. Specs, `grid skill plan`, and Completion Tests

- **Specs**:
  - Update `docs/specs/plan-to-plan/spec-plan-machine.md`: document whole-plan placement on Grid Pages v2 multi-plan host bindings, local-only execution fenced by `owner_host`, deliberate handoff rules (idle check + prior-host unbind + no auto-failover), host capability probes & `hop` missing-repo auto-clone / missing-credentials explanation / scoped clone-and-retry, and `op_id` reuse + reconcile-before-retry + disconnect stale state.
  - Update `docs/specs/client-server.md`: clarify desktop with no local daemon managing plans across multiple remote hosts, multi-plan host execution, deliberate handoff, and client disconnect/reconnect reconciliation.
  - Update `docs/specs/api.md`: document execution-readiness fields on `GET /api/health`, `POST /api/plans/{id}/issues/{key}/clone-and-retry`, `op_id` support on plan retry/handoff, and `GET /api/grid/ops/{opId}` reconciliation.
- **`grid skill plan` (`app/backend/cmd/grid/skill/plan.md` & `app/backend/cmd/grid/skill_test.go`)**:
  - Update `plan.md` from legacy `xk` / single-plan tmux `@rk_srv_plan_project` references to Grid Pages whole-plan placement (`grid plan ...`, multi-plan `plan_bindings` on the host Workspace `host_<12>`), `owner_host` single-owner fencing, deliberate execution-host handoff, `hop` missing-repo recovery & scoped clone-and-retry, `op_id` reuse on ambiguous retry, and disconnect stale-state / reconnect reconciliation. Update `skill_test.go` assertions to verify the updated skill content.
- **Completion Tests**:
  - **Go multi-host integration & race test** (`app/backend/api/plans_host_execution_e2e_test.go` and unit tests in `internal/planmachine/repo_test.go`, `internal/autopilot/reconcile_test.go`, `internal/gridpages/operator_bridge_test.go`, `api/plans_execution_host_test.go`, `api/health_test.go`):
    1. **Two plans on Host A + one plan on Host B**: bind Plan 1 & Plan 2 on Host A (`host_A`) and Plan 3 on Host B (`host_B`); verify all three plans run concurrently with local-only launches on their respective owning hosts (`owner_host`).
    2. **Owner fencing & deliberate handoff**: verify Host B refuses/skips ticking Plan 1 even if a stale binding exists; verify Host A refuses handoff while a worker is active on Plan 1 (while Plan 2 having an active worker does NOT block Plan 1's idle handoff); verify deliberate handoff transfers Plan 1 from Host A to Host B, unbinds Host A, and starts ticking on Host B; verify a disconnect/timeout never triggers automatic failover.
    3. **Missing repo recovery**: test (a) repo registered in `hop` with `Cloned: false` → auto-cloned via `hop clone` on owner host and dispatched locally; (b) missing `hop` / unconfigured `hop.yaml` / unregistered repo / git auth failure → structured explanation of what is missing + scoped `POST /api/plans/{id}/issues/{key}/clone-and-retry` succeeds after cloning and retries cleanly.
    4. **Dropped launch response & reconnect (`op_id` reuse, start-once proof)**: simulate (a) `SpawnOperatorTab` committing in `state.db` followed by a dropped/canceled response → `DispatchOpID` retained → reconnect/next pass runs `reconcileSpawning` + `LookupCommittedOp` → attaches existing Tab and proves **exactly 1** worker Tab and **exactly 1** worktree were created; (b) client calling `retry` / `clone-and-retry` with `op_id`, dropping the HTTP response, querying `GET /api/grid/ops/{opId}`, and retrying with the **same `op_id`** → idempotent replay (`idempotent_replay: true`), proving each attempt starts strictly once.
  - **Frontend Vitest & Playwright E2E tests** (`plan-page.test.tsx`, `issue-inspector.test.tsx`, `app/frontend/tests/e2e/plan-host-reconnect.spec.ts`):
    - Verify disconnected stale badge on desktop & mobile while retaining cached DAG/inspector state, handoff disabled while offline, automatic reconciliation on reconnect, missing-repo diagnostic & scoped clone-and-retry with `op_id` reuse.
  - **PR Evidence (`just demo`)**:
    - Web demo (`app/frontend/tests/demo/plan-host-reconnect.demo.ts`) showing desktop + mobile stale/reconnect & missing-repo clone-and-retry workflow; CLI demo (`app/backend/tests/demo/plan-host-recovery.demo`) if CLI output changes for `grid plan retry` / `grid skill plan`.

## Affected Memory

- `grid/automation/plan-machine`: (modify) Document multi-plan host placement, `owner_host` local-only fencing, `hop` missing-repo auto-clone, structured missing-config/credentials diagnostics, and scoped clone-and-retry.
- `grid/automation/autopilot`: (modify) Document ambiguous launch error preservation of `DispatchOpID`, `SpawnOperatorTab` `LookupCommittedOp` replay, and pre-retry reconciliation guaranteeing start-once semantics.
- `grid/api-and-sockets`: (modify) Document `GET /api/health` execution capabilities, `POST /api/plans/{id}/issues/{key}/clone-and-retry`, `op_id` idempotency on plan retry and handoff, and multi-plan execution-host handoff.
- `grid/hosts`: (modify) Document multi-host whole-plan placement without a local daemon, deliberate handoff semantics, and no automatic failover on disconnect.
- `grid/ui/plans`: (modify) Document disconnected stale state banner/guard, reconnect reconciliation, and Inspector missing-repo clone-and-retry recovery UI.
- `grid/cli`: (modify) Document updated `grid skill plan` and `grid plan retry` clone/op-id recovery options.

## Impact

- **Backend**:
  - `app/backend/api/plans.go`, `app/backend/api/plans_execution_host.go`, `app/backend/api/plans_sole_writer.go`, `app/backend/api/plans_view.go`, `app/backend/api/plan_bindings_v2.go`, `app/backend/api/router.go`, `app/backend/api/health.go`
  - `app/backend/internal/planmachine/repo.go`, `app/backend/internal/planmachine/tick.go`, `app/backend/internal/planmachine/blocker.go`
  - `app/backend/internal/autopilot/spawn.go`, `app/backend/internal/autopilot/reconcile.go`, `app/backend/internal/autopilot/grid_spawn.go`
  - `app/backend/internal/gridpages/operator_bridge.go`
  - `app/backend/internal/serverruntime/plan_env.go`
  - `app/backend/internal/gridclient/plan.go`, `app/backend/internal/gridclient/health.go` (or client health types)
  - `app/backend/cmd/grid/plan*.go`, `app/backend/cmd/grid/skill/plan.md`, `app/backend/cmd/grid/skill_test.go`
- **Frontend**:
  - `app/frontend/src/api/client.ts`
  - `app/frontend/src/hooks/use-plan.ts`
  - `app/frontend/src/contexts/plan-context.tsx`
  - `app/frontend/src/components/plan/plan-page.tsx`
  - `app/frontend/src/components/plan/mobile-plan-view.tsx`
  - `app/frontend/src/components/plan/issue-inspector.tsx`
- **Docs & Specs**:
  - `docs/specs/plan-to-plan/spec-plan-machine.md`
  - `docs/specs/client-server.md`
  - `docs/specs/api.md`
- **Out of Scope**:
  - SHL-194's launch preflight UI (repo/base/mode/`WORKTREE_INIT_SCRIPT` pre-launch modal/preview).
  - Per-issue host placement, daemon-to-daemon task dispatch, and distributed worker pools.

## Open Questions

None — the SHL-153 brief, Grid Pages API v2 contract, and existing codebase conventions define all boundaries cleanly.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Whole-plan placement binds each plan to one host's singleton Workspace (`host_<12>`) using multi-plan `plan_bindings`, fenced by Linear `## Policy owner_host`, with local-only execution and no per-issue placement or worker pools | Explicitly mandated by SHL-153 brief, Grid Pages API v2 (`SHL-203`/`SHL-206`), and `docs/specs/plan-to-plan/spec-plan-machine.md` | S:95 R:85 A:95 D:95 |
| 2 | Certain | Never fail over automatically on client disconnect, peer outage, or timeout; ownership changes only via deliberate handoff (`POST /api/plans/{id}/execution-host` or `bind --takeover`) while no workers are active for that plan | Explicitly mandated by SHL-153 brief and `docs/specs/plan-to-plan/spec-plan-machine.md` | S:95 R:90 A:95 D:95 |
| 3 | Confident | Deliberate execution-host handoff from Host A to Host B binds Host B (stamping `owner_host`) and best-effort unbinds that plan's `plan_bindings` row on Host A, while `owner_host` fencing remains the hard guard if Host A is temporarily unreachable | Prevents redundant polling on the previous host without making handoff brittle when an old host is offline; easily reversible | S:70 R:80 A:75 D:70 |
| 4 | Confident | When `hop` lists a repo as registered with `Cloned: false`, `ResolveRepoRoot` auto-clones via `hop clone <name>` on the owning host; when `hop`, config, registration, or git/SSH credentials are missing, `gridd` surfaces a structured diagnostic and exposes `POST /api/plans/{id}/issues/{key}/clone-and-retry` (plus CLI/Inspector action) | Matches SHL-153 brief ("Use configured host capabilities and hop for a missing clone. If configuration or credentials are missing, explain what is missing and offer a scoped clone and retry action") and `spec-plan-machine.md`, while staying independent of SHL-194's launch preflight UI | S:75 R:75 A:75 D:70 |
| 5 | Confident | Extend `GET /api/health` `capabilities` additively with request-derived execution tool probes (`hop`, `git`, `gh`, `wt`, `fab`, `linearAuth`) using injectable probe seams with bounded timeouts | Preserves backward compatibility with existing health consumers, follows Constitution II (request-derived) and I (`exec.CommandContext` with timeout), and avoids adding a redundant capabilities endpoint (Constitution IV) | S:70 R:80 A:75 D:70 |
| 6 | Certain | Check `Store.LookupCommittedOp` at the top of `SpawnOperatorTab`, preserve `Spawning` + `DispatchOpID` on ambiguous launch failures in `autopilot/spawn.go`, and add `op_id` idempotency + pre-retry attempt reconciliation to `retry` and `clone-and-retry` | Directly required to satisfy "Reuse the same operation ID on an ambiguous retry", "Reconcile existing attempts before any retry", and "Prove each attempt starts once" | S:90 R:85 A:90 D:90 |
| 7 | Confident | Surface client disconnect on `/plan/$id` (desktop + mobile) with a dedicated non-fatal stale banner (`plan-disconnected-stale-badge`) while keeping the last snapshot readable, disabling handoff offline, and auto-reconciling via `GET /api/plans/{id}` + `GET /api/grid/ops/{opId}` on reconnect | Follows existing `SessionContext.reconnecting`, `useHostConnection()`, and `usePlansGen()` patterns while clearly distinguishing client disconnect from Linear rate-limit staleness | S:75 R:80 A:75 D:75 |
| 8 | Confident | Modernize `app/backend/cmd/grid/skill/plan.md` from legacy `xk`/tmux single-plan workspace wording to `grid plan` + Grid Pages multi-plan host placement, handoff, and recovery, updating `skill_test.go` assertions accordingly | Explicitly requested in SHL-153 ("Update the plan and client–server specs and grid skill plan for whole-plan placement, handoff and recovery") | S:75 R:80 A:80 D:75 |

8 assumptions (3 certain, 5 confident, 0 tentative, 0 unresolved).
