# Plan: Make the server the sole workspace writer and scheduler

**Change**: 261230-0yts-server-sole-writer-scheduler
**Intake**: `intake.md`

## Requirements

### Grid Store & Server Ownership: Exclusive Writer Lock and Schema v2

#### R1: Exclusive Server Writer Lock and Duplicate Startup Rejection
`internal/gridstore` SHALL provide an exclusive non-blocking OS file lock (`AcquireWriterLock(gridDir, WriterLockOwner) (*WriterLock, error)`) on `<gridDir>/server.lock` (mode `0600`) persisting JSON owner metadata (`lock_version`, `pid`, `host_id`, `server_mode`, `version`, `bind_addr`, `started_at`), plus a non-mutating `ProbeWriterLock(gridDir)`. `serverboot.Run` SHALL acquire this lock before opening `gridstore.Service`, starting any scheduler (`cron.Ticker`, `HostLoop`, `planWatcher`), or binding the TCP listener, and release it cleanly on shutdown. Duplicate or simultaneous server starts targeting the same `$XDG_STATE_HOME/grid/` (including `gridd` + `gridd`, `grid serve` + `grid serve`, or `gridd` + `grid serve` on distinct ports) MUST fail fast with a typed `*WriterLockError` naming the lock path and active owner without mutating durable state or running any scheduler pass.

- **GIVEN** a `gridd` or `grid serve` process already holds `<state>/grid/server.lock`
- **WHEN** a second `gridd` or `grid serve` process starts against the same `$XDG_STATE_HOME/grid/` (even on a different port)
- **THEN** the second startup fails immediately with `*WriterLockError` reporting the lock path and active owner metadata
- **AND** no scheduler pass executes and no durable state is modified.
- **GIVEN** two server processes race to start simultaneously against an unlocked `$XDG_STATE_HOME/grid/`
- **WHEN** both execute `serverboot.Run` concurrently
- **THEN** exactly one acquires `server.lock` and starts serving, and the other fails fast with `*WriterLockError`.
- **GIVEN** the owning server terminates (gracefully or via crash/SIGKILL)
- **WHEN** a fresh `gridd` or `grid serve` starts
- **THEN** it acquires `server.lock` cleanly and rebuilds working state from durable sources.

#### R2: Schema v2 Upgrade, Read-Only Store Mode, and Obsolete-Writer Refusal
`internal/gridstore` SHALL upgrade `state.db` `meta.schema_version` from `1` to `2` (`SchemaVersionCurrent = 2`, additive-only over Schema v1 — preserving all v1 tables, columns, and stable IDs `host_*`, `ws_*`, `tab_*`, `stk_*`, `sfc_*`, `res_*`, `mux_id`) and record `meta.sole_writer = 'server'` on exclusive writer open. Pre-SHL-174 Schema v1 writers (`SchemaVersion1`) MUST be refused fail-closed with `*IncompatibleSchemaError` on every write transaction whether the v2 server is running or stopped, while read-only queries continue to work. `internal/gridstore` SHALL provide `OpenReadOnlyStore(dir)` / `OpenDefaultReadOnlyStore()` opening SQLite in read-only mode (`mode=ro`, no DDL/bootstrap, all write transactions refused with `ErrReadOnlyStore`). `GET /api/health` SHALL advertise `capabilities.soleWriter: true` and `store: {"schemaVersion": 2, "soleWriter": true}`.

- **GIVEN** an existing Schema v1 `state.db` with workspaces, tabs, plan bindings, and `plan_issue_links`
- **WHEN** a v2 server opens the store as the exclusive writer
- **THEN** `meta.schema_version` upgrades atomically to `'2'` and `meta.sole_writer` is set to `'server'`
- **AND** all existing `host_id`, workspace/tab/stack/surface/resource IDs, `mux_id`s, and plan bindings remain byte-for-byte intact.
- **GIVEN** a Schema v2 `state.db`
- **WHEN** an older Schema v1 writer (simulated with max supported version `1`) attempts any write transaction (whether the v2 server is running or stopped)
- **THEN** the write fails closed with `*IncompatibleSchemaError` without modifying `state.db`.
- **GIVEN** a Schema v2 `state.db` opened via `OpenReadOnlyStore`
- **WHEN** a caller runs `ReadHost`, `ReadWorkspace`, or `ResolveTerminalOwner`
- **THEN** the read succeeds without modifying `state.db`, and any write attempt returns `ErrReadOnlyStore`.

#### R3: Continuous Server OS-Lock Ownership of `operator/state.yaml` and `cron/`
`internal/operator` SHALL provide `AcquireProcessOwner(statePath)` holding the OS `flock` on `<statePath>.lock` (`state.yaml.lock`) continuously for the server's lifetime while serializing in-process server `Mutate` calls via a Go mutex. `internal/cron` SHALL provide `AcquireProcessOwner(cronDir)` holding the OS `flock` on both `<cronDir>/.lock` and the `<cronDir>` directory inode continuously for the server's lifetime while serializing in-process server ticks and entry mutations via Go mutexes. `serverboot.Run` SHALL acquire both process locks right after `server.lock` and release them cleanly on shutdown.

- **GIVEN** a running `gridd` or `grid serve` holding the process locks for `operator/state.yaml` and `cron/`
- **WHEN** an older external process attempts to lock `state.yaml.lock`, `cron/.lock`, or the `cron/` directory inode directly
- **THEN** the external `operator` writer fails with `ErrBusy`, the external `cron` mutation fails with `ErrEntriesBusy`, and the external `cron tick` observes `ErrTickHeld` with zero fires and zero writes
- **AND** the running server's own in-process `operator.Mutate`, `cron.Add`/`Edit`/`Remove`/`SetMuted`/`SetMuteLease`/`SetPinned`, and `cron.Tick` calls succeed concurrently without deadlock or self-contention.

### Shared Server Runtime & Scheduler

#### R4: Shared Sole-Writer Scheduler Stack in Both `gridd` and `grid serve`
Plan Machine tick wiring (`buildGridPlanMachineEnv`, `gridPlanSpawner`, `batchProbeBoundPlans`, `runBoundWorkspacePlanTick`, `kickBoundWorkspacePlanTick`, `planTickGates`), Grid-backed unbound Autopilot stepping, `HostLoop` construction, and `CronSessionRespawner` SHALL live in a shared internal package (`app/backend/internal/serverruntime/`) wired into `serverboot.Run` for **both** headless `gridd` (`cmd/gridd/main.go`) and transition `grid serve` (`cmd/grid/serve.go`). All server-side Plan, Autopilot, Operator, and Cron operations MUST use the server's singleton `*gridstore.Service` rather than calling `gridstore.OpenDefaultStore()` ad hoc. `riff.SpawnGrid` MUST require a non-nil `opts.Store` and SHALL NOT implicitly open the default store.

- **GIVEN** a headless `gridd` server started with `serverboot.Run`
- **WHEN** a workspace is bound to a Linear project or has unbound Autopilot attempts or cron entries
- **THEN** `gridd` runs `HostLoop` (deterministic `PlanTick` + Grid-backed unbound `AutopilotStep` + `CheckHost`), `planKicker` on human clears, and `cron.Ticker` through the singleton `*gridstore.Service` — identically to `grid serve` (without serving SPA or `/mcp`).
- **GIVEN** a call to `riff.SpawnGrid` with `opts.Store == nil`
- **WHEN** `SpawnGrid` validates its options
- **THEN** it fails closed with a validation error without opening `state.db`.

### Restart-Safe Dispatch Reconciliation

#### R5: Single-Attempt Resume Across Server Restart During Dispatch
`operator.Attempt` SHALL carry additive durable fields `DispatchOpID` (`dispatch_op_id`), `SpawningWorktree` (`spawning_worktree`), and `SpawningBranch` (`spawning_branch`). Before spawning, Autopilot SHALL atomically persist `Spawning` + `DispatchOpID` (`op_<ULID>`) in `state.yaml`, persist `SpawningWorktree`/`SpawningBranch` immediately after `wt create` succeeds, and pass `DispatchOpID` as the `OpID` into `riff.SpawnGrid` / `gridstore.MutateWorkspace` so the committed tab/surface receipt lands atomically in `state.db`'s `idempotency` table. Before evaluating Q1–Q5, Autopilot SHALL run deterministic `reconcileSpawning(ctx, st, f)` for attempts with `Spawning != "" && Pane == ""`:
1. Committed op/tab found in `state.db` (via `DispatchOpID` replay or fallback match on `Owner == "operator"` + `PlanIssue`/`WorktreeName`) with live or restorable terminal → attach `Pane`, `Window`, `Worktree`, `Branch` and clear `Spawning` markers without launching a second tab.
2. No committed tab in `state.db`, valid git worktree present at `SpawningWorktree` (or `<repo>.worktrees/<wtName>`) → record `ReuseWorktree`/`ReuseBranch` and clear `Spawning` so Q2 completes **one** spawn in that worktree.
3. Neither committed tab nor worktree exists → clear `Spawning` so Q2 launches **one** clean attempt.
4. Ambiguous or unreadable store state → preserve `Spawning` so Q3 escalates fail-closed.

- **GIVEN** a server crashes after stamping `Attempt.Spawning` + `DispatchOpID` and BEFORE `wt create`
- **WHEN** the server restarts and runs the next pass
- **THEN** `reconcileSpawning` clears `Spawning` and Q2 spawns exactly one worktree and one tab.
- **GIVEN** a server crashes AFTER `wt create` created the worktree and BEFORE `riff.SpawnGrid` committed to `state.db`
- **WHEN** the server restarts and runs the next pass
- **THEN** `reconcileSpawning` detects the existing worktree, sets `ReuseWorktree`/`ReuseBranch`, clears `Spawning`, and Q2 spawns exactly one tab into that worktree (zero duplicate worktrees/tabs).
- **GIVEN** a server crashes AFTER `riff.SpawnGrid` committed the tab + `gmuxd` terminal to `state.db` and BEFORE `e.attach` cleared `Attempt.Spawning` in `state.yaml`
- **WHEN** the server restarts and runs the next pass
- **THEN** `reconcileSpawning` finds the committed tab via `DispatchOpID` in `state.db`, verifies the surviving `gmuxd` terminal, attaches `Attempt.Pane`/`Worktree`/`Branch`, clears `Spawning`, and resumes that single live attempt without spawning a second tab or triggering Q3 escalation.

### Server Operations & CLI Thin-Client Routing

#### R6: Server-Only Plan Operations, External Linear Edit Preservation, and Owner-Host Fencing
`api/plans*.go` SHALL expose server operations for every workspace-bound Plan action using uniform `GET`/`POST` behind `apiAuthMiddleware` and `apiVersionGuardMiddleware`:
- Existing: `GET /api/plans`, `GET /api/plans/{id}`, `POST /api/plans/{id}/bind`, `POST /api/plans/{id}/refresh`, `POST /api/plans/{id}/policy`, `POST /api/plans/{id}/issues/{key}/{answer,reject,state,chart}`.
- New: `POST /api/plans/unbind`, `POST /api/plans/{id}/tick` (and `POST /api/plans/tick`), `POST /api/plans/{id}/issues/{key}/retry`, `POST /api/plans/{id}/issues/{key}/result`, `POST /api/plans/{id}/propose`, `POST /api/plans/{id}/issues/create`, `POST /api/plans/{id}/issues/{key}/comment`, `POST /api/plans/{id}/issues/{key}/block`, `POST /api/plans/{id}/issues/{key}/unblock`.

Every mutating Plan handler MUST hold the per-project `content:<slug>` (or issue) lock and re-fetch fresh Linear state immediately before writing, applying targeted patches so external Linear edits outside the modified field/section are preserved verbatim. `bind`, `unbind`, and `tick` MUST enforce `owner_host` fencing (`409` on cross-host bind without `takeover: true`; `Skipped: true` on non-owner tick; `owner_host` cleared on unbind only when self-owned and last bound workspace). All `grid plan` workspace/graph CLI verbs (`bind`, `unbind`, `list`, `show`, `frontier`, `inbox`, `answer`, `reject`, `clear`, `chart`, `tick`, `policy`, `retry`, `result`, `propose`, `issue *`, `map`) SHALL route exclusively through `internal/gridclient` with all silent CLI direct-Linear and direct-`state.db` fallback writes (`writePlanDirectWithAccount`, `planGridStoreFn` writes) removed. `grid plan auth` and `grid plan init` remain host credential/team setup commands without writing workspace state.

- **GIVEN** an external user edits a Linear project's `## Goal` or adds notes in Linear while Grid caches the project
- **WHEN** `POST /api/plans/{id}/policy`, `bind`, `unbind`, or `answer` updates `## Policy` or an issue
- **THEN** the server re-fetches fresh Linear content under the per-project lock and preserves the external Linear edits verbatim.
- **GIVEN** a Linear project owned by `host-a`
- **WHEN** `grid plan bind` runs on `host-b` without `--takeover`
- **THEN** the server refuses with HTTP `409` (no state mutation); with `--takeover`, `owner_host` transfers to `host-b` and the workspace binds atomically.
- **GIVEN** no Grid server is reachable at the selected host target
- **WHEN** the user runs `grid plan bind`, `unbind`, `answer`, `reject`, `policy`, `chart`, `tick`, `retry`, `result`, or `propose`
- **THEN** the CLI fails closed (exit 1) naming the target host and remedy, with zero writes to `state.db`, `operator/host.wake`, or Linear.

#### R7: Server-Only Autopilot and Operator Operations
`api/` SHALL expose uniform `GET`/`POST` server operations for Autopilot and Operator state behind `apiAuthMiddleware` and `apiVersionGuardMiddleware`:
- Autopilot (`api/operator_autopilot.go`): `GET /api/operator/autopilot/status`, `POST /api/operator/autopilot/{queue,step,stop,rm,resume,pause}` executing against the server's singleton `*gridstore.Service` and server-owned `operator/state.yaml` + per-workspace pass locks.
- Operator (`api/operator_track.go`, `api/operator*.go`): `GET /api/operator/track`, `POST /api/operator/track/{add,update,observe,rm,note,pause,resume}`, `POST /api/operator/check`, `POST /api/operator/brief`, `POST /api/operator/adopt`, plus existing `POST /api/operator/wake`, `POST /api/operator-request`, `POST /api/windows/{windowId}/operator-request`.

All `grid operator autopilot *`, `grid operator track *`, `grid operator check`, `grid operator brief`, `grid operator adopt`, `grid operator wake`, `grid operator request`, `grid operator hooks` wakes, and `grid operator run-exec` SHALL route through `internal/gridclient` with zero direct CLI writes to `operator/state.yaml`, `operator/host.wake`, `pass-<ws>.lock`, or `cron/` events.

- **GIVEN** a running `gridd` (local or remote via `--host` / `default_host`)
- **WHEN** the user invokes `grid operator autopilot queue|step|stop|status|rm|resume|pause` or `grid operator track add|update|observe|rm|list|show|note|pause|resume` or `grid operator check|brief|wake|adopt|request`
- **THEN** the CLI executes exclusively through the server HTTP API via `gridclient`, preserving existing CLI output shapes and exit codes (`0` ok, `1` operational / queue-busy, `2` usage).
- **GIVEN** the target server is unreachable
- **WHEN** any mutating `grid operator autopilot`, `track`, `check`, `adopt`, or `wake` verb runs
- **THEN** it fails closed with host + remedy and makes zero local file writes.

#### R8: Server-Only Cron Operations and Tick Endpoint
`api/cron.go` SHALL provide full CLI parity on `GET /api/cron` and `POST /api/cron/{create,delete,mute,pin,edit}` (supporting `createdBy`, `mute` `for` lease + `until` receipt, `wakeOn` `agent-state-change` & `plan-done` + `group`, `ifAbsent`, `respawn`, `freshAfter`, `target.server`, and structured list records) and SHALL add `POST /api/cron/tick` to execute one serialized server-side `cron.Tick` sweep using the server's deliverer and session respawner. All `grid cron add|edit|rm|mute|pin|list|tick` CLI commands SHALL route exclusively through `internal/gridclient` with zero direct CLI reads/writes to `cron/*.yaml` or direct CLI `cron.Tick` execution.

- **GIVEN** a running `gridd` (local or remote)
- **WHEN** the user invokes `grid cron add`, `edit`, `rm`, `mute`, `pin`, `list`, or `tick`
- **THEN** the CLI executes exclusively via `gridclient` against `/api/cron*` and `POST /api/cron/tick`, waking SSE on mutations and preserving existing CLI receipts and exit codes.
- **GIVEN** the target server is unreachable
- **WHEN** `grid cron add|edit|rm|mute|pin|tick` runs
- **THEN** it fails closed with host + remedy and makes zero local writes to `cron/`.

#### R9: Preservation of Offline Hooks, Agent Context, Agent Identity, and MCP Isolation
The following host-local paths MUST remain functional offline during server downtime and MUST NEVER open `state.db` in write mode:
1. `grid agent hook` / `grid agent-hook` (`cmd/grid/agent_hook.go`): writes ephemeral Constitution X telemetry solely to `$XDG_STATE_HOME/grid/agent-state/<mux_id>/<terminal_id>.json` (and tmux `@rk_pane_*`), always exiting `0`; reconciled by the server on startup/read.
2. `grid context save|load|list` (`cmd/grid/context*.go`): reads/writes private same-host handoff notes under `$XDG_STATE_HOME/grid/contexts/`, resolving caller facts read-only via `OpenReadOnlyStore` with graceful offline fallback.
3. `grid gig-context` (`cmd/grid/gig_context.go`) and `grid tab url` (`cmd/grid/tab_url.go`): resolve terminal owner, preset ladder, and canonical/local tab URLs via `gridstore.OpenReadOnlyStore()` (never writing `state.db`), degrading cleanly offline.
4. MCP tool-child isolation (`cmd/grid/grid_client.go`, `host_dispatch.go`): inside an MCP tool child (`startedAsMCPToolChild || mcp.IsToolChild(ctx)`), `default_host` is ignored and `--host` exits `2` across all newly routed `plan`, `operator`, and `cron` commands.

- **GIVEN** no `gridd` or `grid serve` is running against an isolated `XDG_STATE_HOME` containing a Schema v2 `state.db`
- **WHEN** `grid agent hook`, `grid context save`, `grid context list`, `grid gig-context`, and `grid tab url` execute
- **THEN** every command succeeds cleanly without modifying `state.db` (`state.db` mtime/rev untouched)
- **AND WHEN** `gridd` subsequently starts, it reads the offline-written agent-state sidecar during live reconciliation.

### Migration Preflight

#### R10: Explicit Migration Preflight Result for Obsolete Writers
`internal/gridstore` SHALL expose a side-effect-free `EvaluateWriterPreflight(ctx, WriterPreflightOptions) WriterPreflightReport` using closed-set Go types (`WriterPreflightStatus`: `clean` | `upgrade_ready` | `obsolete_writers_detected` | `incompatible_schema` with `ParseWriterPreflightStatus`; `ObsoleteWriterKind`: `obsolete_server` | `schema_v1_unmigrated` | `legacy_cron_operator_loop` | `foreign_state_lock` | `stale_lock_owner` with `ParseObsoleteWriterKind`). It SHALL probe `state.db` read-only (`schema_version`, `sole_writer`), `server.lock` liveness/owner metadata, local `/api/health` (`capabilities.soleWriter`), `cron/*.yaml` for legacy `run: operator-loop` entries, and `operator`/`cron` lock files held while `server.lock` is not held. `grid doctor` SHALL surface this as an explicit `"sole-writer preflight"` check row in both human output (`[PASS]`/`[WARN]`/`[FAIL]`) and `--json` output with structured findings and remedies.

- **GIVEN** a host with a running pre-sole-writer server (`capabilities.soleWriter == false`), or legacy `cron` `operator-loop` entries, or a non-server process holding `operator/state.yaml.lock` or `cron/.lock`
- **WHEN** `EvaluateWriterPreflight` or `grid doctor [--json]` runs
- **THEN** it returns `status: "obsolete_writers_detected"` (`OK: false` in `doctor`), lists each explicit `ObsoleteWriterFinding{Kind, Target, Detail, Remedy}`, and never mutates any state file.
- **GIVEN** a host with Schema v1 `state.db` and no obsolete writers active
- **WHEN** `EvaluateWriterPreflight` or `grid doctor [--json]` runs
- **THEN** it returns `status: "upgrade_ready"` (advisory `[WARN]` with upgrade guidance).
- **GIVEN** a host with Schema v2 `state.db` (`sole_writer = server`), active v2 `gridd` holding `server.lock`, and no obsolete writers
- **WHEN** `EvaluateWriterPreflight` or `grid doctor [--json]` runs
- **THEN** it returns `status: "clean"` (`[PASS]`).

### Verification & Evidence

#### R11: Isolated Qualification Tests and CLI Before/After Demo Evidence
All new behaviors MUST be verified on isolated throwaway fixtures (`XDG_STATE_HOME`, `GRID_CONFIG_DIR`, temp git repos, stubbed Linear/gh/gmuxd) with zero impact on live workspaces, including a CLI Before/After demo command list at `app/backend/tests/demo/server-sole-writer.demo` run via `just demo server-sole-writer --before main`.

- **GIVEN** isolated test fixtures and the throwaway CLI demo harness
- **WHEN** `just lint`, `just test-backend`, `just test-backend-race`, `just test-demo`, and `just demo server-sole-writer --before main` execute
- **THEN** all checks pass with race-free execution and reproducible Before/After transcripts demonstrating duplicate-startup failure, obsolete-writer blocking, sole-writer preflight, and server-routed plan/operator/cron operations.

### Design Decisions

#### Schema v2 + Continuous OS Locks for Obsolete-Writer Defense-in-Depth
**Decision**: Bump `state.db` `schema_version` from `1` to `2` (strictly additive) AND have `serverboot.Run` continuously hold OS `flock`s on `grid/server.lock`, `operator/state.yaml.lock`, `cron/.lock`, and the `cron/` directory inode while serializing in-process server mutations with Go mutexes.
**Why**: Pre-SHL-174 `gridstore` binaries already fail closed on `schema_version > 1` (`*IncompatibleSchemaError` / HTTP `426`) even while the server is down, and older `operator`/`cron` CLI binaries already respect `state.yaml.lock` / `cron/.lock` / `cron` dir `flock` (`ErrBusy` / `ErrTickHeld` / `ErrEntriesBusy`). Together they prevent older writers from silently bypassing exclusive ownership across all three durable stores without violating Constitution II's narrow SQLite carve-out.
**Rejected**: Migrating `operator/state.yaml` and `cron/*.yaml` into SQLite tables (violates Constitution II's plain-file principle for non-workspace state and breaks existing file layouts) or relying solely on `server.lock` (invisible to older pre-SHL-174 binaries).
*Introduced by*: 261230-0yts-server-sole-writer-scheduler

#### Pre-Rule `DispatchOpID` Spawn Reconciliation over Blind Q3 Escalation
**Decision**: Stamp durable `DispatchOpID` (`op_<ULID>`) and `SpawningWorktree`/`SpawningBranch` onto `operator.Attempt`, pass `DispatchOpID` into `riff.SpawnGrid` / `state.db` `idempotency`, and run `reconcileSpawning` before Q1–Q5 to resume the exact single attempt across all three crash-during-dispatch boundaries.
**Why**: Blind Q3 escalation stalls automation whenever `gridd` restarts mid-dispatch; matching against `state.db`'s ACID `idempotency` table and git worktree presence deterministically recovers a committed tab or half-created worktree into one running attempt while keeping Q3 as the fail-closed backstop for genuinely ambiguous states.
**Rejected**: Auto-clearing `Spawning` blindly on restart (would spawn duplicate worktrees and duplicate tabs if the crash happened after `SpawnGrid` committed to `state.db`).
*Introduced by*: 261230-0yts-server-sole-writer-scheduler

### Deprecated Requirements

#### Silent CLI Direct-Linear Fallback Writes (`writePlanDirectWithAccount`)
**Reason**: Allowed CLI clearing (`answer`, `reject`, `state`) and `policy` writes to bypass the server's per-project `content:` lock, `MultiHostCache`, and `HostLoop` kick pipeline and write `operator/host.wake` directly from disk.
**Migration**: All workspace-bound Plan mutations route through `internal/gridclient` to `/api/plans/*` and fail closed with host + remedy when no server is reachable.

#### Direct CLI Writes to `state.db`, `operator/state.yaml`, and `cron/*.yaml`
**Reason**: Caused split-brain state mutations and double-scheduling between CLI processes and the running server, and broke standalone/remote CLI operation against headless `gridd`.
**Migration**: All Plan, Autopilot, Operator, and Cron CLI mutations and ticks route through `internal/gridclient` to server HTTP operations; offline read-only identity paths use `gridstore.OpenReadOnlyStore()`.

## Tasks

### Phase 1: Setup & Core Ownership Primitives

- [x] T001 Implement exclusive server writer lock (`AcquireWriterLock`, `ProbeWriterLock`, `WriterLockOwner`, `*WriterLockError`) in `app/backend/internal/gridstore/lock.go` with unit and concurrent-race tests in `app/backend/internal/gridstore/lock_test.go` <!-- R1 -->
- [x] T002 Upgrade `app/backend/internal/gridstore/sqlite.go`, `store.go`, `schema.go` to Schema v2 (`SchemaVersionCurrent = 2`, additive `meta.sole_writer = 'server'`), add `OpenReadOnlyStore` / `OpenDefaultReadOnlyStore` (`mode=ro`, `ErrReadOnlyStore`), and add tests verifying v1→v2 lossless upgrade, older v1 writer `*IncompatibleSchemaError` refusal, and read-only safety in `app/backend/internal/gridstore/sqlite_test.go` <!-- R2 -->
- [x] T003 [P] Add continuous process-owner OS lock helpers `operator.AcquireProcessOwner` in `app/backend/internal/operator/store.go` (plus `Attempt.DispatchOpID`, `SpawningWorktree`, `SpawningBranch` in `schema.go`) and `cron.AcquireProcessOwner` in `app/backend/internal/cron/lock.go` and `store.go`, with tests proving external older writers hit `ErrBusy`/`ErrEntriesBusy`/`ErrTickHeld` while in-process server calls succeed <!-- R3 -->
- [x] T004 [P] Implement `EvaluateWriterPreflight` with closed-set `WriterPreflightStatus` and `ObsoleteWriterKind` types in `app/backend/internal/gridstore/preflight.go` and unit tests covering all statuses and finding kinds in `app/backend/internal/gridstore/preflight_test.go` <!-- R10 -->

### Phase 2: Shared Server Runtime & Restart-Safe Dispatch

- [x] T005 Wire exclusive `server.lock` + `operator`/`cron` process-owner locks into `app/backend/internal/serverboot/boot.go` (with clean shutdown release and fail-fast duplicate-startup rejection), advertise `capabilities.soleWriter` and `store` in `app/backend/api/health.go` and `app/backend/internal/hosts/probe.go`, and add simultaneous/duplicate startup tests in `app/backend/internal/serverboot/boot_test.go` <!-- R1 -->
- [x] T006 Extract shared Plan/Autopilot/OperatorLoop/Cron runtime wiring out of `app/backend/cmd/grid/{plan_tick,cron_operator_loop,cron_respawn_session,plan}.go` into `app/backend/internal/serverruntime/` using the server's singleton `*gridstore.Service`, enforce non-nil `opts.Store` and `OpID` pass-through in `app/backend/internal/riff/grid.go`, and wire `serverruntime` into both `app/backend/cmd/gridd/main.go` and `app/backend/cmd/grid/serve.go` <!-- R4 -->
- [x] T007 Implement durable `DispatchOpID`/`SpawningWorktree`/`SpawningBranch` stamping and deterministic pre-rule `reconcileSpawning` in `app/backend/internal/autopilot/{reconcile.go,spawn.go,grid_spawn.go,autopilot.go}` and `app/backend/internal/serverruntime/`, with crash/restart-during-dispatch tests across all 3 boundaries (before `wt create`, after `wt create`, after `SpawnGrid` commit) proving single-attempt resume <!-- R5 -->

### Phase 3: Server HTTP Operations & `gridclient`

- [x] T008 Extend `app/backend/api/plans*.go` and `app/backend/api/router.go` with `POST /api/plans/unbind`, `POST /api/plans/{id}/tick` (`POST /api/plans/tick`), `POST /api/plans/{id}/issues/{key}/retry`, `POST /api/plans/{id}/issues/{key}/result`, `POST /api/plans/{id}/propose`, and `POST /api/plans/{id}/issues/{create,{key}/comment,{key}/block,{key}/unblock}`, ensuring fresh Linear re-fetch under `content:<slug>` lock (preserving external Linear edits) and `owner_host` fencing, with handler tests in `app/backend/api/plans_sole_writer_test.go` <!-- R6 -->
- [x] T009 [P] Add Autopilot and Operator server HTTP handlers in `app/backend/api/operator_autopilot.go`, `app/backend/api/operator_track.go`, and `app/backend/api/operator.go` (`GET /api/operator/autopilot/status`, `POST /api/operator/autopilot/{queue,step,stop,rm,resume,pause}`, `GET /api/operator/track`, `POST /api/operator/track/{add,update,observe,rm,note,pause,resume}`, `POST /api/operator/{check,brief,adopt}`) wired in `app/backend/api/router.go`, with tests <!-- R7 -->
- [x] T010 [P] Extend `app/backend/api/cron.go` for full CLI parity (`createdBy`, `wakeOn` `plan-done` + `group`, `mute` lease `until` receipt, `ifAbsent`/`respawn`/`freshAfter`, `target.server`, delivery log) and add `POST /api/cron/tick` in `app/backend/api/cron.go` and `app/backend/api/router.go`, with tests <!-- R8 -->
- [x] T011 Add typed Plan, Autopilot, Operator, and Cron client methods and deadlines in `app/backend/internal/gridclient/{plan.go,operator.go,cron.go,client.go}` with unit tests covering negotiation, auth, deadlines, and host+remedy errors <!-- R6 -->

### Phase 4: CLI Thin-Client Migration, Offline Audit, Preflight & Evidence

- [x] T012 Migrate `app/backend/cmd/grid/{plan,plan_tick,plan_clear,plan_clear_daemon,plan_clear_sweep,plan_policy,plan_propose,plan_retry}.go` and `host_dispatch.go` to route exclusively via `resolveGridClient(cmd)`, deleting `writePlanDirectWithAccount` and all direct `state.db` / `host.wake` CLI writes while keeping `plan auth` / `plan init` as host setup; update/add CLI tests verifying fail-closed behavior and MCP tool-child isolation <!-- R6 -->
- [x] T013 [P] Migrate `app/backend/cmd/grid/{operator_autopilot,operator_autopilot_admin,operator_track,operator_check,operator_brief,operator_adopt,operator_wake,operator_request,operator_hooks,operator_run_exec}.go` and `app/backend/cmd/grid/{cron,cron_add,cron_edit,cron_mut,cron_list,cron_tick}.go` to route exclusively via `resolveGridClient(cmd)` with zero direct writes to `operator/state.yaml`, `host.wake`, `pass-*.lock`, or `cron/*.yaml`; update/add CLI tests <!-- R7 -->
- [x] T014 [P] Audit and harden offline/local-only paths: switch `app/backend/cmd/grid/gig_context.go`, `tab_url.go`, and `context_facts.go` to `gridstore.OpenReadOnlyStore()`, verify `agent_hook.go` sidecars and `context_save.go` work offline against a Schema v2 `state.db` without mutating it, and wire `"sole-writer preflight"` into `app/backend/cmd/grid/doctor.go` with tests <!-- R9 -->
- [x] T015 Add end-to-end integration tests in `app/backend/cmd/grid/sole_writer_integration_test.go` covering duplicate `gridd`/`grid serve` startup failure, older Schema v1 & direct-lock writer refusal, restart-during-dispatch single-attempt resume, external Linear edit preservation, `owner_host` fencing, offline hooks/context/identity, and migration preflight <!-- R11 -->
- [x] T016 Create CLI demo `app/backend/tests/demo/server-sole-writer.demo`, run `just lint`, `just test-backend`, `just test-backend-race`, `just test-demo`, and `just demo server-sole-writer --before main` to verify full qualification <!-- R11 -->

## Execution Order

- T001, T002, T003, T004 establish the ownership primitives and preflight library (T003 & T004 can run in parallel with T001–T002).
- T005 depends on T001–T003; T006 depends on T002–T005; T007 depends on T003 and T006.
- T008, T009, T010 depend on T006–T007 (can proceed in parallel across API domains); T011 depends on T008–T010 wire contracts.
- T012, T013, T014 depend on T004 and T011 (can proceed in parallel across CLI families); T015–T016 run final end-to-end integration and qualification.

## Acceptance

### Functional Completeness

- [x] A-001 R1: `serverboot.Run` acquires exclusive non-blocking `<gridDir>/server.lock` with JSON owner metadata before store/scheduler/listener startup, and duplicate/simultaneous startups (`gridd`+`gridd`, `gridd`+`grid serve`) fail fast with `*WriterLockError` without double scheduling or state mutation.
- [x] A-002 R2: `state.db` upgrades losslessly from Schema v1 to Schema v2 (`meta.schema_version = '2'`, `meta.sole_writer = 'server'`) preserving all stable IDs and plan links; `OpenReadOnlyStore` permits offline reads while refusing writes with `ErrReadOnlyStore`; `GET /api/health` advertises `capabilities.soleWriter: true` and `store.schemaVersion: 2`.
- [x] A-003 R3: Running server holds continuous OS flocks on `operator/state.yaml.lock`, `cron/.lock`, and the `cron/` directory inode while in-process server mutations and ticks execute cleanly via Go mutexes.
- [x] A-004 R4: Both headless `gridd` and transition `grid serve` run the full shared `serverruntime` scheduler stack (`HostLoop`, `PlanTick`/`planKicker`, Grid-backed unbound `AutopilotStep`, `cron.Ticker` + respawner) over the server's singleton `*gridstore.Service`, and `riff.SpawnGrid` rejects nil `opts.Store`.
- [x] A-005 R5: Autopilot persists `DispatchOpID` + `SpawningWorktree`/`SpawningBranch`, passes `OpID` into `riff.SpawnGrid` / `state.db` `idempotency`, and runs `reconcileSpawning` before Q1–Q5 so server restarts during dispatch resume exactly one attempt across all three crash boundaries.
- [x] A-006 R6: All workspace-bound Plan bindings (`bind`/`unbind`), reads (`list`/`show`/`frontier`/`inbox`/`map`), clearing (`answer`/`reject`/`clear`/`state`), `policy`, `chart`, `tick`, `retry`, `result`, `propose`, and issue verbs execute via server HTTP operations through `gridclient`, preserving external Linear edits under fresh-read `content:` locks and enforcing `owner_host` fencing.
- [x] A-007 R7: All Autopilot (`queue`/`step`/`stop`/`status`/`rm`/`resume`/`pause`) and Operator (`track *`, `check`, `brief`, `adopt`, `wake`, `request`, `hooks` wake, `run-exec`) verbs execute via server HTTP operations through `gridclient`.
- [x] A-008 R8: All Cron verbs (`add`, `edit`, `rm`, `mute`, `pin`, `list`, `tick`) execute via server HTTP operations (`/api/cron*`, `POST /api/cron/tick`) through `gridclient` with full CLI parity.
- [x] A-009 R9: Offline `grid agent hook` sidecars, `grid context save|load|list`, and read-only `grid gig-context` / `grid tab url` succeed while the server is stopped without mutating `state.db`, and sidecars reconcile when the server starts.
- [x] A-010 R10: `gridstore.EvaluateWriterPreflight` and `grid doctor [--json]` `"sole-writer preflight"` emit explicit structured results (`clean`, `upgrade_ready`, `obsolete_writers_detected`, `incompatible_schema`) and actionable findings/remedies for obsolete writers.

### Behavioral Correctness

- [x] A-011 R2: Pre-SHL-174 Schema v1 writers fail closed with `*IncompatibleSchemaError` against Schema v2 `state.db` both while the server is running and while it is stopped.
- [x] A-012 R3: External older writers targeting `operator/state.yaml` or `cron/` while the server runs fail closed (`ErrBusy`, `ErrEntriesBusy`, `ErrTickHeld`) without mutating state or firing duplicate ticks.
- [x] A-013 R6: `grid plan` clearing/policy/binding/tick verbs fail closed with host + remedy when the server is unreachable, with zero silent direct-Linear or direct-disk fallback writes.
- [x] A-014 R9: MCP tool-child isolation (`default_host` ignored, `--host` exit 2) holds across all newly routed `plan`, `operator`, and `cron` commands.

### Removal Verification

- [x] A-015 R6: `writePlanDirectWithAccount` and direct `state.db` write paths in `cmd/grid/plan*.go` are removed with no dead fallback code left behind.
- [x] A-016 R7: Direct `operator/state.yaml`, `pass-*.lock`, `host.wake`, and `cron/*.yaml` CLI write paths in `cmd/grid/operator*.go` and `cmd/grid/cron*.go` are removed.
- [x] A-017 R4: Ad-hoc `gridstore.OpenDefaultStore()` calls inside server callbacks and `internal/riff/grid.go` fallback open are removed.

### Scenario Coverage

- [x] A-018 R1: Automated tests verify simultaneous/duplicate startup rejection (`gridd`+`gridd` and `gridd`+`grid serve` on distinct ports) and clean lock recovery after process exit.
- [x] A-019 R5: Automated tests verify restart-during-dispatch single-attempt resume across all three crash boundaries (pre-`wt create`, post-`wt create`, post-`SpawnGrid` commit) with zero duplicate worktrees or tabs.
- [x] A-020 R6: Automated tests verify external Linear edits to unrelated project/issue sections survive server `bind`, `unbind`, `policy`, and `answer` writes, and `owner_host` fencing rejects unauthorized cross-host binds (`409`) and skips non-owner ticks.
- [x] A-021 R10: Automated tests verify `EvaluateWriterPreflight` and `grid doctor --json` across `clean`, `upgrade_ready`, `obsolete_writers_detected` (all obsolete writer kinds), and `incompatible_schema`.
- [x] A-022 R11: `just lint`, `just test-backend`, `just test-backend-race`, `just test-demo`, and `just demo server-sole-writer --before main` pass cleanly on isolated fixtures without touching live workspaces.

### Edge Cases & Error Handling

- [x] A-023 R5: Ambiguous or unreadable store state during `reconcileSpawning` leaves `Attempt.Spawning` intact so rule Q3 escalates fail-closed rather than spawning a duplicate attempt.
- [x] A-024 R1: Stale `server.lock` left after an ungraceful crash is cleanly overwritten on next server startup once OS `flock` succeeds, and `ProbeWriterLock` distinguishes live lock holders from stale metadata.

### Code Quality

- [x] A-025 Pattern consistency: New closed-set enums (`WriterPreflightStatus`, `ObsoleteWriterKind`, etc.) use named Go types with `Parse*` functions and `//exhaustive:enforce` switches where appropriate; all HTTP routes follow uniform `GET`/`POST` (Constitution IX).
- [x] A-026 No unnecessary duplication: Existing `internal/gridclient`, `internal/gridstore`, `internal/filelock`, `internal/fsatomic`, and `api` error/auth/version-guard middleware are reused without duplicating helpers; no comments narrate code or cite change IDs/PR numbers.

### Security

- [x] A-027 R6: All subprocess calls in new/moved runtime code use `exec.CommandContext` with explicit argument slices and bounded timeouts; all user-provided IDs/slugs/keys/paths are validated before queries, lock paths, or subprocess execution; all new `/api/*` routes enforce `apiAuthMiddleware` and `apiVersionGuardMiddleware`.

## Notes

- Check items as you review: `- [x]`
- All acceptance items must pass before `/fab-continue` (hydrate)
- If an item is not applicable, mark checked and prefix with **N/A**: `- [x] A-NNN **N/A**: {reason}`

## Deletion Candidates

- `app/backend/cmd/grid/cron.go:95-96` (`cronDirFn`) — unused test seam left over after removing direct CLI `cronDir()` disk access (still referenced only by test cleanup in `cron_test.go` and `mcp_runner_test.go`)
- `app/backend/internal/autopilot/grid_spawn.go` (`GridSpawner`) — superseded in server runtime by `serverruntime.GridPlanSpawner`; currently only referenced in `internal/autopilot/*_test.go`

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | All new server endpoints use uniform `GET`/`POST` verbs behind `apiAuthMiddleware` and `apiVersionGuardMiddleware` | Mandated by Constitution IX and SHL-170/171 fail-closed API negotiation | S:95 R:95 A:100 D:100 |
| 2 | Certain | Offline `grid agent hook` sidecars, `grid context` handoff notes, and read-only `grid gig-context` / `grid tab url` remain functional during server downtime without writing `state.db` | Explicitly required by SHL-174 brief and Constitution II & X | S:95 R:90 A:95 D:95 |
| 3 | Certain | Linear and GitHub remain authoritative for plan content and merge evidence; every server Linear mutation re-fetches fresh state under the per-project `content:` lock before patching | Explicitly required by SHL-174 brief | S:95 R:90 A:95 D:95 |
| 4 | Confident | Bump `state.db` `schema_version` from `1` to `2` (additive-only) and hold continuous server OS locks on `server.lock`, `operator/state.yaml.lock`, `cron/.lock`, and the `cron/` directory inode to block obsolete writers | Leverages `gridstore`'s existing fail-closed `ver > SchemaVersion1` guard and existing `operator`/`cron` OS flocks without violating Constitution II's plain-file rule | S:80 R:65 A:85 D:75 |
| 5 | Confident | Remove silent CLI direct-Linear fallback writes (`writePlanDirectWithAccount`) for workspace-bound clearing, policy, and state mutations; fail closed with host + remedy when server is unreachable | Eliminates split-brain bypass of server locks, caches, and wake/kick loops | S:85 R:75 A:80 D:75 |
| 6 | Confident | Reconcile `Attempt.Spawning` on restart using durable `DispatchOpID` in `state.db`'s `idempotency` table plus git worktree probing before Q1–Q5, resuming one attempt while keeping Q3 as ambiguous fallback | Satisfies single-attempt resume across all three crash-during-dispatch boundaries | S:85 R:70 A:85 D:70 |
| 7 | Confident | Surface migration preflight with explicit obsolete-writer results via `gridstore.EvaluateWriterPreflight`, `grid doctor` `"sole-writer preflight"` row (human + `--json`), and `GET /api/health` `capabilities.soleWriter` | Provides machine-readable preflight verdicts while keeping CLI surface minimal (Constitution IV) | S:75 R:80 A:80 D:70 |
| 8 | Confident | Keep `operator/state.yaml` and `cron/*.yaml` as plain files under continuous server OS-flock ownership rather than migrating them into SQLite tables | Respects Constitution II's narrow SQLite carve-out while enforcing sole-server write ownership | S:75 R:75 A:85 D:75 |
| 9 | Confident | Route `grid operator hooks` PR webhook wakes through `POST /api/operator/wake` via `gridclient` rather than writing `operator/host.wake` directly | Keeps server as sole writer of `operator/` files and delivers immediate `HostLoop.NotifyWake` signaling | S:70 R:80 A:75 D:70 |
| 10 | Confident | Keep `grid plan auth` (`login`, `set`, `remove`, `status`) and `grid plan init` as host-level Linear credential/team setup (no workspace store writes; remote hosts use `/api/linear/auth/` routes) | Credentials must be bootstrappable before starting `gridd` and never mutate workspace or scheduler state | S:65 R:80 A:75 D:65 |

10 assumptions (3 certain, 7 confident, 0 tentative).
