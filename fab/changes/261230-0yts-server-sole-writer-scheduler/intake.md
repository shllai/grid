# Intake: Make the server the sole workspace writer and scheduler

**Change**: 261230-0yts-server-sole-writer-scheduler
**Created**: 2026-12-30

## Origin

> # Plan: Grid Client–Server Architecture (70174c527c42)
>
> ## Plan Goal
> Run one locally packaged [Grid.app](<http://Grid.app>) against multiple headless hosts. The CLI must see the same workspaces. Verify that upgrading or rolling back gridd preserves live agents, terminal identity and plan state on Linux and macOS.
>
> ## Policy
> - Authority: `deliver`
> - Merge mode: `merge-auto`
> - Base branch: `main`
> - Plan URL: https://linear.app/shllai/project/grid-client-server-architecture-70174c527c42
>
> ## Issue Brief: SHL-174 — E · Make the server the sole workspace writer and scheduler
> - Kind: `build`
> - Repo: `grid`
> - Issue URL: https://linear.app/shllai/issue/SHL-174/e-make-the-server-the-sole-workspace-writer-and-scheduler
>
> ## Outcome and acceptance checks
>
> Move plan bindings, charting, clearing, ticks, Autopilot, operator and cron actions into server operations. Preserve external Linear edits, owner-host fencing, offline hooks, context and agent identity. Audit CLI fallback writes. Verify a restart resumes one attempt, duplicate startup fails and older writers cannot silently bypass exclusive ownership.
>
> ## Implementation notes
>
> Start in app/backend/cmd/grid/{plan,plan_tick,plan_clear_daemon}.go, internal/autopilot and internal/gridstore. Linear and GitHub remain authoritative for plan content and merge evidence. Check simultaneous starts and a restart during dispatch. Local agent sidecars may record ephemeral state during downtime. Provide the migration preflight with an explicit result for obsolete writers.
>
> ## Evidence
>
> Use one PR against main in shllai/grid. Follow the repository’s test and evidence rules using isolated fixtures. Record verification, limits and downstream handoff in the PR. Keep live workspaces untouched.

One-shot invocation via `/fab-new` with Linear issue **SHL-174** linked. Builds directly on merged **SHL-170** (`261230-glez-headless-gridd-server-negotiation`, PR #10: headless `gridd`, shared `internal/serverboot`, `/api/health` negotiation, `apiVersionGuardMiddleware`, fail-closed future `schema_version` refusal) and **SHL-171** (`261230-419k-cli-host-api-routing`, PR #12: `hosts.yaml` `default_host`, optional `GRID_API_TOKEN` bearer auth, `internal/gridclient`, `/api/grid/*` workspace/terminal/riff routing, and MCP tool-child isolation).

## Why

After SHL-170 and SHL-171 moved basic Grid workspace, terminal, and `riff` CLI operations onto `/api/grid/*`, five architectural split-brain hazards still prevent `gridd`/`grid serve` from acting as the sole workspace writer and scheduler:

1. **Headless `gridd` does not run the host schedulers**: `app/backend/cmd/gridd/main.go` calls `serverboot.Run` with empty `serverboot.Hooks{}` — it never wires `BuildHostOperatorLoop`, `WirePlanCallbacks` (`PlanTick`, `planKicker`, `MultiHostCache`), or `CronSessionRespawner`. Only `grid serve` (`cmd/grid/serve.go`) wires them via package-level globals in `cmd/grid`, and `runUnboundWorkspaceAutopilotStep` still uses legacy tmux `autopilot.RiffSpawner` and opens fresh `gridstore.Store` handles per call instead of the server's singleton `*gridstore.Service`.
2. **No exclusive server writer lock and no barrier against obsolete writers**: Simultaneous startups (`gridd` + `gridd`, `grid serve` + `grid serve`, or `gridd` + `grid serve` on different ports against the same `$XDG_STATE_HOME/grid/`) both open `state.db`, both start `cron.Ticker`, and both run `HostLoop` / `planWatcher`, racing on `state.db`, `operator/state.yaml`, `cron/`, and `gmuxd` spawns. Furthermore, pre-SHL-174 binaries (Schema v1 `gridstore` writers and direct-file CLI writers to `operator/state.yaml` and `cron/*.yaml`) can still silently mutate durable state without the server knowing.
3. **CLI commands still write durable state directly or fall back silently**:
   - `cmd/grid/plan.go` (`bind`, `unbind`) writes `state.db` directly via `gridstore.OpenDefaultStore()`.
   - `cmd/grid/plan_tick.go` runs `planmachine.Tick` directly in the CLI process, mutating `state.db`, `operator/state.yaml`, `gmuxd`, and Linear outside the server's `planTickGates` and `MultiHostCache`.
   - `cmd/grid/plan_clear_daemon.go` and `cmd/grid/plan_policy.go` use raw `http.DefaultClient` (bypassing `gridclient`, `--host`, `default_host`, `GRID_API_TOKEN`, and `/api/health` negotiation) and silently fall back to `writePlanDirectWithAccount`, writing directly to Linear and `operator/host.wake` when the daemon is unreachable.
   - `cmd/grid/operator_autopilot.go`, `operator_autopilot_admin.go`, `operator_track.go`, `operator_check.go`, `operator_brief.go`, `operator_adopt.go`, `operator_wake.go`, and `operator_run_exec.go` directly mutate/read `operator/state.yaml`, `pass-<ws>.lock`, `host.wake`, and `cron/` events.
   - `cmd/grid/cron_add.go`, `cron_edit.go`, `cron_mut.go`, `cron_list.go`, and `cron_tick.go` directly read/write `cron/*.yaml` and execute `cron.Tick` in the CLI even though `/api/cron/*` already exists.
4. **Server restart during Autopilot dispatch strands the attempt instead of resuming it**: `internal/autopilot/spawn.go` stamps `Attempt.Spawning` before calling `wt create` + `riff.SpawnGrid`, and only clears `Spawning` after `e.attach` writes `Attempt.Pane`. If `gridd` restarts mid-dispatch (after stamping `Spawning`, after `wt create`, or after `SpawnGrid` commits a tab to `state.db` but before `e.attach` updates `state.yaml`), `deriveQueue` returns `QueueSpawnUnknown` and rule Q3 escalates and halts the attempt rather than reconciling `state.db`/worktree state and resuming one attempt.
5. **No migration preflight for obsolete writers**: Operators and downstream migration tooling have no explicit, machine-readable preflight check reporting whether the state home is clean, pending v1→v2 upgrade, or still exposed to obsolete writers (older running server without `soleWriter`, legacy `cron` `operator-loop` entries, or non-server processes holding `operator`/`cron` locks).

Making the server (`gridd` and transition `grid serve`) the sole workspace writer and scheduler eliminates split-brain writes, enables standalone/remote CLI operation of Plans, Autopilot, Operator, and Cron over `gridclient`, guarantees crash-safe single-attempt resume across restarts, and blocks obsolete writers fail-closed.

## What Changes

### 1. Exclusive Server Ownership, Writer Lock & Obsolete-Writer Blocking (`internal/gridstore/`, `internal/operator/`, `internal/cron/`, `internal/serverboot/`)

- **Exclusive Server Writer Lock (`internal/gridstore/lock.go`)**:
  - Add `AcquireWriterLock(gridDir string, owner WriterLockOwner) (*WriterLock, error)` taking a non-blocking exclusive OS `flock(LOCK_EX|LOCK_NB)` on `<gridDir>/server.lock` (mode `0600`).
  - `WriterLockOwner` JSON written atomically (truncate + write + sync while holding `LOCK_EX`):
    ```json
    {
      "lock_version": 1,
      "pid": 12345,
      "host_id": "host_01J...",
      "server_mode": "headless",
      "version": "v0.2.0",
      "bind_addr": "127.0.0.1:6133",
      "started_at": "2026-12-30T16:30:00Z"
    }
    ```
  - On contention (`EWOULDBLOCK`), read existing owner metadata from `server.lock` and return a typed `*WriterLockError{Path, Owner}` with an actionable error message naming the lock path, PID, server mode, bind address, and start time.
  - Provide `ProbeWriterLock(gridDir string) (WriterLockStatus, error)` (read-only non-blocking probe) for diagnostics and migration preflight.
  - Acquire the writer lock at the very beginning of `serverboot.Run` BEFORE opening `gridstore.Service`, starting `cron.Ticker`, `HostLoop`, `planWatcher`, or calling `net.Listen`. Release on clean shutdown; kernel releases automatically on crash/SIGKILL (Constitution II).
  - Duplicate or simultaneous startups (`gridd` + `gridd`, `grid serve` + `grid serve`, or `gridd` + `grid serve`, even on distinct ports against the same `$XDG_STATE_HOME/grid/`) fail fast before mutating durable state or running any scheduler pass.

- **Blocking Older Writers on `state.db` — Schema v2 + Read-Only Store Mode (`internal/gridstore/sqlite.go`, `store.go`)**:
  - Bump `SchemaVersionCurrent = 2` (`SchemaVersion2 = 2`, retaining `SchemaVersion1 = 1` constant for compatibility/preflight checks).
  - Keep Schema v2 **strictly additive** over Schema v1: all existing tables (`meta`, `host`, `workspaces`, `plan_issue_links`, `idempotency`, `closed`), columns, and stable IDs (`host_*`, `ws_*`, `tab_*`, `stk_*`, `sfc_*`, `res_*`, `mux_id`) remain unchanged and readable.
  - On exclusive server writer open (`bootstrapSchema`), upgrade `meta.schema_version` from `'1'` → `'2'` and set `meta.sole_writer = 'server'` inside a single immediate transaction.
  - **Why this blocks pre-SHL-174 writers fail-closed**: Existing Schema v1 binaries already check `ver > SchemaVersion1` in both `bootstrapSchema` and `withImmediateTx` (`sqlite.go`) and refuse every write with `*IncompatibleSchemaError` (HTTP `426` on older servers, hard error on older CLIs) whether the v2 server is currently running or temporarily stopped during a restart, while read-only queries continue to work.
  - Add `OpenReadOnlyStore(dir string)` / `OpenDefaultReadOnlyStore()` opening SQLite with `mode=ro` (no DDL/bootstrap writes, `withImmediateTx` returns `ErrReadOnlyStore`). All offline read-only CLI paths (`grid gig-context`, `grid tab url`, `grid context save` fact-gathering, `grid doctor` preflight) use `OpenReadOnlyStore` and NEVER open `state.db` for writing.
  - Guard `OpenWriterStore` / `StoreOptions{ReadOnly: false}` so server boot binds the held `*WriterLock` to the store lifecycle.

- **Continuous Server Lock Ownership for `operator/state.yaml` and `cron/` (`internal/operator/store.go`, `internal/cron/lock.go`, `internal/cron/store.go`)**:
  - Add `operator.AcquireProcessOwner(statePath string) (release func(), err error)` acquiring and holding the OS `flock` on `<statePath>.lock` (`state.yaml.lock`) for the server's lifetime while switching in-process `operator.Mutate` calls for that path to a Go `sync.Mutex` (releasing the OS flock on server shutdown). Any older pre-SHL-174 CLI attempting `operator track` or `operator autopilot` hits `ErrBusy` and cannot silently write `operator/state.yaml` while the server owns the host.
  - Add `cron.AcquireProcessOwner(cronDir string) (release func(), err error)` acquiring and holding the OS `flock` on `cron/.lock` and `cron/.entries.lock` for the server's lifetime while serializing in-process server ticks and entry mutations with Go mutexes. Any older pre-SHL-174 CLI attempting `cron add|edit|rm|mute|pin` fails with `ErrEntriesBusy`, and any older `cron tick` observes `ErrTickHeld` with zero fires and zero writes.
  - Acquire both process locks in `serverboot.Run` right after `server.lock` and release them cleanly during `shutdownCleanup`.

- **Health Advertisement (`app/backend/api/health.go`, `app/backend/internal/hosts/probe.go`)**:
  - Extend `HealthCapabilities` with `SoleWriter bool` (`json:"soleWriter"`) and include additive `store: {"schemaVersion": 2, "soleWriter": true}` on `GET /api/health` so clients, desktop, and migration preflight can verify sole-writer server capability.

### 2. Shared Server Scheduler & Runtime Wiring for Both `gridd` and `grid serve` (`internal/serverruntime/`, `internal/serverboot/boot.go`, `cmd/gridd/main.go`, `cmd/grid/serve.go`)

- Extract the Plan Machine / Autopilot / Operator Loop / Cron Respawner runtime wiring currently trapped in `cmd/grid/{plan_tick,cron_operator_loop,cron_respawn_session,plan}.go` into a shared internal package (e.g., `app/backend/internal/serverruntime/`) so **both headless `gridd` and transition `grid serve`** construct and run the exact same sole-writer scheduler stack via `serverboot.Run`:
  - `HostLoop` (`internal/operatorloop`): deterministic `PlanTick` (bound workspaces) + `AutopilotStep` (unbound Grid workspaces) + `CheckHost` + bounded-parallel triage runs + fail-closed workspace GC.
  - `PlanCallbacks`: shared `*linear.MultiHostCache` router, `planKicker` (`SetPlanKick`), per-workspace `planTickGates`, `batchProbeBoundPlans`, and `NotifyPlansChanged`.
  - `cron.Ticker` with `Deliverer` and `SessionRespawner` (using server-owned `cron` locks and `gridstore.Service`).
- **Singleton `*gridstore.Service` across all server paths**:
  - Remove every ad-hoc `gridstore.OpenDefaultStore()` call inside `buildGridPlanMachineEnv`, `listGridWorkspacesForOperatorLoop`, `getGridWorkspacePlanProject`, `gridPlanSpawner`, `gridSnapshotPanes`, and `runUnboundWorkspaceAutopilotStep`. Pass the server's single `*gridstore.Service` directly!
  - Migrate `runUnboundWorkspaceAutopilotStep` to use Grid spawner + Grid panes (`gridstore.Service`) for Grid workspaces (preserving tmux compatibility only when explicitly targeting a tmux server).
  - Require non-nil `opts.Store` in `internal/riff/grid.go` (`SpawnGrid`) — remove the implicit `gridstore.OpenDefaultStore()` fallback so no library path can bypass the server's store.

### 3. Restart-Safe Dispatch Reconciliation — Resume Exactly One Attempt (`internal/autopilot/`, `internal/operator/`, `internal/riff/`, `internal/planmachine/`)

- **Durable Dispatch Operation Identity**:
  - Add additive fields to `operator.Attempt` (`internal/operator/schema.go`):
    - `DispatchOpID string` (`yaml:"dispatch_op_id,omitempty"`) — deterministic/stable `op_<ULID>` stamped atomically alongside `Spawning` BEFORE `wt create` or `SpawnGrid`.
    - `SpawningWorktree string` (`yaml:"spawning_worktree,omitempty"`) and `SpawningBranch string` (`yaml:"spawning_branch,omitempty"`) — persisted immediately after `wt create` succeeds (before `SpawnGrid`), cleared once `attach` succeeds.
  - Pass `OpID: req.OpID` (`Attempt.DispatchOpID`) from `autopilot.SpawnRequest` → `gridPlanSpawner` / `GridSpawner` → `riff.SpawnGrid` → `gridstore.MutateWorkspace(wsID, rev, OpSpec{OpID, Digest}, ...)`, recording the tab/surface creation receipt (`{workspace_id, tab_id, surface_id, mux_id, terminal_id, worktree, branch}`) in `state.db`'s `idempotency` table atomically with the workspace doc commit!

- **Deterministic Pre-Rule Spawn Reconciliation on Restart (`internal/autopilot/reconcile.go`)**:
  - Before `decide()` evaluates Q1–Q5 on a pass, run `reconcileSpawning(ctx, st, f)` for any workspace attempt where `a.Spawning != "" && a.Pane == ""`:
    1. **Case A — Crash after `SpawnGrid` committed to `state.db`, before `e.attach` cleared `Spawning` in `state.yaml`**:
       - Query `gridstore` via `CheckOpReplay(wsID, DispatchOpID)` (and fallback lookup by `Tab.Owner == "operator"` + matching `PlanIssue` or `Tab.Title == WorktreeNameFor(a)` when `DispatchOpID` is absent from a legacy attempt).
       - Verify the committed surface/tab exists in `state.db` and its `gmuxd` terminal is live (or restorable).
       - Atomically attach `Attempt.Pane = sfcID`, `Attempt.Window = tabID`, `Attempt.Worktree`, `Attempt.Branch`, clear `Spawning` / `DispatchOpID` / `SpawningWorktree` / `SpawningBranch`, and record `ActResumed` — **resuming the exact single live attempt with zero duplicate spawns!**
    2. **Case B — Crash after `wt create` created the worktree, before `SpawnGrid` committed to `state.db`**:
       - No committed op/tab exists in `state.db`.
       - Probe `SpawningWorktree` (or deterministic `<repo>.worktrees/<WorktreeNameFor(a)>`) via `git rev-parse --is-inside-work-tree` + branch check.
       - If a valid worktree exists for this attempt, set `ReuseWorktree` / `ReuseBranch`, clear `Spawning` / `SpawningWorktree` / `SpawningBranch`, and let Q2 spawn **one** tab directly into that existing worktree (zero orphaned worktrees, zero duplicate tabs).
    3. **Case C — Crash after stamping `Spawning`, before `wt create` created anything**:
       - Neither committed tab/op in `state.db` nor worktree on disk exists.
       - Clear `Spawning` / `DispatchOpID` so Q2 cleanly launches **one** attempt on the resumed pass.
    4. **Case D — Ambiguous / unreadable store state**:
       - Leave `Spawning` intact so rule Q3 escalates fail-closed rather than risking a duplicate spawn.
  - Ensure `planmachine.Tick` + `autopilot.Enqueue` remain idempotent if a restart happens after moving a Linear issue from `Ready` → `In Progress` and enqueuing in `state.yaml`: on restart, `HostLoop` re-runs `PlanTick` + `autopilot.Step`, sees the existing `Attempt`, reconciles any `Spawning` marker, and resumes that one attempt.

### 4. Shared Server HTTP Operations & `gridclient` Support (`app/backend/api/`, `app/backend/internal/gridclient/`)

All new endpoints follow Constitution IX (uniform `GET`/`POST`), pass through `apiAuthMiddleware` and `apiVersionGuardMiddleware`, and execute against the server's singleton `gridstore.Service`, `MultiHostCache`, `operator` store, and `cron` store.

- **Plan Machine Routes (`app/backend/api/plans*.go`)**:
  - Reuse existing: `GET /api/plans`, `GET /api/plans/{id}`, `POST /api/plans/{id}/bind`, `POST /api/plans/{id}/refresh`, `POST /api/plans/{id}/policy`, `POST /api/plans/{id}/issues/{key}/{answer,reject,state,chart}`.
  - Add:
    - `POST /api/plans/unbind` — body `{"workspace": "<slug-or-id>"}` (optional `account`). Clears `plan_project_slug` via `gridstore.Service`; if no other bound workspace holds the project and `owner_host` matches self, acquires `content:<slug>` lock, re-fetches fresh `Project` from Linear, clears `owner_host` preserving all external Linear edits, invalidates cache, and broadcasts `NotifyPlansChanged`.
    - `POST /api/plans/{id}/tick` and `POST /api/plans/tick` — body `{"workspace": "...", "dry_run": bool, "max_workers": int}` (`?account=`). Serializes via server `planTickGates`, executes `planmachine.Tick` against server's `gridstore.Service` + `MultiHostCache`, enforces `owner_host` fencing, broadcasts `NotifyPlansChanged` when `Changed == true`, and returns `planmachine.TickResult`.
    - `POST /api/plans/{id}/issues/{key}/retry` — body `{"hint": "..."}` (`?account=`). Fetches fresh graph, validates AI non-terminal issue, optionally posts `"Retry hint: ..."` comment, moves issue to `Ready`, invalidates cache, wakes + kicks bound workspaces.
    - `POST /api/plans/{id}/issues/{key}/result` — body `{"result": "..."}` (`?account=`). Records `## Result` handoff in Linear, invalidates cache, wakes bound workspaces.
    - `POST /api/plans/{id}/propose` — body `{"title", "kind", "repo", "parent", "desc", "blocks", "blocked_by"}` (`?account=`). Creates strictly-`Backlog` issue + edges in Linear, invalidates cache.
    - `POST /api/plans/{id}/issues/create`, `POST /api/plans/{id}/issues/{key}/comment`, `POST /api/plans/{id}/issues/{key}/block`, `POST /api/plans/{id}/issues/{key}/unblock` — server-side Linear issue helpers with workspace-default plan resolution and cache invalidation.
  - **External Linear edit preservation invariant**: Every mutating Linear write (`bind`, `unbind`, `policy`, `answer`, `reject`, `state`, `retry`, `result`) holds `s.plans.locks.lock("content:" + slug)` (or issue lock), performs a fresh Linear fetch before applying its targeted patch, and never overwrites unrelated `Project.content` or issue fields edited externally in Linear.

- **Autopilot Routes (new `app/backend/api/operator_autopilot.go`)**:
  - `GET /api/operator/autopilot/status` (`?workspace=`) — host-wide or single-workspace `autopilot.StatusResult`.
  - `POST /api/operator/autopilot/queue` — body `{workspace, entries, mode, group, dry_run, all}` → runs `autopilot.Enqueue` under server per-workspace pass lock + Grid spawner.
  - `POST /api/operator/autopilot/step` — body `{workspace, dry_run}` → runs `autopilot.Step`.
  - `POST /api/operator/autopilot/stop` — body `{workspace}` → runs `autopilot.Stop`.
  - `POST /api/operator/autopilot/rm` — body `{workspace, id}` → runs `autopilot.Remove`.
  - `POST /api/operator/autopilot/resume` — body `{workspace, id}` → runs `autopilot.Resume`.
  - `POST /api/operator/autopilot/pause` — body `{workspace, id}` → runs `autopilot.Pause`.

- **Operator Routes (extending `app/backend/api/operator*.go`, new `app/backend/api/operator_track.go`)**:
  - `GET /api/operator/track` (`?workspace=&id=`) — list or show tracked attempts & watches.
  - `POST /api/operator/track/add` — add watch (`pane`, `github-pr`, `shell`, `note`).
  - `POST /api/operator/track/update` — update watch fields / merged `scope` / `memo`.
  - `POST /api/operator/track/observe` — record observation on watch.
  - `POST /api/operator/track/rm` — remove tracked watch.
  - `POST /api/operator/track/note` — append note (`by: user|run|chat`) to attempt or watch.
  - `POST /api/operator/track/pause` / `POST /api/operator/track/resume` — toggle `paused`.
  - `POST /api/operator/check` — body `{workspace}` → runs server-side `operator.Check` / `operator.CheckHost`.
  - `POST /api/operator/brief` — body `{workspace, host_wide, ...}` → renders operator brief from server-owned `state.yaml` + live pane/workspace state.
  - `POST /api/operator/adopt` — body `{workspace, source, dry_run}` → one-time legacy fab ledger import inside server lock.
  - Reuse existing `POST /api/operator/wake`, `POST /api/operator-request`, `POST /api/windows/{windowId}/operator-request`, `POST /api/operator/notes`.

- **Cron Routes (extending `app/backend/api/cron.go`)**:
  - Extend existing `GET /api/cron` and `POST /api/cron/{create,delete,mute,pin,edit}` so every CLI flag/field has 1:1 HTTP parity (`createdBy`, `muteFor` / `mutedUntil`, `wakeOn.group` + `plan-done`, `ifAbsent` + `respawn`, `freshAfter`, `target.server`, delivery log rows).
  - Add `POST /api/cron/tick` — executes one serialized server-side `cron.Tick` using the server's deliverer and session respawner, returning `{servers, fires, held, diags}`.

- **Client Methods (`app/backend/internal/gridclient/`)**:
  - Add typed client methods (`plan.go`, `operator.go`, `cron.go`) reusing `EnsureCompatible`, `--host` > `default_host` > local precedence, `GRID_API_TOKEN` bearer auth, `X-Grid-Api-Version`, explicit deadlines (e.g., `DeadlinePlanRead = 30s`, `DeadlinePlanWrite = 75s`, `DeadlinePlanTick = 300s`, `DeadlineAutopilot = 120s`, `DeadlineCronTick = 60s`), and structured host+remedy error mapping.

### 5. CLI Routing & Complete Audit of Fallback Writes (`app/backend/cmd/grid/`)

Update `isGridHostAPICommand` in `app/backend/cmd/grid/host_dispatch.go` so `plan`, `operator`, and `cron` host operations dispatch natively through `resolveGridClient(cmd)` (preserving MCP tool-child isolation: inside an MCP tool child, `default_host` is ignored and `--host` exits 2).

#### Complete CLI Fallback Write Audit

| Command Family / File | Current Direct / Fallback Write | SHL-174 Disposition |
|---|---|---|
| `grid plan bind`, `unbind` (`plan.go`) | Opens `state.db` directly (`SetPlanProject`/`ClearPlanProject`) + direct Linear writes | **REMOVED** — route exclusively via `gridclient` → `POST /api/plans/{id}/bind`, `POST /api/plans/unbind`. Fail closed when server unreachable. |
| `grid plan list\|show\|frontier\|inbox\|map` (`plan.go`, `plan_clear.go`) | Opens `state.db` directly for bindings/workspaces + direct Linear calls | **REMOVED** — route via `gridclient` → `GET /api/plans`, `GET /api/plans/{id}`. |
| `grid plan answer\|reject\|clear\|policy` (`plan_clear_daemon.go`, `plan_policy.go`) | Raw `http.DefaultClient` + silent `writePlanDirectWithAccount` fallback writing Linear + `operator/host.wake` | **REMOVED** — route exclusively via `gridclient`; delete silent fallback writes; fail closed with host + remedy. |
| `grid plan chart` (`plan_clear_daemon.go`) | Raw `http.DefaultClient` to `/chart` (no `gridclient` / auth / negotiation) | **MIGRATED** — route via `gridclient` → `POST /api/plans/{id}/issues/{key}/chart`. |
| `grid plan tick` (`plan_tick.go`) | Runs `planmachine.Tick` directly in CLI, writing `state.db`, `operator/state.yaml`, `gmuxd`, Linear | **REMOVED** — route exclusively via `gridclient` → `POST /api/plans/{id}/tick`. |
| `grid plan retry\|result\|propose\|issue *` (`plan_retry.go`, `plan_propose.go`, `plan.go`) | Direct `state.db` read + direct Linear writes | **REMOVED** — route via `gridclient` → server `/api/plans/*` routes. |
| `grid operator autopilot *` (`operator_autopilot.go`, `operator_autopilot_admin.go`) | Direct `operator/state.yaml`, `pass-<ws>.lock`, `cron.AppendEvent`, tmux spawns | **REMOVED** — route exclusively via `gridclient` → `/api/operator/autopilot/*`. |
| `grid operator track *` (`operator_track.go`) | Direct `operator/state.yaml` read/write | **REMOVED** — route exclusively via `gridclient` → `/api/operator/track/*`. |
| `grid operator check\|brief\|adopt\|wake` (`operator_check.go`, `operator_brief.go`, `operator_adopt.go`, `operator_wake.go`) | Direct `operator/state.yaml` & `operator/host.wake` writes | **REMOVED** — route exclusively via `gridclient` → `/api/operator/{check,brief,adopt,wake}`. |
| `grid operator request` (`operator_request.go`) | Raw `http.DefaultClient` | **MIGRATED** — route via `gridclient` → `/api/operator-request` / `/api/windows/{id}/operator-request`. |
| `grid operator run-exec` (`operator_run_exec.go`) | Calls `autopilot.Step` directly in CLI | **REMOVED** — deterministic pass belongs to server `HostLoop` (optional explicit step routes via `gridclient`). |
| `grid operator hooks` (`operator_hooks.go`) | Writes `operator/host.wake` directly | **MIGRATED** — POSTs wake to `/api/operator/wake` via `gridclient` (no direct disk bypass). |
| `grid cron add\|edit\|rm\|mute\|pin\|list\|tick` (`cron_*.go`) | Direct `cron/*.yaml` read/write and CLI `cron.Tick` | **REMOVED** — route exclusively via `gridclient` → `/api/cron*` and `POST /api/cron/tick`. |
| `grid agent hook` / `agent-hook` (`agent_hook.go`) | Writes ephemeral sidecars under `$XDG_STATE_HOME/grid/agent-state/<mux_id>/<tid>.json` | **PRESERVED (OFFLINE)** — never touches `state.db`; always exits 0 during downtime; reconciled by server on startup. |
| `grid context save\|load\|list` (`context*.go`) | Writes private handoff notes under `$XDG_STATE_HOME/grid/contexts/` | **PRESERVED (OFFLINE)** — never writes `state.db`; caller fact resolution uses `OpenReadOnlyStore` with graceful offline fallback. |
| `grid gig-context` (`gig_context.go`) & `grid tab url` (`tab_url.go`) | Calls `gridstore.OpenDefaultStore()` for read-only terminal/preset/URL lookup | **HARDENED (READ-ONLY OFFLINE)** — switched to `gridstore.OpenReadOnlyStore()` so agent identity works offline and can never write `state.db`. |
| `grid plan auth`, `grid plan init` (`plan.go`) | Manages host Linear credentials / team schema | **PRESERVED (HOST SETUP)** — credential bootstrap remains local (no workspace store writes; remote hosts managed via `/api/linear/auth/*`). |
| `grid notify` (`notify.go`) | HTTP POST `/api/push/send` + local in-run dedupe cache | **PRESERVED (HTTP-ONLY)** — never touches `state.db` or `operator/state.yaml`. |

### 6. Migration Preflight with Explicit Obsolete-Writer Result (`internal/gridstore/preflight.go`, `cmd/grid/doctor.go`)

- Add a reusable, side-effect-free preflight library (`gridstore.EvaluateWriterPreflight(ctx, WriterPreflightOptions) WriterPreflightReport`) with closed-set Go types (per `code-quality.md`):
  - `WriterPreflightStatus` (`ParseWriterPreflightStatus`):
    - `clean` — `state.db` at Schema v2 with `sole_writer=server`, no obsolete writers detected.
    - `upgrade_ready` — `state.db` absent or at Schema v1 with no conflicting/obsolete writers running; ready to start v2 `gridd`.
    - `obsolete_writers_detected` — one or more obsolete writers active or configured; explicit findings and remedies returned.
    - `incompatible_schema` — `state.db` `schema_version > 2`; fail-closed upgrade required.
  - `ObsoleteWriterKind` (`ParseObsoleteWriterKind`):
    - `obsolete_server` — a server listening on the configured local origin whose `GET /api/health` does not advertise `capabilities.soleWriter: true` (pre-SHL-174 `gridd`/`grid serve`).
    - `schema_v1_unmigrated` — `state.db` is still at `schema_version: 1` (older v1 CLI/server writers not yet fenced out).
    - `legacy_cron_operator_loop` — `cron/*.yaml` contains deprecated `run: operator-loop` entries.
    - `foreign_state_lock` — `operator/state.yaml.lock`, `operator/pass-*.lock`, `cron/.lock`, or `cron/.entries.lock` is currently held while `<gridDir>/server.lock` is NOT held (an obsolete non-server writer holds a state lock).
    - `stale_lock_owner` — `server.lock` metadata records a dead PID (advisory/cleanable on next server start).
  - `WriterPreflightReport`: `{Status, SchemaVersion, SupportedSchemaVersion, SoleWriterActive, LockOwner, Findings: []ObsoleteWriterFinding{Kind, Target, Detail, Remedy}}`.
- Surface in `grid doctor` (`app/backend/cmd/grid/doctor.go`):
  - Add `"sole-writer preflight"` check row in `runDoctorChecks()` (emitting `[PASS]` on `clean`, `[WARN]` on `upgrade_ready`, `[FAIL]` on `obsolete_writers_detected` or `incompatible_schema` with explicit per-finding remedies; structured fields preserved in `--json`).
  - Also expose the preflight result via `grid daemon preflight [--json]` (or `grid doctor --json` check entry) if needed, keeping CLI surface minimal per Constitution IV.

## Affected Memory

- `hexokit/grid-store`: (modify) Document Schema v2 (`schema_version = 2`, `meta.sole_writer`), exclusive `server.lock` writer ownership, `OpenReadOnlyStore`, `WriterPreflightReport`, and fail-closed older-writer refusal.
- `hexokit/daemon-lifecycle`: (modify) Document exclusive `server.lock` + `operator`/`cron` process-lock acquisition in `serverboot.Run`, duplicate-startup rejection, shared scheduler wiring (`HostLoop`, `PlanTick`, `cron.Ticker`) in both headless `gridd` and transition `grid serve`, and `"sole-writer preflight"` in `grid doctor`.
- `hexokit/api-and-sockets`: (modify) Document new `/api/plans/{unbind,tick,retry,result,propose,issues/*}`, `/api/operator/{autopilot/*,track/*,check,brief,adopt}`, `/api/cron/tick` routes, extended `/api/cron/*` parity, `GET /api/health` `capabilities.soleWriter` + `store`, and `gridclient` routing.
- `hexokit/plan-machine`: (modify) Document server-only plan bindings, charting, clearing, ticks, removal of silent CLI direct-Linear fallback writes, fresh-read preservation of external Linear edits under `content:` lock, and `owner_host` fencing via server ops.
- `hexokit/operator-autopilot`: (modify) Document server-only Autopilot execution over singleton `gridstore.Service`, `DispatchOpID` idempotency in `state.db`, and restart-during-dispatch single-attempt reconciliation.
- `hexokit/operator-state`: (modify) Document continuous server `state.yaml.lock` ownership, server-only `operator track`/`check`/`brief`/`adopt`/`wake` mutations, and additive `Attempt.DispatchOpID`/`SpawningWorktree`/`SpawningBranch` fields.
- `hexokit/operator-loop`: (modify) Document shared `HostLoop` runtime running inside both headless `gridd` and transition `grid serve` using singleton `gridstore.Service`.
- `hexokit/cron`: (modify) Document server-only `cron` mutations and `POST /api/cron/tick`, continuous server lock ownership blocking obsolete CLI writers, and CLI routing via `gridclient`.
- `hexokit/agent-state`: (modify) Document offline `grid agent hook` sidecar preservation during server downtime and read-only `grid gig-context` / `grid tab url` identity lookups.
- `hexokit/agent-context`: (modify) Document offline `grid context` preservation using `OpenReadOnlyStore` for caller fact resolution.

## Impact

- **Backend packages**:
  - `app/backend/internal/gridstore/` (`lock.go`, `preflight.go`, `sqlite.go`, `store.go`, `schema.go`, `plan_links.go`)
  - `app/backend/internal/serverboot/` (`boot.go`) & new `app/backend/internal/serverruntime/` (extracted Plan/Autopilot/OperatorLoop/Cron runtime wiring)
  - `app/backend/internal/operator/` (`store.go`, `schema.go`)
  - `app/backend/internal/autopilot/` (`reconcile.go`, `spawn.go`, `grid_spawn.go`, `rules.go`, `autopilot.go`)
  - `app/backend/internal/cron/` (`lock.go`, `store.go`, `tick.go`)
  - `app/backend/internal/riff/` (`grid.go` — mandatory `Store`, `OpID` pass-through)
  - `app/backend/internal/gridclient/` (`plan.go`, `operator.go`, `cron.go`, `client.go`)
  - `app/backend/internal/hosts/` (`probe.go` — `SoleWriter` capability decoding)
  - `app/backend/api/` (`router.go`, `health.go`, `plans*.go`, `operator*.go`, `operator_autopilot.go`, `operator_track.go`, `cron.go`)
  - `app/backend/cmd/gridd/` (`main.go` — wire shared `serverruntime` hooks)
  - `app/backend/cmd/grid/` (`serve.go`, `host_dispatch.go`, `plan*.go`, `operator*.go`, `cron*.go`, `gig_context.go`, `tab_url.go`, `context_facts.go`, `doctor.go`)
- **Tests & Evidence**:
  - Isolated Go unit & `-race` suites across all modified packages (simultaneous start failure, older v1 writer refusal on `state.db`/`state.yaml`/`cron`, 3-point crash/restart-during-dispatch single-attempt resume, external Linear edit preservation, `owner_host` fencing, offline `agent hook`/`context`/`gig-context`/`tab url`, CLI fail-closed no-fallback audit, migration preflight matrix).
  - CLI Before/After demo transcript at `app/backend/tests/demo/server-sole-writer.demo` (`just demo server-sole-writer --before main`).
- **No frontend or desktop visual changes**: Web UI and `Grid.app` continue consuming existing `/api/plans/*`, `/api/operator/*`, `/api/cron/*`, and `/api/health` contracts (all additions are backward-compatible).

## Open Questions

None — all architectural boundaries, invariants, and acceptance checks are specified by the SHL-174 brief, upstream SHL-170/171 contracts, and the Grid Constitution.

## Assumptions

| # | Grade | Decision | Rationale | Scores |
|---|-------|----------|-----------|--------|
| 1 | Certain | All new server endpoints use uniform `GET`/`POST` verbs behind `apiAuthMiddleware` and `apiVersionGuardMiddleware` | Mandated by Constitution IX (Uniform HTTP Verb) and SHL-170/171 fail-closed API negotiation | S:95 R:95 A:100 D:100 |
| 2 | Certain | Offline `grid agent hook` sidecars (`agent-state/<mux_id>/<tid>.json`), `grid context` notes (`contexts/`), and read-only agent identity (`grid gig-context`, `grid tab url`) remain local and functional during server downtime | Explicitly required by SHL-174 brief ("Preserve ... offline hooks, context and agent identity", "Local agent sidecars may record ephemeral state during downtime") and Constitution II & X | S:95 R:90 A:95 D:95 |
| 3 | Certain | Linear and GitHub remain authoritative for plan content and merge evidence; every server Linear mutation re-fetches fresh state under the per-project `content:` lock before patching | Explicitly required by SHL-174 brief ("Preserve external Linear edits", "Linear and GitHub remain authoritative for plan content and merge evidence") | S:95 R:90 A:95 D:95 |
| 4 | Confident | Bump `state.db` `schema_version` from `1` to `2` (additive-only) and hold continuous server OS locks on `server.lock`, `operator/state.yaml.lock`, `cron/.lock`, and `cron/.entries.lock` to block obsolete writers | Leverages `gridstore`'s existing fail-closed `ver > SchemaVersion1` guard so pre-SHL-174 writers cannot silently write `state.db` even during restarts, while OS flocks block older `operator`/`cron` CLI writers during server execution and preserve all v1 IDs and post-SHL-174 `gridd` upgrade/rollback | S:80 R:65 A:85 D:75 |
| 5 | Confident | Remove silent CLI direct-Linear fallback writes (`writePlanDirectWithAccount`) for workspace-bound clearing, policy, and state mutations; fail closed with host + remedy when server is unreachable | Eliminates split-brain bypass of server locks, caches, and wake/kick loops; directly satisfies "Move plan bindings, charting, clearing, ticks ... into server operations" and "Audit CLI fallback writes" | S:85 R:75 A:80 D:75 |
| 6 | Confident | Reconcile `Attempt.Spawning` on restart using durable `DispatchOpID` recorded in `state.db`'s `idempotency` table plus git worktree probing before Q1–Q5 evaluation, resuming one attempt instead of halting in Q3 | Directly satisfies "Verify a restart resumes one attempt" and "Check ... a restart during dispatch" across all three crash boundaries while preserving Q3 as a fail-closed fallback for genuinely ambiguous state | S:85 R:70 A:85 D:70 |
| 7 | Confident | Surface migration preflight with explicit obsolete-writer results via `gridstore.EvaluateWriterPreflight`, a `"sole-writer preflight"` row in `grid doctor` (human + `--json`), and `GET /api/health` `capabilities.soleWriter` | Provides a structured machine-readable result for obsolete writers without bloating top-level CLI surface (Constitution IV) | S:75 R:80 A:80 D:70 |
| 8 | Confident | Keep `operator/state.yaml` and `cron/*.yaml` as plain files under continuous server OS-flock ownership rather than migrating them into SQLite tables | Respects Constitution II's narrow SQLite carve-out (workspace metadata only) while enforcing strict single-server write ownership | S:75 R:75 A:85 D:75 |
| 9 | Confident | Route `grid operator hooks` PR webhook wakes through `POST /api/operator/wake` via `gridclient` rather than writing `operator/host.wake` directly from the CLI | Keeps the server as sole writer of `operator/` files and delivers immediate `HostLoop.NotifyWake` signaling | S:70 R:80 A:75 D:70 |
| 10 | Confident | Keep `grid plan auth` (`login`, `set`, `remove`, `status`) and `grid plan init` as host-level Linear credential/team setup (no workspace store writes; remote hosts use the `/api/linear/auth/` routes) | Credentials must be bootstrappable before starting `gridd` and never mutate workspace or scheduler state | S:65 R:80 A:75 D:65 |

10 assumptions (3 certain, 7 confident, 0 tentative, 0 unresolved).
