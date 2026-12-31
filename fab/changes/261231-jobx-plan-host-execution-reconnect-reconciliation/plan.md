# Plan: Run each plan on its selected host and reconcile reconnects

**Change**: 261231-jobx-plan-host-execution-reconnect-reconciliation
**Intake**: `intake.md`

## Requirements

### Multi-Plan Whole-Plan Placement & Owner Fencing

#### R1: Multi-plan host bindings on singleton Grid Pages v2 host Workspaces
The server SHALL support binding and switching multiple independent Linear plans onto the same host's singleton Grid Pages v2 Workspace (`host_<12>`) without overwriting or rejecting sibling plan bindings.

- **GIVEN** Host A (`host_<12>`) already has Plan 1 bound in `plan_bindings`
- **WHEN** a user binds Plan 2 or switches Plan 2's execution host to Host A via `POST /api/plans/{id}/bind` or `POST /api/plans/{id}/execution-host`
- **THEN** Host A binds Plan 2 alongside Plan 1 in `plan_bindings` without disturbing Plan 1
- **AND** `GET /api/plans`, `GET /api/plans/{id}`, and `HostLoop` observe both Plan 1 and Plan 2 independently on Host A

#### R2: Whole-plan `owner_host` fencing, local-only execution, and deliberate handoff
Selecting an execution host for a plan SHALL make that host's `gridd` the sole coordinator and local executor for the whole plan, fenced by Linear `## Policy owner_host`. A host whose identity does not match `owner_host` MUST NOT schedule, dispatch, or mutate work for the plan, and `gridd` MUST NEVER fail over automatically or dispatch workers across daemons. Ownership SHALL move only through deliberate handoff while no workers are active for that plan.

- **GIVEN** Plan 1 is owned by Host A (`owner_host: host-a`) and Plan 3 is owned by Host B (`owner_host: host-b`)
- **WHEN** Host B runs a tick or receives a wake for Plan 1 (even if a stale binding exists on Host B)
- **THEN** Host B skips all mutations, worktree creations, and worker launches (`skipped: true`, `owner_host: host-a`)
- **AND** Plan 1 launches workers strictly locally on Host A while Plan 3 launches strictly locally on Host B

- **GIVEN** Plan 1 and Plan 2 both run on Host A, Plan 2 has an active worker, and Plan 1 has zero active workers
- **WHEN** the user initiates deliberate handoff of Plan 1 from Host A to Host B via `POST /api/plans/{id}/execution-host`
- **THEN** Host A allows Plan 1's handoff (ignoring Plan 2's active worker), binds Plan 1 on Host B stamping `owner_host: host-b`, best-effort unbinds Plan 1 from Host A's `plan_bindings`, and preserves Plan 2 on Host A
- **AND** if Plan 1 itself has an active worker (or live local/remote attempt), handoff is refused with `409 Conflict` leaving `owner_host` unchanged

- **GIVEN** a desktop client (`Grid.app` or browser) with no local `gridd` daemon connected to remote hosts Host A and Host B
- **WHEN** the user views and manages Plan 1 on Host A and Plan 3 on Host B
- **THEN** plan detail, host options, and deliberate handoff operate directly against the bound host API without requiring a local daemon

### Host Execution Capabilities & Missing-Repo Recovery

#### R3: Request-derived host execution capabilities on `GET /api/health`
`GET /api/health` SHALL report request-derived execution tool and credential readiness fields in `capabilities` (`hop`, `git`, `gh`, `wt`, `fab`, `linearAuth`) using bounded-timeout probes (`exec.CommandContext`) behind injectable test seams, preserving all existing health fields.

- **GIVEN** a `gridd` host with a subset of execution tools and Linear auth configured
- **WHEN** a client requests `GET /api/health`
- **THEN** the response includes accurate boolean readiness flags for `hop`, `git`, `gh`, `wt`, `fab`, and `linearAuth` without modifying durable state

#### R4: `hop` missing-repo resolution, auto-clone, and structured missing-prerequisite diagnostics
`planmachine.ResolveRepoRoot` SHALL inspect `hop.Repo.Cloned` on the owning host: use cloned paths directly, automatically run `hop clone <name>` when a repo is registered in `hop` with `Cloned: false`, and otherwise return a typed `RepoResolutionError` (with closed `RepoMissingReason` enum and `ParseRepoMissingReason`) explaining exactly which binary, `hop` configuration, repo registration, checkout, or git/SSH/HTTPS credentials are missing on the owning host.

- **GIVEN** an issue targets `repo:payments` which is registered in `hop` on the owning host with `Cloned: false`
- **WHEN** `planmachine.Tick` resolves the repository before dispatch
- **THEN** `gridd` runs `hop clone payments` locally on the owning host and dispatches the attempt in the cloned repo path

- **GIVEN** `hop` is missing, `hop.yaml` is unconfigured, `repo:payments` is unregistered, or `hop clone payments` fails due to missing SSH/HTTPS credentials
- **WHEN** `planmachine.Tick` resolves the repository
- **THEN** `Tick` escalates the issue with a structured diagnostic naming the missing binary/configuration/registration/credentials on the owning host
- **AND** `GET /api/plans/{id}` surfaces structured `repo_recovery` metadata on the issue and Clear Queue card

#### R5: Scoped clone-and-retry action (`POST /api/plans/{id}/issues/{key}/clone-and-retry`)
The owning host SHALL expose `POST /api/plans/{id}/issues/{key}/clone-and-retry` (and corresponding CLI `grid plan retry --clone/--clone-url/--op-id` and Issue Inspector UI recovery affordance, independent of SHL-194's launch preflight UI) that fences on `owner_host`, validates and runs a scoped `hop clone` (by registered name or validated URL), reconciles existing attempts, retries the issue on success, and reports structured missing-credentials/config errors without mutating Linear on failure.

- **GIVEN** an issue is escalated due to a missing checkout or unregistered repo on its owning host
- **WHEN** the user triggers scoped clone-and-retry (supplying `repo` or a validated git `url`, plus `op_id`)
- **THEN** the owning host clones the repo via `hop`, reconciles attempts, posts the retry clear comment, moves the issue to `Ready`, kicks the local plan tick, records the `op_id` receipt, and returns the cloned path and retry receipt
- **AND** if cloning fails due to missing credentials or invalid configuration, the endpoint returns a structured explanation of what is missing without mutating Linear state

### Reconcile-Before-Retry, `op_id` Idempotency & Start-Once Semantics

#### R6: Idempotent `op_id` replay and reconcile-before-retry proving each attempt starts once
`gridpages.Service.SpawnOperatorTab`, `autopilot`, and plan retry/handoff endpoints SHALL preserve and reconcile `op_id` receipts and existing attempts before starting work so that retrying after a dropped launch response or restart reuses the same `op_id` and starts each attempt strictly once.

- **GIVEN** `SpawnOperatorTab` commits a terminal Tab in `state.db` under `op_id`, and the response is lost before `autopilot` records the pane
- **WHEN** `autopilot` encounters the ambiguous error and subsequently reconciles or retries with the same `DispatchOpID`
- **THEN** `autopilot` preserves `Spawning` and `DispatchOpID` across the ambiguous error, `reconcileSpawning` and `SpawnOperatorTab` resolve the committed `op_id` via `Store.LookupCommittedOp`, and the existing worker Tab is attached without creating a second Tab or second worktree

- **GIVEN** a client sends `POST /api/plans/{id}/issues/{key}/retry` or `clone-and-retry` (or `POST /api/plans/{id}/execution-host`) with an `op_id` and the HTTP response drops after the server commits
- **WHEN** the client queries `GET /api/grid/ops/{opId}` or retries the request with the exact same `op_id`
- **THEN** the server returns `status: "committed"` from `GET /api/grid/ops/{opId}` and returns `200 OK` with `idempotent_replay: true` on the retried POST without double-posting comments or starting a duplicate attempt
- **AND** if a live worker attempt already exists for the issue at retry time, pre-retry reconciliation attaches/repairs it and returns `409 Conflict` (`attempt_already_running`) instead of launching a second worker

### Client Disconnect Stale State & Reconnect Reconciliation

#### R7: Stale state on disconnect and automatic reconciliation on reconnect
When the client disconnects from a plan's host (`/ws/state` reconnecting or `HostConnection` disconnected), `/plan/$id` (desktop and mobile) MUST keep the last snapshot visible, display a dedicated non-fatal disconnected/stale indicator distinct from Linear rate-limit staleness, guard offline handoff/mutations without failing over automatically, and automatically reconcile plan and pending `op_id` state on reconnect.

- **GIVEN** the user is viewing `/plan/$id` on desktop or mobile and the connection to the host drops while the plan continues running on `owner_host`
- **WHEN** `SessionContext.reconnecting` becomes `true` or `HostConnection.status === "disconnected"`
- **THEN** the UI retains the last `PlanDetail` snapshot, displays `plan-disconnected-stale-badge` / `mobile-plan-disconnected-stale-badge` explaining the plan keeps running on `<owner_host>` and state is stale until reconnect, and disables execution-host handoff
- **AND** when the connection recovers, the UI automatically refetches `GET /api/plans/{id}` (and reconciles any pending ambiguous `op_id` via `GET /api/grid/ops/{opId}`) and clears the stale indicator once fresh data loads

### Specs, `grid skill plan`, and Completion Evidence

#### R8: Updated specs, `grid skill plan`, and multi-host completion verification
`docs/specs/plan-to-plan/spec-plan-machine.md`, `docs/specs/client-server.md`, `docs/specs/api.md`, and `app/backend/cmd/grid/skill/plan.md` (+ `skill_test.go`) SHALL be updated to document whole-plan placement on multi-plan host bindings, `owner_host` fencing, deliberate handoff, missing-repo recovery via `hop`, `op_id` replay, and disconnect/reconnect reconciliation, backed by multi-host backend completion tests and frontend E2E tests.

- **GIVEN** the completed implementation and updated documentation
- **WHEN** the multi-host completion test suite runs two plans on Host A and one plan on Host B
- **THEN** the tests prove local-only launches, missing-repo recovery (auto-clone + missing-credentials diagnostic + scoped clone-and-retry), `owner_host` fencing and deliberate handoff, and reconnect after a dropped launch response starting each attempt strictly once

### Non-Goals

- SHL-194's launch preflight UI (repo/base/mode/`WORKTREE_INIT_SCRIPT` pre-dispatch preview UI) — worked on independently in SHL-194.
- Per-issue host placement, daemon-to-daemon task dispatch, and worker pools — explicitly out of scope per SHL-153.

### Design Decisions

#### Multi-plan host bindings & best-effort prior-host unbind on handoff
**Decision**: Enumerate host plan bindings via multi-plan `planBindingsByRef` (allowing N plans on the singleton `host_<12>` Workspace), allow deliberate handoff to any Grid Pages v2 host regardless of sibling plans bound there, and best-effort unbind the handed-off plan on the previous owner host after stamping `owner_host` on the destination.
**Why**: Grid Pages v2 has one Workspace per host (`host_<12>`) serving multiple independent plans; blocking on `boundToOther` broke multi-plan execution, while leaving stale bindings on the previous host wastes poll probes. Best-effort unbind stays resilient when an old host is offline because `owner_host` fencing in `planmachine.Tick` remains the fail-closed authority.
**Rejected**: Requiring the previous owner host to be online and synchronously unbinding before binding the destination — that would prevent deliberate recovery handoff when a dead host must be replaced after confirming no workers remain.
*Introduced by*: 261231-jobx-plan-host-execution-reconnect-reconciliation

#### Preserving `DispatchOpID` across ambiguous launch errors & early `LookupCommittedOp` in `SpawnOperatorTab`
**Decision**: Check `Store.LookupCommittedOp(ctx, spec.OpID)` at the top of `SpawnOperatorTab` before reading `doc.Rev` or minting wall-clock timestamps, and classify spawn errors in `autopilot/spawn.go` so definite pre-spawn failures clear `Spawning` while ambiguous transport/context/post-commit errors keep `Spawning` + `DispatchOpID` for `reconcileSpawning`.
**Why**: A fresh `doc.Rev` or wall-clock `note.At` changed the request digest on retry, triggering `IdempotencyConflictError` instead of replay, and unconditional `clearSpawning` erased the `DispatchOpID` needed to prove whether a tab already committed.
**Rejected**: Re-querying only by Tab title/worktree name without `op_id` receipts — title heuristics can miss freshly spawned tabs or collide when a user renames a tab, whereas `state.db`'s idempotency table is transactional and exact.
*Introduced by*: 261231-jobx-plan-host-execution-reconnect-reconciliation

## Tasks

### Phase 1: Setup & Contracts

- [x] T001 Define closed `RepoMissingReason` enum (`ParseRepoMissingReason`), structured `RepoResolutionError`, and `RepoRecoveryView` contract types in `app/backend/internal/planmachine/repo.go` and `app/backend/internal/planmachine/blocker.go` <!-- R4 --> <!-- rework: remove default: clause from //exhaustive:enforce switch in ParseRepoMissingReason so exhaustiveguard passes -->
- [x] T002 [P] Extend `HealthCapabilities` in `app/backend/api/health.go` (and mirrored types in `app/backend/internal/gridclient/` and `app/frontend/src/api/client.ts`) with request-derived `hop`, `git`, `gh`, `wt`, `fab`, and `linearAuth` probes behind injectable test seams, plus unit tests in `app/backend/api/health_test.go` <!-- R3 --> <!-- rework: use exec.LookPath / lightweight config check without spawning fab --version or heavy subprocesses on every GET /api/health request -->

### Phase 2: Core Backend Implementation

- [x] T003 Fix multi-plan host binding enumeration in `app/backend/api/plans.go` and update `app/backend/api/plans_execution_host.go` so Grid Pages v2 hosts allow multiple independent plans on `host_<12>`, scope active-worker handoff checks strictly to the target plan, best-effort unbind the prior owner host on handoff, support optional `op_id` idempotency, and work cleanly without a local daemon <!-- R1 -->
- [x] T004 Enforce strict local-only `owner_host` fencing and deliberate handoff invariants across `app/backend/api/plans_execution_host.go`, `app/backend/api/plans.go`, and `app/backend/internal/planmachine/tick.go`, verifying no automatic failover on timeout or disconnect <!-- R2 -->
- [x] T005 Upgrade `planmachine.ResolveRepoRoot` in `app/backend/internal/planmachine/repo.go` and wire `CloneRepo` in `app/backend/internal/serverruntime/plan_env.go` so registered uncloned repos auto-clone via `hop clone <name>`, while missing binary/config/registration/credentials return structured `RepoResolutionError` diagnostics surfaced by `tick.go` and `app/backend/api/plans_view.go`, with unit tests in `app/backend/internal/planmachine/repo_test.go` <!-- R4 --> <!-- rework: redact embedded URL userinfo credentials before interpolating clone error text or copying CloneURL into RepoResolutionError/RepoRecoveryView, and guard empty-path nil-Cause case -->
- [x] T006 Implement `POST /api/plans/{id}/issues/{key}/clone-and-retry` in `app/backend/api/plans_sole_writer.go` and register it in `app/backend/api/router.go`, enforcing `owner_host` fencing, scoped `hop` clone (by name or validated URL), structured missing-credentials/config errors, pre-retry attempt reconciliation, and `op_id` idempotency receipts <!-- R5 --> <!-- rework: redact embedded URL userinfo credentials in clone-and-retry errors, check .git for alreadyOnDisk, fix plans_idempotency.go opFlights key & RepoResolutionError preservation for followers & doc comment -->
- [x] T007 Fix `gridpages.Service.SpawnOperatorTab` in `app/backend/internal/gridpages/operator_bridge.go` to check `Store.LookupCommittedOp(ctx, spec.OpID)` before reading `doc.Rev` / minting wall-clock timestamps and stabilize CAS-loop note timestamps, with unit tests in `app/backend/internal/gridpages/operator_bridge_test.go` <!-- R6 -->
- [x] T008 Update `app/backend/internal/autopilot/spawn.go` and `app/backend/internal/autopilot/reconcile.go` to distinguish definite pre-spawn failures from ambiguous launch errors (preserving `Spawning` + `DispatchOpID` on ambiguous errors) and ensure `reconcileSpawning` reconciles committed ops, live Tabs, and worktrees before any retry, with unit tests in `app/backend/internal/autopilot/reconcile_test.go` and `spawning_test.go` <!-- R6 -->
- [x] T009 Add `op_id` idempotency (`CheckOpReplay` / `RecordExternalOp` / in-flight tracking for `GET /api/grid/ops/{opId}`) and pre-retry attempt reconciliation (returning `409 attempt_already_running` if a live worker exists) to `POST /api/plans/{id}/issues/{key}/retry` in `app/backend/api/plans_sole_writer.go`, and wire `--clone`, `--clone-url`, `--group`, and `--op-id` on `grid plan retry` in `app/backend/cmd/grid/plan_retry.go` and `app/backend/internal/gridclient/plan.go` <!-- R5 --> <!-- rework: remove unused zero-call-site gridclient.PlanExecutionHostResponse type and decodeCommittedOpReceipt case -->

### Phase 3: Frontend Disconnect/Reconnect & Missing-Repo Recovery UI

- [x] T010 Add `retryPlanIssue`, `cloneAndRetryPlanIssue`, `getGridOpStatus`, and `op_id` generation/retention helpers plus `RepoRecovery` and updated `HealthCapabilities` types in `app/frontend/src/api/client.ts` (and `app/frontend/src/api/client.plans.test.ts`) <!-- R5 -->
- [x] T011 Update `app/frontend/src/components/plan/plan-page.tsx`, `app/frontend/src/components/plan/mobile-plan-view.tsx`, `app/frontend/src/hooks/use-plan.ts`, and `app/frontend/src/contexts/plan-context.tsx` to preserve the last snapshot on client disconnect, render `plan-disconnected-stale-badge` / `mobile-plan-disconnected-stale-badge`, disable execution-host handoff offline without automatic failover, and auto-reconcile fresh plan state on reconnect, with unit tests in `app/frontend/src/components/plan/plan-page.test.tsx` <!-- R7 -->
- [x] T012 Update `app/frontend/src/components/plan/issue-inspector.tsx` to surface missing-repo/config/credentials explanations from `repo_recovery` and offer a scoped **Clone & Retry** action (by registered name or validated git URL) that reuses the same `op_id` across ambiguous retries and reconciles via `GET /api/grid/ops/{opId}` on reconnect, with unit tests <!-- R5 -->

### Phase 4: Completion Tests, Specs, Skill & Evidence

- [x] T013 Add end-to-end multi-host Go completion tests in `app/backend/api/plans_host_execution_e2e_test.go` (and update `app/backend/api/plans_execution_host_test.go`) exercising two plans on Host A + one plan on Host B, local-only launches, missing-repo auto-clone and missing-credentials clone-and-retry, `owner_host` fencing & deliberate handoff, and dropped launch response reconnect proving each attempt starts strictly once <!-- R8 -->
- [x] T014 Add Playwright E2E test `app/frontend/tests/e2e/plan-host-reconnect.spec.ts` (with Constitution Test Intent Comments) and demo spec `app/frontend/tests/demo/plan-host-reconnect.demo.ts` covering disconnected stale state → reconnect reconciliation on desktop + mobile and missing-repo clone-and-retry with `op_id` reuse <!-- R8 -->
- [x] T015 [P] Update `docs/specs/plan-to-plan/spec-plan-machine.md`, `docs/specs/client-server.md`, and `docs/specs/api.md` for whole-plan placement on multi-plan bindings, deliberate handoff, missing-repo recovery via `hop`, `op_id` replay, and disconnect/reconnect reconciliation <!-- R8 -->
- [x] T016 [P] Update `app/backend/cmd/grid/skill/plan.md` and `app/backend/cmd/grid/skill_test.go` for Grid Pages whole-plan placement, multi-plan host bindings, `owner_host` fencing, deliberate handoff, missing-repo recovery, and reconnect reconciliation <!-- R8 -->

## Execution Order

- T001 blocks T005 and T006.
- T003 blocks T004 and T013.
- T007 and T008 block T009 and T013.
- T006, T009, and T010 block T011, T012, and T014.
- T002, T015, and T016 are independent of the core execution chain and can run in parallel where convenient.

## Acceptance

### Functional Completeness

- [x] A-001 R1: Multiple independent plans can be bound to and switched onto one Grid Pages v2 host Workspace (`host_<12>`) without overwriting or blocking sibling plan bindings — *Verified: `plans.go:419-461`, `plan_bindings_v2.go:338-371`, `plans_execution_host.go:445,738,1025`; `TestPlanHostExecution_MultiHostPlacementRecoveryAndReconnect` PASS under `-race`.*
- [x] A-002 R2: `owner_host` fences `planmachine.Tick` and local execution so only the selected host coordinates and launches workers locally; deliberate handoff requires zero active workers for the target plan (unaffected by sibling plans on the same host), unbinds the prior host best-effort, and works from a desktop client with no local daemon — *Verified: `planmachine/tick.go:134`, `plans_execution_host.go:129-175,494-524,768-773,875-882`; `TestPlanHostExecution_MultiHostPlacementRecoveryAndReconnect` PASS under `-race`.*
- [x] A-003 R3: `GET /api/health` returns accurate request-derived `capabilities` for `hop`, `git`, `gh`, `wt`, `fab`, and `linearAuth` via bounded-timeout injectable probes — *Verified: `app/backend/api/health.go:89-125,199-208` uses fast `exec.LookPath` + `hasHopConfigFile` (and bounded-timeout `hopOps.List` when injected) behind injectable test seams; `TestHealthEndpointExecutionCapabilities` (including no-subprocess hot-path check), `TestHostAPI_OwnershipOneWorkerRiffSendNeverReplayAndMCPIsolation`, and all 4 `TestRiffAgentPreset*` tests PASS under `-race`.*
- [x] A-004 R4: `planmachine.ResolveRepoRoot` auto-clones registered uncloned repos via `hop clone <name>` and returns typed `RepoResolutionError` (`RepoMissingReason`) diagnostics explaining missing binary/config/registration/credentials, surfaced in `GET /api/plans/{id}` `repo_recovery` — *Verified: `internal/planmachine/repo.go:235-429`, `internal/serverruntime/plan_env.go:118-124`, `api/plans_view.go:131,788`, `internal/planmachine/blocker.go:68,131`; `internal/planmachine` (`repo_test.go`) and `TestPlanHostExecution_MultiHostPlacementRecoveryAndReconnect` PASS under `-race`.*
- [x] A-005 R5: `POST /api/plans/{id}/issues/{key}/clone-and-retry`, `grid plan retry --clone/--clone-url/--op-id`, and `IssueInspector` clone-and-retry perform scoped `hop` clone + pre-retry reconciliation + retry on the owning host and surface structured missing-config/credentials errors without mutating Linear on failure — *Verified: `plans_sole_writer.go:631-854`, `cmd/grid/plan_retry.go:71-161`, `issue-inspector.tsx:632-706`; `plans_sole_writer_test.go`, `plan_retry_test.go`, `issue-inspector.test.tsx`, `plan-host-reconnect.spec.ts` PASS.*
- [x] A-006 R6: `SpawnOperatorTab` checks `Store.LookupCommittedOp` before minting fresh `rev`/`note.At`, `autopilot` preserves `Spawning` + `DispatchOpID` on ambiguous launch failures, and `retry`/`clone-and-retry`/`execution-host` support `op_id` idempotent replay and `GET /api/grid/ops/{opId}` receipt reconciliation — *Verified: `operator_bridge.go:234-283`, `autopilot/spawn.go:228-291`, `plans_idempotency.go`, `plans_sole_writer.go`, `plans_execution_host.go`; `internal/gridpages`, `internal/autopilot`, `api` PASS under `-race`.*
- [x] A-007 R7: `/plan/$id` (desktop and mobile) preserves the last snapshot on client disconnect, shows `plan-disconnected-stale-badge` / `mobile-plan-disconnected-stale-badge`, disables offline execution-host handoff without failing over, and auto-reconciles on reconnect — *Verified: `use-plan.ts:59-174`, `plan-context.tsx:34,113`, `plan-page.tsx:149,835,948-962`, `mobile-plan-view.tsx:246,334-344`; `plan-page.test.tsx` and `just test-e2e plan-host-reconnect` (3/3) PASS.*
- [x] A-008 R8: `docs/specs/plan-to-plan/spec-plan-machine.md`, `docs/specs/client-server.md`, `docs/specs/api.md`, and `app/backend/cmd/grid/skill/plan.md` (+ `skill_test.go`) accurately document whole-plan placement, handoff, missing-repo recovery, and reconnect reconciliation — *Verified: diff reviewed; `app/backend/cmd/grid/skill/plan.md` and `docs/site/skill/plan.md` are byte-identical; `TestPlanTopicRules` PASS.*

### Behavioral Correctness

- [x] A-009 R1: `plans.go` no longer collapses multi-plan `plan_bindings` into a single `map[hostID]planRef` entry, and `plans_execution_host.go` no longer rejects a second plan on a Grid Pages v2 host Workspace — *Verified: `plans.go:419` returns `map[string][]string`; `plans_execution_host.go:738,1025` skips `boundToOther` for Grid Pages v2 multi-plan hosts.*
- [x] A-010 R2: Disconnecting, timing out, or taking a host offline never triggers automatic `owner_host` failover; active-worker refusal on Plan 1 does not depend on unrelated workers in Plan 2 — *Verified: no auto-failover paths; `planLocalActiveAttempts` (`plans_execution_host.go:168-174`) scopes checks to the target plan; `TestPlanHostExecution_MultiHostPlacementRecoveryAndReconnect` PASS.*
- [x] A-011 R6: Pre-retry reconciliation refuses retry with `409 Conflict` (`attempt_already_running`) when a live worker Tab already exists for that issue, rather than launching a second attempt — *Verified: `reconcilePlanIssueBeforeRetry` + `writeAttemptAlreadyRunning` (`plans_sole_writer.go:374-447,506-510,727-731`); `plans_host_execution_e2e_test.go` and `plans_sole_writer_test.go` PASS.*

### Scenario Coverage

- [x] A-012 R8: Multi-host Go completion test (`plans_host_execution_e2e_test.go`) runs two plans on Host A and one plan on Host B and verifies local-only launches, missing-repo auto-clone & clone-and-retry, `owner_host` fencing & deliberate handoff, and dropped launch response reconnect proving each attempt starts strictly once — *Verified: `TestPlanHostExecution_MultiHostPlacementRecoveryAndReconnect` PASS under `-race`.*
- [x] A-013 R7: Playwright E2E spec (`plan-host-reconnect.spec.ts`) verifies desktop + mobile disconnected stale state, offline handoff guard, reconnect reconciliation, and missing-repo clone-and-retry with `op_id` reuse — *Verified: `just test-e2e plan-host-reconnect` 3/3 PASS.*

### Edge Cases & Error Handling

- [x] A-014 R4: Missing `hop` binary, unconfigured `hop.yaml`, unregistered repo, and git/SSH/HTTPS credential failures each produce distinct, actionable diagnostics without crashing or silently running in the wrong repository — *Verified: `internal/planmachine/repo.go` (`StrictRepoMatch: true`, 7 `RepoMissingReason` values) and `internal/planmachine/repo_test.go` PASS.*
- [x] A-015 R6: Reusing an `op_id` with a different payload digest returns `409 idempotency_conflict`; reusing an `op_id` with the same payload after commit returns `200 OK` with `idempotent_replay: true` — *Verified: `plans_idempotency.go:74,93-103`, `plans_sole_writer_test.go`, `plans_host_execution_e2e_test.go` PASS.*
- [x] A-016 R5: Calling `clone-and-retry` on a non-owning host fails closed with `409 Conflict` without running `hop clone` or mutating Linear — *Verified: `plans_sole_writer.go:691-703`, `plans_host_execution_e2e_test.go:469-471` PASS.*

### Code Quality

- [x] A-017 Pattern consistency: New Go closed sets (`RepoMissingReason`) define a named type, constants, and a `Parse*` function, and exhaustive switches carry `//exhaustive:enforce` where appropriate — *Verified: `ParseRepoMissingReason` (`app/backend/internal/planmachine/repo.go:35-49`) uses default-less `//exhaustive:enforce` switch; `grid/internal/exhaustiveguard/TestEnforcedSwitchesHaveNoDefault` PASS under `-race`.*
- [x] A-018 No unnecessary duplication: Existing `internal/hop`, `internal/gridpages`, `internal/planbindings`, `internal/autopilot/reconcile.go`, and `SessionContext` / `HostConnection` primitives are reused rather than duplicated — *Verified by diff inspection.*
- [x] A-019 Subprocess safety: All Go subprocess calls use `exec.CommandContext` with explicit argument slices and bounded timeouts — zero shell strings — *Verified: `api/health.go:91,102`, `internal/hop/hop.go:513,566`.*
- [x] A-020 Uniform HTTP verb: All new/updated mutating endpoints under `/api/*` use `POST` with `X-Grid-Api-Version: 2` — *Verified: `api/router.go:1204`, `api/version_guard.go`.*
- [x] A-021 Verification passes cleanly: `just lint`, `just check`, `just test-backend-race`, `just test-frontend`, targeted Playwright E2E specs, and `just build` succeed with zero failures — *Verified: `just lint` (0 issues), `just check`, `just build`, `just test-frontend` (37/37), `just test-e2e plan-host-reconnect` (3/3), and `just test-backend-race` across `internal/exhaustiveguard`, `internal/planmachine`, `internal/gridclient`, `api` (`TestHealth|TestPlan`), and `cmd/grid` (all 5 previously failing tests + `TestPlanRetry|TestPlanTopicRules`) all PASS.*
- [x] A-022 Test intent comments: Every new/modified Playwright `test()` in `app/frontend/tests/e2e/` includes the required `Proves:` and `Steps:` JSDoc block and file-header setup comment — *Verified: `app/frontend/tests/e2e/plan-host-reconnect.spec.ts:1-11,95-112,223-241,412-426`.*

### Security

- [x] A-023 R5: `clone-and-retry` strictly validates clone URLs (`hop.ValidateCloneURL`), group names (`hop.ValidateGroupName`), repo names, and `op_id`s (`gridv2.ValidateOpID`) before passing arguments to `hop`, and never leaks Linear tokens or git credentials in error messages or logs — *Verified: strict validation plus `planmachine.RedactRepoCredentials` (`internal/planmachine/repo.go:214-231`, `api/plans_sole_writer.go:578,605,615,823`); verified by `TestResolveRepoRoot_RedactsCredentialsAndGuardsEmptyClonePath` and `TestPlanSoleWriter_RetryIdempotencyAndCloneAndRetry` under `-race`.*

## Notes

- Work strictly independently of SHL-194's launch preflight UI — keep the Inspector recovery UI scoped solely to missing-repo/config/credentials recovery on escalated issues.
- Per-issue placement, daemon-to-daemon dispatch, and worker pools are explicitly out of scope.
- Check items as you review: `- [x]`.

## Deletion Candidates

- `app/backend/internal/gridclient/plan.go:464` (`(*Client).RetryPlanIssue`) — `cmd/grid/plan_retry.go` migrated to `RetryPlanIssueWithOptions`, leaving `RetryPlanIssue` with zero remaining callers.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | Whole-plan placement uses Grid Pages v2 multi-plan `plan_bindings` on the singleton `host_<12>` Workspace, fenced by Linear `## Policy owner_host`, with local-only execution and no per-issue placement or worker pools | Mandated by SHL-153 brief and Grid Pages API v2 (`SHL-203`/`SHL-206`) | S:95 R:85 A:95 D:95 |
| 2 | Certain | No automatic failover on disconnect or timeout; ownership moves only via deliberate handoff while the target plan has zero active workers, with best-effort unbind on the prior owner host | Mandated by SHL-153 brief; best-effort prior-host unbind keeps recovery possible when an old host is dead while `owner_host` remains the fail-closed fence | S:90 R:85 A:90 D:90 |
| 3 | Confident | Auto-clone registered uncloned repos via `hop clone <name>` during repo resolution; expose structured `RepoResolutionError` diagnostics and `POST /api/plans/{id}/issues/{key}/clone-and-retry` (plus CLI and Inspector recovery UI) for missing config/credentials/registration | Aligns with SHL-153 brief and `spec-plan-machine.md` while remaining independent of SHL-194 | S:75 R:75 A:75 D:70 |
| 4 | Confident | Add request-derived execution capability flags (`hop`, `git`, `gh`, `wt`, `fab`, `linearAuth`) additively to `GET /api/health` `capabilities` behind injectable test seams | Preserves compatibility, adheres to Constitution II (request-derived) and IV (minimal surface area) | S:70 R:80 A:75 D:70 |
| 5 | Certain | Check `Store.LookupCommittedOp` at the top of `SpawnOperatorTab`, preserve `Spawning` + `DispatchOpID` on ambiguous launch errors in `autopilot/spawn.go`, and add `op_id` receipts + pre-retry attempt reconciliation to `retry` and `clone-and-retry` | Required to prove each attempt starts strictly once across dropped launch responses and reconnects | S:90 R:85 A:90 D:90 |
| 6 | Confident | Show a dedicated non-fatal disconnected stale badge (`plan-disconnected-stale-badge` / `mobile-plan-disconnected-stale-badge`) on `/plan/$id` while keeping the last snapshot visible, disabling offline handoff, and auto-reconciling on reconnect | Clearly separates client disconnect staleness from Linear rate-limit staleness while reusing `SessionContext` and `HostConnection` | S:75 R:80 A:75 D:75 |

6 assumptions (3 certain, 3 confident, 0 tentative).
